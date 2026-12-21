package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"openmusic/server/internal/lyrics"
	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
)

type maintenanceTaskState struct {
	Running bool      `json:"running"`
	Kind    string    `json:"kind,omitempty"` // covers | albums | lyrics
	Checked int       `json:"checked"`
	Total   int       `json:"total"`
	Updated int       `json:"updated"`
	Message string    `json:"message,omitempty"`
	DoneAt  time.Time `json:"doneAt,omitempty"`
}

type maintenanceRunner struct {
	mu    sync.Mutex
	state maintenanceTaskState
}

var (
	maintRunnersMu sync.Mutex
	maintRunners   = map[*Server]*maintenanceRunner{}
)

func (s *Server) getMaintRunner() *maintenanceRunner {
	maintRunnersMu.Lock()
	defer maintRunnersMu.Unlock()
	r, ok := maintRunners[s]
	if !ok {
		r = &maintenanceRunner{}
		maintRunners[s] = r
	}
	return r
}

func (r *maintenanceRunner) snapshot() maintenanceTaskState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state
}

func (r *maintenanceRunner) tryStart(kind string, total int, msg string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state.Running {
		return false
	}
	r.state = maintenanceTaskState{
		Running: true,
		Kind:    kind,
		Checked: 0,
		Total:   total,
		Updated: 0,
		Message: msg,
	}
	return true
}

func (r *maintenanceRunner) advance(updatedDelta int) {
	r.mu.Lock()
	r.state.Checked++
	r.state.Updated += updatedDelta
	r.mu.Unlock()
}

func (r *maintenanceRunner) finish(msg string) {
	r.mu.Lock()
	r.state.Running = false
	r.state.Message = msg
	r.state.DoneAt = time.Now()
	r.mu.Unlock()
}

func (s *Server) countOrphanCovers() (count int, orphanPaths []string) {
	customDir := filepath.Join(s.Cfg.DataDir, "custom_covers")
	entries, err := os.ReadDir(customDir)
	if err != nil {
		return 0, nil
	}
	used := make(map[string]bool)
	for _, tr := range s.Store.ListTracks(model.TrackQuery{}) {
		if cp := strings.TrimSpace(tr.CoverPath); cp != "" {
			used[filepath.Clean(cp)] = true
		}
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		p := filepath.Clean(filepath.Join(customDir, e.Name()))
		if !used[p] {
			orphanPaths = append(orphanPaths, p)
		}
	}
	return len(orphanPaths), orphanPaths
}

func (s *Server) cleanOrphanCovers() int {
	_, paths := s.countOrphanCovers()
	removed := 0
	for _, p := range paths {
		if os.Remove(p) == nil {
			removed++
		}
	}
	return removed
}

func (s *Server) handleMaintenanceStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, s.getMaintRunner().snapshot())
}

func (s *Server) handleMaintenanceSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensureAdmin(w, r) {
		return
	}
	tracks := s.Store.ListTracks(model.TrackQuery{})
	missingCovers, missingAlbums, missingLyrics, nonLossless, abnormal := 0, 0, 0, 0, 0
	byCanon := make(map[string]int, len(tracks))
	for _, tr := range tracks {
		if tr.Unavailable {
			continue
		}
		if !tr.HasCover {
			missingCovers++
		}
		if strings.TrimSpace(tr.Album) == "" {
			missingAlbums++
		}
		if !tr.HasLyrics {
			missingLyrics++
		}
		if !store.IsLosslessTrack(tr) {
			nonLossless++
		}
		if kind, _ := classifyTrackIssue(tr); kind != "" {
			abnormal++
		}
		if ck := tr.CanonicalKey; ck != "" {
			byCanon[ck]++
		}
	}
	dupGroups := 0
	for _, cnt := range byCanon {
		if cnt > 1 {
			dupGroups++
		}
	}
	orphanCovers, _ := s.countOrphanCovers()
	writeJSON(w, http.StatusOK, map[string]any{
		"totalTracks":     len(tracks),
		"missingCovers":   missingCovers,
		"missingAlbums":   missingAlbums,
		"missingLyrics":   missingLyrics,
		"nonLossless":     nonLossless,
		"abnormalTracks":  abnormal,
		"duplicateGroups": dupGroups,
		"orphanCovers":    orphanCovers,
		"task":            s.getMaintRunner().snapshot(),
	})
}

