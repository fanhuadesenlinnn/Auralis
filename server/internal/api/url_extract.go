package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"openmusic/server/internal/lyrics"
	"openmusic/server/internal/model"
	"openmusic/server/internal/scanner"
	"openmusic/server/internal/store"
	"openmusic/server/internal/webdav"
)

const (
	extractMaxDurationSec   = 10800 // 3 hours
	extractProbeTimeout     = 25 * time.Second
	extractDownloadTimeout  = 4 * time.Minute
	extractFFmpegTimeout    = 2 * time.Minute
	extractTmpSweepInterval = time.Hour
	extractTmpMaxAge        = time.Hour
	extractMaxStdoutBytes   = 16 * 1024 * 1024
	extractMaxStderrBytes   = 1 * 1024 * 1024
	extractTokenPrefix      = "extract:"
	extractQualityBest      = "best"
	extractQualityMP3320    = "mp3-320"
	extractQualityM4A128    = "m4a-128"
	ytdlpDownloadFormat     = "bestaudio[ext=m4a]/bestaudio[acodec^=mp4a]/bestaudio/best[height<=480]/best"
)

var (
	// Bounded global semaphores to protect CPU, RAM, and bandwidth in 24/7 operation.
	ytdlpSem      = make(chan struct{}, 2)
	ffmpegPostSem = make(chan struct{}, 2)

	// Package-level hooks for deterministic unit tests.
	extractLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return net.DefaultResolver.LookupIPAddr(ctx, host)
	}
	ytdlpExecCmd        = runCmdWithPgid
	ytdlpLookPath       = exec.LookPath
	ytdlpProbeRunner    = runYtdlpProbe
	ytdlpDownloadRunner = runYtdlpDownload
	ffmpegPostRunner    = runFFmpegPostProcess

	extractDisallowedCIDRs []*net.IPNet

	cnDirectExtractDomains = []string{
		"bilibili.com",
		"b23.tv",
		"douyin.com",
		"iesdouyin.com",
		"weibo.com",
		"xiaoyuzhoufm.com",
		"ximalaya.com",
		"163.com",
		"qq.com",
		"acfun.cn",
		"youku.com",
		"iqiyi.com",
		"kugou.com",
		"kuwo.cn",
		"migu.cn",
		"xiaohongshu.com",
		"xhslink.com",
	}
)

func init() {
	cidrs := []string{
		"0.0.0.0/8",
		"10.0.0.0/8",
		"100.64.0.0/10",
		"127.0.0.0/8",
		"169.254.0.0/16",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"224.0.0.0/4",
		"240.0.0.0/4",
		"::/128",
		"::1/128",
		"fc00::/7",
		"fe80::/10",
		"ff00::/8",
	}
	for _, raw := range cidrs {
		if _, ipNet, err := net.ParseCIDR(raw); err == nil {
			extractDisallowedCIDRs = append(extractDisallowedCIDRs, ipNet)
		}
	}
}

// acquireSem acquires a slot from a bounded semaphore channel respecting ctx cancellation.
func acquireSem(ctx context.Context, sem chan struct{}) (func(), error) {
	if sem == nil {
		return func() {}, nil
	}
	select {
	case sem <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() { <-sem })
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	if b.max <= 0 {
		return origLen, nil
	}
	rem := b.max - b.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			p = p[:rem]
		}
		_, _ = b.buf.Write(p)
	}
	return origLen, nil
}

func (b *limitedBuffer) Bytes() []byte {
	return b.buf.Bytes()
}

// runCmdWithPgid executes an external command in its own POSIX process group
// and kills the entire process group (-pgid) on context timeout or cancellation.
func runCmdWithPgid(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout := &limitedBuffer{max: extractMaxStdoutBytes}
	stderr := &limitedBuffer{max: extractMaxStderrBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}

	done := make(chan struct{})
	var watchWg sync.WaitGroup
	watchWg.Add(1)
	go func() {
		defer watchWg.Done()
		select {
		case <-ctx.Done():
			if cmd.Process != nil && cmd.Process.Pid > 0 {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
		case <-done:
		}
	}()

	waitErr := cmd.Wait()
	close(done)
	watchWg.Wait()

	if ctx.Err() != nil {
		return stdout.Bytes(), stderr.Bytes(), ctx.Err()
	}
	return stdout.Bytes(), stderr.Bytes(), waitErr
}

// --- Temp directory lifecycle & sweeper ---

func extractTmpBaseDir(dataDir string) string {
	d := strings.TrimSpace(dataDir)
	if d == "" {
		return filepath.Join(os.TempDir(), "auralis_tmp_extract")
	}
	return filepath.Join(d, "tmp_extract")
}

// sweepExtractTmpDir deletes entries in baseDir whose ModTime is older than maxAge.
func sweepExtractTmpDir(baseDir string, maxAge time.Duration) int {
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return 0
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, ent := range entries {
		info, err := ent.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			if os.RemoveAll(filepath.Join(baseDir, ent.Name())) == nil {
				removed++
			}
		}
	}
	return removed
}

func (s *Server) startExtractTmpSweeper() {
	if s == nil {
		return
	}
	baseDir := extractTmpBaseDir(s.Cfg.DataDir)
	// Startup sweep for orphaned temp dirs left by prior crashes/restarts.
	_ = sweepExtractTmpDir(baseDir, extractTmpMaxAge)

	ctx, cancel := context.WithCancel(context.Background())
	s.extractSweepCancel = cancel
	s.extractSweepWg.Add(1)
	go func() {
		defer s.extractSweepWg.Done()
		ticker := time.NewTicker(extractTmpSweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = sweepExtractTmpDir(baseDir, extractTmpMaxAge)
			}
		}
	}()
}

// --- SSRF Guard ---

func isDisallowedExtractIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	for _, ipNet := range extractDisallowedCIDRs {
		if ipNet.Contains(ip) {
			return true
		}
	}
	return false
}

// validateExtractURL validates that rawURL is a public http/https URL and does not resolve
// to loopback, private, link-local, multicast, or unspecified IP addresses.
func validateExtractURL(ctx context.Context, rawURL string) (*url.URL, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, errors.New("请输入有效的音频或视频链接")
	}
	if len(rawURL) > 4096 {
		return nil, errors.New("链接长度过长")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("链接格式无效: %w", err)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return nil, errors.New("仅支持 http:// 或 https:// 链接")
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return nil, errors.New("链接缺少有效主机名")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return nil, errors.New("禁止访问本机或内网地址")
	}
	if ip := net.ParseIP(host); ip != nil {
		if isDisallowedExtractIP(ip) {
			return nil, errors.New("禁止访问私有、回环或保留 IP 地址")
		}
		return u, nil
	}

	resolveCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := extractLookupIP(resolveCtx, host)
	if err != nil || len(addrs) == 0 {
		return nil, fmt.Errorf("无法解析目标域名 %q", host)
	}
	for _, a := range addrs {
		if isDisallowedExtractIP(a.IP) {
			return nil, errors.New("目标域名解析到私有、回环或保留 IP 地址，已拦截")
		}
	}
	return u, nil
}

