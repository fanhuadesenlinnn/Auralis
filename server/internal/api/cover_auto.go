package api

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
)

type scoredCoverCandidate struct {
	URL   string
	Score float64
}

var coverCompilationTokens = []string{
	"精选", "精選", "合辑", "合輯", "合集", "串烧", "串燒", "翻唱", "抖音", "热门", "熱門",
	"greatest hits", "best of", "collection", "anthology", "essential", "various artists",
}

// scoreCoverCandidate evaluates how closely a cover art candidate matches a target track,
// strongly preferring exact album releases over generic compilations or covers.
func scoreCoverCandidate(wantTitle, wantArtist, wantAlbum string, wantDur int, candTitle, candArtist, candAlbum string, candDur int, baseConf float64) float64 {
	wpt := splitTitleAndIntent(wantTitle)
	cpt := splitTitleAndIntent(candTitle)
	tSim := lxTextSim(wpt.CoreTitle, cpt.CoreTitle)
	if rawSim := lxTextSim(wantTitle, candTitle); rawSim > tSim {
		tSim = rawSim
	}
	if tSim < 0.50 {
		return 0
	}

	wantArtistClean := strings.TrimSpace(wantArtist)
	aSim := 0.0
	if wantArtistClean != "" && !strings.EqualFold(wantArtistClean, "unknown artist") {
		aSim = artistListSimV2(wantArtistClean, candArtist)
		if aSim < 0.45 {
			return 0
		}
	} else {
		aSim = 0.75
	}

	score := tSim*0.48 + aSim*0.34
	if baseConf > 0 {
		score = score*0.75 + baseConf*0.25
	}

	wantAlbumClean := strings.TrimSpace(wantAlbum)
	candAlbumClean := strings.TrimSpace(candAlbum)
	if wantAlbumClean != "" && candAlbumClean != "" {
		alSim := lxTextSim(wantAlbumClean, candAlbumClean)
		if alSim >= 0.70 {
			score += 0.18
		} else if alSim >= 0.45 {
			score += 0.08
		}
	}

	// Penalize generic compilation/greatest-hits covers unless the target album itself is one.
	normWantAlb := store.NormalizeSearchText(wantAlbumClean)
	normCandAlb := store.NormalizeSearchText(candAlbumClean)
	for _, tok := range coverCompilationTokens {
		nt := store.NormalizeSearchText(tok)
		if nt != "" && strings.Contains(normCandAlb, nt) && !strings.Contains(normWantAlb, nt) {
			score -= 0.16
			break
		}
	}

	if wantDur > 0 && candDur > 0 {
		diff := wantDur - candDur
		if diff < 0 {
			diff = -diff
		}
		if diff <= 5 {
			score += 0.06
		} else if diff > 45 {
			score -= 0.12
		}
	}
	return math.Max(0, math.Min(1, score))
}

func validateCoverImageBytes(data []byte) bool {
	if len(data) < 1024 {
		return false
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		if cfg.Width < 200 || cfg.Height < 200 {
			return false
		}
	}
	return true
}

const maxAutoCoverBytes = 6 * 1024 * 1024

func (s *Server) autoCoverHTTPClient(rawURL string, timeout time.Duration) *http.Client {
	if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil {
		h := strings.ToLower(strings.TrimSpace(u.Hostname()))
		if h == "coverartarchive.org" || strings.HasSuffix(h, ".coverartarchive.org") ||
			h == "archive.org" || strings.HasSuffix(h, ".archive.org") ||
			h == "musicbrainz.org" || strings.HasSuffix(h, ".musicbrainz.org") {
			base := s.overseasHTTPClient(timeout)
			cp := *base
			cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return http.ErrUseLastResponse
				}
				return validateExternalCoverURL(req.URL.String())
			}
			return &cp
		}
	}
	return s.coverHTTPClient(rawURL, timeout)
}

func (s *Server) fetchAndPersistTrackCover(ctx context.Context, trackID, coverURL string) bool {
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
	resp, err := s.autoCoverHTTPClient(coverURL, 8*time.Second).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAutoCoverBytes+1))
	if err != nil || len(data) > maxAutoCoverBytes || !validateCoverImageBytes(data) {
		return false
	}
	ct := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	if !strings.HasPrefix(ct, "image/") {
		ct = strings.ToLower(http.DetectContentType(data))
	}
	if !strings.HasPrefix(ct, "image/") {
		return false
	}
	ext, ok := detectCoverImageExt(data)
	if !ok {
		ext = ".jpg"
	}
	savedPath, err := s.saveCustomCoverFile(trackID, data, ext)
	if err != nil || savedPath == "" {
		// Fallback to cover cache if custom_covers write fails
		cachedPath, cErr := s.SaveTrackCoverToCache(trackID, data, ct)
		return cErr == nil && cachedPath != ""
	}
	_, _ = s.Store.SaveTrackOverride(model.TrackOverride{
		TrackID:   trackID,
		CoverPath: &savedPath,
	})
	s.invalidateCoverCache(trackID)
	return true
}

