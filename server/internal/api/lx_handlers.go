package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"openmusic/server/internal/lxsource"
	"openmusic/server/internal/lyrics"
	"openmusic/server/internal/model"
	"openmusic/server/internal/scanner"
	"openmusic/server/internal/store"
	"openmusic/server/internal/webdav"
)

// handleLX is the REST surface for the optional LX custom-source host.
// All routes are under /api/lx/* and only active while the user enables LX in settings.
func (s *Server) handleLX(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/lx/")
	switch path {
	case "search":
		s.handleLXSearch(w, r)
		return
	case "resolve":
		s.handleLXResolve(w, r)
		return
	case "stream":
		s.handleLXStream(w, r)
		return
	case "save-to-library":
		s.handleLXSaveToLibrary(w, r)
		return
	}
	if s.LX == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "LX source manager unavailable"})
		return
	}
	switch path {
	case "status":
		if r.Method != http.MethodGet {
			methodNotAllowed(w)
			return
		}
		st := s.LX.Snapshot()
		writeJSON(w, http.StatusOK, map[string]any{"enabled": st.Enabled, "scripts": st.Scripts, "nodeAvailable": nodeAvailable()})
	case "toggle":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		if !s.ensureAdmin(w, r) {
			return
		}
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		if err := s.LX.SetEnabled(body.Enabled); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"enabled": body.Enabled})
	case "sources":
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, s.LX.Snapshot())
			return
		}
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		if !s.ensureAdmin(w, r) {
			return
		}
		var body struct {
			URL    string `json:"url"`
			Script string `json:"script"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		var sc any
		var err error
		if strings.TrimSpace(body.Script) != "" {
			sc, err = s.LX.ImportCode(r.Context(), body.Script, "")
		} else {
			sc, err = s.LX.ImportURL(r.Context(), body.URL)
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"script": sc})
	case "search":
		s.handleLXSearch(w, r)
	case "resolve":
		s.handleLXResolve(w, r)
	case "stream":
		s.handleLXStream(w, r)
	case "save-to-library":
		s.handleLXSaveToLibrary(w, r)
	default:
		// /api/lx/sources/{id}[/{action}]
		if strings.HasPrefix(path, "sources/") {
			s.handleLXSourceByID(w, r, strings.TrimPrefix(path, "sources/"))
			return
		}
		http.NotFound(w, r)
	}
}

func (s *Server) handleLXSourceByID(w http.ResponseWriter, r *http.Request, rest string) {
	if !s.ensureAdmin(w, r) {
		return
	}
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	id := parts[0]
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}
	if id == "" {
		http.NotFound(w, r)
		return
	}
	switch action {
	case "reload":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		sc, err := s.LX.ReloadScript(r.Context(), id)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"script": sc})
	case "test":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		res, err := s.LX.TestScript(r.Context(), id)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, res)
	case "toggle":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		if err := s.LX.SetScriptEnabled(id, body.Enabled); err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "enabled": body.Enabled})
	default:
		if r.Method != http.MethodDelete {
			methodNotAllowed(w)
			return
		}
		if err := s.LX.DeleteScript(id); err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) handleLXSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	source := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("source")))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))

	var results []lxsource.SearchResult
	var errs []string
	total := 0

	extCfg := s.getExtSourcesConfig()
	wantLX := source != "bili" && source != "ytm"
	wantBili := extCfg.BilibiliEnabled && (source == "bili" || (extCfg.BilibiliSearch && (source == "" || source == "all")))
	wantYTM := extCfg.YTMEnabled && (source == "ytm" || (extCfg.YTMSearch && (source == "" || source == "all")))

	reqPage := page
	if reqPage <= 0 {
		reqPage = 1
	}
	extLimit := limit
	if source == "ytm" || source == "bili" {
		if extLimit <= 0 {
			extLimit = 30
		} else if extLimit > 50 {
			extLimit = 50
		}
	} else {
		if extLimit <= 0 || extLimit > 15 {
			extLimit = 15
		}
	}

	var mu sync.Mutex
	var wg sync.WaitGroup

	if wantLX && s.LX != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := s.LX.Search(r.Context(), q, source, page, limit)
			mu.Lock()
			results = append(results, res.Results...)
			total += res.Total
			errs = append(errs, res.Errors...)
			mu.Unlock()
		}()
	}

	if wantBili && q != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			hits, err := searchBilibiliAudio(r.Context(), q, reqPage, extLimit)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, "Bilibili: "+err.Error())
				return
			}
			for _, h := range hits {
				results = append(results, h.toLXSearchResult())
			}
			total += len(hits)
		}()
	}

	if wantYTM && q != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			hits, err := searchYouTubeCombinedPage(r.Context(), s.overseasHTTPClient(12*time.Second), q, reqPage, extLimit)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, "YouTube Music: "+err.Error())
				return
			}
			for _, h := range hits {
				results = append(results, h.toLXSearchResult())
			}
			total += len(hits)
		}()
	}

	wg.Wait()
	if results == nil {
		results = []lxsource.SearchResult{}
	}
	if q != "" && len(results) > 1 {
		rankUnifiedSearchResults(results, q)
	}
	resp := map[string]any{"results": results, "total": total}
	if len(errs) > 0 {
		resp["errors"] = errs
	}
	writeJSON(w, http.StatusOK, resp)
}

var searchVariantNoiseTerms = []string{
	"dj", "remix", "伴奏", "纯音乐", "钢琴版", "翻唱", "cover", "铃声", "卡拉ok", "karaoke",
	"夜店", "慢摇", "加速版", "降调", "reaction", "解说", "合集", "1小时",
}

func unifiedSearchQualityTieBreaker(qualitys []string) float64 {
	best := 0.0
	for _, q := range qualitys {
		ql := strings.ToLower(strings.TrimSpace(q))
		switch ql {
		case "flac24bit", "hires", "master":
			if best < 4.0 {
				best = 4.0
			}
		case "flac":
			if best < 3.0 {
				best = 3.0
			}
		case "320k":
			if best < 1.5 {
				best = 1.5
			}
		case "128k":
			if best < 0.5 {
				best = 0.5
			}
		}
	}
	return best
}

func tokenCoverageRatio(queryTokens, targetTokens map[string]struct{}) float64 {
	if len(queryTokens) == 0 || len(targetTokens) == 0 {
		return 0
	}
	hit := 0
	for tok := range queryTokens {
		if _, ok := targetTokens[tok]; ok {
			hit++
		}
	}
	return float64(hit) / float64(len(queryTokens))
}

// scoreUnifiedSearchResult scores a combined search hit (LX, Bilibili, YouTube Music)
// by query relevance (exact/normalized core title + artist/pinyin token match primary)
// with a small lossless quality tie-breaker so exact Bili/YTM matches rank alongside exact LX matches.
func scoreUnifiedSearchResult(item lxsource.SearchResult, query string) float64 {
	nq := lxNormalize(query)
	if nq == "" {
		return 0
	}
	nt := lxNormalize(item.Name)
	ns := lxNormalize(item.Singer)
	coreTitle := normalizeTitleForMatch(item.Name)
	combined := strings.TrimSpace(nt + " " + ns)

	qTokens := lxTokens(nq)
	titleTokens := lxTokens(nt)
	artistTokens := lxTokens(ns)
	combinedTokens := lxTokens(combined)

	// Boost artist & combined token coverage when query contains a CJK/Latin artist name
	// that matches item.Singer via pinyin or dual-name similarity (e.g. "李志" <-> "Li Zhi").
	queryRemainder := ""
	if coreTitle != "" && strings.Contains(nq, coreTitle) {
		queryRemainder = strings.TrimSpace(strings.Replace(nq, coreTitle, " ", 1))
	}
	artistMatchSim := 0.0
	if item.Singer != "" {
		if queryRemainder != "" {
			if sim := artistListSimV2(queryRemainder, item.Singer); sim > artistMatchSim {
				artistMatchSim = sim
			}
		}
		for _, field := range strings.Fields(nq) {
			if sim := artistListSimV2(field, item.Singer); sim > artistMatchSim {
				artistMatchSim = sim
			}
			if sim := artistListSimV2(field, item.Singer); sim >= 0.80 {
				for tok := range lxTokens(field) {
					artistTokens[tok] = struct{}{}
					combinedTokens[tok] = struct{}{}
				}
			}
		}
		if queryRemainder != "" && artistMatchSim >= 0.80 {
			for tok := range lxTokens(queryRemainder) {
				artistTokens[tok] = struct{}{}
				combinedTokens[tok] = struct{}{}
			}
		}
	}

	covCombined := tokenCoverageRatio(qTokens, combinedTokens)
	covTitle := tokenCoverageRatio(qTokens, titleTokens)
	covArtist := tokenCoverageRatio(qTokens, artistTokens)

	titleSim := lxTextSim(nq, nt)
	if coreTitle != "" {
		if coreSim := lxTextSim(nq, coreTitle) * 0.96; coreSim > titleSim {
			titleSim = coreSim
		}
	}

	relevance := covCombined*52.0 + covTitle*22.0 + covArtist*8.0 + titleSim*18.0

	// Exact normalized matches receive primary top-tier scores.
	switch {
	case nt != "" && ns != "" && (nt+" "+ns == nq || ns+" "+nt == nq):
		if relevance < 100.0 {
			relevance = 100.0
		}
	case nt != "" && ns != "" && strings.Contains(nq, nt) && strings.Contains(nq, ns):
		if relevance < 96.0 {
			relevance = 96.0
		}
	case coreTitle != "" && strings.Contains(nq, coreTitle) && queryRemainder != "" && artistMatchSim >= 0.80:
		target := 96.0
		if artistMatchSim < 0.90 {
			target = 93.0
		}
		if relevance < target {
			relevance = target
		}
	case nt != "" && nt == nq:
		if relevance < 95.0 {
			relevance = 95.0
		}
	case coreTitle != "" && coreTitle == nq:
		if relevance < 92.0 {
			relevance = 92.0
		}
	case nt != "" && strings.Contains(nt, nq):
		ratio := float64(len([]rune(nq))) / float64(len([]rune(nt)))
		cand := 74.0 + 18.0*ratio
		if cand > relevance {
			relevance = cand
		}
	case coreTitle != "" && strings.Contains(coreTitle, nq):
		ratio := float64(len([]rune(nq))) / float64(len([]rune(coreTitle)))
		cand := 72.0 + 16.0*ratio
		if cand > relevance {
			relevance = cand
		}
	}

	// Penalize remix/cover/instrumental/reaction noise unless explicitly requested in the query.
	rawLowerTitle := strings.ToLower(item.Name)
	rawLowerQuery := strings.ToLower(query)
	for _, term := range searchVariantNoiseTerms {
		if hasUnwantedVariant(rawLowerTitle, nt, term) && !hasUnwantedVariant(rawLowerQuery, nq, term) {
			relevance -= 12.0
			break
		}
	}

	return relevance + unifiedSearchQualityTieBreaker(item.Qualitys)
}

func rankUnifiedSearchResults(results []lxsource.SearchResult, query string) {
	if len(results) <= 1 || strings.TrimSpace(query) == "" {
		return
	}
	type scoredItem struct {
		item  lxsource.SearchResult
		score float64
	}
	scored := make([]scoredItem, len(results))
	for i, r := range results {
		scored[i] = scoredItem{item: r, score: scoreUnifiedSearchResult(r, query)}
	}
	sort.SliceStable(scored, func(i, j int) bool {
		return scored[i].score > scored[j].score
	})
	for i, s := range scored {
		results[i] = s.item
	}
}

func (s *Server) handleLXResolve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var body struct {
		Token   string `json:"token"`
		Quality string `json:"quality"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	tok := strings.TrimSpace(body.Token)
	if strings.HasPrefix(tok, "bili:") {
		bvid := strings.TrimPrefix(tok, "bili:")
		rawURL, headers, err := resolveBilibiliAudioURL(r.Context(), bvid)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "Bilibili 解析失败：" + err.Error()})
			return
		}
		ticketTok := putExtStreamTicket(rawURL, bvid+".m4a", headers, false)
		writeJSON(w, http.StatusOK, &lxsource.ResolveResult{
			URL:       rawURL,
			StreamURL: "/api/lx/stream?token=" + ticketTok,
			Quality:   "128k",
			ScriptID:  "builtin-bili",
			Source:    "bili",
		})
		return
	}
	if strings.HasPrefix(tok, "ytm:") {
		vid := strings.TrimPrefix(tok, "ytm:")
		if !reYTMVideoID.MatchString(vid) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "YouTube Music 视频 ID 无效：" + vid})
			return
		}
		ticketTok := putYtdlpStreamTicket(vid, vid)
		writeJSON(w, http.StatusOK, &lxsource.ResolveResult{
			URL:       "https://music.youtube.com/watch?v=" + vid,
			StreamURL: "/api/lx/stream?token=" + ticketTok,
			Quality:   "bestaudio",
			ScriptID:  "builtin-ytm",
			Source:    "ytm",
		})
		return
	}
	if s.LX == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "LX source manager unavailable"})
		return
	}
	res, err := s.LX.ResolveToken(r.Context(), tok, body.Quality)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleLXStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		methodNotAllowed(w)
		return
	}
	tok := r.URL.Query().Get("token")
	var rawURL, name string
	var extraHeaders map[string]string
	useProxy := false
	if extT, ok := getExtStreamTicket(tok); ok {
		if extT.YtdlpVideoID != "" {
			s.serveYoutubeAudio(w, r, extT.YtdlpVideoID)
			return
		}
		rawURL = extT.URL
		name = extT.Name
		extraHeaders = extT.Headers
		useProxy = extT.UseOverseasProxy
	} else if s.LX != nil {
		u, n, ok := s.LX.GetTicket(tok)
		if !ok {
			http.Error(w, "LX 源接口播放令牌已失效或不存在，请重新解析", http.StatusNotFound)
			return
		}
		rawURL = u
		name = n
	} else {
		http.Error(w, "LX 源接口播放令牌已失效或不存在，请重新解析", http.StatusNotFound)
		return
	}
	if err := lxsource.ValidateExternalAudioURL(rawURL); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, rawURL, nil)
	if err != nil {
		http.Error(w, "LX 源接口返回的音频地址无效："+err.Error(), http.StatusBadGateway)
		return
	}
	if rng := r.Header.Get("Range"); rng != "" {
		req.Header.Set("Range", rng)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Auralis LX playback proxy)")
	for k, v := range extraHeaders {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := s.extDownloadHTTPClient(useProxy).Do(req)
	if err != nil {
		http.Error(w, "LX 源接口音频连接失败："+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		http.Error(w, fmt.Sprintf("LX 源接口返回的音频拒绝访问或已失效（HTTP %d）", resp.StatusCode), http.StatusBadGateway)
		return
	}
	finalURL := strings.ToLower(resp.Request.URL.String())
	upstreamCT := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(finalURL, "music.163.com/404") || strings.HasPrefix(upstreamCT, "text/") || strings.Contains(upstreamCT, "html") || strings.Contains(upstreamCT, "json") {
		http.Error(w, "LX 源接口返回了网页或错误内容而非音频流，该音源当前不可用或需要 VIP", http.StatusBadGateway)
		return
	}
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	if resp.Header.Get("Accept-Ranges") == "" {
		w.Header().Set("Accept-Ranges", "bytes")
	}
	if r.URL.Query().Get("download") == "1" {
		fn := strings.TrimSpace(name)
		if fn == "" {
			fn = "auralis-lx-download"
		}
		if !hasAudioExt(fn) {
			fn += extFromContentType(resp.Header.Get("Content-Type"))
		}
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(fn))
	}
	w.WriteHeader(resp.StatusCode)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, resp.Body)
	}
}

