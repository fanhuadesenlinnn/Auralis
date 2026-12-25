package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"openmusic/server/internal/lxsource"
)

const (
	extSourcesMetaKey     = "ext_sources_v1"
	extChromeUA           = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36"
	bilibiliReferer       = "https://www.bilibili.com/"
	bilibiliSearchReferer = "https://search.bilibili.com/"
	bilibiliSearchOrigin  = "https://search.bilibili.com"
)

var (
	bilibiliAPIBase = "https://api.bilibili.com"
	bilibiliWebBase = "https://www.bilibili.com"
	ytmAPIBase      = "https://music.youtube.com"

	reExtHTMLTag      = regexp.MustCompile(`<[^>]*>`)
	reExtDuration     = regexp.MustCompile(`^\d{1,2}:\d{2}(?::\d{2})?$`)
	reYTMVideoID      = regexp.MustCompile(`^[A-Za-z0-9_-]{6,20}$`)
	reGoogleCoverSize = regexp.MustCompile(`=w\d+-h\d+[^\s?#]*`)
)

const (
	ytmSearchParamsSongs  = "EgWKAQIIAWoKEAkQBRAKEAMQBA%3D%3D"
	ytmSearchParamsVideos = "EgWKAQIQAWoKEAkQBRAKEAMQBA%3D%3D"
)

// extSourcesConfig controls built-in Tier 2 fallback sources and metadata enhancers.
type extSourcesConfig struct {
	BilibiliEnabled    bool `json:"bilibiliEnabled"`
	BilibiliSearch     bool `json:"bilibiliSearch"`
	YTMEnabled         bool `json:"ytmEnabled"`
	YTMSearch          bool `json:"ytmSearch"`
	MusicBrainzEnabled bool `json:"musicbrainzEnabled"`
}

func defaultExtSourcesConfig() extSourcesConfig {
	return extSourcesConfig{
		BilibiliEnabled:    true,
		BilibiliSearch:     false,
		YTMEnabled:         true,
		YTMSearch:          false,
		MusicBrainzEnabled: true,
	}
}

func (s *Server) getExtSourcesConfig() extSourcesConfig {
	cfg := defaultExtSourcesConfig()
	if s == nil || s.Store == nil {
		return cfg
	}
	raw, ok := s.Store.GetMeta(extSourcesMetaKey)
	if !ok || strings.TrimSpace(raw) == "" {
		return cfg
	}
	_ = json.Unmarshal([]byte(raw), &cfg)
	return cfg
}