// --- yt-dlp Probe & Download ---

type extractProbeResult struct {
	URL          string `json:"url"`
	Title        string `json:"title"`
	Artist       string `json:"artist"`
	Album        string `json:"album"`
	Duration     int    `json:"duration"`
	Thumbnail    string `json:"thumbnail"`
	SourceSite   string `json:"sourceSite"`
	AudioCodec   string `json:"audioCodec"`
	AudioBitrate int    `json:"audioBitrate"`
	AudioExt     string `json:"audioExt"`
	IsLossless   bool   `json:"isLossless"`
}

type ytdlpFormat struct {
	FormatID string  `json:"format_id"`
	Ext      string  `json:"ext"`
	ACodec   string  `json:"acodec"`
	VCodec   string  `json:"vcodec"`
	ABR      float64 `json:"abr"`
	TBR      float64 `json:"tbr"`
}

type ytdlpJSONInfo struct {
	ID         string  `json:"id"`
	Title      string  `json:"title"`
	Track      string  `json:"track"`
	Artist     string  `json:"artist"`
	Creator    string  `json:"creator"`
	Uploader   string  `json:"uploader"`
	Channel    string  `json:"channel"`
	Album      string  `json:"album"`
	Duration   float64 `json:"duration"`
	IsLive     bool    `json:"is_live"`
	LiveStatus string  `json:"live_status"`
	Thumbnail  string  `json:"thumbnail"`
	Thumbnails []struct {
		URL string `json:"url"`
	} `json:"thumbnails"`
	Extractor        string        `json:"extractor"`
	ExtractorKey     string        `json:"extractor_key"`
	WebpageURL       string        `json:"webpage_url"`
	ACodec           string        `json:"acodec"`
	ABR              float64       `json:"abr"`
	TBR              float64       `json:"tbr"`
	Ext              string        `json:"ext"`
	Formats          []ytdlpFormat `json:"formats"`
	RequestedFormats []ytdlpFormat `json:"requested_formats"`
}

type extractPolicyError struct {
	msg string
}

func (e *extractPolicyError) Error() string { return e.msg }

func isLosslessCodecOrExt(codec, ext string) bool {
	c := strings.ToLower(strings.TrimSpace(codec))
	e := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
	switch e {
	case "flac", "alac", "wav", "ape", "aiff", "dsf", "dff":
		return true
	}
	if c == "flac" || c == "alac" || strings.HasPrefix(c, "pcm_") {
		return true
	}
	return false
}

func selectBestAudioFormat(info ytdlpJSONInfo) (codec string, bitrate int, ext string, lossless bool) {
	pickBest := func(list []ytdlpFormat) (ytdlpFormat, bool) {
		var best ytdlpFormat
		bestScore := -1.0
		found := false
		for _, f := range list {
			ac := strings.ToLower(strings.TrimSpace(f.ACodec))
			if ac == "" || ac == "none" {
				continue
			}
			vc := strings.ToLower(strings.TrimSpace(f.VCodec))
			audioOnly := vc == "" || vc == "none"
			br := f.ABR
			if br <= 0 {
				br = f.TBR
			}
			score := br
			if audioOnly {
				score += 10000
			}
			if isLosslessCodecOrExt(f.ACodec, f.Ext) {
				score += 100000
			}
			if !found || score > bestScore {
				best = f
				bestScore = score
				found = true
			}
		}
		if found {
			return best, true
		}
		// Fallback for muxed streams (e.g. Douyin, Weibo, X/Twitter, Xiaohongshu)
		// where yt-dlp leaves acodec empty instead of populating it.
		for _, f := range list {
			ac := strings.ToLower(strings.TrimSpace(f.ACodec))
			vc := strings.ToLower(strings.TrimSpace(f.VCodec))
			extLower := strings.ToLower(strings.TrimSpace(f.Ext))
			if ac == "none" || vc == "images" || extLower == "mhtml" || extLower == "jpg" || extLower == "webp" || extLower == "png" {
				continue
			}
			br := f.ABR
			if br <= 0 {
				br = f.TBR
			}
			if !found || br > bestScore {
				best = f
				bestScore = br
				found = true
			}
		}
		return best, found
	}

	if best, ok := pickBest(info.RequestedFormats); ok {
		br := best.ABR
		if br <= 0 {
			br = best.TBR
		}
		return strings.TrimSpace(best.ACodec), int(math.Round(br)), strings.TrimSpace(best.Ext), isLosslessCodecOrExt(best.ACodec, best.Ext)
	}
	if best, ok := pickBest(info.Formats); ok {
		br := best.ABR
		if br <= 0 {
			br = best.TBR
		}
		return strings.TrimSpace(best.ACodec), int(math.Round(br)), strings.TrimSpace(best.Ext), isLosslessCodecOrExt(best.ACodec, best.Ext)
	}

	br := info.ABR
	if br <= 0 {
		br = info.TBR
	}
	c := strings.TrimSpace(info.ACodec)
	if strings.EqualFold(c, "none") {
		c = ""
	}
	e := strings.TrimSpace(info.Ext)
	return c, int(math.Round(br)), e, isLosslessCodecOrExt(c, e)
}

func parseYtdlpProbeJSON(rawURL string, rawJSON []byte) (extractProbeResult, error) {
	var info ytdlpJSONInfo
	if err := json.Unmarshal(rawJSON, &info); err != nil {
		return extractProbeResult{}, fmt.Errorf("解析 yt-dlp 返回数据失败: %w", err)
	}
	liveStatus := strings.ToLower(strings.TrimSpace(info.LiveStatus))
	if info.IsLive || liveStatus == "is_live" || liveStatus == "is_upcoming" {
		return extractProbeResult{}, &extractPolicyError{msg: "暂不支持提取正在直播或未开播的流媒体"}
	}
	dur := int(math.Round(info.Duration))
	if dur > extractMaxDurationSec {
		return extractProbeResult{}, &extractPolicyError{
			msg: fmt.Sprintf("音频时长（%d 分钟）超过 3 小时限制（最多 180 分钟），已拒绝提取", dur/60),
		}
	}

	title := strings.TrimSpace(info.Track)
	if title == "" {
		title = strings.TrimSpace(info.Title)
	}
	artist := ""
	for _, cand := range []string{info.Artist, info.Creator, info.Uploader, info.Channel} {
		if t := strings.TrimSpace(cand); t != "" {
			artist = t
			break
		}
	}
	album := strings.TrimSpace(info.Album)
	thumb := strings.TrimSpace(info.Thumbnail)
	if thumb == "" && len(info.Thumbnails) > 0 {
		for i := len(info.Thumbnails) - 1; i >= 0; i-- {
			if u := strings.TrimSpace(info.Thumbnails[i].URL); u != "" {
				thumb = u
				break
			}
		}
	}
	site := strings.TrimSpace(info.ExtractorKey)
	if site == "" {
		site = strings.TrimSpace(info.Extractor)
	}
	if site == "" {
		if u, err := url.Parse(rawURL); err == nil {
			site = u.Hostname()
		}
	}
	finalURL := strings.TrimSpace(info.WebpageURL)
	if finalURL == "" {
		finalURL = rawURL
	}

	codec, bitrate, ext, lossless := selectBestAudioFormat(info)
	return extractProbeResult{
		URL:          finalURL,
		Title:        title,
		Artist:       artist,
		Album:        album,
		Duration:     dur,
		Thumbnail:    thumb,
		SourceSite:   site,
		AudioCodec:   codec,
		AudioBitrate: bitrate,
		AudioExt:     ext,
		IsLossless:   lossless,
	}, nil
}