var lxStreamHTTPClient = &http.Client{
	Transport: &http.Transport{
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       90 * time.Second,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("stopped after 10 redirects")
		}
		return lxsource.ValidateExternalAudioURL(req.URL.String())
	},
}

func hasAudioExt(name string) bool {
	lower := strings.ToLower(name)
	for _, ext := range []string{".flac", ".mp3", ".m4a", ".aac", ".ogg", ".opus", ".wav", ".alac", ".webm"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

func extFromContentType(ct string) string {
	lower := strings.ToLower(ct)
	switch {
	case strings.Contains(lower, "flac"):
		return ".flac"
	case strings.Contains(lower, "ogg") || strings.Contains(lower, "opus"):
		return ".ogg"
	case strings.Contains(lower, "mp4") || strings.Contains(lower, "m4a"):
		return ".m4a"
	case strings.Contains(lower, "aac"):
		return ".aac"
	case strings.Contains(lower, "wav"):
		return ".wav"
	case strings.Contains(lower, "webm"):
		return ".webm"
	default:
		return ".mp3"
	}
}

func methodNotAllowed(w http.ResponseWriter) {
	writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
}

type saveToLibraryParams struct {
	Token                 string `json:"token"`
	StreamToken           string `json:"streamToken"`
	Quality               string `json:"quality"`
	SourceID              string `json:"sourceId"`
	SubDir                string `json:"subDir"`
	OrganizeByArtistAlbum bool   `json:"organizeByArtistAlbum"`
	Organize              bool   `json:"organize"`
	SaveLyrics            *bool  `json:"saveLyrics"`
	Title                 string `json:"title"`
	Artist                string `json:"artist"`
	Album                 string `json:"album"`
	Duration              int    `json:"duration"`
	Cover                 string `json:"cover"`
	ReplaceTrackID        string `json:"replaceTrackId,omitempty"`
	ReplacePlaylistID     string `json:"replacePlaylistId,omitempty"`
	AllowShortClip        bool   `json:"allowShortClip,omitempty"`
	KeepCover             bool   `json:"keepCover,omitempty"`
	LosslessOnly          bool   `json:"losslessOnly,omitempty"`
	StrictFingerprint     bool   `json:"strictFingerprint,omitempty"`
	StrictMatchTitle      string `json:"-"`
	StrictMatchArtist     string `json:"-"`
	StrictMatchDuration   int    `json:"-"`
}

// isDirtyAudioTag reports whether an embedded audio tag value is empty,
// merely echoes the filename, is a known platform placeholder, or contains URL/promotional spam.
func isDirtyAudioTag(tag, baseName string) bool {
	trimmed := strings.TrimSpace(tag)
	if trimmed == "" {
		return true
	}
	if base := strings.TrimSpace(baseName); base != "" {
		if strings.EqualFold(trimmed, base) {
			return true
		}
		if baseNoExt := strings.TrimSuffix(base, filepath.Ext(base)); baseNoExt != "" && strings.EqualFold(trimmed, baseNoExt) {
			return true
		}
	}
	lower := strings.ToLower(trimmed)
	switch lower {
	case "kuwo", "kugou", "qqmusic", "qq音乐", "netease", "网易云音乐", "migu", "咪咕音乐", "unknown", "unknown title", "unknown artist", "track", "audio", "music":
		return true
	}
	for _, spam := range []string{"www.", ".com", ".net", ".org", ".cn", "http", "下载", "试听", "微信", "qq群", "公众号"} {
		if strings.Contains(lower, spam) {
			return true
		}
	}
	return false
}

// verifyGenuineLosslessAudio rejects lossy or fake-extension audio files when LosslessOnly is enabled.
func verifyGenuineLosslessAudio(ext string, meta scanner.AudioMeta, hasMeta bool, written int64) error {
	switch strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), ".")) {
	case "flac", "wav", "alac", "ape", "aiff", "dsf", "dff":
	default:
		return fmt.Errorf("%w（实际返回 %s）", lxsource.ErrNoLosslessSource, ext)
	}
	if hasMeta {
		if meta.BitRate > 0 && meta.BitRate < 350 {
			return fmt.Errorf("%w（码率仅 %d kbps）", lxsource.ErrNoLosslessSource, meta.BitRate)
		}
		if meta.Duration >= 30 && written > 0 {
			bytesPerSec := written / int64(meta.Duration)
			// True lossless FLAC is typically > 65 KB/s; allow >= 42 KB/s for quiet acoustic tracks.
			if bytesPerSec < 42*1024 {
				return fmt.Errorf("%w（体积偏小 %d KB/s）", lxsource.ErrNoLosslessSource, bytesPerSec/1024)
			}
		}
	}
	return nil
}

