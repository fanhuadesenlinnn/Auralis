package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"openmusic/server/internal/lxsource"
	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
)

const (
	downloadWorkerCount      = 6
	concurrentDownloadWrites = 3
)

type downloadProgressFunc func(status string, bytesDone, bytesTotal int64, progress int)

type progressReader struct {
	r          io.Reader
	total      int64
	read       int64
	lastReport time.Time
	lastPct    int
	onChunk    func(done, total int64)
}

func (pr *progressReader) Read(p []byte) (int, error) {
	n, err := pr.r.Read(p)
	if n > 0 {
		pr.read += int64(n)
		if pr.onChunk != nil {
			now := time.Now()
			pct := 0
			if pr.total > 0 {
				pct = int(pr.read * 100 / pr.total)
				if pct > 100 {
					pct = 100
				}
			}
			if pr.lastReport.IsZero() || now.Sub(pr.lastReport) >= 150*time.Millisecond || (pr.total > 0 && pct-pr.lastPct >= 5) || err == io.EOF {
				pr.lastReport = now
				pr.lastPct = pct
				pr.onChunk(pr.read, pr.total)
			}
		}
	}
	return n, err
}

type downloadManager struct {
	srv           *Server
	queue         chan string
	dlSem         chan struct{}
	mu            sync.Mutex
	activeCancels map[string]context.CancelFunc
	deleted       map[string]bool
	closed        bool
	baseCtx       context.Context
	baseCancel    context.CancelFunc
	wg            sync.WaitGroup
}

func newDownloadManager(srv *Server) *downloadManager {
	ctx, cancel := context.WithCancel(context.Background())
	m := &downloadManager{
		srv:           srv,
		queue:         make(chan string, 2048),
		dlSem:         make(chan struct{}, concurrentDownloadWrites),
		activeCancels: make(map[string]context.CancelFunc),
		deleted:       make(map[string]bool),
		baseCtx:       ctx,
		baseCancel:    cancel,
	}
	for i := 0; i < downloadWorkerCount; i++ {
		m.wg.Add(1)
		go m.worker()
	}
	// Recover all pending jobs persisted before restart
	if srv != nil && srv.Store != nil {
		for _, job := range srv.Store.ListPendingDownloadJobs() {
			if job.Status == "searching" || job.Status == "downloading" || job.Status == "processing" || job.Status == "uploading" {
				job.Status = "queued"
				job.Progress = 0
				job.BytesDone = 0
				job.Error = ""
				_, _ = srv.Store.SaveDownloadJob(job)
				m.Enqueue(job.ID)
			} else if job.Status == "queued" {
				m.Enqueue(job.ID)
			}
		}
	}
	return m
}

func (m *downloadManager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	for _, cancel := range m.activeCancels {
		cancel()
	}
	m.baseCancel()
	close(m.queue)
	m.mu.Unlock()
	m.wg.Wait()
}

func (m *downloadManager) Enqueue(jobID string) {
	if strings.TrimSpace(jobID) == "" {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()

	select {
	case m.queue <- jobID:
	default:
		// If channel is full, enqueue asynchronously so HTTP handlers never block.
		go func(id string) {
			select {
			case m.queue <- id:
			case <-m.baseCtx.Done():
			}
		}(jobID)
	}
}

func (m *downloadManager) Cancel(jobID string) {
	m.mu.Lock()
	cancel, ok := m.activeCancels[jobID]
	m.mu.Unlock()
	if ok && cancel != nil {
		cancel()
	}
}

func (m *downloadManager) Delete(jobID string) error {
	m.mu.Lock()
	m.deleted[jobID] = true
	cancel, ok := m.activeCancels[jobID]
	if ok && cancel != nil {
		cancel()
	}
	err := m.srv.Store.DeleteDownloadJob(jobID)
	m.mu.Unlock()
	return err
}

func (m *downloadManager) saveIfAlive(job model.DownloadJob) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.deleted[job.ID] {
		return false
	}
	_, err := m.srv.Store.SaveDownloadJob(job)
	return err == nil
}

func (m *downloadManager) worker() {
	defer m.wg.Done()
	for jobID := range m.queue {
		if m.baseCtx.Err() != nil {
			return
		}
		m.runJob(jobID)
	}
}

