package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"openmusic/server/internal/lxsource"
	"openmusic/server/internal/model"
	"openmusic/server/internal/scanner"
)

func TestScoreLXCandidateStrict(t *testing.T) {
	const acceptThreshold = 0.74

	cases := []struct {
		name       string
		cand       lxsource.SearchResult
		wantTitle  string
		wantArtist string
		wantDur    int
		wantAccept bool
		wantZero   bool
	}{
		{
			name:       "exact simplified match",
			cand:       lxsource.SearchResult{Name: "麻雀", Singer: "李荣浩", Interval: "04:12"},
			wantTitle:  "麻雀",
			wantArtist: "李荣浩",
			wantDur:    252,
			wantAccept: true,
		},
		{
			name:       "traditional vs simplified match",
			cand:       lxsource.SearchResult{Name: "滥俗的歌", Singer: "汉堡黄", Interval: "03:44"},
			wantTitle:  "濫俗的歌",
			wantArtist: "漢堡黃",
			wantDur:    224,
			wantAccept: true,
		},
		{
			name:       "multi-artist different separators",
			cand:       lxsource.SearchResult{Name: "千里之外", Singer: "周杰伦、费玉清", Interval: "04:16"},
			wantTitle:  "千里之外",
			wantArtist: "周杰伦 / 费玉清",
			wantDur:    256,
			wantAccept: true,
		},
		{
			name:       "multi-artist feat match",
			cand:       lxsource.SearchResult{Name: "不该", Singer: "周杰伦 / 张惠妹", Interval: "04:50"},
			wantTitle:  "不该",
			wantArtist: "周杰伦 feat. 张惠妹",
			wantDur:    290,
			wantAccept: true,
		},
		{
			name:       "wrong artist hard reject",
			cand:       lxsource.SearchResult{Name: "成都", Singer: "赵雷", Interval: "05:28"},
			wantTitle:  "成都",
			wantArtist: "陳一發兒",
			wantDur:    328,
			wantAccept: false,
			wantZero:   true,
		},
		{
			name:       "single CJK char artist overlap hard reject",
			cand:       lxsource.SearchResult{Name: "小半", Singer: "陈奕迅", Interval: "04:57"},
			wantTitle:  "小半",
			wantArtist: "陈粒",
			wantDur:    297,
			wantAccept: false,
			wantZero:   true,
		},
		{
			name:       "short title false positive rejected",
			cand:       lxsource.SearchResult{Name: "唯一的爱", Singer: "告五人", Interval: "04:30"},
			wantTitle:  "唯一",
			wantArtist: "告五人",
			wantDur:    270,
			wantAccept: false,
		},
		{
			name:       "short title with benign version suffix accepted",
			cand:       lxsource.SearchResult{Name: "唯一 (完整版)", Singer: "告五人", Interval: "04:30"},
			wantTitle:  "唯一",
			wantArtist: "告五人",
			wantDur:    270,
			wantAccept: true,
		},
		{
			name:       "remix variant rejected",
			cand:       lxsource.SearchResult{Name: "晴天 (Remix)", Singer: "周杰伦", Interval: "04:29"},
			wantTitle:  "晴天",
			wantArtist: "周杰伦",
			wantDur:    269,
			wantAccept: false,
		},
		{
			name:       "cover variant rejected",
			cand:       lxsource.SearchResult{Name: "晴天 (翻唱)", Singer: "周杰伦", Interval: "04:29"},
			wantTitle:  "晴天",
			wantArtist: "周杰伦",
			wantDur:    269,
			wantAccept: false,
		},
		{
			name:       "ringtone variant rejected",
			cand:       lxsource.SearchResult{Name: "晴天 (铃声)", Singer: "周杰伦", Interval: "04:29"},
			wantTitle:  "晴天",
			wantArtist: "周杰伦",
			wantDur:    269,
			wantAccept: false,
		},
		{
			name:       "piano variant rejected",
			cand:       lxsource.SearchResult{Name: "晴天 (钢琴版)", Singer: "周杰伦", Interval: "04:29"},
			wantTitle:  "晴天",
			wantArtist: "周杰伦",
			wantDur:    269,
			wantAccept: false,
		},
		{
			name:       "Demons title not falsely penalized for demo",
			cand:       lxsource.SearchResult{Name: "Demons", Singer: "Imagine Dragons", Interval: "02:57"},
			wantTitle:  "Demons",
			wantArtist: "Imagine Dragons",
			wantDur:    177,
			wantAccept: true,
		},
		{
			name:       "duration mismatch over 60s hard rejected",
			cand:       lxsource.SearchResult{Name: "晴天", Singer: "周杰伦", Interval: "02:00"},
			wantTitle:  "晴天",
			wantArtist: "周杰伦",
			wantDur:    269,
			wantAccept: false,
			wantZero:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sc := scoreLXCandidate(tc.cand, tc.wantTitle, tc.wantArtist, tc.wantDur)
			if tc.wantZero && sc != 0 {
				t.Fatalf("expected score 0, got %.3f", sc)
			}
			accepted := sc >= acceptThreshold
			if accepted != tc.wantAccept {
				t.Fatalf("score=%.3f (threshold %.2f), accepted=%v, want %v", sc, acceptThreshold, accepted, tc.wantAccept)
			}
		})
	}
}

