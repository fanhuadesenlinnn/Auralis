package store

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"openmusic/server/internal/model"
)

func TestTraditionalToSimplifiedCanonicalKey(t *testing.T) {
	cases := []struct {
		name    string
		a1, t1  string
		a2, t2  string
		wantEq  bool
	}{
		{
			name:   "Li Ronghao trad vs simp",
			a1:     "李榮浩",
			t1:     "麻雀",
			a2:     "李荣浩",
			t2:     "麻雀",
			wantEq: true,
		},
		{
			name:   "Hanbaohuang trad vs simp",
			a1:     "漢堡黃",
			t1:     "濫俗的歌",
			a2:     "汉堡黄",
			t2:     "滥俗的歌",
			wantEq: true,
		},
		{
			name:   "Different artist same title",
			a1:     "陳一發兒",
			t1:     "成都",
			a2:     "赵雷",
			t2:     "成都",
			wantEq: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k1 := CanonicalTrackKey(tc.a1, tc.t1)
			k2 := CanonicalTrackKey(tc.a2, tc.t2)
			if k1 == "" || k2 == "" {
				t.Fatalf("expected non-empty keys, got k1=%q k2=%q", k1, k2)
			}
			if (k1 == k2) != tc.wantEq {
				t.Fatalf("CanonicalTrackKey(%q,%q)=%q vs (%q,%q)=%q, wantEq=%v",
					tc.a1, tc.t1, k1, tc.a2, tc.t2, k2, tc.wantEq)
			}
		})
	}
}

func runRebindMissingAndDownloadQueueTests(t *testing.T, st Store) {
	t.Helper()
	now := time.Now()

	src, err := st.SaveSource(model.Source{
		Name: "Local", Type: model.SourceLocal, Path: "/music", Enabled: true,
	})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}

	// Insert Simplified local library tracks.
	localTracks := []model.Track{
		{
			ID: "tr-maque", Title: "麻雀", Artist: "李荣浩", ArtistID: "ar-lrh",
			Album: "麻雀", AlbumID: "al-mq", Duration: 252,
			SourceID: src.ID, SourceType: model.SourceLocal, Location: "/music/maque.flac",
			AddedAt: now, ModifiedAt: now,
		},
		{
			ID: "tr-lansu", Title: "滥俗的歌", Artist: "汉堡黄", ArtistID: "ar-hbh",
			Album: "滥俗的歌", AlbumID: "al-ls", Duration: 224,
			SourceID: src.ID, SourceType: model.SourceLocal, Location: "/music/lansu.flac",
			AddedAt: now, ModifiedAt: now,
		},
		{
			ID: "tr-chengdu-zl", Title: "成都", Artist: "赵雷", ArtistID: "ar-zl",
			Album: "无法长大", AlbumID: "al-wfzd", Duration: 328,
			SourceID: src.ID, SourceType: model.SourceLocal, Location: "/music/chengdu.flac",
			AddedAt: now, ModifiedAt: now,
		},
	}
	for _, tr := range localTracks {
		if err := st.UpsertTrack(tr); err != nil {
			t.Fatalf("UpsertTrack(%s): %v", tr.ID, err)
		}
	}

	pl, err := st.CreatePlaylist("T2S Rebind", "")
	if err != nil {
		t.Fatalf("CreatePlaylist: %v", err)
	}
	snapshots := []model.TrackSnapshot{
		{TrackID: "imp-1", Title: "麻雀", Artist: "李榮浩", Duration: 252, SourceType: string(model.SourceOnline)},
		{TrackID: "imp-2", Title: "濫俗的歌", Artist: "漢堡黃", Duration: 224, SourceType: string(model.SourceOnline)},
		{TrackID: "imp-3", Title: "成都", Artist: "陳一發兒", Duration: 310, SourceType: string(model.SourceOnline)},
	}
	for _, snap := range snapshots {
		if _, err := st.AddTrackSnapshotToPlaylist(pl.ID, snap); err != nil {
			t.Fatalf("AddTrackSnapshotToPlaylist(%s): %v", snap.TrackID, err)
		}
	}

	rebound, err := st.RebindMissingPlaylistTracks(pl.ID)
	if err != nil {
		t.Fatalf("RebindMissingPlaylistTracks: %v", err)
	}
	if rebound != 2 {
		t.Fatalf("expected 2 rebound tracks (T->S matches), got %d", rebound)
	}

	_, plTracks, err := st.GetPlaylist(pl.ID)
	if err != nil {
		t.Fatalf("GetPlaylist: %v", err)
	}
	if len(plTracks) != 3 {
		t.Fatalf("expected 3 tracks in playlist, got %d", len(plTracks))
	}
	if plTracks[0].ID != "tr-maque" || plTracks[0].Unavailable {
		t.Fatalf("slot 0 expected tr-maque available, got %+v", plTracks[0])
	}
	if plTracks[1].ID != "tr-lansu" || plTracks[1].Unavailable {
		t.Fatalf("slot 1 expected tr-lansu available, got %+v", plTracks[1])
	}
	if plTracks[2].ID != "imp-3" || !plTracks[2].Unavailable {
		t.Fatalf("slot 2 (陳一發兒/成都) must NOT bind to 赵雷/成都, got %+v", plTracks[2])
	}

	// Test DownloadJob ReplaceTrackID / ReplacePlaylistID + >100 pending jobs + status summary.
	for i := 0; i < 120; i++ {
		job := model.DownloadJob{
			ID:                fmt.Sprintf("dl-q-%03d", i),
			Title:             fmt.Sprintf("Song %d", i),
			Artist:            "Artist",
			Status:            "queued",
			ReplaceTrackID:    fmt.Sprintf("imp-%d", i),
			ReplacePlaylistID: pl.ID,
			CreatedAt:         now.Add(time.Duration(i) * time.Millisecond),
			UpdatedAt:         now.Add(time.Duration(i) * time.Millisecond),
		}
		if _, err := st.SaveDownloadJob(job); err != nil {
			t.Fatalf("SaveDownloadJob queued %d: %v", i, err)
		}
	}
	extraJobs := []model.DownloadJob{
		{ID: "dl-act-1", Title: "Active 1", Artist: "A", Status: "downloading", CreatedAt: now, UpdatedAt: now},
		{ID: "dl-act-2", Title: "Active 2", Artist: "A", Status: "searching", CreatedAt: now, UpdatedAt: now},
		{ID: "dl-done-1", Title: "Done 1", Artist: "A", Status: "done", CreatedAt: now, UpdatedAt: now},
		{ID: "dl-fail-1", Title: "Fail 1", Artist: "A", Status: "failed", CreatedAt: now, UpdatedAt: now},
		{ID: "dl-can-1", Title: "Canceled 1", Artist: "A", Status: "canceled", CreatedAt: now, UpdatedAt: now},
	}
	for _, j := range extraJobs {
		if _, err := st.SaveDownloadJob(j); err != nil {
			t.Fatalf("SaveDownloadJob(%s): %v", j.ID, err)
		}
	}

	gotJob, err := st.GetDownloadJob("dl-q-042")
	if err != nil {
		t.Fatalf("GetDownloadJob: %v", err)
	}
	if gotJob.ReplaceTrackID != "imp-42" || gotJob.ReplacePlaylistID != pl.ID {
		t.Fatalf("ReplaceTrackID/ReplacePlaylistID not persisted: got (%q, %q)", gotJob.ReplaceTrackID, gotJob.ReplacePlaylistID)
	}

	pending := st.ListPendingDownloadJobs()
	if len(pending) != 122 {
		t.Fatalf("ListPendingDownloadJobs expected 122 (>100 queued+active), got %d", len(pending))
	}

	summary := st.CountDownloadJobsByStatus()
	if summary.Total != 125 || summary.Queued != 120 || summary.Active != 2 || summary.Done != 1 || summary.Failed != 1 || summary.Canceled != 1 {
		t.Fatalf("unexpected DownloadJobSummary: %+v", summary)
	}
}

