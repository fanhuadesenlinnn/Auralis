package store

import (
	"archive/zip"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"openmusic/server/internal/model"
)

func strPtr(s string) *string { return &s }
func intPtr(i int) *int       { return &i }

func TestStoreCurationSyncMultiArtistStatsJobsAndBackup(t *testing.T) {
	backends := []struct {
		name string
		new  func(t *testing.T) (Store, string)
	}{
		{"sqlite", func(t *testing.T) (Store, string) {
			dir := t.TempDir()
			st, err := NewSQLiteStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			return st, dir
		}},
		{"json", func(t *testing.T) (Store, string) {
			dir := t.TempDir()
			st, err := NewJSONStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			return st, dir
		}},
	}

	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			st, dir := b.new(t)
			defer st.Close()

			src, err := st.SaveSource(model.Source{
				Name: "Main", Type: model.SourceLocal, Path: "/music", Enabled: true,
			})
			if err != nil {
				t.Fatal(err)
			}

			t0 := time.Date(2024, 5, 1, 10, 0, 0, 0, time.UTC)
			t1 := time.Date(2025, 1, 1, 10, 0, 0, 0, time.UTC)

			// 1. Multi-artist + AlbumArtist + Duplicate tracks
			initial := []model.Track{
				{
					ID: "tr-a", Title: "Coral Sea", Artist: "Jay Chou feat. Lara",
					ArtistID: stableStoreID("ar", "jay chou feat. lara"),
					AlbumArtist: "Jay Chou", Album: "November's Chopin", AlbumID: "al-chopin",
					Duration: 240, BitRate: 1000, Suffix: "flac", SourceID: src.ID, SourceType: model.SourceLocal,
					Location: "/music/a.flac", AddedAt: t0, ModifiedAt: t0,
				},
				{
					ID: "tr-b", Title: "Coral Sea", Artist: "Jay Chou feat. Lara",
					ArtistID: stableStoreID("ar", "jay chou feat. lara"),
					AlbumArtist: "Jay Chou", Album: "November's Chopin", AlbumID: "al-chopin",
					Duration: 240, BitRate: 320, Suffix: "mp3", SourceID: src.ID, SourceType: model.SourceLocal,
					Location: "/music/b.mp3", AddedAt: t0, ModifiedAt: t0,
				},
				{
					ID: "tr-c", Title: "Nocturne", Artist: "Jay Chou",
					ArtistID: stableStoreID("ar", "jay chou"),
					AlbumArtist: "Jay Chou", Album: "November's Chopin", AlbumID: "al-chopin",
					Duration: 220, BitRate: 320, Suffix: "mp3", SourceID: src.ID, SourceType: model.SourceLocal,
					Location: "/music/c.mp3", AddedAt: t0, ModifiedAt: t0,
				},
				{
					ID: "tr-stale", Title: "Old Track", Artist: "Alpha / Beta",
					ArtistID: stableStoreID("ar", "alpha / beta"),
					Album: "Misc", AlbumID: "al-misc",
					Duration: 180, Suffix: "mp3", SourceID: src.ID, SourceType: model.SourceLocal,
					Location: "/music/stale.mp3", AddedAt: t0, ModifiedAt: t0,
				},
			}
			if err := st.SyncSourceTracks(src.ID, initial); err != nil {
				t.Fatalf("SyncSourceTracks initial: %v", err)
			}

			// Verify multi-artist splitting: Jay Chou, Lara, Alpha, Beta (4 distinct artists, NOT "Jay Chou feat. Lara" or "Alpha / Beta")
			artists := st.ListArtists("")
			if len(artists) != 4 {
				t.Fatalf("ListArtists len=%d, want 4: %+v", len(artists), artists)
			}
			jayID := stableStoreID("ar", "jay chou")
			ar, als, ats, err := st.GetArtist(jayID)
			if err != nil || ar.Name != "Jay Chou" || len(ats) != 3 || len(als) != 1 {
				t.Fatalf("GetArtist(Jay Chou) = %+v, albums=%d tracks=%d err=%v", ar, len(als), len(ats), err)
			}
			// Verify album uses AlbumArtist "Jay Chou" instead of "Various Artists"
			al, _, err := st.GetAlbum("al-chopin")
			if err != nil || al.Artist != "Jay Chou" {
				t.Fatalf("GetAlbum = %+v err=%v, want Artist=Jay Chou", al, err)
			}

			// 2. Duplicate tracks
			dups := st.ListDuplicateTracks()
			if len(dups) != 1 || len(dups[0]) != 2 || dups[0][0].ID != "tr-a" {
				t.Fatalf("ListDuplicateTracks = %+v, want 1 group with flac first", dups)
			}

			// 3. SaveTrackOverride survives SyncSourceTracks & preserves AddedAt, removes stale
			updated, err := st.SaveTrackOverride(model.TrackOverride{
				TrackID: "tr-c",
				Title:   strPtr("Nocturne (Remastered)"),
				Genre:   strPtr("Mandopop"),
				Year:    intPtr(2005),
			})
			if err != nil || updated.Title != "Nocturne (Remastered)" || updated.Genre != "Mandopop" || updated.Year != 2005 {
				t.Fatalf("SaveTrackOverride = %+v err=%v", updated, err)
			}
			// Sync again without tr-stale, with new AddedAt=t1 and original title on tr-c
			resync := []model.Track{initial[0], initial[1], initial[2]}
			resync[2].AddedAt = t1
			if err := st.SyncSourceTracks(src.ID, resync); err != nil {
				t.Fatalf("SyncSourceTracks resync: %v", err)
			}
			if _, err := st.GetTrack("tr-stale"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("expected tr-stale to be deleted on sync, got err=%v", err)
			}
			trC, err := st.GetTrack("tr-c")
			if err != nil {
				t.Fatalf("GetTrack(tr-c): %v", err)
			}
			if trC.Title != "Nocturne (Remastered)" || trC.Genre != "Mandopop" || trC.Year != 2005 {
				t.Fatalf("override did not survive SyncSourceTracks: %+v", trC)
			}
			if !trC.AddedAt.Equal(t0) {
				t.Fatalf("AddedAt not preserved on SyncSourceTracks: got %v want %v", trC.AddedAt, t0)
			}

			// 4. DeleteTrack
			if err := st.DeleteTrack("tr-b"); err != nil {
				t.Fatalf("DeleteTrack: %v", err)
			}
			if _, err := st.GetTrack("tr-b"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("expected tr-b deleted, got %v", err)
			}
			if err := st.DeleteTrack("missing"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("DeleteTrack missing = %v, want ErrNotFound", err)
			}

			// 5. ReorderPlaylistTracks
			pl, err := st.CreatePlaylist("Favs", "")
			if err != nil {
				t.Fatal(err)
			}
			_, _ = st.AddTrackToPlaylist(pl.ID, "tr-a")
			_, _ = st.AddTrackToPlaylist(pl.ID, "tr-c")
			reordered, err := st.ReorderPlaylistTracks(pl.ID, []string{"tr-c", "tr-a"})
			if err != nil || len(reordered.TrackIDs) != 2 || reordered.TrackIDs[0] != "tr-c" || reordered.TrackIDs[1] != "tr-a" {
				t.Fatalf("ReorderPlaylistTracks = %+v err=%v", reordered, err)
			}
			_, plTracks, err := st.GetPlaylist(pl.ID)
			if err != nil || len(plTracks) != 2 || plTracks[0].ID != "tr-c" {
				t.Fatalf("GetPlaylist after reorder = %+v err=%v", plTracks, err)
			}

			// 6. GetListeningStats
			now := time.Now()
			_ = st.RecordPlay("alice", "tr-a", now.Add(-2*time.Hour))
			_ = st.RecordPlay("alice", "tr-a", now.Add(-1*time.Hour))
			_ = st.RecordPlay("alice", "tr-c", now.AddDate(0, 0, -20)) // outside 7d, inside 30d
			stats7d := st.GetListeningStats("alice", "7d")
			if stats7d.TotalPlays != 2 || stats7d.TotalDuration != 480 || stats7d.UniqueTracks != 1 || len(stats7d.TopTracks) != 1 {
				t.Fatalf("stats7d = %+v", stats7d)
			}
			stats30d := st.GetListeningStats("alice", "30d")
			if stats30d.TotalPlays != 3 || stats30d.TotalDuration != 700 || stats30d.UniqueTracks != 2 || len(stats30d.TopArtists) < 1 || len(stats30d.TopAlbums) != 1 {
				t.Fatalf("stats30d = %+v", stats30d)
			}

			// 7. DownloadJobs CRUD
			job, err := st.SaveDownloadJob(model.DownloadJob{
				Title: "Coral Sea", Artist: "Jay Chou", Quality: "flac", SourceID: src.ID,
				Organize: true, SaveLyrics: true, Status: "queued",
			})
			if err != nil || job.ID == "" {
				t.Fatalf("SaveDownloadJob = %+v err=%v", job, err)
			}
			job.Status = "completed"
			job.Progress = 100
			job.BytesDone = 50000
			job.BytesTotal = 50000
			job, err = st.SaveDownloadJob(job)
			if err != nil || job.Status != "completed" || job.Progress != 100 {
				t.Fatalf("SaveDownloadJob update = %+v err=%v", job, err)
			}
			gotJob, err := st.GetDownloadJob(job.ID)
			if err != nil || gotJob.BytesDone != 50000 || !gotJob.Organize || !gotJob.SaveLyrics {
				t.Fatalf("GetDownloadJob = %+v err=%v", gotJob, err)
			}
			if jobs := st.ListDownloadJobs(10); len(jobs) != 1 {
				t.Fatalf("ListDownloadJobs = %+v", jobs)
			}
			if err := st.DeleteDownloadJob(job.ID); err != nil {
				t.Fatalf("DeleteDownloadJob: %v", err)
			}
			if _, err := st.GetDownloadJob(job.ID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetDownloadJob after delete = %v, want ErrNotFound", err)
			}

			// 8. BackupToFile
			backupPath := filepath.Join(dir, "backups", "backup.bin")
			if err := st.BackupToFile(backupPath); err != nil {
				t.Fatalf("BackupToFile: %v", err)
			}
			if b.name == "sqlite" {
				checkDB, err := sql.Open("sqlite", backupPath)
				if err != nil {
					t.Fatalf("open backup sqlite: %v", err)
				}
				var cnt int
				if err := checkDB.QueryRow(`SELECT COUNT(*) FROM tracks`).Scan(&cnt); err != nil || cnt != 2 {
					t.Fatalf("backup sqlite tracks count = %d err=%v, want 2", cnt, err)
				}
				_ = checkDB.Close()
			} else {
				zr, err := zip.OpenReader(backupPath)
				if err != nil {
					t.Fatalf("open backup zip: %v", err)
				}
				if len(zr.File) == 0 {
					t.Fatal("backup zip should contain json files")
				}
				_ = zr.Close()
			}
		})
	}
}

func TestSQLiteStoreConcurrentWALReadsAndWrites(t *testing.T) {
	st, err := NewSQLiteStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	src, err := st.SaveSource(model.Source{Name: "WAL", Type: model.SourceLocal, Path: "/wal", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	_ = st.SyncSourceTracks(src.ID, []model.Track{
		{ID: "tr-1", Title: "One", Artist: "A / B", ArtistID: "ar-ab", Album: "Al", AlbumID: "al-1", SourceID: src.ID, SourceType: model.SourceLocal, Location: "/1.mp3", AddedAt: now, ModifiedAt: now},
	})

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = st.ListTracks(model.TrackQuery{Query: "One"})
				_ = st.ListArtists("")
				_ = st.GetListeningStats("alice", "7d")
				if idx == 0 {
					_ = st.RecordPlay("alice", "tr-1", time.Now())
				}
			}
		}(i)
	}
	wg.Wait()
}
