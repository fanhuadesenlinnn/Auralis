package api

import (
	"math"
	"regexp"
	"strings"
	"unicode"

	"openmusic/server/internal/lxsource"
	"openmusic/server/internal/store"
)

type parsedTitle struct {
	Raw              string
	CoreTitle        string
	WantLive         bool
	WantDJ           bool
	WantRemix        bool
	WantAcoustic     bool
	WantInstrumental bool
	WantCover        bool
	WantRock         bool
}

var (
	reParenDecorative = regexp.MustCompile(`(?i)[\(（\[【][^\)）\]】]*(?:《[^》]+》|插曲|主题曲|主題曲|片尾曲|片头曲|片頭曲|宣传曲|宣傳曲|推广曲|推廣曲|原声|原聲|ost|soundtrack|from\s+["“]|motion\s+picture|remaster|mono|stereo|explicit|deluxe|bonus|single\s+version|album\s+version|radio\s+edit|feat\.?|ft\.?|with\s+|电影|電影|电视剧|電視劇|戏剧|戲劇|动画|動畫|动漫|動漫|网剧|網劇|综艺|綜藝|游戏|遊戲|第一支|第二支)[^\)）\]】]*[\)）\]】]`)
	reDashDecorative  = regexp.MustCompile(`(?i)\s+[-—–]\s+(?:(?:电影|電影|电视剧|電視劇|戏剧|戲劇|动画|動畫|网剧|網劇)?《[^》]+》.*|from\s+["“].*|remaster.*|original\s+motion\s+picture.*|soundtrack.*|ost\b.*|mono\b.*|stereo\b.*|single\s+version.*|album\s+version.*|radio\s+edit.*)$`)
	reFeatSuffix      = regexp.MustCompile(`(?i)\s+[\(\[]?(?:feat\.?|ft\.?|featuring)\s+[^\)\]]+[\)\]]?$`)
	reVersionParen    = regexp.MustCompile(`(?i)[\(（\[【]\s*(?:live[^\)）\]】]*|现场[^\)）\]】]*|現場[^\)）\]】]*|摇滚版|搖滾版|dj[^\)）\]】]*|remix[^\)）\]】]*|acoustic[^\)）\]】]*|unplugged[^\)）\]】]*|伴奏|纯音乐|純音樂|instrumental)\s*[\)）\]】]`)
	reVersionDash     = regexp.MustCompile(`(?i)\s+[-—–]\s+(?:live.*|现场.*|現場.*|dj.*|remix.*|acoustic.*|unplugged.*|摇滚版.*|搖滾版.*|伴奏.*|纯音乐.*|純音樂.*|instrumental.*)$`)
	reArtistParenDual = regexp.MustCompile(`^(.+?)\s*[\(（]([^\)）]+)[\)）]\s*$`)
	reGroupSuffix     = regexp.MustCompile(`(?i)(?:乐队|樂隊|组合|組合|合唱团|合唱團|乐团|樂團|band|trio|quartet|orchestra)$`)
)

func splitTitleAndIntent(raw string) parsedTitle {
	raw = strings.TrimSpace(raw)
	norm := store.NormalizeSearchText(raw)
	pt := parsedTitle{
		Raw:              raw,
		WantLive:         containsWordOrCJK(norm, "live") || strings.Contains(norm, "现场"),
		WantDJ:           containsWordOrCJK(norm, "dj") || strings.Contains(norm, "dj版"),
		WantRemix:        containsWordOrCJK(norm, "remix"),
		WantAcoustic:     containsWordOrCJK(norm, "acoustic") || containsWordOrCJK(norm, "unplugged") || strings.Contains(norm, "木吉他"),
		WantInstrumental: strings.Contains(norm, "伴奏") || strings.Contains(norm, "纯音乐") || containsWordOrCJK(norm, "instrumental") || containsWordOrCJK(norm, "karaoke"),
		WantCover:        strings.Contains(norm, "翻唱") || containsWordOrCJK(norm, "cover"),
		WantRock:         strings.Contains(norm, "摇滚版"),
	}

	core := raw
	for i := 0; i < 3; i++ {
		next := reParenDecorative.ReplaceAllString(core, " ")
		next = reDashDecorative.ReplaceAllString(next, " ")
		next = reFeatSuffix.ReplaceAllString(next, " ")
		next = reVersionParen.ReplaceAllString(next, " ")
		next = reVersionDash.ReplaceAllString(next, " ")
		next = strings.TrimSpace(next)
		if next == core || next == "" {
			break
		}
		core = next
	}
	core = strings.TrimRight(strings.TrimSpace(core), "-—–:： ")
	if core == "" {
		core = raw
	}
	pt.CoreTitle = core
	return pt
}

