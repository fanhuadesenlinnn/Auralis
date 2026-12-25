package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"openmusic/server/internal/config"
	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
)

const sampleValidYouTubeCookies = `# Netscape HTTP Cookie File
# https://curl.se/docs/http-cookies.html
.youtube.com	TRUE	/	TRUE	1893456000	LOGIN_INFO	secret_login_token_value
#HttpOnly_.youtube.com	TRUE	/	TRUE	1893456000	SID	secret_sid_value
.google.com	TRUE	/	TRUE	1893456000	NID	secret_nid_value
`

func newYouTubeCookiesTestServer(t *testing.T, authEnabled bool) (*Server, func()) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.NewSQLiteStore(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	srv := &Server{
		Cfg: config.Config{
			DataDir:        dir,
			APIAuthEnabled: authEnabled,
		},
		Store: st,
	}
	return srv, func() { _ = st.Close() }
}

func TestIsYouTubeURL(t *testing.T) {
	allowed := []string{
		"https://youtube.com/watch?v=dQw4w9WgXcQ",
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://music.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://m.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://sub.music.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://youtu.be/dQw4w9WgXcQ",
		"http://www.youtu.be/dQw4w9WgXcQ",
		"https://YOUTUBE.COM./watch?v=abc",
	}
	for _, raw := range allowed {
		if !isYouTubeURL(raw) {
			t.Errorf("expected isYouTubeURL(%q) == true", raw)
		}
	}

	denied := []string{
		"",
		"not-a-url",
		"file:///youtube.com/watch?v=1",
		"javascript:alert('youtube.com')",
		"https://notyoutube.com/watch?v=1",
		"https://youtube.com.evil.com/watch?v=1",
		"https://evil-youtu.be/abc",
		"https://www.bilibili.com/video/BV1xx411c7mD",
		"https://soundcloud.com/youtube/track",
		"https://example.com/?next=https://youtube.com/watch?v=1",
		"http://127.0.0.1:8080/youtube.com",
	}
	for _, raw := range denied {
		if isYouTubeURL(raw) {
			t.Errorf("expected isYouTubeURL(%q) == false", raw)
		}
	}
}

