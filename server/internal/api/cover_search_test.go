package api

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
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

var (
	testJPEGBytes = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01}
	testPNGBytes  = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D}
	testWebPBytes = []byte{'R', 'I', 'F', 'F', 0x24, 0x00, 0x00, 0x00, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' '}
)

func newCoverTestServer(t *testing.T, authEnabled bool) (*Server, *http.ServeMux) {
	t.Helper()
	dataDir := t.TempDir()
	st, err := store.NewJSONStore(dataDir)
	if err != nil {
		t.Fatalf("NewJSONStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cfg := config.Config{
		DataDir:        dataDir,
		APIAuthEnabled: authEnabled,
		AdminUser:      "admin",
		AdminPassword:  "secret",
		AuthSecret:     "test-secret-key",
	}
	srv := NewServer(cfg, st, nil)
	t.Cleanup(srv.Close)
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	return srv, mux
}

func TestValidateExternalCoverURL(t *testing.T) {
	prev := allowLoopbackCoverURLForTest
	allowLoopbackCoverURLForTest = false
	t.Cleanup(func() { allowLoopbackCoverURLForTest = prev })

	blocked := []string{
		"",
		"file:///etc/passwd",
		"ftp://example.com/cover.jpg",
		"javascript:alert(1)",
		"http://127.0.0.1/cover.jpg",
		"http://127.0.0.1:8080/cover.jpg",
		"http://localhost/cover.jpg",
		"http://sub.localhost/cover.jpg",
		"http://10.0.0.5/cover.jpg",
		"http://172.16.0.10/cover.jpg",
		"http://192.168.1.1/cover.jpg",
		"http://169.254.169.254/latest/meta-data",
		"http://[::1]/cover.jpg",
		"http://0.0.0.0/cover.jpg",
	}
	for _, u := range blocked {
		if err := validateExternalCoverURL(u); err == nil {
			t.Errorf("expected URL %q to be rejected, but got nil", u)
		}
	}

	allowed := []string{
		"https://93.184.216.34/cover.jpg",
		"http://1.1.1.1/cover.png",
	}
	for _, u := range allowed {
		if err := validateExternalCoverURL(u); err != nil {
			t.Errorf("expected URL %q to be allowed, got error: %v", u, err)
		}
	}
}

func TestIsOverseasCoverHost(t *testing.T) {
	yes := []string{
		"is1-ssl.mzstatic.com",
		"mzstatic.com",
		"itunes.apple.com",
		"i.scdn.co",
		"image-cdn-ak.spotifycdn.com",
		"open.spotify.com",
		"lh3.googleusercontent.com",
		"yt3.googleusercontent.com",
		"i.ytimg.com",
		"coverartarchive.org",
	}
	for _, h := range yes {
		if !isOverseasCoverHost(h) {
			t.Errorf("expected %q to be classified as overseas cover host", h)
		}
	}
	no := []string{
		"p1.music.126.net",
		"y.gtimg.cn",
		"example.com",
		"notmzstatic.com",
	}
	for _, h := range no {
		if isOverseasCoverHost(h) {
			t.Errorf("expected %q NOT to be classified as overseas cover host", h)
		}
	}
}

func TestDetectCoverImageExt(t *testing.T) {
	if ext, ok := detectCoverImageExt(testJPEGBytes); !ok || ext != ".jpg" {
		t.Fatalf("JPEG detection failed: ext=%q ok=%v", ext, ok)
	}
	if ext, ok := detectCoverImageExt(testPNGBytes); !ok || ext != ".png" {
		t.Fatalf("PNG detection failed: ext=%q ok=%v", ext, ok)
	}
	if ext, ok := detectCoverImageExt(testWebPBytes); !ok || ext != ".webp" {
		t.Fatalf("WebP detection failed: ext=%q ok=%v", ext, ok)
	}
	if _, ok := detectCoverImageExt([]byte("<html>not an image</html>")); ok {
		t.Fatalf("HTML should not pass magic byte check")
	}
	if _, ok := detectCoverImageExt(nil); ok {
		t.Fatalf("empty bytes should not pass magic byte check")
	}
}

func TestTrackCoverCandidates(t *testing.T) {
	srv, mux := newCoverTestServer(t, true)
	_, _ = srv.Store.SaveUser(model.User{Username: "listener", Password: "pw", Role: model.RoleListener})

	itunesSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"resultCount": 2,
			"results": [
				{
					"wrapperType": "track",
					"kind": "song",
					"trackName": "晴天",
					"artistName": "周杰伦",
					"collectionName": "叶惠美",
					"artworkUrl100": "https://is1-ssl.mzstatic.com/image/thumb/a/100x100bb.jpg"
				},
				{
					"wrapperType": "track",
					"kind": "song",
					"trackName": "晴天 (Live)",
					"artistName": "周杰伦",
					"collectionName": "魔天伦世界巡回演唱会",
					"artworkUrl100": "https://is1-ssl.mzstatic.com/image/thumb/b/100x100bb.jpg"
				}
			]
		}`))
	}))
	defer itunesSrv.Close()

	srv.Enricher = &metadata.Enricher{
		BaseURL:    itunesSrv.URL,
		HTTPClient: itunesSrv.Client(),
		Countries:  []string{"cn"},
	}
	_ = srv.saveExtSourcesConfig(extSourcesConfig{
		YTMEnabled:         false,
		MusicBrainzEnabled: false,
	})

	now := time.Now()
	if err := srv.Store.UpsertTrack(model.Track{
		ID:         "tr-1",
		Title:      "晴天",
		Artist:     "周杰伦",
		Album:      "叶惠美",
		AlbumID:    "al-1",
		AddedAt:    now,
		ModifiedAt: now,
	}); err != nil {
		t.Fatalf("UpsertTrack: %v", err)
	}

	// Non-admin must be rejected with 403
	reqUser := httptest.NewRequest(http.MethodPost, "/api/tracks/tr-1/cover-candidates", strings.NewReader(`{}`))
	reqUser.SetBasicAuth("listener", "pw")
	recUser := httptest.NewRecorder()
	mux.ServeHTTP(recUser, reqUser)
	if recUser.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin, got %d", recUser.Code)
	}

	// Admin request returns iTunes 600x600 candidates
	req := httptest.NewRequest(http.MethodPost, "/api/tracks/tr-1/cover-candidates", strings.NewReader(`{}`))
	req.SetBasicAuth("admin", "secret")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Candidates []coverCandidate `json:"candidates"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Candidates) == 0 {
		t.Fatalf("expected at least 1 cover candidate, got 0")
	}
	first := resp.Candidates[0]
	if first.Source != "itunes" || first.SourceLabel != "iTunes 高清" {
		t.Fatalf("unexpected candidate source: %+v", first)
	}
	if !strings.Contains(first.URL, "600x600bb.jpg") {
		t.Fatalf("expected upgraded 600x600 iTunes URL, got %q", first.URL)
	}
}

