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

	// Audio lock persistence across UpsertTrack, SyncSourceTracks, and ReplaceSourceTracks.
	lockSrc, err := st.SaveSource(model.Source{Name: "LockLib", Type: model.SourceLocal, Path: "/lock", Enabled: true})
	if err != nil {
		t.Fatalf("SaveSource lockSrc: %v", err)
	}
	if err := st.UpsertTrack(model.Track{
		ID: "tr-lock-1", Title: "Locked Song", Artist: "Artist", ArtistID: "ar-l",
		Album: "Alb", AlbumID: "al-l", SourceID: lockSrc.ID, SourceType: model.SourceLocal,
		Location: "/lock/song.flac", AddedAt: now, ModifiedAt: now,
	}); err != nil {
		t.Fatalf("UpsertTrack lock: %v", err)
	}
	if err := st.SetTrackAudioLocked("missing-track", true); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetTrackAudioLocked missing = %v, want ErrNotFound", err)
	}
	if err := st.SetTrackAudioLocked("tr-lock-1", true); err != nil {
		t.Fatalf("SetTrackAudioLocked(true): %v", err)
	}
	gotLocked, err := st.GetTrack("tr-lock-1")
	if err != nil || !gotLocked.AudioLocked {
		t.Fatalf("expected AudioLocked=true, got %+v err=%v", gotLocked, err)
	}
	// Normal rescan UpsertTrack with AudioLocked=false must NOT wipe audio_locked=true.
	if err := st.UpsertTrack(model.Track{
		ID: "tr-lock-1", Title: "Locked Song Rescanned", Artist: "Artist", ArtistID: "ar-l",
		Album: "Alb", AlbumID: "al-l", SourceID: lockSrc.ID, SourceType: model.SourceLocal,
		Location: "/lock/song.flac", AudioLocked: false, ModifiedAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatalf("UpsertTrack rescan: %v", err)
	}
	if trAfter, err := st.GetTrack("tr-lock-1"); err != nil || !trAfter.AudioLocked || trAfter.Title != "Locked Song Rescanned" {
		t.Errorf("UpsertTrack wiped audio_locked: %+v err=%v", trAfter, err)
	}
	// SyncSourceTracks must also preserve audio_locked=true.
	if err := st.SyncSourceTracks(lockSrc.ID, []model.Track{{
		ID: "tr-lock-1", Title: "Locked Song Synced", Artist: "Artist", ArtistID: "ar-l",
		Album: "Alb", AlbumID: "al-l", SourceID: lockSrc.ID, SourceType: model.SourceLocal,
		Location: "/lock/song.flac", AudioLocked: false, ModifiedAt: now.Add(2 * time.Minute),
	}}); err != nil {
		t.Fatalf("SyncSourceTracks: %v", err)
	}
	if trAfter, err := st.GetTrack("tr-lock-1"); err != nil || !trAfter.AudioLocked {
		t.Errorf("SyncSourceTracks wiped audio_locked: %+v err=%v", trAfter, err)
	}
	// ReplaceSourceTracks must also preserve audio_locked=true.
	if err := st.ReplaceSourceTracks(lockSrc.ID, []model.Track{{
		ID: "tr-lock-1", Title: "Locked Song Replaced", Artist: "Artist", ArtistID: "ar-l",
		Album: "Alb", AlbumID: "al-l", SourceID: lockSrc.ID, SourceType: model.SourceLocal,
		Location: "/lock/song.flac", AudioLocked: false, ModifiedAt: now.Add(3 * time.Minute),
	}}); err != nil {
		t.Fatalf("ReplaceSourceTracks: %v", err)
	}
	if trAfter, err := st.GetTrack("tr-lock-1"); err != nil || !trAfter.AudioLocked {
		t.Errorf("ReplaceSourceTracks wiped audio_locked: %+v err=%v", trAfter, err)
	}
	// Explicit unlock must clear audio_locked.
	if err := st.SetTrackAudioLocked("tr-lock-1", false); err != nil {
		t.Fatalf("SetTrackAudioLocked(false): %v", err)
	}
	if trAfter, err := st.GetTrack("tr-lock-1"); err != nil || trAfter.AudioLocked {
		t.Errorf("expected AudioLocked=false after explicit unlock, got %+v err=%v", trAfter, err)
	}

	// UpgradeSafetyConfig defaults & update.
	defCfg := st.GetUpgradeSafetyConfig()
	if !defCfg.FingerprintGate || !defCfg.SpectralGate || !defCfg.DefectGate || !defCfg.BackupEnabled || defCfg.BackupRetentionDays != 14 || defCfg.BackupMaxMB != 2048 {
		t.Errorf("unexpected default UpgradeSafetyConfig: %+v", defCfg)
	}
	customCfg := model.UpgradeSafetyConfig{
		FingerprintGate:     false,
		SpectralGate:        true,
		DefectGate:          false,
		BackupEnabled:       true,
		BackupRetentionDays: 7,
		BackupMaxMB:         512,
	}
	if err := st.SetUpgradeSafetyConfig(customCfg); err != nil {
		t.Fatalf("SetUpgradeSafetyConfig: %v", err)
	}
	if gotCfg := st.GetUpgradeSafetyConfig(); gotCfg != customCfg {
		t.Errorf("GetUpgradeSafetyConfig = %+v, want %+v", gotCfg, customCfg)
	}

	// UpgradeBackup CRUD & pruning by age and byte budget.
	if _, ok := st.GetUpgradeBackup("missing"); ok {
		t.Error("expected missing backup ok=false")
	}
	if err := st.MarkUpgradeBackupRestored("missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("MarkUpgradeBackupRestored missing = %v, want ErrNotFound", err)
	}
	if err := st.DeleteUpgradeBackup("missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("DeleteUpgradeBackup missing = %v, want ErrNotFound", err)
	}

	t0 := time.Now().UTC()
	bOld := model.UpgradeBackup{
		ID: "ub-old", TrackID: "tr-lock-1", OldTrackID: "tr-old-1", Title: "Song A", Artist: "Artist",
		OldSuffix: "mp3", OldBitRate: 320, OldSize: 500, OldLocation: "/lock/a.mp3",
		OldSourceID: lockSrc.ID, OldSourceType: model.SourceLocal,
		NewSuffix: "flac", NewBitRate: 1000, NewSize: 2500, BackupFile: "ub-old.mp3",
		FingerprintSim: 0.94, CutoffHz: 20500, QualityNote: "good", CreatedAt: t0.Add(-20 * 24 * time.Hour),
	}
	bMid := model.UpgradeBackup{
		ID: "ub-mid", TrackID: "tr-lock-1", OldTrackID: "tr-old-2", Title: "Song A", Artist: "Artist",
		OldSuffix: "m4a", OldBitRate: 256, OldSize: 600, OldLocation: "/lock/a.m4a",
		OldSourceID: lockSrc.ID, OldSourceType: model.SourceLocal,
		NewSuffix: "flac", NewBitRate: 1100, NewSize: 2800, BackupFile: "ub-mid.m4a",
		CreatedAt: t0.Add(-2 * 24 * time.Hour),
	}
	bNew := model.UpgradeBackup{
		ID: "ub-new", TrackID: "tr-lock-2", OldTrackID: "tr-old-3", Title: "Song B", Artist: "Artist",
		OldSuffix: "mp3", OldBitRate: 192, OldSize: 700, OldLocation: "/lock/b.mp3",
		OldSourceID: lockSrc.ID, OldSourceType: model.SourceLocal,
		NewSuffix: "flac", NewBitRate: 980, NewSize: 2100, BackupFile: "ub-new.mp3",
		CreatedAt: t0.Add(-1 * time.Hour),
	}
	for _, b := range []model.UpgradeBackup{bOld, bMid, bNew} {
		if err := st.SaveUpgradeBackup(b); err != nil {
			t.Fatalf("SaveUpgradeBackup(%s): %v", b.ID, err)
		}
	}
	if gotB, ok := st.GetUpgradeBackup("ub-old"); !ok || gotB.BackupFile != "ub-old.mp3" || gotB.CutoffHz != 20500 {
		t.Errorf("GetUpgradeBackup = %+v, ok=%v", gotB, ok)
	}
	if latest, ok := st.GetLatestUpgradeBackupForTrack("tr-lock-1"); !ok || latest.ID != "ub-mid" {
		t.Errorf("GetLatestUpgradeBackupForTrack = %+v, ok=%v, want ub-mid", latest, ok)
	}
	if allB := st.ListUpgradeBackups(0); len(allB) != 3 || allB[0].ID != "ub-new" || allB[2].ID != "ub-old" {
		t.Errorf("ListUpgradeBackups(0) = %+v", allB)
	}
	if top2 := st.ListUpgradeBackups(2); len(top2) != 2 || top2[0].ID != "ub-new" || top2[1].ID != "ub-mid" {
		t.Errorf("ListUpgradeBackups(2) = %+v", top2)
	}
	if err := st.MarkUpgradeBackupRestored("ub-mid"); err != nil {
		t.Fatalf("MarkUpgradeBackupRestored: %v", err)
	}
	if gotB, ok := st.GetUpgradeBackup("ub-mid"); !ok || !gotB.Restored {
		t.Errorf("expected ub-mid Restored=true, got %+v ok=%v", gotB, ok)
	}

	// Prune by maxAge (14 days) -> removes ub-old only; and maxBytes (1000) -> removes ub-mid (600+700=1300 > 1000 -> leaves ub-new 700).
	removedFiles, err := st.PruneUpgradeBackups(14*24*time.Hour, 1000)
	if err != nil {
		t.Fatalf("PruneUpgradeBackups: %v", err)
	}
	if len(removedFiles) != 2 {
		t.Fatalf("PruneUpgradeBackups removedFiles = %v, want 2 files (ub-old.mp3, ub-mid.m4a)", removedFiles)
	}
	if remaining := st.ListUpgradeBackups(0); len(remaining) != 1 || remaining[0].ID != "ub-new" {
		t.Errorf("remaining backups after prune = %+v, want only ub-new", remaining)
	}
	if err := st.DeleteUpgradeBackup("ub-new"); err != nil {
		t.Fatalf("DeleteUpgradeBackup: %v", err)
	}
	if len(st.ListUpgradeBackups(0)) != 0 {
		t.Errorf("expected 0 backups after delete")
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
