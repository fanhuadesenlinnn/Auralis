package api

import (
	"bytes"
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
	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
	"openmusic/server/internal/webdav"
)

func newTestAPI(t *testing.T) (*http.ServeMux, store.Store, string) {
	t.Helper()
	tmp := t.TempDir()
	st, err := store.NewJSONStore(tmp)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(config.Config{
		Version:       "0.1.0-test",
		AdminUser:     "admin",
		AdminPassword: "secret",
		PublicURL:     "http://localhost:8080",
	}, st, webdav.NewClient())
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	return mux, st, tmp
}

func seedTracks(t *testing.T, st store.Store) {
	t.Helper()
	now := time.Now()
	err := st.ReplaceSourceTracks("src-1", []model.Track{
		{
			ID: "tr-1", Title: "Blue Sky", Artist: "Aria", ArtistID: "ar-1",
			Album: "Horizons", AlbumID: "al-1", TrackNumber: 2, Suffix: "flac",
			ContentType: "audio/flac", SourceID: "src-1", SourceType: model.SourceLocal,
			AddedAt: now, ModifiedAt: now,
		},
		{
			ID: "tr-2", Title: "Night Drive", Artist: "Aria", ArtistID: "ar-1",
			Album: "Horizons", AlbumID: "al-1", TrackNumber: 1, Suffix: "mp3",
			ContentType: "audio/mpeg", SourceID: "src-1", SourceType: model.SourceLocal,
			AddedAt: now, ModifiedAt: now,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func doJSON(t *testing.T, mux *http.ServeMux, method, path, body string, authUser, authPass string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, bytes.NewBufferString(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	if authUser != "" {
		r.SetBasicAuth(authUser, authPass)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, r)
	return rec
}

func TestTracksPaginationSearchStarAndScrobble(t *testing.T) {
	mux, st, _ := newTestAPI(t)
	seedTracks(t, st)

	// Filtered listing with real total.
	rec := doJSON(t, mux, http.MethodGet, "/api/tracks?q=Blue&limit=1&offset=0", "", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("tracks status = %d", rec.Code)
	}
	var page struct {
		Tracks []model.Track `json:"tracks"`
		Total  int           `json:"total"`
		Limit  int           `json:"limit"`
		Offset int           `json:"offset"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Tracks) != 1 || page.Tracks[0].ID != "tr-1" || page.Limit != 1 {
		t.Fatalf("unexpected page: %+v", page)
	}

	// Star / unstar.
	if rec := doJSON(t, mux, http.MethodPost, "/api/tracks/tr-1/star", "", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("star status = %d", rec.Code)
	}
	rec = doJSON(t, mux, http.MethodGet, "/api/starred", "", "", "")
	if !strings.Contains(rec.Body.String(), "tr-1") {
		t.Fatalf("starred list missing tr-1: %s", rec.Body.String())
	}
	rec = doJSON(t, mux, http.MethodGet, "/api/tracks/tr-1", "", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"starred":true`) {
		t.Fatalf("track detail: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodDelete, "/api/tracks/tr-1/star", "", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("unstar status = %d", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/api/tracks/missing/star", "", "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("star missing track status = %d, want 404", rec.Code)
	}

	// Scrobble feeds recent/frequent smart playlists.
	if rec := doJSON(t, mux, http.MethodPost, "/api/tracks/tr-2/scrobble", "", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("scrobble status = %d", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/api/tracks/missing/scrobble", "", "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("scrobble missing status = %d, want 404", rec.Code)
	}
	rec = doJSON(t, mux, http.MethodGet, "/api/smart-playlists", "", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("smart playlists status = %d", rec.Code)
	}
	var smart struct {
		Playlists []model.SmartPlaylist `json:"playlists"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &smart); err != nil {
		t.Fatal(err)
	}
	if len(smart.Playlists) != 7 {
		t.Fatalf("smart playlists = %d, want 7", len(smart.Playlists))
	}
	foundRecent := false
	foundRules := map[string]bool{"smart-lossless": false, "smart-added": false, "smart-unplayed": false}
	for _, p := range smart.Playlists {
		if p.ID == "smart-recent" && p.TrackCount == 1 && p.Tracks[0].ID == "tr-2" {
			foundRecent = true
		}
		if _, ok := foundRules[p.ID]; ok {
			foundRules[p.ID] = true
		}
	}
	if !foundRecent {
		t.Fatalf("smart-recent missing scrobbled track: %+v", smart.Playlists)
	}
	for id, ok := range foundRules {
		if !ok {
			t.Fatalf("missing smart playlist %s", id)
		}
	}

	// Unsupported methods / missing IDs.
	if rec := doJSON(t, mux, http.MethodPost, "/api/tracks", "", "", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /api/tracks = %d, want 405", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/tracks/missing", "", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("GET missing track = %d, want 404", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/tracks/tr-1/star", "", "", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET star = %d, want 405", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/api/tracks/tr-1/scrobble", "", "", ""); rec.Code != http.StatusOK {
		t.Errorf("POST scrobble = %d, want 200", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/tracks/tr-1/scrobble", "", "", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET scrobble = %d, want 405", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/tracks/tr-1/extra/path", "", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("extra path = %d, want 404", rec.Code)
	}
}

func TestAlbumsAndArtistsEndpoints(t *testing.T) {
	mux, st, _ := newTestAPI(t)
	seedTracks(t, st)

	rec := doJSON(t, mux, http.MethodGet, "/api/albums?q=Hori", "", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Horizons") {
		t.Fatalf("albums: %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, mux, http.MethodGet, "/api/albums/al-1", "", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("album detail status = %d", rec.Code)
	}
	var albumResp struct {
		Album  model.Album   `json:"album"`
		Tracks []model.Track `json:"tracks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &albumResp); err != nil {
		t.Fatal(err)
	}
	if albumResp.Album.ID != "al-1" || len(albumResp.Tracks) != 2 {
		t.Fatalf("unexpected album detail: %+v", albumResp)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/albums/missing", "", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("missing album = %d, want 404", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/albums/a/b", "", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("nested album path = %d, want 404", rec.Code)
	}

	rec = doJSON(t, mux, http.MethodGet, "/api/artists?q=Ari", "", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Aria") {
		t.Fatalf("artists: %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, mux, http.MethodGet, "/api/artists/ar-1", "", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("artist detail status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/artists/missing", "", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("missing artist = %d, want 404", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/artists/a/b", "", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("nested artist path = %d, want 404", rec.Code)
	}
}

func TestPlaylistLifecycle(t *testing.T) {
	mux, st, _ := newTestAPI(t)
	seedTracks(t, st)

	if rec := doJSON(t, mux, http.MethodPost, "/api/playlists", "{bad", "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid json = %d, want 400", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/api/playlists", `{"name":"  "}`, "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("empty name = %d, want 400", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPut, "/api/playlists", `{}`, "", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("PUT collection = %d, want 405", rec.Code)
	}

	rec := doJSON(t, mux, http.MethodPost, "/api/playlists", `{"name":"Road Trip","description":"drive"}`, "", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create playlist = %d %s", rec.Code, rec.Body.String())
	}
	var pl model.Playlist
	if err := json.Unmarshal(rec.Body.Bytes(), &pl); err != nil {
		t.Fatal(err)
	}

	rec = doJSON(t, mux, http.MethodGet, "/api/playlists", "", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), pl.ID) {
		t.Fatalf("list playlists: %d %s", rec.Code, rec.Body.String())
	}
	// Empty playlist must serialize tracks as [] instead of null (web expects an array).
	rec = doJSON(t, mux, http.MethodGet, "/api/playlists/"+pl.ID, "", "", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"tracks":null`) || !strings.Contains(rec.Body.String(), `"tracks":[]`) {
		t.Fatalf("empty playlist detail: %d %s", rec.Code, rec.Body.String())
	}

	if rec := doJSON(t, mux, http.MethodPost, "/api/playlists/"+pl.ID+"/tracks", `{}`, "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("missing trackId = %d, want 400", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/api/playlists/"+pl.ID+"/tracks", `{"trackId":"tr-1"}`, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("add track = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodPost, "/api/playlists/missing/tracks", `{"trackId":"tr-1"}`, "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("add track to missing playlist = %d, want 404", rec.Code)
	}

	rec = doJSON(t, mux, http.MethodGet, "/api/playlists/"+pl.ID, "", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "tr-1") {
		t.Fatalf("get playlist: %d %s", rec.Code, rec.Body.String())
	}

	rec = doJSON(t, mux, http.MethodPut, "/api/playlists/"+pl.ID, `{"name":"Renamed","description":"new"}`, "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Renamed") {
		t.Fatalf("update playlist: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodPut, "/api/playlists/missing", `{"name":"x"}`, "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("update missing playlist = %d, want 404", rec.Code)
	}

	if rec := doJSON(t, mux, http.MethodDelete, "/api/playlists/"+pl.ID+"/tracks/tr-1", "", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("remove track = %d", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodDelete, "/api/playlists/missing/tracks/tr-1", "", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("remove from missing playlist = %d, want 404", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/playlists/"+pl.ID+"/tracks/tr-1", "", "", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("nested extra path = %d, want 405", rec.Code)
	}

	if rec := doJSON(t, mux, http.MethodDelete, "/api/playlists/"+pl.ID, "", "", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete playlist = %d", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/playlists/"+pl.ID, "", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("get deleted playlist = %d, want 404", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/playlists/", "", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("empty playlist id = %d, want 404", rec.Code)
	}
}

func TestSourcesCRUDAndConnectivityTest(t *testing.T) {
	mux, st, tmp := newTestAPI(t)

	// Invalid creations.
	if rec := doJSON(t, mux, http.MethodPost, "/api/sources", "{bad", "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid json = %d", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/api/sources", `{"name":""}`, "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("missing name = %d", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/api/sources", `{"name":"x","type":"webdav","url":"ftp://bad"}`, "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid webdav url = %d", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/api/sources", `{"name":"x","type":"local","path":""}`, "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("missing local path = %d", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/api/sources", `{"name":"x","type":"smb"}`, "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("unsupported type = %d", rec.Code)
	}

	// Create local source.
	rec := doJSON(t, mux, http.MethodPost, "/api/sources", `{"name":"Local","type":"local","path":"`+tmp+`"}`, "", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create local source = %d %s", rec.Code, rec.Body.String())
	}
	var created model.Source
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	// Create webdav source with password masked in response.
	rec = doJSON(t, mux, http.MethodPost, "/api/sources", `{"name":"NAS","type":"webdav","url":"https://nas.local/dav","username":"alice","password":"topsecret"}`, "", "")
	if rec.Code != http.StatusCreated || strings.Contains(rec.Body.String(), "topsecret") {
		t.Fatalf("create webdav source = %d %s", rec.Code, rec.Body.String())
	}
	var dav model.Source
	if err := json.Unmarshal(rec.Body.Bytes(), &dav); err != nil {
		t.Fatal(err)
	}

	// Listing never leaks secrets.
	rec = doJSON(t, mux, http.MethodGet, "/api/sources", "", "", "")
	if strings.Contains(rec.Body.String(), "topsecret") {
		t.Fatalf("source listing leaked password: %s", rec.Body.String())
	}

	// Partial update preserves username when omitted, updates when supplied.
	rec = doJSON(t, mux, http.MethodPut, "/api/sources/"+dav.ID, `{"name":"NAS v2"}`, "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"username":"alice"`) {
		t.Fatalf("partial update = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, mux, http.MethodPut, "/api/sources/"+dav.ID, `{"username":"bob"}`, "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"username":"bob"`) {
		t.Fatalf("username update = %d %s", rec.Code, rec.Body.String())
	}
	// Partial updates (and explicit empty password) must keep the stored secret.
	_ = doJSON(t, mux, http.MethodPut, "/api/sources/"+dav.ID, `{"name":"NAS v3","password":""}`, "", "")
	stored, _ := st.GetSource(dav.ID)
	if stored.Password != "topsecret" {
		t.Fatalf("partial update cleared password: %q", stored.Password)
	}
	// Explicit non-empty password replaces the stored secret.
	_ = doJSON(t, mux, http.MethodPut, "/api/sources/"+dav.ID, `{"password":"newsecret"}`, "", "")
	stored, _ = st.GetSource(dav.ID)
	if stored.Password != "newsecret" {
		t.Fatalf("password update failed: %q", stored.Password)
	}
	if rec := doJSON(t, mux, http.MethodPut, "/api/sources/"+dav.ID, `{"url":"ftp://bad"}`, "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid url update = %d, want 400", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPut, "/api/sources/missing", `{"name":"x"}`, "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("update missing source = %d, want 404", rec.Code)
	}

	// Connectivity test for local source.
	rec = doJSON(t, mux, http.MethodPost, "/api/sources/"+created.ID+"/test", "", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("local source test = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodPost, "/api/sources/missing/test", "", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("test missing source = %d, want 404", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/sources/"+created.ID+"/test", "", "", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET source test = %d, want 405", rec.Code)
	}

	// GET single, delete, errors.
	if rec := doJSON(t, mux, http.MethodGet, "/api/sources/"+created.ID, "", "", ""); rec.Code != http.StatusOK {
		t.Errorf("get source = %d", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/sources/missing", "", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("get missing source = %d", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPatch, "/api/sources/"+created.ID, "", "", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("PATCH source = %d, want 405", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodDelete, "/api/sources/"+created.ID, "", "", ""); rec.Code != http.StatusNoContent {
		t.Errorf("delete source = %d", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodDelete, "/api/sources/missing", "", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("delete missing source = %d", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/sources/a/b", "", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("nested source path = %d", rec.Code)
	}
}

func TestUsersRBAC(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.NewJSONStore(tmp)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(config.Config{
		Version:        "0.1.0-test",
		AdminUser:      "admin",
		AdminPassword:  "secret",
		APIAuthEnabled: true,
	}, st, webdav.NewClient())
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	// Unauthenticated /api/users rejected.
	if rec := doJSON(t, mux, http.MethodGet, "/api/users", "", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth users = %d, want 401", rec.Code)
	}
	// Invalid creates.
	if rec := doJSON(t, mux, http.MethodPost, "/api/users", "{bad", "admin", "secret"); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid user json = %d", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/api/users", `{"username":"","password":""}`, "admin", "secret"); rec.Code != http.StatusBadRequest {
		t.Errorf("empty user fields = %d", rec.Code)
	}
	// Create listener and admin.
	rec := doJSON(t, mux, http.MethodPost, "/api/users", `{"username":"listener1","password":"pass123","role":"listener"}`, "admin", "secret")
	if rec.Code != http.StatusCreated || strings.Contains(rec.Body.String(), "pass123") {
		t.Fatalf("create user = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodPost, "/api/users", `{"username":"admin2","password":"pass456","role":"admin"}`, "admin", "secret"); rec.Code != http.StatusCreated {
		t.Fatalf("create admin2 = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodPut, "/api/users", `{}`, "admin", "secret"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("PUT users = %d, want 405", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/users", "", "admin", "secret"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "listener1") {
		t.Fatalf("list users = %d %s", rec.Code, rec.Body.String())
	}

	// Listener cannot create sources (admin role required).
	if rec := doJSON(t, mux, http.MethodPost, "/api/sources", `{"name":"x","type":"local","path":"/tmp"}`, "listener1", "pass123"); rec.Code != http.StatusForbidden {
		t.Errorf("listener create source = %d, want 403", rec.Code)
	}
	// Listener cannot manage users.
	if rec := doJSON(t, mux, http.MethodGet, "/api/users", "", "listener1", "pass123"); rec.Code != http.StatusForbidden {
		t.Errorf("listener list users = %d, want 403", rec.Code)
	}
	// Listener can read tracks.
	if rec := doJSON(t, mux, http.MethodGet, "/api/tracks", "", "listener1", "pass123"); rec.Code != http.StatusOK {
		t.Errorf("listener tracks = %d, want 200", rec.Code)
	}

	// Primary admin cannot be deleted.
	if rec := doJSON(t, mux, http.MethodDelete, "/api/users/admin", "", "admin", "secret"); rec.Code != http.StatusForbidden {
		t.Errorf("delete primary admin = %d, want 403", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodDelete, "/api/users/listener1", "", "admin", "secret"); rec.Code != http.StatusNoContent {
		t.Errorf("delete listener = %d, want 204", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodDelete, "/api/users/listener1", "", "admin", "secret"); rec.Code != http.StatusNotFound {
		t.Errorf("delete missing user = %d, want 404", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/users/listener1", "", "admin", "secret"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET user by name = %d, want 405", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodDelete, "/api/users/a/b", "", "admin", "secret"); rec.Code != http.StatusNotFound {
		t.Errorf("nested user path = %d, want 404", rec.Code)
	}
}

func TestCoverLyricsAndSubsonicInfoEndpoints(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.NewJSONStore(tmp)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	coverPath := filepath.Join(tmp, "cover.jpg")
	if err := os.WriteFile(coverPath, []byte("jpg-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	lrcPath := filepath.Join(tmp, "song.lrc")
	if err := os.WriteFile(lrcPath, []byte("[00:01.00]Line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = st.ReplaceSourceTracks("src-1", []model.Track{{
		ID: "tr-1", Title: "Song", Artist: "Artist", Album: "Album",
		ArtistID: "ar-1", AlbumID: "al-1", SourceID: "src-1", SourceType: model.SourceLocal,
		CoverPath: coverPath, HasCover: true, LyricsPath: lrcPath, HasLyrics: true,
		AddedAt: now, ModifiedAt: now,
	}})
	webDir := filepath.Join(tmp, "web")
	if err := os.MkdirAll(webDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<html>shell</html>"), 0o644); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(config.Config{
		Version: "0.1.0-test", AdminUser: "admin", AdminPassword: "secret", WebDir: webDir,
	}, st, webdav.NewClient())
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	srv.RegisterStatic(mux)

	// Cover passthrough.
	rec := doJSON(t, mux, http.MethodGet, "/api/cover/tr-1", "", "", "")
	if rec.Code != http.StatusOK || rec.Body.String() != "jpg-bytes" {
		t.Errorf("cover = %d %q", rec.Code, rec.Body.String())
	}
	// Placeholder SVG for track without cover.
	rec = doJSON(t, mux, http.MethodGet, "/api/cover/missing", "", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "svg") {
		t.Errorf("placeholder cover = %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}

	// Lyrics.
	rec = doJSON(t, mux, http.MethodGet, "/api/lyrics/tr-1", "", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Line") {
		t.Errorf("lyrics = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/lyrics/missing", "", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("missing lyrics = %d, want 404", rec.Code)
	}

	// Subsonic info and connect devices.
	rec = doJSON(t, mux, http.MethodGet, "/api/subsonic/info", "", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "getOpenSubsonicExtensions") {
		t.Errorf("subsonic info = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, mux, http.MethodGet, "/api/connect/devices", "", "", "")
	if rec.Code != http.StatusOK {
		t.Errorf("connect devices = %d", rec.Code)
	}

	// Static shell and SPA fallback + traversal guard.
	rec = doJSON(t, mux, http.MethodGet, "/", "", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "shell") {
		t.Errorf("static index = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, mux, http.MethodGet, "/some/spa/route", "", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "shell") {
		t.Errorf("spa fallback = %d", rec.Code)
	}
	if err := os.WriteFile(filepath.Join(tmp, "secret.txt"), []byte("TOP-SECRET-CONTENT"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, mux, http.MethodGet, "/../secret.txt", "", "", "")
	if strings.Contains(rec.Body.String(), "TOP-SECRET-CONTENT") {
		t.Errorf("traversal leaked file: %s", rec.Body.String())
	}
	rec = doJSON(t, mux, http.MethodGet, "/api/unknown", "", "", "")
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown api = %d, want 404", rec.Code)
	}

	// Missing web dir yields info JSON instead of crashing.
	mux2 := http.NewServeMux()
	srv2 := NewServer(config.Config{
		Version: "0.1.0-test", AdminUser: "admin", AdminPassword: "secret", WebDir: filepath.Join(tmp, "nope"),
	}, st, webdav.NewClient())
	srv2.RegisterStatic(mux2)
	rec = doJSON(t, mux2, http.MethodGet, "/", "", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Web UI directory not found") {
		t.Errorf("missing webdir = %d %s", rec.Code, rec.Body.String())
	}
}

func TestSmartPlaylistsMethodGuard(t *testing.T) {
	mux, _, _ := newTestAPI(t)
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/smart-playlists"},
		{http.MethodPost, "/api/starred"},
		{http.MethodPost, "/api/albums"},
		{http.MethodPost, "/api/artists"},
	} {
		if rec := doJSON(t, mux, tc.method, tc.path, "", "", ""); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s = %d, want 405", tc.method, tc.path, rec.Code)
		}
	}
}

func TestCoverCacheResizeAndETag(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.NewJSONStore(tmp)
	if err != nil {
		t.Fatal(err)
	}
	// Create a real 400x400 PNG cover
	img := image.NewRGBA(image.Rect(0, 0, 400, 400))
	for y := 0; y < 400; y++ {
		for x := 0; x < 400; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 128, A: 255})
		}
	}
	coverPath := filepath.Join(tmp, "cover.png")
	f, err := os.Create(coverPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	now := time.Now()
	_ = st.ReplaceSourceTracks("src-1", []model.Track{{
		ID: "tr-img", Title: "Art", Artist: "Painter", Album: "Canvas",
		ArtistID: "ar-1", AlbumID: "al-1", SourceID: "src-1", SourceType: model.SourceLocal,
		CoverPath: coverPath, HasCover: true, AddedAt: now, ModifiedAt: now,
	}})

	srv := NewServer(config.Config{
		Version: "0.1.0-test", AdminUser: "admin", AdminPassword: "secret", DataDir: tmp,
	}, st, webdav.NewClient())
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	// Request resized thumbnail (?size=128)
	rec := doJSON(t, mux, http.MethodGet, "/api/cover/tr-img?size=128", "", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("resized cover status = %d", rec.Code)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected ETag header on resized cover")
	}
	decoded, format, err := image.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("failed to decode resized cover: %v", err)
	}
	if format != "jpeg" || decoded.Bounds().Dx() != 128 || decoded.Bounds().Dy() != 128 {
		t.Fatalf("unexpected resized cover: format=%s bounds=%v", format, decoded.Bounds())
	}

	// Verify 304 Not Modified on matching If-None-Match
	req304 := httptest.NewRequest(http.MethodGet, "/api/cover/tr-img?size=128", nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	mux.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", rec304.Code)
	}
}

func TestStaticAssetFingerprintingAndImportMap(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.NewJSONStore(tmp)
	if err != nil {
		t.Fatal(err)
	}
	webDir := filepath.Join(tmp, "web")
	if err := os.MkdirAll(filepath.Join(webDir, "js"), 0o755); err != nil {
		t.Fatal(err)
	}
	indexHTML := `<!DOCTYPE html><html><head><link rel="stylesheet" href="/styles.css?v=30" /></head><body><script type="module" src="/js/app.js?v=30"></script></body></html>`
	_ = os.WriteFile(filepath.Join(webDir, "index.html"), []byte(indexHTML), 0o644)
	_ = os.WriteFile(filepath.Join(webDir, "styles.css"), []byte("body{color:#fff}"), 0o644)
	_ = os.WriteFile(filepath.Join(webDir, "sw.js"), []byte("const SHELL_CACHE = 'auralis-shell-v30';"), 0o644)
	_ = os.WriteFile(filepath.Join(webDir, "js", "app.js"), []byte("import './api.js';"), 0o644)
	_ = os.WriteFile(filepath.Join(webDir, "js", "api.js"), []byte("export const x = 1;"), 0o644)

	srv := NewServer(config.Config{Version: "0.1.0-test", WebDir: webDir}, st, webdav.NewClient())
	mux := http.NewServeMux()
	srv.RegisterStatic(mux)

	rec := doJSON(t, mux, http.MethodGet, "/", "", "", "")
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("index status = %d", rec.Code)
	}
	if strings.Contains(body, "?v=30") {
		t.Fatalf("expected ?v=30 to be replaced with computed hash, got: %s", body)
	}
	if !strings.Contains(body, `<script type="importmap">`) || !strings.Contains(body, `"./api.js":"/js/api.js?v=`) {
		t.Fatalf("expected importmap with /js/ scope, got: %s", body)
	}

	swRec := doJSON(t, mux, http.MethodGet, "/sw.js", "", "", "")
	if swRec.Code != http.StatusOK || strings.Contains(swRec.Body.String(), "auralis-shell-v30") || !strings.Contains(swRec.Body.String(), "auralis-shell-") {
		t.Fatalf("expected fingerprinted sw.js shell cache name, got: %s", swRec.Body.String())
	}
}

func TestTracksBatchAndSimilarEndpoints(t *testing.T) {
	mux, st, _ := newTestAPI(t)
	now := time.Now()
	_ = st.ReplaceSourceTracks("src-1", []model.Track{
		{ID: "tr-1", Title: "Alpha", Artist: "Aria", ArtistID: "ar-1", Album: "A1", AlbumID: "al-1", Genre: "Synth", Year: 2022, SourceID: "src-1", AddedAt: now, ModifiedAt: now},
		{ID: "tr-2", Title: "Beta", Artist: "Aria", ArtistID: "ar-1", Album: "A1", AlbumID: "al-1", Genre: "Synth", Year: 2022, SourceID: "src-1", AddedAt: now, ModifiedAt: now},
		{ID: "tr-3", Title: "Gamma", Artist: "Other", ArtistID: "ar-2", Album: "A2", AlbumID: "al-2", Genre: "Synth", Year: 2021, SourceID: "src-1", AddedAt: now, ModifiedAt: now},
		{ID: "tr-4", Title: "Delta", Artist: "Jazzman", ArtistID: "ar-3", Album: "A3", AlbumID: "al-3", Genre: "Jazz", Year: 1995, SourceID: "src-1", AddedAt: now, ModifiedAt: now},
	})

	// POST /api/tracks/batch preserves requested order and skips missing IDs
	rec := doJSON(t, mux, http.MethodPost, "/api/tracks/batch", `{"ids":["tr-3","missing","tr-1"]}`, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("batch status = %d %s", rec.Code, rec.Body.String())
	}
	var batchResp struct {
		Tracks []model.Track `json:"tracks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &batchResp); err != nil {
		t.Fatal(err)
	}
	if len(batchResp.Tracks) != 2 || batchResp.Tracks[0].ID != "tr-3" || batchResp.Tracks[1].ID != "tr-1" {
		t.Fatalf("unexpected batch order: %+v", batchResp.Tracks)
	}

	// GET /api/tracks/tr-1/similar ranks same artist+album+genre first, excludes seed and exclude param
	simRec := doJSON(t, mux, http.MethodGet, "/api/tracks/tr-1/similar?exclude=tr-4", "", "", "")
	if simRec.Code != http.StatusOK {
		t.Fatalf("similar status = %d %s", simRec.Code, simRec.Body.String())
	}
	var simResp struct {
		Tracks []model.Track `json:"tracks"`
	}
	if err := json.Unmarshal(simRec.Body.Bytes(), &simResp); err != nil {
		t.Fatal(err)
	}
	if len(simResp.Tracks) != 2 || simResp.Tracks[0].ID != "tr-2" || simResp.Tracks[1].ID != "tr-3" {
		t.Fatalf("unexpected similar tracks: %+v", simResp.Tracks)
	}
}
