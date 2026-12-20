package store

import (
	"crypto/sha1"
	"encoding/hex"
	"sort"
	"strings"
	"time"

	"openmusic/server/internal/model"
)

func stableStoreID(prefix, key string) string {
	sum := sha1.Sum([]byte(prefix + ":" + key))
	return prefix + "-" + hex.EncodeToString(sum[:8])
}

type trackArtistRef struct {
	ID   string
	Name string
}

// SplitArtists splits multi-artist strings on common delimiters (" / ", "、", "; ", " feat. ", " ft. ")
// and returns trimmed, deduplicated artist names preserving first-seen order and casing.
func SplitArtists(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	parts := []string{s}
	// Exact delimiters
	for _, sep := range []string{" / ", "、", "; "} {
		var next []string
		for _, p := range parts {
			next = append(next, strings.Split(p, sep)...)
		}
		parts = next
	}
	// Case-insensitive delimiters: " feat. " and " ft. "
	for _, sep := range []string{" feat. ", " ft. "} {
		var next []string
		for _, p := range parts {
			next = append(next, splitCaseInsensitive(p, sep)...)
		}
		parts = next
	}

	seen := make(map[string]bool, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		name := strings.TrimSpace(p)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, name)
	}
	return out
}

func splitCaseInsensitive(s, sepLower string) []string {
	lower := strings.ToLower(s)
	sepLen := len(sepLower)
	if sepLen == 0 {
		return []string{s}
	}
	var out []string
	start := 0
	for {
		idx := strings.Index(lower[start:], sepLower)
		if idx < 0 {
			out = append(out, s[start:])
			break
		}
		out = append(out, s[start:start+idx])
		start += idx + sepLen
	}
	return out
}

func splitTrackArtists(tr model.Track) []trackArtistRef {
	names := SplitArtists(tr.Artist)
	if len(names) == 0 {
		if tr.ArtistID != "" {
			return []trackArtistRef{{ID: tr.ArtistID, Name: tr.Artist}}
		}
		return nil
	}
	if len(names) == 1 {
		id := tr.ArtistID
		if id == "" {
			id = stableStoreID("ar", strings.ToLower(names[0]))
		}
		return []trackArtistRef{{ID: id, Name: names[0]}}
	}
	refs := make([]trackArtistRef, 0, len(names))
	for _, name := range names {
		refs = append(refs, trackArtistRef{
			ID:   stableStoreID("ar", strings.ToLower(name)),
			Name: name,
		})
	}
	return refs
}

func trackHasArtistID(tr model.Track, artistID string) bool {
	if artistID == "" {
		return true
	}
	if tr.ArtistID == artistID {
		return true
	}
	for _, ref := range splitTrackArtists(tr) {
		if ref.ID == artistID {
			return true
		}
	}
	return false
}

// MergeTrackOverride merges non-nil fields from incoming onto base.
func MergeTrackOverride(base, incoming model.TrackOverride) model.TrackOverride {
	out := base
	if incoming.TrackID != "" {
		out.TrackID = incoming.TrackID
	}
	if incoming.Title != nil {
		v := *incoming.Title
		out.Title = &v
	}
	if incoming.Artist != nil {
		v := *incoming.Artist
		out.Artist = &v
	}
	if incoming.Album != nil {
		v := *incoming.Album
		out.Album = &v
	}
	if incoming.AlbumArtist != nil {
		v := *incoming.AlbumArtist
		out.AlbumArtist = &v
	}
	if incoming.Genre != nil {
		v := *incoming.Genre
		out.Genre = &v
	}
	if incoming.Year != nil {
		v := *incoming.Year
		out.Year = &v
	}
	if incoming.TrackNumber != nil {
		v := *incoming.TrackNumber
		out.TrackNumber = &v
	}
	if incoming.DiscNumber != nil {
		v := *incoming.DiscNumber
		out.DiscNumber = &v
	}
	if incoming.CoverPath != nil {
		v := *incoming.CoverPath
		out.CoverPath = &v
	}
	out.UpdatedAt = incoming.UpdatedAt
	if out.UpdatedAt.IsZero() {
		out.UpdatedAt = time.Now()
	}
	return out
}

