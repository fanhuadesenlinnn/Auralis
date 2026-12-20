package transcode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultCacheMaxBytes is the default bounded disk transcode cache size (512 MiB).
const DefaultCacheMaxBytes int64 = 512 * 1024 * 1024

// Spec describes a validated FFmpeg transcoding target.
type Spec struct {
	Format      string
	BitRateKbps int
	ContentType string
	Ext         string
	FFmpegArgs  []string
}

var formatTable = map[string]struct {
	contentType string
	codec       string
	container   string
	ext         string
}{
	"mp3":  {contentType: "audio/mpeg", codec: "libmp3lame", container: "mp3", ext: ".mp3"},
	"opus": {contentType: "audio/ogg", codec: "libopus", container: "ogg", ext: ".ogg"},
	"ogg":  {contentType: "audio/ogg", codec: "libvorbis", container: "ogg", ext: ".ogg"},
	"aac":  {contentType: "audio/aac", codec: "aac", container: "adts", ext: ".aac"},
	"flac": {contentType: "audio/flac", codec: "flac", container: "flac", ext: ".flac"},
}

// ParseSpec validates query parameters (format, maxBitRate) and returns a transcode Spec.
// Returns (Spec{}, false, nil) when no transcoding is requested (passthrough original stream).
func ParseSpec(rawFormat, rawMaxBitRate string) (Spec, bool, error) {
	f := strings.ToLower(strings.TrimSpace(rawFormat))
	brStr := strings.TrimSpace(rawMaxBitRate)

	if f == "" || f == "raw" || f == "original" {
		if brStr == "" || brStr == "0" {
			return Spec{}, false, nil
		}
		// Default to mp3 when only maxBitRate is provided
		f = "mp3"
	}

	entry, ok := formatTable[f]
	if !ok {
		return Spec{}, false, fmt.Errorf("unsupported transcode format: %s", f)
	}

	kbps := 192
	if brStr != "" {
		v, err := strconv.Atoi(brStr)
		if err != nil || v < 0 {
			return Spec{}, false, fmt.Errorf("invalid maxBitRate: %s", brStr)
		}
		if v > 0 {
			if v < 32 {
				v = 32
			}
			if v > 512 {
				v = 512
			}
			kbps = v
		}
	}

	args := []string{"-vn", "-c:a", entry.codec}
	if f != "flac" {
		args = append(args, "-b:a", fmt.Sprintf("%dk", kbps))
	}
	args = append(args, "-f", entry.container, "pipe:1")

	return Spec{
		Format:      f,
		BitRateKbps: kbps,
		ContentType: entry.contentType,
		Ext:         entry.ext,
		FFmpegArgs:  args,
	}, true, nil
}

// Cache is a bounded LRU disk cache for transcoded audio streams.
type Cache struct {
	dir      string
	maxBytes int64
	mu       sync.Mutex
}

// NewCache creates a disk transcode cache under dir capped at maxBytes.
// Returns nil when dir is empty.
func NewCache(dir string, maxBytes int64) *Cache {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	if maxBytes <= 0 {
		maxBytes = DefaultCacheMaxBytes
	}
	return &Cache{
		dir:      dir,
		maxBytes: maxBytes,
	}
}

// PathFor returns the deterministic cache file path for a track + spec.
func (c *Cache) PathFor(trackID string, spec Spec) string {
	ext := spec.Ext
	if ext == "" {
		ext = ".mp3"
	}
	return filepath.Join(c.dir, fmt.Sprintf("%s_%s_%d%s", sanitizeCacheID(trackID), spec.Format, spec.BitRateKbps, ext))
}

func sanitizeCacheID(id string) string {
	var b strings.Builder
	b.Grow(len(id))
	for i := 0; i < len(id); i++ {
		ch := id[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.' {
			b.WriteByte(ch)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" {
		return "track"
	}
	return out
}

// Lookup checks if a completed transcoded file exists in cache, updating mtime for LRU.
func (c *Cache) Lookup(trackID string, spec Spec) (string, bool) {
	if c == nil || trackID == "" {
		return "", false
	}
	p := c.PathFor(trackID, spec)
	info, err := os.Stat(p)
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return "", false
	}
	now := time.Now()
	_ = os.Chtimes(p, now, now)
	return p, true
}

