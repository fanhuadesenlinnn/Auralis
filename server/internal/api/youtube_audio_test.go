package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"openmusic/server/internal/config"
	"openmusic/server/internal/scanner"
)

func TestServeYoutubeAudioSingleflightDedup(t *testing.T) {
	dataDir := t.TempDir()
	srv := &Server{Cfg: config.Config{DataDir: dataDir}}

	origDL := ytdlpDownloadRunner
	origFF := ffmpegPostRunner
	defer func() {
		ytdlpDownloadRunner = origDL
		ffmpegPostRunner = origFF
	}()

	var dlCount atomic.Int32
	var ffCount atomic.Int32
	payload := strings.Repeat("M4A-AUDIO-FRAME-", 64)

	ytdlpDownloadRunner = func(ctx context.Context, rawURL, tmpDir, proxyURL string) (string, error) {
		dlCount.Add(1)
		time.Sleep(60 * time.Millisecond)
		p := filepath.Join(tmpDir, "raw.m4a")
		if err := os.WriteFile(p, []byte(payload), 0o644); err != nil {
			return "", err
		}
		return p, nil
	}
	ffmpegPostRunner = func(ctx context.Context, ffmpegBin string, args []string) error {
		ffCount.Add(1)
		return nil
	}

	const concurrency = 6
	var wg sync.WaitGroup
	errs := make(chan string, concurrency)
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/api/stream", nil)
			if idx%2 == 1 {
				req.Header.Set("Range", "bytes=0-31")
			}
			rr := httptest.NewRecorder()
			srv.serveYoutubeAudio(rr, req, "dQw4w9WgXcQ")
			if idx%2 == 1 {
				if rr.Code != http.StatusPartialContent || rr.Body.Len() != 32 {
					errs <- "unexpected partial response"
					return
				}
			} else {
				if rr.Code != http.StatusOK || rr.Body.String() != payload {
					errs <- "unexpected full response"
					return
				}
			}
			if ct := rr.Header().Get("Content-Type"); ct != "audio/mp4" {
				errs <- "unexpected content-type: " + ct
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}
	if got := dlCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 yt-dlp download under singleflight, got %d", got)
	}
	if got := ffCount.Load(); got != 0 {
		t.Fatalf("expected 0 ffmpeg transcodes for native .m4a, got %d", got)
	}
}

func TestServeYoutubeAudioTranscodesWebmToM4A(t *testing.T) {
	dataDir := t.TempDir()
	srv := &Server{Cfg: config.Config{DataDir: dataDir}}

	origDL := ytdlpDownloadRunner
	origFF := ffmpegPostRunner
	defer func() {
		ytdlpDownloadRunner = origDL
		ffmpegPostRunner = origFF
	}()

	var capturedFFArgs []string
	ytdlpDownloadRunner = func(ctx context.Context, rawURL, tmpDir, proxyURL string) (string, error) {
		p := filepath.Join(tmpDir, "raw.webm")
		if err := os.WriteFile(p, []byte("fake-opus-webm"), 0o644); err != nil {
			return "", err
		}
		return p, nil
	}
	ffmpegPostRunner = func(ctx context.Context, ffmpegBin string, args []string) error {
		capturedFFArgs = append([]string(nil), args...)
		outPath := args[len(args)-1]
		return os.WriteFile(outPath, []byte("transcoded-m4a-bytes"), 0o644)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/stream", nil)
	rr := httptest.NewRecorder()
	srv.serveYoutubeAudio(rr, req, "abc123XYZ00")
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); ct != "audio/mp4" {
		t.Fatalf("expected audio/mp4 Content-Type, got %q", ct)
	}
	if rr.Body.String() != "transcoded-m4a-bytes" {
		t.Fatalf("unexpected body: %q", rr.Body.String())
	}
	for _, want := range []string{"-vn", "-c:a", "aac", "-b:a", "256k", "-movflags", "+faststart"} {
		if !slices.Contains(capturedFFArgs, want) {
			t.Errorf("expected ffmpeg arg %q in %v", want, capturedFFArgs)
		}
	}
	cachedPath := filepath.Join(dataDir, "ytdlp_cache", "abc123XYZ00.m4a")
	if _, err := os.Stat(cachedPath); err != nil {
		t.Fatalf("expected transcoded .m4a cached at %s: %v", cachedPath, err)
	}
}

