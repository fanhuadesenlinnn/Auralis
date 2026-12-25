package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"openmusic/server/internal/lxsource"
	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
)

type backfillTrackStatus struct {
	JobID    string `json:"jobId"`
	Status   string `json:"status"` // queued | searching | downloading | uploading | done | failed | canceled
	Progress int    `json:"progress"`
	Error    string `json:"error,omitempty"`
}

func (s *Server) buildPlaylistBackfillStatus(tracks []model.Track) map[string]backfillTrackStatus {
	out := make(map[string]backfillTrackStatus)
	hasUnavailable := false
	for _, tr := range tracks {
		if tr.Unavailable {
			hasUnavailable = true
			break
		}
	}
	if !hasUnavailable {
		return out
	}
	jobs := s.Store.ListDownloadJobs(5000)
	// ListDownloadJobs returns newest first; keep the newest job per canonical key.
	byCanon := make(map[string]model.DownloadJob, len(jobs))
	for _, j := range jobs {
		ck := store.CanonicalTrackKey(j.Artist, j.Title)
		if ck == "" {
			continue
		}
		if _, exists := byCanon[ck]; !exists {
			byCanon[ck] = j
		}
	}
	for _, tr := range tracks {
		if !tr.Unavailable {
			continue
		}
		ck := tr.CanonicalKey
		if ck == "" {
			ck = store.CanonicalTrackKey(tr.Artist, tr.Title)
		}
		if ck == "" {
			continue
		}
		if j, ok := byCanon[ck]; ok {
			out[tr.ID] = backfillTrackStatus{
				JobID:    j.ID,
				Status:   j.Status,
				Progress: j.Progress,
				Error:    j.Error,
			}
		}
	}
	return out
}