// tryAutoFetchBestCover finds the closest high-resolution cover for a track using:
// Tier 1: Same-album local cover reuse (zero network latency, consistent album art)
// Tier 2: Dual-channel scored search across iTunes/Apple Music (600x600) + LX 5 platforms
// Tier 3: Image dimension & integrity validation + persistent custom cover storage.
func (s *Server) tryAutoFetchBestCover(ctx context.Context, tr model.Track) bool {
	if strings.TrimSpace(tr.Title) == "" || strings.TrimSpace(tr.ID) == "" {
		return false
	}

	// Tier 1: Reuse cover from a sibling track in the same album if available.
	if strings.TrimSpace(tr.Album) != "" && tr.AlbumID != "" {
		peers := s.Store.ListTracks(model.TrackQuery{AlbumID: tr.AlbumID})
		for _, p := range peers {
			if p.ID != tr.ID && p.HasCover && strings.TrimSpace(p.CoverPath) != "" {
				cp := strings.TrimSpace(p.CoverPath)
				if _, err := s.Store.SaveTrackOverride(model.TrackOverride{
					TrackID:   tr.ID,
					CoverPath: &cp,
				}); err == nil {
					s.invalidateCoverCache(tr.ID)
					return true
				}
			}
		}
	}

	lookupCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	coreTitle := splitTitleAndIntent(tr.Title).CoreTitle
	if coreTitle == "" {
		coreTitle = strings.TrimSpace(tr.Title)
	}

	var cands []scoredCoverCandidate
	seenURL := make(map[string]bool)
	addCand := func(u string, sc float64) {
		u = strings.TrimSpace(u)
		if u == "" || sc < 0.68 || seenURL[u] {
			return
		}
		seenURL[u] = true
		cands = append(cands, scoredCoverCandidate{URL: u, Score: sc})
	}

	// Tier 2a: Apple Music / iTunes Search (high-res 600x600)
	if matches, err := s.getEnricher().Lookup(lookupCtx, coreTitle, tr.Artist); err == nil {
		for _, m := range matches {
			if strings.TrimSpace(m.CoverURL) == "" {
				continue
			}
			sc := scoreCoverCandidate(tr.Title, tr.Artist, tr.Album, tr.Duration, m.Title, m.Artist, m.Album, 0, m.Confidence)
			addCand(m.CoverURL, sc)
		}
	}

	// Tier 2b: LX 5-platform metadata cover search (covers domestic indie/OST/live tracks missing from iTunes)
	if s.LX != nil && s.LX.Snapshot().Enabled {
		q := coreTitle
		if strings.TrimSpace(tr.Artist) != "" && !strings.EqualFold(strings.TrimSpace(tr.Artist), "unknown artist") {
			q = coreTitle + " " + strings.TrimSpace(tr.Artist)
		}
		sr := s.LX.Search(lookupCtx, q, "all", 1, 10)
		for _, r := range sr.Results {
			if strings.TrimSpace(r.Cover) == "" {
				continue
			}
			sc := scoreCoverCandidate(tr.Title, tr.Artist, tr.Album, tr.Duration, r.Name, r.Singer, r.AlbumName, parseLXIntervalSec(r.Interval), 0)
			addCand(r.Cover, sc)
		}
	}

	// Tier 2c: YouTube Music square covers (600x600 upgraded) for tracks missing from iTunes/LX
	extCfg := s.getExtSourcesConfig()
	if extCfg.YTMEnabled {
		bestSoFar := 0.0
		for _, c := range cands {
			if c.Score > bestSoFar {
				bestSoFar = c.Score
			}
		}
		if bestSoFar < 0.88 {
			q := coreTitle
			if strings.TrimSpace(tr.Artist) != "" && !strings.EqualFold(strings.TrimSpace(tr.Artist), "unknown artist") {
				q = coreTitle + " " + strings.TrimSpace(tr.Artist)
			}
			ytmCtx, ytmCancel := context.WithTimeout(lookupCtx, 6*time.Second)
			hits, err := searchYouTubeMusic(ytmCtx, s.overseasHTTPClient(6*time.Second), q, 6)
			ytmCancel()
			if err == nil {
				for _, h := range hits {
					u := upgradeYTMCoverURL(h.Cover)
					if u == "" {
						continue
					}
					sc := scoreCoverCandidate(tr.Title, tr.Artist, tr.Album, tr.Duration, h.Title, h.Artist, h.Album, h.Duration, 0)
					addCand(u, sc)
				}
			}
		}
	}

	// Tier 2d: MusicBrainz + Cover Art Archive (500px lightweight cover)
	if extCfg.MusicBrainzEnabled {
		bestSoFar := 0.0
		for _, c := range cands {
			if c.Score > bestSoFar {
				bestSoFar = c.Score
			}
		}
		if bestSoFar < 0.88 {
			if mbURL, mbAlbum, ok := lookupMusicBrainzCover(lookupCtx, s.overseasHTTPClient(8*time.Second), coreTitle, tr.Artist, tr.Album); ok {
				sc := scoreCoverCandidate(tr.Title, tr.Artist, tr.Album, tr.Duration, coreTitle, tr.Artist, mbAlbum, tr.Duration, 0.85)
				if sc < 0.72 {
					sc = 0.72
				}
				addCand(mbURL, sc)
			}
		}
	}

	if len(cands) == 0 {
		return false
	}
	sort.Slice(cands, func(i, j int) bool {
		return cands[i].Score > cands[j].Score
	})
	for i := 0; i < len(cands) && i < 3; i++ {
		if s.fetchAndPersistTrackCover(lookupCtx, tr.ID, cands[i].URL) {
			return true
		}
	}
	return false
}

