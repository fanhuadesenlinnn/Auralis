package api

import (
	"testing"

	"openmusic/server/internal/lxsource"
	"openmusic/server/internal/scanner"
	"openmusic/server/internal/store"
)

func TestSplitTitleAndIntent(t *testing.T) {
	cases := []struct {
		raw      string
		wantCore string
		wantLive bool
	}{
		{"破繭（《鬥羅大陸》動畫2020年新主題曲）", "破繭", false},
		{"愛的輪迴 (《台北女子圖鑑》戲劇插曲)", "愛的輪迴", false},
		{"紫 - 电影《悟空传》插曲", "紫", false},
		{"Zoo - From \"Zootopia 2\"", "Zoo", false},
		{"凡人歌 - Live", "凡人歌", true},
		{"赤裸裸（搖滾版）", "赤裸裸", false},
		{"天空の城 (2009 Studio) - Sky City (2009 Studio)", "天空之城", false},
		{"天空之城 (2017跨年版)", "天空之城", true},
		{"《天空之城》—李志（无损纯享版）", "《天空之城》—李志", false},
	}
	for _, tc := range cases {
		pt := splitTitleAndIntent(tc.raw)
		if pt.CoreTitle != tc.wantCore || pt.WantLive != tc.wantLive {
			t.Errorf("splitTitleAndIntent(%q) = {CoreTitle:%q, WantLive:%v}, want {%q, %v}", tc.raw, pt.CoreTitle, pt.WantLive, tc.wantCore, tc.wantLive)
		}
	}
}

func TestPinyinAndFullT2SMatching(t *testing.T) {
	// Full ICU T->S table covers 於->于
	if got := store.NormalizeSearchText("我終於失去了你"); got != "我终于失去了你" {
		t.Fatalf("expected full T->S folding for 於->于, got %q", got)
	}
	// Generic Pinyin artist matching without hardcoded names
	if sim := pinyinArtistSim("Zhao Lei", "赵雷"); sim < 0.90 {
		t.Fatalf("expected Zhao Lei <-> 赵雷 >= 0.90, got %v", sim)
	}
	if sim := pinyinArtistSim("Yitai Wang", "王以太"); sim < 0.90 {
		t.Fatalf("expected Yitai Wang <-> 王以太 >= 0.90, got %v", sim)
	}
	// Soft band suffix match without mutating original artist name
	if sim := artistPairSim("唐朝", "唐朝乐队"); sim < 0.85 {
		t.Fatalf("expected soft band match 唐朝 <-> 唐朝乐队 >= 0.85, got %v", sim)
	}
	// Parenthetical dual-name extraction
	if sim := artistListSimV2("简约情人（Simple Lover)", "简约情人"); sim < 0.95 {
		t.Fatalf("expected dual-name match >= 0.95, got %v", sim)
	}
}

func TestScoreLXCandidateV2CrossLangAnchorAndDirtyTags(t *testing.T) {
	// Cross-language anchor: "山丘 - Jonathan Lee" (405s) -> "山丘 - 李宗盛" (405s)
	cand := lxsource.SearchResult{
		Name:      "山丘",
		Singer:    "李宗盛",
		AlbumName: "山丘",
		Interval:  "06:45", // 405s
		Qualitys:  []string{"flac", "320k"},
	}
	sc, learned := scoreLXCandidateV2(cand, "山丘", "Jonathan Lee", "山丘", 405, true)
	if sc < 0.74 || learned != "李宗盛" {
		t.Fatalf("expected cross-lang anchor pass with learned='李宗盛', got score=%v learned=%q", sc, learned)
	}

	// Cross-language anchor must NOT pass when duration is exact but album does NOT match
	// (prevents amateur cover singers like 吴紫涵 from hijacking Jay Chou).
	coverCand := lxsource.SearchResult{
		Name:      "晴天",
		Singer:    "吴紫涵",
		AlbumName: "翻唱合集",
		Interval:  "04:29", // exact 269s
	}
	if scCover, learnedCover := scoreLXCandidateV2(coverCand, "晴天", "Jay Chou", "叶惠美", 269, true); scCover > 0 || learnedCover != "" {
		t.Fatalf("expected cover singer with mismatched album to be rejected, got score=%v learned=%q", scCover, learnedCover)
	}

	// Cross-language anchor must NOT pass when duration is way off and album doesn't match
	badCand := lxsource.SearchResult{
		Name:      "山丘",
		Singer:    "陌生翻唱",
		AlbumName: "翻唱合集",
		Interval:  "05:10", // 310s vs 405s
	}
	if sc2, _ := scoreLXCandidateV2(badCand, "山丘", "Jonathan Lee", "山丘", 405, true); sc2 > 0 {
		t.Fatalf("expected wrong-duration cross-lang candidate to be rejected, got %v", sc2)
	}

	// OST-decorated title verified against clean embedded tag title
	if err := verifyDownloadedAudioForAutoBackfill(scanner.AudioMeta{Title: "破茧", Duration: 211}, "破茧", "破繭（《鬥羅大陸》動畫2020年新主題曲）", "張韶涵", 211); err != nil {
		t.Fatalf("expected OST core title verification to pass, got: %v", err)
	}
	// Platform placeholder tag "kuwo" should be treated as dirty and not cause false rejection
	if !isDirtyAudioTag("kuwo", "山坡羊") {
		t.Fatalf("expected 'kuwo' to be flagged as dirty audio tag")
	}
	if err := verifyDownloadedAudioForAutoBackfill(scanner.AudioMeta{Title: "kuwo", Duration: 182}, "山坡羊", "《牡丹亭.驚夢》山坡羊", "吳金黛", 182); err != nil {
		t.Fatalf("expected platform placeholder 'kuwo' not to reject valid audio, got: %v", err)
	}
	// Fake lossless check
	if err := verifyGenuineLosslessAudio(".mp3", scanner.AudioMeta{BitRate: 320, Duration: 200}, true, 8*1024*1024); err == nil {
		t.Fatalf("expected .mp3 to fail verifyGenuineLosslessAudio")
	}
	if err := verifyGenuineLosslessAudio(".flac", scanner.AudioMeta{BitRate: 128, Duration: 200}, true, 3*1024*1024); err == nil {
		t.Fatalf("expected 128kbps fake .flac to fail verifyGenuineLosslessAudio")
	}
	if err := verifyGenuineLosslessAudio(".flac", scanner.AudioMeta{BitRate: 920, Duration: 200}, true, 23*1024*1024); err != nil {
		t.Fatalf("expected genuine .flac to pass verifyGenuineLosslessAudio, got: %v", err)
	}
}