func TestTrackCoverURLSingleAndApplyToAlbum(t *testing.T) {
	srv, mux := newCoverTestServer(t, false)

	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(testPNGBytes)
		case "/bad.html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>nope</html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer imgSrv.Close()

	now := time.Now()
	tracks := []model.Track{
		{ID: "tr-a1", Title: "Song 1", Artist: "Artist A", Album: "Album X", AlbumID: "al-x", AddedAt: now, ModifiedAt: now},
		{ID: "tr-a2", Title: "Song 2", Artist: "Artist A", Album: "Album X", AlbumID: "al-x", AddedAt: now, ModifiedAt: now},
		{ID: "tr-a3", Title: "Song 3", Artist: "Artist A", Album: "Album X", AlbumID: "al-x", AddedAt: now, ModifiedAt: now},
		{ID: "tr-b1", Title: "Other", Artist: "Artist B", Album: "Album Y", AlbumID: "al-y", AddedAt: now, ModifiedAt: now},
	}
	for _, tr := range tracks {
		if err := srv.Store.UpsertTrack(tr); err != nil {
			t.Fatalf("UpsertTrack %s: %v", tr.ID, err)
		}
	}

	// SSRF protection must block loopback when test override is off
	allowLoopbackCoverURLForTest = false
	ssrfReq := httptest.NewRequest(http.MethodPost, "/api/tracks/tr-a1/cover-url", strings.NewReader(`{"url":"`+imgSrv.URL+`/ok.png"}`))
	ssrfRec := httptest.NewRecorder()
	mux.ServeHTTP(ssrfRec, ssrfReq)
	if ssrfRec.Code != http.StatusBadRequest {
		t.Fatalf("expected SSRF block (400), got %d: %s", ssrfRec.Code, ssrfRec.Body.String())
	}

	// Enable loopback for local httptest server
	allowLoopbackCoverURLForTest = true
	t.Cleanup(func() { allowLoopbackCoverURLForTest = false })

	// Non-image content must be rejected
	badReq := httptest.NewRequest(http.MethodPost, "/api/tracks/tr-a1/cover-url", strings.NewReader(`{"url":"`+imgSrv.URL+`/bad.html"}`))
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-image, got %d: %s", badRec.Code, badRec.Body.String())
	}

	// Single track update
	singleBody, _ := json.Marshal(map[string]any{"url": imgSrv.URL + "/ok.png", "applyToAlbum": false})
	singleReq := httptest.NewRequest(http.MethodPost, "/api/tracks/tr-a1/cover-url", bytes.NewReader(singleBody))
	singleRec := httptest.NewRecorder()
	mux.ServeHTTP(singleRec, singleReq)
	if singleRec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", singleRec.Code, singleRec.Body.String())
	}
	var singleResp struct {
		OK           bool `json:"ok"`
		UpdatedCount int  `json:"updatedCount"`
	}
	if err := json.Unmarshal(singleRec.Body.Bytes(), &singleResp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !singleResp.OK || singleResp.UpdatedCount != 1 {
		t.Fatalf("expected ok=true updatedCount=1, got %+v", singleResp)
	}
	trA1, _ := srv.Store.GetTrack("tr-a1")
	if !trA1.HasCover || !strings.HasSuffix(trA1.CoverPath, ".png") {
		t.Fatalf("expected tr-a1 custom PNG cover, got hasCover=%v path=%q", trA1.HasCover, trA1.CoverPath)
	}
	if _, err := os.Stat(trA1.CoverPath); err != nil {
		t.Fatalf("custom cover file missing: %v", err)
	}
	trA2, _ := srv.Store.GetTrack("tr-a2")
	if trA2.CoverPath != "" {
		t.Fatalf("expected tr-a2 untouched when applyToAlbum=false, got %q", trA2.CoverPath)
	}

	// Apply to whole album
	albumBody, _ := json.Marshal(map[string]any{"url": imgSrv.URL + "/ok.png", "applyToAlbum": true})
	albumReq := httptest.NewRequest(http.MethodPost, "/api/tracks/tr-a1/cover-url", bytes.NewReader(albumBody))
	albumRec := httptest.NewRecorder()
	mux.ServeHTTP(albumRec, albumReq)
	if albumRec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", albumRec.Code, albumRec.Body.String())
	}
	var albumResp struct {
		OK           bool `json:"ok"`
		UpdatedCount int  `json:"updatedCount"`
	}
	if err := json.Unmarshal(albumRec.Body.Bytes(), &albumResp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !albumResp.OK || albumResp.UpdatedCount != 3 {
		t.Fatalf("expected updatedCount=3, got %+v", albumResp)
	}
	for _, id := range []string{"tr-a1", "tr-a2", "tr-a3"} {
		tr, _ := srv.Store.GetTrack(id)
		if tr.CoverPath != trA1.CoverPath || !tr.HasCover {
			t.Errorf("track %s expected cover %q, got %q (hasCover=%v)", id, trA1.CoverPath, tr.CoverPath, tr.HasCover)
		}
	}
	trB1, _ := srv.Store.GetTrack("tr-b1")
	if trB1.CoverPath != "" {
		t.Fatalf("unrelated album track tr-b1 should remain untouched, got %q", trB1.CoverPath)
	}
}