// ApplyTrackOverride applies non-nil override fields onto tr and updates derived IDs/keys.
func ApplyTrackOverride(tr *model.Track, ov model.TrackOverride) {
	if ov.Title != nil {
		tr.Title = strings.TrimSpace(*ov.Title)
	}
	if ov.Artist != nil {
		tr.Artist = strings.TrimSpace(*ov.Artist)
		if tr.Artist != "" {
			tr.ArtistID = stableStoreID("ar", strings.ToLower(tr.Artist))
		}
	}
	if ov.Album != nil {
		tr.Album = strings.TrimSpace(*ov.Album)
	}
	if ov.AlbumArtist != nil {
		tr.AlbumArtist = strings.TrimSpace(*ov.AlbumArtist)
	}
	if ov.Genre != nil {
		tr.Genre = strings.TrimSpace(*ov.Genre)
	}
	if ov.Year != nil {
		tr.Year = *ov.Year
	}
	if ov.TrackNumber != nil {
		tr.TrackNumber = *ov.TrackNumber
	}
	if ov.DiscNumber != nil {
		tr.DiscNumber = *ov.DiscNumber
	}
	if ov.CoverPath != nil {
		tr.CoverPath = strings.TrimSpace(*ov.CoverPath)
		tr.HasCover = tr.CoverPath != "" || tr.EmbeddedCover
	}
	if ov.Title != nil || ov.Artist != nil {
		tr.CanonicalKey = CanonicalTrackKey(tr.Artist, tr.Title)
	}
	if ov.Album != nil || ov.AlbumArtist != nil {
		if tr.Album == "" {
			tr.AlbumID = ""
		} else {
			groupArtist := tr.AlbumArtist
			if groupArtist == "" {
				groupArtist = tr.Artist
			}
			tr.AlbumID = stableStoreID("al", strings.ToLower(groupArtist)+"|"+strings.ToLower(tr.Album))
		}
	}
}