func TestYouTubeCookiesSettingsLifecycleAndSecurity(t *testing.T) {
	srv, cleanup := newYouTubeCookiesTestServer(t, false)
	defer cleanup()

	// 1. Initial GET -> unconfigured
	req := httptest.NewRequest(http.MethodGet, "/api/settings/youtube-cookies", nil)
	rr := httptest.NewRecorder()
	srv.handleYouTubeCookiesSettings(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET status=%d body=%s", rr.Code, rr.Body.String())
	}
	var st youtubeCookiesStatusResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &st); err != nil {
		t.Fatalf("unmarshal GET: %v", err)
	}
	if st.Configured || st.Status != "unconfigured" || st.LineCount != 0 {
		t.Fatalf("unexpected initial status: %+v", st)
	}

	// 2. PUT invalid formats -> 400
	badPayloads := []string{
		`{"cookies":""}`,
		`{"cookies":"Cookie: SID=abc; HSID=def"}`,
		`{"cookies":"# Netscape HTTP Cookie File\n.bilibili.com\tTRUE\t/\tTRUE\t1893456000\tSESSDATA\tabc\n"}`,
		`{"cookies":"# Netscape HTTP Cookie File\n.youtube.com\tMAYBE\t/\tTRUE\t1893456000\tSID\tabc\n"}`,
		`{"cookies":"# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\tnotanumber\tSID\tabc\n"}`,
	}
	for _, body := range badPayloads {
		req = httptest.NewRequest(http.MethodPut, "/api/settings/youtube-cookies", strings.NewReader(body))
		rr = httptest.NewRecorder()
		srv.handleYouTubeCookiesSettings(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Errorf("expected 400 for bad payload %q, got %d: %s", body, rr.Code, rr.Body.String())
		}
	}

	// 3. PUT > 2 MiB -> 400
	oversize := strings.Repeat("a", youtubeCookiesMaxBytes+10)
	oversizeBody, _ := json.Marshal(map[string]string{"cookies": oversize})
	req = httptest.NewRequest(http.MethodPut, "/api/settings/youtube-cookies", strings.NewReader(string(oversizeBody)))
	rr = httptest.NewRecorder()
	srv.handleYouTubeCookiesSettings(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >2MiB cookies, got %d: %s", rr.Code, rr.Body.String())
	}

	// 4. PUT valid cookies -> 200, mode 0600, no secrets in SQLite meta or GET response
	putBody, _ := json.Marshal(map[string]string{"cookies": sampleValidYouTubeCookies})
	req = httptest.NewRequest(http.MethodPut, "/api/settings/youtube-cookies", strings.NewReader(string(putBody)))
	rr = httptest.NewRecorder()
	srv.handleYouTubeCookiesSettings(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT valid status=%d body=%s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "secret_login_token_value") || strings.Contains(rr.Body.String(), "secret_sid_value") {
		t.Fatalf("PUT response leaked raw cookies: %s", rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &st); err != nil {
		t.Fatalf("unmarshal PUT: %v", err)
	}
	if !st.Configured || st.Status != "ready" || st.LineCount != 3 || st.UpdatedAt == "" {
		t.Fatalf("unexpected status after PUT: %+v", st)
	}

	cookieFile := filepath.Join(srv.Cfg.DataDir, "youtube_cookies.txt")
	fi, err := os.Stat(cookieFile)
	if err != nil {
		t.Fatalf("expected cookie file at %s: %v", cookieFile, err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected cookie file mode 0600, got %o", perm)
	}

	// Verify SQLite meta contains NO raw cookie secrets
	rawMeta, ok := srv.Store.GetMeta(youtubeCookiesStatusMetaKey)
	if !ok || rawMeta == "" {
		t.Fatalf("expected meta key %q to be persisted", youtubeCookiesStatusMetaKey)
	}
	if strings.Contains(rawMeta, "secret_login_token_value") || strings.Contains(rawMeta, "secret_sid_value") || strings.Contains(rawMeta, "LOGIN_INFO") {
		t.Fatalf("SQLite meta leaked raw cookies: %s", rawMeta)
	}

	// GET must never return raw cookie content
	req = httptest.NewRequest(http.MethodGet, "/api/settings/youtube-cookies", nil)
	rr = httptest.NewRecorder()
	srv.handleYouTubeCookiesSettings(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET after PUT status=%d", rr.Code)
	}
	if strings.Contains(rr.Body.String(), "secret_login_token_value") || strings.Contains(rr.Body.String(), "secret_sid_value") {
		t.Fatalf("GET response leaked raw cookies: %s", rr.Body.String())
	}

	// 5. DELETE removes file and resets status to unconfigured
	req = httptest.NewRequest(http.MethodDelete, "/api/settings/youtube-cookies", nil)
	rr = httptest.NewRecorder()
	srv.handleYouTubeCookiesSettings(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("DELETE status=%d body=%s", rr.Code, rr.Body.String())
	}
	if _, err := os.Stat(cookieFile); !os.IsNotExist(err) {
		t.Fatalf("expected cookie file to be deleted, stat err=%v", err)
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &st); err != nil {
		t.Fatalf("unmarshal DELETE: %v", err)
	}
	if st.Configured || st.Status != "unconfigured" || st.LineCount != 0 {
		t.Fatalf("unexpected status after DELETE: %+v", st)
	}
}

func TestYouTubeCookiesRequiresAdmin(t *testing.T) {
	srv, cleanup := newYouTubeCookiesTestServer(t, true)
	defer cleanup()

	req := httptest.NewRequest(http.MethodGet, "/api/settings/youtube-cookies", nil)
	req = req.WithContext(context.WithValue(req.Context(), ctxUserKey, model.User{Username: "guest", Role: model.RoleListener}))
	rr := httptest.NewRecorder()
	srv.handleYouTubeCookiesSettings(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin GET, got %d", rr.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/settings/youtube-cookies/test", nil)
	req = req.WithContext(context.WithValue(req.Context(), ctxUserKey, model.User{Username: "guest", Role: model.RoleListener}))
	rr = httptest.NewRecorder()
	srv.handleYouTubeCookiesTest(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin POST test, got %d", rr.Code)
	}
}

func TestPrepareYouTubeCookiesTempCopy(t *testing.T) {
	srv, cleanup := newYouTubeCookiesTestServer(t, false)
	defer cleanup()

	// Unconfigured -> empty path and safe no-op cleanup
	p, clean := srv.prepareYouTubeCookiesTempCopy(t.TempDir())
	if p != "" {
		t.Fatalf("expected empty path when unconfigured, got %q", p)
	}
	clean()

	if err := writeYouTubeCookiesFileAtomic(srv.Cfg.DataDir, sampleValidYouTubeCookies); err != nil {
		t.Fatalf("write master cookies: %v", err)
	}
	tmpDir := t.TempDir()
	copyPath, cleanCopy := srv.prepareYouTubeCookiesTempCopy(tmpDir)
	if copyPath == "" {
		t.Fatal("expected temp copy path")
	}
	if filepath.Dir(copyPath) != tmpDir {
		t.Fatalf("expected copy in %s, got %s", tmpDir, copyPath)
	}
	fi, err := os.Stat(copyPath)
	if err != nil {
		t.Fatalf("stat copy: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected temp copy mode 0600, got %o", fi.Mode().Perm())
	}

	// Mutating temp copy must not affect master file
	if err := os.WriteFile(copyPath, []byte("mutated-by-yt-dlp"), 0o600); err != nil {
		t.Fatal(err)
	}
	cleanCopy()
	if _, err := os.Stat(copyPath); !os.IsNotExist(err) {
		t.Fatalf("expected temp copy to be cleaned up")
	}
	masterBytes, err := os.ReadFile(filepath.Join(srv.Cfg.DataDir, youtubeCookiesFilename))
	if err != nil {
		t.Fatalf("read master: %v", err)
	}
	if string(masterBytes) != sampleValidYouTubeCookies {
		t.Fatalf("master cookies file was altered")
	}
}

func TestHandleYouTubeCookiesTestAndMarkInvalid(t *testing.T) {
	srv, cleanup := newYouTubeCookiesTestServer(t, false)
	defer cleanup()

	origLookPath := ytdlpLookPath
	origExec := ytdlpExecCmd
	defer func() {
		ytdlpLookPath = origLookPath
		ytdlpExecCmd = origExec
	}()

	ytdlpLookPath = func(file string) (string, error) {
		switch file {
		case "yt-dlp":
			return "/usr/local/bin/yt-dlp", nil
		case "node":
			return "/usr/bin/node", nil
		default:
			return "", errors.New("not found")
		}
	}

	// Configure socks5:// proxy to verify socks5h:// normalization in test probe too
	if err := srv.Store.SetMeta(outboundProxyMetaKey, "socks5://127.0.0.1:1080"); err != nil {
		t.Fatal(err)
	}

	// 1. Test without cookies -> usedCookies=false, status="unconfigured"
	var gotArgs []string
	ytdlpExecCmd = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		gotArgs = append([]string(nil), args...)
		return []byte("Never Gonna Give You Up\n"), nil, nil
	}
	req := httptest.NewRequest(http.MethodPost, "/api/settings/youtube-cookies/test", nil)
	rr := httptest.NewRecorder()
	srv.handleYouTubeCookiesTest(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST test status=%d body=%s", rr.Code, rr.Body.String())
	}
	var res youtubeCookiesTestResult
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal test result: %v", err)
	}
	if !res.OK || res.UsedCookies || res.Status != "unconfigured" || !strings.Contains(res.Detail, "Never Gonna Give You Up") {
		t.Fatalf("unexpected test result without cookies: %+v", res)
	}
	if !slices.Contains(gotArgs, "--simulate") || !slices.Contains(gotArgs, "--js-runtimes") || !slices.Contains(gotArgs, "node:/usr/bin/node") {
		t.Fatalf("missing expected flags in %v", gotArgs)
	}
	if !slices.Contains(gotArgs, "socks5h://127.0.0.1:1080") {
		t.Fatalf("expected socks5h:// proxy normalization in %v", gotArgs)
	}
	if slices.Contains(gotArgs, "--cookies") {
		t.Fatalf("did not expect --cookies when unconfigured: %v", gotArgs)
	}

	// 2. Save cookies, then test succeeds -> status becomes "ok"
	if err := writeYouTubeCookiesFileAtomic(srv.Cfg.DataDir, sampleValidYouTubeCookies); err != nil {
		t.Fatal(err)
	}
	_ = srv.saveYouTubeCookiesMeta(youtubeCookiesMeta{Status: "ready", LineCount: 3})

	var observedCookiePath string
	ytdlpExecCmd = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		gotArgs = append([]string(nil), args...)
		if idx := slices.Index(args, "--cookies"); idx >= 0 && idx+1 < len(args) {
			observedCookiePath = args[idx+1]
			fi, err := os.Stat(observedCookiePath)
			if err != nil {
				return nil, []byte("missing temp cookie"), err
			}
			if fi.Mode().Perm() != 0o600 {
				return nil, []byte("bad cookie perm"), errors.New("bad perm")
			}
		}
		return []byte("Rick Astley\n"), nil, nil
	}

	req = httptest.NewRequest(http.MethodPost, "/api/settings/youtube-cookies/test", nil)
	rr = httptest.NewRecorder()
	srv.handleYouTubeCookiesTest(rr, req)
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if !res.OK || !res.UsedCookies || res.Status != "ok" {
		t.Fatalf("unexpected test result with cookies: %+v", res)
	}
	if observedCookiePath == "" || observedCookiePath == filepath.Join(srv.Cfg.DataDir, youtubeCookiesFilename) {
		t.Fatalf("expected isolated temp cookie path, got %q", observedCookiePath)
	}
	if _, err := os.Stat(observedCookiePath); !os.IsNotExist(err) {
		t.Fatalf("expected temp cookie file %q to be cleaned up after test", observedCookiePath)
	}

	// 3. Test fails with bot check -> status becomes "invalid" with Chinese error
	ytdlpExecCmd = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		return nil, []byte("ERROR: [youtube] Sign in to confirm you're not a bot. Use --cookies"), errors.New("exit status 1")
	}
	req = httptest.NewRequest(http.MethodPost, "/api/settings/youtube-cookies/test", nil)
	rr = httptest.NewRecorder()
	srv.handleYouTubeCookiesTest(rr, req)
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.OK || !res.UsedCookies || res.Status != "invalid" || !strings.Contains(res.Error, "YouTube Cookies 已失效或触发人机验证") || strings.Contains(res.Error, "--cookies") {
		t.Fatalf("unexpected failed test result: %+v", res)
	}
	st := srv.getYouTubeCookiesStatus()
	if st.Status != "invalid" || st.LastError == "" || st.LastCheckedAt == "" {
		t.Fatalf("expected persisted invalid status, got %+v", st)
	}

	// 4. markYouTubeCookiesMaybeInvalid ignores private video, marks LOGIN_REQUIRED
	_ = srv.saveYouTubeCookiesMeta(youtubeCookiesMeta{Status: "ok", LineCount: 3})
	srv.markYouTubeCookiesMaybeInvalid("ERROR: [youtube] Private video. Sign in if you've been granted access")
	if got := srv.getYouTubeCookiesStatus().Status; got != "ok" {
		t.Fatalf("private video should not mark cookies invalid, got %q", got)
	}
	srv.markYouTubeCookiesMaybeInvalid("ERROR: [youtube] LOGIN_REQUIRED: cookies are no longer valid")
	st = srv.getYouTubeCookiesStatus()
	if st.Status != "invalid" || !strings.Contains(st.LastError, "失效") {
		t.Fatalf("expected LOGIN_REQUIRED to mark cookies invalid, got %+v", st)
	}
}