func (s *Server) handlePlaylistBackfill(w http.ResponseWriter, r *http.Request, playlistID string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensureAdmin(w, r) {
		return
	}
	var body struct {
		SourceID               string   `json:"sourceId"`
		SubDir                 string   `json:"subDir"`
		Quality                string   `json:"quality"`
		Organize               bool     `json:"organize"`
		SaveLyrics             *bool    `json:"saveLyrics"`
		TrackIDs               []string `json:"trackIds"`
		IncludeLosslessUpgrade *bool    `json:"includeLosslessUpgrade"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	saveLyrics := true
	if body.SaveLyrics != nil {
		saveLyrics = *body.SaveLyrics
	}
	var filter map[string]bool
	if len(body.TrackIDs) > 0 {
		filter = make(map[string]bool, len(body.TrackIDs))
		for _, id := range body.TrackIDs {
			if strings.TrimSpace(id) != "" {
				filter[strings.TrimSpace(id)] = true
			}
		}
	}
	includeUpgrade := len(filter) == 0
	if body.IncludeLosslessUpgrade != nil {
		includeUpgrade = *body.IncludeLosslessUpgrade
	}

	// First perform instant local rebind so any already-present tracks are linked before queueing
	// (respecting trackIds filter when provided).
	rebound := 0
	if n, rErr := s.Store.RebindMissingPlaylistTracksForIDs(playlistID, filter); rErr == nil {
		rebound = n
	}

	res, err := s.enqueuePlaylistBackfillEx(
		playlistID,
		strings.TrimSpace(body.SourceID),
		strings.TrimSpace(body.SubDir),
		strings.TrimSpace(body.Quality),
		body.Organize,
		saveLyrics,
		filter,
		includeUpgrade,
	)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "playlist not found"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	resp := map[string]any{
		"rebound":          rebound,
		"queued":           res.Queued,
		"queuedMissing":    res.QueuedMissing,
		"queuedUpgrade":    res.QueuedUpgrade,
		"skipped":          res.Skipped,
		"skippedLocked":    res.SkippedLocked,
		"totalMissing":     res.TotalMissing,
		"totalUpgradeable": res.TotalUpgradeable,
		"jobs":             res.Jobs,
	}
	if res.SkippedLocked > 0 {
		resp["skippedReason"] = errAudioLockedMsg
	}
	writeJSON(w, http.StatusAccepted, resp)
}

type playlistBackfillEnqueueResult struct {
	Queued           int
	QueuedMissing    int
	QueuedUpgrade    int
	Skipped          int
	SkippedLocked    int
	TotalMissing     int
	TotalUpgradeable int
	Jobs             []model.DownloadJob
}

func (s *Server) enqueuePlaylistBackfill(
	playlistID, targetSourceID, subDir, quality string,
	organize, saveLyrics bool,
	trackIDFilter map[string]bool,
) (queued int, skipped int, totalMissing int, jobs []model.DownloadJob, err error) {
	res, err := s.enqueuePlaylistBackfillEx(playlistID, targetSourceID, subDir, quality, organize, saveLyrics, trackIDFilter, false)
	if err != nil {
		return 0, 0, 0, nil, err
	}
	return res.Queued, res.Skipped, res.TotalMissing, res.Jobs, nil
}

func (s *Server) enqueuePlaylistBackfillEx(
	playlistID, targetSourceID, subDir, quality string,
	organize, saveLyrics bool,
	trackIDFilter map[string]bool,
	includeLosslessUpgrade bool,
) (playlistBackfillEnqueueResult, error) {
	var out playlistBackfillEnqueueResult
	_, tracks, err := s.Store.GetPlaylist(playlistID)
	if err != nil {
		return out, err
	}
	extCfg := s.getExtSourcesConfig()
	hasTier1 := s.LX != nil && s.LX.Snapshot().Enabled
	hasTier2 := extCfg.BilibiliEnabled || extCfg.YTMEnabled
	if !hasTier1 && !hasTier2 {
		return out, errors.New("未启用可用的 LX 音源或内置扩展兜底源，请先在设置中启用")
	}
	if quality == "" {
		quality = "flac"
	}

	activeKeys := make(map[string]bool)
	for _, j := range s.Store.ListPendingDownloadJobs() {
		if j.Status == "queued" || j.Status == "searching" || j.Status == "downloading" || j.Status == "uploading" {
			if ck := store.CanonicalTrackKey(j.Artist, j.Title); ck != "" {
				activeKeys[ck] = true
			}
		}
	}

	now := time.Now()
	enqueueOne := func(tr model.Track, losslessOnly, keepCover bool) {
		ck := tr.CanonicalKey
		if ck == "" {
			ck = store.CanonicalTrackKey(tr.Artist, tr.Title)
		}
		if ck != "" && activeKeys[ck] {
			out.Skipped++
			return
		}
		srcID := targetSourceID
		if srcID == "" && !tr.Unavailable && tr.SourceID != "" {
			srcID = tr.SourceID
		}
		jobDur := tr.Duration
		// Guard against corrupt durations (e.g. partial-prefix WebDAV OGG reporting <25s on a >1MB file).
		if jobDur > 0 && jobDur < 25 && tr.Size > 1024*1024 {
			jobDur = 0
		}
		job := model.DownloadJob{
			ID:                newDownloadJobID(),
			Title:             strings.TrimSpace(tr.Title),
			Artist:            strings.TrimSpace(tr.Artist),
			Album:             strings.TrimSpace(tr.Album),
			Quality:           quality,
			SourceID:          srcID,
			SubDir:            subDir,
			Organize:          organize,
			SaveLyrics:        saveLyrics,
			Duration:          jobDur,
			Status:            "queued",
			Progress:          0,
			ReplaceTrackID:    tr.ID,
			ReplacePlaylistID: playlistID,
			LosslessOnly:      losslessOnly,
			KeepCover:         keepCover,
			CreatedAt:         now,
			UpdatedAt:         now,
		}
		saved, saveErr := s.Store.SaveDownloadJob(job)
		if saveErr != nil {
			return
		}
		if s.dlMgr != nil {
			s.dlMgr.Enqueue(saved.ID)
		}
		if ck != "" {
			activeKeys[ck] = true
		}
		out.Queued++
		if losslessOnly {
			out.QueuedUpgrade++
		} else {
			out.QueuedMissing++
		}
		out.Jobs = append(out.Jobs, saved)
	}

	// Pass 1: queue missing tracks first (highest priority)
	for _, tr := range tracks {
		if !tr.Unavailable {
			continue
		}
		if len(trackIDFilter) > 0 && !trackIDFilter[tr.ID] {
			continue
		}
		out.TotalMissing++
		enqueueOne(tr, false, false)
	}

	// Pass 2: optionally queue non-lossless existing tracks for lossless-only upgrade
	if includeLosslessUpgrade {
		for _, tr := range tracks {
			if tr.Unavailable || store.IsLosslessTrack(tr) {
				continue
			}
			if len(trackIDFilter) > 0 && !trackIDFilter[tr.ID] {
				continue
			}
			if tr.AudioLocked {
				out.Skipped++
				out.SkippedLocked++
				continue
			}
			out.TotalUpgradeable++
			enqueueOne(tr, true, tr.HasCover)
		}
	}

	if out.Jobs == nil {
		out.Jobs = []model.DownloadJob{}
	}
	return out, nil
}

func (s *Server) handleLibraryUpgradeLossless(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensureAdmin(w, r) {
		return
	}
	if s.LX == nil || !s.LX.Snapshot().Enabled {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未启用可用的 LX 音源，请先在设置中导入并启用 LX 音源脚本"})
		return
	}
	var body struct {
		MaxBitRate int `json:"maxBitRate"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}

	activeKeys := make(map[string]bool)
	for _, j := range s.Store.ListPendingDownloadJobs() {
		if ck := store.CanonicalTrackKey(j.Artist, j.Title); ck != "" {
			activeKeys[ck] = true
		}
	}

	allTracks := s.Store.ListTracks(model.TrackQuery{})
	queued, skipped, skippedLocked, totalUpgradeable := 0, 0, 0, 0
	now := time.Now()
	for _, tr := range allTracks {
		if tr.Unavailable || store.IsLosslessTrack(tr) {
			continue
		}
		if body.MaxBitRate > 0 && tr.BitRate > body.MaxBitRate {
			continue
		}
		if tr.AudioLocked {
			skipped++
			skippedLocked++
			continue
		}
		totalUpgradeable++
		ck := tr.CanonicalKey
		if ck == "" {
			ck = store.CanonicalTrackKey(tr.Artist, tr.Title)
		}
		if ck != "" && activeKeys[ck] {
			skipped++
			continue
		}
		job := model.DownloadJob{
			ID:             newDownloadJobID(),
			Title:          strings.TrimSpace(tr.Title),
			Artist:         strings.TrimSpace(tr.Artist),
			Album:          strings.TrimSpace(tr.Album),
			Quality:        "flac",
			SourceID:       tr.SourceID,
			SaveLyrics:     true,
			Duration:       tr.Duration,
			Status:         "queued",
			Progress:       0,
			ReplaceTrackID: tr.ID,
			LosslessOnly:   true,
			KeepCover:      tr.HasCover,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		saved, err := s.Store.SaveDownloadJob(job)
		if err != nil {
			continue
		}
		if s.dlMgr != nil {
			s.dlMgr.Enqueue(saved.ID)
		}
		if ck != "" {
			activeKeys[ck] = true
		}
		queued++
	}
	resp := map[string]any{
		"queued":           queued,
		"skipped":          skipped,
		"skippedLocked":    skippedLocked,
		"totalUpgradeable": totalUpgradeable,
	}
	if skippedLocked > 0 {
		resp["skippedReason"] = errAudioLockedMsg
	}
	writeJSON(w, http.StatusAccepted, resp)
}

var reBackfillQueryPunct = regexp.MustCompile(`[《》「」『』\.·•—–]`)

func cleanBackfillSearchQuery(s string) string {
	s = store.TraditionalToSimplified(strings.TrimSpace(s))
	if s == "" {
		return ""
	}
	s = reBackfillQueryPunct.ReplaceAllString(s, " ")
	return strings.Join(strings.Fields(s), " ")
}

func multiArtistFallbackQueries(artist string) []string {
	rawParts := reArtistSplit.Split(strings.TrimSpace(artist), -1)
	var cleanParts []string
	for _, p := range rawParts {
		cp := cleanBackfillSearchQuery(p)
		if cp != "" && !strings.EqualFold(cp, "unknown artist") {
			cleanParts = append(cleanParts, cp)
		}
	}
	if len(cleanParts) < 2 {
		return nil
	}
	var out []string
	seen := make(map[string]bool)
	add := func(s string) {
		key := strings.ToLower(s)
		if s != "" && !seen[key] {
			seen[key] = true
			out = append(out, s)
		}
	}
	// Primary (first) artist
	add(cleanParts[0])
	// Last CJK artist (often the ensemble / primary Chinese performer in classical/world tags)
	for i := len(cleanParts) - 1; i >= 0; i-- {
		if hasCJKChars(cleanParts[i]) {
			add(cleanParts[i])
			break
		}
	}
	return out
}

type scoredLXCandidate struct {
	res           lxsource.SearchResult
	score         float64
	learnedArtist string
}

func lxResultHasLossless(r lxsource.SearchResult) bool {
	if lxMaxQualityRank(r.Qualitys) >= 3 {
		return true
	}
	for _, alt := range r.Alternatives {
		if lxMaxQualityRank(alt.Qualitys) >= 3 {
			return true
		}
	}
	return false
}

// flattenLXDownloadCandidates expands each scored result's merged platform Alternatives
// (QQ/Kuwo/Kugou/NetEase) into a single deduplicated candidate download queue, capped at maxTotal.
func flattenLXDownloadCandidates(ranked []scoredLXCandidate, losslessOnly bool, maxTotal int) []scoredLXCandidate {
	if maxTotal <= 0 {
		maxTotal = 12
	}
	seen := make(map[string]bool, maxTotal)
	out := make([]scoredLXCandidate, 0, maxTotal)
	for _, cand := range ranked {
		variants := make([]lxsource.SearchResult, 0, 1+len(cand.res.Alternatives))
		variants = append(variants, cand.res)
		variants = append(variants, cand.res.Alternatives...)
		if len(variants) > 1 {
			// Keep primary first on ties; prefer higher declared quality among alternatives.
			sort.SliceStable(variants, func(i, j int) bool {
				return lxMaxQualityRank(variants[i].Qualitys) > lxMaxQualityRank(variants[j].Qualitys)
			})
		}
		for _, v := range variants {
			tok := strings.TrimSpace(v.Token)
			if tok == "" || seen[tok] {
				continue
			}
			if losslessOnly && lxMaxQualityRank(v.Qualitys) < 3 {
				continue
			}
			seen[tok] = true
			out = append(out, scoredLXCandidate{
				res:           v,
				score:         cand.score,
				learnedArtist: cand.learnedArtist,
			})
			if len(out) >= maxTotal {
				return out
			}
		}
	}
	return out
}

func (m *downloadManager) runAutoResolveDownload(
	ctx context.Context,
	job *model.DownloadJob,
	baseParams saveToLibraryParams,
	onProgress downloadProgressFunc,
) (saveToLibraryResult, error) {
	hasTier1 := m.srv.LX != nil && m.srv.LX.Snapshot().Enabled
	if job.LosslessOnly && !hasTier1 {
		return saveToLibraryResult{}, errors.New("未启用可用的 LX 音源")
	}
	if job.LosslessOnly && strings.TrimSpace(job.ReplaceTrackID) != "" && m.srv.Store != nil {
		if tr, err := m.srv.Store.GetTrack(strings.TrimSpace(job.ReplaceTrackID)); err == nil && tr.AudioLocked {
			return saveToLibraryResult{}, errAudioLocked
		}
	}
	job.Status = "searching"
	job.Progress = 5
	job.UpdatedAt = time.Now()
	m.saveIfAlive(*job)

	wpt := splitTitleAndIntent(job.Title)
	coreTitle := strings.TrimSpace(wpt.CoreTitle)
	if coreTitle == "" {
		coreTitle = strings.TrimSpace(job.Title)
	}
	if coreTitle == "" {
		return saveToLibraryResult{}, errors.New("曲目名称为空，无法寻源")
	}

	rawArtist := strings.TrimSpace(job.Artist)
	effectiveArtist := rawArtist
	if rawArtist != "" && !strings.EqualFold(rawArtist, "unknown artist") && m.srv.Store != nil {
		if aliased, ok := m.srv.Store.LookupArtistAlias(rawArtist); ok && aliased != "" {
			effectiveArtist = aliased
		}
	}

	cleanTitle := cleanBackfillSearchQuery(coreTitle)
	if cleanTitle == "" {
		cleanTitle = coreTitle
	}
	cleanArtist := ""
	if effectiveArtist != "" && !strings.EqualFold(effectiveArtist, "unknown artist") {
		cleanArtist = cleanBackfillSearchQuery(effectiveArtist)
	}

	var tier1Err error
	if hasTier1 {
		rankResults := func(results []lxsource.SearchResult, artistHint string, allowCrossLang bool) []scoredLXCandidate {
			var out []scoredLXCandidate
			for _, r := range results {
				sc, learned := scoreLXCandidateV2(r, job.Title, artistHint, job.Album, job.Duration, allowCrossLang)
				if sc >= 0.74 {
					out = append(out, scoredLXCandidate{res: r, score: sc, learnedArtist: learned})
				}
			}
			return out
		}

		// Round 1: search Simplified cleaned CoreTitle + effectiveArtist
		query := cleanTitle
		if cleanArtist != "" {
			query = cleanTitle + " " + cleanArtist
		}
		sr := m.srv.LX.Search(ctx, query, "all", 1, 15)
		totalRawHits := len(sr.Results)
		ranked := rankResults(sr.Results, effectiveArtist, false)

		// Round 1b: if Round 1 found nothing and artist lists multiple artists (/ or ,),
		// retry with primary / last CJK artist individually.
		if len(ranked) == 0 && effectiveArtist != "" {
			for _, fallbackArtist := range multiArtistFallbackQueries(effectiveArtist) {
				if ctx.Err() != nil {
					return saveToLibraryResult{}, ctx.Err()
				}
				srSub := m.srv.LX.Search(ctx, cleanTitle+" "+fallbackArtist, "all", 1, 15)
				totalRawHits += len(srSub.Results)
				ranked = rankResults(srSub.Results, effectiveArtist, false)
				if len(ranked) > 0 {
					break
				}
			}
		}

		// Round 2: if still no high-confidence match, search Simplified cleaned CoreTitle alone
		// and allow cross-language Album+Duration anchor matching for Latin artist + CJK title.
		if len(ranked) == 0 && effectiveArtist != "" {
			sr2 := m.srv.LX.Search(ctx, cleanTitle, "all", 1, 20)
			totalRawHits += len(sr2.Results)
			allowCrossLang := isMostlyLatin(rawArtist) && hasCJKChars(coreTitle)
			ranked = rankResults(sr2.Results, effectiveArtist, allowCrossLang)
		}

		if totalRawHits == 0 {
			tier1Err = errors.New("未在已启用的 LX 源中搜到该歌曲")
		} else if len(ranked) == 0 {
			tier1Err = errors.New("未找到高匹配度的 LX 音源结果")
		}

		// In LosslessOnly mode, prioritize candidates (including merged Alternatives) that declare lossless quality;
		// if none declare lossless, return ErrNoLosslessSource immediately without downloading.
		if job.LosslessOnly {
			if len(ranked) == 0 {
				return saveToLibraryResult{}, tier1Err
			}
			var losslessCands []scoredLXCandidate
			for _, c := range ranked {
				if lxResultHasLossless(c.res) {
					losslessCands = append(losslessCands, c)
				}
			}
			if len(losslessCands) == 0 {
				return saveToLibraryResult{}, lxsource.ErrNoLosslessSource
			}
			ranked = losslessCands
		}

		if len(ranked) > 0 {
			sort.Slice(ranked, func(i, j int) bool {
				if math.Abs(ranked[i].score-ranked[j].score) <= 0.04 {
					qi := lxMaxQualityRank(ranked[i].res.Qualitys)
					qj := lxMaxQualityRank(ranked[j].res.Qualitys)
					if qi != qj {
						return qi > qj
					}
				}
				return ranked[i].score > ranked[j].score
			})
			if len(ranked) > 6 {
				ranked = ranked[:6]
			}
			downloadQueue := flattenLXDownloadCandidates(ranked, job.LosslessOnly, 12)

			// Acquire bounded download semaphore for Tier 1 downloads.
			res, allNoLossless, lastErr, ok := func() (saveToLibraryResult, bool, error, bool) {
				if m.dlSem != nil {
					select {
					case m.dlSem <- struct{}{}:
						defer func() { <-m.dlSem }()
					case <-ctx.Done():
						return saveToLibraryResult{}, false, ctx.Err(), false
					}
				}
				var last, lastGateErr error
				allNoLL := job.LosslessOnly && len(downloadQueue) > 0
				for _, cand := range downloadQueue {
					if ctx.Err() != nil {
						return saveToLibraryResult{}, false, ctx.Err(), false
					}
					p := baseParams
					p.Token = cand.res.Token
					p.StrictFingerprint = job.LosslessOnly
					p.StrictMatchTitle = job.Title
					p.StrictMatchArtist = effectiveArtist
					p.StrictMatchDuration = job.Duration
					if p.Cover == "" {
						p.Cover = cand.res.Cover
					}
					if p.Album == "" {
						p.Album = cand.res.AlbumName
					}
					if p.Duration == 0 {
						p.Duration = parseLXIntervalSec(cand.res.Interval)
					}
					r, _, err := m.srv.executeSaveToLibrary(ctx, p, onProgress)
					if err == nil {
						// Learn cross-language artist alias so remaining tracks by the same artist hit Round 1 in 0ms.
						if cand.learnedArtist != "" && rawArtist != "" && m.srv.Store != nil {
							_ = m.srv.Store.SaveArtistAlias(rawArtist, cand.learnedArtist, "auto_anchor")
						}
						// Gentle pacing so bulk playlist backfill doesn't hammer LX endpoints.
						select {
						case <-ctx.Done():
						case <-time.After(150 * time.Millisecond):
						}
						return r, false, nil, true
					}
					if errors.Is(err, errAudioLocked) {
						return saveToLibraryResult{}, false, err, false
					}
					if !errors.Is(err, lxsource.ErrNoLosslessSource) {
						allNoLL = false
					}
					if errors.Is(err, errUpgradeGateRejected) {
						lastGateErr = err
					}
					last = err
				}
				if lastGateErr != nil && (last == nil || errors.Is(last, lxsource.ErrNoLosslessSource)) {
					last = lastGateErr
				}
				return saveToLibraryResult{}, allNoLL, last, false
			}()
			if ok {
				return res, nil
			}
			if ctx.Err() != nil {
				return saveToLibraryResult{}, ctx.Err()
			}
			if allNoLossless {
				return saveToLibraryResult{}, fmt.Errorf("尝试 %d 个 LX 候选均无无损资源：%w", len(downloadQueue), lxsource.ErrNoLosslessSource)
			}
			if lastErr != nil {
				tier1Err = fmt.Errorf("尝试 %d 个 LX 候选均失败：%w", len(downloadQueue), lastErr)
			} else {
				tier1Err = errors.New("未找到可下载的 LX 音频资源")
			}
		}
	} else {
		tier1Err = errors.New("未启用可用的 LX 音源")
	}

	// Tier 2 Fallback: ONLY when !job.LosslessOnly and Tier 1 yielded no downloadable candidate.
	var tier2Err error
	if !job.LosslessOnly {
		res, err := m.tryTier2FallbackDownload(ctx, job, cleanTitle, cleanArtist, effectiveArtist, baseParams, onProgress)
		if err == nil {
			return res, nil
		}
		tier2Err = err
	}

	if tier1Err != nil && tier2Err != nil && !errors.Is(tier2Err, errTier2Disabled) {
		return saveToLibraryResult{}, fmt.Errorf("%v；兜底源失败：%s", tier1Err, conciseBackfillErr(tier2Err))
	}
	if tier1Err != nil {
		return saveToLibraryResult{}, tier1Err
	}
	if tier2Err != nil {
		return saveToLibraryResult{}, tier2Err
	}
	return saveToLibraryResult{}, errors.New("未找到可下载的音频资源")
}

var errTier2Disabled = errors.New("tier 2 fallback sources disabled")

func conciseBackfillErr(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(strings.ReplaceAll(err.Error(), "\n", " "))
	runes := []rune(msg)
	if len(runes) > 180 {
		return string(runes[:180]) + "…"
	}
	return msg
}

func (m *downloadManager) tryTier2FallbackDownload(
	ctx context.Context,
	job *model.DownloadJob,
	cleanTitle, cleanArtist, effectiveArtist string,
	baseParams saveToLibraryParams,
	onProgress downloadProgressFunc,
) (saveToLibraryResult, error) {
	if job.LosslessOnly || m == nil || m.srv == nil {
		return saveToLibraryResult{}, errors.New("tier 2 fallback disabled for lossless-only jobs")
	}
	extCfg := m.srv.getExtSourcesConfig()
	if !extCfg.BilibiliEnabled && !extCfg.YTMEnabled {
		return saveToLibraryResult{}, errTier2Disabled
	}

	query := cleanTitle
	if cleanArtist != "" {
		query = cleanTitle + " " + cleanArtist
	}

	type scoredExt struct {
		hit   extAudioHit
		score float64
	}
	rankExt := func(hits []extAudioHit) []scoredExt {
		var out []scoredExt
		for _, h := range hits {
			sc := scoreExtAudioCandidate(h, job.Title, effectiveArtist, job.Duration)
			if sc >= 0.68 {
				out = append(out, scoredExt{hit: h, score: sc})
			}
		}
		sort.Slice(out, func(i, j int) bool {
			return out[i].score > out[j].score
		})
		if len(out) > 3 {
			out = out[:3]
		}
		return out
	}

	tryDownload := func(rawURL string, headers map[string]string, hit extAudioHit) (saveToLibraryResult, error) {
		if m.dlSem != nil {
			select {
			case m.dlSem <- struct{}{}:
				defer func() { <-m.dlSem }()
			case <-ctx.Done():
				return saveToLibraryResult{}, ctx.Err()
			}
		}
		p := baseParams
		p.Token = hit.Source + ":" + hit.ID
		p.Quality = "128k"
		p.StrictMatchTitle = job.Title
		p.StrictMatchArtist = effectiveArtist
		p.StrictMatchDuration = job.Duration
		if p.Cover == "" {
			p.Cover = hit.Cover
		}
		if p.Album == "" && hit.Album != "" {
			p.Album = hit.Album
		}
		if p.Duration == 0 && hit.Duration > 0 {
			p.Duration = hit.Duration
		}
		res, _, err := m.srv.executeSaveFromExternalURL(ctx, rawURL, headers, p, onProgress)
		return res, err
	}

	var downloadErr error
	var searchErr error
	if extCfg.BilibiliEnabled {
		if hits, err := searchBilibiliAudio(ctx, query, 1, 10); err == nil {
			for _, cand := range rankExt(hits) {
				if ctx.Err() != nil {
					return saveToLibraryResult{}, ctx.Err()
				}
				rawURL, headers, rErr := resolveBilibiliAudioURL(ctx, cand.hit.ID)
				if rErr != nil {
					downloadErr = rErr
					continue
				}
				if res, dErr := tryDownload(rawURL, headers, cand.hit); dErr == nil {
					return res, nil
				} else {
					downloadErr = dErr
				}
			}
		} else {
			searchErr = err
		}
	}

	if extCfg.YTMEnabled {
		triedYTIDs := make(map[string]bool)
		ytAuthFailed := false
		if hits, err := searchYouTubeMusic(ctx, m.srv.overseasHTTPClient(12*time.Second), query, 8); err == nil {
			for _, cand := range rankExt(hits) {
				if ctx.Err() != nil {
					return saveToLibraryResult{}, ctx.Err()
				}
				triedYTIDs[cand.hit.ID] = true
				if res, dErr := tryDownload("https://music.youtube.com/watch?v="+cand.hit.ID, nil, cand.hit); dErr == nil {
					return res, nil
				} else {
					downloadErr = dErr
					if errors.Is(dErr, errYouTubeAuthRequired) {
						ytAuthFailed = true
						break
					}
				}
			}
		} else {
			searchErr = err
		}

		// Only supplement with YouTube Videos if YTM Official Songs yielded no downloadable match
		// and YouTube did not already reject requests with an auth/bot-check failure.
		if ctx.Err() == nil && !ytAuthFailed {
			if videoHits, err := searchYouTubeVideos(ctx, m.srv.overseasHTTPClient(12*time.Second), query, 8); err == nil {
				filtered := make([]extAudioHit, 0, len(videoHits))
				for _, vh := range videoHits {
					if !triedYTIDs[vh.ID] {
						filtered = append(filtered, vh)
					}
				}
				for _, cand := range rankExt(filtered) {
					if ctx.Err() != nil {
						return saveToLibraryResult{}, ctx.Err()
					}
					if res, dErr := tryDownload("https://music.youtube.com/watch?v="+cand.hit.ID, nil, cand.hit); dErr == nil {
						return res, nil
					} else {
						downloadErr = dErr
						if errors.Is(dErr, errYouTubeAuthRequired) {
							break
						}
					}
				}
			} else if searchErr == nil {
				searchErr = err
			}
		}
	}

	if downloadErr != nil {
		return saveToLibraryResult{}, downloadErr
	}
	if searchErr != nil {
		return saveToLibraryResult{}, searchErr
	}
	return saveToLibraryResult{}, errors.New("tier 2 fallback found no matching candidate")
}

// scoreExtAudioCandidate scores a Tier 2 (Bilibili / YouTube Music / YouTube Videos) search hit
// using core title matching, artist/pinyin presence, unwanted-variant filtering, and
// strict duration guardrails (<= 45s diff when target duration known; <= 12 min when unknown).
func scoreExtAudioCandidate(hit extAudioHit, wantTitle, wantArtist string, wantDuration int) float64 {
	if wantDuration > 0 && hit.Duration > 0 {
		diff := hit.Duration - wantDuration
		if diff < 0 {
			diff = -diff
		}
		if diff > 45 {
			return 0
		}
	} else if wantDuration == 0 && hit.Duration > 720 {
		// Reject long compilations / 1-hour loops / full albums (> 12 min) when target duration is unknown.
		return 0
	}

	wpt := splitTitleAndIntent(wantTitle)
	cpt := splitTitleAndIntent(hit.Title)
	coreWant := wpt.CoreTitle
	if coreWant == "" {
		coreWant = strings.TrimSpace(wantTitle)
	}
	tSim := lxTextSim(coreWant, cpt.CoreTitle)
	if rawSim := lxTextSim(wantTitle, hit.Title); rawSim > tSim {
		tSim = rawSim
	}
	normCoreWant := normalizeTitleForMatch(wantTitle)
	normHitTitle := lxNormalize(hit.Title)
	if tSim < 0.72 && normCoreWant != "" && strings.Contains(normHitTitle, normCoreWant) {
		if len([]rune(normCoreWant)) >= 2 {
			tSim = 0.75
		}
	}
	if tSim < 0.55 {
		return 0
	}

	score := tSim * 0.62
	wantArtist = strings.TrimSpace(wantArtist)
	if wantArtist != "" && !strings.EqualFold(wantArtist, "unknown artist") {
		aSim := artistListSimV2(wantArtist, hit.Artist)
		if aSim < 0.72 {
			for _, part := range splitArtists(wantArtist) {
				if len([]rune(part)) >= 2 && strings.Contains(normHitTitle, part) {
					if aSim < 0.72 {
						aSim = 0.72
					}
					break
				}
				if hasCJKChars(part) {
					pyTokens := hanToPinyinTokens(part)
					if len(pyTokens) >= 2 {
						pyPhrase := strings.Join(pyTokens, " ")
						if strings.Contains(" "+normHitTitle+" ", " "+pyPhrase+" ") && aSim < 0.72 {
							aSim = 0.72
							break
						}
					}
				}
			}
		}
		if aSim < 0.45 {
			return 0
		}
		score += aSim * 0.38
	} else {
		score = tSim * 0.85
	}

	lowerWant := strings.ToLower(wantTitle)
	normWant := lxNormalize(wantTitle)
	lowerCand := strings.ToLower(hit.Title)
	for _, bad := range []string{
		"伴奏", "纯音乐", "instrumental", "karaoke", "dj版", "dj ", "翻唱", "cover",
		"铃声", "高潮", "剪辑", "remix", "sped up", "slowed", "0.8x", "1.2x",
		"钢琴版", "吉他版", "口琴", "女声版", "男声版", "烟嗓", "戏腔", "bgm", "和声", "demo", "片段",
		"reaction", "解说", "合集", "1小时", "一小时", "1 hour", "串烧", "歌单", "full album", "全专辑", "教学",
	} {
		if hasUnwantedVariant(lowerCand, normHitTitle, bad) && !hasUnwantedVariant(lowerWant, normWant, bad) {
			score -= 0.35
		}
	}
	if cpt.WantLive != wpt.WantLive {
		if cpt.WantLive {
			score -= 0.12
		} else {
			score -= 0.08
		}
	}

	if wantDuration > 0 && hit.Duration > 0 {
		diff := hit.Duration - wantDuration
		if diff < 0 {
			diff = -diff
		}
		if diff <= 5 {
			score += 0.08
		} else if diff <= 15 {
			score += 0.04
		} else if diff > 30 {
			score -= 0.12
		}
	}
	return math.Max(0, math.Min(1, score))
}

var reArtistSplit = regexp.MustCompile(`(?i)\s*(?:[/,，、&;；]|\b(?:feat\.?|ft\.?|featuring)\b)\s*`)

func splitArtists(s string) []string {
	raw := reArtistSplit.Split(strings.TrimSpace(s), -1)
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, part := range raw {
		norm := lxNormalize(part)
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	return out
}

func isCJKString(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			return true
		}
	}
	return false
}

