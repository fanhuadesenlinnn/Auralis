package api

import (
	"context"
	"encoding/json"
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
			name:        "best opus/webm transcodes to aac 256k",
			qualityMode: "best",
			srcExt:      ".webm",
			srcCodec:    "opus",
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