func (s *Server) saveExtSourcesConfig(cfg extSourcesConfig) error {
	if s == nil || s.Store == nil {
		return errors.New("store unavailable")
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.Store.SetMeta(extSourcesMetaKey, string(data))
}

func (s *Server) handleExtSourcesSettings(w http.ResponseWriter, r *http.Request) {
	if !s.ensureAdmin(w, r) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.getExtSourcesConfig())
	case http.MethodPut:
		var patch struct {
			BilibiliEnabled    *bool `json:"bilibiliEnabled"`
			BilibiliSearch     *bool `json:"bilibiliSearch"`
			YTMEnabled         *bool `json:"ytmEnabled"`
			YTMSearch          *bool `json:"ytmSearch"`
			MusicBrainzEnabled *bool `json:"musicbrainzEnabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
			return
		}
		cfg := s.getExtSourcesConfig()
		if patch.BilibiliEnabled != nil {
			cfg.BilibiliEnabled = *patch.BilibiliEnabled
		}
		if patch.BilibiliSearch != nil {
			cfg.BilibiliSearch = *patch.BilibiliSearch
		}
		if patch.YTMEnabled != nil {
			cfg.YTMEnabled = *patch.YTMEnabled
		}
		if patch.YTMSearch != nil {
			cfg.YTMSearch = *patch.YTMSearch
		}
		if patch.MusicBrainzEnabled != nil {
			cfg.MusicBrainzEnabled = *patch.MusicBrainzEnabled
		}
		if err := s.saveExtSourcesConfig(cfg); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, cfg)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// extAudioHit is a normalized audio search hit from a built-in external fallback source.
type extAudioHit struct {
	Source     string // "bili" | "ytm"
	SourceName string // "Bilibili" | "YouTube Music"
	ID         string // bvid or videoId
	Title      string
	Artist     string
	Album      string
	Duration   int // seconds
	Cover      string
}

func (h extAudioHit) toLXSearchResult() lxsource.SearchResult {
	return lxsource.SearchResult{
		Token:      h.Source + ":" + h.ID,
		Name:       h.Title,
		Singer:     h.Artist,
		AlbumName:  h.Album,
		Interval:   formatExtInterval(h.Duration),
		Source:     h.Source,
		SourceName: h.SourceName,
		ScriptID:   "builtin-" + h.Source,
		ScriptName: h.SourceName,
		Cover:      h.Cover,
		Qualitys:   []string{"128k"},
	}
}

func formatExtInterval(sec int) string {
	if sec <= 0 {
		return ""
	}
	m := sec / 60
	s := sec % 60
	return fmt.Sprintf("%02d:%02d", m, s)
}

func parseExtDurationSec(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	parts := strings.Split(raw, ":")
	switch len(parts) {
	case 2:
		m, err1 := strconv.Atoi(parts[0])
		s, err2 := strconv.Atoi(parts[1])
		if err1 == nil && err2 == nil && m >= 0 && s >= 0 {
			return m*60 + s
		}
	case 3:
		h, err1 := strconv.Atoi(parts[0])
		m, err2 := strconv.Atoi(parts[1])
		s, err3 := strconv.Atoi(parts[2])
		if err1 == nil && err2 == nil && err3 == nil && h >= 0 && m >= 0 && s >= 0 {
			return h*3600 + m*60 + s
		}
	}
	return 0
}

func stripExtHTMLTags(s string) string {
	cleaned := reExtHTMLTag.ReplaceAllString(s, "")
	return strings.TrimSpace(html.UnescapeString(cleaned))
}

func normalizeExtCoverURL(u string) string {
	u = strings.TrimSpace(u)
	if strings.HasPrefix(u, "//") {
		return "https:" + u
	}
	return u
}

// upgradeYTMCoverURL rewrites googleusercontent.com =w...-h... size suffixes
// (e.g. =w60-h60-l90-rj, =w120-h120-s-l90-rj) to =w600-h600-l90-rj for crisp square covers.
func upgradeYTMCoverURL(rawURL string) string {
	u := normalizeExtCoverURL(rawURL)
	if u == "" {
		return ""
	}
	parsed, err := url.Parse(u)
	if err != nil {
		return u
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if host != "googleusercontent.com" && !strings.HasSuffix(host, ".googleusercontent.com") {
		return u
	}
	if !reGoogleCoverSize.MatchString(u) {
		return u
	}
	return reGoogleCoverSize.ReplaceAllString(u, "=w600-h600-l90-rj")
}

// --- Bilibili pure-Go session, search & DASH audio stream resolver ---

type biliSession struct {
	mu              sync.Mutex
	client          *http.Client
	buvid3          string
	buvid4          string
	bNut            string
	fetchedAt       time.Time
	lastRefreshAt   time.Time
	ttl             time.Duration
	refreshCooldown time.Duration
}

func newBiliSession() *biliSession {
	return &biliSession{
		client: &http.Client{
			Timeout: 12 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        32,
				MaxIdleConnsPerHost: 16,
				IdleConnTimeout:     90 * time.Second,
			},
		},
		ttl:             12 * time.Hour,
		refreshCooldown: 30 * time.Second,
	}
}

var defaultBiliSession = newBiliSession()

func (s *biliSession) reset() {
	s.mu.Lock()
	s.buvid3 = ""
	s.buvid4 = ""
	s.bNut = ""
	s.fetchedAt = time.Time{}
	s.lastRefreshAt = time.Time{}
	s.mu.Unlock()
}

func (s *biliSession) cookieHeaderLocked() string {
	var parts []string
	if s.buvid3 != "" {
		parts = append(parts, "buvid3="+s.buvid3)
	}
	if s.buvid4 != "" {
		parts = append(parts, "buvid4="+s.buvid4)
	}
	if s.bNut != "" {
		parts = append(parts, "b_nut="+s.bNut)
	}
	return strings.Join(parts, "; ")
}

func (s *biliSession) ensureCookie(ctx context.Context, forceRefresh bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	if !forceRefresh && s.buvid3 != "" && now.Sub(s.fetchedAt) < s.ttl {
		return s.cookieHeaderLocked()
	}
	if forceRefresh && !s.lastRefreshAt.IsZero() && now.Sub(s.lastRefreshAt) < s.refreshCooldown && s.buvid3 != "" {
		return s.cookieHeaderLocked()
	}

	b3, b4, bNut := s.bootstrapCookies(ctx)
	if b3 != "" {
		s.buvid3 = b3
	}
	if b4 != "" {
		s.buvid4 = b4
	}
	if bNut != "" {
		s.bNut = bNut
	}
	s.fetchedAt = time.Now()
	if forceRefresh {
		s.lastRefreshAt = s.fetchedAt
	}
	return s.cookieHeaderLocked()
}

func (s *biliSession) bootstrapCookies(ctx context.Context) (buvid3, buvid4, bNut string) {
	bCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()

	// 1. Fetch buvid3 / buvid4 from finger/spi
	spiURL := strings.TrimRight(bilibiliAPIBase, "/") + "/x/frontend/finger/spi"
	if req, err := http.NewRequestWithContext(bCtx, http.MethodGet, spiURL, nil); err == nil {
		req.Header.Set("User-Agent", extChromeUA)
		req.Header.Set("Referer", bilibiliReferer)
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
		if resp, err := s.client.Do(req); err == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				var spi struct {
					Code int `json:"code"`
					Data struct {
						B3 string `json:"b_3"`
						B4 string `json:"b_4"`
					} `json:"data"`
				}
				if json.Unmarshal(body, &spi) == nil && spi.Code == 0 {
					buvid3 = strings.TrimSpace(spi.Data.B3)
					buvid4 = strings.TrimSpace(spi.Data.B4)
				}
			}
		}
	}

	// 2. Visit www.bilibili.com homepage to harvest Set-Cookie (b_nut / buvid3 / buvid4)
	webURL := strings.TrimRight(bilibiliWebBase, "/") + "/"
	if req, err := http.NewRequestWithContext(bCtx, http.MethodGet, webURL, nil); err == nil {
		req.Header.Set("User-Agent", extChromeUA)
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
		if resp, err := s.client.Do(req); err == nil {
			for _, ck := range resp.Cookies() {
				switch ck.Name {
				case "buvid3":
					if buvid3 == "" && strings.TrimSpace(ck.Value) != "" {
						buvid3 = strings.TrimSpace(ck.Value)
					}
				case "buvid4":
					if buvid4 == "" && strings.TrimSpace(ck.Value) != "" {
						buvid4 = strings.TrimSpace(ck.Value)
					}
				case "b_nut":
					if strings.TrimSpace(ck.Value) != "" {
						bNut = strings.TrimSpace(ck.Value)
					}
				}
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
			_ = resp.Body.Close()
		}
	}
	return buvid3, buvid4, bNut
}

func (s *biliSession) doGETWith412Retry(ctx context.Context, endpoint string) (int, []byte, error) {
	doOnce := func(cookie string) (int, []byte, error) {
		reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("User-Agent", extChromeUA)
		req.Header.Set("Referer", bilibiliSearchReferer)
		req.Header.Set("Origin", bilibiliSearchOrigin)
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
		req.Header.Set("Accept", "application/json")
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		resp, err := s.client.Do(req)
		if err != nil {
			return 0, nil, err
		}
		data, rErr := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
		_ = resp.Body.Close()
		if rErr != nil {
			return resp.StatusCode, nil, rErr
		}
		return resp.StatusCode, data, nil
	}

	cookie := s.ensureCookie(ctx, false)
	status, data, err := doOnce(cookie)
	if err != nil {
		return status, data, err
	}

	needRetry := status == http.StatusPreconditionFailed
	if !needRetry && status >= 200 && status < 300 {
		var codePeek struct {
			Code int `json:"code"`
		}
		if json.Unmarshal(data, &codePeek) == nil && codePeek.Code == -412 {
			needRetry = true
		}
	}
	if needRetry {
		freshCookie := s.ensureCookie(ctx, true)
		status, data, err = doOnce(freshCookie)
	}
	return status, data, err
}

type biliSearchResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Result []struct {
			BVID     string `json:"bvid"`
			Title    string `json:"title"`
			Author   string `json:"author"`
			Duration string `json:"duration"`
			Pic      string `json:"pic"`
		} `json:"result"`
	} `json:"data"`
}

func searchBilibiliAudio(ctx context.Context, query string, page, limit int) ([]extAudioHit, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if page <= 0 {
		page = 1
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	endpoint := fmt.Sprintf("%s/x/web-interface/search/type?search_type=video&keyword=%s&page=%d&page_size=%d",
		strings.TrimRight(bilibiliAPIBase, "/"), url.QueryEscape(query), page, limit)

	status, data, err := defaultBiliSession.doGETWith412Retry(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("bilibili search HTTP %d", status)
	}
	var parsed biliSearchResponse
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, err
	}
	if parsed.Code != 0 {
		return nil, fmt.Errorf("bilibili search error code %d: %s", parsed.Code, parsed.Message)
	}

	hits := make([]extAudioHit, 0, len(parsed.Data.Result))
	for _, item := range parsed.Data.Result {
		bvid := strings.TrimSpace(item.BVID)
		title := stripExtHTMLTags(item.Title)
		if bvid == "" || title == "" {
			continue
		}
		hits = append(hits, extAudioHit{
			Source:     "bili",
			SourceName: "Bilibili",
			ID:         bvid,
			Title:      title,
			Artist:     strings.TrimSpace(item.Author),
			Duration:   parseExtDurationSec(item.Duration),
			Cover:      normalizeExtCoverURL(item.Pic),
		})
		if len(hits) >= limit {
			break
		}
	}
	return hits, nil
}

type biliViewResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		CID   int64 `json:"cid"`
		Pages []struct {
			CID int64 `json:"cid"`
		} `json:"pages"`
	} `json:"data"`
}

type biliPlayURLResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Dash struct {
			Audio []struct {
				ID           int    `json:"id"`
				BaseURL      string `json:"baseUrl"`
				BaseURLSnake string `json:"base_url"`
				Bandwidth    int    `json:"bandwidth"`
			} `json:"audio"`
		} `json:"dash"`
	} `json:"data"`
}

func resolveBilibiliAudioURL(ctx context.Context, bvid string) (string, map[string]string, error) {
	bvid = strings.TrimSpace(bvid)
	if bvid == "" {
		return "", nil, errors.New("bilibili bvid is required")
	}
	base := strings.TrimRight(bilibiliAPIBase, "/")

	// Step 1: fetch cid from x/web-interface/view
	viewURL := fmt.Sprintf("%s/x/web-interface/view?bvid=%s", base, url.QueryEscape(bvid))
	viewStatus, viewBody, err := defaultBiliSession.doGETWith412Retry(ctx, viewURL)
	if err != nil {
		return "", nil, err
	}
	if viewStatus < 200 || viewStatus >= 300 {
		return "", nil, fmt.Errorf("bilibili view HTTP %d", viewStatus)
	}
	var viewParsed biliViewResponse
	if err := json.Unmarshal(viewBody, &viewParsed); err != nil {
		return "", nil, err
	}
	if viewParsed.Code != 0 {
		return "", nil, fmt.Errorf("bilibili view error code %d: %s", viewParsed.Code, viewParsed.Message)
	}
	cid := viewParsed.Data.CID
	if cid == 0 && len(viewParsed.Data.Pages) > 0 {
		cid = viewParsed.Data.Pages[0].CID
	}
	if cid == 0 {
		return "", nil, errors.New("bilibili view returned empty cid")
	}

	// Step 2: fetch DASH audio streams from x/player/playurl
	playURL := fmt.Sprintf("%s/x/player/playurl?bvid=%s&cid=%d&fnval=16", base, url.QueryEscape(bvid), cid)
	playStatus, playBody, err := defaultBiliSession.doGETWith412Retry(ctx, playURL)
	if err != nil {
		return "", nil, err
	}
	if playStatus < 200 || playStatus >= 300 {
		return "", nil, fmt.Errorf("bilibili playurl HTTP %d", playStatus)
	}
	var playParsed biliPlayURLResponse
	if err := json.Unmarshal(playBody, &playParsed); err != nil {
		return "", nil, err
	}
	if playParsed.Code != 0 {
		return "", nil, fmt.Errorf("bilibili playurl error code %d: %s", playParsed.Code, playParsed.Message)
	}

	bestURL := ""
	bestBW := -1
	for _, a := range playParsed.Data.Dash.Audio {
		u := strings.TrimSpace(a.BaseURL)
		if u == "" {
			u = strings.TrimSpace(a.BaseURLSnake)
		}
		if u == "" {
			continue
		}
		if a.Bandwidth > bestBW || bestURL == "" {
			bestBW = a.Bandwidth
			bestURL = u
		}
	}
	if bestURL == "" {
		return "", nil, errors.New("bilibili playurl returned no DASH audio stream")
	}
	headers := map[string]string{
		"Referer":    bilibiliReferer,
		"User-Agent": extChromeUA,
	}
	return bestURL, headers, nil
}

// --- YouTube Music search, continuation pagination & yt-dlp stream resolver ---

type ytmContKey struct {
	query  string
	params string
	page   int
}

type ytmContEntry struct {
	token     string
	expiresAt time.Time
	lastUsed  time.Time
}

type ytmContCache struct {
	mu         sync.Mutex
	entries    map[ytmContKey]ytmContEntry
	maxEntries int
	ttl        time.Duration
}

func newYTMContCache() *ytmContCache {
	return &ytmContCache{
		entries:    make(map[ytmContKey]ytmContEntry),
		maxEntries: 256,
		ttl:        10 * time.Minute,
	}
}

func (c *ytmContCache) get(query, params string, page int) (string, bool) {
	key := ytmContKey{query: strings.ToLower(strings.TrimSpace(query)), params: params, page: page}
	c.mu.Lock()
	defer c.mu.Unlock()
	ent, ok := c.entries[key]
	if !ok {
		return "", false
	}
	now := time.Now()
	if now.After(ent.expiresAt) {
		delete(c.entries, key)
		return "", false
	}
	ent.lastUsed = now
	c.entries[key] = ent
	return ent.token, true
}

func (c *ytmContCache) put(query, params string, page int, token string) {
	token = strings.TrimSpace(token)
	if token == "" {
		return
	}
	key := ytmContKey{query: strings.ToLower(strings.TrimSpace(query)), params: params, page: page}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= c.maxEntries {
		for k, v := range c.entries {
			if now.After(v.expiresAt) {
				delete(c.entries, k)
			}
		}
	}
	for len(c.entries) >= c.maxEntries {
		var oldestKey ytmContKey
		var oldestTime time.Time
		first := true
		for k, v := range c.entries {
			if first || v.lastUsed.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.lastUsed
				first = false
			}
		}
		if first {
			break
		}
		delete(c.entries, oldestKey)
	}
	c.entries[key] = ytmContEntry{
		token:     token,
		expiresAt: now.Add(c.ttl),
		lastUsed:  now,
	}
}

func (c *ytmContCache) clear() {
	c.mu.Lock()
	c.entries = make(map[ytmContKey]ytmContEntry)
	c.mu.Unlock()
}

var defaultYTMContCache = newYTMContCache()

func extractYTMContinuationToken(node any) string {
	switch v := node.(type) {
	case map[string]any:
		if ncd, ok := v["nextContinuationData"].(map[string]any); ok {
			if tok, ok := ncd["continuation"].(string); ok && strings.TrimSpace(tok) != "" {
				return strings.TrimSpace(tok)
			}
		}
		if cc, ok := v["continuationCommand"].(map[string]any); ok {
			if tok, ok := cc["token"].(string); ok && strings.TrimSpace(tok) != "" {
				return strings.TrimSpace(tok)
			}
		}
		for _, child := range v {
			if tok := extractYTMContinuationToken(child); tok != "" {
				return tok
			}
		}
	case []any:
		for _, child := range v {
			if tok := extractYTMContinuationToken(child); tok != "" {
				return tok
			}
		}
	}
	return ""
}

func ytmLocaleForQuery(query string) (hl, gl string) {
	if hasCJKChars(query) {
		return "zh-CN", "TW"
	}
	return "en", "US"
}

func searchYouTubeMusicWithParamsPage(ctx context.Context, client *http.Client, query string, page, limit int, params, sourceName string) ([]extAudioHit, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if page <= 0 {
		page = 1
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}

	hl, gl := ytmLocaleForQuery(query)
	payload := map[string]any{
		"context": map[string]any{
			"client": map[string]any{
				"clientName":    "WEB_REMIX",
				"clientVersion": "1.20241201.01.00",
				"hl":            hl,
				"gl":            gl,
			},
		},
	}
	if page >= 2 {
		contTok, ok := defaultYTMContCache.get(query, params, page)
		if !ok || contTok == "" {
			return nil, nil
		}
		payload["continuation"] = contTok
	} else {
		payload["query"] = query
		if strings.TrimSpace(params) != "" {
			payload["params"] = params
		}
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	endpoint := strings.TrimRight(ytmAPIBase, "/") + "/youtubei/v1/search?prettyPrint=false"
	reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", extChromeUA)
	req.Header.Set("Origin", "https://music.youtube.com")
	req.Header.Set("Referer", "https://music.youtube.com/")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("youtube music search HTTP %d", resp.StatusCode)
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, err
	}
	var root any
	if err := json.Unmarshal(bodyBytes, &root); err != nil {
		return nil, err
	}

	if nextTok := extractYTMContinuationToken(root); nextTok != "" {
		defaultYTMContCache.put(query, params, page+1, nextTok)
	}

	if strings.TrimSpace(sourceName) == "" {
		sourceName = "YouTube Music"
	}
	var hits []extAudioHit
	seen := make(map[string]bool)
	extractYTMHitsWithSource(root, &hits, seen, limit, sourceName)
	return hits, nil
}

func searchYouTubeMusicWithParams(ctx context.Context, client *http.Client, query string, limit int, params, sourceName string) ([]extAudioHit, error) {
	return searchYouTubeMusicWithParamsPage(ctx, client, query, 1, limit, params, sourceName)
}

func searchYouTubeMusic(ctx context.Context, client *http.Client, query string, limit int) ([]extAudioHit, error) {
	return searchYouTubeMusicWithParamsPage(ctx, client, query, 1, limit, ytmSearchParamsSongs, "YouTube Music")
}

// searchYouTubeVideos queries YouTube's innertube search using the Videos filter
// so regular YouTube music uploads (live/indie/lossless-rip videos missing from official Songs)
// are also discoverable without spawning yt-dlp.
func searchYouTubeVideos(ctx context.Context, client *http.Client, query string, limit int) ([]extAudioHit, error) {
	return searchYouTubeMusicWithParamsPage(ctx, client, query, 1, limit, ytmSearchParamsVideos, "YouTube")
}

// searchYouTubeCombinedPage queries YouTube Music Official Songs and YouTube Videos
// for the requested page (using innertube continuation tokens for page >= 2),
// deduplicated by videoId (Songs always kept first).
func searchYouTubeCombinedPage(ctx context.Context, client *http.Client, query string, page, limit int) ([]extAudioHit, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if page <= 0 {
		page = 1
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}

	var (
		wg        sync.WaitGroup
		songs     []extAudioHit
		songsErr  error
		videos    []extAudioHit
		videosErr error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		songs, songsErr = searchYouTubeMusicWithParamsPage(ctx, client, query, page, limit, ytmSearchParamsSongs, "YouTube Music")
	}()
	go func() {
		defer wg.Done()
		videos, videosErr = searchYouTubeMusicWithParamsPage(ctx, client, query, page, limit, ytmSearchParamsVideos, "YouTube")
	}()
	wg.Wait()

	if songsErr != nil && videosErr != nil {
		return nil, songsErr
	}

	seen := make(map[string]bool, limit)
	out := make([]extAudioHit, 0, limit)

	// Reserve a slice of slots for unique video hits when both sources returned results,
	// while still keeping Songs first and filling remaining capacity from either pool.
	songsCap := limit
	if len(videos) > 0 && limit >= 3 {
		reserveVideos := limit / 3
		if reserveVideos < 2 {
			reserveVideos = 2
		}
		if reserveVideos > len(videos) {
			reserveVideos = len(videos)
		}
		songsCap = limit - reserveVideos
	}

	var overflowSongs []extAudioHit
	for _, h := range songs {
		if seen[h.ID] {
			continue
		}
		if len(out) < songsCap {
			seen[h.ID] = true
			out = append(out, h)
		} else {
			overflowSongs = append(overflowSongs, h)
		}
	}
	for _, h := range videos {
		if len(out) >= limit {
			break
		}
		if seen[h.ID] {
			continue
		}
		seen[h.ID] = true
		out = append(out, h)
	}
	for _, h := range overflowSongs {
		if len(out) >= limit {
			break
		}
		if seen[h.ID] {
			continue
		}
		seen[h.ID] = true
		out = append(out, h)
	}
	return out, nil
}

// searchYouTubeCombined queries YouTube Music Official Songs first and supplements with
// YouTube Videos, deduplicated by videoId (Songs always kept first).
func searchYouTubeCombined(ctx context.Context, client *http.Client, query string, limit int) ([]extAudioHit, error) {
	return searchYouTubeCombinedPage(ctx, client, query, 1, limit)
}

func extractYTMHits(node any, out *[]extAudioHit, seen map[string]bool, limit int) {
	extractYTMHitsWithSource(node, out, seen, limit, "YouTube Music")
}

func extractYTMHitsWithSource(node any, out *[]extAudioHit, seen map[string]bool, limit int, sourceName string) {
	if len(*out) >= limit || node == nil {
		return
	}
	switch v := node.(type) {
	case map[string]any:
		if item, ok := v["musicResponsiveListItemRenderer"].(map[string]any); ok {
			if hit, ok := parseYTMResponsiveItem(item); ok && !seen[hit.ID] {
				if sourceName != "" {
					hit.SourceName = sourceName
				}
				seen[hit.ID] = true
				*out = append(*out, hit)
				if len(*out) >= limit {
					return
				}
			}
		}
		if item, ok := v["videoRenderer"].(map[string]any); ok {
			if hit, ok := parseYTVideoRenderer(item, sourceName); ok && !seen[hit.ID] {
				seen[hit.ID] = true
				*out = append(*out, hit)
				if len(*out) >= limit {
					return
				}
			}
		}
		for _, child := range v {
			extractYTMHitsWithSource(child, out, seen, limit, sourceName)
			if len(*out) >= limit {
				return
			}
		}
	case []any:
		for _, child := range v {
			extractYTMHitsWithSource(child, out, seen, limit, sourceName)
			if len(*out) >= limit {
				return
			}
		}
	}
}

func parseYTVideoRenderer(item map[string]any, sourceName string) (extAudioHit, bool) {
	videoID := strings.TrimSpace(findNestedString(item, "videoId"))
	if !reYTMVideoID.MatchString(videoID) {
		return extAudioHit{}, false
	}
	title := ""
	if runs, ok := findNestedSlice(item, "title", "runs"); ok {
		var sb strings.Builder
		for _, r := range runs {
			if rm, ok := r.(map[string]any); ok {
				if t, ok := rm["text"].(string); ok {
					sb.WriteString(t)
				}
			}
		}
		title = strings.TrimSpace(sb.String())
	}
	if title == "" {
		title = strings.TrimSpace(findNestedString(item, "title", "simpleText"))
	}
	if title == "" {
		return extAudioHit{}, false
	}
	artist := ""
	for _, ownerKey := range []string{"ownerText", "longBylineText", "shortBylineText"} {
		if runs, ok := findNestedSlice(item, ownerKey, "runs"); ok && len(runs) > 0 {
			if rm, ok := runs[0].(map[string]any); ok {
				if t, ok := rm["text"].(string); ok && strings.TrimSpace(t) != "" {
					artist = strings.TrimSpace(t)
					break
				}
			}
		}
	}
	durSec := parseExtDurationSec(findNestedString(item, "lengthText", "simpleText"))
	cover := ""
	if thumbs, ok := findNestedSlice(item, "thumbnail", "thumbnails"); ok && len(thumbs) > 0 {
		if last, ok := thumbs[len(thumbs)-1].(map[string]any); ok {
			if u, ok := last["url"].(string); ok {
				cover = upgradeYTMCoverURL(u)
			}
		}
	}
	if strings.TrimSpace(sourceName) == "" {
		sourceName = "YouTube"
	}
	return extAudioHit{
		Source:     "ytm",
		SourceName: sourceName,
		ID:         videoID,
		Title:      title,
		Artist:     artist,
		Duration:   durSec,
		Cover:      cover,
	}, true
}

func parseYTMResponsiveItem(item map[string]any) (extAudioHit, bool) {
	videoID := findNestedString(item, "playlistItemData", "videoId")
	if videoID == "" {
		videoID = findNestedString(item, "overlay", "musicItemThumbnailOverlayRenderer", "content", "musicPlayButtonRenderer", "playNavigationEndpoint", "watchEndpoint", "videoId")
	}
	if videoID == "" {
		videoID = findVideoIDInMap(item)
	}
	videoID = strings.TrimSpace(videoID)
	if !reYTMVideoID.MatchString(videoID) {
		return extAudioHit{}, false
	}

	cols, _ := item["flexColumns"].([]any)
	title := ""
	artist := ""
	album := ""
	durSec := 0

	if len(cols) > 0 {
		runs := extractYTMFlexRuns(cols[0])
		if len(runs) > 0 {
			title = strings.TrimSpace(runs[0])
		}
	}
	if len(cols) > 1 {
		runs := extractYTMFlexRuns(cols[1])
		var metaParts []string
		for _, r := range runs {
			t := strings.TrimSpace(r)
			if t == "" || t == "•" || t == "·" || t == "Song" || t == "Video" || t == "歌曲" || t == "视频" || t == "影片" || t == "单曲" || t == "單曲" {
				continue
			}
			if reExtDuration.MatchString(t) {
				durSec = parseExtDurationSec(t)
				continue
			}
			lower := strings.ToLower(t)
			if strings.Contains(lower, "views") || strings.Contains(lower, "plays") || strings.Contains(t, "次播放") || strings.Contains(t, "次观看") || strings.Contains(t, "次觀看") {
				continue
			}
			metaParts = append(metaParts, t)
		}
		if len(metaParts) > 0 {
			artist = metaParts[0]
		}
		if len(metaParts) > 1 {
			album = metaParts[1]
		}
	}
	if title == "" {
		return extAudioHit{}, false
	}

	cover := ""
	if thumbs, ok := findNestedSlice(item, "thumbnail", "musicThumbnailRenderer", "thumbnail", "thumbnails"); ok && len(thumbs) > 0 {
		if last, ok := thumbs[len(thumbs)-1].(map[string]any); ok {
			if u, ok := last["url"].(string); ok {
				cover = upgradeYTMCoverURL(u)
			}
		}
	}

	return extAudioHit{
		Source:     "ytm",
		SourceName: "YouTube Music",
		ID:         videoID,
		Title:      title,
		Artist:     artist,
		Album:      album,
		Duration:   durSec,
		Cover:      cover,
	}, true
}

func extractYTMFlexRuns(col any) []string {
	m, ok := col.(map[string]any)
	if !ok {
		return nil
	}
	runs, ok := findNestedSlice(m, "musicResponsiveListItemFlexColumnRenderer", "text", "runs")
	if !ok {
		return nil
	}
	out := make([]string, 0, len(runs))
	for _, r := range runs {
		if rm, ok := r.(map[string]any); ok {
			if t, ok := rm["text"].(string); ok {
				out = append(out, t)
			}
		}
	}
	return out
}

func findNestedString(m map[string]any, keys ...string) string {
	var cur any = m
	for _, k := range keys {
		cm, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = cm[k]
	}
	s, _ := cur.(string)
	return s
}

func findNestedSlice(m map[string]any, keys ...string) ([]any, bool) {
	var cur any = m
	for _, k := range keys {
		cm, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur = cm[k]
	}
	sl, ok := cur.([]any)
	return sl, ok
}

func findVideoIDInMap(node any) string {
	switch v := node.(type) {
	case map[string]any:
		if id, ok := v["videoId"].(string); ok && reYTMVideoID.MatchString(strings.TrimSpace(id)) {
			return strings.TrimSpace(id)
		}
		for _, child := range v {
			if id := findVideoIDInMap(child); id != "" {
				return id
			}
		}
	case []any:
		for _, child := range v {
			if id := findVideoIDInMap(child); id != "" {
				return id
			}
		}
	}
	return ""
}

func resolveYouTubeAudioURL(ctx context.Context, videoID, proxyURL string) (string, error) {
	videoID = strings.TrimSpace(videoID)
	if !reYTMVideoID.MatchString(videoID) {
		return "", errors.New("invalid YouTube videoId")
	}
	ytdlpPath, err := exec.LookPath("yt-dlp")
	if err != nil {
		return "", errors.New("yt-dlp 未安装或不在 PATH 中，无法解析 YouTube Music 音频流")
	}
	release, err := acquireSem(ctx, ytdlpSem)
	if err != nil {
		return "", fmt.Errorf("yt-dlp 并发队列等待取消: %w", err)
	}
	defer release()

	args := []string{"-f", "bestaudio", "-g", "--no-playlist", "--no-warnings"}
	proxyURL = strings.TrimSpace(proxyURL)
	if proxyURL != "" {
		if _, pErr := validateProxyURL(proxyURL); pErr == nil {
			args = append(args, "--proxy", proxyURL)
		}
	}
	args = append(args, "https://music.youtube.com/watch?v="+videoID)

	cmdCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	out, _, err := runCmdWithPgid(cmdCtx, ytdlpPath, args...)
	if err != nil {
		return "", fmt.Errorf("yt-dlp 解析 YouTube Music 失败: %w", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		u := strings.TrimSpace(line)
		if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") {
			return u, nil
		}
	}
	return "", errors.New("yt-dlp 未返回有效的音频直链")
}

// --- In-memory stream ticket store for external sources (Bilibili / YTM) ---

type extStreamTicket struct {
	URL              string
	Name             string
	Headers          map[string]string
	UseOverseasProxy bool
	YtdlpVideoID     string
	CreatedAt        time.Time
}

const (
	extTicketsMaxEntries = 500
	extTicketsTTL        = 30 * time.Minute
)

var (
	extTicketsMu sync.Mutex
	extTickets   = make(map[string]extStreamTicket)
)

func putYtdlpStreamTicket(videoID, name string) string {
	tok := putExtStreamTicket("https://music.youtube.com/watch?v="+videoID, name, map[string]string{"User-Agent": extChromeUA}, true)
	extTicketsMu.Lock()
	t := extTickets[tok]
	t.YtdlpVideoID = videoID
	extTickets[tok] = t
	extTicketsMu.Unlock()
	return tok
}

func putExtStreamTicket(rawURL, name string, headers map[string]string, useProxy bool) string {
	var buf [12]byte
	_, _ = rand.Read(buf[:])
	tok := "ext_" + hex.EncodeToString(buf[:])
	now := time.Now()
	hdrCopy := make(map[string]string, len(headers))
	for k, v := range headers {
		hdrCopy[k] = v
	}

	extTicketsMu.Lock()
	defer extTicketsMu.Unlock()
	if len(extTickets) >= extTicketsMaxEntries {
		for k, v := range extTickets {
			if now.Sub(v.CreatedAt) > extTicketsTTL {
				delete(extTickets, k)
			}
		}
	}
	for len(extTickets) >= extTicketsMaxEntries {
		oldestKey := ""
		var oldestTime time.Time
		for k, v := range extTickets {
			if oldestKey == "" || v.CreatedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.CreatedAt
			}
		}
		if oldestKey == "" {
			break
		}
		delete(extTickets, oldestKey)
	}
	extTickets[tok] = extStreamTicket{
		URL:              rawURL,
		Name:             name,
		Headers:          hdrCopy,
		UseOverseasProxy: useProxy,
		CreatedAt:        now,
	}
	return tok
}

func getExtStreamTicket(tok string) (extStreamTicket, bool) {
	if !strings.HasPrefix(tok, "ext_") {
		return extStreamTicket{}, false
	}
	extTicketsMu.Lock()
	defer extTicketsMu.Unlock()
	t, ok := extTickets[tok]
	if !ok {
		return extStreamTicket{}, false
	}
	if time.Since(t.CreatedAt) > extTicketsTTL {
		delete(extTickets, tok)
		return extStreamTicket{}, false
	}
	return t, true
}

func (s *Server) extDownloadHTTPClient(useOverseasProxy bool) *http.Client {
	if !useOverseasProxy {
		return lxStreamHTTPClient
	}
	proxyRaw := s.getOutboundProxyRaw()
	u, err := validateProxyURL(proxyRaw)
	if err != nil || u == nil {
		return lxStreamHTTPClient
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyURL(u),
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       90 * time.Second,
	}
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("stopped after 10 redirects")
			}
			return lxsource.ValidateExternalAudioURL(req.URL.String())
		},
	}
}
