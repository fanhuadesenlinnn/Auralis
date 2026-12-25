package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"openmusic/server/internal/config"
	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
	"openmusic/server/internal/webdav"
)

func TestSettingsBootstrapAdminAndNonAdminNeverCallsWebDAV(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.NewJSONStore(tmp)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = st.SaveUser(model.User{Username: "listener1", Password: "pass123", Role: model.RoleListener})
	_ = st.SetMeta(outboundProxyMetaKey, "http://user:secretpass@127.0.0.1:7890")
	_ = st.SetMeta("acoustid_client", "acoustid-secret-key")

	var webdavHits atomic.Int32
	davSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webdavHits.Add(1)
		time.Sleep(1500 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer davSrv.Close()

	_, err = st.SaveSource(model.Source{
		Name:    "Slow WebDAV",
		Type:    model.SourceWebDAV,
		URL:     davSrv.URL + "/music",
		Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	srv := NewServer(config.Config{
		DataDir:        tmp,
		AdminUser:      "admin",
		AdminPassword:  "secret",
		APIAuthEnabled: true,
		Version:        "1.11.0-test",
		StoreDriver:    "json",
	}, st, webdav.NewClient())
	defer srv.Close()

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	// Unauthenticated rejected
	if rec := doJSON(t, mux, http.MethodGet, "/api/settings/bootstrap", "", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth bootstrap = %d, want 401", rec.Code)
	}

	// Admin bootstrap returns fast without calling WebDAV
	start := time.Now()
	adminRec := doJSON(t, mux, http.MethodGet, "/api/settings/bootstrap", "", "admin", "secret")
	elapsed := time.Since(start)
	if adminRec.Code != http.StatusOK {
		t.Fatalf("admin bootstrap = %d body=%s", adminRec.Code, adminRec.Body.String())
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("bootstrap took too long: %v", elapsed)
	}
	if webdavHits.Load() != 0 {
		t.Fatalf("bootstrap must NEVER call WebDAV, got %d calls", webdavHits.Load())
	}

	var adminBoot struct {
		Sources      []model.Source   `json:"sources"`
		SubsonicInfo map[string]any   `json:"subsonicInfo"`
		Users        []userWithAvatar `json:"users"`
		LXStatus     map[string]any   `json:"lxStatus"`
		Health       map[string]any   `json:"health"`
		Network      map[string]any   `json:"network"`
		ExtSources   extSourcesConfig `json:"extSources"`
		YTCookies    map[string]any   `json:"youtubeCookies"`
		Acoustid     map[string]any   `json:"acoustid"`
	}
	if err := json.Unmarshal(adminRec.Body.Bytes(), &adminBoot); err != nil {
		t.Fatalf("unmarshal admin bootstrap: %v", err)
	}
	if len(adminBoot.Sources) != 1 || adminBoot.Sources[0].Name != "Slow WebDAV" {
		t.Fatalf("unexpected admin sources: %+v", adminBoot.Sources)
	}
	if len(adminBoot.Users) != 1 || adminBoot.Users[0].Username != "listener1" {
		t.Fatalf("unexpected admin users: %+v", adminBoot.Users)
	}
	if adminBoot.Health["version"] != "1.11.0-test" {
		t.Fatalf("unexpected health: %+v", adminBoot.Health)
	}
	if adminBoot.SubsonicInfo["username"] != "admin" {
		t.Fatalf("unexpected subsonicInfo: %+v", adminBoot.SubsonicInfo)
	}
	if adminBoot.Network["configured"] != true || adminBoot.Acoustid["client"] != "acoustid-secret-key" {
		t.Fatalf("unexpected admin network/acoustid: %+v %+v", adminBoot.Network, adminBoot.Acoustid)
	}

	// Non-admin bootstrap hides admin-only fields while returning subsonicInfo + health
	userRec := doJSON(t, mux, http.MethodGet, "/api/settings/bootstrap", "", "listener1", "pass123")
	if userRec.Code != http.StatusOK {
		t.Fatalf("listener bootstrap = %d body=%s", userRec.Code, userRec.Body.String())
	}
	var userBoot struct {
		Sources      []model.Source   `json:"sources"`
		SubsonicInfo map[string]any   `json:"subsonicInfo"`
		Users        []userWithAvatar `json:"users"`
		LXStatus     map[string]any   `json:"lxStatus"`
		Health       map[string]any   `json:"health"`
		Network      map[string]any   `json:"network"`
		ExtSources   extSourcesConfig `json:"extSources"`
		YTCookies    map[string]any   `json:"youtubeCookies"`
		Acoustid     map[string]any   `json:"acoustid"`
	}
	if err := json.Unmarshal(userRec.Body.Bytes(), &userBoot); err != nil {
		t.Fatal(err)
	}
	if len(userBoot.Sources) != 0 || len(userBoot.Users) != 0 {
		t.Fatalf("non-admin should receive empty sources/users, got sources=%d users=%d", len(userBoot.Sources), len(userBoot.Users))
	}
	if userBoot.Network["configured"] != false || userBoot.Network["proxyUrl"] != "" {
		t.Fatalf("non-admin leaked network settings: %+v", userBoot.Network)
	}
	if userBoot.Acoustid["client"] != "" {
		t.Fatalf("non-admin leaked acoustid: %+v", userBoot.Acoustid)
	}
	if userBoot.SubsonicInfo["username"] != "listener1" || userBoot.Health["status"] != "ok" {
		t.Fatalf("non-admin missing subsonicInfo/health: %+v %+v", userBoot.SubsonicInfo, userBoot.Health)
	}
	if webdavHits.Load() != 0 {
		t.Fatalf("expected 0 WebDAV calls, got %d", webdavHits.Load())
	}
}

func TestDownloadTargetsCacheSingleflightAndInvalidation(t *testing.T) {
	tmp := t.TempDir()
	localDir := t.TempDir()
	st, err := store.NewJSONStore(tmp)
	if err != nil {
		t.Fatal(err)
	}

	var propfindCalls atomic.Int32
	davSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		propfindCalls.Add(1)
		time.Sleep(40 * time.Millisecond)
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>
<d:multistatus xmlns:d="DAV:">
  <d:response><d:href>/music/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop></d:propstat></d:response>
  <d:response><d:href>/music/Lossless/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop></d:propstat></d:response>
  <d:response><d:href>/music/Singles/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop></d:propstat></d:response>
</d:multistatus>`))
	}))
	defer davSrv.Close()

	_, _ = st.SaveSource(model.Source{Name: "Local", Type: model.SourceLocal, Path: localDir, Enabled: true})
	davSrc, _ := st.SaveSource(model.Source{Name: "NAS", Type: model.SourceWebDAV, URL: davSrv.URL + "/music", Enabled: true})

	srv := NewServer(config.Config{DataDir: tmp, APIAuthEnabled: false}, st, webdav.NewClient())
	defer srv.Close()
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	// 5 concurrent callers -> deduplicated to 1 PROPFIND via singleflight
	const n = 5
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := doJSON(t, mux, http.MethodGet, "/api/download-targets", "", "", "")
			if rec.Code != http.StatusOK {
				t.Errorf("status = %d", rec.Code)
				return
			}
			var payload struct {
				Targets []downloadTargetInfo `json:"targets"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
				t.Errorf("unmarshal: %v", err)
				return
			}
			if len(payload.Targets) != 2 {
				t.Errorf("expected 2 targets, got %d", len(payload.Targets))
			}
		}()
	}
	wg.Wait()
	if got := propfindCalls.Load(); got != 1 {
		t.Fatalf("expected 1 singleflight PROPFIND call, got %d", got)
	}

	// Cached hit -> still 1 PROPFIND
	rec := doJSON(t, mux, http.MethodGet, "/api/download-targets", "", "", "")
	if rec.Code != http.StatusOK || propfindCalls.Load() != 1 {
		t.Fatalf("expected cached hit with 1 total PROPFIND, got status=%d calls=%d", rec.Code, propfindCalls.Load())
	}

	// Updating source invalidates cache -> next call triggers 2nd PROPFIND
	putRec := doJSON(t, mux, http.MethodPut, "/api/sources/"+davSrc.ID, `{"name":"NAS Updated"}`, "", "")
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT source = %d %s", putRec.Code, putRec.Body.String())
	}
	rec2 := doJSON(t, mux, http.MethodGet, "/api/download-targets", "", "", "")
	if rec2.Code != http.StatusOK || propfindCalls.Load() != 2 {
		t.Fatalf("expected cache invalidation on source update (calls=2), got status=%d calls=%d", rec2.Code, propfindCalls.Load())
	}
}

