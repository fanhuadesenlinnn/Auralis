package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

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