// verifyDownloadedAudioForAutoBackfill checks downloaded audio metadata against
// the requested track during auto-backfill to reject wrong-duration or
// bait-and-switch candidates before writing to the library.
func verifyDownloadedAudioForAutoBackfill(meta scanner.AudioMeta, baseName, wantTitle, wantArtist string, wantDur int) error {
	if wantDur >= 15 && meta.Duration > 0 {
		diff := meta.Duration - wantDur
		if diff < 0 {
			diff = -diff
		}
		if diff > 60 {
			return fmt.Errorf("下载音频时长与目标差异过大（实际 %d 秒，预期 %d 秒），已拦截", meta.Duration, wantDur)
		}
	}
	tagTitle := strings.TrimSpace(meta.Title)
	if tagTitle != "" && !isDirtyAudioTag(tagTitle, baseName) && strings.TrimSpace(wantTitle) != "" {
		wantCore := splitTitleAndIntent(wantTitle).CoreTitle
		tagCore := splitTitleAndIntent(tagTitle).CoreTitle
		sim := lxTextSim(wantCore, tagCore)
		if rawSim := lxTextSim(wantTitle, tagTitle); rawSim > sim {
			sim = rawSim
		}
		if sim < 0.45 {
			return fmt.Errorf("下载音频内嵌标题「%s」与目标「%s」不符，已拦截", tagTitle, strings.TrimSpace(wantTitle))
		}
	}
	_ = wantArtist
	return nil
}

// detectTrialClip checks whether a downloaded audio file is likely a VIP 30s-60s
// trial/preview snippet rather than the full song.
func detectTrialClip(actualDur, expectedDur int, bytesWritten int64) (bool, string) {
	if actualDur <= 0 {
		// Even if duration could not be parsed, a <1MB file for a >=90s track is almost certainly a 30s-60s trial clip.
		if expectedDur >= 90 && bytesWritten > 0 && bytesWritten < 1024*1024 {
			return true, fmt.Sprintf("该音源仅返回 %.0f KB 疑似试听片段（完整版约 %d 秒），已自动拦截", float64(bytesWritten)/1024, expectedDur)
		}
		return false, ""
	}
	if expectedDur >= 90 && actualDur <= 65 && float64(actualDur) < float64(expectedDur)*0.55 {
		return true, fmt.Sprintf("该音源仅返回 %d 秒试听片段（完整版约 %d 秒），已自动拦截", actualDur, expectedDur)
	}
	if expectedDur == 0 && actualDur <= 35 && bytesWritten > 0 && bytesWritten < 750*1024 {
		return true, fmt.Sprintf("该音源仅返回 %d 秒试听片段（%.0f KB），已自动拦截", actualDur, float64(bytesWritten)/1024)
	}
	return false, ""
}

func (s *Server) cleanupReplacedTrack(ctx context.Context, oldTrack, newTrack model.Track, keepCover bool) {
	if oldTrack.ID == "" {
		return
	}
	// Preserve custom cover artwork across audio replacements when requested,
	// or automatically when the old track had a custom cover override and the new audio has no cover.
	customDir := filepath.Clean(filepath.Join(s.Cfg.DataDir, "custom_covers")) + string(os.PathSeparator)
	oldHasCustomCover := oldTrack.CoverPath != "" && strings.HasPrefix(filepath.Clean(oldTrack.CoverPath), customDir)
	shouldKeepCover := keepCover || (oldHasCustomCover && !newTrack.HasCover)
	if shouldKeepCover && newTrack.ID != "" {
		s.carryOverTrackCover(oldTrack, newTrack)
	}
	if oldTrack.Location != "" && oldTrack.Location != newTrack.Location {
		if oldTrack.SourceType == model.SourceWebDAV {
			if oldSrc, err := s.Store.GetSource(oldTrack.SourceID); err == nil && s.WebDAV != nil {
				_ = s.WebDAV.DeleteFile(ctx, oldTrack.Location, oldSrc)
			}
		} else if oldTrack.SourceType == model.SourceLocal {
			_ = os.Remove(oldTrack.Location)
		}
	}
	if oldTrack.ID != newTrack.ID {
		_ = s.Store.DeleteTrack(oldTrack.ID)
	}
	s.invalidateCoverCache(oldTrack.ID)
	s.invalidateCoverCache(newTrack.ID)
}