func (s *Server) handleEnrichMissingCovers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensureAdmin(w, r) {
		return
	}
	var body struct {
		Limit int  `json:"limit"`
		Async bool `json:"async"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}

	all := s.Store.ListTracks(model.TrackQuery{})
	var missing []model.Track
	for _, tr := range all {
		if !tr.Unavailable && !tr.HasCover && strings.TrimSpace(tr.Title) != "" {
			missing = append(missing, tr)
		}
	}
	totalMissing := len(missing)
	if totalMissing == 0 {
		removed := s.cleanOrphanCovers()
		writeJSON(w, http.StatusOK, map[string]any{
			"started":       false,
			"checked":       0,
			"updated":       0,
			"remaining":     0,
			"totalMissing":  0,
			"orphansCleaned": removed,
		})
		return
	}

	// Default to full background async mode when async=true or limit is omitted.
	if body.Async || body.Limit == 0 {
		runner := s.getMaintRunner()
		if !runner.tryStart("covers", totalMissing, "正在后台补全全部缺失封面…") {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "已有后台曲库整理任务正在运行", "task": runner.snapshot()})
			return
		}
		go func(targets []model.Track) {
			const workers = 4
			sem := make(chan struct{}, workers)
			var wg sync.WaitGroup
			for _, tr := range targets {
				wg.Add(1)
				go func(target model.Track) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					if s.tryAutoFetchBestCover(ctx, target) {
						runner.advance(1)
					} else {
						runner.advance(0)
					}
				}(tr)
			}
			wg.Wait()
			removed := s.cleanOrphanCovers()
			snap := runner.snapshot()
			msg := "封面补全完成"
			if removed > 0 {
				msg = "封面补全完成（已同时清理孤立封面缓存）"
			}
			_ = snap
			runner.finish(msg)
		}(missing)
		writeJSON(w, http.StatusAccepted, map[string]any{
			"started":      true,
			"totalMissing": totalMissing,
			"task":         runner.snapshot(),
		})
		return
	}

	limit := body.Limit
	if limit > 200 {
		limit = 200
	}
	batch := missing
	if len(batch) > limit {
		batch = batch[:limit]
	}

	const workers = 4
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	var mu sync.Mutex
	updated := 0

	for _, tr := range batch {
		wg.Add(1)
		go func(target model.Track) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-r.Context().Done():
				return
			}
			if s.tryAutoFetchBestCover(r.Context(), target) {
				mu.Lock()
				updated++
				mu.Unlock()
			}
		}(tr)
	}
	wg.Wait()

	remaining := totalMissing - len(batch)
	if remaining < 0 {
		remaining = 0
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"checked":      len(batch),
		"updated":      updated,
		"remaining":    remaining,
		"totalMissing": totalMissing,
	})
}
