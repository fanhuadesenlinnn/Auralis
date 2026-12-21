package api

import (
	"testing"

	"openmusic/server/internal/lxsource"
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
