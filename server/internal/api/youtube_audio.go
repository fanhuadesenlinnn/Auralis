package api

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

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

// serveYoutubeAudio downloads the best audio with yt-dlp and serves the file.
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
	path, err := cachedYoutubeFile(dir, videoID)
	if err != nil || path == "" {
		tmp, mkErr := os.MkdirTemp(dir, "dl-"+videoID+"-")
		if mkErr != nil {
			http.Error(w, "创建 YouTube 下载目录失败："+mkErr.Error(), http.StatusInternalServerError)
			return
		}
		defer func() { _ = os.RemoveAll(tmp) }()
		got, dlErr := runYtdlpDownload(r.Context(), "https://music.youtube.com/watch?v="+videoID, tmp, s.getOutboundProxyRaw())
		if dlErr != nil {
			http.Error(w, "YouTube 音频下载失败："+dlErr.Error(), http.StatusBadGateway)
			return
		}
		ext := filepath.Ext(got)
		if ext == "" {
			ext = ".webm"
		}
		dest := filepath.Join(dir, videoID+ext)
		if err := os.Rename(got, dest); err != nil {
			in, oErr := os.Open(got)
			if oErr != nil {
				http.Error(w, "保存 YouTube 音频失败："+oErr.Error(), http.StatusInternalServerError)
				return
			}
			out, cErr := os.Create(dest)
			if cErr != nil {
				_ = in.Close()
				http.Error(w, "保存 YouTube 音频失败："+cErr.Error(), http.StatusInternalServerError)
				return
			}
			_, copyErr := io.Copy(out, in)
			closeErr := out.Close()
			_ = in.Close()
			if copyErr != nil || closeErr != nil {
				_ = os.Remove(dest)
				http.Error(w, ioCopyFailure("保存 YouTube 音频失败", copyErr, closeErr, 0, 0).Error(), http.StatusInternalServerError)
				return
			}
		}
		path = dest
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
