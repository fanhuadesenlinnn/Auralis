package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"openmusic/server/internal/audioquality"
	"openmusic/server/internal/lyrics"
	"openmusic/server/internal/model"
	"openmusic/server/internal/scanner"
	"openmusic/server/internal/store"
)

const (
	upgradeBackupDirName = "upgrade_backup"
	// errAudioLockedMsg is the user-facing reason reported whenever a locked track is skipped by auto-upgrade.
	errAudioLockedMsg = "已锁定音源，自动跳过"
	// maxAnalyzeBytes bounds how much of a WebDAV file is materialized for on-demand quality inspection.
	maxAnalyzeBytes = int64(2) << 30
)

// errUpgradeGateRejected marks a candidate rejected by the quality gate so that
// candidate-iteration loops move on to the next source instead of aborting.
var errUpgradeGateRejected = errors.New("upgrade quality gate rejected")

// errAudioLocked marks a replacement skipped because the track source is locked.
var errAudioLocked = errors.New(errAudioLockedMsg)

// upgradeRestoreMu serializes restore / delete operations on the backup recycle bin.
var upgradeRestoreMu sync.Mutex

// upgradeBackupDir returns <DataDir>/upgrade_backup (falls back to the OS temp dir when DataDir is unset).
func (s *Server) upgradeBackupDir() string {
	base := strings.TrimSpace(s.Cfg.DataDir)
	if base == "" {
		base = filepath.Join(os.TempDir(), "auralis-data")
	}
	return filepath.Join(base, upgradeBackupDirName)
}

// safeBackupPath resolves a stored backup filename inside the backup dir (no path traversal).
func (s *Server) safeBackupPath(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "" || base == "." || base == ".." || base == string(os.PathSeparator) {
		return ""
	}
	return filepath.Join(s.upgradeBackupDir(), base)
}

func newUpgradeBackupID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "ub-" + hex.EncodeToString(b[:])
}

func sanitizeBackupExt(ext string) string {
	ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
	var sb strings.Builder
	for _, r := range ext {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			sb.WriteRune(r)
		}
		if sb.Len() >= 8 {
			break
		}
	}
	if sb.Len() == 0 {
		return "bin"
	}
	return sb.String()
}

func copyFileMode(src, dst string, mode os.FileMode) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return 0, err
	}
	n, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return n, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return n, closeErr
	}
	_ = os.Chmod(dst, mode)
	return n, nil
}

// upgradeSafetyRun carries the quality-gate result and the staged recycle-bin copy of a
// replaced track between "candidate accepted" and "replacement committed".
type upgradeSafetyRun struct {
	s         *Server
	cfg       model.UpgradeSafetyConfig
	body      saveToLibraryParams
	oldTrack  model.Track
	hasOld    bool
	gate      *audioquality.UpgradeGateResult
	oldClean  func()
	stagedBak string // absolute path of staged backup copy ("" when none)
	stagedID  string
	stagedSz  int64
	committed bool
}