func (s *Server) carryOverTrackCover(oldTrack, newTrack model.Track) {
	srcPath := strings.TrimSpace(oldTrack.CoverPath)
	if srcPath == "" {
		if cached, ok := s.findCachedCoverFile(oldTrack.ID); ok {
			srcPath = cached
		}
	}
	if srcPath == "" {
		return
	}
	// Remote WebDAV cover path: carry over directly as override.
	if strings.HasPrefix(srcPath, "http://") || strings.HasPrefix(srcPath, "https://") {
		p := srcPath
		_, _ = s.Store.SaveTrackOverride(model.TrackOverride{
			TrackID:   newTrack.ID,
			CoverPath: &p,
		})
		return
	}
	// Local cover file: copy into custom_covers/<safeNewID>.<ext> so it survives old track cleanup.
	data, err := os.ReadFile(srcPath)
	if err != nil || len(data) == 0 {
		return
	}
	ext, ok := detectCoverImageExt(data)
	if !ok {
		ext = strings.ToLower(filepath.Ext(srcPath))
		if ext != ".jpg" && ext != ".png" && ext != ".webp" {
			ext = ".jpg"
		}
	}
	finalPath, err := s.saveCustomCoverFile(newTrack.ID, data, ext)
	if err != nil {
		return
	}
	_, _ = s.Store.SaveTrackOverride(model.TrackOverride{
		TrackID:   newTrack.ID,
		CoverPath: &finalPath,
	})
}

func (s *Server) tryAutoFetchITunesCover(ctx context.Context, tr model.Track) bool {
	if strings.TrimSpace(tr.Title) == "" {
		return false
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	matches, err := s.getEnricher().Lookup(lookupCtx, tr.Title, tr.Artist)
	if err != nil || len(matches) == 0 {
		return false
	}
	best := matches[0]
	if best.Confidence < 0.72 || strings.TrimSpace(best.CoverURL) == "" {
		return false
	}
	return s.cacheExternalTrackCover(lookupCtx, tr.ID, best.CoverURL)
}

type saveToLibraryResult struct {
	Track              model.Track
	SavedPath          string
	RelativePath       string
	SourceID           string
	SourceName         string
	Quality            string
	Bytes              int64
	LyricsSaved        bool
	LyricsRelativePath string
	Notes              []string
}

func (s *Server) handleLXSaveToLibrary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if !s.ensureAdmin(w, r) {
		return
	}
	var body saveToLibraryParams
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	res, status, err := s.executeSaveToLibrary(r.Context(), body, nil)
	if err != nil {
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"track":              res.Track,
		"savedPath":          res.SavedPath,
		"relativePath":       res.RelativePath,
		"sourceId":           res.SourceID,
		"sourceName":         res.SourceName,
		"quality":            res.Quality,
		"bytes":              res.Bytes,
		"lyricsSaved":        res.LyricsSaved,
		"lyricsRelativePath": res.LyricsRelativePath,
		"notes":              res.Notes,
	})
}

func (s *Server) executeSaveToLibrary(ctx context.Context, body saveToLibraryParams, onProgress downloadProgressFunc) (saveToLibraryResult, int, error) {
	if strings.TrimSpace(body.Token) == "" && strings.TrimSpace(body.StreamToken) == "" {
		return saveToLibraryResult{}, http.StatusBadRequest, fmt.Errorf("token or streamToken is required")
	}

	// Resolve upstream audio URL (supports ext_ tickets, bili:/ytm: tokens, and LX tokens)
	var rawURL, suggestedName, resolvedQuality string
	var extraHeaders map[string]string

	if st := strings.TrimSpace(body.StreamToken); st != "" {
		if extT, ok := getExtStreamTicket(st); ok {
			if body.LosslessOnly {
				return saveToLibraryResult{}, http.StatusUnprocessableEntity, lxsource.ErrNoLosslessSource
			}
			rawURL = extT.URL
			suggestedName = extT.Name
			resolvedQuality = "128k"
			extraHeaders = make(map[string]string, len(extT.Headers)+1)
			for k, v := range extT.Headers {
				extraHeaders[k] = v
			}
			if extT.UseOverseasProxy {
				extraHeaders["X-Auralis-Use-Proxy"] = "1"
			}
		} else if s.LX != nil {
			if u, name, ok := s.LX.GetTicket(st); ok {
				rawURL = u
				suggestedName = name
				resolvedQuality = body.Quality
			}
		}
	}

	tok := strings.TrimSpace(body.Token)
	if rawURL == "" && tok != "" {
		switch {
		case strings.HasPrefix(tok, "ext_"):
			if extT, ok := getExtStreamTicket(tok); ok {
				if body.LosslessOnly {
					return saveToLibraryResult{}, http.StatusUnprocessableEntity, lxsource.ErrNoLosslessSource
				}
				rawURL = extT.URL
				suggestedName = extT.Name
				resolvedQuality = "128k"
				extraHeaders = make(map[string]string, len(extT.Headers)+1)
				for k, v := range extT.Headers {
					extraHeaders[k] = v
				}
				if extT.UseOverseasProxy {
					extraHeaders["X-Auralis-Use-Proxy"] = "1"
				}
			}
		case strings.HasPrefix(tok, "bili:"):
			if body.LosslessOnly {
				return saveToLibraryResult{}, http.StatusUnprocessableEntity, lxsource.ErrNoLosslessSource
			}
			bvid := strings.TrimPrefix(tok, "bili:")
			u, hdrs, err := resolveBilibiliAudioURL(ctx, bvid)
			if err != nil {
				return saveToLibraryResult{}, http.StatusBadGateway, fmt.Errorf("Bilibili 音频解析失败：%w", err)
			}
			rawURL = u
			extraHeaders = hdrs
			suggestedName = bvid + ".m4a"
			resolvedQuality = "128k"
		case strings.HasPrefix(tok, "ytm:"):
			if body.LosslessOnly {
				return saveToLibraryResult{}, http.StatusUnprocessableEntity, lxsource.ErrNoLosslessSource
			}
			vid := strings.TrimPrefix(tok, "ytm:")
			rawURL = "https://music.youtube.com/watch?v=" + vid
			suggestedName = vid
			resolvedQuality = "bestaudio"
		default:
			if s.LX != nil {
				if u, name, ok := s.LX.GetTicket(tok); ok {
					rawURL = u
					suggestedName = name
					resolvedQuality = body.Quality
				} else {
					res, err := s.LX.ResolveTokenWithOptions(ctx, tok, strings.TrimSpace(body.Quality), lxsource.ResolveOptions{LosslessOnly: body.LosslessOnly})
					if err != nil {
						if errors.Is(err, lxsource.ErrNoLosslessSource) {
							return saveToLibraryResult{}, http.StatusUnprocessableEntity, err
						}
						msg := err.Error()
						if !strings.Contains(msg, "LX 源") {
							msg = "LX 源接口解析失败：" + msg
						}
						return saveToLibraryResult{}, http.StatusBadGateway, fmt.Errorf("%s", msg)
					}
					rawURL = res.URL
					resolvedQuality = res.Quality
				}
			}
		}
	}

	if rawURL == "" {
		return saveToLibraryResult{}, http.StatusBadGateway, fmt.Errorf("LX 源接口未返回有效音频下载地址")
	}
	if resolvedQuality != "" {
		body.Quality = resolvedQuality
	}
	if strings.TrimSpace(body.Title) == "" && suggestedName != "" {
		body.Title = strings.TrimSuffix(suggestedName, filepath.Ext(suggestedName))
	}
	return s.executeSaveFromExternalURL(ctx, rawURL, extraHeaders, body, onProgress)
}

