package store

import (
	"fmt"
	"testing"
	"time"

	"openmusic/server/internal/model"
)

func TestSQLiteStoreFullLifecycleAndMigration(t *testing.T) {
	dir := t.TempDir()

	// Seed legacy JSONStore first to test one-time auto-migration
	legacy, err := NewJSONStore(dir)
	if err != nil {
		t.Fatalf("NewJSONStore failed: %v", err)
	}
	src, err := legacy.SaveSource(model.Source{
		ID:      "src-local-1",
		Name:    "Local",
		Type:    model.SourceLocal,
		Path:    "/music",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("SaveSource failed: %v", err)
	}
	if err := legacy.ReplaceSourceTracks(src.ID, []model.Track{
		{
			ID: "tr-1", Title: "Midnight Echo", Artist: "Luna", ArtistID: "ar-1",
			Album: "Nightfall", AlbumID: "al-1", Genre: "Electronic", Year: 2025,
			SourceID: src.ID, SourceType: model.SourceLocal, Location: "/music/1.flac",
			ReplayGainTrack: -6.5, AddedAt: time.Now(), ModifiedAt: time.Now(),
		},
	}); err != nil {
		t.Fatalf("ReplaceSourceTracks failed: %v", err)
	}
	if err := legacy.StarTrack("admin", "tr-1"); err != nil {
		t.Fatalf("StarTrack failed: %v", err)
	}

	// Open SQLiteStore on the same directory -> should auto-migrate legacy JSON data
	sq, err := NewSQLiteStore(dir)
	if err != nil {
		t.Fatalf("NewSQLiteStore failed: %v", err)
	}
	defer sq.Close()

	tracks, albums, artists, sources := sq.Counts()
	if tracks != 1 || albums != 1 || artists != 1 || sources != 1 {
		t.Fatalf("auto-migration counts mismatch: %d/%d/%d/%d", tracks, albums, artists, sources)
	}

	// FTS5 search check
	found := sq.ListTracks(model.TrackQuery{Query: "Midnight"})
	if len(found) != 1 || found[0].ID != "tr-1" {
		t.Fatalf("expected FTS5 search hit, got %+v", found)
	}

	// Starred & Play history
	if !sq.IsTrackStarred("admin", "tr-1") {
		t.Fatal("expected tr-1 to remain starred after migration")
	}
	if err := sq.RecordPlay("admin", "tr-1", time.Now()); err != nil {
		t.Fatalf("RecordPlay failed: %v", err)
	}
	if recent := sq.ListRecentTracks("admin", 10); len(recent) != 1 {
		t.Fatalf("expected 1 recent track, got %d", len(recent))
	}

	// Users RBAC
	if _, err := sq.SaveUser(model.User{Username: "guest", Password: "secret", Role: model.RoleListener}); err != nil {
		t.Fatalf("SaveUser failed: %v", err)
	}
	u, err := sq.GetUser("guest")
	if err != nil || u.Role != model.RoleListener {
		t.Fatalf("GetUser mismatch: %+v err=%v", u, err)
	}
}

func TestStoreLooseTracksAndCompilationAlbumAndMeta(t *testing.T) {
	sq, err := NewSQLiteStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer sq.Close()
	js, err := NewJSONStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer js.Close()

	for _, tc := range []struct {
		name string
		st   Store
	}{{"sqlite", sq}, {"json", js}} {
		t.Run(tc.name, func(t *testing.T) {
			saved, err := tc.st.SaveSource(model.Source{
				ID:              "src-meta",
				Name:            "DAV",
				Type:            model.SourceWebDAV,
				URL:             "http://example.invalid/dav",
				Enabled:         true,
				AlbumMode:       model.AlbumModeFolder,
				FilenamePattern: model.FilenameTitleArtist,
			})
			if err != nil {
				t.Fatal(err)
			}
			if saved.AlbumMode != model.AlbumModeFolder || saved.FilenamePattern != model.FilenameTitleArtist {
				t.Fatalf("source opts lost: %+v", saved)
			}
			if err := tc.st.ReplaceSourceTracks(saved.ID, []model.Track{
				{ID: "t1", Title: "好日子", Artist: "宋祖英", ArtistID: "ar-1", Album: "", AlbumID: "", SourceID: saved.ID, SourceType: model.SourceWebDAV, Location: "http://x/1"},
				{ID: "t2", Title: "逝去日子", Artist: "BEYOND", ArtistID: "ar-2", Album: "华语经典", AlbumID: "al-comp", SourceID: saved.ID, SourceType: model.SourceWebDAV, Location: "http://x/2"},
				{ID: "t3", Title: "伤心太平洋", Artist: "任贤齐", ArtistID: "ar-3", Album: "华语经典", AlbumID: "al-comp", SourceID: saved.ID, SourceType: model.SourceWebDAV, Location: "http://x/3"},
			}); err != nil {
				t.Fatal(err)
			}
			albums := tc.st.ListAlbums("", "", "name")
			if len(albums) != 1 {
				t.Fatalf("albums = %d, want 1 (loose track excluded)", len(albums))
			}
			if albums[0].Artist != "Various Artists" || albums[0].ArtistID != "" || albums[0].TrackCount != 2 {
				t.Fatalf("compilation album = %+v", albums[0])
			}
			alDetail, _, err := tc.st.GetAlbum("al-comp")
			if err != nil || alDetail.Artist != "Various Artists" || alDetail.ArtistID != "" {
				t.Fatalf("GetAlbum compilation = %+v err=%v", alDetail, err)
			}
			tracks, alCount, arCount, _ := tc.st.Counts()
			if tracks != 3 || alCount != 1 || arCount != 3 {
				t.Fatalf("Counts = (%d, %d, %d), want (3, 1, 3)", tracks, alCount, arCount)
			}
			artists := tc.st.ListArtists("")
			for _, ar := range artists {
				if ar.Name == "宋祖英" && ar.AlbumCount != 0 {
					t.Errorf("loose-only artist AlbumCount = %d, want 0", ar.AlbumCount)
				}
			}
			if _, ok := tc.st.GetMeta("defaultSourcesSeeded"); ok {
				t.Fatal("meta should not exist initially")
			}
			if err := tc.st.SetMeta("defaultSourcesSeeded", "1"); err != nil {
				t.Fatal(err)
			}
			if v, ok := tc.st.GetMeta("defaultSourcesSeeded"); !ok || v != "1" {
				t.Fatalf("GetMeta = (%q, %v), want (\"1\", true)", v, ok)
			}
		})
	}
}

func BenchmarkSQLiteStoreSearch50k(b *testing.B) {
	dir := b.TempDir()
	sq, err := NewSQLiteStore(dir)
	if err != nil {
		b.Fatalf("NewSQLiteStore failed: %v", err)
	}
	defer sq.Close()

	_, _ = sq.SaveSource(model.Source{ID: "src-bench", Name: "Bench", Type: model.SourceLocal, Path: "/bench", Enabled: true})
	now := time.Now()
	tracks := make([]model.Track, 50000)
	for i := range tracks {
		tracks[i] = model.Track{
			ID:         fmt.Sprintf("tr-%05d", i),
			Title:      fmt.Sprintf("Symphony Track %d", i),
			Artist:     fmt.Sprintf("Artist %d", i%500),
			ArtistID:   fmt.Sprintf("ar-%03d", i%500),
			Album:      fmt.Sprintf("Album %d", i%2500),
			AlbumID:    fmt.Sprintf("al-%04d", i%2500),
			SourceID:   "src-bench",
			SourceType: model.SourceLocal,
			Location:   fmt.Sprintf("/bench/%d.flac", i),
			AddedAt:    now,
			ModifiedAt: now,
		}
	}
	if err := sq.ReplaceSourceTracks("src-bench", tracks); err != nil {
		b.Fatalf("ReplaceSourceTracks failed: %v", err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := sq.ListTracks(model.TrackQuery{Query: "Symphony 42000", Limit: 20})
		if len(res) == 0 {
			b.Fatal("expected match")
		}
	}
}
