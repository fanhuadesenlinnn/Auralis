package lyrics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"openmusic/server/internal/model"
)

func TestLrcLibScraperAndCache(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/get" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("track_name") != "Test Song" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"syncedLyrics":"[00:01.00]Hello OpenMusic\n[00:04.50]Second line"}`))
	}))
	defer srv.Close()

	scraper := NewLrcLibScraper(srv.URL)
	tr := model.Track{ID: "tr-demo", Title: "Test Song", Artist: "Tester", Duration: 180}

	raw, src, err := scraper.Fetch(context.Background(), tr)
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	if src != "lrclib" || raw == "" {
		t.Fatalf("unexpected result src=%q raw=%q", src, raw)
	}

	dir := t.TempDir()
	if err := WriteCache(dir, tr, raw); err != nil {
		t.Fatalf("WriteCache failed: %v", err)
	}
	cached, ok := ReadCached(dir, tr.ID)
	if !ok || cached != raw {
		t.Fatalf("ReadCached mismatch: ok=%v cached=%q", ok, cached)
	}
}

func TestNewLrcLibScraperNormalizesBaseURL(t *testing.T) {
	cases := map[string]string{
		"":                              "https://lrclib.net",
		"https://lrclib.net/":           "https://lrclib.net",
		"https://lrclib.net/api/get":    "https://lrclib.net",
		"https://lrclib.net/api/get/":   "https://lrclib.net",
		" https://mirror.example.com/ ": "https://mirror.example.com",
	}
	for input, want := range cases {
		if got := NewLrcLibScraper(input).BaseURL; got != want {
			t.Errorf("NewLrcLibScraper(%q).BaseURL = %q, want %q", input, got, want)
		}
	}
}
