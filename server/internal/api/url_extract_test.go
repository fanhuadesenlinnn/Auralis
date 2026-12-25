package api

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"openmusic/server/internal/config"
	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
)

func mockPublicLookup(t *testing.T) {
	t.Helper()
	orig := extractLookupIP
	extractLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		switch strings.ToLower(host) {
		case "internal.example.com":
			return []net.IPAddr{{IP: net.ParseIP("10.0.0.42")}}, nil
		case "loopback.example.com":
			return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
		default:
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		}
	}
	t.Cleanup(func() { extractLookupIP = orig })
}

func TestValidateExtractURL(t *testing.T) {
	mockPublicLookup(t)

	blocked := []string{
		"",
		"file:///etc/passwd",
		"ftp://example.com/audio.mp3",
		"javascript:alert(1)",
		"http://localhost/video",
		"http://sub.localhost/video",
		"http://127.0.0.1/video",
		"http://127.1.2.3:8080/video",
		"http://10.0.0.1/video",
		"http://172.16.0.1/video",
		"http://192.168.1.100/video",
		"http://169.254.169.254/latest/meta-data",
		"http://0.0.0.0/video",
		"http://[::1]/video",
		"http://[fc00::1]/video",
		"http://[fe80::1]/video",
		"https://internal.example.com/video",
		"https://loopback.example.com/video",
	}
	for _, raw := range blocked {
		if _, err := validateExtractURL(context.Background(), raw); err == nil {
			t.Errorf("expected URL %q to be blocked by SSRF guard, but it was allowed", raw)
		}
	}

	allowed := []string{
		"https://www.bilibili.com/video/BV1xx411c7mD",
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"http://93.184.216.34/track.mp3",
	}
	for _, raw := range allowed {
		if _, err := validateExtractURL(context.Background(), raw); err != nil {
			t.Errorf("expected public URL %q to be allowed, got error: %v", raw, err)
		}
	}
}

func TestAcquireSemBoundsAndCancel(t *testing.T) {
	sem := make(chan struct{}, 2)
	rel1, err := acquireSem(context.Background(), sem)
	if err != nil {
		t.Fatalf("acquire 1 failed: %v", err)
	}
	rel2, err := acquireSem(context.Background(), sem)
	if err != nil {
		t.Fatalf("acquire 2 failed: %v", err)
	}

	// 3rd acquire must block until timeout/cancel
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if _, err := acquireSem(ctx, sem); err == nil {
		t.Fatalf("expected 3rd acquire to block and time out")
	}

	// Double release must be safe (sync.Once) and free a slot
	rel1()
	rel1()

	rel3, err := acquireSem(context.Background(), sem)
	if err != nil {
		t.Fatalf("acquire 3 after release failed: %v", err)
	}
	rel2()
	rel3()
}

func TestExtStreamTicketsCapAndTTL(t *testing.T) {
	extTicketsMu.Lock()
	orig := extTickets
	extTickets = make(map[string]extStreamTicket)
	extTicketsMu.Unlock()
	defer func() {
		extTicketsMu.Lock()
		extTickets = orig
		extTicketsMu.Unlock()
	}()

	for i := 0; i < extTicketsMaxEntries+50; i++ {
		putExtStreamTicket("https://cdn.example.com/a.m4a", "a.m4a", nil, false)
	}

	extTicketsMu.Lock()
	size := len(extTickets)
	extTicketsMu.Unlock()
	if size > extTicketsMaxEntries {
		t.Fatalf("extTickets size %d exceeded max cap %d", size, extTicketsMaxEntries)
	}

	// Verify TTL expiration on read
	tok := putExtStreamTicket("https://cdn.example.com/expired.m4a", "old.m4a", nil, false)
	extTicketsMu.Lock()
	entry := extTickets[tok]
	entry.CreatedAt = time.Now().Add(-extTicketsTTL - time.Minute)
	extTickets[tok] = entry
	extTicketsMu.Unlock()

	if _, ok := getExtStreamTicket(tok); ok {
		t.Fatalf("expected expired ticket to be rejected")
	}
}

