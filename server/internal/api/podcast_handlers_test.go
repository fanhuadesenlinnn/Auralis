package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"openmusic/server/internal/config"
	"openmusic/server/internal/model"
	"openmusic/server/internal/podcast"
	"openmusic/server/internal/store"
)

func TestPodcastEndpoints(t *testing.T) {
	audioData := []byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz")
	var feedSrv *httptest.Server
	feedSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed.xml":
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd" xmlns:podcast="https://podcastindex.org/namespace/1.0">
  <channel>
    <title>Handler Cast</title>
    <itunes:author>Tester</itunes:author>
    <item>
      <guid>h-ep-1</guid>
      <title>Episode Alpha</title>
      <pubDate>Wed, 22 Oct 2025 12:00:00 +0000</pubDate>
      <itunes:duration>200</itunes:duration>
      <description>00:00 Start
01:00 Topic</description>
      <enclosure url="` + feedSrv.URL + `/alpha.mp3" type="audio/mpeg"/>
      <podcast:transcript url="` + feedSrv.URL + `/alpha.vtt" type="text/vtt"/>
    </item>
  </channel>
</rss>`))
		case "/alpha.mp3":
			http.ServeContent(w, r, "alpha.mp3", time.Time{}, bytes.NewReader(audioData))
		case "/alpha.vtt":
			w.Header().Set("Content-Type", "text/vtt")
			_, _ = w.Write([]byte("WEBVTT\n\n00:00.000 --> 00:02.000\nWelcome to Alpha\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer feedSrv.Close()

	dir := t.TempDir()
	st, err := store.NewSQLiteStore(dir)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer st.Close()

	cfg := config.Config{
		DataDir:        dir,
		APIAuthEnabled: true,
		AdminUser:      "admin",
		AdminPassword:  "secret",
		AuthSecret:     "test-secret",
	}
	srv := NewServer(cfg, st, nil)
	defer srv.Close()

	if srv.Podcasts == nil {
		srv.Podcasts = podcast.NewManager(dir, srv.overseasHTTPClient)
		defer srv.Podcasts.Close()
	}
	srv.Podcasts.AllowPrivateURLs = true

	_, _ = st.SaveUser(model.User{Username: "listener", Password: "pw", Role: model.RoleListener})

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	// 1. Non-admin cannot subscribe (403)
	req := httptest.NewRequest(http.MethodPost, "/api/podcasts", bytes.NewBufferString(`{"feedUrl":"`+feedSrv.URL+`/feed.xml"}`))
	req.SetBasicAuth("listener", "pw")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("listener POST /api/podcasts = %d, want 403", rec.Code)
	}

	// 2. Admin subscribes (201)
	req = httptest.NewRequest(http.MethodPost, "/api/podcasts", bytes.NewBufferString(`{"feedUrl":"`+feedSrv.URL+`/feed.xml"}`))
	req.SetBasicAuth("admin", "secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("admin POST /api/podcasts = %d, body=%s", rec.Code, rec.Body.String())
	}
	var subResp struct {
		Podcast  podcast.Podcast   `json:"podcast"`
		Episodes []podcast.Episode `json:"episodes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &subResp); err != nil {
		t.Fatalf("unmarshal subResp: %v", err)
	}
	if subResp.Podcast.Title != "Handler Cast" || len(subResp.Episodes) != 1 {
		t.Fatalf("unexpected subscribe resp: %+v", subResp)
	}
	podID := subResp.Podcast.ID
	epID := subResp.Episodes[0].ID

	// 3. Listener lists latest episodes
	req = httptest.NewRequest(http.MethodGet, "/api/podcasts/episodes/latest?filter=unplayed&limit=10", nil)
	req.SetBasicAuth("listener", "pw")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET latest = %d, body=%s", rec.Code, rec.Body.String())
	}

	// 4. Stream upstream with Range passthrough
	req = httptest.NewRequest(http.MethodGet, "/api/podcasts/episodes/"+epID+"/stream", nil)
	req.Header.Set("Range", "bytes=0-9")
	req.SetBasicAuth("listener", "pw")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "0123456789" {
		t.Fatalf("upstream Range stream = %d body=%q, want 206 '0123456789'", rec.Code, rec.Body.String())
	}

	// 5. Admin downloads archive, then stream serves local archive with Range
	req = httptest.NewRequest(http.MethodPost, "/api/podcasts/episodes/"+epID+"/download", nil)
	req.SetBasicAuth("admin", "secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST download = %d, body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/podcasts/episodes/"+epID+"/stream", nil)
	req.Header.Set("Range", "bytes=10-15")
	req.SetBasicAuth("listener", "pw")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "ABCDEF" {
		t.Fatalf("local archive Range stream = %d body=%q, want 206 'ABCDEF'", rec.Code, rec.Body.String())
	}

	// 6. Transcript endpoint
	req = httptest.NewRequest(http.MethodGet, "/api/podcasts/episodes/"+epID+"/transcript", nil)
	req.SetBasicAuth("listener", "pw")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Welcome to Alpha") {
		t.Fatalf("GET transcript = %d, body=%s", rec.Code, rec.Body.String())
	}

	// 7. Update progress -> auto-complete at >=95%
	req = httptest.NewRequest(http.MethodPut, "/api/podcasts/episodes/"+epID+"/progress", bytes.NewBufferString(`{"positionSec":195,"duration":200}`))
	req.SetBasicAuth("listener", "pw")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT progress = %d, body=%s", rec.Code, rec.Body.String())
	}
	var progResp struct {
		Episode podcast.Episode `json:"episode"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &progResp)
	if !progResp.Episode.Completed {
		t.Fatalf("expected auto-completed=true, got %+v", progResp.Episode)
	}

	// 8. Export OPML
	req = httptest.NewRequest(http.MethodGet, "/api/podcasts/opml/export", nil)
	req.SetBasicAuth("listener", "pw")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<opml version=\"2.0\">") {
		t.Fatalf("GET opml export = %d, body=%s", rec.Code, rec.Body.String())
	}

	// 9. PATCH podcast autoDownloadCount & DELETE podcast
	req = httptest.NewRequest(http.MethodPatch, "/api/podcasts/"+podID, bytes.NewBufferString(`{"autoDownloadCount":3}`))
	req.SetBasicAuth("admin", "secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH podcast = %d, body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/podcasts/"+podID, nil)
	req.SetBasicAuth("admin", "secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE podcast = %d, body=%s", rec.Code, rec.Body.String())
	}
}