func TestMaintenanceSummarySingleWalkCacheAndInvalidation(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.NewJSONStore(tmp)
	if err != nil {
		t.Fatal(err)
	}

	customDir := filepath.Join(tmp, "custom_covers")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	usedCover := filepath.Join(customDir, "used.jpg")
	orphanCover := filepath.Join(customDir, "orphan.jpg")
	_ = os.WriteFile(usedCover, make([]byte, 1200), 0o644)
	_ = os.WriteFile(orphanCover, make([]byte, 800), 0o644)

	now := time.Now()
	_ = st.UpsertTrack(model.Track{
		ID: "tr-1", Title: "Song 1", Artist: "Artist 1", Album: "Album 1", AlbumID: "al-1",
		SourceID: "src-1", SourceType: model.SourceLocal, Location: "/tmp/s1.flac",
		CoverPath: usedCover, HasCover: true, Genre: "kuwo", AddedAt: now, ModifiedAt: now,
	})

	srv := NewServer(config.Config{DataDir: tmp, APIAuthEnabled: false}, st, webdav.NewClient())
	defer srv.Close()
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	getSummary := func() map[string]any {
		rec := doJSON(t, mux, http.MethodGet, "/api/library/maintenance/summary", "", "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("summary status = %d body=%s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	s1 := getSummary()
	if int(s1["orphanCovers"].(float64)) != 1 {
		t.Fatalf("expected 1 orphan cover, got %v", s1["orphanCovers"])
	}
	storageMap := s1["storage"].(map[string]any)
	if int64(storageMap["customCoversBytes"].(float64)) != 2000 {
		t.Fatalf("expected customCoversBytes=2000, got %v", storageMap["customCoversBytes"])
	}

	// Mutating disk directly while cached should serve cached value (30s TTL)
	_ = os.WriteFile(filepath.Join(customDir, "orphan2.jpg"), make([]byte, 500), 0o644)
	sCached := getSummary()
	if int(sCached["orphanCovers"].(float64)) != 1 {
		t.Fatalf("expected cached orphanCovers=1 before invalidation, got %v", sCached["orphanCovers"])
	}

	// Cleanup orphans invalidates cache -> fresh count is 0
	cleanRec := doJSON(t, mux, http.MethodPost, "/api/library/cleanup-orphans", "", "", "")
	if cleanRec.Code != http.StatusOK {
		t.Fatalf("cleanup-orphans = %d", cleanRec.Code)
	}
	s2 := getSummary()
	if int(s2["orphanCovers"].(float64)) != 0 {
		t.Fatalf("expected orphanCovers=0 after cleanup invalidation, got %v", s2["orphanCovers"])
	}
	storage2 := s2["storage"].(map[string]any)
	if int64(storage2["customCoversBytes"].(float64)) != 1200 {
		t.Fatalf("expected customCoversBytes=1200 after cleanup, got %v", storage2["customCoversBytes"])
	}

	// Cleanup genres invalidates cache -> dirtyGenres drops to 0
	if int(s2["dirtyGenres"].(float64)) != 1 {
		t.Fatalf("expected dirtyGenres=1 before genre cleanup, got %v", s2["dirtyGenres"])
	}
	if rec := doJSON(t, mux, http.MethodPost, "/api/library/cleanup-genres", "", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("cleanup-genres = %d", rec.Code)
	}
	s3 := getSummary()
	if int(s3["dirtyGenres"].(float64)) != 0 {
		t.Fatalf("expected dirtyGenres=0 after cleanup invalidation, got %v", s3["dirtyGenres"])
	}
}

func TestBatchReplayGainEndpointAndAlbumAverage(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.NewJSONStore(tmp)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = st.SaveUser(model.User{Username: "listener1", Password: "pass123", Role: model.RoleListener})

	f1 := filepath.Join(tmp, "t1.flac")
	f2 := filepath.Join(tmp, "t2.flac")
	f3 := filepath.Join(tmp, "t3.flac")
	fDone := filepath.Join(tmp, "t4.flac")
	for _, p := range []string{f1, f2, f3, fDone} {
		_ = os.WriteFile(p, []byte("fake-audio"), 0o644)
	}

	now := time.Now()
	tracks := []model.Track{
		{ID: "tr-1", Title: "A1", Artist: "Ar", Album: "Album 1", AlbumID: "al-1", SourceID: "s1", SourceType: model.SourceLocal, Location: f1, AddedAt: now, ModifiedAt: now},
		{ID: "tr-2", Title: "A2", Artist: "Ar", Album: "Album 1", AlbumID: "al-1", SourceID: "s1", SourceType: model.SourceLocal, Location: f2, AddedAt: now, ModifiedAt: now},
		{ID: "tr-done", Title: "A3", Artist: "Ar", Album: "Album 1", AlbumID: "al-1", SourceID: "s1", SourceType: model.SourceLocal, Location: fDone, ReplayGainTrack: -4.0, AddedAt: now, ModifiedAt: now},
		{ID: "tr-3", Title: "B1", Artist: "Ar", Album: "Album 2", AlbumID: "al-2", SourceID: "s1", SourceType: model.SourceLocal, Location: f3, AddedAt: now, ModifiedAt: now},
		{ID: "tr-unavail", Title: "Gone", Artist: "Ar", Album: "Album 2", AlbumID: "al-2", SourceID: "s1", SourceType: model.SourceLocal, Location: f3, Unavailable: true, AddedAt: now, ModifiedAt: now},
		{ID: "tr-lx", Title: "Online", Artist: "Ar", Album: "Album 2", AlbumID: "al-2", SourceID: "lx", SourceType: "lx", Location: "https://example.com/a.mp3", AddedAt: now, ModifiedAt: now},
	}
	for _, tr := range tracks {
		_ = st.UpsertTrack(tr)
	}

	srv := NewServer(config.Config{
		DataDir:        tmp,
		AdminUser:      "admin",
		AdminPassword:  "secret",
		APIAuthEnabled: true,
	}, st, webdav.NewClient())
	defer srv.Close()

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	// Non-admin rejected
	if rec := doJSON(t, mux, http.MethodPost, "/api/library/maintenance/replaygain", "", "listener1", "pass123"); rec.Code != http.StatusForbidden {
		t.Fatalf("listener batch replaygain = %d, want 403", rec.Code)
	}

	origMeasure := measureReplayGainFunc
	defer func() { measureReplayGainFunc = origMeasure }()

	var inFlight, maxConc, calls atomic.Int32
	gains := map[string]float64{
		f1: -6.0,
		f2: -8.0,
		f3: -5.0,
	}
	measureReplayGainFunc = func(ctx context.Context, ffmpegPath, path string) (float64, error) {
		cur := inFlight.Add(1)
		for {
			prev := maxConc.Load()
			if cur <= prev || maxConc.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer inFlight.Add(-1)
		calls.Add(1)
		time.Sleep(25 * time.Millisecond)
		return gains[path], nil
	}

	// Populate summary cache first so we verify invalidation upon completion
	sumBeforeRec := doJSON(t, mux, http.MethodGet, "/api/library/maintenance/summary", "", "admin", "secret")
	var sumBefore map[string]any
	_ = json.Unmarshal(sumBeforeRec.Body.Bytes(), &sumBefore)
	if int(sumBefore["replayGainCount"].(float64)) != 1 {
		t.Fatalf("expected initial replayGainCount=1, got %v", sumBefore["replayGainCount"])
	}

	// Start batch replaygain
	rec := doJSON(t, mux, http.MethodPost, "/api/library/maintenance/replaygain", "", "admin", "secret")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST replaygain = %d body=%s", rec.Code, rec.Body.String())
	}
	var startResp struct {
		Started bool                 `json:"started"`
		Total   int                  `json:"total"`
		Task    maintenanceTaskState `json:"task"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &startResp); err != nil {
		t.Fatal(err)
	}
	if !startResp.Started || startResp.Total != 3 || startResp.Task.Kind != "replaygain" {
		t.Fatalf("unexpected start response: %+v", startResp)
	}

	// Poll until background task completes
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !srv.getMaintRunner().snapshot().Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	snap := srv.getMaintRunner().snapshot()
	if snap.Running || snap.Updated != 3 || snap.Total != 3 {
		t.Fatalf("unexpected final runner snapshot: %+v", snap)
	}
	if calls.Load() != 3 {
		t.Fatalf("expected exactly 3 measure calls, got %d", calls.Load())
	}
	if maxConc.Load() > 2 {
		t.Fatalf("expected bounded concurrency <= 2, got %d", maxConc.Load())
	}

	// Verify per-track and album average ReplayGain values
	t1, _ := st.GetTrack("tr-1")
	t2, _ := st.GetTrack("tr-2")
	tDone, _ := st.GetTrack("tr-done")
	t3, _ := st.GetTrack("tr-3")
	if t1.ReplayGainTrack != -6.0 || t2.ReplayGainTrack != -8.0 || t3.ReplayGainTrack != -5.0 {
		t.Fatalf("unexpected track gains: t1=%v t2=%v t3=%v", t1.ReplayGainTrack, t2.ReplayGainTrack, t3.ReplayGainTrack)
	}
	// Album 1 average of (-4.0, -6.0, -8.0) = -6.0; Album 2 average of (-5.0) = -5.0
	if t1.ReplayGainAlbum != -6.0 || t2.ReplayGainAlbum != -6.0 || tDone.ReplayGainAlbum != -6.0 {
		t.Fatalf("unexpected album 1 gain avg: t1=%v t2=%v tDone=%v, want -6.0", t1.ReplayGainAlbum, t2.ReplayGainAlbum, tDone.ReplayGainAlbum)
	}
	if t3.ReplayGainAlbum != -5.0 {
		t.Fatalf("unexpected album 2 gain avg: %v, want -5.0", t3.ReplayGainAlbum)
	}

	// Summary cache invalidated -> replayGainCount is now 4
	sumAfterRec := doJSON(t, mux, http.MethodGet, "/api/library/maintenance/summary", "", "admin", "secret")
	var sumAfter map[string]any
	_ = json.Unmarshal(sumAfterRec.Body.Bytes(), &sumAfter)
	if int(sumAfter["replayGainCount"].(float64)) != 4 {
		t.Fatalf("expected replayGainCount=4 after batch scan, got %v", sumAfter["replayGainCount"])
	}

	// Calling again when nothing left returns 200 OK { started: false, total: 0 }
	againRec := doJSON(t, mux, http.MethodPost, "/api/library/maintenance/replaygain", "", "admin", "secret")
	if againRec.Code != http.StatusOK {
		t.Fatalf("second POST replaygain = %d body=%s", againRec.Code, againRec.Body.String())
	}
	var againResp struct {
		Started bool `json:"started"`
		Total   int  `json:"total"`
	}
	_ = json.Unmarshal(againRec.Body.Bytes(), &againResp)
	if againResp.Started || againResp.Total != 0 {
		t.Fatalf("expected {started:false, total:0}, got %+v", againResp)
	}
}
