package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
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
	jobs := s.Store.ListDownloadJobs(300)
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
		SourceID   string   `json:"sourceId"`
		SubDir     string   `json:"subDir"`
		Quality    string   `json:"quality"`
		Organize   bool     `json:"organize"`
		SaveLyrics *bool    `json:"saveLyrics"`
		TrackIDs   []string `json:"trackIds"`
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
	queued, skipped, totalMissing, jobs, err := s.enqueuePlaylistBackfill(
		playlistID,
		strings.TrimSpace(body.SourceID),
		strings.TrimSpace(body.SubDir),
		strings.TrimSpace(body.Quality),
		body.Organize,
		saveLyrics,
		filter,
	)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "playlist not found"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"queued":       queued,
		"skipped":      skipped,
		"totalMissing": totalMissing,
		"jobs":         jobs,
	})
}

func (s *Server) enqueuePlaylistBackfill(
	playlistID, targetSourceID, subDir, quality string,
	organize, saveLyrics bool,
	trackIDFilter map[string]bool,
) (queued int, skipped int, totalMissing int, jobs []model.DownloadJob, err error) {
	_, tracks, err := s.Store.GetPlaylist(playlistID)
	if err != nil {
		return 0, 0, 0, nil, err
	}
	if s.LX == nil || !s.LX.Snapshot().Enabled {
		return 0, 0, 0, nil, errors.New("未启用可用的 LX 音源，请先在设置中导入并启用 LX 音源脚本")
	}
	if quality == "" {
		quality = "flac"
	}

	activeKeys := make(map[string]bool)
	for _, j := range s.Store.ListDownloadJobs(300) {
		if j.Status == "queued" || j.Status == "searching" || j.Status == "downloading" || j.Status == "uploading" {
			if ck := store.CanonicalTrackKey(j.Artist, j.Title); ck != "" {
				activeKeys[ck] = true
			}
		}
	}

	now := time.Now()
	for _, tr := range tracks {
		if !tr.Unavailable {
			continue
		}
		if len(trackIDFilter) > 0 && !trackIDFilter[tr.ID] {
			continue
		}
		totalMissing++
		ck := tr.CanonicalKey
		if ck == "" {
			ck = store.CanonicalTrackKey(tr.Artist, tr.Title)
		}
		if ck != "" && activeKeys[ck] {
			skipped++
			continue
		}
		job := model.DownloadJob{
			ID:         newDownloadJobID(),
			Title:      strings.TrimSpace(tr.Title),
			Artist:     strings.TrimSpace(tr.Artist),
			Album:      strings.TrimSpace(tr.Album),
			Quality:    quality,
			SourceID:   targetSourceID,
			SubDir:     subDir,
			Organize:   organize,
			SaveLyrics: saveLyrics,
			Duration:   tr.Duration,
			Status:     "queued",
			Progress:   0,
			CreatedAt:  now,
			UpdatedAt:  now,
		}
		saved, saveErr := s.Store.SaveDownloadJob(job)
		if saveErr != nil {
			continue
		}
		if s.dlMgr != nil {
			s.dlMgr.Enqueue(saved.ID)
		}
		if ck != "" {
			activeKeys[ck] = true
		}
		queued++
		jobs = append(jobs, saved)
	}
	if jobs == nil {
		jobs = []model.DownloadJob{}
	}
	return queued, skipped, totalMissing, jobs, nil
}