func lxArtistPartSim(na, nb string) float64 {
	if na == "" || nb == "" {
		return 0
	}
	if na == nb {
		return 1.0
	}
	ra, rb := len([]rune(na)), len([]rune(nb))
	shorter, longer := na, nb
	sLen, lLen := ra, rb
	if sLen > lLen {
		shorter, longer = nb, na
		sLen, lLen = rb, ra
	}
	// Never let a single-CJK-character artist match a different multi-character artist.
	if sLen <= 1 && isCJKString(shorter) {
		return 0
	}
	// Allow exact word/space-bounded alias prefix/contains (e.g. "周杰伦" vs "周杰伦 jay chou").
	if strings.HasPrefix(longer, shorter+" ") || strings.HasSuffix(longer, " "+shorter) || strings.Contains(longer, " "+shorter+" ") {
		return 0.85
	}
	ta, tb := lxTokens(na), lxTokens(nb)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	inter := 0
	for k := range ta {
		if _, ok := tb[k]; ok {
			inter++
		}
	}
	// Eliminate single-CJK-char accidental overlap (e.g. "陈粒" vs "陈奕迅" sharing only "陈").
	if inter <= 1 && isCJKString(na) && isCJKString(nb) {
		return 0
	}
	union := len(ta) + len(tb) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func lxArtistSim(wantArtist, candArtist string) float64 {
	nw := lxNormalize(wantArtist)
	nc := lxNormalize(candArtist)
	if nw == "" || nc == "" {
		return 0
	}
	if nw == nc {
		return 1.0
	}
	wantList := splitArtists(wantArtist)
	candList := splitArtists(candArtist)
	if len(wantList) == 0 || len(candList) == 0 {
		return lxArtistPartSim(nw, nc)
	}
	sumBest := 0.0
	maxBest := 0.0
	for _, w := range wantList {
		best := 0.0
		for _, c := range candList {
			if sim := lxArtistPartSim(w, c); sim > best {
				best = sim
			}
		}
		sumBest += best
		if best > maxBest {
			maxBest = best
		}
	}
	avgBest := sumBest / float64(len(wantList))
	return 0.5*avgBest + 0.5*maxBest
}

var benignVersionPrefixes = []string{
	"live", "remaster", "remastered", "version", "ver", "edit", "radio edit",
	"acoustic", "unplugged", "original", "album version", "single version",
	"studio", "mono", "stereo", "deluxe", "bonus",
	"原版", "完整版", "专辑版", "官方版", "录音室版", "现场版", "纯享版", "纯享",
	"国语", "粤语", "日语", "英文", "重制", "重置",
}

func isBenignVersionSuffix(rest string) bool {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return true
	}
	for _, p := range benignVersionPrefixes {
		if rest == p || strings.HasPrefix(rest, p+" ") {
			return true
		}
	}
	// Allow a 4-digit year suffix like "2023" or "2023 remaster".
	fields := strings.Fields(rest)
	if len(fields) > 0 && len(fields[0]) == 4 {
		if yr, err := strconv.Atoi(fields[0]); err == nil && yr >= 1950 && yr <= 2100 {
			return true
		}
	}
	return false
}