// shouldBypassProxyForURL reports whether rawURL belongs to a common CN media domain
// that should attempt direct connection first before falling back to an outbound proxy.
func shouldBypassProxyForURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "" {
		return false
	}
	for _, domain := range cnDirectExtractDomains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

func normalizeYtdlpProxy(proxyURL string) string {
	p := strings.TrimSpace(proxyURL)
	if p == "" {
		return ""
	}
	u, err := validateProxyURL(p)
	if err != nil || u == nil {
		return ""
	}
	if strings.EqualFold(u.Scheme, "socks5") {
		clone := *u
		clone.Scheme = "socks5h"
		return clone.String()
	}
	return u.String()
}

func normalizeValidProxy(proxyURL string) string {
	return normalizeYtdlpProxy(proxyURL)
}

func detectYtdlpJSRuntime() string {
	if p, err := ytdlpLookPath("deno"); err == nil && strings.TrimSpace(p) != "" {
		return "deno:" + strings.TrimSpace(p)
	}
	if p, err := ytdlpLookPath("node"); err == nil && strings.TrimSpace(p) != "" {
		return "node:" + strings.TrimSpace(p)
	}
	return ""
}

func isYtdlpRetryableNetworkError(stderr string, err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	low := strings.ToLower(stderr)
	if err != nil {
		low += " " + strings.ToLower(err.Error())
	}
	for _, kw := range []string{
		"403", "forbidden", "timed out", "timeout", "connection",
		"reset by peer", "proxy", "unable to download webpage",
		"eof", "tls", "ssl", "network", "temporary failure",
		"name resolution", "refused", "unreachable", "http error 429",
		"http error 500", "http error 502", "http error 503", "http error 504",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func withYtdlpDetail(msg, stderr string) string {
	line := ""
	for _, raw := range strings.Split(stderr, "\n") {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.HasPrefix(raw, "WARNING") {
			continue
		}
		line = raw
		break
	}
	if len(line) > 240 {
		line = line[:240]
	}
	if line == "" || strings.Contains(msg, line) {
		return msg
	}
	return msg + "：" + line
}

var errYouTubeAuthRequired = errors.New("youtube auth required")

type ytdlpTranslatedError struct {
	msg    string
	target error
}

func (e *ytdlpTranslatedError) Error() string { return e.msg }
func (e *ytdlpTranslatedError) Unwrap() error { return e.target }

func wrapYtdlpStageError(prefix string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, errYouTubeAuthRequired) || strings.HasPrefix(strings.TrimSpace(err.Error()), "YouTube") {
		return err
	}
	return fmt.Errorf("%s: %w", prefix, err)
}

func wrapYouTubeDownloadErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, errYouTubeAuthRequired) || strings.HasPrefix(strings.TrimSpace(err.Error()), "YouTube") {
		return err
	}
	return fmt.Errorf("YouTube 音频下载失败：%w", err)
}

// translateYtdlpErrorForTarget maps yt-dlp stderr failures into concise Chinese user messages
// with target URL & cookies awareness. For YouTube bot/auth failures it returns an error wrapping
// errYouTubeAuthRequired without leaking raw English stderr.
func translateYtdlpErrorForTarget(rawURL string, usedCookies bool, stderr string, fallbackErr error) error {
	if isYouTubeURL(rawURL) && isYouTubeCookiesInvalidStderr(stderr) {
		msg := "YouTube 触发人机验证，尚未配置 YouTube Cookies（可在「设置 → 账户与连接」中上传）"
		if usedCookies {
			msg = "YouTube Cookies 已失效或触发人机验证，请前往「设置 → 账户与连接」重新导出并更新"
		}
		return &ytdlpTranslatedError{msg: msg, target: errYouTubeAuthRequired}
	}
	return errors.New(translateYtdlpError(stderr, fallbackErr))
}

// translateYtdlpError maps common yt-dlp stderr failures into concise Chinese user messages.
func translateYtdlpError(stderr string, fallbackErr error) string {
	low := strings.ToLower(strings.TrimSpace(stderr))
	switch {
	case strings.Contains(low, "unsupported url"):
		return withYtdlpDetail("暂不支持该链接格式或目标站点，请检查链接是否正确", stderr)
	case strings.Contains(low, "private video") || strings.Contains(low, "video unavailable") ||
		strings.Contains(low, "this video is unavailable") || strings.Contains(low, "members-only"):
		return withYtdlpDetail("该视频为私密内容、仅限会员或已被删除，无法提取", stderr)
	case strings.Contains(low, "geo") || strings.Contains(low, "not available in your country") ||
		strings.Contains(low, "blocked it in your country"):
		return withYtdlpDetail("该内容受地区版权限制，当前网络访问被拒绝", stderr)
	case strings.Contains(low, "requested format is not available"):
		return withYtdlpDetail("未能找到可用的音视频流格式", stderr)
	case strings.Contains(low, "sign in") || strings.Contains(low, "login") || strings.Contains(low, "cookies") ||
		strings.Contains(low, "confirm you're not a bot") || strings.Contains(low, "confirm you’re not a bot"):
		return "目标平台要求登录或人机验证"
	}

	errDetail := strings.TrimSpace(stderr)
	if len(errDetail) > 300 {
		errDetail = errDetail[:300]
	}
	if errDetail != "" {
		return errDetail
	}
	if fallbackErr != nil {
		return fallbackErr.Error()
	}
	return "未知错误"
}

func buildYtdlpProbeArgs(rawURL, proxyURL string) []string {
	return buildYtdlpProbeArgsWithOpts(rawURL, proxyURL, "", detectYtdlpJSRuntime())
}

func buildYtdlpProbeArgsWithOpts(rawURL, proxyURL, cookiesPath, jsRuntime string) []string {
	args := []string{"--dump-single-json", "--no-playlist", "--no-warnings"}
	if jsRuntime != "" {
		args = append(args, "--js-runtimes", jsRuntime)
	}
	if normProxy := normalizeYtdlpProxy(proxyURL); normProxy != "" {
		args = append(args, "--proxy", normProxy)
	}
	if cookiesPath != "" && isYouTubeURL(rawURL) {
		args = append(args, "--cookies", cookiesPath)
	}
	args = append(args, rawURL)
	return args
}