// beginUpgradeSafety runs the pre-replace quality gate on a downloaded candidate and stages a
// recycle-bin copy of the track about to be replaced. It must be called before the candidate is
// committed to the library. Close() must always be deferred.
func (s *Server) beginUpgradeSafety(ctx context.Context, body saveToLibraryParams, oldTrack model.Track, hasOld bool, candidatePath, ext string) (*upgradeSafetyRun, int, error) {
	cfg := s.Store.GetUpgradeSafetyConfig()
	run := &upgradeSafetyRun{s: s, cfg: cfg, body: body, oldTrack: oldTrack, hasOld: hasOld, oldClean: func() {}}
	if !hasOld {
		// No library track is being replaced: only content gates apply (below).
		run.cfg.BackupEnabled = false
	}

	needFP := body.LosslessOnly && hasOld && cfg.FingerprintGate && body.StrictFingerprint && oldTrack.Location != ""
	needBackup := hasOld && run.cfg.BackupEnabled && oldTrack.Location != ""

	oldPath := ""
	if needFP || needBackup {
		p, cleanup, err := s.materializeTrackSample(ctx, oldTrack, maxAnalyzeBytes)
		if err != nil {
			log.Printf("upgrade-safety: stage old track %s failed (non-fatal): %v", oldTrack.ID, err)
			needFP = false
			needBackup = false
		} else {
			oldPath = p
			run.oldClean = cleanup
		}
	}

	if body.LosslessOnly && (cfg.SpectralGate || cfg.DefectGate || needFP) {
		res, err := audioquality.EvaluateLosslessUpgrade(ctx, audioquality.UpgradeGateOptions{
			CandidatePath:    candidatePath,
			CandidateExt:     ext,
			OldFilePath:      oldPath,
			CheckSpectral:    cfg.SpectralGate,
			CheckDefects:     cfg.DefectGate,
			CheckFingerprint: needFP && oldPath != "",
		})
		if err != nil {
			// Inconclusive analysis (decode failure, etc.) must not block an otherwise valid upgrade.
			log.Printf("upgrade-safety: quality gate inconclusive for %q (non-fatal): %v", body.Title, err)
		} else {
			run.gate = res
			if !res.Passed {
				run.Close()
				reason := strings.TrimSpace(res.RejectReason)
				if reason == "" {
					reason = "候选音频未通过质量检测"
				}
				return nil, http.StatusUnprocessableEntity, fmt.Errorf("%w：%s", errUpgradeGateRejected, reason)
			}
		}
	}

	if needBackup && oldPath != "" {
		if err := os.MkdirAll(s.upgradeBackupDir(), 0o700); err != nil {
			log.Printf("upgrade-safety: create backup dir failed (non-fatal): %v", err)
		} else {
			id := newUpgradeBackupID()
			bakExt := sanitizeBackupExt(oldTrack.Suffix)
			if oldTrack.Suffix == "" {
				bakExt = sanitizeBackupExt(filepath.Ext(oldTrack.Location))
			}
			dst := filepath.Join(s.upgradeBackupDir(), id+"."+bakExt)
			n, err := copyFileMode(oldPath, dst, 0o600)
			if err != nil {
				log.Printf("upgrade-safety: backup copy failed (non-fatal): %v", err)
			} else {
				run.stagedBak = dst
				run.stagedID = id
				run.stagedSz = n
			}
		}
	}
	// Temp copy of the old file is no longer needed past this point.
	run.oldClean()
	run.oldClean = func() {}
	return run, 0, nil
}

// Close releases temp files and removes an uncommitted staged backup.
func (r *upgradeSafetyRun) Close() {
	if r == nil {
		return
	}
	if r.oldClean != nil {
		r.oldClean()
		r.oldClean = func() {}
	}
	if !r.committed && r.stagedBak != "" {
		_ = os.Remove(r.stagedBak)
		r.stagedBak = ""
	}
}

func upgradeQualityNote(res *audioquality.UpgradeGateResult) string {
	if res == nil {
		return ""
	}
	var parts []string
	if res.Report != nil {
		if res.Report.SuspectFakeLossless {
			parts = append(parts, "疑似假无损")
		} else {
			parts = append(parts, "真无损")
		}
		if res.Report.CutoffHz > 0 {
			parts = append(parts, fmt.Sprintf("%.1f kHz", float64(res.Report.CutoffHz)/1000.0))
		}
	}
	if res.FingerprintSim > 0 {
		parts = append(parts, fmt.Sprintf("声纹 %.0f%%", res.FingerprintSim*100))
	}
	return strings.Join(parts, " · ")
}

// Commit records the staged backup in the recycle bin (call after the new track is indexed and
// before the replaced track's file is deleted). Failures are logged and never abort the replacement.
func (r *upgradeSafetyRun) Commit(newTrack model.Track) {
	if r == nil || r.stagedBak == "" || !r.hasOld {
		return
	}
	s := r.s
	old := r.oldTrack
	reason := "manual_replace"
	if r.body.LosslessOnly {
		reason = "auto_upgrade"
	}
	b := model.UpgradeBackup{
		ID:            r.stagedID,
		TrackID:       newTrack.ID,
		OldTrackID:    old.ID,
		Title:         old.Title,
		Artist:        old.Artist,
		Album:         old.Album,
		OldSuffix:     old.Suffix,
		OldBitRate:    old.BitRate,
		OldSize:       r.stagedSz,
		OldLocation:   old.Location,
		OldSourceID:   old.SourceID,
		OldSourceType: old.SourceType,
		NewSuffix:     newTrack.Suffix,
		NewBitRate:    newTrack.BitRate,
		NewSize:       newTrack.Size,
		BackupFile:    filepath.Base(r.stagedBak),
		QualityNote:   upgradeQualityNote(r.gate),
		Reason:        reason,
		CreatedAt:     time.Now(),
	}
	if r.gate != nil {
		b.FingerprintSim = r.gate.FingerprintSim
		if r.gate.Report != nil {
			b.CutoffHz = r.gate.Report.CutoffHz
		}
	}
	if err := s.Store.SaveUpgradeBackup(b); err != nil {
		log.Printf("upgrade-safety: save backup record failed (non-fatal): %v", err)
		return // Close() removes the staged file
	}
	r.committed = true
	s.pruneUpgradeBackups(r.cfg)
}

