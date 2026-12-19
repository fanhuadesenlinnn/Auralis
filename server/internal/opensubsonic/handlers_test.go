package opensubsonic

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"openmusic/server/internal/api"
	"openmusic/server/internal/config"
	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
	"openmusic/server/internal/webdav"
)

func TestOpenSubsonicAuthAndEndpoints(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.NewJSONStore(tmp)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	_ = st.ReplaceSourceTracks("src-1", []model.Track{
		{
			ID:          "tr-1",
			Title:       "Blue Sky",
			Artist:      "Aria",
			ArtistID:    "ar-1",
			Album:       "Horizons",
			AlbumID:     "al-1",
			Suffix:      "flac",
			ContentType: "audio/flac",
			SourceID:    "src-1",
			SourceType:  model.SourceLocal,
			AddedAt:     now,
			ModifiedAt:  now,
		},
	})

	cfg := config.Config{
		Version:       "0.1.0-test",
		AdminUser:     "admin",
		AdminPassword: "openmusic",
	}
	apiSrv := api.NewServer(cfg, st, webdav.NewClient())
	sub := NewHandler(cfg, st, apiSrv)
	mux := http.NewServeMux()
	sub.RegisterRoutes(mux)

	salt := "abcdef"
	sum := md5.Sum([]byte("openmusic" + salt))
	token := hex.EncodeToString(sum[:])

	// JSON ping with token + salt
	req := httptest.NewRequest(http.MethodGet, "/rest/ping.view?u=admin&s="+salt+"&t="+token+"&f=json", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var ping map[string]map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &ping); err != nil {
		t.Fatalf("decode ping json: %v", err)
	}
	if ping["subsonic-response"]["status"] != "ok" {
		t.Fatalf("expected status ok, got %+v", ping)
	}

	// XML getArtists
	req = httptest.NewRequest(http.MethodGet, "/rest/getArtists.view?u=admin&p=openmusic", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `<subsonic-response`) || !strings.Contains(rec.Body.String(), `name="Aria"`) {
		t.Fatalf("unexpected xml getArtists response: %s", rec.Body.String())
	}

	// JSON search3
	req = httptest.NewRequest(http.MethodGet, "/rest/search3.view?u=admin&s="+salt+"&t="+token+"&f=json&query=Blue", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "Blue Sky") {
		t.Fatalf("expected search3 to return Blue Sky, got %s", rec.Body.String())
	}

	// Bad credentials -> code 40
	req = httptest.NewRequest(http.MethodGet, "/rest/ping.view?u=admin&p=wrong&f=json", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `"code":40`) {
		t.Fatalf("expected error code 40, got %s", rec.Body.String())
	}

	// POST formPost extension support + XML extensions output
	formBody := strings.NewReader("u=admin&p=openmusic")
	req = httptest.NewRequest(http.MethodPost, "/rest/getOpenSubsonicExtensions.view", formBody)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `name="formPost"`) {
		t.Fatalf("expected XML openSubsonicExtensions with formPost, got %s", rec.Body.String())
	}
}