func (s *Server) executeSaveFromExternalURL(
	ctx context.Context,
	rawURL string,
	extraHeaders map[string]string,
	body saveToLibraryParams,
	onProgress downloadProgressFunc,
) (saveToLibraryResult, int, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return saveToLibraryResult{}, http.StatusBadGateway, fmt.Errorf("音频下载地址为空")
	}
	if err := lxsource.ValidateExternalAudioURL(rawURL); err != nil {
		return saveToLibraryResult{}, http.StatusBadGateway, err
	}

	// 1. Resolve target local or WebDAV source
	var targetSrc model.Source
	var oldTrack model.Track
	var oldTrackID, oldCanonKey string
	hasReplace := false
	hasOldLibraryTrack := false
	if rid := strings.TrimSpace(body.ReplaceTrackID); rid != "" {
		if tr, err := s.Store.GetTrack(rid); err == nil {
			oldTrack = tr
			oldTrackID = tr.ID
			oldCanonKey = tr.CanonicalKey
			if oldCanonKey == "" {
				oldCanonKey = store.CanonicalTrackKey(tr.Artist, tr.Title)
			}
			hasReplace = true
			hasOldLibraryTrack = true
			if body.LosslessOnly && body.StrictFingerprint && tr.AudioLocked {
				return saveToLibraryResult{}, http.StatusConflict, errAudioLocked
			}
			if strings.TrimSpace(body.SourceID) == "" && tr.SourceID != "" {
				body.SourceID = tr.SourceID
			}
			if strings.TrimSpace(body.Title) == "" {
				body.Title = tr.Title
			}
			if strings.TrimSpace(body.Artist) == "" {
				body.Artist = tr.Artist
			}
			if strings.TrimSpace(body.Album) == "" {
				body.Album = tr.Album
			}
		} else if pid := strings.TrimSpace(body.ReplacePlaylistID); pid != "" {
			_, plTracks, plErr := s.Store.GetPlaylist(pid)
			if plErr != nil {
				return saveToLibraryResult{}, http.StatusNotFound, fmt.Errorf("未找到待替换的歌单")
			}
			foundSlot := false
			for _, pt := range plTracks {
				if pt.ID == rid {
					oldTrackID = pt.ID
					oldCanonKey = pt.CanonicalKey
					if oldCanonKey == "" {
						oldCanonKey = store.CanonicalTrackKey(pt.Artist, pt.Title)
					}
					if strings.TrimSpace(body.Title) == "" {
						body.Title = pt.Title
					}
					if strings.TrimSpace(body.Artist) == "" {
						body.Artist = pt.Artist
					}
					if strings.TrimSpace(body.Album) == "" {
						body.Album = pt.Album
					}
					foundSlot = true
					break
				}
			}
			if !foundSlot {
				oldTrackID = rid
				if strings.TrimSpace(body.Artist) != "" || strings.TrimSpace(body.Title) != "" {
					oldCanonKey = store.CanonicalTrackKey(body.Artist, body.Title)
				}
			}
			hasReplace = true
		} else {
			return saveToLibraryResult{}, http.StatusNotFound, fmt.Errorf("未找到待替换的原曲目")
		}
	}

	var found bool
	if strings.TrimSpace(body.SourceID) != "" {
		src, err := s.Store.GetSource(strings.TrimSpace(body.SourceID))
		if err != nil {
			return saveToLibraryResult{}, http.StatusNotFound, fmt.Errorf("target source not found")
		}
		if (src.Type != model.SourceLocal && src.Type != model.SourceWebDAV) || !src.Enabled {
			return saveToLibraryResult{}, http.StatusBadRequest, fmt.Errorf("target source must be an enabled local directory or WebDAV source")
		}
		targetSrc = src
		found = true
	} else {
		for _, src := range s.Store.ListSources() {
			if src.Enabled && ((src.Type == model.SourceLocal && isDirWritable(src.Path)) || (src.Type == model.SourceWebDAV && strings.TrimSpace(src.URL) != "")) {
				targetSrc = src
				found = true
				break
			}
		}
	}
	if !found {
		return saveToLibraryResult{}, http.StatusBadRequest, fmt.Errorf("没有可用的可写曲库目录或 WebDAV，请先在设置中配置或改用浏览器下载")
	}
	if targetSrc.Type == model.SourceLocal && !isDirWritable(targetSrc.Path) {
		return saveToLibraryResult{}, http.StatusForbidden, fmt.Errorf("目录「%s」为只读权限，无法直接写入，请挂载为读写或选择其他目录", targetSrc.Name)
	}

	suggestedName := ""
	resolvedQuality := strings.TrimSpace(body.Quality)

	// 2. Compute safe relative directory segments
	relParts := sanitizeSubDirParts(body.SubDir)
	if body.OrganizeByArtistAlbum || body.Organize {
		artistPart := sanitizePathSegment(body.Artist)
		if artistPart == "" {
			artistPart = "Unknown Artist"
		}
		albumPart := sanitizePathSegment(body.Album)
		if albumPart == "" {
			albumPart = "Singles"
		}
		relParts = append(relParts, artistPart, albumPart)
	}

	// 3. Download audio. YouTube is fetched by yt-dlp so the original best audio stream is kept.
	var audioRC io.ReadCloser
	var fetchedCT string
	var contentLen int64
	ext := ""
	if vid := youtubeVideoID(body.Token); vid != "" {
		body.Quality = "bestaudio"
		resolvedQuality = "bestaudio"
		dir, mkErr := os.MkdirTemp("", "auralis-ytm-*")
		if mkErr != nil {
			return saveToLibraryResult{}, http.StatusInternalServerError, fmt.Errorf("创建 YouTube 临时目录失败: %w", mkErr)
		}
		defer func() { _ = os.RemoveAll(dir) }()
		path, dlErr := ytdlpDownloadRunner(withYtdlpServer(ctx, s), "https://music.youtube.com/watch?v="+vid, dir, s.getOutboundProxyRaw())
		if dlErr != nil {
			return saveToLibraryResult{}, http.StatusBadGateway, wrapYouTubeDownloadErr(dlErr)
		}
		f, openErr := os.Open(path)
		if openErr != nil {
			return saveToLibraryResult{}, http.StatusBadGateway, fmt.Errorf("打开 YouTube 音频失败: %w", openErr)
		}
		info, statErr := f.Stat()
		if statErr != nil {
			_ = f.Close()
			return saveToLibraryResult{}, http.StatusBadGateway, fmt.Errorf("读取 YouTube 音频大小失败: %w", statErr)
		}
		audioRC = f
		contentLen = info.Size()
		ext = strings.ToLower(filepath.Ext(path))
		fetchedCT = contentTypeForExt(ext)
		if onProgress != nil {
			onProgress("downloading", contentLen, contentLen, 100)
		}
	} else {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return saveToLibraryResult{}, http.StatusBadGateway, err
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Auralis LX library saver)")
		useProxy := false
		for k, v := range extraHeaders {
			if strings.EqualFold(k, "X-Auralis-Use-Proxy") {
				useProxy = v == "1" || strings.EqualFold(v, "true")
				continue
			}
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				req.Header.Set(k, v)
			}
		}
		resp, err := s.extDownloadHTTPClient(useProxy).Do(req)
		if err != nil {
			return saveToLibraryResult{}, http.StatusBadGateway, fmt.Errorf("音频下载失败: %w", err)
		}
		audioRC = resp.Body
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			_ = resp.Body.Close()
			return saveToLibraryResult{}, http.StatusBadGateway, fmt.Errorf("音频地址拒绝访问或已失效（HTTP %d）", resp.StatusCode)
		}
		finalURL := strings.ToLower(resp.Request.URL.String())
		upstreamCT := strings.ToLower(resp.Header.Get("Content-Type"))
		if strings.Contains(finalURL, "music.163.com/404") || strings.HasPrefix(upstreamCT, "text/") || strings.Contains(upstreamCT, "html") || strings.Contains(upstreamCT, "json") {
			_ = resp.Body.Close()
			return saveToLibraryResult{}, http.StatusBadGateway, fmt.Errorf("下载到的不是音频（HTTP %d，Content-Type %s）", resp.StatusCode, resp.Header.Get("Content-Type"))
		}
		fetchedCT = resp.Header.Get("Content-Type")
		contentLen = resp.ContentLength
		ext = extFromContentType(fetchedCT)
		if uParsed, err := url.Parse(rawURL); err == nil {
			urlExt := strings.ToLower(filepath.Ext(uParsed.Path))
			if hasAudioExt("a" + urlExt) {
				ext = urlExt
			}
		}
		if strings.Contains(strings.ToLower(resolvedQuality), "flac") {
			ext = ".flac"
		}
	}
	defer audioRC.Close()

	filenamePattern := model.NormalizeFilenamePattern(targetSrc.FilenamePattern)
	albumMode := model.NormalizeAlbumMode(targetSrc.AlbumMode)
	baseName := ""
	if strings.TrimSpace(body.Artist) != "" && strings.TrimSpace(body.Title) != "" {
		if filenamePattern == model.FilenameArtistTitle {
			baseName = sanitizePathSegment(body.Artist + " - " + body.Title)
		} else {
			baseName = sanitizePathSegment(body.Title + " - " + body.Artist)
		}
	} else if strings.TrimSpace(body.Title) != "" {
		baseName = sanitizePathSegment(body.Title)
	} else if strings.TrimSpace(suggestedName) != "" {
		baseName = sanitizePathSegment(strings.TrimSuffix(suggestedName, filepath.Ext(suggestedName)))
	} else {
		baseName = fmt.Sprintf("track-%d", time.Now().Unix())
	}

	saveLyrics := true
	if body.SaveLyrics != nil {
		saveLyrics = *body.SaveLyrics
	}

	var dlBody io.Reader = audioRC
	if onProgress != nil && youtubeVideoID(body.Token) == "" {
		onProgress("downloading", 0, contentLen, 0)
		dlMaxPct := 100
		dlBody = &progressReader{
			r:     audioRC,
			total: contentLen,
			onChunk: func(done, total int64) {
				pct := 0
				if total > 0 {
					pct = int(done * int64(dlMaxPct) / total)
					if pct > dlMaxPct {
						pct = dlMaxPct
					}
				}
				onProgress("downloading", done, total, pct)
			},
		}
	}

	// Branch: WebDAV write via MKCOL + PUT
	if targetSrc.Type == model.SourceWebDAV {
		tmpFile, err := os.CreateTemp("", ".auralis-dav-dl-*"+ext)
		if err != nil {
			return saveToLibraryResult{}, http.StatusInternalServerError, fmt.Errorf("创建临时文件失败: %w", err)
		}
		tmpPath := tmpFile.Name()
		defer func() { _ = os.Remove(tmpPath) }()
		written, copyErr := io.Copy(tmpFile, dlBody)
		closeErr := tmpFile.Close()
		if copyErr != nil || closeErr != nil || written == 0 {
			return saveToLibraryResult{}, http.StatusBadGateway, ioCopyFailure("下载音频失败", copyErr, closeErr, written, contentLen)
		}
		// Sniff magic bytes to correct mismatched extensions (e.g. 30s MP3 stream saved as .flac)
		if actualExt := detectAudioExtFromMagic(tmpPath); actualExt != "" && actualExt != ext {
			newTmp := strings.TrimSuffix(tmpPath, filepath.Ext(tmpPath)) + actualExt
			if os.Rename(tmpPath, newTmp) == nil {
				tmpPath = newTmp
				ext = actualExt
			}
		}
		tagOpt, tagCleanup := s.gatherIngestTags(ctx, body, saveLyrics)
		defer tagCleanup()
		embeddedPath, embeddedExt, embeddedSize, embedCleanup, embedMiss, embErr := s.embedDownloadedAudio(ctx, tmpPath, ext, tagOpt, shouldRemuxExternalStream(rawURL, fetchedCT, ext, body))
		defer embedCleanup()
		if embErr != nil {
			return saveToLibraryResult{}, http.StatusBadGateway, fmt.Errorf("写入标签时保留原音轨失败: %w", embErr)
		}
		if embedMiss != "" {
			tagOpt.Misses = append(tagOpt.Misses, embedMiss)
		}
		if embeddedPath != tmpPath {
			_ = os.Remove(tmpPath)
			tmpPath = embeddedPath
			ext = embeddedExt
			written = embeddedSize
		}
		// Inspect audio metadata BEFORE uploading so VIP 30s-60s trial clips and bait-and-switch files are rejected early.
		parsedMeta, hasParsedMeta := scanner.ReadAudioMetadata(tmpPath)
		if !body.AllowShortClip {
			if isTrial, reason := detectTrialClip(parsedMeta.Duration, body.Duration, written); isTrial {
				return saveToLibraryResult{}, http.StatusUnprocessableEntity, fmt.Errorf("%s", reason)
			}
		}
		if hasParsedMeta && strings.TrimSpace(body.StrictMatchTitle) != "" {
			if err := verifyDownloadedAudioForAutoBackfill(parsedMeta, baseName, body.StrictMatchTitle, body.StrictMatchArtist, body.StrictMatchDuration); err != nil {
				return saveToLibraryResult{}, http.StatusUnprocessableEntity, err
			}
		}
		if body.LosslessOnly {
			if err := verifyGenuineLosslessAudio(ext, parsedMeta, hasParsedMeta, written); err != nil {
				return saveToLibraryResult{}, http.StatusUnprocessableEntity, err
			}
		}
		safetyRun, safetyStatus, safetyErr := s.beginUpgradeSafety(ctx, body, oldTrack, hasOldLibraryTrack, tmpPath, ext)
		if safetyErr != nil {
			return saveToLibraryResult{}, safetyStatus, safetyErr
		}
		defer safetyRun.Close()
		if onProgress != nil {
			onProgress("uploading", 0, written, 70)
		}
		if err := s.WebDAV.EnsureDir(ctx, targetSrc, relParts); err != nil {
			return saveToLibraryResult{}, http.StatusBadGateway, fmt.Errorf("创建 WebDAV 目录失败: %w", err)
		}
		if len(relParts) > 0 {
			s.invalidateDownloadTargetCaches()
		}
		audioParts := append(append([]string{}, relParts...), baseName+ext)
		targetURL, err := webdav.JoinURL(targetSrc.URL, audioParts...)
		if err != nil {
			return saveToLibraryResult{}, http.StatusInternalServerError, fmt.Errorf("构造 WebDAV 文件地址失败: %w", err)
		}
		audioCT := contentTypeForExt(ext)
		upFile, err := os.Open(tmpPath)
		if err != nil {
			return saveToLibraryResult{}, http.StatusInternalServerError, fmt.Errorf("读取临时音频文件失败: %w", err)
		}
		var upBody io.Reader = upFile
		if onProgress != nil {
			upBody = &progressReader{
				r:     upFile,
				total: written,
				onChunk: func(done, total int64) {
					pct := 70
					if total > 0 {
						pct = 70 + int(done*25/total)
						if pct > 95 {
							pct = 95
						}
					}
					onProgress("uploading", done, total, pct)
				},
			}
		}
		putErr := s.WebDAV.PutFile(ctx, targetURL, targetSrc, upBody, written, audioCT)
		_ = upFile.Close()
		if putErr != nil {
			return saveToLibraryResult{}, http.StatusBadGateway, fmt.Errorf("上传音频到 WebDAV 失败: %w", putErr)
		}
		if err := s.writeWebDAVCoverSidecar(ctx, targetSrc, relParts, tagOpt); err != nil {
			tagOpt.Misses = append(tagOpt.Misses, "封面文件上传失败："+err.Error())
		}

		// Parse embedded tags from local temp file before building indexed track
		title := strings.TrimSpace(body.Title)
		artist := strings.TrimSpace(body.Artist)
		album := strings.TrimSpace(body.Album)
		folderAlbum := ""
		relDirSlash := strings.Join(relParts, "/")
		if len(relParts) > 0 {
			folderAlbum = relParts[len(relParts)-1]
		}
		year, trackNum, discNum, duration, bitRate := 0, 0, 0, body.Duration, 0
		genre := ""
		embeddedCover := false
		if hasParsedMeta {
			meta := parsedMeta
			if !isDirtyAudioTag(meta.Title, baseName) {
				title = strings.TrimSpace(meta.Title)
			}
			if !isDirtyAudioTag(meta.Artist, baseName) {
				artist = strings.TrimSpace(meta.Artist)
			}
			if albumMode != model.AlbumModeFolder && !isDirtyAudioTag(meta.Album, baseName) {
				album = strings.TrimSpace(meta.Album)
			}
			if meta.Year > 0 {
				year = meta.Year
			}
			if meta.Genre != "" {
				genre = scanner.NormalizeGenre(meta.Genre)
			}
			if meta.Track > 0 {
				trackNum = meta.Track
			}
			if meta.Disc > 0 {
				discNum = meta.Disc
			}
			if meta.Duration > 0 {
				duration = meta.Duration
			}
			if meta.BitRate > 0 {
				bitRate = meta.BitRate
			}
			embeddedCover = meta.HasEmbeddedArt
		}
		if year == 0 && tagOpt.Year > 0 {
			year = tagOpt.Year
		}
		if genre == "" && tagOpt.Genre != "" {
			genre = scanner.NormalizeGenre(tagOpt.Genre)
		}
		if album == "" && tagOpt.Album != "" && albumMode != model.AlbumModeFolder {
			album = tagOpt.Album
		}
		if albumMode == model.AlbumModeFolder {
			album = folderAlbum
		} else if album == "" && folderAlbum != "" {
			album = folderAlbum
		}
		if title == "" {
			title = baseName
		}
		if artist == "" {
			artist = "Unknown Artist"
		}
		artistID := scanner.StableID("ar", strings.ToLower(artist))
		albumID := ""
		if album != "" {
			if albumMode == model.AlbumModeFolder && relDirSlash != "" {
				albumID = scanner.StableID("al", targetSrc.ID+"|"+relDirSlash)
			} else {
				albumID = scanner.StableID("al", strings.ToLower(artist)+"|"+strings.ToLower(album))
			}
		}
		now := time.Now()
		tr := model.Track{
			ID:            scanner.StableID("tr", targetSrc.ID+"|"+targetURL),
			Title:         title,
			Artist:        artist,
			ArtistID:      artistID,
			Album:         album,
			AlbumID:       albumID,
			Genre:         genre,
			Year:          year,
			TrackNumber:   trackNum,
			DiscNumber:    discNum,
			Duration:      duration,
			Size:          written,
			BitRate:       bitRate,
			Suffix:        strings.TrimPrefix(ext, "."),
			ContentType:   audioCT,
			SourceID:      targetSrc.ID,
			SourceType:    model.SourceWebDAV,
			Location:      targetURL,
			EmbeddedCover: embeddedCover,
			HasCover:      embeddedCover,
			CanonicalKey:  store.CanonicalTrackKey(artist, title),
			AddedAt:       now,
			ModifiedAt:    now,
		}

		lyricsSaved := false
		lyricsRelPath := ""
		if saveLyrics {
			lrcRaw := tagOpt.Lyrics
			if strings.TrimSpace(lrcRaw) == "" && !tagOpt.LyricsChecked {
				if cached, ok := lyrics.ReadCached(s.Cfg.DataDir, tr.ID); ok && strings.TrimSpace(cached) != "" {
					lrcRaw = cached
				} else if s.Scraper != nil {
					lrcCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
					if fetched, _, err := s.Scraper.Fetch(lrcCtx, tr); err == nil && strings.TrimSpace(fetched) != "" {
						lrcRaw = fetched
					}
					cancel()
				}
			}
			if strings.TrimSpace(lrcRaw) != "" {
				lrcParts := append(append([]string{}, relParts...), baseName+".lrc")
				if lrcURL, err := webdav.JoinURL(targetSrc.URL, lrcParts...); err == nil {
					if err := s.WebDAV.PutFile(ctx, lrcURL, targetSrc, strings.NewReader(lrcRaw), int64(len(lrcRaw)), "text/plain; charset=utf-8"); err == nil {
						lyricsSaved = true
						tr.HasLyrics = true
						tr.LyricsPath = lrcURL
						lyricsRelPath = strings.Join(lrcParts, "/")
					}
				}
			}
		}

		if !tr.HasCover && len(tagOpt.CoverBody) > 0 {
			if path, err := s.SaveTrackCoverToCache(tr.ID, tagOpt.CoverBody, tagOpt.CoverType); err == nil && path != "" {
				tr.HasCover = true
			}
		}
		if !tr.HasCover && strings.TrimSpace(body.Cover) != "" {
			if s.cacheExternalTrackCover(ctx, tr.ID, body.Cover) {
				tr.HasCover = true
			}
		}
		if !tr.HasCover && strings.TrimSpace(body.Cover) == "" {
			if s.tryAutoFetchBestCover(ctx, tr) {
				tr.HasCover = true
			}
		}

		if err := s.Store.UpsertTrack(tr); err != nil {
			return saveToLibraryResult{}, http.StatusInternalServerError, fmt.Errorf("写入曲库索引失败: %w", err)
		}
		if hasReplace {
			_ = s.Store.RebindTrackReferences(oldTrackID, oldCanonKey, tr)
			if hasOldLibraryTrack {
				safetyRun.Commit(tr)
				s.cleanupReplacedTrack(ctx, oldTrack, tr, body.KeepCover)
				if updated, err := s.Store.GetTrack(tr.ID); err == nil {
					tr = updated
				}
			}
		}
		return saveToLibraryResult{
			Track:              tr,
			SavedPath:          targetURL,
			RelativePath:       strings.Join(audioParts, "/"),
			SourceID:           targetSrc.ID,
			SourceName:         targetSrc.Name,
			Quality:            resolvedQuality,
			Bytes:              written,
			LyricsSaved:        lyricsSaved,
			LyricsRelativePath: lyricsRelPath,
			Notes:              tagOpt.Misses,
		}, http.StatusCreated, nil
	}

	// Branch: Local filesystem write
	absRoot, err := filepath.Abs(targetSrc.Path)
	if err != nil {
		return saveToLibraryResult{}, http.StatusInternalServerError, fmt.Errorf("invalid source root path")
	}
	targetDir := absRoot
	if len(relParts) > 0 {
		targetDir = filepath.Join(append([]string{absRoot}, relParts...)...)
	}
	absTargetDir, err := filepath.Abs(targetDir)
	if err != nil || (absTargetDir != absRoot && !strings.HasPrefix(absTargetDir, absRoot+string(os.PathSeparator))) {
		return saveToLibraryResult{}, http.StatusBadRequest, fmt.Errorf("非法子目录路径")
	}
	if err := os.MkdirAll(absTargetDir, 0o755); err != nil {
		return saveToLibraryResult{}, http.StatusInternalServerError, fmt.Errorf("创建目标目录失败: %w", err)
	}
	if len(relParts) > 0 {
		s.invalidateDownloadTargetCaches()
	}
	finalPath := filepath.Join(absTargetDir, baseName+ext)
	absFinal, err := filepath.Abs(finalPath)
	if err != nil || !strings.HasPrefix(absFinal, absRoot+string(os.PathSeparator)) {
		return saveToLibraryResult{}, http.StatusBadRequest, fmt.Errorf("非法目标文件路径")
	}

	tmpFile, err := os.CreateTemp(absTargetDir, ".auralis-dl-*"+ext)
	if err != nil {
		return saveToLibraryResult{}, http.StatusInternalServerError, fmt.Errorf("创建临时文件失败: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	written, copyErr := io.Copy(tmpFile, dlBody)
	closeErr := tmpFile.Close()
	if copyErr != nil || closeErr != nil || written == 0 {
		return saveToLibraryResult{}, http.StatusBadGateway, ioCopyFailure("写入音频文件失败", copyErr, closeErr, written, contentLen)
	}
	if actualExt := detectAudioExtFromMagic(tmpPath); actualExt != "" && actualExt != ext {
		newTmp := strings.TrimSuffix(tmpPath, filepath.Ext(tmpPath)) + actualExt
		if os.Rename(tmpPath, newTmp) == nil {
			tmpPath = newTmp
			ext = actualExt
			if nextFinal, fErr := filepath.Abs(filepath.Join(absTargetDir, baseName+ext)); fErr == nil && strings.HasPrefix(nextFinal, absRoot+string(os.PathSeparator)) {
				absFinal = nextFinal
			}
		}
	}
	tagOpt, tagCleanup := s.gatherIngestTags(ctx, body, saveLyrics)
	defer tagCleanup()
	embeddedPath, embeddedExt, embeddedSize, embedCleanup, embedMiss, embErr := s.embedDownloadedAudio(ctx, tmpPath, ext, tagOpt, shouldRemuxExternalStream(rawURL, fetchedCT, ext, body))
	defer embedCleanup()
	if embErr != nil {
		return saveToLibraryResult{}, http.StatusBadGateway, fmt.Errorf("写入标签时保留原音轨失败: %w", embErr)
	}
	if embedMiss != "" {
		tagOpt.Misses = append(tagOpt.Misses, embedMiss)
	}
	if embeddedPath != tmpPath {
		_ = os.Remove(tmpPath)
		tmpPath = embeddedPath
		ext = embeddedExt
		written = embeddedSize
		if nextFinal, fErr := filepath.Abs(filepath.Join(absTargetDir, baseName+ext)); fErr == nil && strings.HasPrefix(nextFinal, absRoot+string(os.PathSeparator)) {
			absFinal = nextFinal
		}
	}
	preMeta, hasPreMeta := scanner.ReadAudioMetadata(tmpPath)
	if !body.AllowShortClip {
		if isTrial, reason := detectTrialClip(preMeta.Duration, body.Duration, written); isTrial {
			return saveToLibraryResult{}, http.StatusUnprocessableEntity, fmt.Errorf("%s", reason)
		}
	}
	if hasPreMeta && strings.TrimSpace(body.StrictMatchTitle) != "" {
		if err := verifyDownloadedAudioForAutoBackfill(preMeta, baseName, body.StrictMatchTitle, body.StrictMatchArtist, body.StrictMatchDuration); err != nil {
			return saveToLibraryResult{}, http.StatusUnprocessableEntity, err
		}
	}
	if body.LosslessOnly {
		if err := verifyGenuineLosslessAudio(ext, preMeta, hasPreMeta, written); err != nil {
			return saveToLibraryResult{}, http.StatusUnprocessableEntity, err
		}
	}
	safetyRun, safetyStatus, safetyErr := s.beginUpgradeSafety(ctx, body, oldTrack, hasOldLibraryTrack, tmpPath, ext)
	if safetyErr != nil {
		return saveToLibraryResult{}, safetyStatus, safetyErr
	}
	defer safetyRun.Close()
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		// Non-fatal on some filesystems
	}
	if err := os.Rename(tmpPath, absFinal); err != nil {
		return saveToLibraryResult{}, http.StatusInternalServerError, fmt.Errorf("保存文件到目标目录失败: %w", err)
	}
	cleanupTmp = false

	// 5. Incremental single-file scan and upsert into store
	tr, scanErr := scanner.ScanLocalFileWithOptions(targetSrc.ID, targetSrc.Path, absFinal, scanner.ScanOptions{
		AlbumMode:       targetSrc.AlbumMode,
		FilenamePattern: targetSrc.FilenamePattern,
	})
	if scanErr != nil {
		return saveToLibraryResult{}, http.StatusInternalServerError, fmt.Errorf("文件已保存但入库扫描失败: %w", scanErr)
	}
	// Enrich missing or dirty metadata from LX hit info
	metaChanged := false
	if strings.TrimSpace(body.Title) != "" && (tr.Title == "" || tr.Title == baseName || isDirtyAudioTag(tr.Title, baseName)) {
		tr.Title = strings.TrimSpace(body.Title)
		metaChanged = true
	}
	if strings.TrimSpace(body.Artist) != "" && (tr.Artist == "" || tr.Artist == "Unknown Artist" || isDirtyAudioTag(tr.Artist, baseName)) {
		tr.Artist = strings.TrimSpace(body.Artist)
		metaChanged = true
	}
	if albumMode != model.AlbumModeFolder && strings.TrimSpace(body.Album) != "" && (tr.Album == "" || isDirtyAudioTag(tr.Album, baseName)) {
		tr.Album = strings.TrimSpace(body.Album)
		metaChanged = true
	}
	if tr.Duration == 0 && body.Duration > 0 {
		tr.Duration = body.Duration
	}
	if tr.Year == 0 && tagOpt.Year > 0 {
		tr.Year = tagOpt.Year
	}
	tr.Genre = scanner.NormalizeGenre(tr.Genre)
	if tr.Genre == "" && tagOpt.Genre != "" {
		tr.Genre = scanner.NormalizeGenre(tagOpt.Genre)
	}
	if albumMode != model.AlbumModeFolder && tr.Album == "" && tagOpt.Album != "" {
		tr.Album = tagOpt.Album
		metaChanged = true
	}
	if metaChanged {
		tr.ArtistID = scanner.StableID("ar", strings.ToLower(tr.Artist))
		if albumMode != model.AlbumModeFolder && tr.Album != "" {
			tr.AlbumID = scanner.StableID("al", strings.ToLower(tr.Artist)+"|"+strings.ToLower(tr.Album))
		}
	}
	tr.CanonicalKey = store.CanonicalTrackKey(tr.Artist, tr.Title)

	// 6. Optionally fetch and write sidecar .lrc lyrics file alongside the saved audio file
	lyricsSaved := false
	lyricsRelPath := ""
	if err := writeLocalCoverSidecar(absRoot, absTargetDir, tagOpt); err != nil {
		tagOpt.Misses = append(tagOpt.Misses, "封面文件保存失败："+err.Error())
	}
	if saveLyrics {
		lrcRaw := tagOpt.Lyrics
		if strings.TrimSpace(lrcRaw) == "" && !tagOpt.LyricsChecked {
			if cached, ok := lyrics.ReadCached(s.Cfg.DataDir, tr.ID); ok && strings.TrimSpace(cached) != "" {
				lrcRaw = cached
			} else if s.Scraper != nil {
				lrcCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
				if fetched, _, err := s.Scraper.Fetch(lrcCtx, tr); err == nil && strings.TrimSpace(fetched) != "" {
					lrcRaw = fetched
				}
				cancel()
			}
		}
		if strings.TrimSpace(lrcRaw) != "" {
			absLrc, lrcPathErr := filepath.Abs(filepath.Join(absTargetDir, baseName+".lrc"))
			if lrcPathErr == nil && strings.HasPrefix(absLrc, absRoot+string(os.PathSeparator)) {
				if tmpLrc, err := os.CreateTemp(absTargetDir, ".auralis-lrc-*.tmp"); err == nil {
					tmpLrcPath := tmpLrc.Name()
					_, wErr := tmpLrc.WriteString(lrcRaw)
					cErr := tmpLrc.Close()
					if wErr == nil && cErr == nil {
						_ = os.Chmod(tmpLrcPath, 0o644)
						if err := os.Rename(tmpLrcPath, absLrc); err == nil {
							lyricsSaved = true
							tr.HasLyrics = true
							tr.LyricsPath = absLrc
							if rel, err := filepath.Rel(absRoot, absLrc); err == nil {
								lyricsRelPath = filepath.ToSlash(rel)
							}
						} else {
							_ = os.Remove(tmpLrcPath)
						}
					} else {
						_ = os.Remove(tmpLrcPath)
					}
				}
			}
		}
	}

	if !tr.HasCover && len(tagOpt.CoverBody) > 0 {
		if path, err := s.SaveTrackCoverToCache(tr.ID, tagOpt.CoverBody, tagOpt.CoverType); err == nil && path != "" {
			tr.HasCover = true
		}
	}
	if !tr.HasCover && strings.TrimSpace(body.Cover) != "" {
		if s.cacheExternalTrackCover(ctx, tr.ID, body.Cover) {
			tr.HasCover = true
		}
	}
	if !tr.HasCover && strings.TrimSpace(body.Cover) == "" && len(tagOpt.CoverBody) == 0 {
		if s.tryAutoFetchBestCover(ctx, tr) {
			tr.HasCover = true
		}
	}

	if err := s.Store.UpsertTrack(tr); err != nil {
		return saveToLibraryResult{}, http.StatusInternalServerError, fmt.Errorf("写入曲库索引失败: %w", err)
	}
	if hasReplace {
		_ = s.Store.RebindTrackReferences(oldTrackID, oldCanonKey, tr)
		if hasOldLibraryTrack {
			safetyRun.Commit(tr)
			s.cleanupReplacedTrack(ctx, oldTrack, tr, body.KeepCover)
			if updated, err := s.Store.GetTrack(tr.ID); err == nil {
				tr = updated
			}
		}
	}
	relPath, _ := filepath.Rel(absRoot, absFinal)
	return saveToLibraryResult{
		Track:              tr,
		SavedPath:          absFinal,
		RelativePath:       filepath.ToSlash(relPath),
		SourceID:           targetSrc.ID,
		SourceName:         targetSrc.Name,
		Quality:            resolvedQuality,
		Bytes:              written,
		LyricsSaved:        lyricsSaved,
		LyricsRelativePath: lyricsRelPath,
		Notes:              tagOpt.Misses,
	}, http.StatusCreated, nil
}

