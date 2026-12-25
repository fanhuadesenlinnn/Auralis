package lyrics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
)

const defaultNegativeCacheTTL = 15 * time.Minute

// Scraper defines a pluggable online lyrics provider.
type Scraper interface {
	Fetch(ctx context.Context, tr model.Track) (rawLRC string, source string, err error)
}

// Candidate represents a searchable lyrics result for manual lyrics picking.
type Candidate struct {
	ID       int    `json:"id,omitempty"`
	Title    string `json:"title"`
	Artist   string `json:"artist"`
	Album    string `json:"album"`
	Duration int    `json:"duration"`
	Synced   bool   `json:"synced"`
	Preview  string `json:"preview"`
	Raw      string `json:"raw"`
	Source   string `json:"source"`
}

// LrcLibScraper queries the public LrcLib API (https://lrclib.net/api/get & /api/search).
type LrcLibScraper struct {
	BaseURL    string
	HTTPClient *http.Client
	negTTL     time.Duration
	negMu      sync.RWMutex
	negCache   map[string]time.Time
}

// NewLrcLibScraper constructs an LrcLibScraper with a bounded timeout and negative-hit TTL cache.
func NewLrcLibScraper(baseURL string) *LrcLibScraper {
	clean := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	clean = strings.TrimSuffix(clean, "/api/get")
	if clean == "" {
		clean = "https://lrclib.net"
	}
	return &LrcLibScraper{
		BaseURL: clean,
		HTTPClient: &http.Client{
			Timeout: 8 * time.Second,
		},
		negTTL:   defaultNegativeCacheTTL,
		negCache: make(map[string]time.Time),
	}
}

type lrcLibResponse struct {
	ID           int     `json:"id"`
	TrackName    string  `json:"trackName"`
	ArtistName   string  `json:"artistName"`
	AlbumName    string  `json:"albumName"`
	Duration     float64 `json:"duration"`
	Instrumental bool    `json:"instrumental"`
	SyncedLyrics string  `json:"syncedLyrics"`
	PlainLyrics  string  `json:"plainLyrics"`
}

func (l *LrcLibScraper) negativeKey(tr model.Track) string {
	return strings.ToLower(strings.TrimSpace(tr.Title)) + "|" +
		strings.ToLower(strings.TrimSpace(tr.Artist)) + "|" +
		strconv.Itoa(tr.Duration)
}

func (l *LrcLibScraper) isNegativeCached(key string) bool {
	l.negMu.RLock()
	exp, ok := l.negCache[key]
	l.negMu.RUnlock()
	if !ok {
		return false
	}
	if time.Now().Before(exp) {
		return true
	}
	l.negMu.Lock()
	if cur, exists := l.negCache[key]; exists && !time.Now().Before(cur) {
		delete(l.negCache, key)
	}
	l.negMu.Unlock()
	return false
}

func (l *LrcLibScraper) markNegative(key string) {
	ttl := l.negTTL
	if ttl <= 0 {
		ttl = defaultNegativeCacheTTL
	}
	now := time.Now()
	l.negMu.Lock()
	if l.negCache == nil {
		l.negCache = make(map[string]time.Time)
	}
	if len(l.negCache) > 1000 {
		for k, exp := range l.negCache {
			if !now.Before(exp) {
				delete(l.negCache, k)
			}
		}
	}
	l.negCache[key] = now.Add(ttl)
	l.negMu.Unlock()
}

func (l *LrcLibScraper) Fetch(ctx context.Context, tr model.Track) (string, string, error) {
	if strings.TrimSpace(tr.Title) == "" {
		return "", "", errors.New("track title is empty")
	}

	negKey := l.negativeKey(tr)
	if l.isNegativeCached(negKey) {
		return "", "", os.ErrNotExist
	}

	raw, err := l.fetchExact(ctx, tr)
	if err == nil && strings.TrimSpace(raw) != "" {
		return raw, "lrclib", nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", "", err
	}

	// Fallback to /api/search fuzzy matching when /api/get returns 404 or empty lyrics.
	raw, err = l.fetchFuzzy(ctx, tr)
	if err == nil && strings.TrimSpace(raw) != "" {
		return raw, "lrclib", nil
	}
	if errors.Is(err, os.ErrNotExist) {
		l.markNegative(negKey)
	}
	return "", "", err
}

