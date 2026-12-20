package api

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openmusic/server/internal/config"
	"openmusic/server/internal/lyrics"
	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
	"openmusic/server/internal/webdav"
)

func setupCurationServer(t *testing.T, authEnabled bool) (*Server, *http.ServeMux, string) {
	t.Helper()
	musicDir := t.TempDir()
	dataDir := t.TempDir()

	st, err := store.NewSQLiteStore(dataDir)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	_, _ = st.SaveUser(model.User{Username: "admin", Password: "secret", Role: model.RoleAdmin})
	_, _ = st.SaveUser(model.User{Username: "listener", Password: "userpass", Role: model.RoleListener})

	_, err = st.SaveSource(model.Source{
		ID:      "src-local-1",
		Name:    "Local Test",
		Type:    model.SourceLocal,
		Path:    musicDir,
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}

	cfg := config.Config{
		DataDir:              dataDir,
		StoreDriver:          "sqlite",
		AdminUser:            "admin",
		AdminPassword:        "secret",
		APIAuthEnabled:       authEnabled,
		LyricsScraperEnabled: false,
		Version:              "1.0.0",
	}
	srv := NewServer(cfg, st, webdav.NewClient())
	t.Cleanup(func() { srv.Close() })

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	return srv, mux, musicDir
}

func makeID3v2MP3WithUSLT(title, artist, lyricsText string) []byte {
	var frames bytes.Buffer
	writeTextFrame := func(id, val string) {
		payload := append([]byte{3}, []byte(val)...) // UTF-8
		frames.WriteString(id)
		_ = binary.Write(&frames, binary.BigEndian, uint32(len(payload)))
		frames.Write([]byte{0, 0})
		frames.Write(payload)
	}
	if title != "" {
		writeTextFrame("TIT2", title)
	}
	if artist != "" {
		writeTextFrame("TPE1", artist)
	}
	if lyricsText != "" {
		var payload bytes.Buffer
		payload.WriteByte(3)       // UTF-8
		payload.WriteString("eng") // language
		payload.WriteByte(0)       // empty description + null terminator
		payload.WriteString(lyricsText)
		frames.WriteString("USLT")
		_ = binary.Write(&frames, binary.BigEndian, uint32(payload.Len()))
		frames.Write([]byte{0, 0})
		frames.Write(payload.Bytes())
	}
	tagBody := frames.Bytes()
	sz := len(tagBody)
	hdr := []byte{
		'I', 'D', '3', 3, 0, 0,
		byte((sz >> 21) & 0x7f),
		byte((sz >> 14) & 0x7f),
		byte((sz >> 7) & 0x7f),
		byte(sz & 0x7f),
	}
	out := append(hdr, tagBody...)
	out = append(out, make([]byte, 256)...)
	return out
}

func makePNGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 120, G: 80, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestAsyncIncrementalScanAndSourceScan(t *testing.T) {
	srv, mux, musicDir := setupCurationServer(t, false)
	mp3Path := filepath.Join(musicDir, "Song Alpha - Artist A.mp3")
	if err := os.WriteFile(mp3Path, makeID3v2MP3WithUSLT("Song Alpha", "Artist A", ""), 0o644); err != nil {
		t.Fatal(err)
	}

	// Async scan
	req := httptest.NewRequest(http.MethodPost, "/api/library/scan?async=1", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("async scan status = %d, want 202, body=%s", rec.Code, rec.Body.String())
	}

	// Poll /api/library/scan/status until done
	deadline := time.Now().Add(5 * time.Second)
	var st ScanState
	for time.Now().Before(deadline) {
		sreq := httptest.NewRequest(http.MethodGet, "/api/library/scan/status", nil)
		srec := httptest.NewRecorder()
		mux.ServeHTTP(srec, sreq)
		if srec.Code != http.StatusOK {
			t.Fatalf("scan status = %d", srec.Code)
		}
		if err := json.Unmarshal(srec.Body.Bytes(), &st); err != nil {
			t.Fatal(err)
		}
		if !st.Running && st.LastResult != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st.Running || st.LastResult == nil || st.LastResult.Tracks != 1 {
		t.Fatalf("unexpected scan state after async scan: %+v", st)
	}

	tracks := srv.Store.ListTracks(model.TrackQuery{})
	if len(tracks) != 1 {
		t.Fatalf("expected 1 track, got %d", len(tracks))
	}
	origAdded := tracks[0].AddedAt

	// Sleep briefly and run per-source sync scan; AddedAt must be preserved.
	time.Sleep(15 * time.Millisecond)
	srcReq := httptest.NewRequest(http.MethodPost, "/api/sources/src-local-1/scan", nil)
	srcRec := httptest.NewRecorder()
	mux.ServeHTTP(srcRec, srcReq)
	if srcRec.Code != http.StatusOK {
		t.Fatalf("source scan status = %d, body=%s", srcRec.Code, srcRec.Body.String())
	}
	reloaded, err := srv.Store.GetTrack(tracks[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.AddedAt.Equal(origAdded) {
		t.Fatalf("AddedAt changed on incremental rescan: got %v, want %v", reloaded.AddedAt, origAdded)
	}

	// Non-existent source returns 404
	badReq := httptest.NewRequest(http.MethodPost, "/api/sources/no-such-source/scan", nil)
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusNotFound {
		t.Fatalf("missing source scan status = %d, want 404", badRec.Code)
	}
}

func TestEmbeddedLyricsSearchAndSave(t *testing.T) {
	srv, mux, musicDir := setupCurationServer(t, false)
	embeddedLRC := "[00:01.00]Hello from embedded USLT"
	mp3Path := filepath.Join(musicDir, "Embedded Song - Singer.mp3")
	if err := os.WriteFile(mp3Path, makeID3v2MP3WithUSLT("Embedded Song", "Singer", embeddedLRC), 0o644); err != nil {
		t.Fatal(err)
	}
	plainPath := filepath.Join(musicDir, "Plain Song - Singer.mp3")
	if err := os.WriteFile(plainPath, makeID3v2MP3WithUSLT("Plain Song", "Singer", ""), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := srv.ScanAll(httptest.NewRequest(http.MethodGet, "/", nil).Context()); err != nil {
		t.Fatal(err)
	}

	var embID, plainID string
	for _, tr := range srv.Store.ListTracks(model.TrackQuery{}) {
		if tr.Title == "Embedded Song" {
			embID = tr.ID
		} else if tr.Title == "Plain Song" {
			plainID = tr.ID
		}
	}

	// 1. Embedded lyrics resolution
	req := httptest.NewRequest(http.MethodGet, "/api/lyrics/"+embID, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET embedded lyrics = %d", rec.Code)
	}
	var lyr model.LyricsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &lyr); err != nil {
		t.Fatal(err)
	}
	if lyr.Source != "embedded" || !lyr.Synced || len(lyr.Lines) != 1 {
		t.Fatalf("expected embedded synced lyrics, got %+v", lyr)
	}

	// 2. Manual lyrics search via mock LrcLib server
	mockLrc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/search" {
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id":           42,
					"trackName":    "Plain Song",
					"artistName":   "Singer",
					"albumName":    "Album X",
					"duration":     180,
					"syncedLyrics": "[00:02.00]Candidate line",
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer mockLrc.Close()
	srv.Scraper = lyrics.NewLrcLibScraper(mockLrc.URL)

	sreq := httptest.NewRequest(http.MethodGet, "/api/lyrics/"+plainID+"/search", nil)
	srec := httptest.NewRecorder()
	mux.ServeHTTP(srec, sreq)
	if srec.Code != http.StatusOK {
		t.Fatalf("GET lyrics search = %d, body=%s", srec.Code, srec.Body.String())
	}
	var searchResp struct {
		Candidates []lyrics.Candidate `json:"candidates"`
	}
	if err := json.Unmarshal(srec.Body.Bytes(), &searchResp); err != nil {
		t.Fatal(err)
	}
	if len(searchResp.Candidates) != 1 || searchResp.Candidates[0].Title != "Plain Song" {
		t.Fatalf("unexpected candidates: %+v", searchResp.Candidates)
	}

	// 3. Save custom lyrics via PUT /api/lyrics/{id}
	customBody := `{"raw":"[00:05.00]Custom saved line"}`
	preq := httptest.NewRequest(http.MethodPut, "/api/lyrics/"+plainID, strings.NewReader(customBody))
	prec := httptest.NewRecorder()
	mux.ServeHTTP(prec, preq)
	if prec.Code != http.StatusOK {
		t.Fatalf("PUT lyrics = %d, body=%s", prec.Code, prec.Body.String())
	}
	var savedLyr model.LyricsResponse
	if err := json.Unmarshal(prec.Body.Bytes(), &savedLyr); err != nil {
		t.Fatal(err)
	}
	if !savedLyr.Synced || len(savedLyr.Lines) != 1 || savedLyr.Lines[0].Text != "Custom saved line" {
		t.Fatalf("unexpected saved lyrics: %+v", savedLyr)
	}

	// Subsequent GET resolves cached custom lyrics
	greq := httptest.NewRequest(http.MethodGet, "/api/lyrics/"+plainID, nil)
	grec := httptest.NewRecorder()
	mux.ServeHTTP(grec, greq)
	var loadedLyr model.LyricsResponse
	_ = json.Unmarshal(grec.Body.Bytes(), &loadedLyr)
	if loadedLyr.Source != "cache" || len(loadedLyr.Lines) != 1 {
		t.Fatalf("expected cached custom lyrics, got %+v", loadedLyr)
	}
}

func TestTrackCurationPatchCoverDelete(t *testing.T) {
	srv, mux, musicDir := setupCurationServer(t, true)
	mp3Path := filepath.Join(musicDir, "CurateMe.mp3")
	if err := os.WriteFile(mp3Path, makeID3v2MP3WithUSLT("Old Title", "Old Artist", ""), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.ScanAll(httptest.NewRequest(http.MethodGet, "/", nil).Context()); err != nil {
		t.Fatal(err)
	}
	tr := srv.Store.ListTracks(model.TrackQuery{})[0]

	// Listener cannot PATCH
	lreq := httptest.NewRequest(http.MethodPatch, "/api/tracks/"+tr.ID, strings.NewReader(`{"title":"Hacked"}`))
	lreq.SetBasicAuth("listener", "userpass")
	lrec := httptest.NewRecorder()
	mux.ServeHTTP(lrec, lreq)
	if lrec.Code != http.StatusForbidden {
		t.Fatalf("listener PATCH status = %d, want 403", lrec.Code)
	}

	// Admin PATCH succeeds and survives rescan
	preq := httptest.NewRequest(http.MethodPatch, "/api/tracks/"+tr.ID, strings.NewReader(`{"title":"New Title","artist":"New Artist","year":2025}`))
	preq.SetBasicAuth("admin", "secret")
	prec := httptest.NewRecorder()
	mux.ServeHTTP(prec, preq)
	if prec.Code != http.StatusOK {
		t.Fatalf("admin PATCH status = %d, body=%s", prec.Code, prec.Body.String())
	}
	var updated model.Track
	_ = json.Unmarshal(prec.Body.Bytes(), &updated)
	if updated.Title != "New Title" || updated.Artist != "New Artist" || updated.Year != 2025 {
		t.Fatalf("unexpected patched track: %+v", updated)
	}

	// Upload custom cover via multipart form
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, err := mw.CreateFormFile("file", "cover.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(makePNGBytes(t, 16, 16))
	_ = mw.Close()

	creq := httptest.NewRequest(http.MethodPut, "/api/tracks/"+tr.ID+"/cover", &mpBuf)
	creq.Header.Set("Content-Type", mw.FormDataContentType())
	creq.SetBasicAuth("admin", "secret")
	crec := httptest.NewRecorder()
	mux.ServeHTTP(crec, creq)
	if crec.Code != http.StatusOK {
		t.Fatalf("PUT cover status = %d, body=%s", crec.Code, crec.Body.String())
	}

	// Reject non-image cover upload
	badCoverReq := httptest.NewRequest(http.MethodPut, "/api/tracks/"+tr.ID+"/cover", strings.NewReader("not an image"))
	badCoverReq.SetBasicAuth("admin", "secret")
	badCoverRec := httptest.NewRecorder()
	mux.ServeHTTP(badCoverRec, badCoverReq)
	if badCoverRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid cover status = %d, want 400", badCoverRec.Code)
	}

	// Serve cover returns PNG
	getCoverReq := httptest.NewRequest(http.MethodGet, "/api/cover/"+tr.ID, nil)
	getCoverReq.SetBasicAuth("admin", "secret")
	getCoverRec := httptest.NewRecorder()
	mux.ServeHTTP(getCoverRec, getCoverReq)
	if getCoverRec.Code != http.StatusOK || !strings.Contains(getCoverRec.Header().Get("Content-Type"), "image/png") {
		t.Fatalf("GET custom cover = %d, ct=%q", getCoverRec.Code, getCoverRec.Header().Get("Content-Type"))
	}

	// DELETE with ?deleteFile=1 removes track and local file
	dreq := httptest.NewRequest(http.MethodDelete, "/api/tracks/"+tr.ID+"?deleteFile=1", nil)
	dreq.SetBasicAuth("admin", "secret")
	drec := httptest.NewRecorder()
	mux.ServeHTTP(drec, dreq)
	if drec.Code != http.StatusOK {
		t.Fatalf("DELETE track status = %d, body=%s", drec.Code, drec.Body.String())
	}
	if _, err := srv.Store.GetTrack(tr.ID); err == nil {
		t.Fatalf("track should be deleted from store")
	}
	if _, err := os.Stat(mp3Path); !os.IsNotExist(err) {
		t.Fatalf("expected local file to be deleted, stat err=%v", err)
	}
}

func TestPlaylistReorderExportImport(t *testing.T) {
	srv, mux, musicDir := setupCurationServer(t, false)
	_ = os.WriteFile(filepath.Join(musicDir, "One.mp3"), makeID3v2MP3WithUSLT("Track One", "Artist X", ""), 0o644)
	_ = os.WriteFile(filepath.Join(musicDir, "Two.mp3"), makeID3v2MP3WithUSLT("Track Two", "Artist Y", ""), 0o644)
	if _, err := srv.ScanAll(httptest.NewRequest(http.MethodGet, "/", nil).Context()); err != nil {
		t.Fatal(err)
	}
	tracks := srv.Store.ListTracks(model.TrackQuery{Sort: "title"})
	if len(tracks) != 2 {
		t.Fatalf("expected 2 tracks, got %d", len(tracks))
	}

	pl, err := srv.Store.CreatePlaylist("My List", "desc")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = srv.Store.AddTrackToPlaylist(pl.ID, tracks[0].ID)
	_, _ = srv.Store.AddTrackToPlaylist(pl.ID, tracks[1].ID)

	// Reorder
	orderBody, _ := json.Marshal(map[string]any{"trackIds": []string{tracks[1].ID, tracks[0].ID}})
	oreq := httptest.NewRequest(http.MethodPut, "/api/playlists/"+pl.ID+"/order", bytes.NewReader(orderBody))
	orec := httptest.NewRecorder()
	mux.ServeHTTP(orec, oreq)
	if orec.Code != http.StatusOK {
		t.Fatalf("PUT order status = %d, body=%s", orec.Code, orec.Body.String())
	}
	var reordered model.Playlist
	_ = json.Unmarshal(orec.Body.Bytes(), &reordered)
	if len(reordered.TrackIDs) != 2 || reordered.TrackIDs[0] != tracks[1].ID {
		t.Fatalf("unexpected reordered trackIds: %+v", reordered.TrackIDs)
	}

	// Export M3U8
	ereq := httptest.NewRequest(http.MethodGet, "/api/playlists/"+pl.ID+"/export?format=m3u8", nil)
	erec := httptest.NewRecorder()
	mux.ServeHTTP(erec, ereq)
	if erec.Code != http.StatusOK || !strings.Contains(erec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("export m3u8 status=%d, cd=%q", erec.Code, erec.Header().Get("Content-Disposition"))
	}
	m3uBody := erec.Body.String()
	if !strings.HasPrefix(m3uBody, "#EXTM3U") || !strings.Contains(m3uBody, "Artist Y - Track Two") {
		t.Fatalf("unexpected m3u8 content: %s", m3uBody)
	}

	// Export JSON
	jreq := httptest.NewRequest(http.MethodGet, "/api/playlists/"+pl.ID+"/export?format=json", nil)
	jrec := httptest.NewRecorder()
	mux.ServeHTTP(jrec, jreq)
	if jrec.Code != http.StatusOK || !strings.Contains(jrec.Header().Get("Content-Disposition"), ".json") {
		t.Fatalf("export json status=%d, cd=%q", jrec.Code, jrec.Header().Get("Content-Disposition"))
	}

	// Import M3U8 with 1 matched + 1 unmatched
	importPayload, _ := json.Marshal(map[string]any{
		"name":    "Imported M3U",
		"format":  "m3u8",
		"content": "#EXTM3U\n#EXTINF:200,Artist X - Track One\n/nonexistent/path.mp3\n#EXTINF:180,Ghost Artist - Missing Song\n/ghost.mp3\n",
	})
	ireq := httptest.NewRequest(http.MethodPost, "/api/playlists/import", bytes.NewReader(importPayload))
	irec := httptest.NewRecorder()
	mux.ServeHTTP(irec, ireq)
	if irec.Code != http.StatusCreated {
		t.Fatalf("import m3u8 status = %d, body=%s", irec.Code, irec.Body.String())
	}
	var impResp struct {
		Playlist  model.Playlist `json:"playlist"`
		Matched   int            `json:"matched"`
		Unmatched int            `json:"unmatched"`
	}
	_ = json.Unmarshal(irec.Body.Bytes(), &impResp)
	if impResp.Matched != 1 || impResp.Unmatched != 1 || impResp.Playlist.TrackCount != 2 {
		t.Fatalf("unexpected import result: %+v", impResp)
	}
}

func TestDuplicatesStatsAndBackupExport(t *testing.T) {
	srv, mux, musicDir := setupCurationServer(t, true)
	_ = os.WriteFile(filepath.Join(musicDir, "dup1.mp3"), makeID3v2MP3WithUSLT("Same Song", "Same Artist", ""), 0o644)
	_ = os.WriteFile(filepath.Join(musicDir, "dup2.mp3"), makeID3v2MP3WithUSLT("Same Song", "Same Artist", ""), 0o644)
	if _, err := srv.ScanAll(httptest.NewRequest(http.MethodGet, "/", nil).Context()); err != nil {
		t.Fatal(err)
	}
	tracks := srv.Store.ListTracks(model.TrackQuery{})
	if len(tracks) != 2 {
		t.Fatalf("expected 2 tracks, got %d", len(tracks))
	}

	// Duplicates
	dreq := httptest.NewRequest(http.MethodGet, "/api/library/duplicates", nil)
	dreq.SetBasicAuth("admin", "secret")
	drec := httptest.NewRecorder()
	mux.ServeHTTP(drec, dreq)
	if drec.Code != http.StatusOK {
		t.Fatalf("GET duplicates status=%d", drec.Code)
	}
	var dupResp struct {
		Groups [][]model.Track `json:"groups"`
	}
	_ = json.Unmarshal(drec.Body.Bytes(), &dupResp)
	if len(dupResp.Groups) != 1 || len(dupResp.Groups[0]) != 2 {
		t.Fatalf("expected 1 duplicate group of 2, got %+v", dupResp.Groups)
	}

	// Record a play and fetch stats
	_ = srv.Store.RecordPlay("admin", tracks[0].ID, time.Now())
	sreq := httptest.NewRequest(http.MethodGet, "/api/stats?range=7d", nil)
	sreq.SetBasicAuth("admin", "secret")
	srec := httptest.NewRecorder()
	mux.ServeHTTP(srec, sreq)
	if srec.Code != http.StatusOK {
		t.Fatalf("GET stats status=%d", srec.Code)
	}
	var stats model.ListeningStats
	_ = json.Unmarshal(srec.Body.Bytes(), &stats)
	if stats.Range != "7d" || stats.TotalPlays != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	// Backup export: listener forbidden, admin succeeds with SQLite header
	lreq := httptest.NewRequest(http.MethodGet, "/api/backup/export", nil)
	lreq.SetBasicAuth("listener", "userpass")
	lrec := httptest.NewRecorder()
	mux.ServeHTTP(lrec, lreq)
	if lrec.Code != http.StatusForbidden {
		t.Fatalf("listener backup status=%d, want 403", lrec.Code)
	}

	breq := httptest.NewRequest(http.MethodGet, "/api/backup/export", nil)
	breq.SetBasicAuth("admin", "secret")
	brec := httptest.NewRecorder()
	mux.ServeHTTP(brec, breq)
	if brec.Code != http.StatusOK {
		t.Fatalf("admin backup status=%d, body=%s", brec.Code, brec.Body.String())
	}
	if !strings.Contains(brec.Header().Get("Content-Disposition"), "auralis-backup-") {
		t.Fatalf("unexpected Content-Disposition: %q", brec.Header().Get("Content-Disposition"))
	}
	if !bytes.HasPrefix(brec.Body.Bytes(), []byte("SQLite format 3")) {
		t.Fatalf("backup payload does not start with SQLite header")
	}
}

func TestDownloadQueueLifecycle(t *testing.T) {
	srv, mux, _ := setupCurationServer(t, true)

	// Listener cannot enqueue
	lreq := httptest.NewRequest(http.MethodPost, "/api/downloads", strings.NewReader(`{"token":"tok-1","title":"Song"}`))
	lreq.SetBasicAuth("listener", "userpass")
	lrec := httptest.NewRecorder()
	mux.ServeHTTP(lrec, lreq)
	if lrec.Code != http.StatusForbidden {
		t.Fatalf("listener POST /api/downloads = %d, want 403", lrec.Code)
	}

	// Admin batch enqueue -> 202 Accepted
	batchBody := `{"items":[{"token":"tok-a","title":"Track A","artist":"Art A"},{"token":"tok-b","title":"Track B","artist":"Art B"}]}`
	preq := httptest.NewRequest(http.MethodPost, "/api/downloads", strings.NewReader(batchBody))
	preq.SetBasicAuth("admin", "secret")
	prec := httptest.NewRecorder()
	mux.ServeHTTP(prec, preq)
	if prec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/downloads = %d, want 202, body=%s", prec.Code, prec.Body.String())
	}
	var createResp struct {
		Jobs []model.DownloadJob `json:"jobs"`
	}
	_ = json.Unmarshal(prec.Body.Bytes(), &createResp)
	if len(createResp.Jobs) != 2 {
		t.Fatalf("expected 2 jobs, got %d", len(createResp.Jobs))
	}
	jobID := createResp.Jobs[0].ID

	// Wait for background worker to attempt job (expected to fail since LX has no scripts configured)
	deadline := time.Now().Add(5 * time.Second)
	var job model.DownloadJob
	for time.Now().Before(deadline) {
		j, err := srv.Store.GetDownloadJob(jobID)
		if err == nil && j.Status == "failed" {
			job = j
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.Status != "failed" {
		t.Fatalf("expected job to reach failed status, got %q", job.Status)
	}

	// GET /api/downloads lists both jobs
	greq := httptest.NewRequest(http.MethodGet, "/api/downloads", nil)
	greq.SetBasicAuth("admin", "secret")
	grec := httptest.NewRecorder()
	mux.ServeHTTP(grec, greq)
	if grec.Code != http.StatusOK {
		t.Fatalf("GET /api/downloads = %d", grec.Code)
	}
	var listResp struct {
		Jobs []model.DownloadJob `json:"jobs"`
	}
	_ = json.Unmarshal(grec.Body.Bytes(), &listResp)
	if len(listResp.Jobs) != 2 {
		t.Fatalf("expected 2 listed jobs, got %d", len(listResp.Jobs))
	}

	// Retry failed job -> resets to queued
	rreq := httptest.NewRequest(http.MethodPost, "/api/downloads/"+jobID+"/retry", nil)
	rreq.SetBasicAuth("admin", "secret")
	rrec := httptest.NewRecorder()
	mux.ServeHTTP(rrec, rreq)
	if rrec.Code != http.StatusOK {
		t.Fatalf("POST retry = %d, body=%s", rrec.Code, rrec.Body.String())
	}
	var retried model.DownloadJob
	_ = json.Unmarshal(rrec.Body.Bytes(), &retried)
	if retried.Status != "queued" || retried.Error != "" {
		t.Fatalf("expected retried job to be queued with empty error, got %+v", retried)
	}

	// Delete job
	dreq := httptest.NewRequest(http.MethodDelete, "/api/downloads/"+jobID, nil)
	dreq.SetBasicAuth("admin", "secret")
	drec := httptest.NewRecorder()
	mux.ServeHTTP(drec, dreq)
	if drec.Code != http.StatusOK {
		t.Fatalf("DELETE download = %d, body=%s", drec.Code, drec.Body.String())
	}
	if _, err := srv.Store.GetDownloadJob(jobID); err == nil {
		t.Fatalf("expected job to be deleted")
	}
}