func buildYtdlpDownloadArgs(rawURL, outTpl, proxyURL string) []string {
	return buildYtdlpDownloadArgsWithOpts(rawURL, outTpl, proxyURL, "", detectYtdlpJSRuntime())
}

func buildYtdlpDownloadArgsWithOpts(rawURL, outTpl, proxyURL, cookiesPath, jsRuntime string) []string {
	args := []string{
		"-f", ytdlpDownloadFormat,
		"--no-playlist",
		"--max-filesize", "150M",
		"--no-warnings",
		"-o", outTpl,
	}
	if jsRuntime != "" {
		args = append(args, "--js-runtimes", jsRuntime)
	}
	if normProxy := normalizeYtdlpProxy(proxyURL); normProxy != "" {
		args = append(args, "--proxy", normProxy)
	}
	if cookiesPath != "" && isYouTubeURL(rawURL) {
		args = append(args, "--cookies", cookiesPath)
	}
	args = append(args, rawURL)
	return args
}

func runYtdlpProbe(ctx context.Context, rawURL, proxyURL string) ([]byte, error) {
	ytdlpPath, err := ytdlpLookPath("yt-dlp")
	if err != nil {
		return nil, errors.New("yt-dlp 未安装或不在 PATH 中，无法解析外部链接")
	}
	release, err := acquireSem(ctx, ytdlpSem)
	if err != nil {
		return nil, fmt.Errorf("yt-dlp 并发队列等待超时或取消: %w", err)
	}
	defer release()

	dataDir, srv := ytdlpRuntimeFromContext(ctx)
	cookiesPath := ""
	cleanupCookies := func() {}
	if isYouTubeURL(rawURL) && dataDir != "" {
		cookiesPath, cleanupCookies = prepareYouTubeCookiesTempCopyFromDir(dataDir, "")
	}
	defer cleanupCookies()

	jsRuntime := detectYtdlpJSRuntime()
	validProxy := normalizeValidProxy(proxyURL)
	firstProxy := validProxy
	if shouldBypassProxyForURL(rawURL) {
		firstProxy = ""
	}

	execOnce := func(p string) ([]byte, []byte, error) {
		cmdCtx, cancel := context.WithTimeout(ctx, extractProbeTimeout)
		defer cancel()
		return ytdlpExecCmd(cmdCtx, ytdlpPath, buildYtdlpProbeArgsWithOpts(rawURL, p, cookiesPath, jsRuntime)...)
	}

	stdout, stderr, err := execOnce(firstProxy)
	if err != nil && validProxy != "" && ctx.Err() == nil && isYtdlpRetryableNetworkError(string(stderr), err) {
		altProxy := validProxy
		if firstProxy != "" {
			altProxy = ""
		}
		if retryOut, retryStderr, retryErr := execOnce(altProxy); retryErr == nil {
			stdout, stderr, err = retryOut, retryStderr, nil
		} else {
			stdout, stderr, err = retryOut, retryStderr, retryErr
		}
	}

	if err != nil {
		if cookiesPath != "" && isYouTubeURL(rawURL) && srv != nil {
			srv.markYouTubeCookiesMaybeInvalid(string(stderr))
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, errors.New("yt-dlp 解析超时（超过 25 秒），请稍后重试或检查代理配置")
		}
		return nil, wrapYtdlpStageError("yt-dlp 解析失败", translateYtdlpErrorForTarget(rawURL, cookiesPath != "", string(stderr), err))
	}
	if len(bytes.TrimSpace(stdout)) == 0 {
		return nil, errors.New("yt-dlp 未返回有效元数据")
	}
	return stdout, nil
}

func cleanupPartialRawFiles(tmpDir string) {
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasPrefix(ent.Name(), "raw.") {
			_ = os.Remove(filepath.Join(tmpDir, ent.Name()))
		}
	}
}

func runYtdlpDownload(ctx context.Context, rawURL, tmpDir, proxyURL string) (string, error) {
	ytdlpPath, err := ytdlpLookPath("yt-dlp")
	if err != nil {
		return "", errors.New("yt-dlp 未安装或不在 PATH 中，无法下载音频")
	}
	release, err := acquireSem(ctx, ytdlpSem)
	if err != nil {
		return "", fmt.Errorf("yt-dlp 并发队列等待取消: %w", err)
	}
	defer release()

	dataDir, srv := ytdlpRuntimeFromContext(ctx)
	cookiesPath := ""
	cleanupCookies := func() {}
	if isYouTubeURL(rawURL) && dataDir != "" {
		cookiesPath, cleanupCookies = prepareYouTubeCookiesTempCopyFromDir(dataDir, tmpDir)
	}
	defer cleanupCookies()

	jsRuntime := detectYtdlpJSRuntime()
	outTpl := filepath.Join(tmpDir, "raw.%(ext)s")
	validProxy := normalizeValidProxy(proxyURL)
	firstProxy := validProxy
	if shouldBypassProxyForURL(rawURL) {
		firstProxy = ""
	}

	execOnce := func(p string) ([]byte, error) {
		cmdCtx, cancel := context.WithTimeout(ctx, extractDownloadTimeout)
		defer cancel()
		_, stderr, runErr := ytdlpExecCmd(cmdCtx, ytdlpPath, buildYtdlpDownloadArgsWithOpts(rawURL, outTpl, p, cookiesPath, jsRuntime)...)
		return stderr, runErr
	}

	stderr, err := execOnce(firstProxy)
	if err != nil && validProxy != "" && ctx.Err() == nil && isYtdlpRetryableNetworkError(string(stderr), err) {
		cleanupPartialRawFiles(tmpDir)
		altProxy := validProxy
		if firstProxy != "" {
			altProxy = ""
		}
		if retryStderr, retryErr := execOnce(altProxy); retryErr == nil {
			stderr, err = retryStderr, nil
		} else {
			stderr, err = retryStderr, retryErr
		}
	}

	if err != nil {
		if cookiesPath != "" && isYouTubeURL(rawURL) && srv != nil {
			srv.markYouTubeCookiesMaybeInvalid(string(stderr))
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return "", errors.New("yt-dlp 下载超时（超过 4 分钟）")
		}
		return "", wrapYtdlpStageError("yt-dlp 下载失败", translateYtdlpErrorForTarget(rawURL, cookiesPath != "", string(stderr), err))
	}

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return "", fmt.Errorf("读取临时下载目录失败: %w", err)
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasPrefix(name, "raw.") || strings.HasSuffix(name, ".part") || strings.HasSuffix(name, ".ytdl") {
			continue
		}
		fullPath := filepath.Join(tmpDir, name)
		if info, sErr := ent.Info(); sErr == nil && info.Size() > 0 {
			return fullPath, nil
		}
	}
	return "", errors.New("yt-dlp 未生成有效的音频文件（可能超过 150MB 大小限制）")
}