func (s *Server) pruneUpgradeBackups(cfg model.UpgradeSafetyConfig) {
	removed, err := s.Store.PruneUpgradeBackups(
		time.Duration(cfg.BackupRetentionDays)*24*time.Hour,
		int64(cfg.BackupMaxMB)*1024*1024,
	)
	if err != nil {
		log.Printf("upgrade-safety: prune backups failed: %v", err)
	}
	for _, name := range removed {
		if p := s.safeBackupPath(name); p != "" {
			_ = os.Remove(p)
		}
	}
}

// ---------------------------------------------------------------------------
// Track audio lock + on-demand quality inspection
// ---------------------------------------------------------------------------

func (s *Server) handleTrackAudioLock(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPut && r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if !s.ensureAdmin(w, r) {
		return
	}
	var body struct {
		Locked *bool `json:"locked"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body)
	}
	if body.Locked == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "locked is required"})
		return
	}
	if _, err := s.Store.GetTrack(id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "track not found"})
		return
	}
	if err := s.Store.SetTrackAudioLocked(id, *body.Locked); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "track not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"trackId": id, "audioLocked": *body.Locked})
}

func (s *Server) handleTrackAnalyzeQuality(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	tr, err := s.Store.GetTrack(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "track not found"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	path, cleanup, err := s.materializeTrackSample(ctx, tr, maxAnalyzeBytes)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	defer cleanup()
	report, err := audioquality.AnalyzeFile(ctx, path)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, audioquality.ErrToolMissing) {
			status = http.StatusServiceUnavailable
		}
		writeJSON(w, status, map[string]string{"error": "音频质检失败：" + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"trackId": tr.ID,
		"title":   tr.Title,
		"artist":  tr.Artist,
		"suffix":  tr.Suffix,
		"bitRate": tr.BitRate,
		"report":  report,
	})
}

// ---------------------------------------------------------------------------
// Upgrade safety settings
// ---------------------------------------------------------------------------

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (s *Server) handleUpgradeSafetySettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.Store.GetUpgradeSafetyConfig())
	case http.MethodPut, http.MethodPost:
		if !s.ensureAdmin(w, r) {
			return
		}
		var body struct {
			FingerprintGate     *bool `json:"fingerprintGate"`
			SpectralGate        *bool `json:"spectralGate"`
			DefectGate          *bool `json:"defectGate"`
			BackupEnabled       *bool `json:"backupEnabled"`
			BackupRetentionDays *int  `json:"backupRetentionDays"`
			BackupMaxMB         *int  `json:"backupMaxMB"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		cfg := s.Store.GetUpgradeSafetyConfig()
		if body.FingerprintGate != nil {
			cfg.FingerprintGate = *body.FingerprintGate
		}
		if body.SpectralGate != nil {
			cfg.SpectralGate = *body.SpectralGate
		}
		if body.DefectGate != nil {
			cfg.DefectGate = *body.DefectGate
		}
		if body.BackupEnabled != nil {
			cfg.BackupEnabled = *body.BackupEnabled
		}
		if body.BackupRetentionDays != nil {
			cfg.BackupRetentionDays = *body.BackupRetentionDays
		}
		if body.BackupMaxMB != nil {
			cfg.BackupMaxMB = *body.BackupMaxMB
		}
		cfg.BackupRetentionDays = clampInt(cfg.BackupRetentionDays, 1, 365)
		cfg.BackupMaxMB = clampInt(cfg.BackupMaxMB, 128, 20480)
		if err := s.Store.SetUpgradeSafetyConfig(cfg); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		// Tighter limits take effect immediately.
		s.pruneUpgradeBackups(cfg)
		writeJSON(w, http.StatusOK, s.Store.GetUpgradeSafetyConfig())
	default:
		methodNotAllowed(w)
	}
}

