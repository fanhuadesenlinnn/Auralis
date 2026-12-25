package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	youtubeCookiesFilename       = "youtube_cookies.txt"
	youtubeCookiesStatusMetaKey  = "youtube_cookies_status_v1"
	youtubeCookiesMaxBytes       = 2 * 1024 * 1024
	defaultYouTubeCookiesTestURL = "https://music.youtube.com/watch?v=dQw4w9WgXcQ"
)

type ytdlpRuntimeCtxKey struct{}

var (
	ytCookiesMu sync.RWMutex

	ytdlpRuntimeMu      sync.RWMutex
	ytdlpDefaultDataDir string
	ytdlpDefaultServer  *Server

	// Package-level hooks for deterministic unit tests.
	youtubeCookiesTestURL  = defaultYouTubeCookiesTestURL
	ytdlpCookiesTestRunner = runYtdlpCookiesTest
)

type youtubeCookiesMeta struct {
	UpdatedAt     string `json:"updatedAt"`
	LineCount     int    `json:"lineCount"`
	Status        string `json:"status"`
	LastError     string `json:"lastError"`
	LastCheckedAt string `json:"lastCheckedAt"`
}

type youtubeCookiesStatusResponse struct {
	Configured    bool   `json:"configured"`
	UpdatedAt     string `json:"updatedAt"`
	LineCount     int    `json:"lineCount"`
	Status        string `json:"status"`
	LastError     string `json:"lastError"`
	LastCheckedAt string `json:"lastCheckedAt"`
}

type youtubeCookiesTestResult struct {
	OK          bool   `json:"ok"`
	UsedCookies bool   `json:"usedCookies"`
	Status      string `json:"status"`
	Detail      string `json:"detail"`
	Error       string `json:"error"`
}

func setDefaultYtdlpDataDir(dataDir string) {
	ytdlpRuntimeMu.Lock()
	ytdlpDefaultDataDir = strings.TrimSpace(dataDir)
	ytdlpRuntimeMu.Unlock()
}

func (s *Server) configureYtdlpRuntime() {
	if s == nil {
		return
	}
	ytdlpRuntimeMu.Lock()
	ytdlpDefaultDataDir = strings.TrimSpace(s.Cfg.DataDir)
	ytdlpDefaultServer = s
	ytdlpRuntimeMu.Unlock()
}

func withYtdlpServer(ctx context.Context, s *Server) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if s == nil {
		return ctx
	}
	return context.WithValue(ctx, ytdlpRuntimeCtxKey{}, s)
}

func ytdlpRuntimeFromContext(ctx context.Context) (string, *Server) {
	if ctx != nil {
		if s, ok := ctx.Value(ytdlpRuntimeCtxKey{}).(*Server); ok && s != nil {
			return strings.TrimSpace(s.Cfg.DataDir), s
		}
	}
	ytdlpRuntimeMu.RLock()
	dataDir := ytdlpDefaultDataDir
	srv := ytdlpDefaultServer
	ytdlpRuntimeMu.RUnlock()
	return dataDir, srv
}

func youtubeCookiesFilePath(dataDir string) string {
	d := strings.TrimSpace(dataDir)
	if d == "" {
		return ""
	}
	return filepath.Join(d, youtubeCookiesFilename)
}

// isYouTubeURL reports whether rawURL targets youtube.com, music.youtube.com,
// youtu.be, or any of their subdomains over http/https.
func isYouTubeURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "" {
		return false
	}
	return host == "youtube.com" || strings.HasSuffix(host, ".youtube.com") ||
		host == "youtu.be" || strings.HasSuffix(host, ".youtu.be")
}

func isYouTubeOrGoogleCookieDomain(domain string) bool {
	dom := strings.ToLower(strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(domain), "."), "."))
	if dom == "" {
		return false
	}
	return dom == "youtube.com" || strings.HasSuffix(dom, ".youtube.com") ||
		dom == "youtu.be" || strings.HasSuffix(dom, ".youtu.be") ||
		dom == "google.com" || strings.HasSuffix(dom, ".google.com")
}

