package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const defaultYoutubeCacheMaxBytes int64 = 512 * 1024 * 1024 // 512 MiB

var (
	youtubeCacheMaxBytes      = defaultYoutubeCacheMaxBytes
	youtubeCacheTouchInterval = time.Minute

	ytFlightMu sync.Mutex
	ytFlights  = make(map[string]*youtubeAudioFlight)

	ytCacheEvictMu sync.Mutex
)

type youtubeAudioFlight struct {
	done chan struct{}
	path string
	err  error
}

func youtubeVideoID(token string) string {
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(token, "ytm:") {
		return ""
	}
	vid := strings.TrimPrefix(token, "ytm:")
	if !reYTMVideoID.MatchString(vid) {
		return ""
	}
	return vid
}

func contentTypeForExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".flac":
		return "audio/flac"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a", ".mp4", ".m4s":
		return "audio/mp4"
	case ".aac":
		return "audio/aac"
	case ".ogg":
		return "audio/ogg"
	case ".opus":
		return "audio/opus"
	case ".wav":
		return "audio/wav"
	case ".webm":
		return "audio/webm"
	default:
		return "application/octet-stream"
	}
}

func ioCopyFailure(prefix string, copyErr, closeErr error, written, total int64) error {
	detail := "文件为空"
	switch {
	case copyErr != nil:
		detail = copyErr.Error()
	case closeErr != nil:
		detail = closeErr.Error()
	}
	if total > 0 {
		return fmt.Errorf("%s：%s（已写入 %d/%d 字节）", prefix, detail, written, total)
	}
	return fmt.Errorf("%s：%s（已写入 %d 字节）", prefix, detail, written)
}

// startYoutubeCacheMaintenance configures the yt-dlp runtime data directory,
// sweeps orphaned dl-* temp directories left by crashes/restarts, and enforces
// the bounded LRU cache cap on startup.
func (s *Server) startYoutubeCacheMaintenance() {
	if s == nil {
		return
	}
	s.configureYtdlpRuntime()
	if strings.TrimSpace(s.Cfg.DataDir) == "" {
		return
	}
	cacheDir := filepath.Join(s.Cfg.DataDir, "ytdlp_cache")
	_ = sweepYoutubeCacheOrphans(cacheDir)
	_ = evictYoutubeCacheLRU(cacheDir, youtubeCacheMaxBytes, "")
}

func sweepYoutubeCacheOrphans(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() && strings.HasPrefix(name, "dl-") {
			if os.RemoveAll(filepath.Join(dir, name)) == nil {
				removed++
			}
			continue
		}
		if !ent.IsDir() && strings.HasPrefix(name, ".ytcache-") && strings.HasSuffix(name, ".tmp") {
			if os.Remove(filepath.Join(dir, name)) == nil {
				removed++
			}
		}
	}
	return removed
}