// ---------------------------------------------------------------------------
// Upgrade backups (recycle bin) API
// ---------------------------------------------------------------------------

// dirFilesBytes sums regular files directly inside dir.
func dirFilesBytes(dir string) int64 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var total int64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			total += info.Size()
		}
	}
	return total
}

func (s *Server) handleUpgradeBackups(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		limit := 50
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				limit = n
			}
		}
		if limit > 500 {
			limit = 500
		}
		cfg := s.Store.GetUpgradeSafetyConfig()
		backups := s.Store.ListUpgradeBackups(limit)
		if backups == nil {
			backups = []model.UpgradeBackup{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"backups":       backups,
			"totalBytes":    dirFilesBytes(s.upgradeBackupDir()),
			"maxBytes":      int64(cfg.BackupMaxMB) * 1024 * 1024,
			"retentionDays": cfg.BackupRetentionDays,
		})
	case http.MethodDelete:
		upgradeRestoreMu.Lock()
		defer upgradeRestoreMu.Unlock()
		removed := 0
		for _, b := range s.Store.ListUpgradeBackups(0) {
			if p := s.safeBackupPath(b.BackupFile); p != "" {
				_ = os.Remove(p)
			}
			if err := s.Store.DeleteUpgradeBackup(b.ID); err == nil {
				removed++
			}
		}
		// Sweep stray backup files that no longer have a DB row.
		if entries, err := os.ReadDir(s.upgradeBackupDir()); err == nil {
			for _, e := range entries {
				if !e.IsDir() && strings.HasPrefix(e.Name(), "ub-") {
					_ = os.Remove(filepath.Join(s.upgradeBackupDir(), e.Name()))
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"cleared": true, "removed": removed})
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) handleUpgradeBackupByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/library/upgrade-backups/"), "/")
	if rest == "" {
		s.handleUpgradeBackups(w, r)
		return
	}
	parts := strings.Split(rest, "/")
	id := parts[0]
	switch {
	case len(parts) == 2 && parts[1] == "restore":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		s.handleUpgradeBackupRestore(w, r, id)
	case len(parts) == 1:
		if r.Method != http.MethodDelete {
			methodNotAllowed(w)
			return
		}
		upgradeRestoreMu.Lock()
		defer upgradeRestoreMu.Unlock()
		b, ok := s.Store.GetUpgradeBackup(id)
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "backup not found"})
			return
		}
		if p := s.safeBackupPath(b.BackupFile); p != "" {
			_ = os.Remove(p)
		}
		if err := s.Store.DeleteUpgradeBackup(id); err != nil && !errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
	default:
		http.NotFound(w, r)
	}
}

// restoreBackupFile writes the backup bytes back to the original location (atomic for local files).
func (s *Server) restoreBackupFile(ctx context.Context, b model.UpgradeBackup, backupPath string, src model.Source, srcOK bool) error {
	switch b.OldSourceType {
	case model.SourceWebDAV:
		if s.WebDAV == nil || !srcOK {
			return fmt.Errorf("原 WebDAV 曲库来源不可用，无法恢复")
		}
		f, err := os.Open(backupPath)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		ext := strings.ToLower(filepath.Ext(b.OldLocation))
		if ext == "" {
			ext = "." + sanitizeBackupExt(b.OldSuffix)
		}
		if err := s.WebDAV.PutFile(ctx, b.OldLocation, src, f, info.Size(), contentTypeForExt(ext)); err != nil {
			return fmt.Errorf("恢复到 WebDAV 失败: %w", err)
		}
		return nil
	case model.SourceLocal:
		target := filepath.Clean(b.OldLocation)
		if target == "" || target == "." {
			return fmt.Errorf("原文件路径无效")
		}
		if srcOK && strings.TrimSpace(src.Path) != "" {
			root, err1 := filepath.Abs(src.Path)
			abs, err2 := filepath.Abs(target)
			if err1 != nil || err2 != nil || !strings.HasPrefix(abs, root+string(os.PathSeparator)) {
				return fmt.Errorf("原文件路径不在曲库目录内，已拒绝恢复")
			}
			target = abs
		}
		dir := filepath.Dir(target)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("创建原目录失败: %w", err)
		}
		tmp, err := os.CreateTemp(dir, ".auralis-restore-*"+filepath.Ext(target))
		if err != nil {
			return fmt.Errorf("创建临时文件失败: %w", err)
		}
		tmpPath := tmp.Name()
		_ = tmp.Close()
		if _, err := copyFileMode(backupPath, tmpPath, 0o644); err != nil {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("写入原文件失败: %w", err)
		}
		if err := os.Rename(tmpPath, target); err != nil {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("恢复原文件失败: %w", err)
		}
		return nil
	default:
		return fmt.Errorf("不支持的原音源类型 %q", b.OldSourceType)
	}
}