func (m *downloadManager) runJob(jobID string) {
	if m.srv == nil || m.srv.Store == nil {
		return
	}
	job, err := m.srv.Store.GetDownloadJob(jobID)
	if err != nil || job.Status != "queued" {
		return
	}

	jobCtx, cancel := context.WithCancel(m.baseCtx)
	m.mu.Lock()
	if m.closed || m.deleted[jobID] {
		m.mu.Unlock()
		cancel()
		return
	}
	m.activeCancels[jobID] = cancel
	m.mu.Unlock()

	defer func() {
		cancel()
		m.mu.Lock()
		delete(m.activeCancels, jobID)
		m.mu.Unlock()
	}()

	job.Status = "downloading"
	job.Error = ""
	job.Progress = 0
	job.BytesDone = 0
	job.UpdatedAt = time.Now()
	if !m.saveIfAlive(job) {
		return
	}

	saveLyrics := job.SaveLyrics
	params := saveToLibraryParams{
		Token:                 job.Token,
		StreamToken:           job.StreamToken,
		Quality:               job.Quality,
		SourceID:              job.SourceID,
		SubDir:                job.SubDir,
		OrganizeByArtistAlbum: job.Organize,
		SaveLyrics:            &saveLyrics,
		Title:                 job.Title,
		Artist:                job.Artist,
		Album:                 job.Album,
		Duration:              job.Duration,
		Cover:                 job.Cover,
		ReplaceTrackID:        job.ReplaceTrackID,
		ReplacePlaylistID:     job.ReplacePlaylistID,
		LosslessOnly:          job.LosslessOnly,
		KeepCover:             job.KeepCover,
	}

	var progMu sync.Mutex
	onProgress := func(status string, bytesDone, bytesTotal int64, progress int) {
		progMu.Lock()
		defer progMu.Unlock()
		if jobCtx.Err() != nil {
			return
		}
		// Ensure job wasn't deleted mid-flight
		if _, err := m.srv.Store.GetDownloadJob(jobID); err != nil {
			return
		}
		job.Status = status
		job.BytesDone = bytesDone
		if bytesTotal > 0 {
			job.BytesTotal = bytesTotal
		}
		if progress >= 0 && progress <= 100 {
			job.Progress = progress
		}
		job.UpdatedAt = time.Now()
		m.saveIfAlive(job)
	}

	var res saveToLibraryResult
	var runErr error
	if strings.HasPrefix(strings.TrimSpace(job.Token), "extract:") {
		res, runErr = m.srv.executeURLExtractJob(jobCtx, job, onProgress)
	} else if strings.TrimSpace(job.Token) == "" && strings.TrimSpace(job.StreamToken) == "" {
		res, runErr = m.runAutoResolveDownload(jobCtx, &job, params, onProgress)
	} else {
		res, _, runErr = m.srv.executeSaveToLibrary(jobCtx, params, onProgress)
	}

	job.UpdatedAt = time.Now()
	if jobCtx.Err() != nil {
		job.Status = "canceled"
		job.Error = "canceled"
		m.saveIfAlive(job)
		return
	}
	if runErr != nil {
		if job.LosslessOnly && errors.Is(runErr, lxsource.ErrNoLosslessSource) {
			job.Status = "skipped"
			job.Error = "当前所有 LX 源暂无无损音质，已保留原文件"
		} else {
			job.Status = "failed"
			job.Error = runErr.Error()
		}
		m.saveIfAlive(job)
		return
	}

	job.Status = "done"
	job.Progress = 100
	job.BytesDone = res.Bytes
	job.BytesTotal = res.Bytes
	job.RelativePath = res.RelativePath
	if res.Track.Title != "" && job.Title == "" {
		job.Title = res.Track.Title
	}
	if res.Track.Artist != "" && job.Artist == "" {
		job.Artist = res.Track.Artist
	}
	if res.SourceID != "" {
		job.SourceID = res.SourceID
	}
	job.Error = ""
	job.UpdatedAt = time.Now()
	m.saveIfAlive(job)
}

func newDownloadJobID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "dl-" + hex.EncodeToString(b[:])
}

