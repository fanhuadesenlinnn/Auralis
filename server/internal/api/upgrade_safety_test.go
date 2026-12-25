package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openmusic/server/internal/audioquality"
	"openmusic/server/internal/config"
	"openmusic/server/internal/lxsource"
	"openmusic/server/internal/model"
	"openmusic/server/internal/scanner"
	"openmusic/server/internal/store"
	"openmusic/server/internal/webdav"
)

func newUpgradeSafetyTestServer(t *testing.T, authEnabled bool) (*Server, *http.ServeMux, string, func()) {
	t.Helper()
	dataDir := t.TempDir()
	st, err := store.NewSQLiteStore(filepath.Join(dataDir, "test.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	srv := NewServer(config.Config{
		Version:        "1.12.0-test",
		DataDir:        dataDir,
		AdminUser:      "admin",
		AdminPassword:  "secret",
		APIAuthEnabled: authEnabled,
	}, st, webdav.NewClient())
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	return srv, mux, dataDir, func() {
		srv.Close()
		_ = st.Close()
	}
}

// writeSynthWAV writes a deterministic stereo 16-bit PCM WAV file at 44100 Hz.
// kind: "broadband" (200Hz..20.5kHz -> good), "fake_lossless" (capped <=14kHz),
// "clipped" (square-clipped peaks), "phase_inverted" (L = -R).
func writeSynthWAV(t *testing.T, path string, durSec float64, kind string) []byte {
	t.Helper()
	const sr = 44100
	const ch = 2
	numFrames := int(durSec * sr)
	pcm := make([]int16, numFrames*ch)

	// Deterministic multi-tone synthesis (fast and reproducible without RNG noise variance).
	var freqs []float64
	switch kind {
	case "broadband":
		for f := 400.0; f <= 20500.0; f += 370.0 {
			freqs = append(freqs, f)
		}
	case "fake_lossless":
		// Strong energy up to 14.5 kHz, completely silent above 15 kHz -> sharp brickwall cutoff.
		for f := 400.0; f <= 14500.0; f += 350.0 {
			freqs = append(freqs, f)
		}
	case "clipped", "phase_inverted":
		freqs = []float64{440, 1000, 3200, 8000, 17500, 19500}
	default:
		freqs = []float64{440, 880}
	}

	gain := 0.55 / float64(len(freqs))
	if kind == "clipped" {
		gain = 4.0 / float64(len(freqs))
	}
	for i := 0; i < numFrames; i++ {
		ts := float64(i) / float64(sr)
		var l, r float64
		for k, f := range freqs {
			phase := 2 * math.Pi * f * ts
			l += math.Sin(phase + float64(k)*0.31)
			r += math.Sin(phase + float64(k)*0.37)
		}
		l *= gain
		r *= gain
		if kind == "phase_inverted" {
			r = -l
		}
		clamp := func(v float64) int16 {
			if v >= 1.0 {
				return 32767
			}
			if v <= -1.0 {
				return -32767
			}
			return int16(v * 32767)
		}
		pcm[i*2] = clamp(l)
		pcm[i*2+1] = clamp(r)
	}

	dataSize := uint32(len(pcm) * 2)
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(ch))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sr))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sr*ch*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(ch*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, dataSize)
	_ = binary.Write(&buf, binary.LittleEndian, pcm)

	raw := buf.Bytes()
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("writeSynthWAV %s: %v", path, err)
	}
	return raw
}

