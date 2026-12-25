package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"openmusic/server/internal/model"
	"openmusic/server/internal/webdav"
)

// copyTagOpts is metadata written while copying the original audio stream.
// Nothing here may re-encode the audio.
type copyTagOpts struct {
	Title         string
	Artist        string
	Album         string
	Genre         string
	Lyrics        string
	Year          int
	CoverPath     string
	CoverBody     []byte
	CoverType     string
	LyricsChecked bool
	Misses        []string
}

func (s *Server) gatherIngestTags(ctx context.Context, body saveToLibraryParams, saveLyrics bool) (copyTagOpts, func()) {
	opt := copyTagOpts{
		Title:  strings.TrimSpace(body.Title),
		Artist: strings.TrimSpace(body.Artist),
		Album:  strings.TrimSpace(body.Album),
	}
	var files []string
	cleanup := func() {
		for _, f := range files {
			_ = os.Remove(f)
		}
	}
	coverURL := strings.TrimSpace(body.Cover)
	if opt.Title != "" {
		lctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		matches, err := s.getEnricher().Lookup(lctx, opt.Title, opt.Artist)
		cancel()
		if err != nil {
			opt.Misses = append(opt.Misses, "年份和流派查询失败："+err.Error())
		} else if len(matches) > 0 {
			m := matches[0]
			if opt.Album == "" {
				opt.Album = strings.TrimSpace(m.Album)
			}
			opt.Year = m.Year
			opt.Genre = strings.TrimSpace(m.Genre)
			if coverURL == "" {
				coverURL = upgradeArtworkURL(m.CoverURL)
			}
			if opt.Year == 0 && opt.Genre == "" {
				opt.Misses = append(opt.Misses, "在线目录没有年份和流派")
			}
		} else {
			opt.Misses = append(opt.Misses, "在线目录没有匹配到这首歌的年份和流派")
		}
	}
	if saveLyrics && opt.Title != "" {
		opt.LyricsChecked = true
		if s.Scraper == nil {
			opt.Misses = append(opt.Misses, "歌词源未启用")
		} else {
			lctx, cancel := context.WithTimeout(ctx, 6*time.Second)
			fetched, _, err := s.Scraper.Fetch(lctx, model.Track{
				Title: opt.Title, Artist: opt.Artist, Album: opt.Album, Duration: body.Duration,
			})
			cancel()
			if err != nil {
				opt.Misses = append(opt.Misses, "歌词下载失败："+err.Error())
			} else if strings.TrimSpace(fetched) == "" {
				opt.Misses = append(opt.Misses, "没有找到歌词")
			} else {
				opt.Lyrics = fetched
			}
		}
	}
	if coverURL != "" {
		data, ct, err := s.fetchCoverBytes(ctx, coverURL)
		if err != nil {
			opt.Misses = append(opt.Misses, "封面下载失败："+err.Error())
		} else {
			opt.CoverBody = data
			opt.CoverType = ct
			ext := ".jpg"
			if strings.Contains(ct, "png") {
				ext = ".png"
			}
			f, ferr := os.CreateTemp("", "auralis-cover-*"+ext)
			if ferr != nil {
				opt.Misses = append(opt.Misses, "封面临时文件创建失败："+ferr.Error())
			} else {
				_, werr := f.Write(data)
				cerr := f.Close()
				if werr != nil || cerr != nil {
					_ = os.Remove(f.Name())
					opt.Misses = append(opt.Misses, "封面临时文件写入失败")
				} else {
					opt.CoverPath = f.Name()
					files = append(files, f.Name())
				}
			}
		}
	}
	return opt, cleanup
}

func upgradeArtworkURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	return strings.Replace(raw, "100x100bb", "600x600bb", 1)
}

