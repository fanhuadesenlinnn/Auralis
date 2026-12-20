package lyrics

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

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

func TestLrcLibFuzzyFallbackAndScoring(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/get":
			http.NotFound(w, r)
		case "/api/search":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[
				{"id":1,"trackName":"Completely Different","artistName":"Other","duration":200,"syncedLyrics":"[00:01.00]Wrong"},
				{"id":2,"trackName":"Midnight City (Remastered)","artistName":"M83","albumName":"Hurry Up","duration":244,"plainLyrics":"Waiting in a car"},
				{"id":3,"trackName":"Midnight City","artistName":"M83","albumName":"Hurry Up","duration":243,"syncedLyrics":"[00:10.00]Waiting in a car\n[00:15.00]Waiting for a ride"}
			]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	scraper := NewLrcLibScraper(srv.URL)
	tr := model.Track{ID: "tr-m83", Title: "Midnight City", Artist: "M83", Duration: 243}

	raw, src, err := scraper.Fetch(context.Background(), tr)
	if err != nil {
		t.Fatalf("Fetch fuzzy fallback failed: %v", err)
	}
	if src != "lrclib" {
		t.Fatalf("expected source lrclib, got %q", src)
	}
	if raw != "[00:10.00]Waiting in a car\n[00:15.00]Waiting for a ride" {
		t.Fatalf("expected best synced candidate, got %q", raw)
	}

	candidates, err := scraper.SearchCandidates(context.Background(), "Midnight City", "M83")
	if err != nil {
		t.Fatalf("SearchCandidates failed: %v", err)
	}
	if len(candidates) != 3 {
		t.Fatalf("expected 3 candidates, got %d", len(candidates))
	}
	if candidates[0].ID != 3 || !candidates[0].Synced || candidates[0].Preview == "" {
		t.Fatalf("expected candidate #3 ranked first with preview, got %+v", candidates[0])
	}
}

func TestLrcLibNegativeTTLCache(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/api/get" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/api/search" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	scraper := NewLrcLibScraper(srv.URL)
	scraper.negTTL = 100 * time.Millisecond
	tr := model.Track{ID: "tr-obscure", Title: "Obscure Demo", Artist: "Nobody", Duration: 120}

	_, _, err := scraper.Fetch(context.Background(), tr)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist, got %v", err)
	}
	firstHits := hits.Load()
	if firstHits == 0 {
		t.Fatalf("expected server to be queried on first miss")
	}

	// Second call within TTL should hit negative cache with zero HTTP requests.
	_, _, err = scraper.Fetch(context.Background(), tr)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist from negative cache, got %v", err)
	}
	if hits.Load() != firstHits {
		t.Fatalf("expected negative cache hit without HTTP call: before=%d after=%d", firstHits, hits.Load())
	}

	// After TTL expires, it should query again.
	time.Sleep(120 * time.Millisecond)
	_, _, err = scraper.Fetch(context.Background(), tr)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist after TTL expiry, got %v", err)
	}
	if hits.Load() <= firstHits {
		t.Fatalf("expected new HTTP request after TTL expiry")
	}
}

func TestSaveCustomLyrics(t *testing.T) {
	dir := t.TempDir()
	raw := "[00:05.00]Custom synced line"
	if err := SaveCustom(dir, "tr-custom", raw); err != nil {
		t.Fatalf("SaveCustom failed: %v", err)
	}
	got, ok := ReadCached(dir, "tr-custom")
	if !ok || got != raw {
		t.Fatalf("ReadCached mismatch: ok=%v got=%q", ok, got)
	}
	// Clearing with empty content removes cached file cleanly.
	if err := SaveCustom(dir, "tr-custom", "   "); err != nil {
		t.Fatalf("SaveCustom clear failed: %v", err)
	}
	if _, ok := ReadCached(dir, "tr-custom"); ok {
		t.Fatalf("expected cached lyrics to be removed")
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