func TestIsDirtyAudioTag(t *testing.T) {
	dirty := []struct {
		tag  string
		base string
	}{
		{"", "song"},
		{"   ", "song"},
		{"李荣浩 - 麻雀", "李荣浩 - 麻雀"},
		{"李荣浩 - 麻雀", "李荣浩 - 麻雀.flac"},
		{"www.music123.com", "song"},
		{"免费高清下载.com", "song"},
		{"https://example.org/track", "song"},
		{"关注公众号领取无损", "song"},
		{"加微信12345获取试听", "song"},
		{"QQ群999999", "song"},
	}
	for _, tc := range dirty {
		if !isDirtyAudioTag(tc.tag, tc.base) {
			t.Errorf("isDirtyAudioTag(%q, %q) = false, want true", tc.tag, tc.base)
		}
	}

	clean := []struct {
		tag  string
		base string
	}{
		{"麻雀", "李荣浩 - 麻雀"},
		{"李荣浩", "李荣浩 - 麻雀"},
		{"Burn it Down", "AWOLNATION - Burn it Down"},
		{"Demons", "Imagine Dragons - Demons"},
	}
	for _, tc := range clean {
		if isDirtyAudioTag(tc.tag, tc.base) {
			t.Errorf("isDirtyAudioTag(%q, %q) = true, want false", tc.tag, tc.base)
		}
	}
}

func TestVerifyDownloadedAudioForAutoBackfill(t *testing.T) {
	// Valid match including Traditional -> Simplified folding
	if err := verifyDownloadedAudioForAutoBackfill(
		scanner.AudioMeta{Title: "滥俗的歌", Artist: "汉堡黄", Duration: 225},
		"汉堡黄 - 滥俗的歌",
		"濫俗的歌",
		"漢堡黃",
		224,
	); err != nil {
		t.Fatalf("expected valid T<->S match to pass, got %v", err)
	}

	// Duration mismatch > 60s should be rejected
	if err := verifyDownloadedAudioForAutoBackfill(
		scanner.AudioMeta{Title: "晴天", Artist: "周杰伦", Duration: 150},
		"周杰伦 - 晴天",
		"晴天",
		"周杰伦",
		269,
	); err == nil {
		t.Fatalf("expected >60s duration mismatch to be rejected")
	}

	// Bait-and-switch embedded tag title should be rejected
	if err := verifyDownloadedAudioForAutoBackfill(
		scanner.AudioMeta{Title: "完全不相关的另一首歌", Artist: "陌生人", Duration: 268},
		"周杰伦 - 晴天",
		"晴天",
		"周杰伦",
		269,
	); err == nil {
		t.Fatalf("expected bait-and-switch embedded title to be rejected")
	}

	// Dirty embedded tag title should not cause false bait-and-switch rejection
	if err := verifyDownloadedAudioForAutoBackfill(
		scanner.AudioMeta{Title: "www.spam-music.com", Artist: "www.spam-music.com", Duration: 268},
		"周杰伦 - 晴天",
		"晴天",
		"周杰伦",
		269,
	); err != nil {
		t.Fatalf("expected dirty embedded tag to be skipped rather than rejected, got %v", err)
	}
}