// --- FFmpeg Post-Processing ---

func normalizeExtractQualityMode(raw string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	if mode == "" {
		return extractQualityBest, nil
	}
	switch mode {
	case extractQualityBest, extractQualityMP3320, extractQualityM4A128:
		return mode, nil
	default:
		return "", fmt.Errorf("不支持的音质模式 %q（仅支持 best、mp3-320、m4a-128）", raw)
	}
}

// buildExtractFFmpegArgs constructs ffmpeg arguments and target output path/ext
// according to qualityMode and source format/codec, embedding clean metadata tags.
func buildExtractFFmpegArgs(inputPath, outDir, qualityMode, srcExt, srcCodec, title, artist, album string) (outputPath string, targetExt string, args []string) {
	mode, err := normalizeExtractQualityMode(qualityMode)
	if err != nil {
		mode = extractQualityBest
	}
	extLower := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(srcExt), "."))
	if extLower == "" {
		extLower = strings.ToLower(strings.TrimPrefix(filepath.Ext(inputPath), "."))
	}
	codecLower := strings.ToLower(strings.TrimSpace(srcCodec))

	var codecArgs []string
	switch mode {
	case extractQualityMP3320:
		targetExt = ".mp3"
		codecArgs = []string{"-c:a", "libmp3lame", "-b:a", "320k"}
	case extractQualityM4A128:
		targetExt = ".m4a"
		codecArgs = []string{"-c:a", "aac", "-b:a", "128k", "-movflags", "+faststart"}
	default: // "best"
		switch {
		case extLower == "flac" || codecLower == "flac":
			targetExt = ".flac"
			codecArgs = []string{"-c:a", "copy"}
		case extLower == "alac" || extLower == "wav" || codecLower == "alac" || strings.HasPrefix(codecLower, "pcm_"):
			targetExt = ".flac"
			codecArgs = []string{"-c:a", "flac"}
		case extLower == "mp3" || codecLower == "mp3":
			targetExt = ".mp3"
			codecArgs = []string{"-c:a", "copy"}
		case extLower == "webm" || extLower == "opus" || extLower == "ogg" || extLower == "m4s" || codecLower == "opus" || codecLower == "vorbis":
			targetExt = ".m4a"
			codecArgs = []string{"-c:a", "aac", "-b:a", "256k", "-movflags", "+faststart"}
		case extLower == "aac" || extLower == "m4a" || extLower == "mp4" || codecLower == "aac" || strings.HasPrefix(codecLower, "mp4a"):
			targetExt = ".m4a"
			codecArgs = []string{"-c:a", "copy", "-movflags", "+faststart"}
		default:
			if extLower == "" {
				extLower = "m4a"
			}
			targetExt = "." + extLower
			codecArgs = []string{"-c:a", "copy"}
		}
	}

	outputPath = filepath.Join(outDir, "processed"+targetExt)
	args = []string{"-y", "-i", inputPath, "-vn"}
	if t := strings.TrimSpace(title); t != "" {
		args = append(args, "-metadata", "title="+t)
	}
	if a := strings.TrimSpace(artist); a != "" {
		args = append(args, "-metadata", "artist="+a)
	}
	if al := strings.TrimSpace(album); al != "" {
		args = append(args, "-metadata", "album="+al)
	}
	args = append(args, codecArgs...)
	args = append(args, outputPath)
	return outputPath, targetExt, args
}

func (s *Server) ffmpegBinaryPath() string {
	if s != nil && strings.TrimSpace(s.Cfg.FFmpegPath) != "" {
		return strings.TrimSpace(s.Cfg.FFmpegPath)
	}
	return "ffmpeg"
}

func runFFmpegPostProcess(ctx context.Context, ffmpegBin string, args []string) error {
	binPath, err := exec.LookPath(ffmpegBin)
	if err != nil {
		return fmt.Errorf("ffmpeg 不可用 (%s): %w", ffmpegBin, err)
	}
	release, err := acquireSem(ctx, ffmpegPostSem)
	if err != nil {
		return fmt.Errorf("ffmpeg 并发队列等待取消: %w", err)
	}
	defer release()

	cmdCtx, cancel := context.WithTimeout(ctx, extractFFmpegTimeout)
	defer cancel()
	_, stderr, err := runCmdWithPgid(cmdCtx, binPath, args...)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return errors.New("ffmpeg 音频处理超时（超过 2 分钟）")
		}
		errDetail := strings.TrimSpace(string(stderr))
		if len(errDetail) > 300 {
			errDetail = errDetail[len(errDetail)-300:]
		}
		if errDetail != "" {
			return fmt.Errorf("ffmpeg 音频处理失败: %s", errDetail)
		}
		return fmt.Errorf("ffmpeg 音频处理失败: %w", err)
	}
	return nil
}

// shouldRemuxExternalStream reports whether an external download (Bilibili DASH .m4s,
// YouTube Music .webm/.opus, etc.) should be remuxed/standardized via ffmpeg into .m4a.
func shouldRemuxExternalStream(rawURL, contentType, ext string, body saveToLibraryParams) bool {
	tok := strings.TrimSpace(body.Token)
	st := strings.TrimSpace(body.StreamToken)
	if strings.HasPrefix(tok, "bili:") || strings.HasPrefix(tok, "ytm:") ||
		strings.HasPrefix(tok, "ext_") || strings.HasPrefix(st, "ext_") {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".m4s", ".webm", ".opus":
		return true
	}
	if u, err := url.Parse(rawURL); err == nil {
		switch strings.ToLower(filepath.Ext(u.Path)) {
		case ".m4s", ".webm", ".opus":
			return true
		}
	}
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "webm") || strings.Contains(ct, "opus") {
		return true
	}
	return false
}

// --- HTTP Handlers ---

