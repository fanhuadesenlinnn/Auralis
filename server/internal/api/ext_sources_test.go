package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"openmusic/server/internal/config"
	"openmusic/server/internal/lxsource"
	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
)

func newExtSourcesTestServer(t *testing.T, authEnabled bool) (*Server, func()) {
	t.Helper()
	st, err := store.NewSQLiteStore(filepath.Join(t.TempDir(), "ext_test.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	srv := &Server{
		Cfg:   config.Config{DataDir: t.TempDir(), APIAuthEnabled: authEnabled},
		Store: st,
	}
	return srv, func() { _ = st.Close() }
}

func TestExtSourcesSettingsPersistenceAndAuth(t *testing.T) {
	srv, cleanup := newExtSourcesTestServer(t, true)
	defer cleanup()

	// Non-admin request must be rejected with 403
	req := httptest.NewRequest(http.MethodGet, "/api/settings/ext-sources", nil)
	rr := httptest.NewRecorder()
	srv.handleExtSourcesSettings(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin, got %d", rr.Code)
	}

	adminCtx := context.WithValue(context.Background(), ctxUserKey, model.User{Username: "admin", Role: model.RoleAdmin})

	// GET defaults
	req = httptest.NewRequest(http.MethodGet, "/api/settings/ext-sources", nil).WithContext(adminCtx)
	rr = httptest.NewRecorder()
	srv.handleExtSourcesSettings(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var got extSourcesConfig
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal defaults: %v", err)
	}
	if !got.BilibiliEnabled || got.BilibiliSearch || !got.YTMEnabled || got.YTMSearch || !got.MusicBrainzEnabled {
		t.Fatalf("unexpected default config: %+v", got)
	}

	// PUT partial update (enable BilibiliSearch, disable MusicBrainzEnabled)
	body := `{"bilibiliSearch":true,"musicbrainzEnabled":false}`
	req = httptest.NewRequest(http.MethodPut, "/api/settings/ext-sources", strings.NewReader(body)).WithContext(adminCtx)
	rr = httptest.NewRecorder()
	srv.handleExtSourcesSettings(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT expected 200, got %d: %s", rr.Code, rr.Body.String())
	}

	// Re-read from store and verify persistence
	persisted := srv.getExtSourcesConfig()
	if !persisted.BilibiliEnabled || !persisted.BilibiliSearch || !persisted.YTMEnabled || persisted.YTMSearch || persisted.MusicBrainzEnabled {
		t.Fatalf("unexpected persisted config: %+v", persisted)
	}
}

func TestBilibiliSearchAndResolveDASH(t *testing.T) {
	var seenReferer atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") == bilibiliSearchReferer {
			seenReferer.Store(true)
		}
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"b_3": "test-b3", "b_4": "test-b4"},
			})
		case "/":
			http.SetCookie(w, &http.Cookie{Name: "b_nut", Value: "1700000000"})
			w.WriteHeader(http.StatusOK)
		case "/x/web-interface/search/type":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"result": []map[string]any{
						{
							"bvid":     "BV1xx411c7mD",
							"title":    `周杰伦 - <em class="keyword">晴天</em> &amp; 官方版`,
							"author":   "杰威尔音乐",
							"duration": "04:29",
							"pic":      "//i0.hdslb.com/bfs/archive/qingtian.jpg",
						},
						{
							"bvid":     "BV1yy411c7mE",
							"title":    "晴天 (Live 1小时循环)",
							"author":   "MusicBot",
							"duration": "1:02:05",
							"pic":      "https://i0.hdslb.com/bfs/archive/live.jpg",
						},
					},
				},
			})
		case "/x/web-interface/view":
			if r.URL.Query().Get("bvid") != "BV1xx411c7mD" {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"cid": 987654321,
				},
			})
		case "/x/player/playurl":
			if r.URL.Query().Get("cid") != "987654321" || r.URL.Query().Get("fnval") != "16" {
				http.Error(w, "bad query", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"dash": map[string]any{
						"audio": []map[string]any{
							{"id": 30216, "bandwidth": 64000, "baseUrl": "https://upos.bilivideo.com/low.m4s"},
							{"id": 30280, "bandwidth": 192000, "baseUrl": "https://upos.bilivideo.com/high.m4s"},
							{"id": 30232, "bandwidth": 128000, "baseUrl": "https://upos.bilivideo.com/mid.m4s"},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	origBase := bilibiliAPIBase
	origWeb := bilibiliWebBase
	bilibiliAPIBase = ts.URL
	bilibiliWebBase = ts.URL
	defaultBiliSession.reset()
	defer func() {
		bilibiliAPIBase = origBase
		bilibiliWebBase = origWeb
		defaultBiliSession.reset()
	}()

	hits, err := searchBilibiliAudio(context.Background(), "晴天 周杰伦", 1, 5)
	if err != nil {
		t.Fatalf("searchBilibiliAudio: %v", err)
	}
	if !seenReferer.Load() {
		t.Fatalf("expected Referer: %s header on Bilibili request", bilibiliSearchReferer)
	}
	if len(hits) != 2 {
		t.Fatalf("expected 2 hits, got %d", len(hits))
	}
	if hits[0].ID != "BV1xx411c7mD" {
		t.Fatalf("unexpected bvid: %q", hits[0].ID)
	}
	if hits[0].Title != "周杰伦 - 晴天 & 官方版" {
		t.Fatalf("expected stripped HTML title, got %q", hits[0].Title)
	}
	if hits[0].Duration != 269 {
		t.Fatalf("expected duration 269s, got %d", hits[0].Duration)
	}
	if hits[0].Cover != "https://i0.hdslb.com/bfs/archive/qingtian.jpg" {
		t.Fatalf("expected https normalized cover, got %q", hits[0].Cover)
	}
	if hits[1].Duration != 3725 {
		t.Fatalf("expected H:MM:SS duration 3725s, got %d", hits[1].Duration)
	}

	audioURL, headers, err := resolveBilibiliAudioURL(context.Background(), "BV1xx411c7mD")
	if err != nil {
		t.Fatalf("resolveBilibiliAudioURL: %v", err)
	}
	if audioURL != "https://upos.bilivideo.com/high.m4s" {
		t.Fatalf("expected highest bandwidth DASH audio URL, got %q", audioURL)
	}
	if headers["Referer"] != bilibiliReferer {
		t.Fatalf("expected Referer header %q, got %q", bilibiliReferer, headers["Referer"])
	}
}

func TestYouTubeMusicSearchParsing(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/youtubei/v1/search" {
			http.NotFound(w, r)
			return
		}
		var reqBody map[string]any
		_ = json.NewDecoder(r.Body).Decode(&reqBody)
		ctxMap, _ := reqBody["context"].(map[string]any)
		clientMap, _ := ctxMap["client"].(map[string]any)
		if clientMap["clientName"] != "WEB_REMIX" {
			http.Error(w, "missing WEB_REMIX", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"contents": map[string]any{
				"items": []any{
					map[string]any{
						"musicResponsiveListItemRenderer": map[string]any{
							"playlistItemData": map[string]any{"videoId": "dQw4w9WgXcQ"},
							"thumbnail": map[string]any{
								"musicThumbnailRenderer": map[string]any{
									"thumbnail": map[string]any{
										"thumbnails": []any{
											map[string]any{"url": "https://lh3.googleusercontent.com/small.jpg"},
											map[string]any{"url": "https://lh3.googleusercontent.com/large.jpg"},
										},
									},
								},
							},
							"flexColumns": []any{
								map[string]any{
									"musicResponsiveListItemFlexColumnRenderer": map[string]any{
										"text": map[string]any{
											"runs": []any{map[string]any{"text": "Never Gonna Give You Up"}},
										},
									},
								},
								map[string]any{
									"musicResponsiveListItemFlexColumnRenderer": map[string]any{
										"text": map[string]any{
											"runs": []any{
												map[string]any{"text": "Song"},
												map[string]any{"text": " • "},
												map[string]any{"text": "Rick Astley"},
												map[string]any{"text": " • "},
												map[string]any{"text": "Whenever You Need Somebody"},
												map[string]any{"text": " • "},
												map[string]any{"text": "3:33"},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		})
	}))
	defer ts.Close()

	origBase := ytmAPIBase
	ytmAPIBase = ts.URL
	defer func() { ytmAPIBase = origBase }()

	hits, err := searchYouTubeMusic(context.Background(), ts.Client(), "Never Gonna Give You Up", 5)
	if err != nil {
		t.Fatalf("searchYouTubeMusic: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("expected 1 YTM hit, got %d", len(hits))
	}
	h := hits[0]
	if h.ID != "dQw4w9WgXcQ" || h.Title != "Never Gonna Give You Up" || h.Artist != "Rick Astley" || h.Album != "Whenever You Need Somebody" || h.Duration != 213 || h.Cover != "https://lh3.googleusercontent.com/large.jpg" {
		t.Fatalf("unexpected YTM hit: %+v", h)
	}
}

func TestMusicBrainzCoverLookup(t *testing.T) {
	var seenUA atomic.Value
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenUA.Store(r.Header.Get("User-Agent"))
		if r.URL.Path != "/ws/2/recording/" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"recordings": []map[string]any{
				{
					"id":    "rec-1",
					"score": 98,
					"title": "晴天",
					"artist-credit": []map[string]any{
						{"name": "周杰伦", "artist": map[string]any{"name": "周杰伦"}},
					},
					"releases": []map[string]any{
						{
							"id":     "rel-comp-111",
							"title":  "周杰伦精选集",
							"status": "Official",
							"release-group": map[string]any{
								"primary-type":    "Album",
								"secondary-types": []string{"Compilation"},
							},
						},
						{
							"id":     "rel-orig-222",
							"title":  "叶惠美",
							"status": "Official",
							"release-group": map[string]any{
								"primary-type": "Album",
							},
						},
					},
				},
			},
		})
	}))
	defer ts.Close()

	origMB := musicBrainzAPIBase
	origCAA := coverArtArchiveBase
	origInterval := mbMinInterval
	musicBrainzAPIBase = ts.URL
	coverArtArchiveBase = "https://coverartarchive.org"
	mbMinInterval = 0
	defer func() {
		musicBrainzAPIBase = origMB
		coverArtArchiveBase = origCAA
		mbMinInterval = origInterval
	}()

	coverURL, albumName, ok := lookupMusicBrainzCover(context.Background(), ts.Client(), "晴天", "周杰伦", "叶惠美")
	if !ok {
		t.Fatalf("expected MusicBrainz lookup to succeed")
	}
	if ua, _ := seenUA.Load().(string); ua != musicBrainzUserAgent {
		t.Fatalf("expected User-Agent %q, got %q", musicBrainzUserAgent, ua)
	}
	if coverURL != "https://coverartarchive.org/release/rel-orig-222/front-500" {
		t.Fatalf("expected original album 500px CAA URL, got %q", coverURL)
	}
	if albumName != "叶惠美" {
		t.Fatalf("expected album name 叶惠美, got %q", albumName)
	}
}

func TestTier2FallbackSkippedWhenLosslessOnly(t *testing.T) {
	var biliCalls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		biliCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"result": []any{}}})
	}))
	defer ts.Close()

	origBili := bilibiliAPIBase
	origWeb := bilibiliWebBase
	bilibiliAPIBase = ts.URL
	bilibiliWebBase = ts.URL
	defaultBiliSession.reset()
	defer func() {
		bilibiliAPIBase = origBili
		bilibiliWebBase = origWeb
		defaultBiliSession.reset()
	}()

	srv, cleanup := newExtSourcesTestServer(t, false)
	defer cleanup()
	// Enable Bilibili, disable YTM so test only hits local mock Bilibili
	_ = srv.saveExtSourcesConfig(extSourcesConfig{
		BilibiliEnabled:    true,
		BilibiliSearch:     false,
		YTMEnabled:         false,
		YTMSearch:          false,
		MusicBrainzEnabled: true,
	})

	dm := &downloadManager{srv: srv}

	// Case 1: LosslessOnly == true -> Tier 2 MUST be skipped (0 calls to Bilibili)
	jobLossless := &model.DownloadJob{
		ID:           "job-ll",
		Title:        "晴天",
		Artist:       "周杰伦",
		Duration:     269,
		LosslessOnly: true,
	}
	_, err := dm.runAutoResolveDownload(context.Background(), jobLossless, saveToLibraryParams{Title: "晴天", Artist: "周杰伦", LosslessOnly: true}, nil)
	if err == nil {
		t.Fatalf("expected error when LX unavailable in LosslessOnly mode")
	}
	if biliCalls.Load() != 0 {
		t.Fatalf("expected 0 Bilibili calls when LosslessOnly=true, got %d", biliCalls.Load())
	}

	// Case 2: LosslessOnly == false -> Tier 2 fallback IS invoked
	jobNormal := &model.DownloadJob{
		ID:           "job-norm",
		Title:        "晴天",
		Artist:       "周杰伦",
		Duration:     269,
		LosslessOnly: false,
	}
	_, _ = dm.runAutoResolveDownload(context.Background(), jobNormal, saveToLibraryParams{Title: "晴天", Artist: "周杰伦"}, nil)
	if biliCalls.Load() == 0 {
		t.Fatalf("expected Tier 2 Bilibili fallback to be queried when LosslessOnly=false")
	}
}