func hasWordToken(norm string, word string) bool {
	for _, f := range strings.Fields(norm) {
		if f == word {
			return true
		}
	}
	return false
}

func hasUnwantedVariant(raw, norm, bad string) bool {
	switch bad {
	case "instrumental", "karaoke", "cover", "remix", "slowed", "bgm", "demo", "live", "reaction":
		return hasWordToken(norm, bad)
	default:
		return strings.Contains(raw, bad) || strings.Contains(norm, bad)
	}
}

func scoreLXCandidate(cand lxsource.SearchResult, wantTitle, wantArtist string, wantDuration int) float64 {
	tSim := lxTextSim(wantTitle, cand.Name)
	if tSim < 0.55 {
		return 0
	}
	score := tSim * 0.62
	wantArtist = strings.TrimSpace(wantArtist)
	if wantArtist != "" && !strings.EqualFold(wantArtist, "unknown artist") {
		aSim := lxArtistSim(wantArtist, cand.Singer)
		if aSim < 0.45 {
			return 0
		}
		score += aSim * 0.38
	} else {
		score = tSim * 0.85
	}

	// Penalize unwanted variants unless explicitly requested in wantTitle.
	lowerWant := strings.ToLower(wantTitle)
	normWant := lxNormalize(wantTitle)
	lowerCand := strings.ToLower(cand.Name)
	normCand := lxNormalize(cand.Name)
	for _, bad := range []string{
		"伴奏", "纯音乐", "instrumental", "karaoke", "dj版", "dj ", "翻唱", "cover",
		"铃声", "高潮", "剪辑", "remix", "sped up", "slowed", "0.8x", "1.2x",
		"钢琴版", "吉他版", "口琴", "女声版", "男声版", "烟嗓", "戏腔", "bgm", "和声", "demo", "片段",
	} {
		if hasUnwantedVariant(lowerCand, normCand, bad) && !hasUnwantedVariant(lowerWant, normWant, bad) {
			score -= 0.35
		}
	}
	if hasUnwantedVariant(lowerCand, normCand, "live") && !hasUnwantedVariant(lowerWant, normWant, "live") {
		score -= 0.12
	}

	if wantDuration > 0 {
		if cd := parseLXIntervalSec(cand.Interval); cd > 0 {
			diff := cd - wantDuration
			if diff < 0 {
				diff = -diff
			}
			if diff > 60 {
				return 0
			}
			if diff <= 5 {
				score += 0.06
			} else if diff > 25 {
				score -= 0.25
			}
		}
	}
	return math.Max(0, math.Min(1, score))
}

