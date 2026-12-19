package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"openmusic/server/internal/model"
)

func runStoreContract(t *testing.T, st Store) {
	t.Helper()
	now := time.Now()

	// Sources lifecycle + missing errors.
	if _, err := st.GetSource("missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetSource missing error = %v, want ErrNotFound", err)
	}
	if err := st.DeleteSource("missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("DeleteSource missing error = %v, want ErrNotFound", err)
	}
	src, err := st.SaveSource(model.Source{
		Name: "Library", Type: model.SourceLocal, Path: "/music", Enabled: true,
	})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	if src.ID == "" {
		t.Fatal("SaveSource should assign an id")
	}
	list := st.ListSources()
	if len(list) != 1 || list[0].ID != src.ID {
		t.Fatalf("ListSources = %+v", list)
	}

	// Library replacement + query filters.
	tracks := []model.Track{
		{ID: "tr-1", Title: "Blue Sky", Artist: "Aria", ArtistID: "ar-1", Album: "Horizons", AlbumID: "al-1", TrackNumber: 2, Genre: "Electronic", Year: 2024, SourceID: src.ID, SourceType: model.SourceLocal, AddedAt: now, ModifiedAt: now},
		{ID: "tr-2", Title: "Night Drive", Artist: "Aria", ArtistID: "ar-1", Album: "Horizons", AlbumID: "al-1", TrackNumber: 1, Genre: "Electronic", Year: 2024, SourceID: src.ID, SourceType: model.SourceLocal, AddedAt: now, ModifiedAt: now},
		{ID: "tr-3", Title: "Sunrise", Artist: "Borealis", ArtistID: "ar-2", Album: "Dawn", AlbumID: "al-2", TrackNumber: 1, Genre: "Jazz", Year: 2020, SourceID: src.ID, SourceType: model.SourceLocal, AddedAt: now, ModifiedAt: now},
	}
	if err := st.ReplaceSourceTracks(src.ID, tracks); err != nil {
		t.Fatalf("ReplaceSourceTracks: %v", err)
	}
	if n := st.CountTracks(model.TrackQuery{Query: "Blue"}); n != 1 {
		t.Errorf("CountTracks(Blue) = %d, want 1", n)
	}
	if n := st.CountTracks(model.TrackQuery{ArtistID: "ar-1"}); n != 2 {
		t.Errorf("CountTracks(artist) = %d, want 2", n)
	}
	if n := st.CountTracks(model.TrackQuery{}); n != 3 {
		t.Errorf("CountTracks(all) = %d, want 3", n)
	}
	got := st.ListTracks(model.TrackQuery{AlbumID: "al-1", Sort: "title"})
	if len(got) != 2 || got[0].Title != "Blue Sky" {
		t.Errorf("ListTracks sorted = %+v", got)
	}
	page := st.ListTracks(model.TrackQuery{Limit: 1, Offset: 1, Sort: "title"})
	if len(page) != 1 {
		t.Errorf("ListTracks paged len = %d, want 1", len(page))
	}
	if _, err := st.GetTrack("missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetTrack missing = %v", err)
	}
	tr, err := st.GetTrack("tr-1")
	if err != nil || tr.Title != "Blue Sky" {
		t.Errorf("GetTrack = %+v, %v", tr, err)
	}

	// Albums / artists.
	albums := st.ListAlbums("Hori", "", "")
	if len(albums) != 1 || albums[0].ID != "al-1" || albums[0].TrackCount != 2 {
		t.Errorf("ListAlbums = %+v", albums)
	}
	if albums := st.ListAlbums("", "ar-2", "name"); len(albums) != 1 || albums[0].ID != "al-2" {
		t.Errorf("ListAlbums by artist = %+v", albums)
	}
	if al, at, err := st.GetAlbum("al-1"); err != nil || al.ID != "al-1" || len(at) != 2 {
		t.Errorf("GetAlbum = %+v, %d tracks, %v", al, len(at), err)
	}
	if _, _, err := st.GetAlbum("missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetAlbum missing = %v", err)
	}
	artists := st.ListArtists("Ari")
	if len(artists) != 1 || artists[0].ID != "ar-1" {
		t.Errorf("ListArtists = %+v", artists)
	}
	if ar, als, ats, err := st.GetArtist("ar-1"); err != nil || ar.ID != "ar-1" || len(als) != 1 || len(ats) != 2 {
		t.Errorf("GetArtist = %+v, %d albums, %d tracks, %v", ar, len(als), len(ats), err)
	}
	if _, _, _, err := st.GetArtist("missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetArtist missing = %v", err)
	}
	tc, ac, arc, sc := st.Counts()
	if tc != 3 || ac != 2 || arc != 2 || sc != 1 {
		t.Errorf("Counts = %d/%d/%d/%d", tc, ac, arc, sc)
	}

	// Playlists CRUD + errors.
	if _, _, err := st.GetPlaylist("missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetPlaylist missing = %v", err)
	}
	if _, err := st.UpdatePlaylist("missing", "x", "y"); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdatePlaylist missing = %v", err)
	}
	if err := st.DeletePlaylist("missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("DeletePlaylist missing = %v", err)
	}
	if _, err := st.AddTrackToPlaylist("missing", "tr-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("AddTrackToPlaylist missing playlist = %v", err)
	}
	if _, err := st.RemoveTrackFromPlaylist("missing", "tr-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("RemoveTrackFromPlaylist missing playlist = %v", err)
	}
	pl, err := st.CreatePlaylist("Chill", "relax")
	if err != nil {
		t.Fatalf("CreatePlaylist: %v", err)
	}
	if pl.ID == "" || pl.Name != "Chill" || pl.TrackCount != 0 {
		t.Errorf("created playlist = %+v", pl)
	}
	if pl2, err := st.UpdatePlaylist(pl.ID, "Chill 2", "updated"); err != nil || pl2.Name != "Chill 2" || pl2.Description != "updated" {
		t.Errorf("UpdatePlaylist = %+v, %v", pl2, err)
	}
	if _, err := st.AddTrackToPlaylist(pl.ID, "tr-1"); err != nil {
		t.Errorf("AddTrackToPlaylist: %v", err)
	}
	if _, err := st.AddTrackToPlaylist(pl.ID, "tr-2"); err != nil {
		t.Errorf("AddTrackToPlaylist second: %v", err)
	}
	gotPl, gotTracks, err := st.GetPlaylist(pl.ID)
	if err != nil || gotPl.TrackCount != 2 || len(gotTracks) != 2 {
		t.Errorf("GetPlaylist = %+v, %d tracks, %v", gotPl, len(gotTracks), err)
	}
	if pls := st.ListPlaylists(); len(pls) != 1 || pls[0].TrackCount != 2 {
		t.Errorf("ListPlaylists = %+v", pls)
	}
	if after, err := st.RemoveTrackFromPlaylist(pl.ID, "tr-1"); err != nil || after.TrackCount != 1 {
		t.Errorf("RemoveTrackFromPlaylist = %+v, %v", after, err)
	}
	if err := st.DeletePlaylist(pl.ID); err != nil {
		t.Errorf("DeletePlaylist: %v", err)
	}

	// Starring.
	if err := st.StarTrack("alice", "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("StarTrack missing = %v", err)
	}
	if err := st.StarTrack("alice", "tr-1"); err != nil {
		t.Errorf("StarTrack: %v", err)
	}
	if !st.IsTrackStarred("Alice", "tr-1") {
		t.Error("star should be case-insensitive by username")
	}
	if st.IsTrackStarred("bob", "tr-1") {
		t.Error("other users should not see alice's star")
	}
	if starred := st.ListStarredTracks("alice"); len(starred) != 1 || starred[0].ID != "tr-1" {
		t.Errorf("ListStarredTracks = %+v", starred)
	}
	if err := st.UnstarTrack("alice", "tr-1"); err != nil {
		t.Errorf("UnstarTrack: %v", err)
	}
	if st.IsTrackStarred("alice", "tr-1") {
		t.Error("track should be unstarred")
	}

	// Play history.
	if err := st.RecordPlay("alice", "missing", now); !errors.Is(err, ErrNotFound) {
		t.Errorf("RecordPlay missing = %v", err)
	}
	base := time.Now()
	_ = st.RecordPlay("alice", "tr-1", base.Add(-3*time.Hour))
	_ = st.RecordPlay("alice", "tr-2", base.Add(-2*time.Hour))
	_ = st.RecordPlay("alice", "tr-1", base.Add(-1*time.Hour))
	_ = st.RecordPlay("bob", "tr-3", base)
	history := st.ListPlayHistory("alice", 0)
	if len(history) != 3 {
		t.Fatalf("ListPlayHistory = %d, want 3", len(history))
	}
	if history[0].TrackID != "tr-1" {
		t.Errorf("most recent history = %+v", history[0])
	}
	if limited := st.ListPlayHistory("alice", 1); len(limited) != 1 {
		t.Errorf("ListPlayHistory limit = %d", len(limited))
	}
	recent := st.ListRecentTracks("alice", 10)
	if len(recent) != 2 || recent[0].ID != "tr-1" {
		t.Errorf("ListRecentTracks = %+v", recent)
	}
	frequent := st.ListFrequentTracks("alice", 10)
	if len(frequent) != 2 || frequent[0].ID != "tr-1" || frequent[0].PlayCount != 2 {
		t.Errorf("ListFrequentTracks = %+v", frequent)
	}

	// Users.
	if _, err := st.GetUser("missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetUser missing = %v", err)
	}
	if _, err := st.SaveUser(model.User{Username: "  "}); err == nil {
		t.Error("SaveUser empty username should fail")
	}
	if err := st.DeleteUser("missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("DeleteUser missing = %v", err)
	}
	u, err := st.SaveUser(model.User{Username: "Alice", Password: "pw", Role: "weird"})
	if err != nil {
		t.Fatalf("SaveUser: %v", err)
	}
	if u.Role != model.RoleListener {
		t.Errorf("unknown role should default to listener, got %q", u.Role)
	}
	// Updating with empty password preserves the old one.
	u2, err := st.SaveUser(model.User{Username: "alice", Role: model.RoleAdmin})
	if err != nil || u2.Password != "pw" || u2.Role != model.RoleAdmin {
		t.Errorf("SaveUser update = %+v, %v", u2, err)
	}
	if u2.Masked().Password == "pw" {
		t.Error("Masked() must hide password")
	}
	if users := st.ListUsers(); len(users) != 1 || !strings.EqualFold(users[0].Username, "Alice") {
		t.Errorf("ListUsers = %+v", users)
	}
	if err := st.DeleteUser("ALICE"); err != nil {
		t.Errorf("DeleteUser: %v", err)
	}
	if len(st.ListUsers()) != 0 {
		t.Errorf("user should be deleted")
	}

	// Deleting a source removes its tracks.
	if err := st.DeleteSource(src.ID); err != nil {
		t.Errorf("DeleteSource: %v", err)
	}
	if tc, _, _, sc := st.Counts(); tc != 0 || sc != 0 {
		t.Errorf("Counts after source delete = tracks:%d sources:%d", tc, sc)
	}
	if err := st.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

func TestJSONStoreContract(t *testing.T) {
	st, err := NewJSONStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runStoreContract(t, st)
}

func TestSQLiteStoreContract(t *testing.T) {
	st, err := NewSQLiteStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runStoreContract(t, st)
}
