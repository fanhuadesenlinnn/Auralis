package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"openmusic/server/internal/config"
	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
)

func TestPatchPlaylistTrackEndpoint(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewSQLiteStore(dir)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer st.Close()

	cfg := config.Config{
		DataDir:        dir,
		APIAuthEnabled: true,
		AdminUser:      "admin",
		AdminPassword:  "secret",
		AuthSecret:     "test-secret",
	}
	srv := NewServer(cfg, st, nil)
	defer srv.Close()

	_, _ = st.SaveUser(model.User{Username: "listener", Password: "pw", Role: model.RoleListener})

	now := time.Now()
	src, _ := st.SaveSource(model.Source{Name: "Lib", Type: model.SourceLocal, Path: dir, Enabled: true})
	localTr := model.Track{
		ID: "tr-local-1", Title: "晴天", Artist: "周杰伦", ArtistID: "ar-jay",
		Album: "叶惠美", AlbumID: "al-yhm", Duration: 269,
		SourceID: src.ID, SourceType: model.SourceLocal, AddedAt: now, ModifiedAt: now,
	}
	if err := st.UpsertTrack(localTr); err != nil {
		t.Fatalf("UpsertTrack: %v", err)
	}
	pl, err := st.CreatePlaylist("Favorites", "")
	if err != nil {
		t.Fatalf("CreatePlaylist: %v", err)
	}
	_, _ = st.AddTrackSnapshotToPlaylist(pl.ID, model.TrackSnapshot{
		TrackID: "imp-1", Title: "Qing Tian", Artist: "Jay",
	})
	_, _ = st.AddTrackSnapshotToPlaylist(pl.ID, model.TrackSnapshot{
		TrackID: "imp-2", Title: "Other Missing", Artist: "Unknown",
	})

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	// 1. Non-admin should receive 403 Forbidden
	req := httptest.NewRequest(http.MethodPatch, "/api/playlists/"+pl.ID+"/tracks/imp-1", bytes.NewBufferString(`{"title":"晴天","artist":"周杰伦"}`))
	req.SetBasicAuth("listener", "pw")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("listener PATCH status = %d, want 403", rec.Code)
	}

	// 2. Admin edits imp-1 to match local track -> matchedLocal: true
	req = httptest.NewRequest(http.MethodPatch, "/api/playlists/"+pl.ID+"/tracks/imp-1", bytes.NewBufferString(`{"title":"晴天","artist":"周杰伦","album":"叶惠美"}`))
	req.SetBasicAuth("admin", "secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin edit PATCH status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var editResp struct {
		MatchedLocal   bool        `json:"matchedLocal"`
		BackfillQueued int         `json:"backfillQueued"`
		Track          model.Track `json:"track"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &editResp); err != nil {
		t.Fatalf("unmarshal editResp: %v", err)
	}
	if !editResp.MatchedLocal || editResp.Track.ID != "tr-local-1" || editResp.Track.Unavailable {
		t.Fatalf("expected matchedLocal=true with tr-local-1, got %+v", editResp)
	}

	// 3. Admin links imp-2 directly to tr-local-1 -> linked: true
	req = httptest.NewRequest(http.MethodPatch, "/api/playlists/"+pl.ID+"/tracks/imp-2", bytes.NewBufferString(`{"targetTrackId":"tr-local-1"}`))
	req.SetBasicAuth("admin", "secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin link PATCH status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var linkResp struct {
		Linked bool `json:"linked"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &linkResp); err != nil {
		t.Fatalf("unmarshal linkResp: %v", err)
	}
	if !linkResp.Linked {
		t.Fatalf("expected linked=true, got %+v", linkResp)
	}
}