func TestRebindMissingAndDownloadQueue_JSONStore(t *testing.T) {
	st, err := NewJSONStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewJSONStore: %v", err)
	}
	defer st.Close()
	runRebindMissingAndDownloadQueueTests(t, st)
}

func TestRebindMissingAndDownloadQueue_SQLiteStore(t *testing.T) {
	st, err := NewSQLiteStore(filepath.Join(t.TempDir(), "auralis.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer st.Close()
	runRebindMissingAndDownloadQueueTests(t, st)
}

func TestTraditionalToSimplifiedKangxiAndPhrases(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"故鄕", "故乡"},
		{"烱烱有神", "炯炯有神"},
		{"一絲不茍", "一丝不苟"},
		{"山峯與麪條", "山峰与面条"},
		{"姫與敎敍衞黒", "姬与教叙卫黑"},
		{"爲眞啓羣裏綫衆喫牀説閱黃", "为真启群里线众吃床说阅黄"},
		{"這裏以後乾杯頭發怎麽樣", "这里以后干杯头发怎么样"},
		{"皇后大道東", "皇后大道东"},
		{"乾坤一擲", "乾坤一掷"},
		{"乾隆皇帝", "乾隆皇帝"},
		{"Pure ASCII 123", "Pure ASCII 123"},
	}
	for _, tc := range cases {
		if got := TraditionalToSimplified(tc.in); got != tc.want {
			t.Errorf("TraditionalToSimplified(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := NormalizeSearchText("故鄕"); got != "故乡" {
		t.Fatalf("NormalizeSearchText('故鄕') = %q, want '故乡'", got)
	}
}

func TestConvertLyricsToSimplifiedPreservesTimestampsHeadersAndJapanese(t *testing.T) {
	raw := "[ti:故鄕]\n[ar:張學友]\n[offset:+500]\n" +
		"[00:05.00]這裏是故鄕的雲\n" +
		"[00:10.50]<00:10.50>乾<00:10.90>杯<00:11.20>以後\n" +
		"[00:15.00]乾坤未定 皇后大道東\n" +
		"[00:20.00]君の知らない物語\n" +
		"[00:20.00]你不知道的故事 濫俗的歌\n" +
		"[00:25.00]カタカナと漢字の國\n"

	got := ConvertLyricsToSimplified(raw)
	want := "[ti:故鄕]\n[ar:張學友]\n[offset:+500]\n" +
		"[00:05.00]这里是故乡的云\n" +
		"[00:10.50]<00:10.50>干<00:10.90>杯<00:11.20>以后\n" +
		"[00:15.00]乾坤未定 皇后大道东\n" +
		"[00:20.00]君の知らない物語\n" +
		"[00:20.00]你不知道的故事 滥俗的歌\n" +
		"[00:25.00]カタカナと漢字の國\n"

	if got != want {
		t.Fatalf("ConvertLyricsToSimplified mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}
