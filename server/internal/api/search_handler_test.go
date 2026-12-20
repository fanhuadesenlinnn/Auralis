package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
)

func TestUnifiedSearchMultiTokenRankingLyricsAndFacets(t *testing.T) {
	mux, st, tmp := newTestAPI(t)
	now := time.Now()
	lrcPath := filepath.Join(tmp, "qingtian.lrc")
	if err := os.WriteFile(lrcPath, []byte("[00:01.00]故事的小黄花\n[00:05.00]从出生那年就飘着\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := st.ReplaceSourceTracks("src-1", []model.Track{
		{
			ID: "tr-qt", Title: "晴天", Artist: "周杰伦", ArtistID: "ar-jay",
			Album: "叶惠美", AlbumID: "al-yhm", Genre: "Pop", Year: 2003,
			Suffix: "flac", SourceID: "src-1", SourceType: model.SourceLocal,
			LyricsPath: lrcPath, HasLyrics: true, AddedAt: now, ModifiedAt: now,
		},
		{
			ID: "tr-yn", Title: "夜曲", Artist: "周杰伦", ArtistID: "ar-jay",
			Album: "十一月的萧邦", AlbumID: "al-xb", Genre: "Pop", Year: 2005,
			Suffix: "mp3", SourceID: "src-1", SourceType: model.SourceLocal,
			AddedAt: now, ModifiedAt: now,
		},
		{
			ID: "tr-caf", Title: "Café Del Mar", Artist: "Élodie", ArtistID: "ar-elodie",
			Album: "Sunset 2024", AlbumID: "al-sun", Genre: "Ambient", Year: 2024,
			Suffix: "flac", SourceID: "src-1", SourceType: model.SourceLocal,
			AddedAt: now, ModifiedAt: now,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreatePlaylist("周杰伦经典", "华语流行精选"); err != nil {
		t.Fatal(err)
	}
	// Record plays on 夜曲 so personalization ranks it above 晴天 when querying 周杰伦
	_ = st.RecordPlay("admin", "tr-yn", now)
	_ = st.RecordPlay("admin", "tr-yn", now)
	_ = st.StarTrack("admin", "tr-yn")

	// 1. Multi-token cross-field query: "周杰伦 晴天"
	rec := doJSON(t, mux, http.MethodGet, "/api/search?q=%E5%91%A8%E6%9D%B0%E4%BC%A6%20%E6%99%B4%E5%A4%A9", "", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("search status = %d", rec.Code)
	}
	var resp UnifiedSearchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Tracks) != 1 || resp.Tracks[0].ID != "tr-qt" {
		t.Fatalf("expected multi-token match tr-qt, got %+v", resp.Tracks)
	}

	// 2. Exact artist name query -> Artist Top Result + personalized Top Songs (tr-yn first) + Playlist hit
	rec = doJSON(t, mux, http.MethodGet, "/api/search?q=%E5%91%A8%E6%9D%B0%E4%BC%A6", "", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("artist search status = %d", rec.Code)
	}
	var artistResp UnifiedSearchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &artistResp); err != nil {
		t.Fatal(err)
	}
	if artistResp.TopResult == nil || artistResp.TopResult.Type != "artist" || artistResp.TopResult.Artist.ID != "ar-jay" {
		t.Fatalf("expected artist topResult, got %+v", artistResp.TopResult)
	}
	if len(artistResp.TopSongs) < 2 || artistResp.TopSongs[0].ID != "tr-yn" {
		t.Fatalf("expected starred/played tr-yn first in topSongs, got %+v", artistResp.TopSongs)
	}
	if len(artistResp.Playlists) != 1 || artistResp.Playlists[0].Name != "周杰伦经典" {
		t.Fatalf("expected playlist match, got %+v", artistResp.Playlists)
	}

	// 3. Diacritic folding: "cafe elodie" matches "Café Del Mar" by "Élodie"
	rec = doJSON(t, mux, http.MethodGet, "/api/search?q=cafe%20elodie", "", "", "")
	var foldResp UnifiedSearchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &foldResp); err != nil {
		t.Fatal(err)
	}
	if len(foldResp.Tracks) != 1 || foldResp.Tracks[0].ID != "tr-caf" {
		t.Fatalf("expected diacritic-folded match tr-caf, got %+v", foldResp.Tracks)
	}

	// 4. Local lyrics search: "小黄花" -> matches tr-qt with snippet
	rec = doJSON(t, mux, http.MethodGet, "/api/search?q=%E5%B0%8F%E9%BB%84%E8%8A%B1", "", "", "")
	var lrcResp UnifiedSearchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &lrcResp); err != nil {
		t.Fatal(err)
	}
	if len(lrcResp.LyricMatches) != 1 || lrcResp.LyricMatches[0].Track.ID != "tr-qt" {
		t.Fatalf("expected lyric match tr-qt, got %+v", lrcResp.LyricMatches)
	}

	// 5. Typo suggestion: "Elodi" -> suggests "Élodie"
	rec = doJSON(t, mux, http.MethodGet, "/api/search?q=Elodi", "", "", "")
	var typoResp UnifiedSearchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &typoResp); err != nil {
		t.Fatal(err)
	}
	if typoResp.Suggestion != "Élodie" {
		t.Fatalf("expected suggestion Élodie, got %q", typoResp.Suggestion)
	}

	// 6. Zero-query Browse facets + lossless filter
	rec = doJSON(t, mux, http.MethodGet, "/api/search", "", "", "")
	var browseResp UnifiedSearchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &browseResp); err != nil {
		t.Fatal(err)
	}
	if browseResp.Facets.LosslessCount != 2 || len(browseResp.Facets.Genres) < 2 {
		t.Fatalf("unexpected browse facets: %+v", browseResp.Facets)
	}

	// 7. SQLiteStore multi-token cross-field parity check
	sqlStore, err := store.NewSQLiteStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer sqlStore.Close()
	if err := sqlStore.ReplaceSourceTracks("src-1", st.ListTracks(model.TrackQuery{})); err != nil {
		t.Fatal(err)
	}
	sqlMatches := sqlStore.ListTracks(model.TrackQuery{Query: "周杰伦 晴天"})
	if len(sqlMatches) != 1 || sqlMatches[0].ID != "tr-qt" {
		t.Fatalf("expected sqlite multi-token match tr-qt, got %+v", sqlMatches)
	}
}