func (l *LrcLibScraper) fetchExact(ctx context.Context, tr model.Track) (string, error) {
	q := url.Values{}
	q.Set("track_name", tr.Title)
	if tr.Artist != "" && tr.Artist != "Unknown Artist" {
		q.Set("artist_name", tr.Artist)
	}
	if tr.Album != "" && tr.Album != "Singles" {
		q.Set("album_name", tr.Album)
	}
	if tr.Duration > 0 {
		q.Set("duration", strconv.Itoa(tr.Duration))
	}

	endpoint := l.BaseURL + "/api/get?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Auralis/1.0")

	resp, err := l.HTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return "", os.ErrNotExist
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("lrclib status %d", resp.StatusCode)
	}

	var parsed lrcLibResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return "", err
	}
	if strings.TrimSpace(parsed.SyncedLyrics) != "" {
		return parsed.SyncedLyrics, nil
	}
	if strings.TrimSpace(parsed.PlainLyrics) != "" {
		return parsed.PlainLyrics, nil
	}
	return "", os.ErrNotExist
}

func (l *LrcLibScraper) searchRaw(ctx context.Context, title, artist string) ([]lrcLibResponse, error) {
	title = strings.TrimSpace(title)
	artist = strings.TrimSpace(artist)
	if title == "" && artist == "" {
		return nil, errors.New("search query is empty")
	}
	q := url.Values{}
	if title != "" && artist != "" && !strings.EqualFold(artist, "Unknown Artist") {
		q.Set("track_name", title)
		q.Set("artist_name", artist)
	} else if title != "" {
		q.Set("q", title)
	} else {
		q.Set("q", artist)
	}

	endpoint := l.BaseURL + "/api/search?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Auralis/1.0")

	resp, err := l.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, os.ErrNotExist
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("lrclib search status %d", resp.StatusCode)
	}

	var items []lrcLibResponse
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		return nil, err
	}
	return items, nil
}

func (l *LrcLibScraper) fetchFuzzy(ctx context.Context, tr model.Track) (string, error) {
	items, err := l.searchRaw(ctx, tr.Title, tr.Artist)
	if err != nil {
		return "", err
	}
	if len(items) == 0 && strings.TrimSpace(tr.Artist) != "" {
		// Retry with a broader combined query if strict track_name + artist_name returned nothing.
		items, err = l.searchRaw(ctx, strings.TrimSpace(tr.Title+" "+tr.Artist), "")
		if err != nil {
			return "", err
		}
	}

	var bestRaw string
	bestScore := -1.0
	for _, item := range items {
		raw := strings.TrimSpace(item.SyncedLyrics)
		synced := raw != ""
		if !synced {
			raw = strings.TrimSpace(item.PlainLyrics)
		}
		if raw == "" {
			continue
		}
		score := scoreCandidate(tr, item, synced)
		if score > bestScore {
			bestScore = score
			bestRaw = raw
		}
	}
	if bestRaw == "" || bestScore < 40 {
		return "", os.ErrNotExist
	}
	return bestRaw, nil
}

// SearchCandidates queries LrcLib /api/search and returns structured candidates for manual selection.
func (l *LrcLibScraper) SearchCandidates(ctx context.Context, title, artist string) ([]Candidate, error) {
	items, err := l.searchRaw(ctx, title, artist)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []Candidate{}, nil
		}
		return nil, err
	}
	out := make([]Candidate, 0, len(items))
	for _, item := range items {
		syncedRaw := strings.TrimSpace(item.SyncedLyrics)
		plainRaw := strings.TrimSpace(item.PlainLyrics)
		raw := syncedRaw
		synced := true
		if raw == "" {
			raw = plainRaw
			synced = false
		}
		if raw == "" {
			continue
		}
		out = append(out, Candidate{
			ID:       item.ID,
			Title:    strings.TrimSpace(item.TrackName),
			Artist:   strings.TrimSpace(item.ArtistName),
			Album:    strings.TrimSpace(item.AlbumName),
			Duration: int(math.Round(item.Duration)),
			Synced:   synced,
			Preview:  buildLyricPreview(raw),
			Raw:      raw,
			Source:   "lrclib",
		})
	}

	seed := model.Track{Title: strings.TrimSpace(title), Artist: strings.TrimSpace(artist)}
	sort.SliceStable(out, func(i, j int) bool {
		ri := lrcLibResponse{
			TrackName:  out[i].Title,
			ArtistName: out[i].Artist,
			Duration:   float64(out[i].Duration),
		}
		if out[i].Synced {
			ri.SyncedLyrics = out[i].Raw
		}
		rj := lrcLibResponse{
			TrackName:  out[j].Title,
			ArtistName: out[j].Artist,
			Duration:   float64(out[j].Duration),
		}
		if out[j].Synced {
			rj.SyncedLyrics = out[j].Raw
		}
		si := scoreCandidate(seed, ri, out[i].Synced)
		sj := scoreCandidate(seed, rj, out[j].Synced)
		return si > sj
	})

	if len(out) > 15 {
		out = out[:15]
	}
	return out, nil
}

