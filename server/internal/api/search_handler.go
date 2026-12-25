package api

import (
	"math"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"openmusic/server/internal/lyrics"
	"openmusic/server/internal/model"
	"openmusic/server/internal/scanner"
	"openmusic/server/internal/store"
)

// SearchTopResult represents the highest-scoring cross-entity match.
type SearchTopResult struct {
	Type     string          `json:"type"` // "artist" | "album" | "track" | "playlist"
	Score    float64         `json:"score"`
	Artist   *model.Artist   `json:"artist,omitempty"`
	Album    *model.Album    `json:"album,omitempty"`
	Track    *model.Track    `json:"track,omitempty"`
	Playlist *model.Playlist `json:"playlist,omitempty"`
}

// LyricSearchHit links a matching local lyric line back to its track.
type LyricSearchHit struct {
	Track   model.Track `json:"track"`
	Snippet string      `json:"snippet"`
}

// SearchFacetCount summarizes a genre or year facet in the library/result set.
type SearchFacetCount struct {
	Value    string   `json:"value"`
	Count    int      `json:"count"`
	CoverIDs []string `json:"coverIds,omitempty"`
	SubLabel string   `json:"subLabel,omitempty"`
}

// SearchFacets exposes quick filter pills and zero-state browse categories.
type SearchFacets struct {
	Genres        []SearchFacetCount `json:"genres"`
	Years         []SearchFacetCount `json:"years"`
	LosslessCount int                `json:"losslessCount"`
}

// UnifiedSearchResponse is returned by GET /api/search.
type UnifiedSearchResponse struct {
	Query        string           `json:"query"`
	TopResult    *SearchTopResult `json:"topResult,omitempty"`
	TopSongs     []model.Track    `json:"topSongs"`
	Tracks       []model.Track    `json:"tracks"`
	Albums       []model.Album    `json:"albums"`
	Artists      []model.Artist   `json:"artists"`
	Playlists    []model.Playlist `json:"playlists"`
	LyricMatches []LyricSearchHit `json:"lyricMatches"`
	Facets       SearchFacets     `json:"facets"`
	Suggestion   string           `json:"suggestion,omitempty"`
	Totals       map[string]int   `json:"totals"`
}

var lrcTimePrefixRe = regexp.MustCompile(`\[\d{1,2}:\d{2}(?:[.:]\d{1,3})?\]`)

func buildSearchFacets(src []model.Track) SearchFacets {
	type genreBucket struct {
		count      int
		coverCands []model.Track
	}
	gBuckets := make(map[string]*genreBucket)
	yCounts := make(map[int]int)
	losslessCount := 0
	for _, tr := range src {
		if store.IsLosslessTrack(tr) {
			losslessCount++
		}
		if g := scanner.NormalizeGenre(tr.Genre); g != "" {
			b, ok := gBuckets[g]
			if !ok {
				b = &genreBucket{}
				gBuckets[g] = b
			}
			b.count++
			if tr.HasCover {
				b.coverCands = append(b.coverCands, tr)
			}
		}
		if tr.Year > 1900 && tr.Year <= 2100 {
			yCounts[tr.Year]++
		}
	}
	genres := make([]SearchFacetCount, 0, len(gBuckets))
	for k, b := range gBuckets {
		var coverIDs []string
		if len(b.coverCands) > 0 {
			cands := b.coverCands
			sort.SliceStable(cands, func(i, j int) bool {
				if cands[i].Starred != cands[j].Starred {
					return cands[i].Starred
				}
				if cands[i].PlayCount != cands[j].PlayCount {
					return cands[i].PlayCount > cands[j].PlayCount
				}
				return cands[i].ID < cands[j].ID
			})
			seenAlbum := make(map[string]struct{}, 4)
			for _, tr := range cands {
				albKey := strings.TrimSpace(tr.AlbumID)
				if albKey == "" {
					albKey = tr.ID
				}
				if _, dup := seenAlbum[albKey]; dup {
					continue
				}
				seenAlbum[albKey] = struct{}{}
				coverIDs = append(coverIDs, tr.ID)
				if len(coverIDs) >= 4 {
					break
				}
			}
		}
		genres = append(genres, SearchFacetCount{
			Value:    k,
			Count:    b.count,
			CoverIDs: coverIDs,
			SubLabel: scanner.GenreSubLabel(k),
		})
	}
	sort.Slice(genres, func(i, j int) bool {
		if genres[i].Count != genres[j].Count {
			return genres[i].Count > genres[j].Count
		}
		return strings.ToLower(genres[i].Value) < strings.ToLower(genres[j].Value)
	})
	if len(genres) > 20 {
		genres = genres[:20]
	}
	years := make([]SearchFacetCount, 0, len(yCounts))
	for k, v := range yCounts {
		years = append(years, SearchFacetCount{Value: strconv.Itoa(k), Count: v})
	}
	sort.Slice(years, func(i, j int) bool { return years[i].Value > years[j].Value })
	if len(years) > 10 {
		years = years[:10]
	}
	return SearchFacets{Genres: genres, Years: years, LosslessCount: losslessCount}
}