func (s *Server) handleExtractProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var body struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	cleanURL := strings.TrimSpace(body.URL)
	if _, err := validateExtractURL(r.Context(), cleanURL); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	rawJSON, err := ytdlpProbeRunner(withYtdlpServer(r.Context(), s), cleanURL, s.getOutboundProxyRaw())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	res, err := parseYtdlpProbeJSON(cleanURL, rawJSON)
	if err != nil {
		var polErr *extractPolicyError
		if errors.As(err, &polErr) {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": polErr.Error()})
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type extractDownloadRequest struct {
	URL                   string `json:"url"`
	Title                 string `json:"title"`
	Artist                string `json:"artist"`
	Album                 string `json:"album"`
	Duration              int    `json:"duration"`
	Thumbnail             string `json:"thumbnail"`
	QualityMode           string `json:"qualityMode"`
	TargetSourceID        string `json:"targetSourceId"`
	SubDir                string `json:"subDir"`
	OrganizeByArtistAlbum bool   `json:"organizeByArtistAlbum"`
	SaveLyrics            *bool  `json:"saveLyrics"`
}

func (s *Server) handleExtractDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var body extractDownloadRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	cleanURL := strings.TrimSpace(body.URL)
	u, err := validateExtractURL(r.Context(), cleanURL)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	qualityMode, err := normalizeExtractQualityMode(body.QualityMode)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	extractToken := extractTokenPrefix + cleanURL
	// Deduplicate against already queued or in-flight jobs for the same URL.
	for _, existing := range s.Store.ListPendingDownloadJobs() {
		if strings.TrimSpace(existing.Token) == extractToken {
			writeJSON(w, http.StatusOK, map[string]any{
				"job":          existing,
				"deduplicated": true,
			})
			return
		}
	}

	title := strings.TrimSpace(body.Title)
	if title == "" {
		title = u.Hostname()
	}
	saveLyrics := true
	if body.SaveLyrics != nil {
		saveLyrics = *body.SaveLyrics
	}
	now := time.Now()
	job := model.DownloadJob{
		ID:         newDownloadJobID(),
		Token:      extractToken,
		Title:      title,
		Artist:     strings.TrimSpace(body.Artist),
		Album:      strings.TrimSpace(body.Album),
		Quality:    qualityMode,
		SourceID:   strings.TrimSpace(body.TargetSourceID),
		SubDir:     strings.TrimSpace(body.SubDir),
		Organize:   body.OrganizeByArtistAlbum,
		SaveLyrics: saveLyrics,
		Cover:      strings.TrimSpace(body.Thumbnail),
		Duration:   body.Duration,
		Status:     "queued",
		Progress:   0,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	saved, err := s.Store.SaveDownloadJob(job)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if s.dlMgr != nil {
		s.dlMgr.Enqueue(saved.ID)
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"job": saved,
	})
}

// --- Async Worker Execution ---

func (s *Server) resolveWritableTargetSource(sourceID string) (model.Source, int, error) {
	if sid := strings.TrimSpace(sourceID); sid != "" {
		src, err := s.Store.GetSource(sid)
		if err != nil {
			return model.Source{}, http.StatusNotFound, fmt.Errorf("target source not found")
		}
		if (src.Type != model.SourceLocal && src.Type != model.SourceWebDAV) || !src.Enabled {
			return model.Source{}, http.StatusBadRequest, fmt.Errorf("target source must be an enabled local directory or WebDAV source")
		}
		if src.Type == model.SourceLocal && !isDirWritable(src.Path) {
			return model.Source{}, http.StatusForbidden, fmt.Errorf("目录「%s」为只读权限，无法直接写入，请挂载为读写或选择其他目录", src.Name)
		}
		return src, http.StatusOK, nil
	}
	for _, src := range s.Store.ListSources() {
		if src.Enabled && ((src.Type == model.SourceLocal && isDirWritable(src.Path)) ||
			(src.Type == model.SourceWebDAV && strings.TrimSpace(src.URL) != "")) {
			return src, http.StatusOK, nil
		}
	}
	return model.Source{}, http.StatusBadRequest, fmt.Errorf("没有可用的可写曲库目录或 WebDAV，请先在设置中配置")
}

func (s *Server) executeURLExtractJob(ctx context.Context, job model.DownloadJob, onProgress downloadProgressFunc) (saveToLibraryResult, error) {
	rawURL := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(job.Token), extractTokenPrefix))
	if _, err := validateExtractURL(ctx, rawURL); err != nil {
		return saveToLibraryResult{}, err
	}
	qualityMode, err := normalizeExtractQualityMode(job.Quality)
	if err != nil {
		qualityMode = extractQualityBest
	}
	targetSrc, _, err := s.resolveWritableTargetSource(job.SourceID)
	if err != nil {
		return saveToLibraryResult{}, err
	}

	jobDirName := sanitizePathSegment(job.ID)
	if jobDirName == "" {
		jobDirName = newDownloadJobID()
	}
	tmpDir := filepath.Join(extractTmpBaseDir(s.Cfg.DataDir), jobDirName)
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return saveToLibraryResult{}, fmt.Errorf("创建提取临时目录失败: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	if onProgress != nil {
		onProgress("downloading", 0, 0, 10)
	}
	rawPath, err := ytdlpDownloadRunner(withYtdlpServer(ctx, s), rawURL, tmpDir, s.getOutboundProxyRaw())
	if err != nil {
		return saveToLibraryResult{}, err
	}
	rawInfo, err := os.Stat(rawPath)
	if err != nil || rawInfo.Size() == 0 {
		return saveToLibraryResult{}, errors.New("下载的音频文件为空")
	}

	srcExt := strings.ToLower(filepath.Ext(rawPath))
	if magicExt := detectAudioExtFromMagic(rawPath); magicExt != "" && (srcExt == "" || srcExt == ".m4s" || srcExt == ".bin") {
		srcExt = magicExt
	}

	if onProgress != nil {
		onProgress("processing", rawInfo.Size(), rawInfo.Size(), 55)
	}
	processedPath, targetExt, ffArgs := buildExtractFFmpegArgs(
		rawPath, tmpDir, qualityMode, srcExt, "", job.Title, job.Artist, job.Album,
	)
	if err := ffmpegPostRunner(ctx, s.ffmpegBinaryPath(), ffArgs); err != nil {
		return saveToLibraryResult{}, err
	}
	procInfo, err := os.Stat(processedPath)
	if err != nil || procInfo.Size() == 0 {
		return saveToLibraryResult{}, errors.New("ffmpeg 转码输出文件为空")
	}

	saveLyrics := job.SaveLyrics
	params := saveToLibraryParams{
		Quality:               qualityMode,
		SourceID:              targetSrc.ID,
		SubDir:                job.SubDir,
		OrganizeByArtistAlbum: job.Organize,
		SaveLyrics:            &saveLyrics,
		Title:                 job.Title,
		Artist:                job.Artist,
		Album:                 job.Album,
		Duration:              job.Duration,
		Cover:                 job.Cover,
		AllowShortClip:        true,
	}
	return s.persistExtractedFileToLibrary(ctx, processedPath, targetExt, procInfo.Size(), targetSrc, params, onProgress)
}