func TestBuildExtractFFmpegArgs(t *testing.T) {
	outDir := "/tmp/out"

	tests := []struct {
		name        string
		qualityMode string
		srcExt      string
		srcCodec    string
		wantExt     string
		wantArgs    []string
	}{
		{
			name:        "best flac copies",
			qualityMode: "best",
			srcExt:      ".flac",
			srcCodec:    "flac",
			wantExt:     ".flac",
			wantArgs:    []string{"-c:a", "copy", "-metadata", "title=My Song"},
		},
		{
			name:        "best wav converts to flac",
			qualityMode: "best",
			srcExt:      ".wav",
			srcCodec:    "pcm_s16le",
			wantExt:     ".flac",
			wantArgs:    []string{"-c:a", "flac"},
		},
		{
			name:        "best m4a/aac copies with faststart",
			qualityMode: "best",
			srcExt:      ".m4a",
			srcCodec:    "aac",
			wantExt:     ".m4a",
			wantArgs:    []string{"-c:a", "copy", "-movflags", "+faststart"},
		},
		{
			name:        "best mp3 copies",
			qualityMode: "best",
			srcExt:      ".mp3",
			srcCodec:    "mp3",
			wantExt:     ".mp3",
			wantArgs:    []string{"-c:a", "copy"},
		},
		{
			name:        "best opus/webm converts to universal m4a aac 256k",
			qualityMode: "best",
			srcExt:      ".webm",
			srcCodec:    "opus",
			wantExt:     ".m4a",
			wantArgs:    []string{"-c:a", "aac", "-b:a", "256k", "-movflags", "+faststart"},
		},
		{
			name:        "best ogg converts to universal m4a aac 256k",
			qualityMode: "best",
			srcExt:      ".ogg",
			srcCodec:    "vorbis",
			wantExt:     ".m4a",
			wantArgs:    []string{"-c:a", "aac", "-b:a", "256k", "-movflags", "+faststart"},
		},
		{
			name:        "best m4s converts to universal m4a aac 256k",
			qualityMode: "best",
			srcExt:      ".m4s",
			srcCodec:    "aac",
			wantExt:     ".m4a",
			wantArgs:    []string{"-c:a", "aac", "-b:a", "256k", "-movflags", "+faststart"},
		},
		{
			name:        "mp3-320 transcodes to libmp3lame 320k",
			qualityMode: "mp3-320",
			srcExt:      ".webm",
			srcCodec:    "opus",
			wantExt:     ".mp3",
			wantArgs:    []string{"-c:a", "libmp3lame", "-b:a", "320k"},
		},
		{
			name:        "m4a-128 transcodes to aac 128k",
			qualityMode: "m4a-128",
			srcExt:      ".flac",
			srcCodec:    "flac",
			wantExt:     ".m4a",
			wantArgs:    []string{"-c:a", "aac", "-b:a", "128k", "-movflags", "+faststart"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			outPath, ext, args := buildExtractFFmpegArgs("/tmp/raw"+tc.srcExt, outDir, tc.qualityMode, tc.srcExt, tc.srcCodec, "My Song", "My Artist", "My Album")
			if ext != tc.wantExt {
				t.Fatalf("got ext %q, want %q", ext, tc.wantExt)
			}
			if !strings.HasSuffix(outPath, tc.wantExt) {
				t.Fatalf("outPath %q does not end with %q", outPath, tc.wantExt)
			}
			if !slices.Contains(args, "-vn") {
				t.Errorf("expected -vn to always strip video in %v", args)
			}
			for _, want := range tc.wantArgs {
				if !slices.Contains(args, want) {
					t.Errorf("expected arg %q in %v", want, args)
				}
			}
			if !slices.Contains(args, "artist=My Artist") || !slices.Contains(args, "album=My Album") {
				t.Errorf("expected artist & album metadata args in %v", args)
			}
		})
	}
}

func TestParseYtdlpProbeJSON(t *testing.T) {
	// Live stream rejection
	liveJSON := `{"title":"24/7 Lo-Fi Radio","is_live":true,"duration":0}`
	if _, err := parseYtdlpProbeJSON("https://www.youtube.com/watch?v=live123", []byte(liveJSON)); err == nil {
		t.Fatalf("expected live stream to be rejected")
	}

	// Over 3h duration rejection
	longJSON := `{"title":"10 Hours Rain","is_live":false,"duration":10801}`
	if _, err := parseYtdlpProbeJSON("https://www.youtube.com/watch?v=long123", []byte(longJSON)); err == nil {
		t.Fatalf("expected >3h duration to be rejected")
	}

	// Valid audio-only format selection
	validJSON := `{
		"title": "晴天",
		"artist": "周杰伦",
		"album": "叶惠美",
		"duration": 269.4,
		"is_live": false,
		"thumbnail": "https://i.ytimg.com/vi/abc/hqdefault.jpg",
		"extractor_key": "Youtube",
		"webpage_url": "https://www.youtube.com/watch?v=abc",
		"formats": [
			{"format_id":"140","ext":"m4a","acodec":"mp4a.40.2","vcodec":"none","abr":128},
			{"format_id":"251","ext":"webm","acodec":"opus","vcodec":"none","abr":160},
			{"format_id":"22","ext":"mp4","acodec":"mp4a.40.2","vcodec":"avc1","abr":192}
		]
	}`
	res, err := parseYtdlpProbeJSON("https://www.youtube.com/watch?v=abc", []byte(validJSON))
	if err != nil {
		t.Fatalf("parseYtdlpProbeJSON failed: %v", err)
	}
	if res.Title != "晴天" || res.Artist != "周杰伦" || res.Album != "叶惠美" || res.Duration != 269 {
		t.Fatalf("unexpected probe metadata: %+v", res)
	}
	if res.AudioCodec != "opus" || res.AudioBitrate != 160 || res.AudioExt != "webm" || res.IsLossless {
		t.Fatalf("unexpected selected audio format: %+v", res)
	}
	if res.SourceSite != "Youtube" {
		t.Fatalf("unexpected sourceSite: %q", res.SourceSite)
	}
}