var (
	bracketNoiseRe = regexp.MustCompile(`[\(\[（【][^)\]）】]*[\)\]）】]`)
	lrcTimeTagRe   = regexp.MustCompile(`\[\d{1,3}:\d{2}(?:[.:]\d{1,3})?\]`)
	lrcMetaLineRe  = regexp.MustCompile(`(?i)^\[(ti|ar|al|by|offset|re|ve):.*\]$`)
)

func normalizeForMatch(s string) string {
	s = store.TraditionalToSimplified(s)
	s = strings.ToLower(strings.TrimSpace(s))
	s = bracketNoiseRe.ReplaceAllString(s, " ")
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := true
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r >= 0x4e00 {
			b.WriteRune(r)
			lastSpace = false
		} else if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func isSimplifiedChineseLyrics(raw string) bool {
	if raw == "" {
		return false
	}
	hanCount := 0
	for _, r := range raw {
		if r >= 0x3040 && r <= 0x30FF {
			return false
		}
		if unicode.Is(unicode.Han, r) {
			hanCount++
		}
	}
	if hanCount < 4 {
		return false
	}
	return store.TraditionalToSimplified(raw) == raw
}

func tokenOverlapScore(a, b string) float64 {
	if a == "" || b == "" {
		return 0
	}
	if a == b {
		return 1.0
	}
	if strings.Contains(a, b) || strings.Contains(b, a) {
		minLen := float64(min(len(a), len(b)))
		maxLen := float64(max(len(a), len(b)))
		return 0.65 + 0.3*(minLen/maxLen)
	}
	tokA := strings.Fields(a)
	tokB := strings.Fields(b)
	if len(tokA) == 0 || len(tokB) == 0 {
		return 0
	}
	setB := make(map[string]struct{}, len(tokB))
	for _, t := range tokB {
		setB[t] = struct{}{}
	}
	common := 0
	for _, t := range tokA {
		if _, ok := setB[t]; ok {
			common++
		}
	}
	if common == 0 {
		return 0
	}
	return float64(2*common) / float64(len(tokA)+len(tokB))
}

func scoreCandidate(tr model.Track, item lrcLibResponse, synced bool) float64 {
	var score float64

	wantTitle := normalizeForMatch(tr.Title)
	gotTitle := normalizeForMatch(item.TrackName)
	titleSim := tokenOverlapScore(wantTitle, gotTitle)
	score += titleSim * 50

	wantArtist := normalizeForMatch(tr.Artist)
	gotArtist := normalizeForMatch(item.ArtistName)
	if wantArtist != "" && !strings.EqualFold(tr.Artist, "Unknown Artist") {
		artistSim := tokenOverlapScore(wantArtist, gotArtist)
		score += artistSim * 30
		if artistSim == 0 {
			score -= 15
		}
	} else {
		score += 10
	}

	if tr.Duration > 0 && item.Duration > 0 {
		diff := math.Abs(float64(tr.Duration) - item.Duration)
		switch {
		case diff <= 3:
			score += 20
		case diff <= 10:
			score += 12
		case diff <= 20:
			score += 4
		case diff > 35:
			score -= 25
		}
	}

	if synced {
		score += 10
		if isSimplifiedChineseLyrics(item.SyncedLyrics) {
			score += 8
		}
	}
	return score
}

// --- NetEase Cloud Music Public Lyrics Provider (lv=1 & tv=1 bilingual merge) ---

var netEaseAPIBase = "https://music.163.com"

const netEaseUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36"

type netEaseSearchResponse struct {
	Code   int `json:"code"`
	Result struct {
		Songs []struct {
			ID       int64  `json:"id"`
			Name     string `json:"name"`
			Duration int    `json:"duration"` // milliseconds
			Artists  []struct {
				Name string `json:"name"`
			} `json:"artists"`
			Album struct {
				Name string `json:"name"`
			} `json:"album"`
		} `json:"songs"`
	} `json:"result"`
}

type netEaseLyricResponse struct {
	Code int `json:"code"`
	Lrc  struct {
		Lyric string `json:"lyric"`
	} `json:"lrc"`
	Tlyric struct {
		Lyric string `json:"lyric"`
	} `json:"tlyric"`
}

// FetchNetEaseLyrics queries the NetEase public search & lyric API with lv=1&tv=1,
// merges synced tlyric translations onto matching [mm:ss.xx] timestamps for bilingual
// display, and returns "" (with nil error) if no sufficiently matching track or lyrics exist.
func FetchNetEaseLyrics(ctx context.Context, client *http.Client, title, artist, album string, duration int) (string, error) {
	title = strings.TrimSpace(title)
	artist = strings.TrimSpace(artist)
	album = strings.TrimSpace(album)
	if title == "" {
		return "", nil
	}
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}

	queryParts := []string{store.TraditionalToSimplified(title)}
	if artist != "" && !strings.EqualFold(artist, "Unknown Artist") {
		queryParts = append(queryParts, store.TraditionalToSimplified(artist))
	}
	query := strings.TrimSpace(strings.Join(queryParts, " "))

	base := strings.TrimRight(netEaseAPIBase, "/")
	q := url.Values{}
	q.Set("s", query)
	q.Set("type", "1")
	q.Set("offset", "0")
	q.Set("total", "true")
	q.Set("limit", "10")

	searchURL := base + "/api/search/get/web?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, searchURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", netEaseUA)
	req.Header.Set("Referer", "https://music.163.com/")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	_ = resp.Body.Close()
	if readErr != nil {
		return "", readErr
	}
	if resp.StatusCode == http.StatusNotFound {
		return "", nil
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("netease search HTTP %d", resp.StatusCode)
	}

	var parsed netEaseSearchResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", err
	}
	if len(parsed.Result.Songs) == 0 {
		return "", nil
	}

	wantTitle := normalizeForMatch(title)
	wantArtist := normalizeForMatch(artist)
	wantAlbum := normalizeForMatch(album)
	hasWantArtist := wantArtist != "" && !strings.EqualFold(artist, "Unknown Artist")

	var bestID int64
	bestScore := -1.0
	for _, song := range parsed.Result.Songs {
		if song.ID <= 0 {
			continue
		}
		gotTitle := normalizeForMatch(song.Name)
		titleSim := tokenOverlapScore(wantTitle, gotTitle)
		if titleSim < 0.55 {
			continue
		}
		songDurSec := song.Duration / 1000
		if duration > 0 && songDurSec > 0 {
			diff := math.Abs(float64(duration - songDurSec))
			if diff > 45 {
				continue
			}
		}

		score := titleSim * 50
		if hasWantArtist {
			artistNames := make([]string, 0, len(song.Artists))
			bestArtistSim := 0.0
			for _, a := range song.Artists {
				if n := strings.TrimSpace(a.Name); n != "" {
					artistNames = append(artistNames, n)
					if s := tokenOverlapScore(wantArtist, normalizeForMatch(n)); s > bestArtistSim {
						bestArtistSim = s
					}
				}
			}
			if joined := strings.Join(artistNames, " "); joined != "" {
				if s := tokenOverlapScore(wantArtist, normalizeForMatch(joined)); s > bestArtistSim {
					bestArtistSim = s
				}
			}
			if bestArtistSim < 0.30 {
				// Allow only if title & duration are near-exact
				durExact := duration > 0 && songDurSec > 0 && math.Abs(float64(duration-songDurSec)) <= 3
				if !(titleSim >= 0.95 && durExact) {
					continue
				}
			}
			score += bestArtistSim * 30
		} else {
			score += 10
		}

		if wantAlbum != "" && strings.TrimSpace(song.Album.Name) != "" {
			albumSim := tokenOverlapScore(wantAlbum, normalizeForMatch(song.Album.Name))
			score += albumSim * 8
		}
		if duration > 0 && songDurSec > 0 {
			diff := math.Abs(float64(duration - songDurSec))
			switch {
			case diff <= 3:
				score += 20
			case diff <= 10:
				score += 12
			case diff <= 20:
				score += 4
			}
		}
		if score > bestScore {
			bestScore = score
			bestID = song.ID
		}
	}
	if bestID <= 0 || bestScore < 45 {
		return "", nil
	}

	lyricURL := fmt.Sprintf("%s/api/song/lyric?id=%d&lv=1&tv=1", base, bestID)
	lreq, err := http.NewRequestWithContext(ctx, http.MethodGet, lyricURL, nil)
	if err != nil {
		return "", err
	}
	lreq.Header.Set("User-Agent", netEaseUA)
	lreq.Header.Set("Referer", "https://music.163.com/")
	lreq.Header.Set("Accept", "application/json")

	lresp, err := client.Do(lreq)
	if err != nil {
		return "", err
	}
	lbody, lReadErr := io.ReadAll(io.LimitReader(lresp.Body, 2*1024*1024))
	_ = lresp.Body.Close()
	if lReadErr != nil {
		return "", lReadErr
	}
	if lresp.StatusCode == http.StatusNotFound {
		return "", nil
	}
	if lresp.StatusCode >= 400 {
		return "", fmt.Errorf("netease lyric HTTP %d", lresp.StatusCode)
	}

	var lp netEaseLyricResponse
	if err := json.Unmarshal(lbody, &lp); err != nil {
		return "", err
	}
	mainLrc := strings.TrimSpace(lp.Lrc.Lyric)
	if mainLrc == "" {
		return "", nil
	}
	transLrc := strings.TrimSpace(lp.Tlyric.Lyric)
	if transLrc == "" {
		return mainLrc, nil
	}
	return mergeNetEaseBilingualLyrics(mainLrc, transLrc), nil
}