func (s *Server) persistExtractedFileToLibrary(
	ctx context.Context,
	srcFilePath string,
	ext string,
	fileSize int64,
	targetSrc model.Source,
	body saveToLibraryParams,
	onProgress downloadProgressFunc,
) (saveToLibraryResult, error) {
	relParts := sanitizeSubDirParts(body.SubDir)
	if body.OrganizeByArtistAlbum || body.Organize {
		artistPart := sanitizePathSegment(body.Artist)
		if artistPart == "" {
			artistPart = "Unknown Artist"
		}
		albumPart := sanitizePathSegment(body.Album)
		if albumPart == "" {
			albumPart = "Singles"
		}
		relParts = append(relParts, artistPart, albumPart)
	}

	filenamePattern := model.NormalizeFilenamePattern(targetSrc.FilenamePattern)
	albumMode := model.NormalizeAlbumMode(targetSrc.AlbumMode)
	baseName := ""
	if strings.TrimSpace(body.Artist) != "" && strings.TrimSpace(body.Title) != "" {
		if filenamePattern == model.FilenameArtistTitle {
			baseName = sanitizePathSegment(body.Artist + " - " + body.Title)
		} else {
			baseName = sanitizePathSegment(body.Title + " - " + body.Artist)
		}
	} else if strings.TrimSpace(body.Title) != "" {
		baseName = sanitizePathSegment(body.Title)
	} else {
		baseName = fmt.Sprintf("extract-%d", time.Now().Unix())
	}

	saveLyrics := true
	if body.SaveLyrics != nil {
		saveLyrics = *body.SaveLyrics
	}

	// Branch: WebDAV target
	if targetSrc.Type == model.SourceWebDAV {
		if onProgress != nil {
			onProgress("uploading", 0, fileSize, 75)
		}
		if err := s.WebDAV.EnsureDir(ctx, targetSrc, relParts); err != nil {
			return saveToLibraryResult{}, fmt.Errorf("创建 WebDAV 目录失败: %w", err)
		}
		if len(relParts) > 0 {
			s.invalidateDownloadTargetCaches()
		}
		audioParts := append(append([]string{}, relParts...), baseName+ext)
		targetURL, err := webdav.JoinURL(targetSrc.URL, audioParts...)
		if err != nil {
			return saveToLibraryResult{}, fmt.Errorf("构造 WebDAV 文件地址失败: %w", err)
		}
		audioCT := contentTypeForExt(ext)
		upFile, err := os.Open(srcFilePath)
		if err != nil {
			return saveToLibraryResult{}, fmt.Errorf("读取音频文件失败: %w", err)
		}
		putErr := s.WebDAV.PutFile(ctx, targetURL, targetSrc, upFile, fileSize, audioCT)
		_ = upFile.Close()
		if putErr != nil {
			return saveToLibraryResult{}, fmt.Errorf("上传音频到 WebDAV 失败: %w", putErr)
		}

		parsedMeta, hasParsedMeta := scanner.ReadAudioMetadata(srcFilePath)
		title := strings.TrimSpace(body.Title)
		artist := strings.TrimSpace(body.Artist)
		album := strings.TrimSpace(body.Album)
		folderAlbum := ""
		relDirSlash := strings.Join(relParts, "/")
		if len(relParts) > 0 {
			folderAlbum = relParts[len(relParts)-1]
		}
		year, trackNum, discNum, duration, bitRate := 0, 0, 0, body.Duration, 0
		genre := ""
		embeddedCover := false
		if hasParsedMeta {
			if title == "" && !isDirtyAudioTag(parsedMeta.Title, baseName) {
				title = strings.TrimSpace(parsedMeta.Title)
			}
			if artist == "" && !isDirtyAudioTag(parsedMeta.Artist, baseName) {
				artist = strings.TrimSpace(parsedMeta.Artist)
			}
			if album == "" && albumMode != model.AlbumModeFolder && !isDirtyAudioTag(parsedMeta.Album, baseName) {
				album = strings.TrimSpace(parsedMeta.Album)
			}
			year = parsedMeta.Year
			genre = scanner.NormalizeGenre(parsedMeta.Genre)
			trackNum = parsedMeta.Track
			discNum = parsedMeta.Disc
			if parsedMeta.Duration > 0 {
				duration = parsedMeta.Duration
			}
			bitRate = parsedMeta.BitRate
			embeddedCover = parsedMeta.HasEmbeddedArt
		}
		if albumMode == model.AlbumModeFolder {
			album = folderAlbum
		} else if album == "" && folderAlbum != "" {
			album = folderAlbum
		}
		if title == "" {
			title = baseName
		}
		if artist == "" {
			artist = "Unknown Artist"
		}
		artistID := scanner.StableID("ar", strings.ToLower(artist))
		albumID := ""
		if album != "" {
			if albumMode == model.AlbumModeFolder && relDirSlash != "" {
				albumID = scanner.StableID("al", targetSrc.ID+"|"+relDirSlash)
			} else {
				albumID = scanner.StableID("al", strings.ToLower(artist)+"|"+strings.ToLower(album))
			}
		}
		now := time.Now()
		tr := model.Track{
			ID:            scanner.StableID("tr", targetSrc.ID+"|"+targetURL),
			Title:         title,
			Artist:        artist,
			ArtistID:      artistID,
			Album:         album,
			AlbumID:       albumID,
			Genre:         genre,
			Year:          year,
			TrackNumber:   trackNum,
			DiscNumber:    discNum,
			Duration:      duration,
			Size:          fileSize,
			BitRate:       bitRate,
			Suffix:        strings.TrimPrefix(ext, "."),
			ContentType:   audioCT,
			SourceID:      targetSrc.ID,
			SourceType:    model.SourceWebDAV,
			Location:      targetURL,
			EmbeddedCover: embeddedCover,
			HasCover:      embeddedCover,
			CanonicalKey:  store.CanonicalTrackKey(artist, title),
			AddedAt:       now,
			ModifiedAt:    now,
		}

		lyricsSaved := false
		lyricsRelPath := ""
		if saveLyrics && s.Scraper != nil {
			lrcCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
			if fetched, _, err := s.Scraper.Fetch(lrcCtx, tr); err == nil && strings.TrimSpace(fetched) != "" {
				lrcParts := append(append([]string{}, relParts...), baseName+".lrc")
				if lrcURL, err := webdav.JoinURL(targetSrc.URL, lrcParts...); err == nil {
					if err := s.WebDAV.PutFile(ctx, lrcURL, targetSrc, strings.NewReader(fetched), int64(len(fetched)), "text/plain; charset=utf-8"); err == nil {
						lyricsSaved = true
						tr.HasLyrics = true
						tr.LyricsPath = lrcURL
						lyricsRelPath = strings.Join(lrcParts, "/")
					}
				}
			}
			cancel()
		}

		if !tr.HasCover && strings.TrimSpace(body.Cover) != "" {
			if s.cacheExternalTrackCover(ctx, tr.ID, body.Cover) {
				tr.HasCover = true
			}
		}
		if err := s.Store.UpsertTrack(tr); err != nil {
			return saveToLibraryResult{}, fmt.Errorf("写入曲库索引失败: %w", err)
		}
		return saveToLibraryResult{
			Track:              tr,
			SavedPath:          targetURL,
			RelativePath:       strings.Join(audioParts, "/"),
			SourceID:           targetSrc.ID,
			SourceName:         targetSrc.Name,
			Quality:            body.Quality,
			Bytes:              fileSize,
			LyricsSaved:        lyricsSaved,
			LyricsRelativePath: lyricsRelPath,
		}, nil
	}

	// Branch: Local filesystem target (copy into target dir temp file then atomic rename, safe across mounts)
	absRoot, err := filepath.Abs(targetSrc.Path)
	if err != nil {
		return saveToLibraryResult{}, fmt.Errorf("invalid source root path")
	}
	targetDir := absRoot
	if len(relParts) > 0 {
		targetDir = filepath.Join(append([]string{absRoot}, relParts...)...)
	}
	absTargetDir, err := filepath.Abs(targetDir)
	if err != nil || (absTargetDir != absRoot && !strings.HasPrefix(absTargetDir, absRoot+string(os.PathSeparator))) {
		return saveToLibraryResult{}, fmt.Errorf("非法子目录路径")
	}
	if err := os.MkdirAll(absTargetDir, 0o755); err != nil {
		return saveToLibraryResult{}, fmt.Errorf("创建目标目录失败: %w", err)
	}
	if len(relParts) > 0 {
		s.invalidateDownloadTargetCaches()
	}
	finalPath := filepath.Join(absTargetDir, baseName+ext)
	absFinal, err := filepath.Abs(finalPath)
	if err != nil || !strings.HasPrefix(absFinal, absRoot+string(os.PathSeparator)) {
		return saveToLibraryResult{}, fmt.Errorf("非法目标文件路径")
	}

	inFile, err := os.Open(srcFilePath)
	if err != nil {
		return saveToLibraryResult{}, fmt.Errorf("读取处理后的音频文件失败: %w", err)
	}
	defer inFile.Close()

	dstTmp, err := os.CreateTemp(absTargetDir, ".auralis-extract-*"+ext)
	if err != nil {
		return saveToLibraryResult{}, fmt.Errorf("创建目标临时文件失败: %w", err)
	}
	dstTmpPath := dstTmp.Name()
	cleanupDst := true
	defer func() {
		if cleanupDst {
			_ = os.Remove(dstTmpPath)
		}
	}()
	written, copyErr := io.Copy(dstTmp, inFile)
	closeErr := dstTmp.Close()
	if copyErr != nil || closeErr != nil || written == 0 {
		return saveToLibraryResult{}, ioCopyFailure("写入目标音频文件失败", copyErr, closeErr, written, 0)
	}
	_ = os.Chmod(dstTmpPath, 0o644)
	if err := os.Rename(dstTmpPath, absFinal); err != nil {
		return saveToLibraryResult{}, fmt.Errorf("保存文件到目标目录失败: %w", err)
	}
	cleanupDst = false

	tr, scanErr := scanner.ScanLocalFileWithOptions(targetSrc.ID, targetSrc.Path, absFinal, scanner.ScanOptions{
		AlbumMode:       targetSrc.AlbumMode,
		FilenamePattern: targetSrc.FilenamePattern,
	})
	if scanErr != nil {
		return saveToLibraryResult{}, fmt.Errorf("文件已保存但入库扫描失败: %w", scanErr)
	}
	metaChanged := false
	if strings.TrimSpace(body.Title) != "" && (tr.Title == "" || tr.Title == baseName || isDirtyAudioTag(tr.Title, baseName)) {
		tr.Title = strings.TrimSpace(body.Title)
		metaChanged = true
	}
	if strings.TrimSpace(body.Artist) != "" && (tr.Artist == "" || tr.Artist == "Unknown Artist" || isDirtyAudioTag(tr.Artist, baseName)) {
		tr.Artist = strings.TrimSpace(body.Artist)
		metaChanged = true
	}
	if albumMode != model.AlbumModeFolder && strings.TrimSpace(body.Album) != "" && (tr.Album == "" || isDirtyAudioTag(tr.Album, baseName)) {
		tr.Album = strings.TrimSpace(body.Album)
		metaChanged = true
	}
	if tr.Duration == 0 && body.Duration > 0 {
		tr.Duration = body.Duration
	}
	tr.Genre = scanner.NormalizeGenre(tr.Genre)
	if metaChanged {
		tr.ArtistID = scanner.StableID("ar", strings.ToLower(tr.Artist))
		if albumMode != model.AlbumModeFolder && tr.Album != "" {
			tr.AlbumID = scanner.StableID("al", strings.ToLower(tr.Artist)+"|"+strings.ToLower(tr.Album))
		}
	}
	tr.CanonicalKey = store.CanonicalTrackKey(tr.Artist, tr.Title)

	lyricsSaved := false
	lyricsRelPath := ""
	if saveLyrics {
		lrcRaw := ""
		if cached, ok := lyrics.ReadCached(s.Cfg.DataDir, tr.ID); ok && strings.TrimSpace(cached) != "" {
			lrcRaw = cached
		} else if s.Scraper != nil {
			lrcCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
			if fetched, _, err := s.Scraper.Fetch(lrcCtx, tr); err == nil && strings.TrimSpace(fetched) != "" {
				lrcRaw = fetched
			}
			cancel()
		}
		if strings.TrimSpace(lrcRaw) != "" {
			absLrc, lrcPathErr := filepath.Abs(filepath.Join(absTargetDir, baseName+".lrc"))
			if lrcPathErr == nil && strings.HasPrefix(absLrc, absRoot+string(os.PathSeparator)) {
				if tmpLrc, err := os.CreateTemp(absTargetDir, ".auralis-lrc-*.tmp"); err == nil {
					tmpLrcPath := tmpLrc.Name()
					_, wErr := tmpLrc.WriteString(lrcRaw)
					cErr := tmpLrc.Close()
					if wErr == nil && cErr == nil {
						_ = os.Chmod(tmpLrcPath, 0o644)
						if err := os.Rename(tmpLrcPath, absLrc); err == nil {
							lyricsSaved = true
							tr.HasLyrics = true
							tr.LyricsPath = absLrc
							if rel, err := filepath.Rel(absRoot, absLrc); err == nil {
								lyricsRelPath = filepath.ToSlash(rel)
							}
						} else {
							_ = os.Remove(tmpLrcPath)
						}
					} else {
						_ = os.Remove(tmpLrcPath)
					}
				}
			}
		}
	}

	if !tr.HasCover && strings.TrimSpace(body.Cover) != "" {
		if s.cacheExternalTrackCover(ctx, tr.ID, body.Cover) {
			tr.HasCover = true
		}
	}
	if err := s.Store.UpsertTrack(tr); err != nil {
		return saveToLibraryResult{}, fmt.Errorf("写入曲库索引失败: %w", err)
	}
	relPath, _ := filepath.Rel(absRoot, absFinal)
	return saveToLibraryResult{
		Track:              tr,
		SavedPath:          absFinal,
		RelativePath:       filepath.ToSlash(relPath),
		SourceID:           targetSrc.ID,
		SourceName:         targetSrc.Name,
		Quality:            body.Quality,
		Bytes:              written,
		LyricsSaved:        lyricsSaved,
		LyricsRelativePath: lyricsRelPath,
	}, nil
}
