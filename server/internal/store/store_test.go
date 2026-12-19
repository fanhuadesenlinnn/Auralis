package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"openmusic/server/internal/model"
)

func TestJSONStorePersistenceAndMasking(t *testing.T) {
	tmp := t.TempDir()
	st, err := NewJSONStore(tmp)
	if err != nil {
		t.Fatalf("NewJSONStore: %v", err)
	}

	src, err := st.SaveSource(model.Source{
		Name:     "Alist",
		Type:     model.SourceWebDAV,
		URL:      "http://localhost:5244/dav",
		Username: "alice",
		Password: "secret-password",
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	masked := src.Masked()
	if masked.Password != "********" || !masked.HasPassword {
		t.Fatalf("expected masked password, got %+v", masked)
	}

	// Updating with blank password preserves existing secret.
	updated, err := st.SaveSource(model.Source{
		ID:       src.ID,
		Name:     "OpenList",
		Type:     model.SourceWebDAV,
		URL:      src.URL,
		Username: src.Username,
		Password: "",
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("SaveSource update: %v", err)
	}
	if updated.Password != "secret-password" {
		t.Fatalf("expected existing password to be preserved, got %q", updated.Password)
	}

	now := time.Now()
	err = st.ReplaceSourceTracks(src.ID, []model.Track{
		{
			ID:          "tr-1",
			Title:       "Midnight",
			Artist:      "Artist A",
			ArtistID:    "ar-1",
			Album:       "Album X",
			AlbumID:     "al-1",
			Suffix:      "flac",
			ContentType: "audio/flac",
			SourceID:    src.ID,
			SourceType:  model.SourceWebDAV,
			AddedAt:     now,
			ModifiedAt:  now,
		},
	})
	if err != nil {
		t.Fatalf("ReplaceSourceTracks: %v", err)
	}

	pl, err := st.CreatePlaylist("Favorites", "Best tracks")
	if err != nil {
		t.Fatalf("CreatePlaylist: %v", err)
	}
	if _, err := st.AddTrackToPlaylist(pl.ID, "tr-1"); err != nil {
		t.Fatalf("AddTrackToPlaylist: %v", err)
	}

	// Reload from disk.
	st2, err := NewJSONStore(tmp)
	if err != nil {
		t.Fatalf("reload NewJSONStore: %v", err)
	}
	trCount, alCount, arCount, srcCount := st2.Counts()
	if trCount != 1 || alCount != 1 || arCount != 1 || srcCount != 1 {
		t.Fatalf("unexpected counts after reload: %d %d %d %d", trCount, alCount, arCount, srcCount)
	}
	_, tracks, err := st2.GetPlaylist(pl.ID)
	if err != nil || len(tracks) != 1 {
		t.Fatalf("expected 1 playlist track after reload, err=%v len=%d", err, len(tracks))
	}

	// Verify ListPlaylists matches GetPlaylist when tracks are removed.
	if err := st2.ReplaceSourceTracks(src.ID, nil); err != nil {
		t.Fatalf("ReplaceSourceTracks empty: %v", err)
	}
	pls := st2.ListPlaylists()
	if len(pls) != 1 || pls[0].TrackCount != 0 || pls[0].CoverID != "" {
		t.Fatalf("expected stale track to be excluded from ListPlaylists, got %+v", pls)
	}
}

func TestJSONStoreRejectsCorruptFile(t *testing.T) {
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "library.json"), []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewJSONStore(tmp); err == nil {
		t.Fatal("expected NewJSONStore to fail on corrupted library.json")
	}
}