// ServeCached serves a cached transcoded file via http.ServeContent (supporting Range & Content-Length).
func (c *Cache) ServeCached(w http.ResponseWriter, r *http.Request, trackID string, spec Spec) bool {
	p, ok := c.Lookup(trackID, spec)
	if !ok {
		return false
	}
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() <= 0 {
		return false
	}
	w.Header().Set("Content-Type", spec.ContentType)
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("X-Auralis-Transcode-Cache", "HIT")
	http.ServeContent(w, r, filepath.Base(p), st.ModTime(), f)
	return true
}

// EvictIfNeeded enforces the bounded LRU disk cap by deleting oldest files by mtime.
func (c *Cache) EvictIfNeeded() {
	if c == nil || c.maxBytes <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	type fileEntry struct {
		path    string
		size    int64
		modTime time.Time
	}
	var files []fileEntry
	var total int64
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".tc-") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		sz := info.Size()
		total += sz
		files = append(files, fileEntry{
			path:    filepath.Join(c.dir, e.Name()),
			size:    sz,
			modTime: info.ModTime(),
		})
	}
	if total <= c.maxBytes {
		return
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.Before(files[j].modTime)
	})
	for _, f := range files {
		if total <= c.maxBytes {
			break
		}
		if err := os.Remove(f.path); err == nil {
			total -= f.size
		}
	}
}

// StreamLocal transcodes a local file via ffmpeg and streams directly to w.
// Context cancellation kills ffmpeg cleanly and reaps the child process.
func StreamLocal(ctx context.Context, w http.ResponseWriter, ffmpegPath, localPath string, spec Spec) error {
	return StreamLocalWithOffset(ctx, w, ffmpegPath, localPath, spec, 0)
}

// StreamLocalWithOffset transcodes a local file starting at offsetSec seconds.
func StreamLocalWithOffset(ctx context.Context, w http.ResponseWriter, ffmpegPath, localPath string, spec Spec, offsetSec float64) error {
	if ffmpegPath == "" {
		ffmpegPath = "ffmpeg"
	}
	args := buildLocalFFmpegArgs(localPath, spec, offsetSec)
	return runFFmpegToResponse(ctx, w, ffmpegPath, args, nil, spec.ContentType, nil, "")
}

// StreamLocalCached serves from the bounded LRU disk cache when available (and offsetSec <= 0),
// otherwise transcodes via ffmpeg while populating the cache for subsequent Range-capable requests.
func StreamLocalCached(ctx context.Context, w http.ResponseWriter, r *http.Request, cache *Cache, trackID, ffmpegPath, localPath string, spec Spec, offsetSec float64) error {
	if cache != nil && offsetSec <= 0 && cache.ServeCached(w, r, trackID, spec) {
		return nil
	}
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", spec.ContentType)
		w.WriteHeader(http.StatusOK)
		return nil
	}
	if ffmpegPath == "" {
		ffmpegPath = "ffmpeg"
	}
	args := buildLocalFFmpegArgs(localPath, spec, offsetSec)
	var targetPath string
	if cache != nil && offsetSec <= 0 && trackID != "" {
		targetPath = cache.PathFor(trackID, spec)
	}
	return runFFmpegToResponse(ctx, w, ffmpegPath, args, nil, spec.ContentType, cache, targetPath)
}

// StreamReader transcodes an upstream audio reader (e.g., WebDAV stream) via ffmpeg stdin
// so upstream credentials never appear in process arguments.
func StreamReader(ctx context.Context, w http.ResponseWriter, ffmpegPath string, src io.Reader, spec Spec) error {
	return StreamReaderWithOffset(ctx, w, ffmpegPath, src, spec, 0)
}

