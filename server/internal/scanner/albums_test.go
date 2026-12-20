package scanner

import (
	"testing"

	"openmusic/server/internal/model"
)

func TestConsolidateCompilationAlbums(t *testing.T) {
	tracks := []model.Track{
		{
			ID:       "t1",
			Title:    "Ares",
			Artist:   "Bloc Party",
			Album:    "Asphalt 8: Airborne (Original Soundtrack)",
			AlbumID:  StableID("al", "bloc party|asphalt 8: airborne (original soundtrack)"),
			Location: "http://192.168.123.182:18080/seafdav/music/Ares.flac",
		},
		{
			ID:       "t2",
			Title:    "Burn it Down",
			Artist:   "AWOLNATION",
			Album:    "Asphalt 8: Airborne (Original Soundtrack)",
			AlbumID:  StableID("al", "awolnation|asphalt 8: airborne (original soundtrack)"),
			Location: "http://192.168.123.182:18080/seafdav/music/Burn.flac",
		},
		// Separate directories with same generic album name must NOT be merged.
		{
			ID:       "t3",
			Title:    "Hit A",
			Artist:   "Artist A",
			Album:    "Greatest Hits",
			AlbumID:  StableID("al", "artist a|greatest hits"),
			Location: "/music/Artist A/Greatest Hits/01.flac",
		},
		{
			ID:       "t4",
			Title:    "Hit B",
			Artist:   "Artist B",
			Album:    "Greatest Hits",
			AlbumID:  StableID("al", "artist b|greatest hits"),
			Location: "/music/Artist B/Greatest Hits/01.flac",
		},
		// Multi-disc compilation in CD1/CD2 should merge.
		{
			ID:       "t5",
			Title:    "Track 1",
			Artist:   "Singer One",
			Album:    "Classic Collection",
			AlbumID:  StableID("al", "singer one|classic collection"),
			Location: "/music/Classic Collection/CD1/01.flac",
		},
		{
			ID:       "t6",
			Title:    "Track 2",
			Artist:   "Singer Two",
			Album:    "Classic Collection",
			AlbumID:  StableID("al", "singer two|classic collection"),
			Location: "/music/Classic Collection/CD2/01.flac",
		},
	}

	ConsolidateCompilationAlbums(tracks)

	if tracks[0].AlbumID != tracks[1].AlbumID {
		t.Fatalf("expected OST tracks to share AlbumID, got %q vs %q", tracks[0].AlbumID, tracks[1].AlbumID)
	}
	if tracks[0].AlbumArtist != "Various Artists" || tracks[1].AlbumArtist != "Various Artists" {
		t.Fatalf("expected Various Artists, got %q / %q", tracks[0].AlbumArtist, tracks[1].AlbumArtist)
	}
	if tracks[2].AlbumID == tracks[3].AlbumID {
		t.Fatalf("different directories should not be merged: both got %q", tracks[2].AlbumID)
	}
	if tracks[4].AlbumID != tracks[5].AlbumID {
		t.Fatalf("expected CD1/CD2 compilation to merge, got %q vs %q", tracks[4].AlbumID, tracks[5].AlbumID)
	}
}
