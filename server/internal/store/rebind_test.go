package store

import (
	"errors"
	"testing"
	"time"

	"openmusic/server/internal/model"
)

func runRebindEditLinkTests(t *testing.T, st Store) {
	t.Helper()
	now := time.Now()

	src, err := st.SaveSource(model.Source{
		Name: "Lib", Type: model.SourceLocal, Path: "/music", Enabled: true,
	})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}

	t1 := model.Track{ID: "tr-1", Title: "Intro", Artist: "Artist A", ArtistID: "ar-a", Album: "Alb 1", AlbumID: "al-1", Duration: 180, SourceID: src.ID, SourceType: model.SourceLocal, AddedAt: now, ModifiedAt: now}
	tOld := model.Track{ID: "tr-old", Title: "Mu Bu Zhuan Jing", Artist: "Yitai Wang", ArtistID: "ar-yw", Album: "Old Alb", AlbumID: "al-old", Duration: 210, SourceID: src.ID, SourceType: model.SourceLocal, AddedAt: now, ModifiedAt: now}
	t3 := model.Track{ID: "tr-3", Title: "Outro", Artist: "Artist C", ArtistID: "ar-c", Album: "Alb 3", AlbumID: "al-3", Duration: 200, SourceID: src.ID, SourceType: model.SourceLocal, AddedAt: now, ModifiedAt: now}
	tLocal := model.Track{ID: "tr-local", Title: "目不转睛", Artist: "王以太", ArtistID: "ar-wyt", Album: "演.说.家", AlbumID: "al-ysj", Duration: 215, SourceID: src.ID, SourceType: model.SourceLocal, AddedAt: now, ModifiedAt: now}

	for _, tr := range []model.Track{t1, tOld, t3, tLocal} {
		if err := st.UpsertTrack(tr); err != nil {
			t.Fatalf("UpsertTrack(%s): %v", tr.ID, err)
		}
	}

	// Create playlist: [tr-1, tr-old, tr-3]
	pl, err := st.CreatePlaylist("Mix", "test")
	if err != nil {
		t.Fatalf("CreatePlaylist: %v", err)
	}
	for _, id := range []string{"tr-1", "tr-old", "tr-3"} {
		if _, err := st.AddTrackToPlaylist(pl.ID, id); err != nil {
			t.Fatalf("AddTrackToPlaylist(%s): %v", id, err)
		}
	}
	// Star tr-old for alice, and star BOTH tr-old and tr-local for bob (to test duplicate handling).
	if err := st.StarTrack("alice", "tr-old"); err != nil {
		t.Fatalf("StarTrack alice: %v", err)
	}
	if err := st.StarTrack("bob", "tr-old"); err != nil {
		t.Fatalf("StarTrack bob old: %v", err)
	}
	if err := st.StarTrack("bob", "tr-local"); err != nil {
		t.Fatalf("StarTrack bob local: %v", err)
	}

	// 1. RebindTrackReferences: replace tr-old (Yitai Wang) with tr-local (王以太) preserving position 2.
	if err := st.RebindTrackReferences("tr-old", CanonicalTrackKey(tOld.Artist, tOld.Title), tLocal); err != nil {
		t.Fatalf("RebindTrackReferences: %v", err)
	}
	if err := st.DeleteTrack("tr-old"); err != nil {
		t.Fatalf("DeleteTrack(tr-old): %v", err)
	}

	_, plTracks, err := st.GetPlaylist(pl.ID)
	if err != nil {
		t.Fatalf("GetPlaylist: %v", err)
	}
	if len(plTracks) != 3 || plTracks[0].ID != "tr-1" || plTracks[1].ID != "tr-local" || plTracks[2].ID != "tr-3" {
		t.Fatalf("playlist order after rebind = %+v, want [tr-1, tr-local, tr-3]", []string{plTracks[0].ID, plTracks[1].ID, plTracks[2].ID})
	}
	if plTracks[1].Unavailable {
		t.Fatalf("rebound track should be available")
	}
	if !st.IsTrackStarred("alice", "tr-local") {
		t.Fatalf("alice starred track should be rebound to tr-local")
	}
	if !st.IsTrackStarred("bob", "tr-local") {
		t.Fatalf("bob should still have tr-local starred after duplicate merge")
	}

	// 2. Missing placeholder slot -> UpdatePlaylistTrackSnapshot
	pl2, err := st.CreatePlaylist("Imported", "")
	if err != nil {
		t.Fatalf("CreatePlaylist 2: %v", err)
	}
	_, _ = st.AddTrackToPlaylist(pl2.ID, "tr-1")
	_, err = st.AddTrackSnapshotToPlaylist(pl2.ID, model.TrackSnapshot{
		TrackID: "imp-missing-1",
		Title:   "Typo Song",
		Artist:  "Wrong Artist",
		Album:   "Unknown",
	})
	if err != nil {
		t.Fatalf("AddTrackSnapshotToPlaylist: %v", err)
	}
	_, _ = st.AddTrackToPlaylist(pl2.ID, "tr-3")

	// Edit to non-matching metadata -> stays Unavailable
	_, resolved, err := st.UpdatePlaylistTrackSnapshot(pl2.ID, "imp-missing-1", "Still Missing", "Nobody", "Demo")
	if err != nil {
		t.Fatalf("UpdatePlaylistTrackSnapshot non-match: %v", err)
	}
	if !resolved.Unavailable || resolved.Title != "Still Missing" || resolved.Artist != "Nobody" || resolved.Album != "Demo" {
		t.Fatalf("unexpected unresolved track: %+v", resolved)
	}

	// Edit to match tr-local -> becomes available!
	_, resolved2, err := st.UpdatePlaylistTrackSnapshot(pl2.ID, "imp-missing-1", "目不转睛", "王以太", "演.说.家")
	if err != nil {
		t.Fatalf("UpdatePlaylistTrackSnapshot match: %v", err)
	}
	if resolved2.Unavailable || resolved2.ID != "tr-local" {
		t.Fatalf("expected match to tr-local, got %+v", resolved2)
	}

	// 3. LinkPlaylistTrackToExisting: link another missing slot in-place preserving position.
	_, err = st.AddTrackSnapshotToPlaylist(pl2.ID, model.TrackSnapshot{
		TrackID: "imp-missing-2",
		Title:   "Unmatched Track",
		Artist:  "Unknown",
	})
	if err != nil {
		t.Fatalf("AddTrackSnapshotToPlaylist 2: %v", err)
	}
	t4 := model.Track{ID: "tr-4", Title: "Target Song", Artist: "Target Artist", ArtistID: "ar-t", Album: "Target Alb", AlbumID: "al-t", Duration: 240, SourceID: src.ID, SourceType: model.SourceLocal, AddedAt: now, ModifiedAt: now}
	if err := st.UpsertTrack(t4); err != nil {
		t.Fatalf("UpsertTrack(tr-4): %v", err)
	}

	if _, err := st.LinkPlaylistTrackToExisting(pl2.ID, "imp-missing-2", "tr-4"); err != nil {
		t.Fatalf("LinkPlaylistTrackToExisting: %v", err)
	}
	_, pl2Tracks, err := st.GetPlaylist(pl2.ID)
	if err != nil {
		t.Fatalf("GetPlaylist 2: %v", err)
	}
	if len(pl2Tracks) != 4 || pl2Tracks[3].ID != "tr-4" || pl2Tracks[3].Unavailable {
		t.Fatalf("expected slot 3 linked to tr-4, got %+v", pl2Tracks)
	}

	// NotFound checks
	if _, _, err := st.UpdatePlaylistTrackSnapshot(pl2.ID, "no-such-slot", "A", "B", "C"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing slot, got %v", err)
	}
	if _, err := st.LinkPlaylistTrackToExisting(pl2.ID, "imp-missing-2", "tr-4"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for already-replaced slot, got %v", err)
	}
	if _, err := st.LinkPlaylistTrackToExisting(pl2.ID, "tr-1", "no-such-target"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing target track, got %v", err)
	}
}

func TestJSONStoreRebindEditLink(t *testing.T) {
	st, err := NewJSONStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewJSONStore: %v", err)
	}
	defer st.Close()
	runRebindEditLinkTests(t, st)
}

func TestSQLiteStoreRebindEditLink(t *testing.T) {
	st, err := NewSQLiteStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer st.Close()
	runRebindEditLinkTests(t, st)
}