func TestSkyCityLiZhiMatching(t *testing.T) {
	if got := normalizeTitleForMatch("天空の城 (2009 Studio) - Sky City (2009 Studio)"); got != "天空之城" {
		t.Fatalf("normalizeTitleForMatch got %q, want %q", got, "天空之城")
	}
	if sim := artistListSimV2("李志", "Li Zhi"); sim < 0.90 {
		t.Fatalf("expected artistListSimV2('李志', 'Li Zhi') >= 0.90, got %v", sim)
	}
	cand := lxsource.SearchResult{
		Name:     "天空の城 (2009 Studio) - Sky City (2009 Studio)",
		Singer:   "Li Zhi",
		Interval: "04:16",
	}
	sc, _ := scoreLXCandidateV2(cand, "天空之城", "李志", "", 256, false)
	if sc < 0.85 {
		t.Fatalf("expected high scoreLXCandidateV2 for Sky City / Li Zhi, got %.3f", sc)
	}
	// Live/跨年 intent mismatch should score lower than studio
	liveCand := lxsource.SearchResult{
		Name:     "天空之城 (2017跨年版)",
		Singer:   "李志",
		Interval: "04:16",
	}
	scLive, _ := scoreLXCandidateV2(liveCand, "天空之城", "李志", "", 256, false)
	if scLive >= sc {
		t.Fatalf("expected studio match (%.3f) to beat unintended 跨年版 live match (%.3f)", sc, scLive)
	}
}

func TestMultiPartTracksKangxiAndCorruptDurationGuard(t *testing.T) {
	// 第一支 / 第二支 must NOT be stripped so multi-part tracks remain distinct!
	pt1 := splitTitleAndIntent("泣顏回(第一支)")
	pt2 := splitTitleAndIntent("泣顏回(第二支)")
	if pt1.CoreTitle != "泣顏回(第一支)" || pt2.CoreTitle != "泣顏回(第二支)" {
		t.Fatalf("expected 第一支/第二支 preserved, got %q and %q", pt1.CoreTitle, pt2.CoreTitle)
	}
	if foldMatchText(pt1.CoreTitle) == foldMatchText(pt2.CoreTitle) {
		t.Fatalf("expected 泣顏回(第一支) and 泣顏回(第二支) to stay distinct after folding")
	}

	// Kangxi 故鄕 folds to 故乡
	if got := foldMatchText("故鄕"); got != "故乡" {
		t.Fatalf("foldMatchText('故鄕') = %q, want '故乡'", got)
	}

	// Corrupt short wantDuration (< 15s, e.g. from broken WebDAV OGG) must NOT reject a valid 240s candidate
	cand := lxsource.SearchResult{
		Name:     "故乡",
		Singer:   "许巍",
		Interval: "04:00", // 240s
	}
	sc, _ := scoreLXCandidateV2(cand, "故鄕", "許巍", "", 8, false)
	if sc < 0.85 {
		t.Fatalf("expected corrupt 8s wantDuration to be ignored and candidate accepted, got %.3f", sc)
	}
}