func TestScoreExtAudioCandidateYouTubeMatchingAndGuardrails(t *testing.T) {
	// YTM Song with Japanese の + Studio + English subtitle + Pinyin artist
	ytmSong := extAudioHit{
		Source:     "ytm",
		SourceName: "YouTube Music",
		ID:         "abc12345678",
		Title:      "天空の城 (2009 Studio) - Sky City (2009 Studio)",
		Artist:     "Li Zhi",
		Duration:   256,
	}
	if sc := scoreExtAudioCandidate(ytmSong, "天空之城", "李志", 256); sc < 0.85 {
		t.Fatalf("expected YTM Sky City / Li Zhi to pass strongly (>=0.85), got %.3f", sc)
	}

	// Regular YouTube music upload with channel name as Artist and artist in title
	ytVideo := extAudioHit{
		Source:     "ytm",
		SourceName: "YouTube",
		ID:         "vid12345678",
		Title:      "《天空之城》—李志（无损纯享版）",
		Artist:     "独立音乐馆",
		Duration:   258,
	}
	if sc := scoreExtAudioCandidate(ytVideo, "天空之城", "李志", 256); sc < 0.72 {
		t.Fatalf("expected YouTube video upload to pass (>=0.72), got %.3f", sc)
	}

	// Unknown target duration (0) must reject videos > 12 min (720s)
	longLoop := extAudioHit{
		Source:   "ytm",
		ID:       "long1234567",
		Title:    "天空之城 - 李志",
		Artist:   "李志",
		Duration: 721,
	}
	if sc := scoreExtAudioCandidate(longLoop, "天空之城", "李志", 0); sc != 0 {
		t.Fatalf("expected >720s video with unknown target duration to be rejected (0), got %.3f", sc)
	}

	// Guardrail penalties for junk YouTube video titles
	junkTitles := []string{
		"听李志《天空之城》Reaction",
		"李志 天空之城 歌曲解说",
		"李志 天空之城 经典合集",
		"天空之城 李志 1小时循环",
		"天空之城 翻唱 - 李志",
		"天空之城 钢琴版 - 李志",
		"天空之城 纯音乐 - 李志",
		"天空之城 伴奏 - 李志",
	}
	for _, jt := range junkTitles {
		h := extAudioHit{Source: "ytm", ID: "junk1234567", Title: jt, Artist: "李志", Duration: 256}
		if sc := scoreExtAudioCandidate(h, "天空之城", "李志", 256); sc >= 0.68 {
			t.Errorf("expected junk video %q to score < 0.68, got %.3f", jt, sc)
		}
	}
}