func lxMaxQualityRank(quals []string) int {
	best := 0
	for _, q := range quals {
		switch strings.ToLower(strings.TrimSpace(q)) {
		case "flac24bit", "hires":
			if 4 > best {
				best = 4
			}
		case "flac":
			if 3 > best {
				best = 3
			}
		case "320k":
			if 2 > best {
				best = 2
			}
		case "128k":
			if 1 > best {
				best = 1
			}
		}
	}
	return best
}

func parseLXIntervalSec(s string) int {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) == 2 {
		m, err1 := strconv.Atoi(parts[0])
		sec, err2 := strconv.Atoi(parts[1])
		if err1 == nil && err2 == nil {
			return m*60 + sec
		}
	}
	return 0
}

func lxNormalize(s string) string {
	return foldMatchText(s)
}

func lxTextSim(a, b string) float64 {
	na := lxNormalize(a)
	nb := lxNormalize(b)
	if na == "" || nb == "" {
		return 0
	}
	if na == nb {
		return 1.0
	}
	if strings.Contains(na, nb) || strings.Contains(nb, na) {
		ra, rb := len([]rune(na)), len([]rune(nb))
		shorterStr, longerStr := na, nb
		shorter, longer := ra, rb
		if shorter > longer {
			shorter, longer = longer, shorter
			shorterStr, longerStr = nb, na
		}
		allowContains := true
		if shorter <= 3 {
			allowContains = false
			if strings.HasPrefix(longerStr, shorterStr+" ") {
				rest := strings.TrimSpace(longerStr[len(shorterStr)+1:])
				if isBenignVersionSuffix(rest) {
					allowContains = true
				}
			}
		}
		if allowContains && longer > 0 {
			return 0.72 + 0.25*float64(shorter)/float64(longer)
		}
	}
	ta, tb := lxTokens(na), lxTokens(nb)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	inter := 0
	for k := range ta {
		if _, ok := tb[k]; ok {
			inter++
		}
	}
	union := len(ta) + len(tb) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func lxTokens(s string) map[string]struct{} {
	out := make(map[string]struct{})
	for _, part := range strings.Fields(s) {
		hasCJK := false
		for _, r := range part {
			if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
				hasCJK = true
				break
			}
		}
		if hasCJK {
			for _, r := range part {
				out[string(r)] = struct{}{}
			}
		} else {
			out[part] = struct{}{}
		}
	}
	return out
}