func sanitizePathSegment(s string) string {
	s = strings.TrimSpace(s)
	replacer := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_", "\r", "", "\n", "")
	s = strings.TrimSpace(replacer.Replace(s))
	s = strings.Trim(s, ".")
	return strings.TrimSpace(s)
}

func sanitizeSubDirParts(subDir string) []string {
	raw := strings.ReplaceAll(strings.TrimSpace(subDir), "\\", "/")
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, "/") {
		p := strings.TrimSpace(part)
		if p == "" || p == "." || p == ".." {
			continue
		}
		p = sanitizePathSegment(p)
		if p != "" && p != "." && p != ".." {
			out = append(out, p)
		}
	}
	return out
}

// nodeAvailable tells the settings UI whether the server can spawn the JS host.
func nodeAvailable() bool { _, err := exec.LookPath("node"); return err == nil }

// cacheExternalTrackCover fetches a validated external cover image URL and saves it
// into <DATA_DIR>/cover_cache/ so freshly downloaded LX tracks have covers immediately.
func (s *Server) cacheExternalTrackCover(ctx context.Context, trackID, coverURL string) bool {
	coverURL = strings.TrimSpace(coverURL)
	if trackID == "" || coverURL == "" {
		return false
	}
	if err := validateExternalCoverURL(coverURL); err != nil {
		return false
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, coverURL, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Auralis cover fetcher)")
	resp, err := s.coverHTTPClient(coverURL, 8*time.Second).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 5*1024*1024))
	if err != nil || len(data) == 0 {
		return false
	}
	ct := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	if !strings.HasPrefix(ct, "image/") {
		ct = strings.ToLower(http.DetectContentType(data))
	}
	if !strings.HasPrefix(ct, "image/") {
		return false
	}
	savedPath, err := s.SaveTrackCoverToCache(trackID, data, ct)
	return err == nil && savedPath != ""
}