func genreMatchesFilter(rawGenre, rawFilter, normFilter string) bool {
	if rawFilter == "" {
		return true
	}
	if normFilter != "" && strings.EqualFold(scanner.NormalizeGenre(rawGenre), normFilter) {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(rawGenre), rawFilter)
}

func (s *Server) handleSearchFacets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	user := s.currentUsername(r)
	allTracks := s.annotateStarred(user, s.Store.ListTracks(model.TrackQuery{}))
	playCountByID := make(map[string]int)
	for _, tr := range s.Store.ListFrequentTracks(user, 500) {
		playCountByID[tr.ID] = tr.PlayCount
	}
	for i := range allTracks {
		if c, ok := playCountByID[allTracks[i].ID]; ok {
			allTracks[i].PlayCount = c
		}
	}
	writeJSON(w, http.StatusOK, buildSearchFacets(allTracks))
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	rawQuery := strings.TrimSpace(q.Get("q"))
	genreFilter := strings.TrimSpace(q.Get("genre"))
	yearFilter, _ := strconv.Atoi(strings.TrimSpace(q.Get("year")))
	losslessOnly := q.Get("lossless") == "1" || strings.EqualFold(q.Get("lossless"), "true")
	includeLyrics := q.Get("lyrics") != "0" && !strings.EqualFold(q.Get("lyrics"), "false")
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 40
	}

	user := s.currentUsername(r)
	allTracks := s.annotateStarred(user, s.Store.ListTracks(model.TrackQuery{}))
	allPlaylists := s.Store.ListPlaylists()

	// Personalization signals: play frequency + recency + starred.
	playCountByID := make(map[string]int)
	lastPlayedByID := make(map[string]time.Time)
	for _, tr := range s.Store.ListFrequentTracks(user, 500) {
		playCountByID[tr.ID] = tr.PlayCount
		if tr.LastPlayedAt != nil {
			lastPlayedByID[tr.ID] = *tr.LastPlayedAt
		}
	}
	for i := range allTracks {
		if c, ok := playCountByID[allTracks[i].ID]; ok {
			allTracks[i].PlayCount = c
		}
		if lp, ok := lastPlayedByID[allTracks[i].ID]; ok {
			t := lp
			allTracks[i].LastPlayedAt = &t
		}
	}

	// Zero-query Browse mode (no query and no active facet filters).
	if rawQuery == "" && genreFilter == "" && yearFilter == 0 && !losslessOnly {
		trCount, alCount, arCount, _ := s.Store.Counts()
		writeJSON(w, http.StatusOK, UnifiedSearchResponse{
			Query:        "",
			TopSongs:     []model.Track{},
			Tracks:       []model.Track{},
			Albums:       []model.Album{},
			Artists:      []model.Artist{},
			Playlists:    []model.Playlist{},
			LyricMatches: []LyricSearchHit{},
			Facets:       buildSearchFacets(allTracks),
			Totals: map[string]int{
				"tracks":    trCount,
				"albums":    alCount,
				"artists":   arCount,
				"playlists": len(allPlaylists),
				"lyrics":    0,
			},
		})
		return
	}

	normGenreFilter := scanner.NormalizeGenre(genreFilter)
	normQuery := store.NormalizeSearchText(rawQuery)
	tokens := store.TokenizeQuery(rawQuery)

	personalBoost := func(tr model.Track) float64 {
		b := 0.0
		if tr.Starred {
			b += 14
		}
		if tr.PlayCount > 0 {
			b += math.Min(22, math.Log1p(float64(tr.PlayCount))*8)
		}
		if tr.LastPlayedAt != nil && time.Since(*tr.LastPlayedAt) < 14*24*time.Hour {
			b += 6
		}
		return b
	}

	// Filter & score tracks.
	type scoredTrack struct {
		tr    model.Track
		score float64
	}
	var matchedTracks []scoredTrack
	var facetPool []model.Track
	for _, tr := range allTracks {
		if len(tokens) > 0 && !store.TrackMatchesTokens(tr, tokens) {
			continue
		}
		facetPool = append(facetPool, tr)
		if !genreMatchesFilter(tr.Genre, genreFilter, normGenreFilter) {
			continue
		}
		if yearFilter > 0 && tr.Year != yearFilter {
			continue
		}
		if losslessOnly && !store.IsLosslessTrack(tr) {
			continue
		}
		sc := store.ScoreEntity(normQuery, tokens, tr.Title, tr.Artist, tr.Album, tr.Genre) + personalBoost(tr)
		if len(tokens) == 0 {
			sc = personalBoost(tr) + 1
		}
		matchedTracks = append(matchedTracks, scoredTrack{tr: tr, score: sc})
	}
	sort.SliceStable(matchedTracks, func(i, j int) bool {
		if matchedTracks[i].score != matchedTracks[j].score {
			return matchedTracks[i].score > matchedTracks[j].score
		}
		return strings.ToLower(matchedTracks[i].tr.Title) < strings.ToLower(matchedTracks[j].tr.Title)
	})

	// Score albums.
	type scoredAlbum struct {
		al    model.Album
		score float64
	}
	allAlbums := s.Store.ListAlbums("", "", "")
	var matchedAlbums []scoredAlbum
	for _, al := range allAlbums {
		if len(tokens) > 0 && !store.MatchesAllTokens(tokens, al.Name, al.Artist, al.Genre) {
			continue
		}
		if !genreMatchesFilter(al.Genre, genreFilter, normGenreFilter) {
			continue
		}
		if yearFilter > 0 && al.Year != yearFilter {
			continue
		}
		sc := store.ScoreEntity(normQuery, tokens, al.Name, al.Artist, al.Genre)
		if len(tokens) == 0 {
			sc = float64(al.TrackCount)
		}
		matchedAlbums = append(matchedAlbums, scoredAlbum{al: al, score: sc})
	}
	sort.SliceStable(matchedAlbums, func(i, j int) bool {
		if matchedAlbums[i].score != matchedAlbums[j].score {
			return matchedAlbums[i].score > matchedAlbums[j].score
		}
		return strings.ToLower(matchedAlbums[i].al.Name) < strings.ToLower(matchedAlbums[j].al.Name)
	})

	// Score artists.
	type scoredArtist struct {
		ar    model.Artist
		score float64
	}
	allArtists := s.Store.ListArtists("")
	var matchedArtists []scoredArtist
	for _, ar := range allArtists {
		if len(tokens) > 0 && !store.MatchesAllTokens(tokens, ar.Name) {
			continue
		}
		sc := store.ScoreEntity(normQuery, tokens, ar.Name)
		if len(tokens) == 0 {
			sc = float64(ar.TrackCount)
		} else {
			// Slight boost for artists with more tracks in library
			sc += math.Min(10, float64(ar.TrackCount)*0.5)
		}
		matchedArtists = append(matchedArtists, scoredArtist{ar: ar, score: sc})
	}
	sort.SliceStable(matchedArtists, func(i, j int) bool {
		if matchedArtists[i].score != matchedArtists[j].score {
			return matchedArtists[i].score > matchedArtists[j].score
		}
		return strings.ToLower(matchedArtists[i].ar.Name) < strings.ToLower(matchedArtists[j].ar.Name)
	})

	// Score playlists.
	type scoredPlaylist struct {
		pl    model.Playlist
		score float64
	}
	var matchedPlaylists []scoredPlaylist
	for _, pl := range allPlaylists {
		if len(tokens) > 0 && !store.MatchesAllTokens(tokens, pl.Name, pl.Description) {
			continue
		}
		sc := store.ScoreEntity(normQuery, tokens, pl.Name, pl.Description)
		if len(tokens) == 0 {
			sc = float64(pl.TrackCount)
		}
		matchedPlaylists = append(matchedPlaylists, scoredPlaylist{pl: pl, score: sc})
	}
	sort.SliceStable(matchedPlaylists, func(i, j int) bool {
		if matchedPlaylists[i].score != matchedPlaylists[j].score {
			return matchedPlaylists[i].score > matchedPlaylists[j].score
		}
		return strings.ToLower(matchedPlaylists[i].pl.Name) < strings.ToLower(matchedPlaylists[j].pl.Name)
	})

	// Optional local lyrics search (sidecar .lrc + DATA_DIR/lyrics_cache).
	lyricMatches := []LyricSearchHit{}
	if includeLyrics && len(tokens) > 0 && len([]rune(normQuery)) >= 2 {
		checked := 0
		for _, tr := range allTracks {
			if len(lyricMatches) >= 20 || checked >= 400 {
				break
			}
			var raw string
			if tr.HasLyrics && tr.LyricsPath != "" && tr.SourceType == model.SourceLocal {
				checked++
				if b, err := os.ReadFile(tr.LyricsPath); err == nil {
					raw = string(b)
				}
			} else if cached, ok := lyrics.ReadCached(s.Cfg.DataDir, tr.ID); ok {
				checked++
				raw = cached
			}
			if raw == "" {
				continue
			}
			if snippet := findLyricSnippet(raw, tokens); snippet != "" {
				lyricMatches = append(lyricMatches, LyricSearchHit{Track: tr, Snippet: snippet})
			}
		}
	}

	// Determine dynamic cross-entity Top Result.
	var topResult *SearchTopResult
	considerTop := func(cand SearchTopResult) {
		if topResult == nil || cand.Score > topResult.Score {
			c := cand
			topResult = &c
		}
	}
	if len(matchedArtists) > 0 {
		ar := matchedArtists[0].ar
		// Exact artist name match gets priority over individual tracks by that artist.
		bonus := 0.0
		if store.NormalizeSearchText(ar.Name) == normQuery {
			bonus = 25
		}
		considerTop(SearchTopResult{Type: "artist", Score: matchedArtists[0].score + bonus, Artist: &ar})
	}
	if len(matchedAlbums) > 0 {
		al := matchedAlbums[0].al
		bonus := 0.0
		if store.NormalizeSearchText(al.Name) == normQuery {
			bonus = 18
		}
		considerTop(SearchTopResult{Type: "album", Score: matchedAlbums[0].score + bonus, Album: &al})
	}
	if len(matchedTracks) > 0 {
		tr := matchedTracks[0].tr
		considerTop(SearchTopResult{Type: "track", Score: matchedTracks[0].score, Track: &tr})
	}
	if len(matchedPlaylists) > 0 {
		pl := matchedPlaylists[0].pl
		considerTop(SearchTopResult{Type: "playlist", Score: matchedPlaylists[0].score, Playlist: &pl})
	}

	// Slice output arrays cleanly.
	totalTracks := len(matchedTracks)
	totalAlbums := len(matchedAlbums)
	totalArtists := len(matchedArtists)
	totalPlaylists := len(matchedPlaylists)

	outTracks := make([]model.Track, 0, minInt(limit, totalTracks))
	for i := 0; i < len(matchedTracks) && i < limit; i++ {
		outTracks = append(outTracks, matchedTracks[i].tr)
	}
	outAlbums := make([]model.Album, 0, minInt(limit, totalAlbums))
	for i := 0; i < len(matchedAlbums) && i < limit; i++ {
		outAlbums = append(outAlbums, matchedAlbums[i].al)
	}
	outArtists := make([]model.Artist, 0, minInt(limit, totalArtists))
	for i := 0; i < len(matchedArtists) && i < limit; i++ {
		outArtists = append(outArtists, matchedArtists[i].ar)
	}
	outPlaylists := make([]model.Playlist, 0, minInt(limit, totalPlaylists))
	for i := 0; i < len(matchedPlaylists) && i < limit; i++ {
		outPlaylists = append(outPlaylists, matchedPlaylists[i].pl)
	}

	// Top Songs: if Top Result is an artist, prioritize that artist's top tracks!
	topSongs := make([]model.Track, 0, 4)
	if topResult != nil && topResult.Type == "artist" && topResult.Artist != nil {
		for _, st := range matchedTracks {
			if st.tr.ArtistID == topResult.Artist.ID {
				topSongs = append(topSongs, st.tr)
				if len(topSongs) >= 4 {
					break
				}
			}
		}
	}
	if len(topSongs) < 4 {
		seen := make(map[string]bool, len(topSongs))
		for _, t := range topSongs {
			seen[t.ID] = true
		}
		for _, t := range outTracks {
			if seen[t.ID] {
				continue
			}
			topSongs = append(topSongs, t)
			seen[t.ID] = true
			if len(topSongs) >= 4 {
				break
			}
		}
	}

	// Typo suggestion ("Did you mean...") is computed for any non-empty query.
	// Prefix matches (e.g. "Elodi" -> "Élodie") still match a track directly, but
	// the richer suggestion banner remains useful in that case too.
	suggestion := ""
	if rawQuery != "" {
		candidates := make([]string, 0, len(allArtists)+len(allAlbums)+minInt(len(allTracks), 300))
		for _, ar := range allArtists {
			candidates = append(candidates, ar.Name)
		}
		for _, al := range allAlbums {
			candidates = append(candidates, al.Name)
		}
		for i := 0; i < len(allTracks) && i < 300; i++ {
			candidates = append(candidates, allTracks[i].Title)
		}
		suggestion = store.FuzzySuggestion(rawQuery, candidates)
	}

	writeJSON(w, http.StatusOK, UnifiedSearchResponse{
		Query:        rawQuery,
		TopResult:    topResult,
		TopSongs:     topSongs,
		Tracks:       outTracks,
		Albums:       outAlbums,
		Artists:      outArtists,
		Playlists:    outPlaylists,
		LyricMatches: lyricMatches,
		Facets:       buildSearchFacets(facetPool),
		Suggestion:   suggestion,
		Totals: map[string]int{
			"tracks":    totalTracks,
			"albums":    totalAlbums,
			"artists":   totalArtists,
			"playlists": totalPlaylists,
			"lyrics":    len(lyricMatches),
		},
	})
}

func findLyricSnippet(raw string, tokens []string) string {
	lines := strings.Split(raw, "\n")
	for _, line := range lines {
		clean := strings.TrimSpace(lrcTimePrefixRe.ReplaceAllString(line, ""))
		if clean == "" || strings.HasPrefix(clean, "[") {
			continue
		}
		if store.MatchesAllTokens(tokens, clean) {
			return clean
		}
	}
	return ""
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
