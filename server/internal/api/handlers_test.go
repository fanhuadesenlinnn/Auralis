package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openmusic/server/internal/config"
	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
	"openmusic/server/internal/webdav"
)

func TestHealthStreamRangeAndSourceMasking(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.NewJSONStore(tmp)
	if err != nil {
		t.Fatal(err)
	}
	audioPath := filepath.Join(tmp, "sample.mp3")
	payload := []byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	if err := os.WriteFile(audioPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	lrcPath := filepath.Join(tmp, "sample.lrc")
	if err := os.WriteFile(lrcPath, []byte("[00:00.50]Test Lyric\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	_ = st.ReplaceSourceTracks("src-local", []model.Track{
		{
			ID:          "tr-test",
			Title:       "Sample",
			Artist:      "Tester",
			ArtistID:    "ar-test",
			Album:       "Suite",
			AlbumID:     "al-test",
			Size:        int64(len(payload)),
			Suffix:      "mp3",
			ContentType: "audio/mpeg",
			SourceID:    "src-local",
			SourceType:  model.SourceLocal,
			Location:    audioPath,
			LyricsPath:  lrcPath,
			HasLyrics:   true,
			AddedAt:     now,
			ModifiedAt:  now,
		},
	})

	srv := NewServer(config.Config{
		Version:       "0.1.0-test",
		AdminUser:     "admin",
		AdminPassword: "secret",
		PublicURL:     "http://localhost:8080",
	}, st, webdav.NewClient())
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	// 1. /api/health
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for /api/health, got %d", rec.Code)
	}

	// 2. /api/stream/{id} with Range header
	req = httptest.NewRequest(http.MethodGet, "/api/stream/tr-test", nil)
	req.Header.Set("Range", "bytes=0-9")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content, got %d", rec.Code)
	}
	if rec.Body.String() != "0123456789" {
		t.Fatalf("expected first 10 bytes, got %q", rec.Body.String())
	}

	// 3. /api/sources masks password
	body := bytes.NewBufferString(`{"name":"OpenList","type":"webdav","url":"http://127.0.0.1:5244/dav","username":"u","password":"topsecret"}`)
	req = httptest.NewRequest(http.MethodPost, "/api/sources", body)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for POST /api/sources, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "topsecret") {
		t.Fatalf("password leaked in API response: %s", rec.Body.String())
	}

	// 4. /api/lyrics/{id}
	req = httptest.NewRequest(http.MethodGet, "/api/lyrics/tr-test", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var lyr model.LyricsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &lyr); err != nil {
		t.Fatalf("decode lyrics: %v", err)
	}
	if !lyr.Synced || len(lyr.Lines) != 1 || lyr.Lines[0].Text != "Test Lyric" {
		t.Fatalf("unexpected lyrics payload: %+v", lyr)
	}
}

func TestAPIAuthAndReadOnlySourceGuard(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.NewJSONStore(tmp)
	if err != nil {
		t.Fatal(err)
	}
	roSrc, err := st.SaveSource(model.Source{
		ID:       "src-ro",
		Name:     "Local",
		Type:     model.SourceLocal,
		Path:     tmp,
		Enabled:  true,
		ReadOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	srv := NewServer(config.Config{
		Version:        "0.1.0-test",
		AdminUser:      "admin",
		AdminPassword:  "secret",
		APIAuthEnabled: true,
	}, st, webdav.NewClient())
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	// /api/health remains open for Docker HEALTHCHECK.
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for /api/health even with APIAuthEnabled, got %d", rec.Code)
	}

	// Protected endpoint rejects unauthenticated request.
	req = httptest.NewRequest(http.MethodGet, "/api/sources", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /api/sources, got %d", rec.Code)
	}

	// Authenticated DELETE on ReadOnly source returns 403.
	req = httptest.NewRequest(http.MethodDelete, "/api/sources/"+roSrc.ID, nil)
	req.SetBasicAuth("admin", "secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when deleting read-only source, got %d", rec.Code)
	}
}
