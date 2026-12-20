package lyrics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"openmusic/server/internal/model"
)

// Scraper defines a pluggable online lyrics provider.
type Scraper interface {
	Fetch(ctx context.Context, tr model.Track) (rawLRC string, source string, err error)
}

// LrcLibScraper queries the public LrcLib API (https://lrclib.net/api/get).
type LrcLibScraper struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewLrcLibScraper constructs an LrcLibScraper with a bounded timeout.
func NewLrcLibScraper(baseURL string) *LrcLibScraper {
	clean := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	clean = strings.TrimSuffix(clean, "/api/get")
	if clean == "" {
		clean = "https://lrclib.net"
	}
	return &LrcLibScraper{
		BaseURL: clean,
		HTTPClient: &http.Client{
			Timeout: 8 * time.Second,
		},
	}
}

type lrcLibResponse struct {
	SyncedLyrics string `json:"syncedLyrics"`
	PlainLyrics  string `json:"plainLyrics"`
}

func (l *LrcLibScraper) Fetch(ctx context.Context, tr model.Track) (string, string, error) {
	if strings.TrimSpace(tr.Title) == "" {
		return "", "", errors.New("track title is empty")
	}
	q := url.Values{}
	q.Set("track_name", tr.Title)
	if tr.Artist != "" && tr.Artist != "Unknown Artist" {
		q.Set("artist_name", tr.Artist)
	}
	if tr.Album != "" && tr.Album != "Singles" {
		q.Set("album_name", tr.Album)
	}
	if tr.Duration > 0 {
		q.Set("duration", strconv.Itoa(tr.Duration))
	}

	endpoint := l.BaseURL + "/api/get?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", "Auralis/1.0")

	resp, err := l.HTTPClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return "", "", os.ErrNotExist
	}
	if resp.StatusCode >= 400 {
		return "", "", fmt.Errorf("lrclib status %d", resp.StatusCode)
	}

	var parsed lrcLibResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return "", "", err
	}
	if strings.TrimSpace(parsed.SyncedLyrics) != "" {
		return parsed.SyncedLyrics, "lrclib", nil
	}
	if strings.TrimSpace(parsed.PlainLyrics) != "" {
		return parsed.PlainLyrics, "lrclib", nil
	}
	return "", "", os.ErrNotExist
}

// CachePath returns the local lyrics cache file path inside dataDir.
func CachePath(dataDir, trackID string) string {
	safe := strings.NewReplacer("/", "_", "\\", "_", "\x00", "").Replace(strings.TrimSpace(trackID))
	safe = filepath.Base(safe)
	if safe == "" || safe == "." || safe == ".." {
		safe = "unknown"
	}
	return filepath.Join(dataDir, "lyrics_cache", safe+".lrc")
}

// ReadCached reads previously scraped lyrics from <dataDir>/lyrics_cache/<trackID>.lrc.
func ReadCached(dataDir, trackID string) (string, bool) {
	b, err := os.ReadFile(CachePath(dataDir, trackID))
	if err != nil || len(b) == 0 {
		return "", false
	}
	return string(b), true
}

// WriteCache persists scraped lyrics to <dataDir>/lyrics_cache/<trackID>.lrc,
// and also attempts to write a sidecar .lrc next to a local track if the directory is writable.
func WriteCache(dataDir string, tr model.Track, raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	cacheDir := filepath.Join(dataDir, "lyrics_cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(CachePath(dataDir, tr.ID), []byte(raw), 0o644); err != nil {
		return err
	}
	// Best-effort sidecar .lrc next to local audio (silently ignored on read-only mounts like /music:ro).
	if tr.SourceType == model.SourceLocal && tr.Location != "" {
		ext := filepath.Ext(tr.Location)
		sidecar := strings.TrimSuffix(tr.Location, ext) + ".lrc"
		if _, err := os.Stat(sidecar); errors.Is(err, os.ErrNotExist) {
			_ = os.WriteFile(sidecar, []byte(raw), 0o644)
		}
	}
	return nil
}