func containsWordOrCJK(norm, token string) bool {
	if norm == "" || token == "" {
		return false
	}
	if hasCJKChars(token) {
		return strings.Contains(norm, token)
	}
	for _, f := range strings.Fields(norm) {
		if f == token {
			return true
		}
	}
	return false
}

func hasCJKChars(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			return true
		}
	}
	return false
}

func isMostlyLatin(s string) bool {
	latin, cjk := 0, 0
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			cjk++
		} else if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			latin++
		}
	}
	return latin >= 2 && cjk == 0
}

// hanToPinyinTokens converts CJK characters in a normalized string into ASCII pinyin tokens.
func hanToPinyinTokens(s string) []string {
	norm := store.NormalizeSearchText(s)
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range norm {
		if py, ok := hanToPinyin[r]; ok {
			flush()
			out = append(out, py)
		} else if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

// pinyinArtistSim compares a Latin/Pinyin artist name with a CJK artist name
// (e.g. "Zhao Lei" <-> "赵雷", "Yitai Wang" <-> "王以太") order-insensitively.
func pinyinArtistSim(a, b string) float64 {
	aLatin, bLatin := isMostlyLatin(a), isMostlyLatin(b)
	aCJK, bCJK := hasCJKChars(a), hasCJKChars(b)
	if !((aLatin && bCJK) || (bLatin && aCJK)) {
		return 0
	}
	ta := hanToPinyinTokens(a)
	tb := hanToPinyinTokens(b)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	// Check exact concatenated match (normal or reversed surname/given-name order)
	ja := strings.Join(ta, "")
	jb := strings.Join(tb, "")
	if ja == jb {
		return 0.96
	}
	if len(ta) >= 2 && len(tb) >= 2 {
		// Given-first vs Surname-first: "yitai wang" vs "wang yi tai"
		revA := strings.Join(ta[1:], "") + ta[0]
		revB := strings.Join(tb[1:], "") + tb[0]
		if revA == jb || ja == revB {
			return 0.94
		}
		lastFirstA := ta[len(ta)-1] + strings.Join(ta[:len(ta)-1], "")
		lastFirstB := tb[len(tb)-1] + strings.Join(tb[:len(tb)-1], "")
		if lastFirstA == jb || ja == lastFirstB {
			return 0.94
		}
	}
	// Token multiset overlap
	setA := make(map[string]bool, len(ta))
	for _, x := range ta {
		setA[x] = true
	}
	inter := 0
	for _, x := range tb {
		if setA[x] {
			inter++
		}
	}
	union := len(setA) + len(tb) - inter
	if union <= 0 {
		return 0
	}
	// Also compare joined substrings for compound pinyin like "yitai" vs ["yi","tai"]
	if inter == 0 && (strings.Contains(ja, jb) || strings.Contains(jb, ja)) {
		shorter, longer := len(ja), len(jb)
		if shorter > longer {
			shorter, longer = longer, shorter
		}
		if longer > 0 && float64(shorter)/float64(longer) >= 0.75 {
			return 0.85
		}
	}
	return float64(inter) / float64(union)
}

// splitArtistsSmart splits multi-artist fields and extracts parenthetical dual names
// (e.g. "简约情人（Simple Lover)" -> ["简约情人", "Simple Lover"]) while preserving
// each artist's original identity.
func splitArtistsSmart(raw string) []string {
	parts := splitArtists(raw)
	out := make([]string, 0, len(parts)*2)
	seen := make(map[string]bool)
	add := func(s string) {
		s = strings.TrimSpace(s)
		k := store.NormalizeSearchText(s)
		if k != "" && !seen[k] {
			seen[k] = true
			out = append(out, s)
		}
	}
	// Check dual-name extraction on raw string before splitArtists normalizes parentheses away
	if m := reArtistParenDual.FindStringSubmatch(strings.TrimSpace(raw)); len(m) == 3 {
		add(m[1])
		add(m[2])
	}
	for _, p := range parts {
		add(p)
		if m := reArtistParenDual.FindStringSubmatch(p); len(m) == 3 {
			add(m[1])
			add(m[2])
		}
	}
	return out
}

// artistPairSim computes similarity between two single artist names without mutating
// original names, supporting exact, pinyin, and soft group-suffix matching (e.g. 唐朝 <-> 唐朝乐队).
func artistPairSim(a, b string) float64 {
	na := store.NormalizeSearchText(a)
	nb := store.NormalizeSearchText(b)
	if na == "" || nb == "" {
		return 0
	}
	if na == nb {
		return 1.0
	}
	if py := pinyinArtistSim(a, b); py > 0 {
		return py
	}
	// Soft match when one artist name equals the other plus a generic group suffix
	// (e.g. "唐朝" vs "唐朝乐队"), without stripping/mutating the stored artist name.
	sa := strings.TrimSpace(reGroupSuffix.ReplaceAllString(na, ""))
	sb := strings.TrimSpace(reGroupSuffix.ReplaceAllString(nb, ""))
	if sa != "" && sb != "" && sa == sb && len([]rune(sa)) >= 2 {
		return 0.90
	}
	return lxArtistPartSim(na, nb)
}

func artistListSimV2(wantArtist, candArtist string) float64 {
	wantList := splitArtistsSmart(wantArtist)
	candList := splitArtistsSmart(candArtist)
	if len(wantList) == 0 || len(candList) == 0 {
		return 0
	}
	best := 0.0
	for _, wa := range wantList {
		for _, ca := range candList {
			if sim := artistPairSim(wa, ca); sim > best {
				best = sim
			}
		}
	}
	return best
}

// scoreLXCandidateV2 evaluates a search candidate across 5 dimensions:
// 1) Core title similarity (T->S folded, OST/remaster decorations stripped)
// 2) Artist similarity (multi-artist, dual-name, pinyin, soft band suffix)
// 3) Album similarity bonus
// 4) Duration precision curve
// 5) Version intent alignment (Live/DJ/Remix/Cover/Instrumental)
//
// When allowCrossLangAnchor is true (used in Round 2 when wantArtist is Latin and
// wantTitle is CJK), a candidate with exact CoreTitle + strong Album/Duration anchor
// can pass and returns its CJK artist name for dynamic alias learning.
func scoreLXCandidateV2(cand lxsource.SearchResult, wantTitle, wantArtist, wantAlbum string, wantDuration int, allowCrossLangAnchor bool) (float64, string) {
	wpt := splitTitleAndIntent(wantTitle)
	cpt := splitTitleAndIntent(cand.Name)

	// Compare both full title and core title; take the better signal
	coreSim := lxTextSim(wpt.CoreTitle, cpt.CoreTitle)
	rawSim := lxTextSim(wantTitle, cand.Name)
	tSim := coreSim
	if rawSim > tSim {
		tSim = rawSim
	}
	if tSim < 0.55 {
		return 0, ""
	}

	// Hard version-intent guardrails: reject unwanted variants unless explicitly requested
	if cpt.WantInstrumental && !wpt.WantInstrumental {
		return 0, ""
	}
	if cpt.WantCover && !wpt.WantCover {
		return 0, ""
	}
	if cpt.WantDJ && !wpt.WantDJ {
		return 0, ""
	}
	if cpt.WantRemix && !wpt.WantRemix {
		return 0, ""
	}

	// Duration guardrail
	cd := parseLXIntervalSec(cand.Interval)
	durBonus := 0.0
	if wantDuration > 0 && cd > 0 {
		diff := cd - wantDuration
		if diff < 0 {
			diff = -diff
		}
		if diff > 60 {
			return 0, ""
		}
		if diff <= 4 {
			durBonus = 0.08
		} else if diff <= 10 {
			durBonus = 0.03
		} else if diff > 25 {
			durBonus = -0.25
		}
	}

	// Album similarity bonus (helps distinguish original studio vs cover/compilation)
	albumBonus := 0.0
	albumSim := 0.0
	wantAlbumClean := strings.TrimSpace(wantAlbum)
	candAlbumClean := strings.TrimSpace(cand.AlbumName)
	if wantAlbumClean != "" && candAlbumClean != "" {
		albumSim = lxTextSim(wantAlbumClean, candAlbumClean)
		if albumSim >= 0.70 {
			albumBonus = 0.08
		} else if albumSim >= 0.45 {
			albumBonus = 0.04
		}
	}

	wantArtistClean := strings.TrimSpace(wantArtist)
	hasWantArtist := wantArtistClean != "" && !strings.EqualFold(wantArtistClean, "unknown artist")
	score := 0.0
	learnedArtist := ""

	if hasWantArtist {
		aSim := artistListSimV2(wantArtistClean, cand.Singer)
		if aSim < 0.45 {
			// Cross-language dynamic anchor check:
			// e.g. want="山丘 - Jonathan Lee" (405s), cand="山丘 - 李宗盛" (405s).
			if allowCrossLangAnchor && isMostlyLatin(wantArtistClean) && hasCJKChars(cand.Singer) && coreSim >= 0.92 {
				durExact := wantDuration > 0 && cd > 0 && math.Abs(float64(cd-wantDuration)) <= 4
				albumStrong := albumSim >= 0.65
				if (durExact && albumStrong) || (durExact && wantDuration >= 90 && !cpt.WantLive) || (albumStrong && (wantDuration == 0 || cd == 0 || math.Abs(float64(cd-wantDuration)) <= 10)) {
					score = coreSim*0.72 + 0.14 + durBonus + albumBonus
					if durExact && albumStrong {
						score += 0.06
					}
					learnedArtist = strings.TrimSpace(cand.Singer)
				} else {
					return 0, ""
				}
			} else {
				return 0, ""
			}
		} else {
			score = tSim*0.58 + aSim*0.36 + durBonus + albumBonus
		}
	} else {
		score = tSim*0.84 + durBonus + albumBonus
	}

	// Version intent alignment
	if cpt.WantLive != wpt.WantLive {
		if cpt.WantLive {
			score -= 0.14
		} else {
			score -= 0.08
		}
	} else if wpt.WantLive && cpt.WantLive {
		score += 0.04
	}
	if cpt.WantAcoustic && !wpt.WantAcoustic {
		score -= 0.18
	}

	// Extra unwanted variant keyword check (rings, sped up, slowed, etc.)
	lowerWant := store.NormalizeSearchText(wantTitle)
	lowerCand := store.NormalizeSearchText(cand.Name)
	for _, bad := range []string{"铃声", "高潮", "剪辑", "sped up", "slowed", "0 8x", "1 2x", "钢琴版", "吉他版", "口琴", "女声版", "男声版", "烟嗓", "戏腔", "bgm", "和声", "demo", "片段"} {
		if hasUnwantedVariant(cand.Name, lowerCand, bad) && !hasUnwantedVariant(wantTitle, lowerWant, bad) {
			score -= 0.35
		}
	}

	return math.Max(0, math.Min(1, score)), learnedArtist
}