var lrcSingleTagRe = regexp.MustCompile(`\[(\d{1,3}):(\d{2})(?:[.:](\d{1,3}))?\]`)

func parseLRCTimestampMs(minStr, secStr, fracStr string) int64 {
	m, _ := strconv.ParseInt(minStr, 10, 64)
	s, _ := strconv.ParseInt(secStr, 10, 64)
	var ms int64
	if fracStr != "" {
		f := fracStr
		for len(f) < 3 {
			f += "0"
		}
		if len(f) > 3 {
			f = f[:3]
		}
		ms, _ = strconv.ParseInt(f, 10, 64)
	}
	return m*60*1000 + s*1000 + ms
}

type lrcTransEntry struct {
	ms   int64
	text string
}

func mergeNetEaseBilingualLyrics(mainLrc, transLrc string) string {
	normMain := strings.ReplaceAll(strings.ReplaceAll(mainLrc, "\r\n", "\n"), "\r", "\n")
	normTrans := strings.ReplaceAll(strings.ReplaceAll(transLrc, "\r\n", "\n"), "\r", "\n")

	var transEntries []lrcTransEntry
	transExact := make(map[int64]string)
	for _, rawLine := range strings.Split(normTrans, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || lrcMetaLineRe.MatchString(line) {
			continue
		}
		matches := lrcSingleTagRe.FindAllStringSubmatch(line, -1)
		if len(matches) == 0 {
			continue
		}
		text := strings.TrimSpace(lrcSingleTagRe.ReplaceAllString(line, ""))
		if text == "" {
			continue
		}
		for _, m := range matches {
			ms := parseLRCTimestampMs(m[1], m[2], m[3])
			transExact[ms] = text
			transEntries = append(transEntries, lrcTransEntry{ms: ms, text: text})
		}
	}
	if len(transEntries) == 0 {
		return mainLrc
	}

	lookupTrans := func(ms int64) (string, bool) {
		if t, ok := transExact[ms]; ok {
			return t, true
		}
		// Allow small rounding tolerance (+/- 25ms) between .xx and .xxx tags.
		bestDiff := int64(26)
		bestText := ""
		for _, e := range transEntries {
			diff := e.ms - ms
			if diff < 0 {
				diff = -diff
			}
			if diff < bestDiff {
				bestDiff = diff
				bestText = e.text
			}
		}
		if bestText != "" {
			return bestText, true
		}
		return "", false
	}

	mainLines := strings.Split(normMain, "\n")
	out := make([]string, 0, len(mainLines)*2)
	for _, rawLine := range mainLines {
		trimmed := strings.TrimSpace(rawLine)
		out = append(out, rawLine)
		if trimmed == "" || lrcMetaLineRe.MatchString(trimmed) {
			continue
		}
		matches := lrcSingleTagRe.FindAllStringSubmatch(trimmed, -1)
		if len(matches) == 0 {
			continue
		}
		mainText := strings.TrimSpace(lrcSingleTagRe.ReplaceAllString(trimmed, ""))
		if mainText == "" {
			continue
		}
		for _, m := range matches {
			ms := parseLRCTimestampMs(m[1], m[2], m[3])
			if trText, ok := lookupTrans(ms); ok && trText != mainText {
				out = append(out, m[0]+trText)
			}
		}
	}
	return strings.Join(out, "\n")
}

