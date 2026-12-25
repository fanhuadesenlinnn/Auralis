package metadata

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"openmusic/server/internal/scanner"
)

// Match represents a candidate metadata record retrieved from an online catalog.
type Match struct {
	Title       string  `json:"title"`
	Artist      string  `json:"artist"`
	Album       string  `json:"album"`
	AlbumArtist string  `json:"albumArtist,omitempty"`
	Genre       string  `json:"genre,omitempty"`
	Year        int     `json:"year,omitempty"`
	TrackNumber int     `json:"trackNumber,omitempty"`
	DiscNumber  int     `json:"discNumber,omitempty"`
	CoverURL    string  `json:"coverUrl,omitempty"`
	Confidence  float64 `json:"confidence"`
	Source      string  `json:"source"`
}

// Enricher looks up missing track metadata using the public iTunes Search API.
type Enricher struct {
	BaseURL    string
	HTTPClient *http.Client
	Countries  []string
}

// NewEnricher creates a default iTunes-backed metadata enricher.
func NewEnricher() *Enricher {
	return &Enricher{
		BaseURL: "https://itunes.apple.com",
		HTTPClient: &http.Client{
			Timeout: 8 * time.Second,
		},
		Countries: []string{"cn", "us"},
	}
}

type itunesResponse struct {
	ResultCount int            `json:"resultCount"`
	Results     []itunesResult `json:"results"`
}

type itunesResult struct {
	TrackName        string `json:"trackName"`
	ArtistName       string `json:"artistName"`
	CollectionName   string `json:"collectionName"`
	CollectionArtist string `json:"collectionArtistName"`
	PrimaryGenreName string `json:"primaryGenreName"`
	ReleaseDate      string `json:"releaseDate"`
	TrackNumber      int    `json:"trackNumber"`
	DiscNumber       int    `json:"discNumber"`
	ArtworkURL100    string `json:"artworkUrl100"`
	WrapperType      string `json:"wrapperType"`
	Kind             string `json:"kind"`
}

// Lookup searches iTunes for candidate metadata matching title and artist.
func (e *Enricher) Lookup(ctx context.Context, title, artist string) ([]Match, error) {
	title = strings.TrimSpace(title)
	artist = strings.TrimSpace(artist)
	if strings.EqualFold(artist, "unknown artist") {
		artist = ""
	}
	if title == "" {
		return nil, nil
	}
	query := title
	if artist != "" {
		query = title + " " + artist
	}

	countries := e.Countries
	if len(countries) == 0 {
		countries = []string{"cn", "us"}
	}

	seen := make(map[string]Match)
	var lastErr error
	for i, country := range countries {
		results, err := e.queryITunes(ctx, query, country)
		if err != nil {
			lastErr = err
			continue
		}
		for _, r := range results {
			m, ok := scoreResult(r, title, artist)
			if !ok {
				continue
			}
			key := strings.ToLower(m.Album + "|" + m.Title + "|" + m.Artist)
			if prev, exists := seen[key]; !exists || m.Confidence > prev.Confidence {
				seen[key] = m
			}
		}
		// If the primary store already produced a high-confidence match with an album, stop early.
		if i == 0 {
			for _, m := range seen {
				if m.Confidence >= 0.80 && m.Album != "" {
					return sortedMatches(seen, 5), nil
				}
			}
		}
	}
	if len(seen) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return sortedMatches(seen, 5), nil
}