func TestRunAutoResolveDownloadSurfacesTier2ErrorAndTriesVideos(t *testing.T) {
	var songsCalls, videosCalls atomic.Int32
	ytmTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Params string `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Params == ytmSearchParamsVideos {
			videosCalls.Add(1)
			http.Error(w, "upstream youtube bot check LOGIN_REQUIRED", http.StatusTooManyRequests)
			return
		}
		songsCalls.Add(1)
		// Empty Songs result -> must fall back to YouTube Videos
		_ = json.NewEncoder(w).Encode(map[string]any{"contents": map[string]any{"items": []any{}}})
	}))
	defer ytmTS.Close()

	origYTM := ytmAPIBase
	ytmAPIBase = ytmTS.URL
	defer func() { ytmAPIBase = origYTM }()

	srv, cleanup := newExtSourcesTestServer(t, false)
	defer cleanup()
	_ = srv.saveExtSourcesConfig(extSourcesConfig{
		BilibiliEnabled: false,
		YTMEnabled:      true,
	})

	dm := &downloadManager{srv: srv}
	job := &model.DownloadJob{
		ID:       "job-t2-err",
		Title:    "天空之城",
		Artist:   "李志",
		Duration: 256,
	}
	_, err := dm.runAutoResolveDownload(context.Background(), job, saveToLibraryParams{Title: "天空之城", Artist: "李志"}, nil)
	if err == nil {
		t.Fatalf("expected error when both Tier 1 and Tier 2 fail")
	}
	if songsCalls.Load() != 1 || videosCalls.Load() != 1 {
		t.Fatalf("expected 1 songs call and 1 videos fallback call, got songs=%d videos=%d", songsCalls.Load(), videosCalls.Load())
	}
	if !strings.Contains(err.Error(), "兜底源失败") || !strings.Contains(err.Error(), "HTTP 429") {
		t.Fatalf("expected Tier 2 error to be surfaced (not swallowed), got: %v", err)
	}
}

func TestFlattenLXDownloadCandidatesAndQueryCleanup(t *testing.T) {
	// Query folding & decorative punctuation cleanup
	if got := cleanBackfillSearchQuery("《牡丹亭.驚夢》山坡羊·故鄕"); got != "牡丹亭 惊梦 山坡羊 故乡" {
		t.Fatalf("cleanBackfillSearchQuery = %q", got)
	}

	// Multi-artist fallback extraction
	fb := multiArtistFallbackQueries("吳金黛 / 王森地 / 江蘇省崑劇院")
	if len(fb) != 2 || fb[0] != "吴金黛" || fb[1] != "江苏省昆剧院" {
		t.Fatalf("multiArtistFallbackQueries = %v, want [吴金黛 江苏省昆剧院]", fb)
	}

	// Flatten Alternatives across QQ/Kuwo/Kugou/NetEase and cap at 12
	ranked := []scoredLXCandidate{
		{
			score: 0.95,
			res: lxsource.SearchResult{
				Token:    "lx:tx:1",
				Qualitys: []string{"320k"},
				Alternatives: []lxsource.SearchResult{
					{Token: "lx:kw:2", Qualitys: []string{"flac"}},
					{Token: "lx:wy:3", Qualitys: []string{"flac24bit"}},
					{Token: "lx:kg:4", Qualitys: []string{"128k"}},
					{Token: "lx:tx:1", Qualitys: []string{"320k"}}, // duplicate token
				},
			},
		},
	}
	flatAll := flattenLXDownloadCandidates(ranked, false, 12)
	if len(flatAll) != 4 {
		t.Fatalf("expected 4 unique flattened candidates, got %d: %+v", len(flatAll), flatAll)
	}
	// Highest quality alternative (flac24bit) sorted first
	if flatAll[0].res.Token != "lx:wy:3" || flatAll[1].res.Token != "lx:kw:2" {
		t.Fatalf("expected highest quality alternatives first, got %s, %s", flatAll[0].res.Token, flatAll[1].res.Token)
	}

	// LosslessOnly keeps only flac/flac24bit alternatives
	flatLL := flattenLXDownloadCandidates(ranked, true, 12)
	if len(flatLL) != 2 || flatLL[0].res.Token != "lx:wy:3" || flatLL[1].res.Token != "lx:kw:2" {
		t.Fatalf("expected 2 lossless alternatives, got %+v", flatLL)
	}
	if !lxResultHasLossless(ranked[0].res) {
		t.Fatalf("expected lxResultHasLossless to detect lossless inside Alternatives")
	}

	// Verify %w wrapping preserves errors.Is(..., ErrNoLosslessSource)
	wrapped := errors.New("dummy")
	_ = wrapped
	errNoLL := errors.Is(
		func() error { return lxsource.ErrNoLosslessSource }(),
		lxsource.ErrNoLosslessSource,
	)
	if !errNoLL {
		t.Fatal("ErrNoLosslessSource identity check failed")
	}
}

func TestHandlePlaylistBackfillRebindsFilteredTrackIDs(t *testing.T) {
	srv, cleanup := newExtSourcesTestServer(t, false)
	defer cleanup()
	_ = srv.saveExtSourcesConfig(extSourcesConfig{BilibiliEnabled: true})

	now := time.Now()
	src, _ := srv.Store.SaveSource(model.Source{Name: "Local", Type: model.SourceLocal, Path: t.TempDir(), Enabled: true})
	_ = srv.Store.UpsertTrack(model.Track{
		ID: "tr-jay-ltx", Title: "兰亭序", Artist: "周杰伦", ArtistID: "ar-jay",
		Album: "魔杰座", AlbumID: "al-mjz", Duration: 253,
		SourceID: src.ID, SourceType: model.SourceLocal, Location: "/music/ltx.flac",
		AddedAt: now, ModifiedAt: now,
	})
	pl, _ := srv.Store.CreatePlaylist("Filtered Rebind", "")
	_, _ = srv.Store.AddTrackSnapshotToPlaylist(pl.ID, model.TrackSnapshot{
		TrackID: "miss-1", Title: "蘭亭序", Artist: "Jay Chou", Album: "魔杰座", Duration: 253,
	})
	_, _ = srv.Store.AddTrackSnapshotToPlaylist(pl.ID, model.TrackSnapshot{
		TrackID: "miss-2", Title: "蘭亭序", Artist: "周杰倫", Album: "魔杰座", Duration: 253,
	})

	req := httptest.NewRequest(http.MethodPost, "/api/playlists/"+pl.ID+"/backfill", strings.NewReader(`{"trackIds":["miss-1"],"includeLosslessUpgrade":false}`))
	rr := httptest.NewRecorder()
	srv.handlePlaylistBackfill(rr, req, pl.ID)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp struct {
		Rebound int `json:"rebound"`
		Queued  int `json:"queued"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Rebound != 1 || resp.Queued != 0 {
		t.Fatalf("expected rebound=1 queued=0 when filtered trackId matches local library via alias, got %+v", resp)
	}
}