func (s *Server) fetchCoverBytes(ctx context.Context, coverURL string) ([]byte, string, error) {
	coverURL = strings.TrimSpace(coverURL)
	if err := validateExternalCoverURL(coverURL); err != nil {
		return nil, "", err
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, coverURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Auralis cover fetcher)")
	resp, err := s.coverHTTPClient(coverURL, 8*time.Second).Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("HTTP %d，收到 %d 字节", resp.StatusCode, len(data))
	}
	if len(data) == 0 {
		return nil, "", fmt.Errorf("HTTP %d，封面响应是空的", resp.StatusCode)
	}
	ct := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	if !strings.HasPrefix(ct, "image/") {
		ct = strings.ToLower(http.DetectContentType(data))
	}
	if !strings.HasPrefix(ct, "image/") {
		return nil, "", fmt.Errorf("HTTP %d，Content-Type %s 不是图片", resp.StatusCode, ct)
	}
	return data, ct, nil
}

// embedDownloadedAudio copies the original stream into a new container and writes
// tags. required is true for YouTube and other streams that must be remuxed.
// A tag failure on an already playable file keeps the original and returns a miss.
func (s *Server) embedDownloadedAudio(ctx context.Context, inputPath, ext string, opt copyTagOpts, required bool) (string, string, int64, func(), string, error) {
	noop := func() {}
	info, err := os.Stat(inputPath)
	if err != nil {
		return inputPath, ext, 0, noop, "", err
	}
	dir, err := os.MkdirTemp("", ".auralis-remux-*")
	if err != nil {
		if required {
			return "", "", 0, noop, "", err
		}
		return inputPath, ext, info.Size(), noop, "创建标签处理目录失败：" + err.Error(), nil
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	outPath, outExt, coverEmbedded, rErr := s.remuxExternalAudioFileTags(ctx, inputPath, dir, ext, opt)
	if rErr != nil {
		cleanup()
		if required {
			return "", "", 0, noop, "", rErr
		}
		return inputPath, ext, info.Size(), noop, "写入标签时保留原音轨失败：" + rErr.Error(), nil
	}
	outInfo, sErr := os.Stat(outPath)
	if sErr != nil || outInfo.Size() == 0 {
		cleanup()
		if required {
			return "", "", 0, noop, "", fmt.Errorf("ffmpeg 输出文件为空")
		}
		return inputPath, ext, info.Size(), noop, "写入标签后文件为空，已保留原文件", nil
	}
	miss := ""
	if opt.CoverPath != "" && !coverEmbedded {
		miss = "这个格式写不进封面，已保留原音轨，封面另存"
	}
	return outPath, outExt, outInfo.Size(), cleanup, miss, nil
}

func (s *Server) remuxExternalAudioFileTags(ctx context.Context, inputPath, outDir, rawExt string, opt copyTagOpts) (string, string, bool, error) {
	run := func(cover string) (string, string, error) {
		opt2 := opt
		opt2.CoverPath = cover
		outPath, targetExt, args := buildExtractFFmpegArgs(inputPath, outDir, extractQualityBest, rawExt, "", opt.Title, opt.Artist, opt.Album)
		args = withEmbeddedStreamArgs(args, opt2)
		if err := ffmpegPostRunner(ctx, s.ffmpegBinaryPath(), args); err != nil {
			_ = os.Remove(outPath)
			return "", "", err
		}
		info, err := os.Stat(outPath)
		if err != nil || info.Size() == 0 {
			_ = os.Remove(outPath)
			return "", "", fmt.Errorf("ffmpeg 输出文件为空")
		}
		return outPath, targetExt, nil
	}
	if opt.CoverPath == "" {
		path, ext, err := run("")
		return path, ext, false, err
	}
	path, ext, err := run(opt.CoverPath)
	if err == nil {
		return path, ext, true, nil
	}
	path, ext, err = run("")
	return path, ext, false, err
}

// withEmbeddedStreamArgs adds year, genre, lyrics and an optional cover image
// to ffmpeg arguments that already copy or encode audio. It never selects a
// lossy encoder of its own.
func withEmbeddedStreamArgs(base []string, opt copyTagOpts) []string {
	if len(base) < 5 || base[0] != "-y" || base[1] != "-i" {
		return base
	}
	input := base[2]
	rest := base[3 : len(base)-1]
	outPath := base[len(base)-1]
	var metas, codec []string
	for i := 0; i < len(rest); i++ {
		if rest[i] == "-vn" {
			continue
		}
		if rest[i] == "-metadata" && i+1 < len(rest) {
			metas = append(metas, "-metadata", rest[i+1])
			i++
			continue
		}
		codec = append(codec, rest[i])
	}
	if opt.Year > 0 {
		y := strconv.Itoa(opt.Year)
		metas = append(metas, "-metadata", "date="+y, "-metadata", "year="+y)
	}
	if g := strings.TrimSpace(opt.Genre); g != "" {
		metas = append(metas, "-metadata", "genre="+g)
	}
	if l := strings.TrimSpace(opt.Lyrics); l != "" {
		if len(l) > 12000 {
			l = l[:12000]
		}
		l = strings.ReplaceAll(l, "\x00", "")
		metas = append(metas, "-metadata", "lyrics="+l)
	}
	args := []string{"-y", "-i", input}
	if opt.CoverPath != "" {
		args = append(args, "-i", opt.CoverPath, "-map", "0:a:0", "-map", "1:0", "-disposition:v:0", "attached_pic")
		codec = attachCoverStreamCodecArgs(codec)
	} else {
		args = append(args, "-vn")
	}
	args = append(args, metas...)
	args = append(args, codec...)
	args = append(args, outPath)
	return args
}

func attachCoverStreamCodecArgs(codec []string) []string {
	out := append([]string{}, codec...)
	hasStreamCopy := false
	hasVideoCodec := false
	for i := 0; i < len(out)-1; i++ {
		if out[i] == "-c:a" && out[i+1] == "copy" {
			out[i] = "-c"
			hasStreamCopy = true
		} else if out[i] == "-c" && out[i+1] == "copy" {
			hasStreamCopy = true
		} else if out[i] == "-c:v" || out[i] == "-vcodec" {
			hasVideoCodec = true
		}
	}
	// When re-encoding audio (e.g. -c:a aac or -c:a flac), keep the audio encoder
	// intact and explicitly copy the attached_pic cover image stream.
	if !hasStreamCopy && !hasVideoCodec {
		out = append(out, "-c:v", "copy")
	}
	return out
}

func coverSidecarName(contentType string) string {
	if strings.Contains(strings.ToLower(contentType), "png") {
		return "cover.png"
	}
	return "cover.jpg"
}

func (s *Server) writeWebDAVCoverSidecar(ctx context.Context, src model.Source, relParts []string, opt copyTagOpts) error {
	if len(opt.CoverBody) == 0 || s.WebDAV == nil {
		return nil
	}
	name := coverSidecarName(opt.CoverType)
	parts := append(append([]string{}, relParts...), name)
	targetURL, err := webdav.JoinURL(src.URL, parts...)
	if err != nil {
		return err
	}
	ct := opt.CoverType
	if ct == "" {
		ct = "image/jpeg"
	}
	return s.WebDAV.PutFile(ctx, targetURL, src, strings.NewReader(string(opt.CoverBody)), int64(len(opt.CoverBody)), ct)
}

func writeLocalCoverSidecar(root, dir string, opt copyTagOpts) error {
	if len(opt.CoverBody) == 0 {
		return nil
	}
	absCover, err := filepath.Abs(filepath.Join(dir, coverSidecarName(opt.CoverType)))
	if err != nil || !strings.HasPrefix(absCover, root+string(os.PathSeparator)) {
		return fmt.Errorf("封面路径超出曲库目录")
	}
	if _, err := os.Stat(absCover); err == nil {
		return nil
	}
	return os.WriteFile(absCover, opt.CoverBody, 0o644)
}
