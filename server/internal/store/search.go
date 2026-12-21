package store

import (
	"strconv"
	"strings"
	"unicode"

	"openmusic/server/internal/model"
)

// foldRune normalizes common Latin diacritics, fullwidth ASCII, and punctuation
// without pulling in external Unicode normalization dependencies.
func foldRune(r rune) rune {
	// Fullwidth ASCII variants (！..～) -> halfwidth
	if r >= 0xFF01 && r <= 0xFF5E {
		r = r - 0xFEE0
	}
	// Ideographic space -> ASCII space
	if r == 0x3000 {
		return ' '
	}
	r = foldTraditionalChinese(r)
	r = unicode.ToLower(r)
	switch r {
	case 'á', 'à', 'â', 'ä', 'ã', 'å', 'ā', 'ă', 'ą':
		return 'a'
	case 'ç', 'ć', 'ĉ', 'ċ', 'č':
		return 'c'
	case 'ď', 'đ':
		return 'd'
	case 'é', 'è', 'ê', 'ë', 'ē', 'ĕ', 'ė', 'ę', 'ě':
		return 'e'
	case 'ĝ', 'ğ', 'ġ', 'ģ':
		return 'g'
	case 'ĥ', 'ħ':
		return 'h'
	case 'í', 'ì', 'î', 'ï', 'ĩ', 'ī', 'ĭ', 'į', 'ı':
		return 'i'
	case 'ĵ':
		return 'j'
	case 'ķ':
		return 'k'
	case 'ĺ', 'ļ', 'ľ', 'ŀ', 'ł':
		return 'l'
	case 'ñ', 'ń', 'ņ', 'ň':
		return 'n'
	case 'ó', 'ò', 'ô', 'ö', 'õ', 'ø', 'ō', 'ŏ', 'ő':
		return 'o'
	case 'ŕ', 'ŗ', 'ř':
		return 'r'
	case 'ś', 'ŝ', 'ş', 'š':
		return 's'
	case 'ţ', 'ť', 'ŧ':
		return 't'
	case 'ú', 'ù', 'û', 'ü', 'ũ', 'ū', 'ŭ', 'ů', 'ű', 'ų':
		return 'u'
	case 'ŵ':
		return 'w'
	case 'ý', 'ÿ', 'ŷ':
		return 'y'
	case 'ź', 'ż', 'ž':
		return 'z'
	}
	return r
}