// StreamReaderWithOffset transcodes an upstream audio reader starting at offsetSec seconds.
func StreamReaderWithOffset(ctx context.Context, w http.ResponseWriter, ffmpegPath string, src io.Reader, spec Spec, offsetSec float64) error {
	if src == nil {
		return errors.New("nil source reader")
	}
	if ffmpegPath == "" {
		ffmpegPath = "ffmpeg"
	}
	args := buildReaderFFmpegArgs(spec, offsetSec)
	return runFFmpegToResponse(ctx, w, ffmpegPath, args, src, spec.ContentType, nil, "")
}

// StreamReaderCached serves from cache when available (and offsetSec <= 0), otherwise transcodes
// from src (invoking openSrc lazily only on cache miss) while populating the disk cache.
func StreamReaderCached(ctx context.Context, w http.ResponseWriter, r *http.Request, cache *Cache, trackID, ffmpegPath string, openSrc func() (io.ReadCloser, error), spec Spec, offsetSec float64) error {
	if cache != nil && offsetSec <= 0 && cache.ServeCached(w, r, trackID, spec) {
		return nil
	}
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", spec.ContentType)
		w.WriteHeader(http.StatusOK)
		return nil
	}
	if openSrc == nil {
		return errors.New("nil source opener")
	}
	rc, err := openSrc()
	if err != nil {
		return err
	}
	defer rc.Close()
	if ffmpegPath == "" {
		ffmpegPath = "ffmpeg"
	}
	args := buildReaderFFmpegArgs(spec, offsetSec)
	var targetPath string
	if cache != nil && offsetSec <= 0 && trackID != "" {
		targetPath = cache.PathFor(trackID, spec)
	}
	return runFFmpegToResponse(ctx, w, ffmpegPath, args, rc, spec.ContentType, cache, targetPath)
}

func buildLocalFFmpegArgs(localPath string, spec Spec, offsetSec float64) []string {
	args := []string{"-hide_banner", "-loglevel", "error"}
	if offsetSec > 0 {
		args = append(args, "-ss", formatOffset(offsetSec))
	}
	args = append(args, "-i", localPath)
	return append(args, spec.FFmpegArgs...)
}

func buildReaderFFmpegArgs(spec Spec, offsetSec float64) []string {
	args := []string{"-hide_banner", "-loglevel", "error", "-i", "pipe:0"}
	if offsetSec > 0 {
		args = append(args, "-ss", formatOffset(offsetSec))
	}
	return append(args, spec.FFmpegArgs...)
}

func formatOffset(sec float64) string {
	return strconv.FormatFloat(sec, 'f', 3, 64)
}

func runFFmpegToResponse(ctx context.Context, w http.ResponseWriter, ffmpegPath string, args []string, stdin io.Reader, contentType string, cache *Cache, cacheTargetPath string) error {
	cmd := exec.CommandContext(ctx, ffmpegPath, args...)
	if stdin != nil {
		cmd.Stdin = stdin
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start ffmpeg: %w", err)
	}

	var tmpFile *os.File
	var tmpPath string
	if cache != nil && cacheTargetPath != "" {
		if err := os.MkdirAll(cache.dir, 0o755); err == nil {
			if f, err := os.CreateTemp(cache.dir, ".tc-*.tmp"); err == nil {
				tmpFile = f
				tmpPath = f.Name()
			}
		}
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)

	var dst io.Writer = w
	if tmpFile != nil {
		dst = io.MultiWriter(w, tmpFile)
	}
	written, copyErr := io.Copy(dst, stdout)
	waitErr := cmd.Wait()

	if tmpFile != nil {
		closeErr := tmpFile.Close()
		if copyErr == nil && waitErr == nil && closeErr == nil && written > 0 && ctx.Err() == nil {
			if err := os.Rename(tmpPath, cacheTargetPath); err == nil {
				cache.EvictIfNeeded()
			} else {
				_ = os.Remove(tmpPath)
			}
		} else {
			_ = os.Remove(tmpPath)
		}
	}

	// Headers and 200 status are already committed; returning an error here
	// would cause callers to call http.Error(w, ..., 500) on a committed stream.
	return nil
}
