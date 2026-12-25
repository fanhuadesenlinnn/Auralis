package api

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openmusic/server/internal/config"
	"openmusic/server/internal/metadata"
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

func TestGenreFacetsCoverIDsSubLabelsAndNormalizedFilter(t *testing.T) {
	mux, st, _ := newTestAPI(t)
	now := time.Now()

	tracks := []model.Track{
		{ID: "tr-1", Title: "Song 1", Artist: "A1", ArtistID: "ar-1", Album: "Alb1", AlbumID: "al-1", Genre: "Pop", HasCover: true, SourceID: "src-1", AddedAt: now, ModifiedAt: now},
		{ID: "tr-2", Title: "Song 2", Artist: "A2", ArtistID: "ar-2", Album: "Alb1", AlbumID: "al-1", Genre: "Indie Pop", HasCover: true, SourceID: "src-1", AddedAt: now, ModifiedAt: now},
		{ID: "tr-3", Title: "Song 3", Artist: "A3", ArtistID: "ar-3", Album: "Alb2", AlbumID: "al-2", Genre: "Synthpop", HasCover: true, SourceID: "src-1", AddedAt: now, ModifiedAt: now},
		{ID: "tr-4", Title: "Song 4", Artist: "A4", ArtistID: "ar-4", Album: "Alb3", AlbumID: "al-3", Genre: "流行", HasCover: true, SourceID: "src-1", AddedAt: now, ModifiedAt: now},
		{ID: "tr-5", Title: "Song 5", Artist: "A5", ArtistID: "ar-5", Album: "Alb4", AlbumID: "al-4", Genre: "Pop", HasCover: true, SourceID: "src-1", AddedAt: now, ModifiedAt: now},
		{ID: "tr-6", Title: "Song 6", Artist: "A6", ArtistID: "ar-6", Album: "Alb5", AlbumID: "al-5", Genre: "Pop", HasCover: true, SourceID: "src-1", AddedAt: now, ModifiedAt: now},
		{ID: "tr-dirty", Title: "Dirty", Artist: "K", ArtistID: "ar-k", Album: "Bad", AlbumID: "al-bad", Genre: "kuwo", HasCover: true, SourceID: "src-1", AddedAt: now, ModifiedAt: now},
		{ID: "tr-mando", Title: "Mando", Artist: "Jay", ArtistID: "ar-j", Album: "YHM", AlbumID: "al-j", Genre: "Mandopop", HasCover: true, SourceID: "src-1", AddedAt: now, ModifiedAt: now},
	}
	if err := st.ReplaceSourceTracks("src-1", tracks); err != nil {
		t.Fatal(err)
	}
	// Star tr-6 so it is preferred first in CoverIDs for "流行"
	_ = st.StarTrack("admin", "tr-6")

	rec := doJSON(t, mux, http.MethodGet, "/api/search/facets", "", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/search/facets status = %d", rec.Code)
	}
	var facets SearchFacets
	if err := json.Unmarshal(rec.Body.Bytes(), &facets); err != nil {
		t.Fatal(err)
	}
	if len(facets.Genres) != 2 {
		t.Fatalf("expected 2 clean genres (流行, 华语流行), got %+v", facets.Genres)
	}
	popFacet := facets.Genres[0]
	if popFacet.Value != "流行" || popFacet.Count != 6 || popFacet.SubLabel != "POP" {
		t.Fatalf("unexpected pop facet: %+v", popFacet)
	}
	if len(popFacet.CoverIDs) != 4 {
		t.Fatalf("expected 4 distinct-album coverIds, got %+v", popFacet.CoverIDs)
	}
	if popFacet.CoverIDs[0] != "tr-6" {
		t.Fatalf("expected starred track tr-6 first in coverIds, got %+v", popFacet.CoverIDs)
	}
	// Ensure al-1 is not duplicated across tr-1 and tr-2
	hasTr1, hasTr2 := false, false
	for _, cid := range popFacet.CoverIDs {
		if cid == "tr-1" {
			hasTr1 = true
		}
		if cid == "tr-2" {
			hasTr2 = true
		}
	}
	if hasTr1 && hasTr2 {
		t.Fatalf("expected distinct albums in coverIds, got both tr-1 and tr-2: %+v", popFacet.CoverIDs)
	}

	// Filtering by canonical Chinese genre matches legacy English "Pop"/"Indie Pop"/"Synthpop" rows.
	rec = doJSON(t, mux, http.MethodGet, "/api/search?genre=%E6%B5%81%E8%A1%8C", "", "", "")
	var resp UnifiedSearchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Tracks) != 6 {
		t.Fatalf("expected 6 tracks matching 流行, got %d", len(resp.Tracks))
	}
}