func TestSweepExtractTmpDir(t *testing.T) {
	base := t.TempDir()
	oldDir := filepath.Join(base, "dl-old")
	freshDir := filepath.Join(base, "dl-fresh")
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(freshDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(oldDir, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	removed := sweepExtractTmpDir(base, time.Hour)
	if removed != 1 {
		t.Fatalf("expected 1 removed dir, got %d", removed)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatalf("expected oldDir to be deleted")
	}
	if _, err := os.Stat(freshDir); err != nil {
		t.Fatalf("expected freshDir to be preserved, got %v", err)
	}
}

func TestHandleExtractProbeHTTP(t *testing.T) {
	mockPublicLookup(t)
	srv, cleanup := newExtSourcesTestServer(t, false)
	defer cleanup()

	origProbe := ytdlpProbeRunner
	defer func() { ytdlpProbeRunner = origProbe }()

	// 1. SSRF URL rejected with 400
	req := httptest.NewRequest(http.MethodPost, "/api/extract/probe", strings.NewReader(`{"url":"http://127.0.0.1:8080/secret"}`))
	rr := httptest.NewRecorder()
	srv.handleExtractProbe(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for SSRF URL, got %d: %s", rr.Code, rr.Body.String())
	}

	// 2. Live stream rejected with 422
	ytdlpProbeRunner = func(ctx context.Context, rawURL, proxyURL string) ([]byte, error) {
		return []byte(`{"title":"Live","is_live":true}`), nil
	}
	req = httptest.NewRequest(http.MethodPost, "/api/extract/probe", strings.NewReader(`{"url":"https://www.youtube.com/watch?v=live123"}`))
	rr = httptest.NewRecorder()
	srv.handleExtractProbe(rr, req)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for live stream, got %d: %s", rr.Code, rr.Body.String())
	}

	// 3. Valid probe returns 200 with exact schema
	ytdlpProbeRunner = func(ctx context.Context, rawURL, proxyURL string) ([]byte, error) {
		return []byte(`{
			"title":"夜曲",
			"uploader":"Jay Chou",
			"duration":226,
			"thumbnail":"https://img.example.com/cover.jpg",
			"extractor_key":"BiliBili",
			"webpage_url":"https://www.bilibili.com/video/BV1test",
			"formats":[{"format_id":"30280","ext":"m4a","acodec":"aac","vcodec":"none","abr":192}]
		}`), nil
	}
	req = httptest.NewRequest(http.MethodPost, "/api/extract/probe", strings.NewReader(`{"url":"https://www.bilibili.com/video/BV1test"}`))
	rr = httptest.NewRecorder()
	srv.handleExtractProbe(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid probe, got %d: %s", rr.Code, rr.Body.String())
	}
	var got extractProbeResult
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal probe response: %v", err)
	}
	if got.Title != "夜曲" || got.Artist != "Jay Chou" || got.Duration != 226 || got.SourceSite != "BiliBili" || got.AudioCodec != "aac" || got.AudioBitrate != 192 || got.AudioExt != "m4a" {
		t.Fatalf("unexpected probe response: %+v", got)
	}
}