func sortedMatches(seen map[string]Match, limit int) []Match {
	out := make([]Match, 0, len(seen))
	for _, m := range seen {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Confidence != out[j].Confidence {
			return out[i].Confidence > out[j].Confidence
		}
		if (out[i].Album != "") != (out[j].Album != "") {
			return out[i].Album != ""
		}
		return out[i].Year > out[j].Year
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (e *Enricher) queryITunes(ctx context.Context, term, country string) ([]itunesResult, error) {
	base := strings.TrimRight(e.BaseURL, "/")
	if base == "" {
		base = "https://itunes.apple.com"
	}
	q := url.Values{}
	q.Set("term", term)
	q.Set("media", "music")
	q.Set("entity", "song")
	q.Set("limit", "6")
	if country != "" {
		q.Set("country", country)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/search?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Auralis/1.0 (+https://github.com/fanhuadesenlinnn/Auralis)")
	client := e.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("itunes search returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var parsed itunesResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	return parsed.Results, nil
}

func scoreResult(r itunesResult, wantTitle, wantArtist string) (Match, bool) {
	if r.TrackName == "" {
		return Match{}, false
	}
	tSim := textSimilarity(wantTitle, r.TrackName)
	if tSim < 0.45 {
		return Match{}, false
	}

	var score float64
	if wantArtist != "" {
		aSim := textSimilarity(wantArtist, r.ArtistName)
		score = tSim*0.60 + aSim*0.40
		if aSim < 0.25 {
			score -= 0.22
		}
	} else {
		score = tSim * 0.85
	}

	album := cleanITunesAlbum(r.CollectionName)
	if album != "" {
		score += 0.04
	}
	score = math.Max(0, math.Min(1, math.Round(score*100)/100))
	if score < 0.48 {
		return Match{}, false
	}

	year := 0
	if len(r.ReleaseDate) >= 4 {
		if y, err := strconv.Atoi(r.ReleaseDate[:4]); err == nil && y >= 1900 && y <= 2100 {
			year = y
		}
	}
	cover := strings.TrimSpace(r.ArtworkURL100)
	if cover != "" {
		cover = strings.Replace(cover, "100x100bb", "600x600bb", 1)
	}
	albumArtist := strings.TrimSpace(r.CollectionArtist)
	if strings.EqualFold(albumArtist, strings.TrimSpace(r.ArtistName)) {
		albumArtist = ""
	}
	return Match{
		Title:       strings.TrimSpace(r.TrackName),
		Artist:      strings.TrimSpace(r.ArtistName),
		Album:       album,
		AlbumArtist: albumArtist,
		Genre:       scanner.NormalizeGenre(r.PrimaryGenreName),
		Year:        year,
		TrackNumber: r.TrackNumber,
		DiscNumber:  r.DiscNumber,
		CoverURL:    cover,
		Confidence:  score,
		Source:      "itunes",
	}, true
}

var singleSuffixRe = regexp.MustCompile(`(?i)\s*-\s*(?:single|ep)\s*$`)

func cleanITunesAlbum(s string) string {
	s = strings.TrimSpace(s)
	s = singleSuffixRe.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

var parenFeatRe = regexp.MustCompile(`(?i)[\(\[（【][^)\]）】]*(?:feat\.?|ft\.?|remix|live|version|ver\.?|edit|remaster|bonus|deluxe|伴奏|纯音乐)[^)\]）】]*[\)\]）】]`)

func normalizeForMatch(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = parenFeatRe.ReplaceAllString(s, " ")
	var b strings.Builder
	prevSpace := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
			prevSpace = false
		} else if !prevSpace {
			b.WriteByte(' ')
			prevSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func textSimilarity(a, b string) float64 {
	na := normalizeForMatch(a)
	nb := normalizeForMatch(b)
	if na == "" || nb == "" {
		return 0
	}
	if na == nb {
		return 1.0
	}
	if strings.Contains(na, nb) || strings.Contains(nb, na) {
		ra := len([]rune(na))
		rb := len([]rune(nb))
		shorter, longer := ra, rb
		if shorter > longer {
			shorter, longer = longer, shorter
		}
		if longer > 0 {
			return 0.72 + 0.25*float64(shorter)/float64(longer)
		}
	}
	ta := tokenSet(na)
	tb := tokenSet(nb)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	inter := 0
	for k := range ta {
		if _, ok := tb[k]; ok {
			inter++
		}
	}
	union := len(ta) + len(tb) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func tokenSet(s string) map[string]struct{} {
	out := make(map[string]struct{})
	for _, part := range strings.Fields(s) {
		hasCJK := false
		for _, r := range part {
			if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
				hasCJK = true
				break
			}
		}
		if hasCJK {
			for _, r := range part {
				out[string(r)] = struct{}{}
			}
		} else {
			out[part] = struct{}{}
		}
	}
	return out
}