func TestCleanupGenresSummaryAndEnrichAll(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.NewJSONStore(tmp)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataDir: tmp, AdminUser: "admin", APIAuthEnabled: false}
	srv := NewServer(cfg, st, nil)
	defer srv.Close()

	// Mock iTunes enricher returning album, albumArtist, genre, trackNumber, discNumber
	itunesSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"resultCount": 1,
			"results": []map[string]any{{
				"trackName":            "晴天",
				"artistName":           "周杰伦",
				"collectionName":       "叶惠美",
				"collectionArtistName": "Jay Chou",
				"primaryGenreName":     "Mandopop",
				"releaseDate":          "2003-07-31T00:00:00Z",
				"trackNumber":          3,
				"discNumber":           1,
			}},
		})
	}))
	defer itunesSrv.Close()
	srv.Enricher = &metadata.Enricher{BaseURL: itunesSrv.URL, HTTPClient: itunesSrv.Client(), Countries: []string{"cn"}}

	origNE := neteaseLyricsFetcher
	defer func() { neteaseLyricsFetcher = origNE }()
	neteaseLyricsFetcher = func(ctx context.Context, client *http.Client, title, artist, album string, duration int) (string, error) {
		return "[00:01.00]故事的小黄花\n[00:05.00]从出生那年就飘着\n", nil
	}

	// Create cache dirs with sample files to test storage summary & orphan cleanup.
	customDir := filepath.Join(tmp, "custom_covers")
	_ = os.MkdirAll(customDir, 0o755)
	_ = os.WriteFile(filepath.Join(customDir, "orphan.jpg"), make([]byte, 2048), 0o644)
	_ = os.MkdirAll(filepath.Join(tmp, "cover_cache"), 0o755)
	_ = os.WriteFile(filepath.Join(tmp, "cover_cache", "c1.jpg"), make([]byte, 1024), 0o644)

	now := time.Now()
	err = st.ReplaceSourceTracks("src-1", []model.Track{
		{ID: "tr-clean", Title: "晴天", Artist: "周杰伦", ArtistID: "ar-1", Genre: "kuwo", HasCover: true, ReplayGainTrack: -5.2, SourceID: "src-1", AddedAt: now, ModifiedAt: now},
		{ID: "tr-norm", Title: "Rock Song", Artist: "Band", ArtistID: "ar-2", Album: "Alb", AlbumID: "al-2", Genre: "Classic Rock", HasCover: true, HasLyrics: true, SourceID: "src-1", AddedAt: now, ModifiedAt: now},
	})
	if err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	// 1. Summary reflects dirtyGenres, missingGenres, replayGainCount, and storage sizes.
	rec := doJSON(t, mux, http.MethodGet, "/api/library/maintenance/summary", "", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("summary status = %d", rec.Code)
	}
	var sum map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &sum); err != nil {
		t.Fatal(err)
	}
	if sum["dirtyGenres"].(float64) != 1 || sum["missingGenres"].(float64) != 0 || sum["replayGainCount"].(float64) != 1 {
		t.Fatalf("unexpected summary counts: %+v", sum)
	}
	storage := sum["storage"].(map[string]any)
	if storage["customCoversBytes"].(float64) != 2048 || storage["coverCacheBytes"].(float64) != 1024 {
		t.Fatalf("unexpected storage bytes: %+v", storage)
	}

	// 2. POST /api/library/cleanup-genres purges "kuwo" and normalizes "Classic Rock" -> "摇滚".
	rec = doJSON(t, mux, http.MethodPost, "/api/library/cleanup-genres", "{}", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("cleanup-genres status = %d body=%s", rec.Code, rec.Body.String())
	}
	var cleanResp struct {
		OK         bool `json:"ok"`
		Cleaned    int  `json:"cleaned"`
		Normalized int  `json:"normalized"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cleanResp); err != nil {
		t.Fatal(err)
	}
	if !cleanResp.OK || cleanResp.Cleaned != 1 || cleanResp.Normalized != 1 {
		t.Fatalf("unexpected cleanup response: %+v", cleanResp)
	}
	trClean, _ := st.GetTrack("tr-clean")
	trNorm, _ := st.GetTrack("tr-norm")
	if trClean.Genre != "" || trNorm.Genre != "摇滚" {
		t.Fatalf("post-cleanup genres = %q / %q", trClean.Genre, trNorm.Genre)
	}

	// 3. POST /api/library/enrich-all runs albums/genres -> lyrics -> cleanOrphans sequentially.
	rec = doJSON(t, mux, http.MethodPost, "/api/library/enrich-all", `{"albums":true,"genres":true,"covers":false,"lyrics":true,"cleanOrphans":true}`, "", "")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("enrich-all status = %d body=%s", rec.Code, rec.Body.String())
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap := srv.getMaintRunner().snapshot()
		if !snap.Running {
			if snap.Kind != "enrich_all" || snap.PhaseLabel == "" {
				t.Fatalf("unexpected final task snapshot: %+v", snap)
			}
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if srv.getMaintRunner().snapshot().Running {
		t.Fatalf("enrich-all did not finish in time")
	}
	trEnriched, _ := st.GetTrack("tr-clean")
	if trEnriched.Album != "叶惠美" || trEnriched.Genre != "华语流行" || trEnriched.TrackNumber != 3 || !trEnriched.HasLyrics {
		t.Fatalf("unexpected enriched track: %+v", trEnriched)
	}
	if _, err := os.Stat(filepath.Join(customDir, "orphan.jpg")); !os.IsNotExist(err) {
		t.Fatalf("expected orphan cover to be deleted")
	}
}

func TestNormalizeCoverForSaveOversizedPNG(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.NewJSONStore(tmp)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(config.Config{DataDir: tmp}, st, nil)
	defer srv.Close()

	// Build an oversized 1400x700 PNG (aspect ratio 2:1)
	img := image.NewRGBA(image.Rect(0, 0, 1400, 700))
	for y := 0; y < 700; y++ {
		for x := 0; x < 1400; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 120, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}

	savedPath, err := srv.saveCustomCoverFile("big-track", pngBuf.Bytes(), ".png")
	if err != nil {
		t.Fatalf("saveCustomCoverFile: %v", err)
	}
	if filepath.Ext(savedPath) != ".jpg" {
		t.Fatalf("expected oversized PNG to be saved as .jpg, got %s", savedPath)
	}
	savedBytes, err := os.ReadFile(savedPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(savedBytes))
	if err != nil {
		t.Fatalf("decode saved cover: %v", err)
	}
	if format != "jpeg" || cfg.Width != 1000 || cfg.Height != 500 {
		t.Fatalf("expected 1000x500 jpeg, got %dx%d %s", cfg.Width, cfg.Height, format)
	}

	// Small valid PNG (< 1000px & < 350KB) stays untouched.
	small := image.NewRGBA(image.Rect(0, 0, 100, 100))
	var smallBuf bytes.Buffer
	if err := png.Encode(&smallBuf, small); err != nil {
		t.Fatal(err)
	}
	smallPath, err := srv.saveCustomCoverFile("small-track", smallBuf.Bytes(), ".png")
	if err != nil {
		t.Fatalf("saveCustomCoverFile small: %v", err)
	}
	if filepath.Ext(smallPath) != ".png" {
		t.Fatalf("expected small PNG to stay .png, got %s", smallPath)
	}
}

func TestLyricsScriptParamAndOnlineCanonicalCacheKey(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.NewJSONStore(tmp)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(config.Config{DataDir: tmp, AdminUser: "admin", APIAuthEnabled: false}, st, nil)
	defer srv.Close()

	tradLRC := "[00:01.00]這裏有故鄉的風景\n[00:05.00]夢裡花落知多少\n"
	lrcPath := filepath.Join(tmp, "trad.lrc")
	if err := os.WriteFile(lrcPath, []byte(tradLRC), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := st.ReplaceSourceTracks("src-1", []model.Track{{
		ID: "tr-trad", Title: "風景", Artist: "歌手", ArtistID: "ar-1",
		SourceID: "src-1", SourceType: model.SourceLocal, LyricsPath: lrcPath, HasLyrics: true,
		AddedAt: now, ModifiedAt: now,
	}}); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	// Default (zh-hans) converts non-destructively.
	rec := doJSON(t, mux, http.MethodGet, "/api/lyrics/tr-trad", "", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("default lyrics status = %d", rec.Code)
	}
	var simpResp model.LyricsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &simpResp); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(simpResp.Raw, "风景") || !strings.Contains(simpResp.Raw, "这里") {
		t.Fatalf("expected simplified lyrics by default, got %q", simpResp.Raw)
	}

	// ?script=orig returns original Traditional untouched.
	rec = doJSON(t, mux, http.MethodGet, "/api/lyrics/tr-trad?script=orig", "", "", "")
	var origResp model.LyricsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &origResp); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(origResp.Raw, "風景") || !strings.Contains(origResp.Raw, "這裏") {
		t.Fatalf("expected original traditional lyrics for script=orig, got %q", origResp.Raw)
	}

	// Disk sidecar file must NOT have been mutated.
	onDisk, _ := os.ReadFile(lrcPath)
	if string(onDisk) != tradLRC {
		t.Fatalf("expected sidecar file untouched on disk, got %q", string(onDisk))
	}

	// Online lx: tracks share one canonical cache key across ephemeral tokens.
	origNE := neteaseLyricsFetcher
	defer func() { neteaseLyricsFetcher = origNE }()
	calls := 0
	neteaseLyricsFetcher = func(ctx context.Context, client *http.Client, title, artist, album string, duration int) (string, error) {
		calls++
		return "[00:02.00]晴天故事\n", nil
	}
	rec1 := doJSON(t, mux, http.MethodGet, "/api/lyrics/lx:lxs-1-abc?scrape=1&title=%E6%99%B4%E5%A4%A9&artist=%E5%91%A8%E6%9D%B0%E4%BC%A6", "", "", "")
	if rec1.Code != http.StatusOK {
		t.Fatalf("lx lyrics 1 status = %d", rec1.Code)
	}
	rec2 := doJSON(t, mux, http.MethodGet, "/api/lyrics/lx:lxs-2-xyz?scrape=1&title=%E6%99%B4%E5%A4%A9&artist=%E5%91%A8%E6%9D%B0%E4%BC%A6", "", "", "")
	if rec2.Code != http.StatusOK {
		t.Fatalf("lx lyrics 2 status = %d", rec2.Code)
	}
	if calls != 1 {
		t.Fatalf("expected second ephemeral lx token to hit canonical lyrics cache (calls=1), got %d", calls)
	}
	entries, _ := os.ReadDir(filepath.Join(tmp, "lyrics_cache"))
	if len(entries) != 1 {
		t.Fatalf("expected 1 canonical lyrics cache file, got %d", len(entries))
	}
}