func TestYoutubeCacheLRUEvictionAndTouch(t *testing.T) {
	dataDir := t.TempDir()
	cacheDir := filepath.Join(dataDir, "ytdlp_cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}

	origCap := youtubeCacheMaxBytes
	origTouch := youtubeCacheTouchInterval
	youtubeCacheMaxBytes = 250
	youtubeCacheTouchInterval = 0
	defer func() {
		youtubeCacheMaxBytes = origCap
		youtubeCacheTouchInterval = origTouch
	}()

	srv := &Server{Cfg: config.Config{DataDir: dataDir}}

	fileA := filepath.Join(cacheDir, "vidAAAAAAA1.m4a")
	fileB := filepath.Join(cacheDir, "vidBBBBBBB2.m4a")
	if err := os.WriteFile(fileA, make([]byte, 100), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, make([]byte, 100), 0o644); err != nil {
		t.Fatal(err)
	}
	tOldest := time.Now().Add(-20 * time.Minute)
	tOlder := time.Now().Add(-10 * time.Minute)
	_ = os.Chtimes(fileA, tOldest, tOldest)
	_ = os.Chtimes(fileB, tOlder, tOlder)

	// Hit fileA -> mtime should be refreshed so fileB becomes oldest
	req := httptest.NewRequest(http.MethodGet, "/api/stream", nil)
	rr := httptest.NewRecorder()
	srv.serveYoutubeAudio(rr, req, "vidAAAAAAA1")
	if rr.Code != http.StatusOK {
		t.Fatalf("cache hit A failed: %d", rr.Code)
	}

	// Add fileC (100 bytes) -> total 300 > 250 cap -> fileB (oldest) must be evicted, fileA & fileC kept
	fileC := filepath.Join(cacheDir, "vidCCCCCCC3.m4a")
	if err := os.WriteFile(fileC, make([]byte, 100), 0o644); err != nil {
		t.Fatal(err)
	}
	removed := evictYoutubeCacheLRU(cacheDir, youtubeCacheMaxBytes, fileC)
	if removed != 1 {
		t.Fatalf("expected 1 evicted file, got %d", removed)
	}
	if _, err := os.Stat(fileB); !os.IsNotExist(err) {
		t.Fatalf("expected oldest untouched fileB to be evicted")
	}
	if _, err := os.Stat(fileA); err != nil {
		t.Fatalf("expected recently hit fileA to survive: %v", err)
	}
	if _, err := os.Stat(fileC); err != nil {
		t.Fatalf("expected newest fileC to survive: %v", err)
	}
}

func TestStartYoutubeCacheMaintenance(t *testing.T) {
	dataDir := t.TempDir()
	cacheDir := filepath.Join(dataDir, "ytdlp_cache")
	orphanDir := filepath.Join(cacheDir, "dl-stalevid-12345")
	if err := os.MkdirAll(orphanDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanDir, "raw.webm.part"), []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	orphanTmp := filepath.Join(cacheDir, ".ytcache-999.tmp")
	if err := os.WriteFile(orphanTmp, []byte("tmp"), 0o644); err != nil {
		t.Fatal(err)
	}

	oldFile := filepath.Join(cacheDir, "oldvid12345.m4a")
	newFile := filepath.Join(cacheDir, "newvid12345.m4a")
	if err := os.WriteFile(oldFile, make([]byte, 120), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newFile, make([]byte, 120), 0o644); err != nil {
		t.Fatal(err)
	}
	oldT := time.Now().Add(-1 * time.Hour)
	_ = os.Chtimes(oldFile, oldT, oldT)

	origCap := youtubeCacheMaxBytes
	youtubeCacheMaxBytes = 150
	defer func() { youtubeCacheMaxBytes = origCap }()

	ytdlpRuntimeMu.RLock()
	origDataDir := ytdlpDefaultDataDir
	origSrv := ytdlpDefaultServer
	ytdlpRuntimeMu.RUnlock()
	defer func() {
		ytdlpRuntimeMu.Lock()
		ytdlpDefaultDataDir = origDataDir
		ytdlpDefaultServer = origSrv
		ytdlpRuntimeMu.Unlock()
	}()

	srv := &Server{Cfg: config.Config{DataDir: dataDir}}
	srv.startYoutubeCacheMaintenance()

	if _, err := os.Stat(orphanDir); !os.IsNotExist(err) {
		t.Fatalf("expected orphan dl-* dir to be swept")
	}
	if _, err := os.Stat(orphanTmp); !os.IsNotExist(err) {
		t.Fatalf("expected orphan .ytcache-*.tmp to be swept")
	}
	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Fatalf("expected old cached file to be evicted under cap")
	}
	if _, err := os.Stat(newFile); err != nil {
		t.Fatalf("expected newer cached file to remain: %v", err)
	}

	gotDir, gotSrv := ytdlpRuntimeFromContext(context.Background())
	if gotDir != dataDir || gotSrv != srv {
		t.Fatalf("expected default yt-dlp runtime configured to (%q, srv), got (%q, %v)", dataDir, gotDir, gotSrv)
	}
}

func TestScannerSupportsWebmAudio(t *testing.T) {
	dir := t.TempDir()
	webmPath := filepath.Join(dir, "Artist - Track.webm")
	if err := os.WriteFile(webmPath, []byte("fake-webm-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	tr, err := scanner.ScanLocalFile("src-local", dir, webmPath)
	if err != nil {
		t.Fatalf("ScanLocalFile(.webm) failed: %v", err)
	}
	if tr.Suffix != "webm" || tr.ContentType != "audio/webm" {
		t.Fatalf("unexpected webm track: suffix=%q contentType=%q", tr.Suffix, tr.ContentType)
	}
}