func buildLyricPreview(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	parts := make([]string, 0, 3)
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" || lrcMetaLineRe.MatchString(ln) {
			continue
		}
		clean := strings.TrimSpace(lrcTimeTagRe.ReplaceAllString(ln, ""))
		if clean == "" {
			continue
		}
		parts = append(parts, clean)
		if len(parts) >= 3 {
			break
		}
	}
	preview := strings.Join(parts, " / ")
	runes := []rune(preview)
	if len(runes) > 120 {
		return string(runes[:120]) + "…"
	}
	return preview
}

// CachePath returns the local lyrics cache file path inside dataDir.
func CachePath(dataDir, trackID string) string {
	safe := strings.NewReplacer("/", "_", "\\", "_", "\x00", "").Replace(strings.TrimSpace(trackID))
	safe = filepath.Base(safe)
	if safe == "" || safe == "." || safe == ".." {
		safe = "unknown"
	}
	return filepath.Join(dataDir, "lyrics_cache", safe+".lrc")
}

// ReadCached reads previously scraped lyrics from <dataDir>/lyrics_cache/<trackID>.lrc.
func ReadCached(dataDir, trackID string) (string, bool) {
	b, err := os.ReadFile(CachePath(dataDir, trackID))
	if err != nil || len(b) == 0 {
		return "", false
	}
	return string(b), true
}