func TestCleanupReplacedTrackKeepCover(t *testing.T) {
	srv, _ := newCoverTestServer(t, false)
	now := time.Now()

	// Case 1: keepCover=true carries over old custom cover even when newTrack already has embedded cover.
	oldCoverPath, err := srv.saveCustomCoverFile("old-1", testJPEGBytes, ".jpg")
	if err != nil {
		t.Fatalf("saveCustomCoverFile: %v", err)
	}
	oldTrack := model.Track{
		ID:         "old-1",
		Title:      "Track",
		Artist:     "Artist",
		CoverPath:  oldCoverPath,
		HasCover:   true,
		AddedAt:    now,
		ModifiedAt: now,
	}
	newTrack := model.Track{
		ID:            "new-1",
		Title:         "Track",
		Artist:        "Artist",
		EmbeddedCover: true,
		HasCover:      true,
		AddedAt:       now,
		ModifiedAt:    now,
	}
	_ = srv.Store.UpsertTrack(oldTrack)
	_ = srv.Store.UpsertTrack(newTrack)

	srv.cleanupReplacedTrack(context.Background(), oldTrack, newTrack, true)

	gotNew, err := srv.Store.GetTrack("new-1")
	if err != nil {
		t.Fatalf("GetTrack new-1: %v", err)
	}
	expectedNewCover := filepath.Join(srv.Cfg.DataDir, "custom_covers", "new-1.jpg")
	if gotNew.CoverPath != expectedNewCover {
		t.Fatalf("expected carried-over cover %q, got %q", expectedNewCover, gotNew.CoverPath)
	}
	if _, err := os.Stat(expectedNewCover); err != nil {
		t.Fatalf("carried-over cover file missing: %v", err)
	}

	// Case 2: keepCover=false still preserves custom cover if newTrack has no cover.
	oldCoverPath2, err := srv.saveCustomCoverFile("old-2", testPNGBytes, ".png")
	if err != nil {
		t.Fatalf("saveCustomCoverFile: %v", err)
	}
	oldTrack2 := model.Track{
		ID:         "old-2",
		Title:      "Track 2",
		Artist:     "Artist",
		CoverPath:  oldCoverPath2,
		HasCover:   true,
		AddedAt:    now,
		ModifiedAt: now,
	}
	newTrack2 := model.Track{
		ID:         "new-2",
		Title:      "Track 2",
		Artist:     "Artist",
		HasCover:   false,
		AddedAt:    now,
		ModifiedAt: now,
	}
	_ = srv.Store.UpsertTrack(oldTrack2)
	_ = srv.Store.UpsertTrack(newTrack2)

	srv.cleanupReplacedTrack(context.Background(), oldTrack2, newTrack2, false)

	gotNew2, err := srv.Store.GetTrack("new-2")
	if err != nil {
		t.Fatalf("GetTrack new-2: %v", err)
	}
	if !gotNew2.HasCover || !strings.HasSuffix(gotNew2.CoverPath, "new-2.png") {
		t.Fatalf("expected automatic custom cover carry-over, got hasCover=%v path=%q", gotNew2.HasCover, gotNew2.CoverPath)
	}
}