func TestHandleExtractDownloadAndWorkerHTTP(t *testing.T) {
	mockPublicLookup(t)
	st, err := store.NewSQLiteStore(filepath.Join(t.TempDir(), "extract_dl.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer st.Close()

	musicDir := t.TempDir()
	src, err := st.SaveSource(model.Source{
		ID:      "src-local-test",
		Name:    "Local Test",
		Type:    model.SourceLocal,
		Path:    musicDir,
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}

	dataDir := t.TempDir()
	srv := &Server{
		Cfg:   config.Config{DataDir: dataDir, APIAuthEnabled: false},
		Store: st,
	}

	// 1. Invalid URL -> 400
	req := httptest.NewRequest(http.MethodPost, "/api/extract/download", strings.NewReader(`{"url":"http://192.168.1.1/test"}`))
	rr := httptest.NewRecorder()
	srv.handleExtractDownload(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for SSRF URL, got %d", rr.Code)
	}

	// 2. Invalid qualityMode -> 400
	req = httptest.NewRequest(http.MethodPost, "/api/extract/download", strings.NewReader(`{"url":"https://www.bilibili.com/video/BV1ok","qualityMode":"ogg-999"}`))
	rr = httptest.NewRecorder()
	srv.handleExtractDownload(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid qualityMode, got %d", rr.Code)
	}

	// 3. Valid enqueue -> 202 Accepted
	payload := `{"url":"https://www.bilibili.com/video/BV1ok","title":"稻香","artist":"周杰伦","album":"魔杰座","qualityMode":"mp3-320","targetSourceId":"` + src.ID + `","saveLyrics":false}`
	req = httptest.NewRequest(http.MethodPost, "/api/extract/download", strings.NewReader(payload))
	rr = httptest.NewRecorder()
	srv.handleExtractDownload(rr, req)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp1 struct {
		Job model.DownloadJob `json:"job"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp1); err != nil {
		t.Fatalf("unmarshal resp1: %v", err)
	}
	if resp1.Job.ID == "" || resp1.Job.Status != "queued" || resp1.Job.Quality != "mp3-320" {
		t.Fatalf("unexpected job: %+v", resp1.Job)
	}

	// 4. Duplicate URL while queued -> 200 OK deduplicated
	req = httptest.NewRequest(http.MethodPost, "/api/extract/download", strings.NewReader(payload))
	rr = httptest.NewRecorder()
	srv.handleExtractDownload(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 deduplicated, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp2 struct {
		Job          model.DownloadJob `json:"job"`
		Deduplicated bool              `json:"deduplicated"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("unmarshal resp2: %v", err)
	}
	if !resp2.Deduplicated || resp2.Job.ID != resp1.Job.ID {
		t.Fatalf("expected deduplicated job %s, got %+v", resp1.Job.ID, resp2)
	}

	// 5. Execute worker pipeline end-to-end with mocked yt-dlp & ffmpeg runners
	origDL := ytdlpDownloadRunner
	origFF := ffmpegPostRunner
	defer func() {
		ytdlpDownloadRunner = origDL
		ffmpegPostRunner = origFF
	}()

	ytdlpDownloadRunner = func(ctx context.Context, rawURL, tmpDir, proxyURL string) (string, error) {
		p := filepath.Join(tmpDir, "raw.webm")
		if err := os.WriteFile(p, []byte("fake-webm-audio-payload"), 0o644); err != nil {
			return "", err
		}
		return p, nil
	}
	ffmpegPostRunner = func(ctx context.Context, ffmpegBin string, args []string) error {
		outPath := args[len(args)-1]
		// Write minimal ID3 header so magic detection & scanner recognize .mp3
		return os.WriteFile(outPath, append([]byte("ID3\x03\x00\x00\x00\x00\x00\x00"), make([]byte, 512)...), 0o644)
	}

	res, err := srv.executeURLExtractJob(context.Background(), resp1.Job, nil)
	if err != nil {
		t.Fatalf("executeURLExtractJob failed: %v", err)
	}
	if res.Track.Title != "稻香" || res.Track.Artist != "周杰伦" || res.Track.Suffix != "mp3" {
		t.Fatalf("unexpected persisted track: %+v", res.Track)
	}
	if _, err := os.Stat(res.SavedPath); err != nil {
		t.Fatalf("expected saved audio file at %s: %v", res.SavedPath, err)
	}
	// Verify temp dir was cleaned up
	jobTmpDir := filepath.Join(extractTmpBaseDir(dataDir), sanitizePathSegment(resp1.Job.ID))
	if _, err := os.Stat(jobTmpDir); !os.IsNotExist(err) {
		t.Fatalf("expected temp dir %s to be cleaned up", jobTmpDir)
	}
}

func TestShouldBypassProxyForURL(t *testing.T) {
	cnURLs := []string{
		"https://www.bilibili.com/video/BV1xx411c7mD",
		"https://b23.tv/abc123",
		"https://v.douyin.com/iRNBho6/",
		"https://www.iesdouyin.com/share/video/123",
		"https://weibo.com/tv/show/1034:123456",
		"https://www.xiaoyuzhoufm.com/episode/123",
		"https://www.ximalaya.com/sound/123",
		"https://music.163.com/#/song?id=123",
		"https://y.qq.com/n/ryqq/songDetail/123",
		"https://www.acfun.cn/v/ac123",
		"https://v.youku.com/v_show/id_123.html",
		"https://www.iqiyi.com/v_123.html",
		"https://www.kugou.com/song/#hash=123",
		"https://www.kuwo.cn/play_detail/123",
		"https://music.migu.cn/v3/music/song/123",
		"https://www.xiaohongshu.com/explore/123",
		"https://xhslink.com/a/123",
	}
	for _, u := range cnURLs {
		if !shouldBypassProxyForURL(u) {
			t.Errorf("expected CN URL %q to bypass proxy first", u)
		}
	}

	overseasURLs := []string{
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://youtu.be/dQw4w9WgXcQ",
		"https://music.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://soundcloud.com/artist/track",
		"https://vimeo.com/123456",
		"https://x.com/user/status/123",
		"https://notbilibili.com/video/123",
		"not-a-valid-url",
	}
	for _, u := range overseasURLs {
		if shouldBypassProxyForURL(u) {
			t.Errorf("expected overseas/invalid URL %q NOT to bypass proxy", u)
		}
	}
}

func TestSelectBestAudioFormatMuxedFallback(t *testing.T) {
	// 1. Muxed formats with explicit acodec/abr when no audio-only format exists
	muxedExplicit := ytdlpJSONInfo{
		Formats: []ytdlpFormat{
			{FormatID: "v1", Ext: "mp4", ACodec: "none", VCodec: "avc1", TBR: 2000},
			{FormatID: "m1", Ext: "mp4", ACodec: "mp4a.40.2", VCodec: "avc1", ABR: 96, TBR: 500},
			{FormatID: "m2", Ext: "mp4", ACodec: "mp4a.40.2", VCodec: "avc1", ABR: 128, TBR: 800},
		},
	}
	codec, br, ext, lossless := selectBestAudioFormat(muxedExplicit)
	if codec != "mp4a.40.2" || br != 128 || ext != "mp4" || lossless {
		t.Fatalf("unexpected muxed explicit format: codec=%q br=%d ext=%q lossless=%v", codec, br, ext, lossless)
	}

	// 2. Muxed formats without acodec metadata (e.g. Douyin / Weibo)
	muxedUnknownCodec := ytdlpJSONInfo{
		Formats: []ytdlpFormat{
			{FormatID: "sb0", Ext: "mhtml", ACodec: "none", VCodec: "images"},
			{FormatID: "mp4-low", Ext: "mp4", ACodec: "", VCodec: "h264", TBR: 320},
			{FormatID: "mp4-mid", Ext: "mp4", ACodec: "", VCodec: "h264", TBR: 640},
		},
	}
	codec, br, ext, lossless = selectBestAudioFormat(muxedUnknownCodec)
	if codec != "" || br != 640 || ext != "mp4" || lossless {
		t.Fatalf("unexpected muxed unknown-acodec fallback: codec=%q br=%d ext=%q lossless=%v", codec, br, ext, lossless)
	}
}

func TestTranslateYtdlpError(t *testing.T) {
	cases := []struct {
		stderr   string
		wantPart string
	}{
		{"ERROR: Unsupported URL: https://example.com/foo", "暂不支持该链接格式"},
		{"ERROR: [youtube] Sign in to confirm you're not a bot. Use --cookies", "登录或人机验证"},
		{"ERROR: [youtube] The uploader has not made this video available in your country (geo-restricted)", "地区版权限制"},
		{"ERROR: [youtube] Private video. Sign in if you've been granted access", "私密内容"},
		{"ERROR: [youtube] Video unavailable", "私密内容"},
		{"ERROR: [generic] Requested format is not available. Use --list-formats", "未能找到可用的音视频流格式"},
	}
	for _, tc := range cases {
		got := translateYtdlpError(tc.stderr, errors.New("exit status 1"))
		if !strings.Contains(got, tc.wantPart) {
			t.Errorf("translateYtdlpError(%q) = %q, want substring %q", tc.stderr, got, tc.wantPart)
		}
	}
	// Non-YouTube login/bot errors must not dump English CLI --cookies hints
	nonYT := translateYtdlpError("ERROR: [bilibili] Sign in to confirm you're not a bot. Use --cookies-from-browser chrome", errors.New("exit status 1"))
	if nonYT != "目标平台要求登录或人机验证" || strings.Contains(nonYT, "--cookies") {
		t.Fatalf("unexpected non-YT auth translation: %q", nonYT)
	}
}

func TestTranslateYtdlpErrorForTargetAndNoDoublePrefix(t *testing.T) {
	botStderr := "ERROR: [youtube] dQw4w9WgXcQ: Sign in to confirm you're not a bot. Use --cookies-from-browser or --cookies for the authentication."

	// 1. YouTube without cookies -> friendly Chinese, wraps errYouTubeAuthRequired, zero English stderr
	errNoCookies := translateYtdlpErrorForTarget("https://music.youtube.com/watch?v=dQw4w9WgXcQ", false, botStderr, errors.New("exit status 1"))
	if !errors.Is(errNoCookies, errYouTubeAuthRequired) {
		t.Fatalf("expected errYouTubeAuthRequired, got %v", errNoCookies)
	}
	if errNoCookies.Error() != "YouTube 触发人机验证，尚未配置 YouTube Cookies（可在「设置 → 账户与连接」中上传）" {
		t.Fatalf("unexpected no-cookies message: %q", errNoCookies.Error())
	}

	// 2. YouTube with cookies -> friendly Chinese re-export guidance, wraps errYouTubeAuthRequired
	errWithCookies := translateYtdlpErrorForTarget("https://www.youtube.com/watch?v=dQw4w9WgXcQ", true, botStderr, errors.New("exit status 1"))
	if !errors.Is(errWithCookies, errYouTubeAuthRequired) {
		t.Fatalf("expected errYouTubeAuthRequired, got %v", errWithCookies)
	}
	if errWithCookies.Error() != "YouTube Cookies 已失效或触发人机验证，请前往「设置 → 账户与连接」重新导出并更新" {
		t.Fatalf("unexpected with-cookies message: %q", errWithCookies.Error())
	}

	// 3. Non-YouTube login error -> clean Chinese without --cookies-from-browser, does NOT wrap errYouTubeAuthRequired
	errOther := translateYtdlpErrorForTarget("https://www.bilibili.com/video/BV1test", false, "ERROR: please sign in. Use --cookies-from-browser", errors.New("exit status 1"))
	if errors.Is(errOther, errYouTubeAuthRequired) {
		t.Fatalf("non-YouTube error must not wrap errYouTubeAuthRequired")
	}
	if errOther.Error() != "目标平台要求登录或人机验证" {
		t.Fatalf("unexpected non-YouTube message: %q", errOther.Error())
	}

	// 4. End-to-end: runYtdlpDownload + downloadAndCacheYoutubeAudio produces NO double prefix and preserves sentinel
	origLookPath := ytdlpLookPath
	origExec := ytdlpExecCmd
	defer func() {
		ytdlpLookPath = origLookPath
		ytdlpExecCmd = origExec
	}()
	ytdlpLookPath = func(file string) (string, error) { return "/usr/local/bin/yt-dlp", nil }
	ytdlpExecCmd = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		return nil, []byte(botStderr), errors.New("exit status 1")
	}

	srv := &Server{Cfg: config.Config{DataDir: t.TempDir()}}
	_, dlErr := srv.downloadAndCacheYoutubeAudio(context.Background(), t.TempDir(), "dQw4w9WgXcQ")
	if !errors.Is(dlErr, errYouTubeAuthRequired) {
		t.Fatalf("expected errYouTubeAuthRequired from downloadAndCacheYoutubeAudio, got %v", dlErr)
	}
	if strings.Contains(dlErr.Error(), "YouTube 音频下载失败") || strings.Contains(dlErr.Error(), "yt-dlp 下载失败") || strings.Contains(dlErr.Error(), "Sign in") {
		t.Fatalf("unexpected prefixed/raw English error: %q", dlErr.Error())
	}
}

func TestYtdlpDownloadFormatAndProxyAutoFallback(t *testing.T) {
	// Verify download args prefer universal M4A/AAC first
	dlArgs := buildYtdlpDownloadArgs("https://v.douyin.com/abc/", "/tmp/raw.%(ext)s", "")
	fIdx := slices.Index(dlArgs, "-f")
	if fIdx < 0 || fIdx+1 >= len(dlArgs) || dlArgs[fIdx+1] != ytdlpDownloadFormat {
		t.Fatalf("expected -f %s in %v", ytdlpDownloadFormat, dlArgs)
	}
	if ytdlpDownloadFormat != "bestaudio[ext=m4a]/bestaudio[acodec^=mp4a]/bestaudio/best[height<=480]/best" {
		t.Fatalf("unexpected ytdlpDownloadFormat: %q", ytdlpDownloadFormat)
	}

	origLookPath := ytdlpLookPath
	origExec := ytdlpExecCmd
	defer func() {
		ytdlpLookPath = origLookPath
		ytdlpExecCmd = origExec
	}()
	ytdlpLookPath = func(file string) (string, error) { return "/usr/local/bin/yt-dlp", nil }

	proxy := "http://127.0.0.1:7890"

	// 1. CN URL: tries direct first (no --proxy), falls back to --proxy on 403
	var probeCalls [][]string
	ytdlpExecCmd = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		probeCalls = append(probeCalls, append([]string(nil), args...))
		if len(probeCalls) == 1 {
			return nil, []byte("ERROR: HTTP Error 403: Forbidden"), errors.New("exit status 1")
		}
		return []byte(`{"title":"ok"}`), nil, nil
	}
	out, err := runYtdlpProbe(context.Background(), "https://www.bilibili.com/video/BV1test", proxy)
	if err != nil {
		t.Fatalf("expected CN fallback probe to succeed, got err: %v", err)
	}
	if string(out) != `{"title":"ok"}` || len(probeCalls) != 2 {
		t.Fatalf("expected 2 calls and valid output, calls=%d out=%s", len(probeCalls), string(out))
	}
	if slices.Contains(probeCalls[0], "--proxy") {
		t.Fatalf("expected 1st CN call to be direct (no --proxy), got %v", probeCalls[0])
	}
	if !slices.Contains(probeCalls[1], "--proxy") {
		t.Fatalf("expected 2nd CN fallback call to use --proxy, got %v", probeCalls[1])
	}

	// 2. Overseas URL: tries --proxy first, falls back to direct on proxy error
	probeCalls = nil
	ytdlpExecCmd = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		probeCalls = append(probeCalls, append([]string(nil), args...))
		if len(probeCalls) == 1 {
			return nil, []byte("ERROR: Unable to download webpage: ProxyError connection refused"), errors.New("exit status 1")
		}
		return []byte(`{"title":"yt-ok"}`), nil, nil
	}
	out, err = runYtdlpProbe(context.Background(), "https://www.youtube.com/watch?v=abc", proxy)
	if err != nil || string(out) != `{"title":"yt-ok"}` || len(probeCalls) != 2 {
		t.Fatalf("expected overseas fallback probe to succeed in 2 calls, err=%v calls=%d", err, len(probeCalls))
	}
	if !slices.Contains(probeCalls[0], "--proxy") {
		t.Fatalf("expected 1st overseas call to use --proxy, got %v", probeCalls[0])
	}
	if slices.Contains(probeCalls[1], "--proxy") {
		t.Fatalf("expected 2nd overseas fallback call to be direct, got %v", probeCalls[1])
	}

	// 3. Non-network error does NOT retry and returns translated Chinese error
	probeCalls = nil
	ytdlpExecCmd = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		probeCalls = append(probeCalls, append([]string(nil), args...))
		return nil, []byte("ERROR: [youtube] Video unavailable"), errors.New("exit status 1")
	}
	_, err = runYtdlpProbe(context.Background(), "https://www.youtube.com/watch?v=gone", proxy)
	if err == nil || !strings.Contains(err.Error(), "私密内容") {
		t.Fatalf("expected translated Chinese error, got: %v", err)
	}
	if len(probeCalls) != 1 {
		t.Fatalf("expected no retry on non-network error, got %d calls", len(probeCalls))
	}

	// 4. runYtdlpDownload uses bestaudio/best[height<=480]/best and retries on 403
	tmpDir := t.TempDir()
	var dlCalls [][]string
	ytdlpExecCmd = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		dlCalls = append(dlCalls, append([]string(nil), args...))
		if len(dlCalls) == 1 {
			return nil, []byte("ERROR: HTTP Error 403: Forbidden"), errors.New("exit status 1")
		}
		if wErr := os.WriteFile(filepath.Join(tmpDir, "raw.mp4"), []byte("muxed-mp4-data"), 0o644); wErr != nil {
			return nil, nil, wErr
		}
		return nil, nil, nil
	}
	gotPath, err := runYtdlpDownload(context.Background(), "https://v.douyin.com/test/", tmpDir, proxy)
	if err != nil {
		t.Fatalf("expected runYtdlpDownload fallback to succeed, got: %v", err)
	}
	if filepath.Base(gotPath) != "raw.mp4" || len(dlCalls) != 2 {
		t.Fatalf("unexpected download result path=%q calls=%d", gotPath, len(dlCalls))
	}
	if !slices.Contains(dlCalls[0], ytdlpDownloadFormat) || slices.Contains(dlCalls[0], "--proxy") {
		t.Fatalf("expected 1st CN download call to be direct with %q, got %v", ytdlpDownloadFormat, dlCalls[0])
	}
	if !slices.Contains(dlCalls[1], "--proxy") {
		t.Fatalf("expected 2nd CN download fallback call to use --proxy, got %v", dlCalls[1])
	}
}

