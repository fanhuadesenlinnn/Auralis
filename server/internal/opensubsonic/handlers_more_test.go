package opensubsonic

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openmusic/server/internal/api"
	"openmusic/server/internal/config"
	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
	"openmusic/server/internal/webdav"
)

type subsonicTestEnv struct {
	mux *http.ServeMux
	st  store.Store
}

func newSubsonicTestEnv(t *testing.T) *subsonicTestEnv {
	t.Helper()
	tmp := t.TempDir()
	st, err := store.NewJSONStore(tmp)
	if err != nil {
		t.Fatal(err)
	}
	audioPath := filepath.Join(tmp, "song.mp3")
	payload := []byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	if err := os.WriteFile(audioPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	coverPath := filepath.Join(tmp, "cover.jpg")
	if err := os.WriteFile(coverPath, []byte("cover-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	lrcPath := filepath.Join(tmp, "song.lrc")
	if err := os.WriteFile(lrcPath, []byte("[00:01.00]Hello\n[00:03.00]World\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	_ = st.ReplaceSourceTracks("src-1", []model.Track{
		{
			ID: "tr-1", Title: "Blue Sky", Artist: "Aria", ArtistID: "ar-1",
			Album: "Horizons", AlbumID: "al-1", Genre: "Synthwave", Year: 2022, TrackNumber: 1, Suffix: "mp3",
			ContentType: "audio/mpeg", Size: int64(len(payload)), SourceID: "src-1",
			SourceType: model.SourceLocal, Location: audioPath,
			CoverPath: coverPath, HasCover: true, LyricsPath: lrcPath, HasLyrics: true,
			AddedAt: now, ModifiedAt: now,
		},
		{
			ID: "tr-2", Title: "Night Drive", Artist: "Aria", ArtistID: "ar-1",
			Album: "Horizons", AlbumID: "al-1", Genre: "Synthwave", Year: 2022, TrackNumber: 2, Suffix: "mp3",
			ContentType: "audio/mpeg", SourceID: "src-1", SourceType: model.SourceLocal,
			Location: audioPath, AddedAt: now, ModifiedAt: now,
		},
		{
			ID: "tr-3", Title: "Silent Echo", Artist: "Boreal", ArtistID: "ar-2",
			Album: "Zero Cover", AlbumID: "al-2", Genre: "Ambient", Year: 2020, TrackNumber: 1, Suffix: "mp3",
			ContentType: "audio/mpeg", SourceID: "src-1", SourceType: model.SourceLocal,
			Location: audioPath, AddedAt: now, ModifiedAt: now,
		},
	})

	cfg := config.Config{
		Version:       "0.1.0-test",
		AdminUser:     "admin",
		AdminPassword: "openmusic",
	}
	apiSrv := api.NewServer(cfg, st, webdav.NewClient())
	sub := NewHandler(cfg, st, apiSrv)
	mux := http.NewServeMux()
	sub.RegisterRoutes(mux)
	return &subsonicTestEnv{mux: mux, st: st}
}

func (e *subsonicTestEnv) get(t *testing.T, endpoint string, params url.Values) *httptest.ResponseRecorder {
	t.Helper()
	if params == nil {
		params = url.Values{}
	}
	if params.Get("u") == "" {
		params.Set("u", "admin")
		params.Set("p", "openmusic")
	}
	if params.Get("f") == "" {
		params.Set("f", "json")
	}
	req := httptest.NewRequest(http.MethodGet, "/rest/"+endpoint+".view?"+params.Encode(), nil)
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func TestOpenSubsonicExtraEndpoints(t *testing.T) {
	e := newSubsonicTestEnv(t)

	// License / folders.
	rec := e.get(t, "getLicense", nil)
	if !strings.Contains(rec.Body.String(), `"valid":true`) {
		t.Errorf("getLicense: %s", rec.Body.String())
	}
	rec = e.get(t, "getMusicFolders", url.Values{"f": {"xml"}})
	if !strings.Contains(rec.Body.String(), "musicFolder") {
		t.Errorf("getMusicFolders xml: %s", rec.Body.String())
	}

	// Artist / album / song / albumList2.
	if rec := e.get(t, "getArtist", url.Values{"id": {"ar-1"}}); !strings.Contains(rec.Body.String(), "Horizons") {
		t.Errorf("getArtist: %s", rec.Body.String())
	}
	if rec := e.get(t, "getArtist", nil); !strings.Contains(rec.Body.String(), `"code":10`) {
		t.Errorf("getArtist missing id: %s", rec.Body.String())
	}
	if rec := e.get(t, "getArtist", url.Values{"id": {"missing"}}); !strings.Contains(rec.Body.String(), `"code":70`) {
		t.Errorf("getArtist missing: %s", rec.Body.String())
	}
	if rec := e.get(t, "getArtist", url.Values{"id": {"ar-1"}, "f": {"xml"}}); !strings.Contains(rec.Body.String(), `<artist`) {
		t.Errorf("getArtist xml: %s", rec.Body.String())
	}
	if rec := e.get(t, "getAlbum", url.Values{"id": {"al-1"}}); !strings.Contains(rec.Body.String(), "Blue Sky") {
		t.Errorf("getAlbum: %s", rec.Body.String())
	}
	if rec := e.get(t, "getAlbum", url.Values{"id": {"missing"}}); !strings.Contains(rec.Body.String(), `"code":70`) {
		t.Errorf("getAlbum missing: %s", rec.Body.String())
	}
	if rec := e.get(t, "getAlbum", url.Values{"id": {"al-1"}, "f": {"xml"}}); !strings.Contains(rec.Body.String(), `<album`) {
		t.Errorf("getAlbum xml: %s", rec.Body.String())
	}
	if rec := e.get(t, "getSong", url.Values{"id": {"tr-1"}}); !strings.Contains(rec.Body.String(), "Blue Sky") {
		t.Errorf("getSong: %s", rec.Body.String())
	}
	if rec := e.get(t, "getSong", url.Values{"id": {"missing"}}); !strings.Contains(rec.Body.String(), `"code":70`) {
		t.Errorf("getSong missing: %s", rec.Body.String())
	}
	if rec := e.get(t, "getAlbumList2", url.Values{"type": {"alphabeticalByName"}, "size": {"1"}}); !strings.Contains(rec.Body.String(), "Horizons") {
		t.Errorf("getAlbumList2: %s", rec.Body.String())
	}
	if rec := e.get(t, "getAlbumList2", url.Values{"type": {"newest"}, "offset": {"5"}}); !strings.Contains(rec.Body.String(), `"album":[]`) {
		t.Errorf("getAlbumList2 offset beyond: %s", rec.Body.String())
	}
	if rec := e.get(t, "getAlbumList2", url.Values{"type": {"random"}, "f": {"xml"}}); rec.Code != http.StatusOK {
		t.Errorf("getAlbumList2 random xml: %d", rec.Code)
	}

	// Star / unstar / getStarred2.
	if rec := e.get(t, "star", url.Values{"id": {"tr-1"}}); !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Errorf("star: %s", rec.Body.String())
	}
	if rec := e.get(t, "getStarred2", nil); !strings.Contains(rec.Body.String(), "Blue Sky") {
		t.Errorf("getStarred2: %s", rec.Body.String())
	}
	if rec := e.get(t, "getStarred2", url.Values{"f": {"xml"}}); !strings.Contains(rec.Body.String(), "starred2") {
		t.Errorf("getStarred2 xml: %s", rec.Body.String())
	}
	if rec := e.get(t, "unstar", url.Values{"id": {"tr-1"}}); !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Errorf("unstar: %s", rec.Body.String())
	}
	if rec := e.get(t, "star", nil); !strings.Contains(rec.Body.String(), `"code":10`) {
		t.Errorf("star missing id: %s", rec.Body.String())
	}

	// Playlists.
	if rec := e.get(t, "createPlaylist", nil); !strings.Contains(rec.Body.String(), `"code":10`) {
		t.Errorf("createPlaylist missing name: %s", rec.Body.String())
	}
	if rec := e.get(t, "createPlaylist", url.Values{"name": {"Road Trip"}, "songId": {"tr-1"}}); !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Errorf("createPlaylist: %s", rec.Body.String())
	}
	if rec := e.get(t, "createPlaylist", url.Values{"name": {"Road Trip 2"}}); !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Errorf("createPlaylist no song: %s", rec.Body.String())
	}
	rec = e.get(t, "getPlaylists", nil)
	if !strings.Contains(rec.Body.String(), "Road Trip") {
		t.Fatalf("getPlaylists: %s", rec.Body.String())
	}
	var pls map[string]map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &pls); err != nil {
		t.Fatal(err)
	}
	plList := pls["subsonic-response"]["playlists"]
	raw, _ := json.Marshal(plList)
	if rec := e.get(t, "getPlaylists", url.Values{"f": {"xml"}}); !strings.Contains(rec.Body.String(), "playlist") {
		t.Errorf("getPlaylists xml: %s", rec.Body.String())
	}
	// Grab a playlist id via the store.
	stored := e.st.ListPlaylists()
	if len(stored) == 0 {
		t.Fatal("expected playlists in store")
	}
	plID := stored[0].ID
	if rec := e.get(t, "getPlaylist", url.Values{"id": {plID}}); !strings.Contains(rec.Body.String(), "Road") {
		t.Errorf("getPlaylist: %s", rec.Body.String())
	}
	if rec := e.get(t, "getPlaylist", nil); !strings.Contains(rec.Body.String(), `"code":10`) {
		t.Errorf("getPlaylist missing id: %s", rec.Body.String())
	}
	if rec := e.get(t, "getPlaylist", url.Values{"id": {"missing"}}); !strings.Contains(rec.Body.String(), `"code":70`) {
		t.Errorf("getPlaylist missing: %s", rec.Body.String())
	}
	if rec := e.get(t, "getPlaylist", url.Values{"id": {plID}, "f": {"xml"}}); !strings.Contains(rec.Body.String(), "playlist") {
		t.Errorf("getPlaylist xml: %s", rec.Body.String())
	}
	if rec := e.get(t, "updatePlaylist", url.Values{"playlistId": {plID}, "name": {"Updated"}, "comment": {"note"}, "songIdToAdd": {"tr-2"}}); !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Errorf("updatePlaylist: %s", rec.Body.String())
	}
	if rec := e.get(t, "updatePlaylist", nil); !strings.Contains(rec.Body.String(), `"code":10`) {
		t.Errorf("updatePlaylist missing id: %s", rec.Body.String())
	}
	if rec := e.get(t, "updatePlaylist", url.Values{"playlistId": {"missing"}, "name": {"x"}}); !strings.Contains(rec.Body.String(), `"code":70`) {
		t.Errorf("updatePlaylist missing playlist: %s", rec.Body.String())
	}
	if rec := e.get(t, "updatePlaylist", url.Values{"playlistId": {plID}, "songIndexToRemove": {"0"}}); !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Errorf("updatePlaylist remove song: %s", rec.Body.String())
	}
	if rec := e.get(t, "deletePlaylist", nil); !strings.Contains(rec.Body.String(), `"code":10`) {
		t.Errorf("deletePlaylist missing id: %s", rec.Body.String())
	}
	if rec := e.get(t, "deletePlaylist", url.Values{"id": {plID}}); !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Errorf("deletePlaylist: %s", rec.Body.String())
	}
	if rec := e.get(t, "deletePlaylist", url.Values{"id": {"missing"}}); !strings.Contains(rec.Body.String(), `"code":70`) {
		t.Errorf("deletePlaylist missing: %s", rec.Body.String())
	}
	_ = raw

	// Lyrics.
	if rec := e.get(t, "getLyrics", url.Values{"artist": {"Aria"}, "title": {"Blue Sky"}}); !strings.Contains(rec.Body.String(), "Hello") {
		t.Errorf("getLyrics: %s", rec.Body.String())
	}
	if rec := e.get(t, "getLyricsBySongId", url.Values{"id": {"tr-1"}}); !strings.Contains(rec.Body.String(), "Hello") {
		t.Errorf("getLyricsBySongId: %s", rec.Body.String())
	}
	if rec := e.get(t, "getLyricsBySongId", url.Values{"id": {"tr-2"}}); rec.Code != http.StatusOK {
		t.Errorf("getLyricsBySongId no lyrics: %d %s", rec.Code, rec.Body.String())
	}

	// Scrobble.
	if rec := e.get(t, "scrobble", url.Values{"id": {"tr-1"}, "submission": {"false"}}); !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Errorf("scrobble not submitted: %s", rec.Body.String())
	}
	if rec := e.get(t, "scrobble", url.Values{"id": {"tr-1"}, "time": {"1600000000000"}}); !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Errorf("scrobble submission: %s", rec.Body.String())
	}
	if rec := e.get(t, "scrobble", url.Values{"id": {"missing"}}); rec.Code != http.StatusOK {
		t.Errorf("scrobble missing track status = %d", rec.Code)
	}
	if rec := e.get(t, "scrobble", nil); !strings.Contains(rec.Body.String(), `"code":10`) {
		t.Errorf("scrobble missing id param: %s", rec.Body.String())
	}

	// Stream + cover art.
	rec = e.get(t, "stream", url.Values{"id": {"tr-1"}})
	if rec.Code != http.StatusOK || rec.Body.String() != "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ" {
		t.Errorf("stream = %d %q", rec.Code, rec.Body.String())
	}
	rec = e.get(t, "stream", url.Values{"id": {"tr-1"}, "maxBitRate": {"128"}, "format": {"mp3"}})
	if rec.Code != http.StatusOK {
		t.Errorf("transcoded stream = %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.get(t, "stream", nil); !strings.Contains(rec.Body.String(), `"code":10`) {
		t.Errorf("stream missing id: %s", rec.Body.String())
	}
	if rec := e.get(t, "stream", url.Values{"id": {"missing"}}); rec.Code != http.StatusNotFound {
		t.Errorf("stream missing track = %d, want 404", rec.Code)
	}
	rec = e.get(t, "getCoverArt", url.Values{"id": {"tr-1"}})
	if rec.Code != http.StatusOK || rec.Body.String() != "cover-bytes" {
		t.Errorf("getCoverArt = %d %q", rec.Code, rec.Body.String())
	}
	// tr-2 shares AlbumID al-1 with tr-1 and inherits sibling album cover art.
	rec = e.get(t, "getCoverArt", url.Values{"id": {"tr-2"}})
	if rec.Code != http.StatusOK || rec.Body.String() != "cover-bytes" {
		t.Errorf("getCoverArt sibling cover = %d %q", rec.Code, rec.Body.String())
	}
	// tr-3 is in separate coverless album al-2 and returns SVG placeholder.
	if rec := e.get(t, "getCoverArt", url.Values{"id": {"tr-3"}}); rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "svg") {
		t.Errorf("getCoverArt placeholder = %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec := e.get(t, "getCoverArt", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "svg") {
		t.Errorf("getCoverArt missing id = %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}

	// Unknown endpoints and bad methods.
	if rec := e.get(t, "notARealEndpoint", nil); !strings.Contains(rec.Body.String(), `"code":0`) {
		t.Errorf("unknown endpoint: %s", rec.Body.String())
	}
}

func TestOpenSubsonicDownloadSetsAttachmentHeader(t *testing.T) {
	e := newSubsonicTestEnv(t)
	rec := e.get(t, "download", url.Values{"id": {"tr-1"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("download status = %d, body=%s", rec.Code, rec.Body.String())
	}
	cd := rec.Header().Get("Content-Disposition")
	if !strings.Contains(cd, "attachment") || !strings.Contains(cd, "filename*=") {
		t.Fatalf("download Content-Disposition = %q, want attachment filename", cd)
	}
	if rec.Body.Len() == 0 {
		t.Fatal("download body is empty")
	}
}

func TestOpenSubsonicWave1MultiClientEndpoints(t *testing.T) {
	e := newSubsonicTestEnv(t)

	// getUser
	if rec := e.get(t, "getUser", nil); !strings.Contains(rec.Body.String(), `"username":"admin"`) || !strings.Contains(rec.Body.String(), `"adminRole":true`) {
		t.Errorf("getUser json: %s", rec.Body.String())
	}
	if rec := e.get(t, "getUser", url.Values{"f": {"xml"}}); !strings.Contains(rec.Body.String(), `username="admin"`) {
		t.Errorf("getUser xml: %s", rec.Body.String())
	}

	// getGenres & getSongsByGenre (Synthwave & Ambient both normalize to 电子)
	if rec := e.get(t, "getGenres", nil); !strings.Contains(rec.Body.String(), `"value":"电子"`) || !strings.Contains(rec.Body.String(), `"songCount":3`) {
		t.Errorf("getGenres: %s", rec.Body.String())
	}
	if rec := e.get(t, "getSongsByGenre", url.Values{"genre": {"Synthwave"}, "count": {"1"}, "offset": {"1"}}); !strings.Contains(rec.Body.String(), "Night Drive") {
		t.Errorf("getSongsByGenre: %s", rec.Body.String())
	}

	// getRandomSongs
	if rec := e.get(t, "getRandomSongs", url.Values{"size": {"2"}, "genre": {"Synthwave"}}); !strings.Contains(rec.Body.String(), "randomSongs") {
		t.Errorf("getRandomSongs: %s", rec.Body.String())
	}

	// getAlbumList (v1) & getStarred (v1)
	if rec := e.get(t, "getAlbumList", url.Values{"type": {"alphabeticalByName"}}); !strings.Contains(rec.Body.String(), `"albumList"`) {
		t.Errorf("getAlbumList: %s", rec.Body.String())
	}
	_ = e.get(t, "star", url.Values{"id": {"tr-1"}})
	if rec := e.get(t, "getStarred", nil); !strings.Contains(rec.Body.String(), `"starred"`) || !strings.Contains(rec.Body.String(), "Blue Sky") {
		t.Errorf("getStarred: %s", rec.Body.String())
	}

	// getArtistInfo2 & getAlbumInfo2
	if rec := e.get(t, "getArtistInfo2", url.Values{"id": {"ar-1"}}); !strings.Contains(rec.Body.String(), `"artistInfo2"`) || !strings.Contains(rec.Body.String(), "Boreal") {
		t.Errorf("getArtistInfo2: %s", rec.Body.String())
	}
	if rec := e.get(t, "getAlbumInfo2", url.Values{"id": {"al-1"}}); !strings.Contains(rec.Body.String(), `"albumInfo"`) {
		t.Errorf("getAlbumInfo2: %s", rec.Body.String())
	}

	// getScanStatus & startScan
	if rec := e.get(t, "getScanStatus", nil); !strings.Contains(rec.Body.String(), `"count":3`) {
		t.Errorf("getScanStatus: %s", rec.Body.String())
	}
	if rec := e.get(t, "startScan", nil); !strings.Contains(rec.Body.String(), `"scanning":true`) {
		t.Errorf("startScan: %s", rec.Body.String())
	}

	// savePlayQueue & getPlayQueue
	if rec := e.get(t, "savePlayQueue", url.Values{"id": {"tr-1", "tr-2"}, "current": {"tr-1"}, "position": {"15000"}, "c": {"Feishin"}}); !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Errorf("savePlayQueue: %s", rec.Body.String())
	}
	if rec := e.get(t, "getPlayQueue", nil); !strings.Contains(rec.Body.String(), `"current":"tr-1"`) || !strings.Contains(rec.Body.String(), `"position":15000`) || !strings.Contains(rec.Body.String(), "Night Drive") {
		t.Errorf("getPlayQueue: %s", rec.Body.String())
	}

	// getSimilarSongs2 & getTopSongs
	if rec := e.get(t, "getSimilarSongs2", url.Values{"id": {"tr-1"}, "count": {"5"}}); !strings.Contains(rec.Body.String(), `"similarSongs2"`) || !strings.Contains(rec.Body.String(), "Night Drive") {
		t.Errorf("getSimilarSongs2: %s", rec.Body.String())
	}
	if rec := e.get(t, "getTopSongs", url.Values{"artist": {"Aria"}, "count": {"5"}}); !strings.Contains(rec.Body.String(), `"topSongs"`) || !strings.Contains(rec.Body.String(), "Blue Sky") {
		t.Errorf("getTopSongs: %s", rec.Body.String())
	}

	// search3 empty-query "" sync + offsets
	if rec := e.get(t, "search3", url.Values{"query": {`""`}, "songCount": {"1"}, "songOffset": {"1"}, "artistCount": {"1"}, "artistOffset": {"1"}}); !strings.Contains(rec.Body.String(), "Boreal") {
		t.Errorf("search3 empty query with offsets: %s", rec.Body.String())
	}
}