func TestScoreExtAudioCandidateGuardrails(t *testing.T) {
	good := extAudioHit{Source: "bili", ID: "BV1", Title: "【官方MV】周杰伦 - 晴天", Artist: "杰威尔音乐", Duration: 275}
	if sc := scoreExtAudioCandidate(good, "晴天", "周杰伦", 269); sc < 0.68 {
		t.Fatalf("expected good Bilibili candidate to pass (>=0.68), got %.3f", sc)
	}

	tooLong := extAudioHit{Source: "bili", ID: "BV2", Title: "周杰伦 - 晴天", Artist: "周杰伦", Duration: 330}
	if sc := scoreExtAudioCandidate(tooLong, "晴天", "周杰伦", 269); sc != 0 {
		t.Fatalf("expected >45s duration diff (61s) to be hard rejected (0), got %.3f", sc)
	}

	cover := extAudioHit{Source: "bili", ID: "BV3", Title: "晴天 (翻唱) - 周杰伦", Artist: "翻唱UP", Duration: 269}
	if sc := scoreExtAudioCandidate(cover, "晴天", "周杰伦", 269); sc >= 0.68 {
		t.Fatalf("expected cover variant to be penalized below 0.68, got %.3f", sc)
	}
}

func TestHandleLXSearchAndResolveBilibili(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/web-interface/search/type":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"result": []map[string]any{
						{"bvid": "BV1test12345", "title": "<em>晴天</em>", "author": "周杰伦", "duration": "04:29", "pic": "//i0.hdslb.com/p.jpg"},
					},
				},
			})
		case "/x/web-interface/view":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"cid": 12345}})
		case "/x/player/playurl":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"dash": map[string]any{
						"audio": []map[string]any{
							{"id": 30280, "bandwidth": 192000, "baseUrl": "https://upos.bilivideo.com/audio.m4s"},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	origBili := bilibiliAPIBase
	origWeb := bilibiliWebBase
	bilibiliAPIBase = ts.URL
	bilibiliWebBase = ts.URL
	defaultBiliSession.reset()
	defer func() {
		bilibiliAPIBase = origBili
		bilibiliWebBase = origWeb
		defaultBiliSession.reset()
	}()

	srv, cleanup := newExtSourcesTestServer(t, false)
	defer cleanup()
	_ = srv.saveExtSourcesConfig(extSourcesConfig{
		BilibiliEnabled:    true,
		BilibiliSearch:     true,
		YTMEnabled:         false,
		YTMSearch:          false,
		MusicBrainzEnabled: true,
	})

	// Search with source=bili
	req := httptest.NewRequest(http.MethodGet, "/api/lx/search?q=晴天&source=bili", nil)
	rr := httptest.NewRecorder()
	srv.handleLX(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("search expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var sr struct {
		Results []struct {
			Token  string `json:"token"`
			Source string `json:"source"`
			Name   string `json:"name"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &sr); err != nil {
		t.Fatalf("unmarshal search: %v", err)
	}
	if len(sr.Results) != 1 || sr.Results[0].Token != "bili:BV1test12345" || sr.Results[0].Source != "bili" {
		t.Fatalf("unexpected search results: %+v", sr.Results)
	}

	// Resolve bili: token
	resBody := bytes.NewBufferString(`{"token":"bili:BV1test12345","quality":"128k"}`)
	req = httptest.NewRequest(http.MethodPost, "/api/lx/resolve", resBody)
	rr = httptest.NewRecorder()
	srv.handleLX(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("resolve expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var resolved struct {
		URL       string `json:"url"`
		StreamURL string `json:"streamUrl"`
		Source    string `json:"source"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resolved); err != nil {
		t.Fatalf("unmarshal resolve: %v", err)
	}
	if resolved.URL != "https://upos.bilivideo.com/audio.m4s" || !strings.HasPrefix(resolved.StreamURL, "/api/lx/stream?token=ext_") || resolved.Source != "bili" {
		t.Fatalf("unexpected resolve result: %+v", resolved)
	}
	_ = time.Now()
}

func TestUnifiedSearchRelevanceRanking(t *testing.T) {
	// Exact YTM & Bilibili matches must outrank noisy LX lossless rows,
	// while an exact LX lossless match still wins the small quality tie-breaker.
	results := []lxsource.SearchResult{
		{Token: "lx:noisy-dj", Source: "wy", Name: "晴天 (DJ版 Remix)", Singer: "DJ小王", Qualitys: []string{"flac24bit", "flac"}},
		{Token: "lx:partial", Source: "tx", Name: "晴天雨天都是你", Singer: "网络歌手", Qualitys: []string{"flac"}},
		{Token: "lx:exact-flac", Source: "wy", Name: "晴天", Singer: "周杰伦", Qualitys: []string{"flac", "320k"}},
		{Token: "bili:BV1exact", Source: "bili", Name: "晴天", Singer: "周杰伦", Qualitys: []string{"128k"}},
		{Token: "ytm:exact123", Source: "ytm", Name: "晴天", Singer: "周杰伦", Qualitys: []string{"128k"}},
	}

	rankUnifiedSearchResults(results, "周杰伦 晴天")

	// Top 3 must be the 3 exact matches (with LX FLAC tie-breaking first), followed by partial, then DJ noise.
	if results[0].Token != "lx:exact-flac" {
		t.Fatalf("expected exact LX FLAC at #1, got %+v", results)
	}
	topExt := map[string]bool{results[1].Token: true, results[2].Token: true}
	if !topExt["bili:BV1exact"] || !topExt["ytm:exact123"] {
		t.Fatalf("expected exact bili & ytm matches at #2/#3 ahead of noisy LX rows, got order: %s, %s, %s, %s, %s",
			results[0].Token, results[1].Token, results[2].Token, results[3].Token, results[4].Token)
	}
	if results[4].Token != "lx:noisy-dj" {
		t.Fatalf("expected noisy DJ remix LX row last, got %+v", results[4])
	}

	// When LX only has noisy rows, exact YTM match must rank #1.
	ytmCase := []lxsource.SearchResult{
		{Token: "lx:noise1", Source: "kw", Name: "Never Gonna Give You Up (Karaoke 伴奏)", Singer: "Backing Track", Qualitys: []string{"flac"}},
		{Token: "lx:noise2", Source: "wy", Name: "Never Gonna Let You Go", Singer: "Other Artist", Qualitys: []string{"flac24bit"}},
		{Token: "ytm:dQw4w9WgXcQ", Source: "ytm", Name: "Never Gonna Give You Up", Singer: "Rick Astley", Qualitys: []string{"128k"}},
	}
	rankUnifiedSearchResults(ytmCase, "Never Gonna Give You Up Rick Astley")
	if ytmCase[0].Token != "ytm:dQw4w9WgXcQ" {
		t.Fatalf("expected exact YTM match to rank #1 over noisy LX FLAC rows, got %+v", ytmCase)
	}
}

func TestHandleLXSearchSourceFilterYTMAndBili(t *testing.T) {
	biliTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"result": []map[string]any{
					{"bvid": "BV1onlybili", "title": "夜曲", "author": "周杰伦", "duration": "03:46", "pic": "//i0.hdslb.com/p.jpg"},
				},
			},
		})
	}))
	defer biliTS.Close()

	ytmTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"contents": map[string]any{
				"items": []any{
					map[string]any{
						"musicResponsiveListItemRenderer": map[string]any{
							"playlistItemData": map[string]any{"videoId": "ytmOnly1234"},
							"flexColumns": []any{
								map[string]any{
									"musicResponsiveListItemFlexColumnRenderer": map[string]any{
										"text": map[string]any{"runs": []any{map[string]any{"text": "夜曲"}}},
									},
								},
								map[string]any{
									"musicResponsiveListItemFlexColumnRenderer": map[string]any{
										"text": map[string]any{"runs": []any{
											map[string]any{"text": "Song"},
											map[string]any{"text": " • "},
											map[string]any{"text": "周杰伦"},
											map[string]any{"text": " • "},
											map[string]any{"text": "3:46"},
										}},
									},
								},
							},
						},
					},
				},
			},
		})
	}))
	defer ytmTS.Close()

	origBili, origWeb, origYTM := bilibiliAPIBase, bilibiliWebBase, ytmAPIBase
	bilibiliAPIBase, bilibiliWebBase, ytmAPIBase = biliTS.URL, biliTS.URL, ytmTS.URL
	defaultBiliSession.reset()
	defaultYTMContCache.clear()
	defer func() {
		bilibiliAPIBase = origBili
		bilibiliWebBase = origWeb
		ytmAPIBase = origYTM
		defaultBiliSession.reset()
		defaultYTMContCache.clear()
	}()

	srv, cleanup := newExtSourcesTestServer(t, false)
	defer cleanup()
	_ = srv.saveExtSourcesConfig(extSourcesConfig{
		BilibiliEnabled: true,
		BilibiliSearch:  true,
		YTMEnabled:      true,
		YTMSearch:       true,
	})

	// source=ytm must return only ytm
	req := httptest.NewRequest(http.MethodGet, "/api/lx/search?q=夜曲&source=ytm", nil)
	rr := httptest.NewRecorder()
	srv.handleLX(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("source=ytm expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var ytmResp struct {
		Results []lxsource.SearchResult `json:"results"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &ytmResp); err != nil {
		t.Fatalf("unmarshal ytm resp: %v", err)
	}
	if len(ytmResp.Results) != 1 || ytmResp.Results[0].Source != "ytm" || ytmResp.Results[0].Token != "ytm:ytmOnly1234" {
		t.Fatalf("expected only ytm result for source=ytm, got %+v", ytmResp.Results)
	}

	// source=bili must return only bili
	req = httptest.NewRequest(http.MethodGet, "/api/lx/search?q=夜曲&source=bili", nil)
	rr = httptest.NewRecorder()
	srv.handleLX(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("source=bili expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var biliResp struct {
		Results []lxsource.SearchResult `json:"results"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &biliResp); err != nil {
		t.Fatalf("unmarshal bili resp: %v", err)
	}
	if len(biliResp.Results) != 1 || biliResp.Results[0].Source != "bili" || biliResp.Results[0].Token != "bili:BV1onlybili" {
		t.Fatalf("expected only bili result for source=bili, got %+v", biliResp.Results)
	}
}

func TestUpgradeYTMCoverURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{
			"https://lh3.googleusercontent.com/abcXYZ=w60-h60-l90-rj",
			"https://lh3.googleusercontent.com/abcXYZ=w600-h600-l90-rj",
		},
		{
			"https://yt3.googleusercontent.com/def123=w120-h120-s-l90-rj",
			"https://yt3.googleusercontent.com/def123=w600-h600-l90-rj",
		},
		{
			"//lh3.googleusercontent.com/protoRel=w226-h226-l90-rj",
			"https://lh3.googleusercontent.com/protoRel=w600-h600-l90-rj",
		},
		{
			"https://lh3.googleusercontent.com/large.jpg",
			"https://lh3.googleusercontent.com/large.jpg",
		},
		{
			"https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg",
			"https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg",
		},
	}
	for _, tc := range cases {
		if got := upgradeYTMCoverURL(tc.in); got != tc.want {
			t.Errorf("upgradeYTMCoverURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestYouTubeLocaleAndCombinedVideoSearch(t *testing.T) {
	var seenCJKHL, seenCJKGL, seenENHL, seenENGL atomic.Value
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Context struct {
				Client struct {
					HL string `json:"hl"`
					GL string `json:"gl"`
				} `json:"client"`
			} `json:"context"`
			Query  string `json:"query"`
			Params string `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if hasCJKChars(body.Query) {
			seenCJKHL.Store(body.Context.Client.HL)
			seenCJKGL.Store(body.Context.Client.GL)
		} else {
			seenENHL.Store(body.Context.Client.HL)
			seenENGL.Store(body.Context.Client.GL)
		}

		if body.Params == ytmSearchParamsVideos {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"contents": map[string]any{
					"items": []any{
						// Duplicate videoId with songs — should be deduplicated in combined search
						map[string]any{
							"musicResponsiveListItemRenderer": map[string]any{
								"playlistItemData": map[string]any{"videoId": "songDup1111"},
								"flexColumns": []any{
									map[string]any{"musicResponsiveListItemFlexColumnRenderer": map[string]any{"text": map[string]any{"runs": []any{map[string]any{"text": "天空の城 (2009 Studio)"}}}}},
									map[string]any{"musicResponsiveListItemFlexColumnRenderer": map[string]any{"text": map[string]any{"runs": []any{map[string]any{"text": "Li Zhi"}, map[string]any{"text": " • "}, map[string]any{"text": "4:16"}}}}},
								},
							},
						},
						// Unique YouTube video upload
						map[string]any{
							"videoRenderer": map[string]any{
								"videoId":    "vidOnly2222",
								"title":      map[string]any{"runs": []any{map[string]any{"text": "《天空之城》—李志（无损纯享版）"}}},
								"ownerText":  map[string]any{"runs": []any{map[string]any{"text": "独立音乐馆"}}},
								"lengthText": map[string]any{"simpleText": "4:18"},
								"thumbnail": map[string]any{
									"thumbnails": []any{
										map[string]any{"url": "https://lh3.googleusercontent.com/vidcov=w120-h120-l90-rj"},
									},
								},
							},
						},
					},
				},
			})
			return
		}

		_ = json.NewEncoder(w).Encode(map[string]any{
			"contents": map[string]any{
				"items": []any{
					map[string]any{
						"musicResponsiveListItemRenderer": map[string]any{
							"playlistItemData": map[string]any{"videoId": "songDup1111"},
							"thumbnail": map[string]any{
								"musicThumbnailRenderer": map[string]any{
									"thumbnail": map[string]any{
										"thumbnails": []any{
											map[string]any{"url": "https://lh3.googleusercontent.com/songcov=w60-h60-l90-rj"},
										},
									},
								},
							},
							"flexColumns": []any{
								map[string]any{"musicResponsiveListItemFlexColumnRenderer": map[string]any{"text": map[string]any{"runs": []any{map[string]any{"text": "天空の城 (2009 Studio) - Sky City (2009 Studio)"}}}}},
								map[string]any{"musicResponsiveListItemFlexColumnRenderer": map[string]any{"text": map[string]any{"runs": []any{map[string]any{"text": "歌曲"}, map[string]any{"text": " • "}, map[string]any{"text": "Li Zhi"}, map[string]any{"text": " • "}, map[string]any{"text": "我爱南京"}, map[string]any{"text": " • "}, map[string]any{"text": "4:16"}}}}},
							},
						},
					},
				},
			},
		})
	}))
	defer ts.Close()

	origYTM := ytmAPIBase
	ytmAPIBase = ts.URL
	defer func() { ytmAPIBase = origYTM }()

	hits, err := searchYouTubeCombined(context.Background(), ts.Client(), "天空之城 李志", 10)
	if err != nil {
		t.Fatalf("searchYouTubeCombined: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("expected 2 deduplicated hits (1 song + 1 video), got %d: %+v", len(hits), hits)
	}
	if hits[0].ID != "songDup1111" || hits[0].SourceName != "YouTube Music" {
		t.Fatalf("expected Song first with SourceName='YouTube Music', got %+v", hits[0])
	}
	if hits[0].Cover != "https://lh3.googleusercontent.com/songcov=w600-h600-l90-rj" {
		t.Fatalf("expected upgraded w600-h600 cover, got %q", hits[0].Cover)
	}
	if hits[1].ID != "vidOnly2222" || hits[1].Source != "ytm" || hits[1].SourceName != "YouTube" || hits[1].Duration != 258 {
		t.Fatalf("expected Video second with Source='ytm', SourceName='YouTube', dur=258, got %+v", hits[1])
	}
	if hits[1].Cover != "https://lh3.googleusercontent.com/vidcov=w600-h600-l90-rj" {
		t.Fatalf("expected upgraded video cover, got %q", hits[1].Cover)
	}
	if hl, _ := seenCJKHL.Load().(string); hl != "zh-CN" {
		t.Fatalf("expected CJK query hl='zh-CN', got %q", hl)
	}
	if gl, _ := seenCJKGL.Load().(string); gl != "TW" {
		t.Fatalf("expected CJK query gl='TW', got %q", gl)
	}

	// Non-CJK query must keep en/US locale
	_, err = searchYouTubeMusic(context.Background(), ts.Client(), "Never Gonna Give You Up", 5)
	if err != nil {
		t.Fatalf("searchYouTubeMusic non-CJK: %v", err)
	}
	if hl, _ := seenENHL.Load().(string); hl != "en" {
		t.Fatalf("expected non-CJK query hl='en', got %q", hl)
	}
	if gl, _ := seenENGL.Load().(string); gl != "US" {
		t.Fatalf("expected non-CJK query gl='US', got %q", gl)
	}
}

func TestUnifiedSearchPinyinAndCoreTitleRanking(t *testing.T) {
	results := []lxsource.SearchResult{
		{Token: "lx:piano", Source: "wy", Name: "天空之城 (钢琴版)", Singer: "纯音乐合集", Qualitys: []string{"flac24bit"}},
		{Token: "lx:cover", Source: "tx", Name: "天空之城 (翻唱)", Singer: "吉他路人", Qualitys: []string{"flac"}},
		{Token: "ytm:reaction", Source: "ytm", Name: "天空之城 李志 Reaction 解说", Singer: "乐评人", Qualitys: []string{"128k"}},
		{Token: "ytm:lizhi-studio", Source: "ytm", Name: "天空の城 (2009 Studio) - Sky City (2009 Studio)", Singer: "Li Zhi", Qualitys: []string{"128k"}},
	}

	rankUnifiedSearchResults(results, "天空之城 李志")

	if results[0].Token != "ytm:lizhi-studio" {
		t.Fatalf("expected YTM '天空の城 (2009 Studio) - Sky City (2009 Studio) / Li Zhi' to rank #1 for '天空之城 李志', got order: %+v", results)
	}
}

func TestAcoustIDUsesPassedClientAndIdentifyWAVFallback(t *testing.T) {
	// 1. Verify lookupAcoustID uses the passed *http.Client (so outbound proxy works)
	var calledWithCustomTransport atomic.Bool
	acoustSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "ok",
			"results": []map[string]any{
				{
					"recordings": []map[string]any{
						{
							"title":   "天空之城",
							"artists": []map[string]any{{"name": "李志"}},
							"releases": []map[string]any{
								{"title": "我爱南京", "date": map[string]any{"year": 2009}},
							},
						},
					},
				},
			},
		})
	}))
	defer acoustSrv.Close()

	origURL := acoustidLookupURL
	origComp := fpcalcCompressedFunc
	acoustidLookupURL = acoustSrv.URL
	var fpcalcLookupPath atomic.Value
	fpcalcCompressedFunc = func(ctx context.Context, path string) (string, int, error) {
		fpcalcLookupPath.Store(path)
		return "AQADtMmy", 25, nil
	}
	defer func() {
		acoustidLookupURL = origURL
		fpcalcCompressedFunc = origComp
	}()

	customClient := &http.Client{
		Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			calledWithCustomTransport.Store(true)
			return acoustSrv.Client().Transport.RoundTrip(req)
		}),
	}
	hit, err := lookupAcoustID(context.Background(), customClient, "test-client-key", "/tmp/sample.wav")
	if err != nil {
		t.Fatalf("lookupAcoustID: %v", err)
	}
	if !calledWithCustomTransport.Load() {
		t.Fatalf("expected lookupAcoustID to use passed *http.Client instead of http.DefaultClient")
	}
	if hit.Title != "天空之城" || hit.Artist != "李志" || hit.Album != "我爱南京" || hit.Year != 2009 {
		t.Fatalf("unexpected acoustid hit: %+v", hit)
	}

	// 2. Verify handleIdentifyUpload transcodes browser audio/webm to WAV and runs fpcalc + AcoustID on WAV
	srv, cleanup := newExtSourcesTestServer(t, false)
	defer cleanup()
	_ = srv.Store.SetMeta("acoustid_client", "test-key")

	origRaw := fpcalcRawFunc
	origTrans := identifyTranscodeFunc
	defer func() {
		fpcalcRawFunc = origRaw
		identifyTranscodeFunc = origTrans
	}()

	var transcodedCount atomic.Int32
	var createdWavPath atomic.Value
	var rawFPPath atomic.Value
	identifyTranscodeFunc = func(ctx context.Context, ffmpegPath, srcPath string) (string, error) {
		transcodedCount.Add(1)
		f, err := os.CreateTemp("", "test-identify-*.wav")
		if err != nil {
			return "", err
		}
		_, _ = f.Write(make([]byte, 128))
		p := f.Name()
		_ = f.Close()
		createdWavPath.Store(p)
		return p, nil
	}
	fpcalcRawFunc = func(ctx context.Context, path string) ([]uint32, error) {
		rawFPPath.Store(path)
		return []uint32{1, 2, 3, 4}, nil
	}

	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="file"; filename="recording.webm"`)
	h.Set("Content-Type", "audio/webm;codecs=opus")
	part, err := mw.CreatePart(h)
	if err != nil {
		t.Fatalf("CreatePart: %v", err)
	}
	_, _ = part.Write([]byte("fake-webm-bytes"))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/identify", &mpBuf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rr := httptest.NewRecorder()
	srv.handleIdentifyUpload(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("handleIdentifyUpload webm expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	if transcodedCount.Load() != 1 {
		t.Fatalf("expected ffmpeg WAV transcode to run once for audio/webm, got %d", transcodedCount.Load())
	}
	wavPath, _ := createdWavPath.Load().(string)
	if p, _ := rawFPPath.Load().(string); p != wavPath {
		t.Fatalf("expected fpcalc raw to run on WAV %q, got %q", wavPath, p)
	}
	if p, _ := fpcalcLookupPath.Load().(string); p != wavPath {
		t.Fatalf("expected lookupAcoustID to run on WAV %q, got %q", wavPath, p)
	}
	if _, statErr := os.Stat(wavPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected temp WAV %q to be cleaned up via defer os.Remove", wavPath)
	}

	// 3. Verify fallback WAV transcode when raw fpcalc fails on a regular .mp3 upload
	transcodedCount.Store(0)
	fpcalcRawFunc = func(ctx context.Context, path string) ([]uint32, error) {
		if !strings.HasSuffix(path, ".wav") {
			return nil, errors.New("unsupported codec in raw fpcalc")
		}
		rawFPPath.Store(path)
		return []uint32{5, 6, 7, 8}, nil
	}
	var mpBuf2 bytes.Buffer
	mw2 := multipart.NewWriter(&mpBuf2)
	fw, err := mw2.CreateFormFile("file", "clip.mp3")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	_, _ = fw.Write([]byte("fake-mp3-bytes"))
	_ = mw2.Close()

	req2 := httptest.NewRequest(http.MethodPost, "/api/identify", &mpBuf2)
	req2.Header.Set("Content-Type", mw2.FormDataContentType())
	rr2 := httptest.NewRecorder()
	srv.handleIdentifyUpload(rr2, req2)
	if rr2.Code != http.StatusOK {
		t.Fatalf("handleIdentifyUpload fallback expected 200, got %d: %s", rr2.Code, rr2.Body.String())
	}
	if transcodedCount.Load() != 1 {
		t.Fatalf("expected fallback WAV transcode after raw fpcalc failure, got %d", transcodedCount.Load())
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBilibiliSession412AutoHealAndPagination(t *testing.T) {
	var spiCalls atomic.Int32
	var searchCalls atomic.Int32
	var seenPage2 atomic.Bool
	var seenHeadersOK atomic.Bool

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			n := spiCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"b_3": "b3_v" + string(rune('0'+n)),
					"b_4": "b4_v" + string(rune('0'+n)),
				},
			})
		case "/":
			http.SetCookie(w, &http.Cookie{Name: "b_nut", Value: "1711111111"})
			w.WriteHeader(http.StatusOK)
		case "/x/web-interface/search/type":
			call := searchCalls.Add(1)
			if r.Header.Get("Referer") == bilibiliSearchReferer &&
				r.Header.Get("Origin") == bilibiliSearchOrigin &&
				strings.Contains(r.Header.Get("Accept-Language"), "zh-CN") &&
				strings.Contains(r.Header.Get("Cookie"), "buvid3=") &&
				strings.Contains(r.Header.Get("Cookie"), "b_nut=1711111111") {
				seenHeadersOK.Store(true)
			}
			// First search triggers HTTP 412 -> session must refresh and retry with b3_v2
			if call == 1 {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			if r.URL.Query().Get("page") == "2" {
				seenPage2.Store(true)
				// Also test JSON code -412 auto-heal on first page-2 attempt
				if call == 3 {
					_ = json.NewEncoder(w).Encode(map[string]any{"code": -412, "message": "risk control"})
					return
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"result": []map[string]any{
						{"bvid": "BV1healed123", "title": "故乡", "author": "许巍", "duration": "05:14", "pic": "//i0.hdslb.com/gx.jpg"},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	origAPI, origWeb := bilibiliAPIBase, bilibiliWebBase
	origCooldown := defaultBiliSession.refreshCooldown
	bilibiliAPIBase, bilibiliWebBase = ts.URL, ts.URL
	defaultBiliSession.reset()
	defaultBiliSession.refreshCooldown = 0
	defer func() {
		bilibiliAPIBase = origAPI
		bilibiliWebBase = origWeb
		defaultBiliSession.refreshCooldown = origCooldown
		defaultBiliSession.reset()
	}()

	hits, err := searchBilibiliAudio(context.Background(), "故乡", 1, 30)
	if err != nil {
		t.Fatalf("searchBilibiliAudio 412 auto-heal failed: %v", err)
	}
	if len(hits) != 1 || hits[0].ID != "BV1healed123" {
		t.Fatalf("unexpected hits after 412 heal: %+v", hits)
	}
	if !seenHeadersOK.Load() {
		t.Fatalf("expected Cookie + Referer + Origin + Accept-Language headers on Bilibili search")
	}
	if spiCalls.Load() < 2 {
		t.Fatalf("expected finger/spi refresh on 412, got %d calls", spiCalls.Load())
	}

	// Page 2 with JSON code -412 auto-heal
	hits2, err := searchBilibiliAudio(context.Background(), "故乡", 2, 30)
	if err != nil {
		t.Fatalf("searchBilibiliAudio page 2 JSON -412 auto-heal failed: %v", err)
	}
	if len(hits2) != 1 || !seenPage2.Load() {
		t.Fatalf("expected page=2 results, got %+v seenPage2=%v", hits2, seenPage2.Load())
	}
}

func TestYouTubePaginationContinuationAndLimit50(t *testing.T) {
	makeItem := func(vid, title string) map[string]any {
		return map[string]any{
			"musicResponsiveListItemRenderer": map[string]any{
				"playlistItemData": map[string]any{"videoId": vid},
				"flexColumns": []any{
					map[string]any{"musicResponsiveListItemFlexColumnRenderer": map[string]any{"text": map[string]any{"runs": []any{map[string]any{"text": title}}}}},
					map[string]any{"musicResponsiveListItemFlexColumnRenderer": map[string]any{"text": map[string]any{"runs": []any{map[string]any{"text": "Song"}, map[string]any{"text": " • "}, map[string]any{"text": "Artist"}, map[string]any{"text": " • "}, map[string]any{"text": "3:30"}}}}},
				},
			},
		}
	}

	var seenContSongs, seenContVideos atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query        string `json:"query"`
			Params       string `json:"params"`
			Continuation string `json:"continuation"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)

		if body.Continuation == "tok_songs_p2" {
			seenContSongs.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"continuationContents": map[string]any{
					"musicShelfContinuation": map[string]any{
						"contents": []any{
							makeItem("songP2_0001", "Page2 Song 1"),
							makeItem("songP2_0002", "Page2 Song 2"),
						},
					},
				},
			})
			return
		}
		if body.Continuation == "tok_videos_p2" {
			seenContVideos.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"continuationContents": map[string]any{
					"musicShelfContinuation": map[string]any{
						"contents": []any{
							makeItem("vidP2_00001", "Page2 Video 1"),
						},
					},
				},
			})
			return
		}

		// Page 1: return 15 songs + continuation token, or 10 videos + continuationCommand token
		if body.Params == ytmSearchParamsVideos {
			items := make([]any, 0, 10)
			for i := 0; i < 10; i++ {
				items = append(items, makeItem("vidP1_000"+string(rune('a'+i)), "Video "+string(rune('A'+i))))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"contents": map[string]any{
					"items": items,
					"continuationItemRenderer": map[string]any{
						"continuationEndpoint": map[string]any{
							"continuationCommand": map[string]any{"token": "tok_videos_p2"},
						},
					},
				},
			})
			return
		}
		items := make([]any, 0, 15)
		for i := 0; i < 15; i++ {
			items = append(items, makeItem("sngP1_000"+string(rune('a'+i)), "Song "+string(rune('A'+i))))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"contents": map[string]any{
				"items": items,
				"continuations": []any{
					map[string]any{
						"nextContinuationData": map[string]any{"continuation": "tok_songs_p2"},
					},
				},
			},
		})
	}))
	defer ts.Close()

	origYTM := ytmAPIBase
	ytmAPIBase = ts.URL
	defaultYTMContCache.clear()
	defer func() {
		ytmAPIBase = origYTM
		defaultYTMContCache.clear()
	}()

	srv, cleanup := newExtSourcesTestServer(t, false)
	defer cleanup()
	_ = srv.saveExtSourcesConfig(extSourcesConfig{YTMEnabled: true, YTMSearch: true})

	// Page 1 with source=ytm&limit=30 -> must return > 10 (specifically 25 unique items: 15 songs + 10 videos)
	req1 := httptest.NewRequest(http.MethodGet, "/api/lx/search?q=paginationtest&source=ytm&page=1&limit=30", nil)
	rr1 := httptest.NewRecorder()
	srv.handleLX(rr1, req1)
	if rr1.Code != http.StatusOK {
		t.Fatalf("page 1 expected 200, got %d", rr1.Code)
	}
	var resp1 struct {
		Results []lxsource.SearchResult `json:"results"`
	}
	_ = json.Unmarshal(rr1.Body.Bytes(), &resp1)
	if len(resp1.Results) != 25 {
		t.Fatalf("expected 25 combined YouTube results on page 1 (no 10-cap), got %d", len(resp1.Results))
	}

	// Page 2 with source=ytm&page=2&limit=30 -> must post cached continuation tokens and return 3 page-2 items
	req2 := httptest.NewRequest(http.MethodGet, "/api/lx/search?q=paginationtest&source=ytm&page=2&limit=30", nil)
	rr2 := httptest.NewRecorder()
	srv.handleLX(rr2, req2)
	if rr2.Code != http.StatusOK {
		t.Fatalf("page 2 expected 200, got %d", rr2.Code)
	}
	var resp2 struct {
		Results []lxsource.SearchResult `json:"results"`
	}
	_ = json.Unmarshal(rr2.Body.Bytes(), &resp2)
	if len(resp2.Results) != 3 {
		t.Fatalf("expected 3 page-2 YouTube continuation results, got %d: %+v", len(resp2.Results), resp2.Results)
	}
	if !seenContSongs.Load() || !seenContVideos.Load() {
		t.Fatalf("expected both songs and videos continuation tokens to be posted: songs=%v videos=%v", seenContSongs.Load(), seenContVideos.Load())
	}
}