// NormalizeSearchText folds case, fullwidth characters, common diacritics, and
// collapses punctuation/separators into single spaces while keeping CJK/letters/digits.
func NormalizeSearchText(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := true
	for _, r := range s {
		r = foldRune(r)
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
			lastSpace = false
		} else if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

// TokenizeQuery splits a user query into normalized non-empty tokens.
func TokenizeQuery(q string) []string {
	norm := NormalizeSearchText(q)
	if norm == "" {
		return nil
	}
	return strings.Fields(norm)
}

// MatchesAllTokens returns true if every token in tokens appears in at least
// one of the provided fields (after normalization).
func MatchesAllTokens(tokens []string, fields ...string) bool {
	if len(tokens) == 0 {
		return true
	}
	normFields := make([]string, len(fields))
	for i, f := range fields {
		normFields[i] = NormalizeSearchText(f)
	}
	for _, tok := range tokens {
		matched := false
		for _, nf := range normFields {
			if nf != "" && strings.Contains(nf, tok) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// TrackMatchesTokens checks whether a track matches all query tokens across
// title, artist, album, genre, and year.
func TrackMatchesTokens(tr model.Track, tokens []string) bool {
	if len(tokens) == 0 {
		return true
	}
	yearStr := ""
	if tr.Year > 0 {
		yearStr = strconv.Itoa(tr.Year)
	}
	return MatchesAllTokens(tokens, tr.Title, tr.Artist, tr.Album, tr.Genre, yearStr)
}

// ScoreEntity computes a relevance score for a primary name (e.g. track title,
// artist name, album name, playlist name) plus optional secondary fields.
func ScoreEntity(normQuery string, tokens []string, primary string, secondary ...string) float64 {
	if normQuery == "" || len(tokens) == 0 {
		return 0
	}
	np := NormalizeSearchText(primary)
	score := 0.0

	if np != "" {
		switch {
		case np == normQuery:
			score += 120
		case strings.HasPrefix(np, normQuery):
			score += 75
		case strings.Contains(np, normQuery):
			score += 48
		}
		// Token-level primary matches
		for _, tok := range tokens {
			if np == tok {
				score += 24
			} else if strings.HasPrefix(np, tok) || strings.Contains(np, " "+tok) {
				score += 16
			} else if strings.Contains(np, tok) {
				score += 10
			}
		}
	}

	// Secondary fields (artist/album/genre/description)
	for idx, sec := range secondary {
		ns := NormalizeSearchText(sec)
		if ns == "" {
			continue
		}
		weight := 1.0
		if idx > 0 {
			weight = 0.7
		}
		if ns == normQuery {
			score += 40 * weight
		} else if strings.HasPrefix(ns, normQuery) {
			score += 24 * weight
		} else if strings.Contains(ns, normQuery) {
			score += 16 * weight
		}
		for _, tok := range tokens {
			if strings.HasPrefix(ns, tok) || strings.Contains(ns, " "+tok) {
				score += 8 * weight
			} else if strings.Contains(ns, tok) {
				score += 5 * weight
			}
		}
	}

	return score
}

// IsLosslessTrack reports whether the track's format suffix is a lossless codec.
func IsLosslessTrack(tr model.Track) bool {
	switch strings.ToLower(strings.TrimPrefix(strings.TrimSpace(tr.Suffix), ".")) {
	case "flac", "alac", "wav", "aiff", "aif", "ape", "wv", "dsf", "dff":
		return true
	default:
		return false
	}
}

// LevenshteinDistance computes the rune-level edit distance between two strings.
func LevenshteinDistance(a, b string) int {
	ar, br := []rune(a), []rune(b)
	if len(ar) == 0 {
		return len(br)
	}
	if len(br) == 0 {
		return len(ar)
	}
	if len(ar) > len(br) {
		ar, br = br, ar
	}
	prev := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		lt := prev[0]
		prev[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := prev[j-1] + 1
			sub := lt + cost
			best := del
			if ins < best {
				best = ins
			}
			if sub < best {
				best = sub
			}
			lt = prev[j]
			prev[j] = best
		}
	}
	return prev[len(br)]
}

// FuzzySuggestion returns the closest candidate label for a typo query, or ""
// if no candidate is sufficiently close.
func FuzzySuggestion(query string, candidates []string) string {
	nq := NormalizeSearchText(query)
	qRunes := []rune(nq)
	if len(qRunes) < 2 {
		return ""
	}
	maxDist := 2
	if len(qRunes) <= 3 {
		maxDist = 1
	}
	bestName := ""
	bestRatio := 0.0
	seen := make(map[string]bool, len(candidates))
	for _, cand := range candidates {
		nc := NormalizeSearchText(cand)
		if nc == "" || nc == nq || seen[nc] {
			continue
		}
		seen[nc] = true
		cRunes := []rune(nc)
		diff := len(qRunes) - len(cRunes)
		if diff < 0 {
			diff = -diff
		}
		if diff > maxDist+2 {
			continue
		}
		dist := LevenshteinDistance(nq, nc)
		if dist > maxDist {
			continue
		}
		maxLen := len(qRunes)
		if len(cRunes) > maxLen {
			maxLen = len(cRunes)
		}
		ratio := 1.0 - float64(dist)/float64(maxLen)
		if ratio >= 0.6 && ratio > bestRatio {
			bestRatio = ratio
			bestName = cand
		}
	}
	return bestName
}