func TestYtdlpSocks5hNormalizationJSRuntimeAndScopedCookies(t *testing.T) {
	// 1. socks5:// -> socks5h:// normalization
	if got := normalizeYtdlpProxy("socks5://127.0.0.1:1080"); got != "socks5h://127.0.0.1:1080" {
		t.Fatalf("normalizeYtdlpProxy(socks5) = %q, want socks5h://127.0.0.1:1080", got)
	}
	if got := normalizeYtdlpProxy("socks5://user:pass@10.0.0.2:1080"); got != "socks5h://user:pass@10.0.0.2:1080" {
		t.Fatalf("normalizeYtdlpProxy(socks5 auth) = %q", got)
	}
	if got := normalizeYtdlpProxy("http://127.0.0.1:7890"); got != "http://127.0.0.1:7890" {
		t.Fatalf("normalizeYtdlpProxy(http) = %q", got)
	}

	origLookPath := ytdlpLookPath
	origExec := ytdlpExecCmd
	defer func() {
		ytdlpLookPath = origLookPath
		ytdlpExecCmd = origExec
	}()

	// 2. JS runtime detection: prefers deno over node, falls back to node
	ytdlpLookPath = func(file string) (string, error) {
		switch file {
		case "deno":
			return "/usr/local/bin/deno", nil
		case "node":
			return "/usr/bin/node", nil
		default:
			return "", errors.New("not found")
		}
	}
	if rt := detectYtdlpJSRuntime(); rt != "deno:/usr/local/bin/deno" {
		t.Fatalf("expected deno preferred, got %q", rt)
	}
	ytdlpLookPath = func(file string) (string, error) {
		if file == "node" {
			return "/usr/bin/node", nil
		}
		if file == "yt-dlp" {
			return "/usr/local/bin/yt-dlp", nil
		}
		return "", errors.New("not found")
	}
	if rt := detectYtdlpJSRuntime(); rt != "node:/usr/bin/node" {
		t.Fatalf("expected node fallback, got %q", rt)
	}

	// 3. Cookies passed ONLY for YouTube URLs, never for Bilibili/non-YouTube
	srv, cleanup := newYouTubeCookiesTestServer(t, false)
	defer cleanup()
	if err := writeYouTubeCookiesFileAtomic(srv.Cfg.DataDir, sampleValidYouTubeCookies); err != nil {
		t.Fatal(err)
	}
	_ = srv.saveYouTubeCookiesMeta(youtubeCookiesMeta{Status: "ok", LineCount: 3})

	ctx := withYtdlpServer(context.Background(), srv)

	// Non-YouTube probe must NOT pass --cookies
	var seenArgs []string
	ytdlpExecCmd = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		seenArgs = append([]string(nil), args...)
		return []byte(`{"title":"bili"}`), nil, nil
	}
	if _, err := runYtdlpProbe(ctx, "https://www.bilibili.com/video/BV1test", "socks5://127.0.0.1:1080"); err != nil {
		t.Fatalf("bili probe err: %v", err)
	}
	if slices.Contains(seenArgs, "--cookies") {
		t.Fatalf("cookies leaked to non-YouTube URL: %v", seenArgs)
	}
	if !slices.Contains(seenArgs, "--js-runtimes") || !slices.Contains(seenArgs, "node:/usr/bin/node") {
		t.Fatalf("expected --js-runtimes in probe args: %v", seenArgs)
	}

	// YouTube download MUST pass --cookies <tempCopy>, --proxy socks5h://..., --js-runtimes
	tmpDir := t.TempDir()
	var seenCookieFile string
	ytdlpExecCmd = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		seenArgs = append([]string(nil), args...)
		if idx := slices.Index(args, "--cookies"); idx >= 0 && idx+1 < len(args) {
			seenCookieFile = args[idx+1]
		}
		if err := os.WriteFile(filepath.Join(tmpDir, "raw.m4a"), []byte("audio-data"), 0o644); err != nil {
			return nil, nil, err
		}
		return nil, nil, nil
	}
	gotPath, err := runYtdlpDownload(ctx, "https://music.youtube.com/watch?v=dQw4w9WgXcQ", tmpDir, "socks5://127.0.0.1:1080")
	if err != nil {
		t.Fatalf("yt download err: %v", err)
	}
	if filepath.Base(gotPath) != "raw.m4a" {
		t.Fatalf("unexpected downloaded file: %q", gotPath)
	}
	if !slices.Contains(seenArgs, "socks5h://127.0.0.1:1080") {
		t.Fatalf("expected socks5h:// proxy in %v", seenArgs)
	}
	if seenCookieFile == "" || seenCookieFile == filepath.Join(srv.Cfg.DataDir, youtubeCookiesFilename) {
		t.Fatalf("expected temp copy cookie path, got %q", seenCookieFile)
	}
	if _, err := os.Stat(seenCookieFile); !os.IsNotExist(err) {
		t.Fatalf("expected temp cookie copy to be removed after runYtdlpDownload")
	}

	// Bot check failure on YouTube download marks cookies status "invalid"
	ytdlpExecCmd = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		return nil, []byte("ERROR: [youtube] Sign in to confirm you're not a bot"), errors.New("exit status 1")
	}
	_, err = runYtdlpDownload(ctx, "https://www.youtube.com/watch?v=dQw4w9WgXcQ", t.TempDir(), "")
	if err == nil {
		t.Fatal("expected download failure")
	}
	if st := srv.getYouTubeCookiesStatus(); st.Status != "invalid" {
		t.Fatalf("expected cookies status marked invalid after bot error, got %+v", st)
	}
}