func buildDuplicateGroups(tracks []model.Track) [][]model.Track {
	groups := make(map[string][]model.Track)
	for _, tr := range tracks {
		key := tr.CanonicalKey
		if key == "" {
			key = CanonicalTrackKey(tr.Artist, tr.Title)
		}
		if key == "" {
			continue
		}
		groups[key] = append(groups[key], tr)
	}
	keys := make([]string, 0, len(groups))
	for k, list := range groups {
		if len(list) > 1 {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	out := make([][]model.Track, 0, len(keys))
	for _, k := range keys {
		list := groups[k]
		sort.Slice(list, func(i, j int) bool {
			return isBetterTrackCandidate(list[i], list[j], 0)
		})
		out = append(out, list)
	}
	return out
}

func normalizeStatsRange(rangeKey string) (string, time.Time) {
	now := time.Now()
	switch strings.ToLower(strings.TrimSpace(rangeKey)) {
	case "7d":
		return "7d", now.AddDate(0, 0, -7)
	case "30d":
		return "30d", now.AddDate(0, 0, -30)
	case "year", "1y", "365d":
		return "year", now.AddDate(-1, 0, 0)
	default:
		return "all", time.Time{}
	}
}

func buildListeningStats(
	rangeKey string,
	events []model.PlayEvent,
	resolve func(model.TrackSnapshot) (model.Track, bool),
) model.ListeningStats {
	normRange, cutoff := normalizeStatsRange(rangeKey)
	stats := model.ListeningStats{
		Range:      normRange,
		TopTracks:  []model.Track{},
		TopArtists: []model.ArtistStat{},
		TopAlbums:  []model.AlbumStat{},
	}

	type trackAgg struct {
		count int
		last  time.Time
		ev    model.PlayEvent
	}
	trackMap := make(map[string]*trackAgg)
	artistMap := make(map[string]*model.ArtistStat)
	albumMap := make(map[string]*model.AlbumStat)

	for _, ev := range events {
		if !cutoff.IsZero() && ev.PlayedAt.Before(cutoff) {
			continue
		}
		stats.TotalPlays++
		if !ev.PlayedAt.IsZero() {
			hour := ev.PlayedAt.In(time.Local).Hour()
			if hour >= 0 && hour < 24 {
				stats.HourlyDistribution[hour]++
			}
		}

		snap := model.TrackSnapshot{
			TrackID:      ev.TrackID,
			CanonicalKey: ev.CanonicalKey,
			Title:        ev.Title,
			Artist:       ev.Artist,
			Album:        ev.Album,
			Duration:     ev.Duration,
			CoverURL:     ev.CoverURL,
		}
		resolved, hasResolved := resolve(snap)

		dur := ev.Duration
		if dur <= 0 && hasResolved && resolved.Duration > 0 {
			dur = resolved.Duration
		}
		stats.TotalDuration += dur

		tKey := ev.CanonicalKey
		if tKey == "" {
			tKey = ev.TrackID
		}
		ta, ok := trackMap[tKey]
		if !ok {
			ta = &trackAgg{ev: ev}
			trackMap[tKey] = ta
		}
		ta.count++
		if ev.PlayedAt.After(ta.last) {
			ta.last = ev.PlayedAt
			ta.ev = ev
		}

		// Artist aggregation (split multi-artist names cleanly)
		artistStr := ev.Artist
		artistCover := ""
		if hasResolved {
			if resolved.Artist != "" {
				artistStr = resolved.Artist
			}
			if !resolved.Unavailable && resolved.ID != "" {
				artistCover = resolved.ID
			}
		}
		var artistRefs []trackArtistRef
		if hasResolved {
			artistRefs = splitTrackArtists(resolved)
		} else if names := SplitArtists(artistStr); len(names) > 0 {
			for _, n := range names {
				artistRefs = append(artistRefs, trackArtistRef{
					ID:   stableStoreID("ar", strings.ToLower(n)),
					Name: n,
				})
			}
		}
		for _, ref := range artistRefs {
			ak := strings.ToLower(ref.Name)
			if ak == "" {
				continue
			}
			as, ok := artistMap[ak]
			if !ok {
				as = &model.ArtistStat{
					ArtistID: ref.ID,
					Name:     ref.Name,
					CoverID:  artistCover,
				}
				artistMap[ak] = as
			}
			as.PlayCount++
			as.TotalDuration += dur
			if as.CoverID == "" && artistCover != "" {
				as.CoverID = artistCover
			}
		}

		// Album aggregation
		albumName := ev.Album
		albumID := ""
		albumArtist := artistStr
		if hasResolved {
			if resolved.Album != "" {
				albumName = resolved.Album
			}
			albumID = resolved.AlbumID
			if resolved.AlbumArtist != "" {
				albumArtist = resolved.AlbumArtist
			}
		}
		if strings.TrimSpace(albumName) != "" {
			alKey := albumID
			if alKey == "" {
				alKey = strings.ToLower(strings.TrimSpace(albumArtist)) + "|" + strings.ToLower(strings.TrimSpace(albumName))
			}
			als, ok := albumMap[alKey]
			if !ok {
				als = &model.AlbumStat{
					AlbumID: albumID,
					Name:    albumName,
					Artist:  albumArtist,
					CoverID: artistCover,
				}
				albumMap[alKey] = als
			}
			als.PlayCount++
			als.TotalDuration += dur
			if als.CoverID == "" && artistCover != "" {
				als.CoverID = artistCover
			}
		}
	}

	stats.UniqueTracks = len(trackMap)

	// Top tracks (max 10)
	seenTracks := make(map[string]bool)
	for _, ta := range trackMap {
		snap := model.TrackSnapshot{
			TrackID:      ta.ev.TrackID,
			CanonicalKey: ta.ev.CanonicalKey,
			Title:        ta.ev.Title,
			Artist:       ta.ev.Artist,
			Album:        ta.ev.Album,
			Duration:     ta.ev.Duration,
			CoverURL:     ta.ev.CoverURL,
		}
		if tr, ok := resolve(snap); ok && !seenTracks[tr.ID] {
			seenTracks[tr.ID] = true
			ts := ta.last
			tr.PlayCount = ta.count
			tr.LastPlayedAt = &ts
			stats.TopTracks = append(stats.TopTracks, tr)
		}
	}
	sort.Slice(stats.TopTracks, func(i, j int) bool {
		if stats.TopTracks[i].PlayCount != stats.TopTracks[j].PlayCount {
			return stats.TopTracks[i].PlayCount > stats.TopTracks[j].PlayCount
		}
		if stats.TopTracks[i].LastPlayedAt != nil && stats.TopTracks[j].LastPlayedAt != nil {
			return stats.TopTracks[i].LastPlayedAt.After(*stats.TopTracks[j].LastPlayedAt)
		}
		return stats.TopTracks[i].Title < stats.TopTracks[j].Title
	})
	if len(stats.TopTracks) > 10 {
		stats.TopTracks = stats.TopTracks[:10]
	}

	// Top artists (max 10)
	for _, as := range artistMap {
		stats.TopArtists = append(stats.TopArtists, *as)
	}
	sort.Slice(stats.TopArtists, func(i, j int) bool {
		if stats.TopArtists[i].PlayCount != stats.TopArtists[j].PlayCount {
			return stats.TopArtists[i].PlayCount > stats.TopArtists[j].PlayCount
		}
		if stats.TopArtists[i].TotalDuration != stats.TopArtists[j].TotalDuration {
			return stats.TopArtists[i].TotalDuration > stats.TopArtists[j].TotalDuration
		}
		return strings.ToLower(stats.TopArtists[i].Name) < strings.ToLower(stats.TopArtists[j].Name)
	})
	if len(stats.TopArtists) > 10 {
		stats.TopArtists = stats.TopArtists[:10]
	}

	// Top albums (max 10)
	for _, als := range albumMap {
		stats.TopAlbums = append(stats.TopAlbums, *als)
	}
	sort.Slice(stats.TopAlbums, func(i, j int) bool {
		if stats.TopAlbums[i].PlayCount != stats.TopAlbums[j].PlayCount {
			return stats.TopAlbums[i].PlayCount > stats.TopAlbums[j].PlayCount
		}
		if stats.TopAlbums[i].TotalDuration != stats.TopAlbums[j].TotalDuration {
			return stats.TopAlbums[i].TotalDuration > stats.TopAlbums[j].TotalDuration
		}
		return strings.ToLower(stats.TopAlbums[i].Name) < strings.ToLower(stats.TopAlbums[j].Name)
	})
	if len(stats.TopAlbums) > 10 {
		stats.TopAlbums = stats.TopAlbums[:10]
	}

	return stats
}
