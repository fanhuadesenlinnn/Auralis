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

func runRebindHistoryAndSmartMatchTests(t *testing.T, st Store) {
	t.Helper()
	now := time.Now()
	src, err := st.SaveSource(model.Source{
		Name: "Lib", Type: model.SourceLocal, Path: "/music", Enabled: true,
	})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}

	// 1. RebindTrackReferences must ALSO rebind play_history rows so history never orphans.
	oldTr := model.Track{
		ID: "tr-hist-old", Title: "晴天", Artist: "周杰伦", ArtistID: "ar-jay",
		Album: "叶惠美", AlbumID: "al-yhm", Duration: 269,
		SourceID: src.ID, SourceType: model.SourceLocal, Location: "/music/qingtian.mp3",
		AddedAt: now, ModifiedAt: now,
	}
	newTr := model.Track{
		ID: "tr-hist-new", Title: "晴天", Artist: "周杰伦", ArtistID: "ar-jay",
		Album: "叶惠美", AlbumID: "al-yhm", Duration: 269, Suffix: "flac", BitRate: 920,
		SourceID: src.ID, SourceType: model.SourceLocal, Location: "/music/qingtian.flac",
		AddedAt: now, ModifiedAt: now,
	}
	for _, tr := range []model.Track{oldTr, newTr} {
		if err := st.UpsertTrack(tr); err != nil {
			t.Fatalf("UpsertTrack(%s): %v", tr.ID, err)
		}
	}
	if err := st.RecordPlay("alice", oldTr.ID, now.Add(-time.Minute)); err != nil {
		t.Fatalf("RecordPlay: %v", err)
	}
	if err := st.RebindTrackReferences(oldTr.ID, CanonicalTrackKey(oldTr.Artist, oldTr.Title), newTr); err != nil {
		t.Fatalf("RebindTrackReferences: %v", err)
	}
	if err := st.DeleteTrack(oldTr.ID); err != nil {
		t.Fatalf("DeleteTrack: %v", err)
	}
	hist := st.ListPlayHistory("alice", 10)
	if len(hist) != 1 || hist[0].TrackID != newTr.ID {
		t.Fatalf("expected play_history rebound to %s, got %+v", newTr.ID, hist)
	}

	// 2. Smart RebindMissingPlaylistTracksForIDs:
	//    (a) Bilingual artist alias seed: 蘭亭序 / Jay Chou -> 兰亭序 / 周杰伦
	//    (b) Multi-artist subset + duration <= 5s: 吳金黛 / 王森地 / 江蘇省崑劇院 -> 江苏省昆剧院
	//    (c) Exact normalized title + normalized album + duration <= 3s
	localTracks := []model.Track{
		{
			ID: "tr-ltx", Title: "兰亭序", Artist: "周杰伦", ArtistID: "ar-jay",
			Album: "魔杰座", AlbumID: "al-mjz", Duration: 253,
			SourceID: src.ID, SourceType: model.SourceLocal, Location: "/music/ltx.flac",
			AddedAt: now, ModifiedAt: now,
		},
		{
			ID: "tr-spy", Title: "《牡丹亭.惊梦》山坡羊", Artist: "江苏省昆剧院", ArtistID: "ar-jsk",
			Album: "牡丹亭", AlbumID: "al-mdt", Duration: 180,
			SourceID: src.ID, SourceType: model.SourceLocal, Location: "/music/spy.flac",
			AddedAt: now, ModifiedAt: now,
		},
		{
			ID: "tr-spy2", Title: "游园惊梦", Artist: "江苏省昆剧院", ArtistID: "ar-jsk",
			Album: "牡丹亭", AlbumID: "al-mdt", Duration: 180,
			SourceID: src.ID, SourceType: model.SourceLocal, Location: "/music/yyjm.flac",
			AddedAt: now, ModifiedAt: now,
		},
		{
			ID: "tr-alb", Title: "故乡", Artist: "老狼", ArtistID: "ar-ll",
			Album: "青春无悔", AlbumID: "al-qcwh", Duration: 295,
			SourceID: src.ID, SourceType: model.SourceLocal, Location: "/music/guxiang.flac",
			AddedAt: now, ModifiedAt: now,
		},
	}
	for _, tr := range localTracks {
		if err := st.UpsertTrack(tr); err != nil {
			t.Fatalf("UpsertTrack(%s): %v", tr.ID, err)
		}
	}

	pl, err := st.CreatePlaylist("Smart Rebind", "")
	if err != nil {
		t.Fatalf("CreatePlaylist: %v", err)
	}
	snaps := []model.TrackSnapshot{
		{TrackID: "miss-jay", Title: "蘭亭序", Artist: "Jay Chou", Album: "魔杰座", Duration: 253, SourceType: string(model.SourceOnline)},
		{TrackID: "miss-multi", Title: "《牡丹亭.驚夢》山坡羊", Artist: "吳金黛 / 王森地 / 江蘇省崑劇院", Duration: 184, SourceType: string(model.SourceOnline)},
		{TrackID: "miss-multi-far", Title: "遊園驚夢", Artist: "吳金黛 / 江蘇省崑劇院", Album: "Different", Duration: 210, SourceType: string(model.SourceOnline)},
		{TrackID: "miss-album", Title: "故鄕", Artist: "未知合作艺人", Album: "青春無悔", Duration: 297, SourceType: string(model.SourceOnline)},
	}
	for _, sn := range snaps {
		if _, err := st.AddTrackSnapshotToPlaylist(pl.ID, sn); err != nil {
			t.Fatalf("AddTrackSnapshotToPlaylist(%s): %v", sn.TrackID, err)
		}
	}

	// Filter to ONLY miss-jay first -> should rebind 1, leaving miss-multi & miss-album untouched
	n1, err := st.RebindMissingPlaylistTracksForIDs(pl.ID, map[string]bool{"miss-jay": true})
	if err != nil {
		t.Fatalf("RebindMissingPlaylistTracksForIDs filtered: %v", err)
	}
	if n1 != 1 {
		t.Fatalf("expected 1 filtered rebind (Jay Chou -> 周杰伦), got %d", n1)
	}
	_, plTracks, _ := st.GetPlaylist(pl.ID)
	if plTracks[0].ID != "tr-ltx" || plTracks[0].Unavailable {
		t.Fatalf("expected slot 0 rebound to tr-ltx, got %+v", plTracks[0])
	}
	if !plTracks[1].Unavailable || !plTracks[3].Unavailable {
		t.Fatalf("expected unfiltered slots 1 & 3 to remain missing before full rebind")
	}

	// Now rebind remaining with nil filter -> miss-multi and miss-album should bind; miss-multi-far (>5s diff) must NOT bind.
	n2, err := st.RebindMissingPlaylistTracksForIDs(pl.ID, nil)
	if err != nil {
		t.Fatalf("RebindMissingPlaylistTracksForIDs all: %v", err)
	}
	if n2 != 2 {
		t.Fatalf("expected 2 remaining smart rebinds (multi-artist + album+dur), got %d", n2)
	}
	_, plTracks2, _ := st.GetPlaylist(pl.ID)
	foundIDs := make(map[string]bool)
	for _, tr := range plTracks2 {
		if !tr.Unavailable {
			foundIDs[tr.ID] = true
		}
	}
	if !foundIDs["tr-ltx"] || !foundIDs["tr-spy"] || !foundIDs["tr-alb"] {
		t.Fatalf("expected tr-ltx, tr-spy, tr-alb rebound, got %+v", plTracks2)
	}
}

func TestJSONStoreRebindHistoryAndSmartMatch(t *testing.T) {
	st, err := NewJSONStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewJSONStore: %v", err)
	}
	defer st.Close()
	runRebindHistoryAndSmartMatchTests(t, st)
}

func TestSQLiteStoreRebindHistoryAndSmartMatch(t *testing.T) {
	st, err := NewSQLiteStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer st.Close()
	runRebindHistoryAndSmartMatchTests(t, st)
}