func validateNetscapeCookies(raw string) (normalized string, lineCount int, err error) {
	if len(raw) > youtubeCookiesMaxBytes {
		return "", 0, errors.New("Cookies 文件过大（最大支持 2 MiB）")
	}
	content := strings.ReplaceAll(raw, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	if strings.TrimSpace(content) == "" {
		return "", 0, errors.New("请提供有效的 Netscape 格式 cookies.txt 内容")
	}

	lines := strings.Split(content, "\n")
	hasHeader := false
	hasYTOrGoogle := false
	var kept []string

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "#") && !strings.HasPrefix(trimmed, "#HttpOnly_") {
			if strings.Contains(strings.ToLower(trimmed), "netscape http cookie file") {
				hasHeader = true
			}
			kept = append(kept, line)
			continue
		}

		entry := line
		if strings.HasPrefix(entry, "#HttpOnly_") {
			entry = strings.TrimPrefix(entry, "#HttpOnly_")
		}
		fields := strings.Split(entry, "\t")
		if len(fields) != 7 {
			return "", 0, errors.New("Cookies 格式无效：请使用浏览器扩展导出标准 Netscape cookies.txt（每行 7 列 Tab 分隔）")
		}
		domain := strings.TrimSpace(fields[0])
		includeSub := strings.ToUpper(strings.TrimSpace(fields[1]))
		cookiePath := strings.TrimSpace(fields[2])
		secure := strings.ToUpper(strings.TrimSpace(fields[3]))
		expiry := strings.TrimSpace(fields[4])
		name := strings.TrimSpace(fields[5])

		if domain == "" || strings.ContainsAny(domain, " \t") ||
			(includeSub != "TRUE" && includeSub != "FALSE") ||
			cookiePath == "" ||
			(secure != "TRUE" && secure != "FALSE") ||
			name == "" {
			return "", 0, errors.New("Cookies 字段格式无效：请确认文件为标准 Netscape cookies.txt")
		}
		if _, parseErr := strconv.ParseInt(expiry, 10, 64); parseErr != nil {
			return "", 0, errors.New("Cookies 过期时间字段无效：请确认文件为标准 Netscape cookies.txt")
		}

		lineCount++
		if isYouTubeOrGoogleCookieDomain(domain) {
			hasYTOrGoogle = true
		}
		kept = append(kept, line)
	}

	if lineCount == 0 {
		return "", 0, errors.New("未检测到有效的 Netscape Cookie 条目，请使用扩展重新导出 cookies.txt")
	}
	if !hasYTOrGoogle {
		return "", 0, errors.New("Cookies 中未包含 YouTube 或 Google 域名条目，请确认已在无痕窗口登录 YouTube 后再导出")
	}

	if !hasHeader {
		kept = append([]string{"# Netscape HTTP Cookie File"}, kept...)
	}
	return strings.Join(kept, "\n") + "\n", lineCount, nil
}

func isYouTubeCookiesConfigured(dataDir string) bool {
	p := youtubeCookiesFilePath(dataDir)
	if p == "" {
		return false
	}
	ytCookiesMu.RLock()
	info, err := os.Stat(p)
	ytCookiesMu.RUnlock()
	return err == nil && !info.IsDir() && info.Size() > 0
}

func writeYouTubeCookiesFileAtomic(dataDir, content string) error {
	p := youtubeCookiesFilePath(dataDir)
	if p == "" {
		return errors.New("数据目录未配置，无法保存 Cookies")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return fmt.Errorf("创建数据目录失败: %w", err)
	}

	ytCookiesMu.Lock()
	defer ytCookiesMu.Unlock()

	tmp, err := os.CreateTemp(filepath.Dir(p), ".youtube_cookies_*.tmp")
	if err != nil {
		return fmt.Errorf("创建临时 Cookies 文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("设置 Cookies 文件权限失败: %w", err)
	}
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("写入 Cookies 文件失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("刷新 Cookies 文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭临时 Cookies 文件失败: %w", err)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return fmt.Errorf("设置 Cookies 文件权限失败: %w", err)
	}
	if err := os.Rename(tmpPath, p); err != nil {
		return fmt.Errorf("保存 Cookies 文件失败: %w", err)
	}
	cleanupTmp = false
	return nil
}

func removeYouTubeCookiesFile(dataDir string) error {
	p := youtubeCookiesFilePath(dataDir)
	if p == "" {
		return nil
	}
	ytCookiesMu.Lock()
	err := os.Remove(p)
	ytCookiesMu.Unlock()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// prepareYouTubeCookiesTempCopyFromDir copies youtube_cookies.txt into tmpDir
// (or os.TempDir() when tmpDir is empty) with mode 0600 so concurrent yt-dlp
// invocations never mutate or corrupt the master cookies file.
func prepareYouTubeCookiesTempCopyFromDir(dataDir, tmpDir string) (string, func()) {
	noop := func() {}
	masterPath := youtubeCookiesFilePath(dataDir)
	if masterPath == "" {
		return "", noop
	}

	ytCookiesMu.RLock()
	data, err := os.ReadFile(masterPath)
	ytCookiesMu.RUnlock()
	if err != nil || len(data) == 0 {
		return "", noop
	}

	if tmpDir != "" {
		if mkErr := os.MkdirAll(tmpDir, 0o755); mkErr != nil {
			return "", noop
		}
	}
	f, err := os.CreateTemp(tmpDir, "auralis-yt-cookies-*.txt")
	if err != nil {
		return "", noop
	}
	tmpPath := f.Name()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return "", noop
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return "", noop
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", noop
	}
	_ = os.Chmod(tmpPath, 0o600)
	return tmpPath, func() { _ = os.Remove(tmpPath) }
}

// prepareYouTubeCookiesTempCopy creates an isolated 0600 copy of the server's
// master youtube_cookies.txt inside tmpDir for a single yt-dlp invocation.
func (s *Server) prepareYouTubeCookiesTempCopy(tmpDir string) (string, func()) {
	if s == nil {
		return "", func() {}
	}
	return prepareYouTubeCookiesTempCopyFromDir(s.Cfg.DataDir, tmpDir)
}

func (s *Server) loadYouTubeCookiesMeta() youtubeCookiesMeta {
	if s == nil || s.Store == nil {
		return youtubeCookiesMeta{Status: "unconfigured"}
	}
	raw, ok := s.Store.GetMeta(youtubeCookiesStatusMetaKey)
	if !ok || strings.TrimSpace(raw) == "" {
		return youtubeCookiesMeta{Status: "unconfigured"}
	}
	var m youtubeCookiesMeta
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return youtubeCookiesMeta{Status: "unconfigured"}
	}
	return m
}