func (s *Server) handleCleanupOrphans(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensureAdmin(w, r) {
		return
	}
	removed := s.cleanOrphanCovers()
	writeJSON(w, http.StatusOK, map[string]any{
		"removed": removed,
	})
}

// handleAutoCleanDuplicates keeps the highest-quality track in each duplicate
// canonical_key group, atomically rebinds all playlists/favorites to the keeper,
// and deletes redundant copies (including disk/WebDAV files when deleteFiles is true).
func (s *Server) handleAutoCleanDuplicates(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensureAdmin(w, r) {
		return
	}
	var body struct {
		DeleteFiles *bool `json:"deleteFiles"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	deleteFiles := true
	if body.DeleteFiles != nil {
		deleteFiles = *body.DeleteFiles
	}

	tracks := s.Store.ListTracks(model.TrackQuery{})
	groups := make(map[string][]model.Track)
	for _, tr := range tracks {
		if tr.Unavailable {
			continue
		}
		ck := tr.CanonicalKey
		if ck == "" {
			ck = store.CanonicalTrackKey(tr.Artist, tr.Title)
		}
		if ck == "" {
			continue
		}
		groups[ck] = append(groups[ck], tr)
	}

	groupsCleaned := 0
	tracksRemoved := 0
	var bytesFreed int64

	for _, group := range groups {
		if len(group) < 2 {
			continue
		}
		keeper, ok := store.PickBestTrack(group, 0)
		if !ok {
			continue
		}
		cleanedInGroup := 0
		for _, dup := range group {
			if dup.ID == keeper.ID {
				continue
			}
			_ = s.Store.RebindTrackReferences(dup.ID, dup.CanonicalKey, keeper)
			if deleteFiles && dup.Location != "" && dup.Location != keeper.Location {
				if dup.SourceType == model.SourceWebDAV {
					if src, err := s.Store.GetSource(dup.SourceID); err == nil && s.WebDAV != nil {
						_ = s.WebDAV.DeleteFile(r.Context(), dup.Location, src)
					}
				} else if dup.SourceType == model.SourceLocal {
					_ = os.Remove(dup.Location)
				}
			}
			if err := s.Store.DeleteTrack(dup.ID); err == nil {
				s.invalidateCoverCache(dup.ID)
				tracksRemoved++
				bytesFreed += dup.Size
				cleanedInGroup++
			}
		}
		if cleanedInGroup > 0 {
			groupsCleaned++
		}
	}
	if tracksRemoved > 0 {
		s.cleanOrphanCovers()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"groupsCleaned": groupsCleaned,
		"tracksRemoved": tracksRemoved,
		"bytesFreed":    bytesFreed,
	})
}

// fetchNetEasePublicLyrics queries NetEase Cloud Music's public search & lyric
// endpoints as a high-coverage Chinese lyrics fallback when LrcLib has no match.
func fetchNetEasePublicLyrics(ctx context.Context, title, artist string) string {
	core := splitTitleAndIntent(title).CoreTitle
	if core == "" {
		core = strings.TrimSpace(title)
	}
	if core == "" {
		return ""
	}
	q := core
	if a := strings.TrimSpace(artist); a != "" && !strings.EqualFold(a, "unknown artist") {
		q = core + " " + a
	}
	client := &http.Client{Timeout: 6 * time.Second}
	searchURL := "https://music.163.com/api/search/get/web?type=1&limit=5&s=" + url.QueryEscape(q)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, searchURL, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)")
	req.Header.Set("Referer", "https://music.163.com/")
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	_ = resp.Body.Close()

	var sr struct {
		Result struct {
			Songs []struct {
				ID      int64  `json:"id"`
				Name    string `json:"name"`
				Artists []struct {
					Name string `json:"name"`
				} `json:"artists"`
			} `json:"songs"`
		} `json:"result"`
	}
	if json.Unmarshal(body, &sr) != nil || len(sr.Result.Songs) == 0 {
		return ""
	}
	var bestID int64
	bestScore := 0.0
	for _, sg := range sr.Result.Songs {
		tSim := lxTextSim(core, splitTitleAndIntent(sg.Name).CoreTitle)
		if tSim < 0.65 {
			continue
		}
		var names []string
		for _, a := range sg.Artists {
			if strings.TrimSpace(a.Name) != "" {
				names = append(names, a.Name)
			}
		}
		aSim := 0.8
		if strings.TrimSpace(artist) != "" && len(names) > 0 {
			aSim = artistListSimV2(artist, strings.Join(names, " / "))
		}
		if aSim < 0.45 {
			continue
		}
		sc := tSim*0.6 + aSim*0.4
		if sc > bestScore {
			bestScore = sc
			bestID = sg.ID
		}
	}
	if bestID == 0 {
		return ""
	}
	lrcURL := fmt.Sprintf("https://music.163.com/api/song/lyric?id=%d&lv=1&kv=1&tv=-1", bestID)
	lreq, err := http.NewRequestWithContext(ctx, http.MethodGet, lrcURL, nil)
	if err != nil {
		return ""
	}
	lreq.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)")
	lreq.Header.Set("Referer", "https://music.163.com/")
	lresp, err := client.Do(lreq)
	if err != nil {
		return ""
	}
	lbody, _ := io.ReadAll(io.LimitReader(lresp.Body, 512*1024))
	_ = lresp.Body.Close()

	var lr struct {
		Lrc struct {
			Lyric string `json:"lyric"`
		} `json:"lrc"`
	}
	if json.Unmarshal(lbody, &lr) != nil {
		return ""
	}
	lrc := strings.TrimSpace(lr.Lrc.Lyric)
	if len(lrc) < 20 {
		return ""
	}
	return lrc
}

func (s *Server) handleEnrichMissingLyrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensureAdmin(w, r) {
		return
	}
	all := s.Store.ListTracks(model.TrackQuery{})
	var missing []model.Track
	for _, tr := range all {
		if !tr.Unavailable && !tr.HasLyrics && strings.TrimSpace(tr.Title) != "" {
			missing = append(missing, tr)
		}
	}
	if len(missing) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"started": false, "total": 0, "message": "当前曲库所有曲目均已有歌词"})
		return
	}
	runner := s.getMaintRunner()
	if !runner.tryStart("lyrics", len(missing), fmt.Sprintf("正在后台补全 %d 首缺失歌词…", len(missing))) {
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

				lrcRaw := ""
				if cached, ok := lyrics.ReadCached(s.Cfg.DataDir, target.ID); ok && strings.TrimSpace(cached) != "" {
					lrcRaw = cached
				}
				if lrcRaw == "" && s.Scraper != nil {
					if fetched, _, err := s.Scraper.Fetch(ctx, target); err == nil && strings.TrimSpace(fetched) != "" {
						lrcRaw = fetched
					}
				}
				if lrcRaw == "" {
					lrcRaw = fetchNetEasePublicLyrics(ctx, target.Title, target.Artist)
				}
				if strings.TrimSpace(lrcRaw) != "" {
					_ = lyrics.WriteCache(s.Cfg.DataDir, target, lrcRaw)
					target.HasLyrics = true
					_ = s.Store.UpsertTrack(target)
					runner.advance(1)
					return
				}
				runner.advance(0)
			}(tr)
		}
		wg.Wait()
		snap := runner.snapshot()
		runner.finish(fmt.Sprintf("歌词补全完成：已补全 %d / %d 首", snap.Updated, snap.Total))
	}(missing)

	writeJSON(w, http.StatusAccepted, map[string]any{
		"started": true,
		"total":   len(missing),
		"task":    runner.snapshot(),
	})
}