func (m *downloadManager) runAutoResolveDownload(
	ctx context.Context,
	job *model.DownloadJob,
	baseParams saveToLibraryParams,
	onProgress downloadProgressFunc,
) (saveToLibraryResult, error) {
	if m.srv.LX == nil || !m.srv.LX.Snapshot().Enabled {
		return saveToLibraryResult{}, errors.New("未启用可用的 LX 音源")
	}
	job.Status = "searching"
	job.Progress = 5
	job.UpdatedAt = time.Now()
	m.saveIfAlive(*job)

	query := strings.TrimSpace(job.Title)
	if strings.TrimSpace(job.Artist) != "" && !strings.EqualFold(strings.TrimSpace(job.Artist), "unknown artist") {
		query = strings.TrimSpace(job.Title) + " " + strings.TrimSpace(job.Artist)
	}
	if query == "" {
		return saveToLibraryResult{}, errors.New("曲目名称为空，无法寻源")
	}

	sr := m.srv.LX.Search(ctx, query, "all", 1, 15)
	if len(sr.Results) == 0 && strings.TrimSpace(job.Artist) != "" {
		sr = m.srv.LX.Search(ctx, strings.TrimSpace(job.Title), "all", 1, 15)
	}
	if len(sr.Results) == 0 {
		return saveToLibraryResult{}, errors.New("未在已启用的 LX 源中搜到该歌曲")
	}

	type scored struct {
		res   lxsource.SearchResult
		score float64
	}
	var ranked []scored
	for _, r := range sr.Results {
		sc := scoreLXCandidate(r, job.Title, job.Artist, job.Duration)
		if sc >= 0.56 {
			ranked = append(ranked, scored{res: r, score: sc})
		}
	}
	if len(ranked) == 0 {
		return saveToLibraryResult{}, errors.New("未找到高匹配度的 LX 音源结果")
	}
	sort.Slice(ranked, func(i, j int) bool {
		return ranked[i].score > ranked[j].score
	})
	if len(ranked) > 6 {
		ranked = ranked[:6]
	}

	var lastErr error
	for _, cand := range ranked {
		if ctx.Err() != nil {
			return saveToLibraryResult{}, ctx.Err()
		}
		p := baseParams
		p.Token = cand.res.Token
		if p.Cover == "" {
			p.Cover = cand.res.Cover
		}
		if p.Album == "" {
			p.Album = cand.res.AlbumName
		}
		if p.Duration == 0 {
			p.Duration = parseLXIntervalSec(cand.res.Interval)
		}
		res, _, err := m.srv.executeSaveToLibrary(ctx, p, onProgress)
		if err == nil {
			// Gentle pacing so bulk playlist backfill doesn't hammer LX endpoints.
			select {
			case <-ctx.Done():
			case <-time.After(500 * time.Millisecond):
			}
			return res, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return saveToLibraryResult{}, fmt.Errorf("尝试 %d 个 LX 候选均失败：%v", len(ranked), lastErr)
	}
	return saveToLibraryResult{}, errors.New("未找到可下载的 LX 音频资源")
}

func scoreLXCandidate(cand lxsource.SearchResult, wantTitle, wantArtist string, wantDuration int) float64 {
	tSim := lxTextSim(wantTitle, cand.Name)
	if tSim < 0.45 {
		return 0
	}
	score := tSim * 0.62
	wantArtist = strings.TrimSpace(wantArtist)
	if wantArtist != "" && !strings.EqualFold(wantArtist, "unknown artist") {
		aSim := lxTextSim(wantArtist, cand.Singer)
		score += aSim * 0.38
		if aSim < 0.25 {
			score -= 0.25
		}
	} else {
		score = tSim * 0.85
	}

	// Penalize unwanted variants (伴奏 / DJ / Live / 翻唱) unless explicitly requested in wantTitle.
	lowerWant := strings.ToLower(wantTitle)
	lowerCand := strings.ToLower(cand.Name)
	for _, bad := range []string{"伴奏", "纯音乐", "instrumental", "karaoke", "dj版", "dj ", "翻唱", "cover"} {
		if strings.Contains(lowerCand, bad) && !strings.Contains(lowerWant, bad) {
			score -= 0.35
		}
	}
	if strings.Contains(lowerCand, "live") && !strings.Contains(lowerWant, "live") {
		score -= 0.12
	}

	if wantDuration > 0 {
		if cd := parseLXIntervalSec(cand.Interval); cd > 0 {
			diff := cd - wantDuration
			if diff < 0 {
				diff = -diff
			}
			if diff <= 5 {
				score += 0.06
			} else if diff > 30 {
				score -= 0.10
			}
		}
	}
	return math.Max(0, math.Min(1, score))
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
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	prevSpace := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
			prevSpace = false
		} else if !prevSpace {
			b.WriteByte(' ')
			prevSpace = true
		}
	}
	return strings.TrimSpace(b.String())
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
		shorter, longer := ra, rb
		if shorter > longer {
			shorter, longer = longer, shorter
		}
		if longer > 0 {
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