func (s *Server) handleDownloads(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		limit := 200
		if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
			if n, err := strconv.Atoi(rawLimit); err == nil && n > 0 {
				limit = n
			}
		}
		if limit > 1000 {
			limit = 1000
		}
		jobs := s.Store.ListDownloadJobs(limit)
		if jobs == nil {
			jobs = []model.DownloadJob{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"jobs":    jobs,
			"summary": s.Store.CountDownloadJobsByStatus(),
		})
	case http.MethodPost:
		if !s.ensureAdmin(w, r) {
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 4*1024*1024))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read body"})
			return
		}
		var batch struct {
			Items []saveToLibraryParams `json:"items"`
		}
		var items []saveToLibraryParams
		if err := json.Unmarshal(raw, &batch); err == nil && len(batch.Items) > 0 {
			items = batch.Items
		} else {
			var single saveToLibraryParams
			if err := json.Unmarshal(raw, &single); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
				return
			}
			items = []saveToLibraryParams{single}
		}

		now := time.Now()
		created := make([]model.DownloadJob, 0, len(items))
		for _, item := range items {
			if strings.TrimSpace(item.Token) == "" && strings.TrimSpace(item.StreamToken) == "" {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "token or streamToken is required"})
				return
			}
			saveLyrics := true
			if item.SaveLyrics != nil {
				saveLyrics = *item.SaveLyrics
			}
			job := model.DownloadJob{
				ID:          newDownloadJobID(),
				Token:       strings.TrimSpace(item.Token),
				StreamToken: strings.TrimSpace(item.StreamToken),
				Title:       strings.TrimSpace(item.Title),
				Artist:      strings.TrimSpace(item.Artist),
				Album:       strings.TrimSpace(item.Album),
				Quality:     strings.TrimSpace(item.Quality),
				SourceID:    strings.TrimSpace(item.SourceID),
				SubDir:      strings.TrimSpace(item.SubDir),
				Organize:    item.OrganizeByArtistAlbum || item.Organize,
				SaveLyrics:  saveLyrics,
				Cover:             strings.TrimSpace(item.Cover),
				Duration:          item.Duration,
				ReplaceTrackID:    strings.TrimSpace(item.ReplaceTrackID),
				ReplacePlaylistID: strings.TrimSpace(item.ReplacePlaylistID),
				Status:            "queued",
				Progress:    0,
				CreatedAt:   now,
				UpdatedAt:   now,
			}
			saved, err := s.Store.SaveDownloadJob(job)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			created = append(created, saved)
			if s.dlMgr != nil {
				s.dlMgr.Enqueue(saved.ID)
			}
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"jobs": created})
	case http.MethodDelete:
		if !s.ensureAdmin(w, r) {
			return
		}
		scope := strings.TrimSpace(r.URL.Query().Get("scope"))
		if scope == "" {
			scope = "finished"
		}
		deleted, err := s.Store.ClearDownloadJobs(scope)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"deleted": deleted,
			"scope":   scope,
			"summary": s.Store.CountDownloadJobsByStatus(),
		})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleDownloadsRetryFailed(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensureAdmin(w, r) {
		return
	}
	jobs := s.Store.ListDownloadJobs(5000)
	retried := 0
	now := time.Now()
	for _, job := range jobs {
		if job.Status != "failed" {
			continue
		}
		job.Status = "queued"
		job.Progress = 0
		job.BytesDone = 0
		job.BytesTotal = 0
		job.Error = ""
		job.UpdatedAt = now
		saved, err := s.Store.SaveDownloadJob(job)
		if err != nil {
			continue
		}
		if s.dlMgr != nil {
			s.dlMgr.Enqueue(saved.ID)
		}
		retried++
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"retried": retried,
		"summary": s.Store.CountDownloadJobsByStatus(),
	})
}

func (s *Server) handleDownloadByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/downloads/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	id := parts[0]

	// POST /api/downloads/{id}/retry (admin only)
	if len(parts) == 2 && parts[1] == "retry" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !s.ensureAdmin(w, r) {
			return
		}
		job, err := s.Store.GetDownloadJob(id)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "download job not found"})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if job.Status == "downloading" || job.Status == "processing" || job.Status == "uploading" {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "download job is already running"})
			return
		}
		job.Status = "queued"
		job.Progress = 0
		job.BytesDone = 0
		job.BytesTotal = 0
		job.Error = ""
		job.UpdatedAt = time.Now()
		saved, err := s.Store.SaveDownloadJob(job)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if s.dlMgr != nil {
			s.dlMgr.Enqueue(saved.ID)
		}
		writeJSON(w, http.StatusOK, saved)
		return
	}

	if len(parts) > 1 {
		http.NotFound(w, r)
		return
	}

	// DELETE /api/downloads/{id} (admin only)
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensureAdmin(w, r) {
		return
	}
	var delErr error
	if s.dlMgr != nil {
		delErr = s.dlMgr.Delete(id)
	} else {
		delErr = s.Store.DeleteDownloadJob(id)
	}
	if delErr != nil {
		if errors.Is(delErr, store.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "download job not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": delErr.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": id})
}