// WriteCache persists scraped lyrics to <dataDir>/lyrics_cache/<trackID>.lrc,
// and also attempts to write a sidecar .lrc next to a local track if the directory is writable.
func WriteCache(dataDir string, tr model.Track, raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	cacheDir := filepath.Join(dataDir, "lyrics_cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(CachePath(dataDir, tr.ID), []byte(raw), 0o644); err != nil {
		return err
	}
	// Best-effort sidecar .lrc next to local audio (silently ignored on read-only mounts like /music:ro).
	if tr.SourceType == model.SourceLocal && tr.Location != "" {
		ext := filepath.Ext(tr.Location)
		sidecar := strings.TrimSuffix(tr.Location, ext) + ".lrc"
		if _, err := os.Stat(sidecar); errors.Is(err, os.ErrNotExist) {
			_ = os.WriteFile(sidecar, []byte(raw), 0o644)
		}
	}
	return nil
}

// SaveCustom persists user-selected or manually edited lyrics into <dataDir>/lyrics_cache/<trackID>.lrc.
// Passing empty/whitespace-only raw clears the cached custom lyrics file.
func SaveCustom(dataDir, trackID, raw string) error {
	if strings.TrimSpace(trackID) == "" {
		return errors.New("trackID is empty")
	}
	path := CachePath(dataDir, trackID)
	if strings.TrimSpace(raw) == "" {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(raw), 0o644)
}