func evictYoutubeCacheLRU(dir string, maxBytes int64, keepPath string) int {
	if maxBytes <= 0 {
		return 0
	}
	ytCacheEvictMu.Lock()
	defer ytCacheEvictMu.Unlock()

	keepClean := ""
	if strings.TrimSpace(keepPath) != "" {
		keepClean = filepath.Clean(keepPath)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	type cacheFile struct {
		path    string
		size    int64
		modTime time.Time
	}
	var files []cacheFile
	var totalSize int64
	for _, ent := range entries {
		if ent.IsDir() || strings.HasPrefix(ent.Name(), ".") {
			continue
		}
		info, infoErr := ent.Info()
		if infoErr != nil {
			continue
		}
		sz := info.Size()
		totalSize += sz
		files = append(files, cacheFile{
			path:    filepath.Join(dir, ent.Name()),
			size:    sz,
			modTime: info.ModTime(),
		})
	}
	if totalSize <= maxBytes {
		return 0
	}
	sort.Slice(files, func(i, j int) bool {
		if !files[i].modTime.Equal(files[j].modTime) {
			return files[i].modTime.Before(files[j].modTime)
		}
		return files[i].path < files[j].path
	})
	removed := 0
	for _, cf := range files {
		if totalSize <= maxBytes {
			break
		}
		if keepClean != "" && filepath.Clean(cf.path) == keepClean {
			continue
		}
		if os.Remove(cf.path) == nil {
			totalSize -= cf.size
			removed++
		}
	}
	return removed
}

func publishFileAtomic(src, dest string) error {
	if err := os.Rename(src, dest); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmpOut, err := os.CreateTemp(filepath.Dir(dest), ".ytcache-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpOut.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	written, copyErr := io.Copy(tmpOut, in)
	closeErr := tmpOut.Close()
	if copyErr != nil || closeErr != nil || written == 0 {
		return ioCopyFailure("保存 YouTube 音频失败", copyErr, closeErr, written, 0)
	}
	_ = os.Chmod(tmpPath, 0o644)
	if err := os.Rename(tmpPath, dest); err != nil {
		return err
	}
	cleanupTmp = false
	return nil
}

func (s *Server) downloadAndCacheYoutubeAudio(ctx context.Context, dir, videoID string) (string, error) {
	tmp, mkErr := os.MkdirTemp(dir, "dl-"+videoID+"-")
	if mkErr != nil {
		return "", fmt.Errorf("创建 YouTube 下载目录失败：%w", mkErr)
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	got, dlErr := ytdlpDownloadRunner(withYtdlpServer(ctx, s), "https://music.youtube.com/watch?v="+videoID, tmp, s.getOutboundProxyRaw())
	if dlErr != nil {
		return "", fmt.Errorf("YouTube 音频下载失败：%w", dlErr)
	}

	ext := strings.ToLower(filepath.Ext(got))
	finalSrc := got
	if ext != ".m4a" && ext != ".mp3" {
		m4aPath := filepath.Join(tmp, videoID+".m4a")
		args := []string{
			"-y", "-i", got,
			"-vn",
			"-c:a", "aac", "-b:a", "256k",
			"-movflags", "+faststart",
			m4aPath,
		}
		if err := ffmpegPostRunner(ctx, s.ffmpegBinaryPath(), args); err != nil {
			return "", fmt.Errorf("YouTube 音频转码失败：%w", err)
		}
		info, sErr := os.Stat(m4aPath)
		if sErr != nil || info.Size() == 0 {
			return "", fmt.Errorf("YouTube 音频转码输出为空")
		}
		finalSrc = m4aPath
		ext = ".m4a"
	}

	dest := filepath.Join(dir, videoID+ext)
	if err := publishFileAtomic(finalSrc, dest); err != nil {
		return "", fmt.Errorf("保存 YouTube 音频失败：%w", err)
	}
	_ = evictYoutubeCacheLRU(dir, youtubeCacheMaxBytes, dest)
	return dest, nil
}

func (s *Server) ensureYoutubeAudioCached(ctx context.Context, dir, videoID string) (string, error) {
	if path, err := cachedYoutubeFile(dir, videoID); err == nil && path != "" {
		touchYoutubeCacheHit(path)
		return path, nil
	}

	key := filepath.Clean(dir) + "|" + videoID
	ytFlightMu.Lock()
	// Re-check cache under flight lock to close the race between flight completion and cache check.
	if path, err := cachedYoutubeFile(dir, videoID); err == nil && path != "" {
		ytFlightMu.Unlock()
		touchYoutubeCacheHit(path)
		return path, nil
	}
	flight, exists := ytFlights[key]
	if !exists {
		flight = &youtubeAudioFlight{done: make(chan struct{})}
		ytFlights[key] = flight
		go func() {
			dlCtx, cancel := context.WithTimeout(context.Background(), extractDownloadTimeout+extractFFmpegTimeout)
			defer cancel()
			path, err := s.downloadAndCacheYoutubeAudio(dlCtx, dir, videoID)
			flight.path = path
			flight.err = err
			ytFlightMu.Lock()
			delete(ytFlights, key)
			ytFlightMu.Unlock()
			close(flight.done)
		}()
	}
	ytFlightMu.Unlock()

	select {
	case <-flight.done:
		return flight.path, flight.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func touchYoutubeCacheHit(path string) {
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	if youtubeCacheTouchInterval <= 0 || time.Since(info.ModTime()) >= youtubeCacheTouchInterval {
		now := time.Now()
		_ = os.Chtimes(path, now, now)
	}
}

// serveYoutubeAudio downloads the best audio with yt-dlp (deduplicated per videoID),
// normalizes non-universal containers to M4A, and serves the cached file.
// The googlevideo URL is not fetched by the Go HTTP client.
func (s *Server) serveYoutubeAudio(w http.ResponseWriter, r *http.Request, videoID string) {
	if !reYTMVideoID.MatchString(videoID) {
		http.Error(w, "YouTube 视频 ID 无效："+videoID, http.StatusBadRequest)
		return
	}
	dir := filepath.Join(s.Cfg.DataDir, "ytdlp_cache")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		http.Error(w, "创建 YouTube 缓存目录失败："+err.Error(), http.StatusInternalServerError)
		return
	}
	path, err := s.ensureYoutubeAudioCached(r.Context(), dir, videoID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		http.Error(w, "打开 YouTube 音频失败："+err.Error(), http.StatusInternalServerError)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.Error(w, "读取 YouTube 音频失败："+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", contentTypeForExt(filepath.Ext(path)))
	w.Header().Set("Accept-Ranges", "bytes")
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

func cachedYoutubeFile(dir, videoID string) (string, error) {
	matches, err := filepath.Glob(filepath.Join(dir, videoID+".*"))
	if err != nil {
		return "", err
	}
	var best string
	var bestTime time.Time
	for _, m := range matches {
		info, err := os.Stat(m)
		if err != nil || info.IsDir() || info.Size() == 0 {
			continue
		}
		if best == "" || info.ModTime().After(bestTime) {
			best = m
			bestTime = info.ModTime()
		}
	}
	return best, nil
}