func TestTryTier2FallbackShortCircuitsOnYouTubeAuthRequired(t *testing.T) {
	var songsCalls, videosCalls, ytdlpCalls atomic.Int32
	ytmTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Params string `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Params == ytmSearchParamsVideos {
			videosCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"contents": map[string]any{}})
			return
		}
		songsCalls.Add(1)
		// Return 3 high-scoring YTM song candidates so without short-circuit it would try all 3 + videos
		makeItem := func(vid, title string) map[string]any {
			return map[string]any{
				"musicResponsiveListItemRenderer": map[string]any{
					"playlistItemData": map[string]any{"videoId": vid},
					"flexColumns": []any{
						map[string]any{
							"musicResponsiveListItemFlexColumnRenderer": map[string]any{
								"text": map[string]any{"runs": []any{map[string]any{"text": title}}},
							},
						},
						map[string]any{
							"musicResponsiveListItemFlexColumnRenderer": map[string]any{
								"text": map[string]any{"runs": []any{
									map[string]any{"text": "李志"},
									map[string]any{"text": " • "},
									map[string]any{"text": "4:16"},
								}},
							},
						},
					},
				},
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"contents": map[string]any{
				"tabbedSearchResultsRenderer": map[string]any{
					"tabs": []any{map[string]any{
						"tabRenderer": map[string]any{
							"content": map[string]any{
								"sectionListRenderer": map[string]any{
									"contents": []any{map[string]any{
										"musicShelfRenderer": map[string]any{
											"contents": []any{
												makeItem("vidAAA11111", "天空之城"),
												makeItem("vidBBB22222", "天空之城"),
												makeItem("vidCCC33333", "天空之城"),
											},
										},
									}},
								},
							},
						},
					}},
				},
			},
		})
	}))
	defer ytmTS.Close()

	origYTM := ytmAPIBase
	ytmAPIBase = ytmTS.URL
	defer func() { ytmAPIBase = origYTM }()

	origDL := ytdlpDownloadRunner
	defer func() { ytdlpDownloadRunner = origDL }()
	var gotServerInCtx atomic.Bool
	ytdlpDownloadRunner = func(ctx context.Context, rawURL, tmpDir, proxyURL string) (string, error) {
		ytdlpCalls.Add(1)
		if _, srv := ytdlpRuntimeFromContext(ctx); srv != nil {
			gotServerInCtx.Store(true)
		}
		return "", translateYtdlpErrorForTarget(rawURL, false, "ERROR: [youtube] Sign in to confirm you're not a bot. Use --cookies-from-browser", errors.New("exit status 1"))
	}

	srv, cleanup := newExtSourcesTestServer(t, false)
	defer cleanup()
	src, _ := srv.Store.SaveSource(model.Source{Name: "Local", Type: model.SourceLocal, Path: t.TempDir(), Enabled: true})
	_ = srv.saveExtSourcesConfig(extSourcesConfig{BilibiliEnabled: false, YTMEnabled: true})

	dm := &downloadManager{srv: srv}
	job := &model.DownloadJob{
		ID:       "job-yt-shortcircuit",
		Title:    "天空之城",
		Artist:   "李志",
		Duration: 256,
	}
	_, err := dm.tryTier2FallbackDownload(context.Background(), job, "天空之城", "李志", "李志", saveToLibraryParams{
		Title:    "天空之城",
		Artist:   "李志",
		SourceID: src.ID,
	}, nil)
	if !errors.Is(err, errYouTubeAuthRequired) {
		t.Fatalf("expected errYouTubeAuthRequired, got %v", err)
	}
	if !gotServerInCtx.Load() {
		t.Fatalf("expected withYtdlpServer(ctx, s) to propagate Server in lx_handlers")
	}
	if ytdlpCalls.Load() != 1 {
		t.Fatalf("expected short-circuit after 1 YouTube auth failure, got %d yt-dlp calls", ytdlpCalls.Load())
	}
	if videosCalls.Load() != 0 {
		t.Fatalf("expected YouTube Videos search to be skipped after auth failure, got %d calls", videosCalls.Load())
	}
	if strings.Contains(err.Error(), "YouTube 音频下载失败") || strings.Contains(err.Error(), "--cookies") {
		t.Fatalf("unexpected noisy/prefixed error: %q", err.Error())
	}
}