func (s *Server) saveYouTubeCookiesMeta(m youtubeCookiesMeta) error {
	if s == nil || s.Store == nil {
		return nil
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return s.Store.SetMeta(youtubeCookiesStatusMetaKey, string(data))
}

func (s *Server) getYouTubeCookiesStatus() youtubeCookiesStatusResponse {
	if s == nil {
		return youtubeCookiesStatusResponse{Status: "unconfigured"}
	}
	p := youtubeCookiesFilePath(s.Cfg.DataDir)
	var fi os.FileInfo
	var exists bool
	if p != "" {
		ytCookiesMu.RLock()
		info, err := os.Stat(p)
		ytCookiesMu.RUnlock()
		if err == nil && !info.IsDir() && info.Size() > 0 {
			fi = info
			exists = true
		}
	}
	if !exists {
		return youtubeCookiesStatusResponse{
			Configured: false,
			Status:     "unconfigured",
		}
	}

	meta := s.loadYouTubeCookiesMeta()
	status := strings.TrimSpace(meta.Status)
	switch status {
	case "ready", "ok", "invalid":
	default:
		status = "ready"
	}
	updatedAt := strings.TrimSpace(meta.UpdatedAt)
	if updatedAt == "" && fi != nil {
		updatedAt = fi.ModTime().UTC().Format(time.RFC3339)
	}
	return youtubeCookiesStatusResponse{
		Configured:    true,
		UpdatedAt:     updatedAt,
		LineCount:     meta.LineCount,
		Status:        status,
		LastError:     meta.LastError,
		LastCheckedAt: meta.LastCheckedAt,
	}
}

func isYouTubeCookiesInvalidStderr(stderr string) bool {
	low := strings.ToLower(strings.TrimSpace(stderr))
	if low == "" {
		return false
	}
	if strings.Contains(low, "private video") {
		return false
	}
	for _, kw := range []string{
		"login_required",
		"confirm you're not a bot",
		"confirm you’re not a bot",
		"sign in to confirm",
		"please sign in",
		"use --cookies",
		"cookies are no longer valid",
		"cookies have expired",
		"cookies expired",
		"invalid cookies",
		"re-export",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

// markYouTubeCookiesMaybeInvalid marks configured YouTube cookies as "invalid"
// when yt-dlp stderr indicates LOGIN_REQUIRED, bot checks, or expired cookies.
func (s *Server) markYouTubeCookiesMaybeInvalid(stderr string) {
	if s == nil || !isYouTubeCookiesConfigured(s.Cfg.DataDir) {
		return
	}
	if !isYouTubeCookiesInvalidStderr(stderr) {
		return
	}
	meta := s.loadYouTubeCookiesMeta()
	meta.Status = "invalid"
	meta.LastError = "YouTube 提示需要登录验证或 Cookies 已失效，请在无痕窗口重新导出并上传"
	meta.LastCheckedAt = time.Now().UTC().Format(time.RFC3339)
	_ = s.saveYouTubeCookiesMeta(meta)
}

func buildYtdlpCookiesTestArgs(rawURL, proxyURL, cookiesPath, jsRuntime string) []string {
	args := []string{"--simulate", "--no-playlist", "--no-warnings", "--print", "%(title)s"}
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

func runYtdlpCookiesTest(ctx context.Context, rawURL, dataDir, proxyURL string) (ok bool, usedCookies bool, detail string, errMsg string) {
	ytdlpPath, err := ytdlpLookPath("yt-dlp")
	if err != nil {
		return false, isYouTubeCookiesConfigured(dataDir), "", "yt-dlp 未安装或不在 PATH 中，无法测试 YouTube 可用性"
	}
	release, err := acquireSem(ctx, ytdlpSem)
	if err != nil {
		return false, isYouTubeCookiesConfigured(dataDir), "", "yt-dlp 并发队列等待超时或取消"
	}
	defer release()

	cookiesPath := ""
	cleanupCookies := func() {}
	if isYouTubeURL(rawURL) && strings.TrimSpace(dataDir) != "" {
		cookiesPath, cleanupCookies = prepareYouTubeCookiesTempCopyFromDir(dataDir, "")
	}
	defer cleanupCookies()
	usedCookies = cookiesPath != ""

	jsRuntime := detectYtdlpJSRuntime()
	validProxy := normalizeValidProxy(proxyURL)

	execOnce := func(p string) ([]byte, []byte, error) {
		cmdCtx, cancel := context.WithTimeout(ctx, extractProbeTimeout)
		defer cancel()
		return ytdlpExecCmd(cmdCtx, ytdlpPath, buildYtdlpCookiesTestArgs(rawURL, p, cookiesPath, jsRuntime)...)
	}

	stdout, stderr, runErr := execOnce(validProxy)
	if runErr != nil && validProxy != "" && ctx.Err() == nil && isYtdlpRetryableNetworkError(string(stderr), runErr) {
		if retryOut, retryStderr, retryErr := execOnce(""); retryErr == nil {
			stdout, stderr, runErr = retryOut, retryStderr, nil
		} else {
			stdout, stderr, runErr = retryOut, retryStderr, retryErr
		}
	}

	if runErr != nil {
		if errors.Is(runErr, context.DeadlineExceeded) {
			return false, usedCookies, "", "YouTube 可用性测试超时（超过 25 秒），请检查代理或网络连通性"
		}
		return false, usedCookies, "", translateYtdlpErrorForTarget(rawURL, usedCookies, string(stderr), runErr).Error()
	}

	title := ""
	for _, line := range strings.Split(string(stdout), "\n") {
		if t := strings.TrimSpace(line); t != "" {
			title = t
			break
		}
	}
	if title != "" {
		detail = "测试通过：" + title
	} else {
		detail = "YouTube 访问测试通过"
	}
	return true, usedCookies, detail, ""
}

func (s *Server) handleYouTubeCookiesSettings(w http.ResponseWriter, r *http.Request) {
	if !s.ensureAdmin(w, r) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.getYouTubeCookiesStatus())
	case http.MethodPut:
		var body struct {
			Cookies string `json:"cookies"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求 JSON 格式无效"})
			return
		}
		normalized, lineCount, err := validateNetscapeCookies(body.Cookies)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := writeYouTubeCookiesFileAtomic(s.Cfg.DataDir, normalized); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		meta := youtubeCookiesMeta{
			UpdatedAt:     time.Now().UTC().Format(time.RFC3339),
			LineCount:     lineCount,
			Status:        "ready",
			LastError:     "",
			LastCheckedAt: "",
		}
		if err := s.saveYouTubeCookiesMeta(meta); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, s.getYouTubeCookiesStatus())
	case http.MethodDelete:
		if err := removeYouTubeCookiesFile(s.Cfg.DataDir); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "删除 Cookies 文件失败: " + err.Error()})
			return
		}
		if err := s.saveYouTubeCookiesMeta(youtubeCookiesMeta{Status: "unconfigured"}); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, s.getYouTubeCookiesStatus())
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) handleYouTubeCookiesTest(w http.ResponseWriter, r *http.Request) {
	if !s.ensureAdmin(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}

	ok, usedCookies, detail, errMsg := ytdlpCookiesTestRunner(r.Context(), youtubeCookiesTestURL, s.Cfg.DataDir, s.getOutboundProxyRaw())
	now := time.Now().UTC().Format(time.RFC3339)

	status := "unconfigured"
	if usedCookies {
		meta := s.loadYouTubeCookiesMeta()
		meta.LastCheckedAt = now
		if ok {
			meta.Status = "ok"
			meta.LastError = ""
		} else {
			meta.Status = "invalid"
			meta.LastError = errMsg
		}
		_ = s.saveYouTubeCookiesMeta(meta)
		status = meta.Status
	}

	writeJSON(w, http.StatusOK, youtubeCookiesTestResult{
		OK:          ok,
		UsedCookies: usedCookies,
		Status:      status,
		Detail:      detail,
		Error:       errMsg,
	})
}