func TestTrackAudioLockAuthToggleAndPersistence(t *testing.T) {
	srv, mux, _, cleanup := newUpgradeSafetyTestServer(t, true)
	defer cleanup()

	srcDir := t.TempDir()
	src, err := srv.Store.SaveSource(model.Source{
		ID: "src-lock", Name: "Local", Type: model.SourceLocal, Path: srcDir, Enabled: true,
	})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	tr := model.Track{
		ID: "tr-lock-1", Title: "晴天", Artist: "周杰伦", Album: "叶惠美",
		Suffix: "mp3", BitRate: 320, SourceID: src.ID, SourceType: model.SourceLocal,
		Location: filepath.Join(srcDir, "qingtian.mp3"),
	}
	if err := srv.Store.UpsertTrack(tr); err != nil {
		t.Fatalf("UpsertTrack: %v", err)
	}

	// 1. Unauthenticated -> 401
	req := httptest.NewRequest(http.MethodPut, "/api/tracks/"+tr.ID+"/audio-lock", strings.NewReader(`{"locked":true}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated, got %d", rec.Code)
	}

	// 2. Non-existent track -> 404
	req = httptest.NewRequest(http.MethodPut, "/api/tracks/tr-missing/audio-lock", strings.NewReader(`{"locked":true}`))
	req.SetBasicAuth("admin", "secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown track, got %d", rec.Code)
	}

	// 3. Lock -> 200 and persisted
	req = httptest.NewRequest(http.MethodPut, "/api/tracks/"+tr.ID+"/audio-lock", strings.NewReader(`{"locked":true}`))
	req.SetBasicAuth("admin", "secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 locking track, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		TrackID     string `json:"trackId"`
		AudioLocked bool   `json:"audioLocked"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.TrackID != tr.ID || !resp.AudioLocked {
		t.Fatalf("unexpected response: %+v", resp)
	}
	got, err := srv.Store.GetTrack(tr.ID)
	if err != nil || !got.AudioLocked {
		t.Fatalf("expected AudioLocked=true in store, got %+v err=%v", got, err)
	}

	// 4. Normal metadata rescan (UpsertTrack) must preserve AudioLocked=true
	tr.Title = "晴天 (Remastered)"
	tr.AudioLocked = false
	if err := srv.Store.UpsertTrack(tr); err != nil {
		t.Fatalf("UpsertTrack rescan: %v", err)
	}
	got, _ = srv.Store.GetTrack(tr.ID)
	if !got.AudioLocked {
		t.Fatalf("expected UpsertTrack to preserve AudioLocked=true")
	}

	// 5. Unlock -> 200 and persisted
	req = httptest.NewRequest(http.MethodPut, "/api/tracks/"+tr.ID+"/audio-lock", strings.NewReader(`{"locked":false}`))
	req.SetBasicAuth("admin", "secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 unlocking track, got %d", rec.Code)
	}
	got, _ = srv.Store.GetTrack(tr.ID)
	if got.AudioLocked {
		t.Fatalf("expected AudioLocked=false after unlock")
	}
}

func TestTrackAnalyzeQualityOnWAV(t *testing.T) {
	srv, mux, _, cleanup := newUpgradeSafetyTestServer(t, true)
	defer cleanup()

	srcDir := t.TempDir()
	src, _ := srv.Store.SaveSource(model.Source{
		ID: "src-aq", Name: "Local", Type: model.SourceLocal, Path: srcDir, Enabled: true,
	})
	wavPath := filepath.Join(srcDir, "broadband.wav")
	writeSynthWAV(t, wavPath, 2.5, "broadband")

	tr := model.Track{
		ID: "tr-aq-1", Title: "Test Song", Artist: "Test Artist",
		Suffix: "wav", BitRate: 1411, SourceID: src.ID, SourceType: model.SourceLocal,
		Location: wavPath,
	}
	if err := srv.Store.UpsertTrack(tr); err != nil {
		t.Fatalf("UpsertTrack: %v", err)
	}

	// Unauthenticated -> 401
	req := httptest.NewRequest(http.MethodPost, "/api/tracks/"+tr.ID+"/analyze-quality", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated, got %d", rec.Code)
	}

	// Authenticated -> 200 with QualityReport
	req = httptest.NewRequest(http.MethodPost, "/api/tracks/"+tr.ID+"/analyze-quality", nil)
	req.SetBasicAuth("admin", "secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code == http.StatusServiceUnavailable {
		t.Skipf("ffmpeg unavailable in test env: %s", rec.Body.String())
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 analyze-quality, got %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		TrackID string                      `json:"trackId"`
		Title   string                      `json:"title"`
		Artist  string                      `json:"artist"`
		Suffix  string                      `json:"suffix"`
		BitRate int                         `json:"bitRate"`
		Report  *audioquality.QualityReport `json:"report"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode analyze-quality response: %v", err)
	}
	if body.TrackID != tr.ID || body.Title != tr.Title || body.Suffix != "wav" || body.BitRate != 1411 {
		t.Fatalf("unexpected track metadata in response: %+v", body)
	}
	if body.Report == nil || body.Report.SampleRate != 44100 || body.Report.CutoffHz < 18000 || body.Report.SuspectFakeLossless {
		t.Fatalf("unexpected quality report for broadband WAV: %+v", body.Report)
	}
}

func TestUpgradeSafetySettingsAndBootstrap(t *testing.T) {
	_, mux, _, cleanup := newUpgradeSafetyTestServer(t, true)
	defer cleanup()

	// GET defaults
	req := httptest.NewRequest(http.MethodGet, "/api/settings/upgrade-safety", nil)
	req.SetBasicAuth("admin", "secret")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET upgrade-safety: got %d %s", rec.Code, rec.Body.String())
	}
	var cfg model.UpgradeSafetyConfig
	if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("decode defaults: %v", err)
	}
	if !cfg.FingerprintGate || !cfg.SpectralGate || !cfg.DefectGate || !cfg.BackupEnabled || cfg.BackupRetentionDays != 14 || cfg.BackupMaxMB != 2048 {
		t.Fatalf("unexpected default config: %+v", cfg)
	}

	// PUT with out-of-range values -> clamped to 1..365 and 128..20480
	putBody := `{"fingerprintGate":false,"spectralGate":true,"defectGate":false,"backupEnabled":true,"backupRetentionDays":999,"backupMaxMB":32}`
	req = httptest.NewRequest(http.MethodPut, "/api/settings/upgrade-safety", strings.NewReader(putBody))
	req.SetBasicAuth("admin", "secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT upgrade-safety: got %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("decode updated: %v", err)
	}
	if cfg.FingerprintGate || !cfg.SpectralGate || cfg.DefectGate || cfg.BackupRetentionDays != 365 || cfg.BackupMaxMB != 128 {
		t.Fatalf("expected clamped updated config, got %+v", cfg)
	}

	// Verify presence in GET /api/settings/bootstrap
	req = httptest.NewRequest(http.MethodGet, "/api/settings/bootstrap", nil)
	req.SetBasicAuth("admin", "secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET bootstrap: got %d", rec.Code)
	}
	var boot struct {
		UpgradeSafety model.UpgradeSafetyConfig `json:"upgradeSafety"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &boot); err != nil {
		t.Fatalf("decode bootstrap: %v", err)
	}
	if boot.UpgradeSafety != cfg {
		t.Fatalf("bootstrap upgradeSafety mismatch: got %+v want %+v", boot.UpgradeSafety, cfg)
	}
}

func TestUpgradeBackupReplaceAndRestoreCycle(t *testing.T) {
	srv, mux, _, cleanup := newUpgradeSafetyTestServer(t, false)
	defer cleanup()

	srcDir := t.TempDir()
	src, err := srv.Store.SaveSource(model.Source{
		ID: "src-bak", Name: "Local", Type: model.SourceLocal, Path: srcDir, Enabled: true,
	})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}

	// Original MP3-like local track (with distinct bytes so byte-for-byte restoration is verifiable)
	oldPath := filepath.Join(srcDir, "Artist - Song.mp3")
	oldBytes := append([]byte("ID3\x03\x00\x00\x00\x00\x00\x00"), bytes.Repeat([]byte("OLD-AUDIO-PAYLOAD-123456"), 512)...)
	if err := os.WriteFile(oldPath, oldBytes, 0o644); err != nil {
		t.Fatalf("write old audio: %v", err)
	}
	oldTrack, err := scanner.ScanLocalFileWithOptions(src.ID, src.Path, oldPath, scanner.ScanOptions{})
	if err != nil {
		t.Fatalf("scan old track: %v", err)
	}
	oldTrack.Title = "Song"
	oldTrack.Artist = "Artist"
	oldTrack.BitRate = 320
	oldTrack.CanonicalKey = store.CanonicalTrackKey(oldTrack.Artist, oldTrack.Title)
	if err := srv.Store.UpsertTrack(oldTrack); err != nil {
		t.Fatalf("UpsertTrack old: %v", err)
	}

	// Add old track to a playlist, star it, and record a play to verify reference migration both ways.
	pl, err := srv.Store.CreatePlaylist("My Favorites", "desc")
	if err != nil {
		t.Fatalf("CreatePlaylist: %v", err)
	}
	if _, err := srv.Store.AddTrackToPlaylist(pl.ID, oldTrack.ID); err != nil {
		t.Fatalf("AddTrackToPlaylist: %v", err)
	}
	if err := srv.Store.StarTrack("admin", oldTrack.ID); err != nil {
		t.Fatalf("StarTrack: %v", err)
	}

	// Stage candidate broadband WAV (valid high-frequency audio that passes spectral + defect gates)
	candPath := filepath.Join(t.TempDir(), "cand.wav")
	writeSynthWAV(t, candPath, 2.0, "broadband")

	run, status, gateErr := srv.beginUpgradeSafety(
		context.Background(),
		saveToLibraryParams{Title: "Song", Artist: "Artist", LosslessOnly: true, StrictFingerprint: false},
		oldTrack,
		true,
		candPath,
		".wav",
	)
	if gateErr != nil {
		t.Fatalf("beginUpgradeSafety failed unexpectedly (status=%d): %v", status, gateErr)
	}
	defer run.Close()

	// Commit replacement file to library at new location (.wav)
	newPath := filepath.Join(srcDir, "Artist - Song.wav")
	if _, err := copyFileMode(candPath, newPath, 0o644); err != nil {
		t.Fatalf("copy candidate: %v", err)
	}
	newTrack, err := scanner.ScanLocalFileWithOptions(src.ID, src.Path, newPath, scanner.ScanOptions{})
	if err != nil {
		t.Fatalf("scan new track: %v", err)
	}
	newTrack.Title = "Song"
	newTrack.Artist = "Artist"
	newTrack.BitRate = 1411
	newTrack.CanonicalKey = store.CanonicalTrackKey(newTrack.Artist, newTrack.Title)
	if err := srv.Store.UpsertTrack(newTrack); err != nil {
		t.Fatalf("UpsertTrack new: %v", err)
	}
	_ = srv.Store.RebindTrackReferences(oldTrack.ID, oldTrack.CanonicalKey, newTrack)
	run.Commit(newTrack)
	srv.cleanupReplacedTrack(context.Background(), oldTrack, newTrack, false)

	// Old file should be gone from library, replaced by newTrack
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("expected old file removed after upgrade, err=%v", err)
	}
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("expected new file present after upgrade, err=%v", err)
	}

	// GET /api/library/upgrade-backups -> lists our backup with accurate totalBytes
	req := httptest.NewRequest(http.MethodGet, "/api/library/upgrade-backups?limit=50", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET upgrade-backups: got %d %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Backups       []model.UpgradeBackup `json:"backups"`
		TotalBytes    int64                 `json:"totalBytes"`
		MaxBytes      int64                 `json:"maxBytes"`
		RetentionDays int                   `json:"retentionDays"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list backups: %v", err)
	}
	if len(listResp.Backups) != 1 {
		t.Fatalf("expected 1 backup, got %d", len(listResp.Backups))
	}
	bak := listResp.Backups[0]
	if bak.TrackID != newTrack.ID || bak.OldTrackID != oldTrack.ID || bak.Reason != "auto_upgrade" || bak.Restored {
		t.Fatalf("unexpected backup record: %+v", bak)
	}
	if listResp.TotalBytes != int64(len(oldBytes)) {
		t.Fatalf("expected totalBytes=%d, got %d", len(oldBytes), listResp.TotalBytes)
	}
	if listResp.MaxBytes != 2048*1024*1024 || listResp.RetentionDays != 14 {
		t.Fatalf("unexpected limits: maxBytes=%d retentionDays=%d", listResp.MaxBytes, listResp.RetentionDays)
	}

	// POST /api/library/upgrade-backups/{id}/restore (omitting body -> defaults lockAudio=true)
	req = httptest.NewRequest(http.MethodPost, "/api/library/upgrade-backups/"+bak.ID+"/restore", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST restore: got %d %s", rec.Code, rec.Body.String())
	}
	var restoreResp struct {
		Restored    bool        `json:"restored"`
		Track       model.Track `json:"track"`
		AudioLocked bool        `json:"audioLocked"`
		Message     string      `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &restoreResp); err != nil {
		t.Fatalf("decode restore response: %v", err)
	}
	if !restoreResp.Restored || !restoreResp.AudioLocked || !restoreResp.Track.AudioLocked {
		t.Fatalf("expected restored=true & audioLocked=true, got %+v", restoreResp)
	}
	if !strings.Contains(restoreResp.Message, "已撤回并恢复为原版") {
		t.Fatalf("unexpected restore message: %q", restoreResp.Message)
	}

	// 1. Old audio bytes restored byte-for-byte
	restoredBytes, err := os.ReadFile(oldPath)
	if err != nil {
		t.Fatalf("read restored file: %v", err)
	}
	if !bytes.Equal(restoredBytes, oldBytes) {
		t.Fatalf("restored bytes differ from original (%d vs %d bytes)", len(restoredBytes), len(oldBytes))
	}

	// 2. Superseded upgraded file & DB row cleaned up
	if _, err := os.Stat(newPath); !os.IsNotExist(err) {
		t.Fatalf("expected superseded file removed after restore, err=%v", err)
	}
	if _, err := srv.Store.GetTrack(newTrack.ID); err == nil {
		t.Fatalf("expected superseded track row %s deleted", newTrack.ID)
	}

	// 3. Playlist & starred references preserved pointing to restored track
	_, plTracks, err := srv.Store.GetPlaylist(pl.ID)
	if err != nil || len(plTracks) != 1 || plTracks[0].ID != restoreResp.Track.ID {
		t.Fatalf("playlist reference not preserved: len=%d tracks=%+v err=%v", len(plTracks), plTracks, err)
	}
	starred := srv.Store.ListStarredTracks("admin")
	if len(starred) != 1 || starred[0].ID != restoreResp.Track.ID {
		t.Fatalf("starred reference not preserved: %+v", starred)
	}

	// 4. Backup marked restored=true and disk file removed (totalBytes == 0)
	gotBak, ok := srv.Store.GetUpgradeBackup(bak.ID)
	if !ok || !gotBak.Restored {
		t.Fatalf("expected backup marked restored=true, got %+v ok=%v", gotBak, ok)
	}
	if bytesOnDisk := dirFilesBytes(srv.upgradeBackupDir()); bytesOnDisk != 0 {
		t.Fatalf("expected backup file removed from disk, remaining bytes=%d", bytesOnDisk)
	}

	// 5. DELETE single backup and DELETE clear-all
	req = httptest.NewRequest(http.MethodDelete, "/api/library/upgrade-backups/"+bak.ID, nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE backup by id: got %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := srv.Store.GetUpgradeBackup(bak.ID); ok {
		t.Fatalf("expected backup %s deleted", bak.ID)
	}

	// Seed two more backups and test DELETE /api/library/upgrade-backups (clear all)
	for _, id := range []string{"ub-clear-1", "ub-clear-2"} {
		_ = os.MkdirAll(srv.upgradeBackupDir(), 0o700)
		_ = os.WriteFile(filepath.Join(srv.upgradeBackupDir(), id+".mp3"), []byte("abc"), 0o600)
		_ = srv.Store.SaveUpgradeBackup(model.UpgradeBackup{
			ID: id, TrackID: "tr-x", OldTrackID: "tr-y", Title: "T", BackupFile: id + ".mp3", CreatedAt: time.Now(),
		})
	}
	req = httptest.NewRequest(http.MethodDelete, "/api/library/upgrade-backups", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE clear backups: got %d %s", rec.Code, rec.Body.String())
	}
	var clearResp struct {
		Cleared bool `json:"cleared"`
		Removed int  `json:"removed"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &clearResp)
	if !clearResp.Cleared || clearResp.Removed != 2 {
		t.Fatalf("unexpected clear response: %+v", clearResp)
	}
	if len(srv.Store.ListUpgradeBackups(0)) != 0 || dirFilesBytes(srv.upgradeBackupDir()) != 0 {
		t.Fatalf("expected all backups and files removed")
	}
}

func TestBatchLosslessUpgradeSkipsLockedAndQualityGateRejectsBadCandidates(t *testing.T) {
	srv, mux, _, cleanup := newUpgradeSafetyTestServer(t, false)
	defer cleanup()

	// Enable LX manager (and Tier 2 fallback) so enqueue handlers accept requests without spawning Node.
	if err := srv.LX.SetEnabled(true); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}

	srcDir := t.TempDir()
	src, _ := srv.Store.SaveSource(model.Source{
		ID: "src-upg", Name: "Local", Type: model.SourceLocal, Path: srcDir, Enabled: true,
	})
	lockedPath := filepath.Join(srcDir, "locked.mp3")
	openPath := filepath.Join(srcDir, "open.mp3")
	_ = os.WriteFile(lockedPath, []byte("locked-mp3"), 0o644)
	_ = os.WriteFile(openPath, []byte("open-mp3"), 0o644)

	trLocked := model.Track{
		ID: "tr-upg-locked", Title: "Locked Song", Artist: "Artist A",
		Suffix: "mp3", BitRate: 128, SourceID: src.ID, SourceType: model.SourceLocal,
		Location: lockedPath, CanonicalKey: store.CanonicalTrackKey("Artist A", "Locked Song"),
	}
	trOpen := model.Track{
		ID: "tr-upg-open", Title: "Open Song", Artist: "Artist B",
		Suffix: "mp3", BitRate: 128, SourceID: src.ID, SourceType: model.SourceLocal,
		Location: openPath, CanonicalKey: store.CanonicalTrackKey("Artist B", "Open Song"),
	}
	_ = srv.Store.UpsertTrack(trLocked)
	_ = srv.Store.UpsertTrack(trOpen)
	if err := srv.Store.SetTrackAudioLocked(trLocked.ID, true); err != nil {
		t.Fatalf("SetTrackAudioLocked: %v", err)
	}

	// 1. Maintenance summary excludes locked track from nonLossless upgradeable count
	summary := srv.computeMaintenanceSummaryBase()
	if got := summary["nonLossless"].(int); got != 1 {
		t.Fatalf("expected maintenance summary nonLossless=1 (excluding locked track), got %d", got)
	}

	// 2. Playlist lossless upgrade skips locked track and reports reason
	pl, err := srv.Store.CreatePlaylist("Upgrade Test", "desc")
	if err != nil {
		t.Fatalf("CreatePlaylist: %v", err)
	}
	_, _ = srv.Store.AddTrackToPlaylist(pl.ID, trLocked.ID)
	_, _ = srv.Store.AddTrackToPlaylist(pl.ID, trOpen.ID)
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/playlists/"+pl.ID+"/backfill",
		strings.NewReader(`{"quality":"flac","includeLosslessUpgrade":true}`),
	)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST playlist backfill: got %d %s", rec.Code, rec.Body.String())
	}
	var bfResp struct {
		QueuedUpgrade int    `json:"queuedUpgrade"`
		Skipped       int    `json:"skipped"`
		SkippedLocked int    `json:"skippedLocked"`
		SkippedReason string `json:"skippedReason"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &bfResp); err != nil {
		t.Fatalf("decode backfill resp: %v", err)
	}
	if bfResp.QueuedUpgrade != 1 || bfResp.Skipped < 1 || bfResp.SkippedLocked != 1 || bfResp.SkippedReason != errAudioLockedMsg {
		t.Fatalf("expected 1 queued & 1 skippedLocked with reason %q, got %+v", errAudioLockedMsg, bfResp)
	}

	// 3. Even if a queued auto-resolve job targets a now-locked track, runAutoResolveDownload skips it immediately
	dm := &downloadManager{srv: srv}
	_, runErr := dm.runAutoResolveDownload(
		context.Background(),
		&model.DownloadJob{ID: "dl-locked-check", Title: trLocked.Title, Artist: trLocked.Artist, ReplaceTrackID: trLocked.ID, LosslessOnly: true},
		saveToLibraryParams{Title: trLocked.Title, Artist: trLocked.Artist, ReplaceTrackID: trLocked.ID, LosslessOnly: true},
		nil,
	)
	if !errors.Is(runErr, errAudioLocked) {
		t.Fatalf("expected runAutoResolveDownload to skip locked track with errAudioLocked, got %v", runErr)
	}

	// 4. Library-wide upgrade skips locked track too
	req = httptest.NewRequest(http.MethodPost, "/api/library/upgrade-lossless", strings.NewReader(`{}`))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST library upgrade-lossless: got %d %s", rec.Code, rec.Body.String())
	}
	var libResp struct {
		SkippedLocked int    `json:"skippedLocked"`
		SkippedReason string `json:"skippedReason"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &libResp)
	if libResp.SkippedLocked != 1 || libResp.SkippedReason != errAudioLockedMsg {
		t.Fatalf("expected library upgrade to report skippedLocked=1, got %+v", libResp)
	}

	// 5. Quality gate rejects fake-lossless, clipped, and phase-inverted candidates while leaving oldTrack intact
	if _, err := audioquality.AnalyzeFile(context.Background(), filepath.Join(t.TempDir(), "probe.wav")); errors.Is(err, audioquality.ErrToolMissing) {
		t.Skip("ffmpeg missing; skipping live quality gate WAV assertions")
	}

	cases := []struct {
		name string
		kind string
		want string
	}{
		{name: "fake_lossless", kind: "fake_lossless", want: "假无损"},
		{name: "severe_clipping", kind: "clipped", want: "削波"},
		{name: "phase_inverted", kind: "phase_inverted", want: "反相"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cand := filepath.Join(t.TempDir(), tc.name+".wav")
			writeSynthWAV(t, cand, 2.0, tc.kind)
			run, status, err := srv.beginUpgradeSafety(
				context.Background(),
				saveToLibraryParams{Title: trOpen.Title, Artist: trOpen.Artist, LosslessOnly: true, StrictFingerprint: false},
				trOpen,
				true,
				cand,
				".wav",
			)
			if run != nil {
				run.Close()
			}
			if status != http.StatusUnprocessableEntity || !errors.Is(err, errUpgradeGateRejected) {
				t.Fatalf("case %s: expected 422 errUpgradeGateRejected, got status=%d err=%v", tc.name, status, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("case %s: expected reject reason containing %q, got %q", tc.name, tc.want, err.Error())
			}
			// Rejected candidate must NOT leave stray backup files on disk
			if n := dirFilesBytes(srv.upgradeBackupDir()); n != 0 {
				t.Fatalf("case %s: expected 0 backup bytes after gate rejection, got %d", tc.name, n)
			}
			// Must NOT wrap ErrNoLosslessSource so candidate loops keep trying and preserve the real gate reason
			if errors.Is(err, lxsource.ErrNoLosslessSource) {
				t.Fatalf("case %s: gate rejection must not masquerade as ErrNoLosslessSource", tc.name)
			}
		})
	}
}
