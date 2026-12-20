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

	// Verify playlist entry survives source removal as an unavailable snapshot (CoverID cleared)
	// and automatically rebinds when another source adds a matching canonical track.
	if err := st2.ReplaceSourceTracks(src.ID, nil); err != nil {
		t.Fatalf("ReplaceSourceTracks empty: %v", err)
	}
	pls := st2.ListPlaylists()
	if len(pls) != 1 || pls[0].TrackCount != 1 || pls[0].CoverID != "" {
		t.Fatalf("expected snapshot track to be preserved with empty CoverID, got %+v", pls)
	}
	_, offlineTracks, err := st2.GetPlaylist(pl.ID)
	if err != nil || len(offlineTracks) != 1 || !offlineTracks[0].Unavailable {
		t.Fatalf("expected unavailable snapshot track, err=%v tracks=%+v", err, offlineTracks)
	}
	if err := st2.UpsertTrack(model.Track{
		ID:          "tr-new-local",
		Title:       "Midnight",
		Artist:      "Artist A",
		ArtistID:    "ar-2",
		Album:       "Album X",
		AlbumID:     "al-2",
		Suffix:      "flac",
		ContentType: "audio/flac",
		SourceID:    "src-local",
		SourceType:  model.SourceLocal,
		AddedAt:     now,
		ModifiedAt:  now,
	}); err != nil {
		t.Fatalf("UpsertTrack rebind: %v", err)
	}
	_, reboundTracks, err := st2.GetPlaylist(pl.ID)
	if err != nil || len(reboundTracks) != 1 || reboundTracks[0].Unavailable || reboundTracks[0].ID != "tr-new-local" {
		t.Fatalf("expected playlist track to auto-rebind to tr-new-local, err=%v tracks=%+v", err, reboundTracks)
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