func TestTryAutoFetchITunesCover(t *testing.T) {
	srv, _ := newCoverTestServer(t, false)
	allowLoopbackCoverURLForTest = true
	t.Cleanup(func() { allowLoopbackCoverURLForTest = false })

	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(testJPEGBytes)
	}))
	defer imgSrv.Close()

	itunesSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"resultCount": 1,
			"results": [{
				"wrapperType": "track",
				"kind": "song",
				"trackName": "稻香",
				"artistName": "周杰伦",
				"collectionName": "魔杰座",
				"artworkUrl100": "` + imgSrv.URL + `/100x100bb.jpg"
			}]
		}`))
	}))
	defer itunesSrv.Close()

	srv.Enricher = &metadata.Enricher{
		BaseURL:    itunesSrv.URL,
		HTTPClient: itunesSrv.Client(),
		Countries:  []string{"cn"},
	}
	_ = srv.saveExtSourcesConfig(extSourcesConfig{
		YTMEnabled:         false,
		MusicBrainzEnabled: false,
	})

	ok := srv.tryAutoFetchITunesCover(context.Background(), model.Track{
		ID:     "tr-auto-1",
		Title:  "稻香",
		Artist: "周杰伦",
	})
	if !ok {
		t.Fatalf("expected tryAutoFetchITunesCover to succeed for high-confidence match")
	}
	if cached, found := srv.findCachedCoverFile("tr-auto-1"); !found || cached == "" {
		t.Fatalf("expected cached cover file for tr-auto-1")
	}

	// Low-confidence mismatch should not cache
	okLow := srv.tryAutoFetchITunesCover(context.Background(), model.Track{
		ID:     "tr-auto-2",
		Title:  "Completely Different Song XYZ",
		Artist: "Unknown Person",
	})
	if okLow {
		t.Fatalf("expected tryAutoFetchITunesCover to skip low-confidence match")
	}
}

func TestTrackCoverCandidatesIncludesYouTubeAndMusicBrainz(t *testing.T) {
	srv, mux := newCoverTestServer(t, false)

	itunesSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"resultCount": 1, "results": [{"wrapperType":"track","kind":"song","trackName":"天空之城","artistName":"李志","collectionName":"我爱南京","artworkUrl100":"https://is1-ssl.mzstatic.com/image/thumb/a/100x100bb.jpg"}]}`))
	}))
	defer itunesSrv.Close()

	ytmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"contents": map[string]any{
				"items": []any{
					map[string]any{
						"musicResponsiveListItemRenderer": map[string]any{
							"playlistItemData": map[string]any{"videoId": "skyCity1234"},
							"thumbnail": map[string]any{
								"musicThumbnailRenderer": map[string]any{
									"thumbnail": map[string]any{
										"thumbnails": []any{
											map[string]any{"url": "https://lh3.googleusercontent.com/skycity=w120-h120-l90-rj"},
										},
									},
								},
							},
							"flexColumns": []any{
								map[string]any{"musicResponsiveListItemFlexColumnRenderer": map[string]any{"text": map[string]any{"runs": []any{map[string]any{"text": "天空の城 (2009 Studio)"}}}}},
								map[string]any{"musicResponsiveListItemFlexColumnRenderer": map[string]any{"text": map[string]any{"runs": []any{map[string]any{"text": "Song"}, map[string]any{"text": " • "}, map[string]any{"text": "Li Zhi"}, map[string]any{"text": " • "}, map[string]any{"text": "我爱南京"}}}}},
							},
						},
					},
				},
			},
		})
	}))
	defer ytmSrv.Close()

	mbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"recordings": []map[string]any{
				{
					"id":    "rec-sky",
					"score": 99,
					"title": "天空之城",
					"artist-credit": []map[string]any{
						{"name": "李志", "artist": map[string]any{"name": "李志"}},
					},
					"releases": []map[string]any{
						{"id": "rel-sky-999", "title": "我爱南京", "status": "Official", "release-group": map[string]any{"primary-type": "Album"}},
					},
				},
			},
		})
	}))
	defer mbSrv.Close()

	origYTM, origMB, origCAA, origGap := ytmAPIBase, musicBrainzAPIBase, coverArtArchiveBase, mbMinInterval
	ytmAPIBase = ytmSrv.URL
	musicBrainzAPIBase = mbSrv.URL
	coverArtArchiveBase = "https://coverartarchive.org"
	mbMinInterval = 0
	defer func() {
		ytmAPIBase = origYTM
		musicBrainzAPIBase = origMB
		coverArtArchiveBase = origCAA
		mbMinInterval = origGap
	}()

	srv.Enricher = &metadata.Enricher{
		BaseURL:    itunesSrv.URL,
		HTTPClient: itunesSrv.Client(),
		Countries:  []string{"cn"},
	}
	_ = srv.saveExtSourcesConfig(extSourcesConfig{
		YTMEnabled:         true,
		MusicBrainzEnabled: true,
	})
	now := time.Now()
	_ = srv.Store.UpsertTrack(model.Track{ID: "tr-sky", Title: "天空之城", Artist: "李志", Album: "我爱南京", AlbumID: "al-sky", AddedAt: now, ModifiedAt: now})

	req := httptest.NewRequest(http.MethodPost, "/api/tracks/tr-sky/cover-candidates", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Candidates []coverCandidate `json:"candidates"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	seenSource := make(map[string]coverCandidate)
	for _, c := range resp.Candidates {
		seenSource[c.Source] = c
	}
	if _, ok := seenSource["itunes"]; !ok {
		t.Fatalf("expected itunes candidate in %+v", resp.Candidates)
	}
	ytmCand, ok := seenSource["ytm"]
	if !ok {
		t.Fatalf("expected ytm candidate in %+v", resp.Candidates)
	}
	if ytmCand.URL != "https://lh3.googleusercontent.com/skycity=w600-h600-l90-rj" {
		t.Fatalf("expected upgraded w600-h600 YTM cover URL, got %q", ytmCand.URL)
	}
	mbCand, ok := seenSource["musicbrainz"]
	if !ok || !strings.Contains(mbCand.URL, "/release/rel-sky-999/front-500") {
		t.Fatalf("expected musicbrainz candidate, got %+v", mbCand)
	}
}

func TestHandleCoverProxyAuthSSRFAndContent(t *testing.T) {
	srv, mux := newCoverTestServer(t, true)
	_, _ = srv.Store.SaveUser(model.User{Username: "listener", Password: "pw", Role: model.RoleListener})

	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cover.webp":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(testWebPBytes)
		case "/bad.html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>nope</html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer imgSrv.Close()

	// 1. Requires login
	reqUnauth := httptest.NewRequest(http.MethodGet, "/api/cover/proxy?url="+url.QueryEscape(imgSrv.URL+"/cover.webp"), nil)
	recUnauth := httptest.NewRecorder()
	mux.ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", recUnauth.Code)
	}

	// 2. SSRF blocks loopback / private / non-http schemes
	allowLoopbackCoverURLForTest = false
	for _, blockedURL := range []string{
		imgSrv.URL + "/cover.webp",
		"http://127.0.0.1/secret.png",
		"http://192.168.1.10/cover.jpg",
		"file:///etc/passwd",
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/cover/proxy?url="+url.QueryEscape(blockedURL), nil)
		req.SetBasicAuth("listener", "pw")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected SSRF block (400) for %q, got %d: %s", blockedURL, rec.Code, rec.Body.String())
		}
	}

	// 3. With test loopback enabled: rejects non-image HTML and proxies valid WebP with security headers
	allowLoopbackCoverURLForTest = true
	t.Cleanup(func() { allowLoopbackCoverURLForTest = false })

	reqBad := httptest.NewRequest(http.MethodGet, "/api/cover/proxy?url="+url.QueryEscape(imgSrv.URL+"/bad.html"), nil)
	reqBad.SetBasicAuth("listener", "pw")
	recBad := httptest.NewRecorder()
	mux.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-image HTML, got %d", recBad.Code)
	}

	reqOK := httptest.NewRequest(http.MethodGet, "/api/cover/proxy?url="+url.QueryEscape(imgSrv.URL+"/cover.webp"), nil)
	reqOK.SetBasicAuth("listener", "pw")
	recOK := httptest.NewRecorder()
	mux.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid WebP proxy, got %d: %s", recOK.Code, recOK.Body.String())
	}
	if ct := recOK.Header().Get("Content-Type"); ct != "image/webp" {
		t.Fatalf("expected Content-Type image/webp, got %q", ct)
	}
	if cc := recOK.Header().Get("Cache-Control"); cc != "private, max-age=3600" {
		t.Fatalf("expected Cache-Control 'private, max-age=3600', got %q", cc)
	}
	if xcto := recOK.Header().Get("X-Content-Type-Options"); xcto != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options 'nosniff', got %q", xcto)
	}
	if !bytes.Equal(recOK.Body.Bytes(), testWebPBytes) {
		t.Fatalf("proxied image bytes mismatch")
	}
}

func TestTrackCoverUploadApplyToAlbum(t *testing.T) {
	srv, mux := newCoverTestServer(t, false)
	now := time.Now()
	tracks := []model.Track{
		{ID: "up-1", Title: "T1", Artist: "A", Album: "Alb", AlbumID: "al-up", AddedAt: now, ModifiedAt: now},
		{ID: "up-2", Title: "T2", Artist: "A", Album: "Alb", AlbumID: "al-up", AddedAt: now, ModifiedAt: now},
		{ID: "up-3", Title: "T3", Artist: "A", Album: "Alb", AlbumID: "al-up", AddedAt: now, ModifiedAt: now},
		{ID: "other-1", Title: "O1", Artist: "B", Album: "Other", AlbumID: "al-other", AddedAt: now, ModifiedAt: now},
	}
	for _, tr := range tracks {
		if err := srv.Store.UpsertTrack(tr); err != nil {
			t.Fatalf("UpsertTrack: %v", err)
		}
	}

	// 1. Multipart upload without applyToAlbum -> updatedCount=1
	var buf1 bytes.Buffer
	mw1 := multipart.NewWriter(&buf1)
	fw1, _ := mw1.CreateFormFile("file", "cover.jpg")
	_, _ = fw1.Write(testJPEGBytes)
	_ = mw1.Close()

	req1 := httptest.NewRequest(http.MethodPut, "/api/tracks/up-1/cover", &buf1)
	req1.Header.Set("Content-Type", mw1.FormDataContentType())
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec1.Code, rec1.Body.String())
	}
	var resp1 struct {
		OK           bool `json:"ok"`
		UpdatedCount int  `json:"updatedCount"`
	}
	_ = json.Unmarshal(rec1.Body.Bytes(), &resp1)
	if !resp1.OK || resp1.UpdatedCount != 1 {
		t.Fatalf("expected ok=true updatedCount=1, got %+v", resp1)
	}
	if tr2, _ := srv.Store.GetTrack("up-2"); tr2.CoverPath != "" {
		t.Fatalf("expected up-2 untouched when applyToAlbum=false, got %q", tr2.CoverPath)
	}

	// 2. Multipart upload with form field applyToAlbum=1 -> updatedCount=3
	var buf2 bytes.Buffer
	mw2 := multipart.NewWriter(&buf2)
	_ = mw2.WriteField("applyToAlbum", "1")
	fw2, _ := mw2.CreateFormFile("file", "cover.png")
	_, _ = fw2.Write(testPNGBytes)
	_ = mw2.Close()

	req2 := httptest.NewRequest(http.MethodPut, "/api/tracks/up-1/cover", &buf2)
	req2.Header.Set("Content-Type", mw2.FormDataContentType())
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec2.Code, rec2.Body.String())
	}
	var resp2 struct {
		OK           bool `json:"ok"`
		UpdatedCount int  `json:"updatedCount"`
	}
	_ = json.Unmarshal(rec2.Body.Bytes(), &resp2)
	if !resp2.OK || resp2.UpdatedCount != 3 {
		t.Fatalf("expected ok=true updatedCount=3, got %+v", resp2)
	}
	tr1, _ := srv.Store.GetTrack("up-1")
	for _, id := range []string{"up-1", "up-2", "up-3"} {
		tr, _ := srv.Store.GetTrack(id)
		if !tr.HasCover || tr.CoverPath != tr1.CoverPath || !strings.HasSuffix(tr.CoverPath, ".png") {
			t.Errorf("track %s expected PNG cover %q, got hasCover=%v path=%q", id, tr1.CoverPath, tr.HasCover, tr.CoverPath)
		}
	}
	if trOther, _ := srv.Store.GetTrack("other-1"); trOther.CoverPath != "" {
		t.Fatalf("unrelated album track should remain untouched, got %q", trOther.CoverPath)
	}

	// 3. Raw upload with query param applyToAlbum=true -> updatedCount=3
	req3 := httptest.NewRequest(http.MethodPut, "/api/tracks/up-1/cover?applyToAlbum=true", bytes.NewReader(testWebPBytes))
	rec3 := httptest.NewRecorder()
	mux.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("expected 200 for query applyToAlbum=true, got %d: %s", rec3.Code, rec3.Body.String())
	}
	var resp3 struct {
		OK           bool `json:"ok"`
		UpdatedCount int  `json:"updatedCount"`
	}
	_ = json.Unmarshal(rec3.Body.Bytes(), &resp3)
	if !resp3.OK || resp3.UpdatedCount != 3 {
		t.Fatalf("expected ok=true updatedCount=3 for query param, got %+v", resp3)
	}
}
