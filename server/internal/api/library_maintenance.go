package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"openmusic/server/internal/fingerprint"
	"openmusic/server/internal/lyrics"
	"openmusic/server/internal/model"
	"openmusic/server/internal/scanner"
	"openmusic/server/internal/store"
)

type maintenanceTaskState struct {
	Running    bool      `json:"running"`
	Kind       string    `json:"kind,omitempty"`       // covers | albums | lyrics | duplicates | enrich_all
	Phase      string    `json:"phase,omitempty"`      // albums | covers | lyrics | orphans | duplicates
	PhaseLabel string    `json:"phaseLabel,omitempty"` // e.g. "第 1/3 步 · 补全专辑与流派"
	Checked    int       `json:"checked"`
	Total      int       `json:"total"`
	Updated    int       `json:"updated"`
	Message    string    `json:"message,omitempty"`
	DoneAt     time.Time `json:"doneAt,omitempty"`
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

func (r *maintenanceRunner) setTotal(total int) {
	r.mu.Lock()
	r.state.Total = total
	r.mu.Unlock()
}

func (r *maintenanceRunner) setPhase(phase, phaseLabel, msg string, checked, total int) {
	r.mu.Lock()
	r.state.Phase = phase
	r.state.PhaseLabel = phaseLabel
	r.state.Message = msg
	r.state.Checked = checked
	r.state.Total = total
	r.mu.Unlock()
}

func (r *maintenanceRunner) finish(msg string) {
	r.mu.Lock()
	r.state.Running = false
	r.state.Message = msg
	r.state.DoneAt = time.Now()
	r.mu.Unlock()
}

func dirSizeBytes(dir string) int64 {
	if strings.TrimSpace(dir) == "" {
		return 0
	}
	var total int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d == nil || d.IsDir() {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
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
	dirtyGenres, missingGenres, replayGainCount := 0, 0, 0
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
		rawGenre := strings.TrimSpace(tr.Genre)
		if rawGenre == "" {
			missingGenres++
		} else if scanner.IsDirtyGenre(rawGenre) {
			dirtyGenres++
		}
		if tr.ReplayGainTrack != 0 || tr.ReplayGainAlbum != 0 {
			replayGainCount++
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
	storage := map[string]int64{
		"customCoversBytes":   dirSizeBytes(filepath.Join(s.Cfg.DataDir, "custom_covers")),
		"coverCacheBytes":     dirSizeBytes(filepath.Join(s.Cfg.DataDir, "cover_cache")),
		"transcodeCacheBytes": dirSizeBytes(filepath.Join(s.Cfg.DataDir, "transcode_cache")),
		"ytdlpCacheBytes":     dirSizeBytes(filepath.Join(s.Cfg.DataDir, "ytdlp_cache")),
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"totalTracks":     len(tracks),
		"missingCovers":   missingCovers,
		"missingAlbums":   missingAlbums,
		"missingLyrics":   missingLyrics,
		"dirtyGenres":     dirtyGenres,
		"missingGenres":   missingGenres,
		"replayGainCount": replayGainCount,
		"nonLossless":     nonLossless,
		"abnormalTracks":  abnormal,
		"duplicateGroups": dupGroups,
		"orphanCovers":    orphanCovers,
		"storage":         storage,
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
		Confirm     bool  `json:"confirm"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	if !body.Confirm {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "删除曲库里的文件前需要确认。只会删除音频指纹判定为同一条录音的副本"})
		return
	}
	deleteFiles := true
	if body.DeleteFiles != nil {
		deleteFiles = *body.DeleteFiles
	}
	runner := s.getMaintRunner()
	if !runner.tryStart("duplicates", 0, "正在用音频指纹核对重复录音") {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "已有维护任务在跑：" + runner.snapshot().Message})
		return
	}
	go s.cleanConfirmedDuplicates(deleteFiles)
	writeJSON(w, http.StatusOK, map[string]any{
		"started": true,
		"message": "已开始核对。只有指纹确认是同一条录音才会删除文件，现场版会留下",
	})
}

func (s *Server) cleanConfirmedDuplicates(deleteFiles bool) {
	runner := s.getMaintRunner()
	defer func() {
		if rec := recover(); rec != nil {
			runner.finish(fmt.Sprintf("核对中断：%v", rec))
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
	defer cancel()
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

	dupGroupCount := 0
	for _, group := range groups {
		if len(group) >= 2 {
			dupGroupCount++
		}
	}
	runner.setPhase("duplicates", "核对重复录音", fmt.Sprintf("正在用音频指纹核对 %d 组重复录音…", dupGroupCount), 0, dupGroupCount)

	groupsCleaned := 0
	tracksRemoved := 0
	skipped := 0
	var bytesFreed int64
	var notes []string
	note := func(msg string) {
		if len(notes) < 6 {
			notes = append(notes, msg)
		}
	}

	for _, group := range groups {
		if len(group) < 2 {
			continue
		}
		keeper, ok := store.PickBestTrack(group, 0)
		if !ok {
			runner.advance(0)
			continue
		}
		keeperFP, kErr := s.fingerprintOf(ctx, keeper)
		if kErr != nil {
			skipped += len(group) - 1
			note(fmt.Sprintf("「%s」保留文件的指纹失败：%s", keeper.Title, kErr.Error()))
			runner.advance(0)
			continue
		}
		cleanedInGroup := 0
		for _, dup := range group {
			if dup.ID == keeper.ID {
				continue
			}
			dupFP, dErr := s.fingerprintOf(ctx, dup)
			if dErr != nil {
				skipped++
				note(fmt.Sprintf("「%s」副本指纹失败：%s", dup.Title, dErr.Error()))
				continue
			}
			score := fingerprint.Similarity(keeperFP, dupFP)
			if score < fingerprint.SameRecording {
				skipped++
				note(fmt.Sprintf("「%s」指纹相似度 %.0f%%，不是同一条录音，已留下", dup.Title, score*100))
				continue
			}
			_ = s.Store.RebindTrackReferences(dup.ID, dup.CanonicalKey, keeper)
			if deleteFiles && dup.Location != "" && dup.Location != keeper.Location {
				delErr := s.deleteTrackFile(ctx, dup)
				if delErr != nil {
					skipped++
					note(fmt.Sprintf("「%s」文件删除失败：%s", dup.Title, delErr.Error()))
					continue
				}
			}
			if err := s.Store.DeleteTrack(dup.ID); err != nil {
				skipped++
				note(fmt.Sprintf("「%s」曲库记录删除失败：%s", dup.Title, err.Error()))
				continue
			}
			s.invalidateCoverCache(dup.ID)
			_ = s.Store.SetMeta(fingerprintMetaKey(dup.ID), "")
			tracksRemoved++
			bytesFreed += dup.Size
			cleanedInGroup++
		}
		if cleanedInGroup > 0 {
			groupsCleaned++
		}
		runner.advance(1)
	}
	if tracksRemoved > 0 {
		s.cleanOrphanCovers()
	}
	msg := fmt.Sprintf("核对完成：清理 %d 组，删除 %d 首同一录音，跳过 %d 首。跳过的是现场版、指纹失败或文件删不掉的副本", groupsCleaned, tracksRemoved, skipped)
	if len(notes) > 0 {
		msg += "。" + strings.Join(notes, "；")
	}
	runner.finish(msg)
}

func (s *Server) deleteTrackFile(ctx context.Context, tr model.Track) error {
	if tr.Location == "" {
		return nil
	}
	switch tr.SourceType {
	case model.SourceWebDAV:
		if s.WebDAV == nil {
			return fmt.Errorf("WebDAV 未连接")
		}
		src, err := s.Store.GetSource(tr.SourceID)
		if err != nil {
			return fmt.Errorf("曲库来源不存在：%w", err)
		}
		if err := s.WebDAV.DeleteFile(ctx, tr.Location, src); err != nil {
			return err
		}
	case model.SourceLocal:
		if err := os.Remove(tr.Location); err != nil && !os.IsNotExist(err) {
			return err
		}
	default:
		return fmt.Errorf("来源 %s 没有可删除的文件", tr.SourceType)
	}
	return nil
}

// cleanupGenresInternal sanitizes dirty genres (e.g. "kuwo") and normalizes
// non-canonical English/numeric genres across library tracks/overrides.
func (s *Server) cleanupGenresInternal() (cleaned, normalized int) {
	tracks := s.Store.ListTracks(model.TrackQuery{})
	for _, tr := range tracks {
		if tr.Unavailable {
			continue
		}
		raw := strings.TrimSpace(tr.Genre)
		if raw == "" {
			continue
		}
		norm := scanner.NormalizeGenre(raw)
		if norm == "" {
			empty := ""
			if _, err := s.Store.SaveTrackOverride(model.TrackOverride{
				TrackID: tr.ID,
				Genre:   &empty,
			}); err == nil {
				cleaned++
			}
			continue
		}
		if norm != tr.Genre {
			v := norm
			if _, err := s.Store.SaveTrackOverride(model.TrackOverride{
				TrackID: tr.ID,
				Genre:   &v,
			}); err == nil {
				normalized++
			}
		}
	}
	return cleaned, normalized
}

// POST /api/library/cleanup-genres (admin only)
func (s *Server) handleCleanupGenres(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensureAdmin(w, r) {
		return
	}
	cleaned, normalized := s.cleanupGenresInternal()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"cleaned":    cleaned,
		"normalized": normalized,
	})
}

// POST /api/library/enrich-all (admin only)
// Runs selected maintenance steps sequentially inside ONE maintRunner task:
// albums/genres -> covers -> lyrics -> cleanOrphans.
func (s *Server) handleEnrichAll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensureAdmin(w, r) {
		return
	}
	var body struct {
		Albums       *bool `json:"albums"`
		Covers       *bool `json:"covers"`
		Lyrics       *bool `json:"lyrics"`
		Genres       *bool `json:"genres"`
		CleanOrphans *bool `json:"cleanOrphans"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	wantAlbums := body.Albums == nil || *body.Albums
	wantCovers := body.Covers == nil || *body.Covers
	wantLyrics := body.Lyrics == nil || *body.Lyrics
	wantGenres := body.Genres == nil || *body.Genres
	wantOrphans := body.CleanOrphans == nil || *body.CleanOrphans

	if !wantAlbums && !wantCovers && !wantLyrics && !wantGenres && !wantOrphans {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请至少选择一项要补全的曲库资料"})
		return
	}

	allTracks := s.Store.ListTracks(model.TrackQuery{})
	var metaTargets, coverTargets, lyricTargets []model.Track
	hasDirtyOrRawGenres := false
	for _, tr := range allTracks {
		if tr.Unavailable || strings.TrimSpace(tr.Title) == "" {
			continue
		}
		if wantGenres {
			rawG := strings.TrimSpace(tr.Genre)
			if rawG != "" && scanner.NormalizeGenre(rawG) != tr.Genre {
				hasDirtyOrRawGenres = true
			}
		}
		needAlbum := wantAlbums && strings.TrimSpace(tr.Album) == ""
		needGenre := wantGenres && scanner.NormalizeGenre(tr.Genre) == ""
		if needAlbum || needGenre {
			metaTargets = append(metaTargets, tr)
		}
		if wantCovers && !tr.HasCover {
			coverTargets = append(coverTargets, tr)
		}
		if wantLyrics && !tr.HasLyrics {
			lyricTargets = append(lyricTargets, tr)
		}
	}
	orphanCount := 0
	if wantOrphans {
		orphanCount, _ = s.countOrphanCovers()
	}

	type phaseSpec struct {
		key   string
		title string
	}
	var phases []phaseSpec
	if len(metaTargets) > 0 || hasDirtyOrRawGenres {
		title := "补全专辑与流派"
		if wantAlbums && !wantGenres {
			title = "补全专辑元数据"
		} else if !wantAlbums && wantGenres {
			title = "补全流派标签"
		}
		phases = append(phases, phaseSpec{key: "albums", title: title})
	}
	if len(coverTargets) > 0 {
		phases = append(phases, phaseSpec{key: "covers", title: "补全高清封面"})
	}
	if len(lyricTargets) > 0 {
		phases = append(phases, phaseSpec{key: "lyrics", title: "补全缺失歌词"})
	}
	if wantOrphans && orphanCount > 0 {
		phases = append(phases, phaseSpec{key: "orphans", title: "清理孤立封面"})
	}

	if len(phases) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"started": false,
			"message": "曲库资料已完整，无需补全",
			"task":    s.getMaintRunner().snapshot(),
		})
		return
	}

	runner := s.getMaintRunner()
	firstLabel := fmt.Sprintf("第 1/%d 步 · %s", len(phases), phases[0].title)
	if !runner.tryStart("enrich_all", 0, firstLabel) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "已有后台曲库整理任务正在运行", "task": runner.snapshot()})
		return
	}
	runner.setPhase(phases[0].key, firstLabel, firstLabel, 0, 0)

	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				runner.finish(fmt.Sprintf("曲库资料补全异常中断：%v", rec))
			}
		}()

		var summaryParts []string
		totalSteps := len(phases)

		for idx, ph := range phases {
			stepLabel := fmt.Sprintf("第 %d/%d 步 · %s", idx+1, totalSteps, ph.title)
			switch ph.key {
			case "albums":
				genresCleaned, genresNormalized := 0, 0
				if wantGenres && hasDirtyOrRawGenres {
					genresCleaned, genresNormalized = s.cleanupGenresInternal()
				}
				runner.setPhase("albums", stepLabel, fmt.Sprintf("%s（共 %d 首）…", stepLabel, len(metaTargets)), 0, len(metaTargets))
				enricher := s.getEnricher()
				metaUpdated := 0
				for i, tr := range metaTargets {
					if i > 0 {
						time.Sleep(150 * time.Millisecond)
					}
					if fresh, err := s.Store.GetTrack(tr.ID); err == nil {
						tr = fresh
					}
					ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
					matches, err := enricher.Lookup(ctx, tr.Title, tr.Artist)
					cancel()
					if err == nil && len(matches) > 0 && matches[0].Confidence >= 0.72 {
						if ov, hasChanges := buildEnrichOverrideScoped(tr, matches[0], false, wantAlbums, wantGenres); hasChanges {
							if _, err := s.Store.SaveTrackOverride(ov); err == nil {
								metaUpdated++
								runner.advance(1)
								continue
							}
						}
					}
					runner.advance(0)
				}
				if metaUpdated > 0 {
					summaryParts = append(summaryParts, fmt.Sprintf("补全元数据 %d 首", metaUpdated))
				}
				if genresCleaned > 0 || genresNormalized > 0 {
					summaryParts = append(summaryParts, fmt.Sprintf("规范流派 %d 首", genresCleaned+genresNormalized))
				}

			case "covers":
				// Re-check tracks in case previous phase or concurrent actions populated covers.
				var pendingCovers []model.Track
				for _, tr := range coverTargets {
					if fresh, err := s.Store.GetTrack(tr.ID); err == nil {
						if fresh.Unavailable || fresh.HasCover {
							continue
						}
						tr = fresh
					}
					pendingCovers = append(pendingCovers, tr)
				}
				runner.setPhase("covers", stepLabel, fmt.Sprintf("%s（共 %d 首）…", stepLabel, len(pendingCovers)), 0, len(pendingCovers))
				const workers = 4
				sem := make(chan struct{}, workers)
				var wg sync.WaitGroup
				var cMu sync.Mutex
				coversUpdated := 0
				for _, tr := range pendingCovers {
					wg.Add(1)
					go func(target model.Track) {
						defer wg.Done()
						sem <- struct{}{}
						defer func() { <-sem }()
						ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						defer cancel()
						if s.tryAutoFetchBestCover(ctx, target) {
							cMu.Lock()
							coversUpdated++
							cMu.Unlock()
							runner.advance(1)
						} else {
							runner.advance(0)
						}
					}(tr)
				}
				wg.Wait()
				summaryParts = append(summaryParts, fmt.Sprintf("补全封面 %d / %d 首", coversUpdated, len(pendingCovers)))

			case "lyrics":
				var pendingLyrics []model.Track
				for _, tr := range lyricTargets {
					if fresh, err := s.Store.GetTrack(tr.ID); err == nil {
						if fresh.Unavailable || fresh.HasLyrics {
							continue
						}
						tr = fresh
					}
					pendingLyrics = append(pendingLyrics, tr)
				}
				runner.setPhase("lyrics", stepLabel, fmt.Sprintf("%s（共 %d 首）…", stepLabel, len(pendingLyrics)), 0, len(pendingLyrics))
				const workers = 4
				sem := make(chan struct{}, workers)
				var wg sync.WaitGroup
				var lMu sync.Mutex
				lyricsUpdated := 0
				for _, tr := range pendingLyrics {
					wg.Add(1)
					go func(target model.Track) {
						defer wg.Done()
						sem <- struct{}{}
						defer func() { <-sem }()
						ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						defer cancel()

						lrcRaw := ""
						if cached, ok := lyrics.ReadCached(s.Cfg.DataDir, lyricsCacheKeyForTrack(target)); ok && strings.TrimSpace(cached) != "" {
							lrcRaw = cached
						}
						if lrcRaw == "" {
							lrcRaw, _ = s.fetchOnlineLyrics(ctx, target)
						}
						if strings.TrimSpace(lrcRaw) != "" {
							cacheTarget := target
							cacheTarget.ID = lyricsCacheKeyForTrack(target)
							_ = lyrics.WriteCache(s.Cfg.DataDir, cacheTarget, lrcRaw)
							target.HasLyrics = true
							_ = s.Store.UpsertTrack(target)
							lMu.Lock()
							lyricsUpdated++
							lMu.Unlock()
							runner.advance(1)
							return
						}
						runner.advance(0)
					}(tr)
				}
				wg.Wait()
				summaryParts = append(summaryParts, fmt.Sprintf("补全歌词 %d / %d 首", lyricsUpdated, len(pendingLyrics)))

			case "orphans":
				runner.setPhase("orphans", stepLabel, stepLabel+"…", 0, 1)
				removed := s.cleanOrphanCovers()
				runner.advance(removed)
				if removed > 0 {
					summaryParts = append(summaryParts, fmt.Sprintf("清理孤立封面 %d 个", removed))
				}
			}
		}

		msg := "曲库资料补全完成"
		if len(summaryParts) > 0 {
			msg += "：" + strings.Join(summaryParts, "，")
		}
		runner.finish(msg)
	}()

	writeJSON(w, http.StatusAccepted, map[string]any{
		"started": true,
		"task":    runner.snapshot(),
	})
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
		defer func() {
			if rec := recover(); rec != nil {
				runner.finish(fmt.Sprintf("歌词补全异常中断：%v", rec))
			}
		}()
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
				if cached, ok := lyrics.ReadCached(s.Cfg.DataDir, lyricsCacheKeyForTrack(target)); ok && strings.TrimSpace(cached) != "" {
					lrcRaw = cached
				}
				if lrcRaw == "" {
					lrcRaw, _ = s.fetchOnlineLyrics(ctx, target)
				}
				if strings.TrimSpace(lrcRaw) != "" {
					cacheTarget := target
					cacheTarget.ID = lyricsCacheKeyForTrack(target)
					_ = lyrics.WriteCache(s.Cfg.DataDir, cacheTarget, lrcRaw)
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