func (s *Server) buildRestoredTrack(b model.UpgradeBackup, cur model.Track, hasCur bool, src model.Source, srcOK bool, backupPath string) model.Track {
	var tr model.Track
	scanned := false
	if b.OldSourceType == model.SourceLocal && srcOK && strings.TrimSpace(src.Path) != "" {
		if t, err := scanner.ScanLocalFileWithOptions(src.ID, src.Path, b.OldLocation, scanner.ScanOptions{
			AlbumMode:       src.AlbumMode,
			FilenamePattern: src.FilenamePattern,
		}); err == nil {
			tr = t
			scanned = true
		}
	}
	now := time.Now()
	if !scanned {
		id := b.OldTrackID
		if id == "" {
			id = scanner.StableID("tr", b.OldSourceID+"|"+b.OldLocation)
		}
		ext := strings.ToLower(filepath.Ext(b.OldLocation))
		tr = model.Track{
			ID:          id,
			Title:       b.Title,
			Artist:      b.Artist,
			Album:       b.Album,
			Size:        b.OldSize,
			BitRate:     b.OldBitRate,
			Suffix:      strings.TrimPrefix(ext, "."),
			ContentType: contentTypeForExt(ext),
			SourceID:    b.OldSourceID,
			SourceType:  b.OldSourceType,
			Location:    b.OldLocation,
			AddedAt:     now,
			ModifiedAt:  now,
		}
		if hasCur {
			tr.Genre, tr.Year, tr.TrackNumber, tr.DiscNumber = cur.Genre, cur.Year, cur.TrackNumber, cur.DiscNumber
			tr.Duration = cur.Duration
			tr.HasCover = cur.HasCover
		}
		if meta, ok := scanner.ReadAudioMetadata(backupPath); ok {
			if meta.Duration > 0 {
				tr.Duration = meta.Duration
			}
			if meta.BitRate > 0 {
				tr.BitRate = meta.BitRate
			}
			if meta.Year > 0 {
				tr.Year = meta.Year
			}
			if g := scanner.NormalizeGenre(meta.Genre); g != "" {
				tr.Genre = g
			}
			if meta.Track > 0 {
				tr.TrackNumber = meta.Track
			}
			if meta.Disc > 0 {
				tr.DiscNumber = meta.Disc
			}
			if meta.HasEmbeddedArt {
				tr.EmbeddedCover = true
				tr.HasCover = true
			}
		}
	}
	if strings.TrimSpace(tr.Title) == "" {
		tr.Title = b.Title
	}
	if strings.TrimSpace(tr.Artist) == "" || tr.Artist == "Unknown Artist" {
		if strings.TrimSpace(b.Artist) != "" {
			tr.Artist = b.Artist
		}
	}
	if strings.TrimSpace(tr.Album) == "" {
		tr.Album = b.Album
	}
	if tr.Artist != "" {
		tr.ArtistID = scanner.StableID("ar", strings.ToLower(tr.Artist))
	}
	if tr.AlbumID == "" && tr.Album != "" {
		tr.AlbumID = scanner.StableID("al", strings.ToLower(tr.Artist)+"|"+strings.ToLower(tr.Album))
	}
	tr.CanonicalKey = store.CanonicalTrackKey(tr.Artist, tr.Title)
	if hasCur && !cur.AddedAt.IsZero() {
		tr.AddedAt = cur.AddedAt
	}
	if tr.AddedAt.IsZero() {
		tr.AddedAt = now
	}
	return tr
}

func (s *Server) handleUpgradeBackupRestore(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		LockAudio *bool `json:"lockAudio"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body)
	}
	lockAudio := true
	if body.LockAudio != nil {
		lockAudio = *body.LockAudio
	}

	upgradeRestoreMu.Lock()
	defer upgradeRestoreMu.Unlock()

	b, ok := s.Store.GetUpgradeBackup(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "backup not found"})
		return
	}
	if b.Restored {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "该备份已恢复过"})
		return
	}
	backupPath := s.safeBackupPath(b.BackupFile)
	if backupPath == "" {
		writeJSON(w, http.StatusGone, map[string]string{"error": "备份文件已丢失"})
		return
	}
	if info, err := os.Stat(backupPath); err != nil || !info.Mode().IsRegular() {
		writeJSON(w, http.StatusGone, map[string]string{"error": "备份文件已被清理，无法恢复"})
		return
	}
	src, srcErr := s.Store.GetSource(b.OldSourceID)
	srcOK := srcErr == nil
	if !srcOK {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "原曲库来源已不存在，无法恢复"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()

	cur, curErr := s.Store.GetTrack(b.TrackID)
	hasCur := curErr == nil

	if err := s.restoreBackupFile(ctx, b, backupPath, src, srcOK); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}

	restored := s.buildRestoredTrack(b, cur, hasCur, src, srcOK, backupPath)

	// Carry cached lyrics from the upgraded track (sidecar/cached lrc) to the restored one.
	if hasCur && cur.ID != restored.ID {
		if raw, ok := lyrics.ReadCached(s.Cfg.DataDir, cur.ID); ok {
			if _, has := lyrics.ReadCached(s.Cfg.DataDir, restored.ID); !has {
				_ = lyrics.WriteCache(s.Cfg.DataDir, restored, raw)
			}
			restored.HasLyrics = true
		}
	}
	if hasCur && cur.HasLyrics && !restored.HasLyrics {
		restored.HasLyrics = true
	}

	if err := s.Store.UpsertTrack(restored); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "写入曲库索引失败: " + err.Error()})
		return
	}
	if hasCur {
		curKey := cur.CanonicalKey
		if curKey == "" {
			curKey = store.CanonicalTrackKey(cur.Artist, cur.Title)
		}
		_ = s.Store.RebindTrackReferences(cur.ID, curKey, restored)
		// Removes the unsatisfactory upgraded file/row (when different) and carries any custom cover over.
		customDir := filepath.Clean(filepath.Join(s.Cfg.DataDir, "custom_covers")) + string(os.PathSeparator)
		curHasCustomCover := cur.CoverPath != "" && strings.HasPrefix(filepath.Clean(cur.CoverPath), customDir)
		s.cleanupReplacedTrack(ctx, cur, restored, curHasCustomCover)
	} else if b.OldTrackID != "" && b.OldTrackID != restored.ID {
		_ = s.Store.RebindTrackReferences(b.OldTrackID, "", restored)
	}
	if lockAudio {
		_ = s.Store.SetTrackAudioLocked(restored.ID, true)
	} else {
		_ = s.Store.SetTrackAudioLocked(restored.ID, false)
	}
	if err := s.Store.MarkUpgradeBackupRestored(id); err != nil {
		log.Printf("upgrade-safety: mark backup %s restored failed: %v", id, err)
	}
	_ = os.Remove(backupPath)
	s.invalidateCoverCache(restored.ID)

	final := restored
	if t, err := s.Store.GetTrack(restored.ID); err == nil {
		final = t
	}
	suffix := strings.ToUpper(strings.TrimSpace(final.Suffix))
	desc := strings.TrimSpace(final.Title)
	if suffix != "" {
		if final.BitRate > 0 {
			desc = fmt.Sprintf("%s（%s %dk）", desc, suffix, final.BitRate)
		} else {
			desc = fmt.Sprintf("%s（%s）", desc, suffix)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"restored":    true,
		"track":       final,
		"audioLocked": lockAudio,
		"message":     "已撤回并恢复为原版 " + desc,
	})
}
