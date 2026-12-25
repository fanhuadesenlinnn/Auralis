package lxsource

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testLXSource = `/**
 * @name test lx source
 * @version 1.0.0
 * @description tiny fixture
 */
const { EVENT_NAMES, on, send } = globalThis.lx
on(EVENT_NAMES.request, async ({ action, source, info }) => {
  if (action === 'search') return [{ name: 'Nova', singer: 'Auralis', albumName: 'Test Album', id: 'fake-1', source, interval: '03:21', meta: { picture: 'https://example.com/c.jpg' } }]
  if (action === 'musicUrl') return 'https://example.com/' + info.type + '.mp3'
  throw new Error('bad action')
})
send(EVENT_NAMES.inited, { sources: { kw: { name: 'KW', type: 'music', actions: ['musicUrl', 'search'], qualitys: ['128k', '320k'] } } })
`

func TestLXImportSearchResolve(t *testing.T) {
	allowLoopbackAudioURL = true
	t.Cleanup(func() { allowLoopbackAudioURL = false })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/320k.mp3":
			// Simulate NetEase fake HTML 200 /404 page; resolver must fall back to 128k.
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<!DOCTYPE html><html><body>404</body></html>"))
		case "/128k.mp3":
			w.Header().Set("Content-Type", "audio/mpeg")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("ID3\x03\x00\x00\x00\x00\x00\x00"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	fixture := fmt.Sprintf(`/**
 * @name test lx source
 * @version 1.0.0
 * @description tiny fixture
 */
const { EVENT_NAMES, on, send } = globalThis.lx
on(EVENT_NAMES.request, async ({ action, info }) => {
  if (action === 'musicUrl') return %q + info.type + '.mp3'
  throw new Error('bad action')
})
send(EVENT_NAMES.inited, { sources: { kw: { name: 'KW', type: 'music', actions: ['musicUrl', 'search'], qualitys: ['128k', '320k'] } } })
`, srv.URL+"/")

	m := NewManager(t.TempDir())
	sc, err := m.ImportCode(context.Background(), fixture, "")
	if err != nil {
		t.Fatalf("ImportCode: %v", err)
	}
	if sc.Name != "test lx source" || len(sc.Sources) != 1 || sc.Sources[0].Key != "kw" {
		t.Fatalf("unexpected script: %+v", sc)
	}
	m.mu.Lock()
	m.hits["test-hit"] = cachedHit{Source: "kw", MusicInfo: map[string]any{"name": "Nova", "singer": "Auralis"}, Qualitys: []string{"128k", "320k"}}
	m.mu.Unlock()
	rr, err := m.ResolveToken(context.Background(), "test-hit", "320k")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if rr.Quality != "128k" || rr.URL != srv.URL+"/128k.mp3" {
		t.Fatalf("expected fallback from HTML 320k to audio 128k, got: %+v", rr)
	}
	if url, _, ok := m.GetTicket("does-not-exist"); ok || url != "" {
		t.Fatal("missing ticket should be false")
	}

	// Friendly Chinese error when platform is not supported by enabled scripts.
	m.mu.Lock()
	m.hits["wy-hit"] = cachedHit{Source: "wy", MusicInfo: map[string]any{"name": "Nova", "singer": "Auralis"}, Qualitys: []string{"128k"}}
	m.mu.Unlock()
	if _, err := m.ResolveToken(context.Background(), "wy-hit", "128k"); err == nil || !strings.Contains(err.Error(), "网易云音乐") || !strings.Contains(err.Error(), "LX 源接口") {
		t.Fatalf("expected friendly Chinese LX API unsupported error, got: %v", err)
	}
	if msg := friendlyResolveError("网易云音乐", "Error: 所有音源均失败\n    at foo (lx-source.js:1:1)"); strings.Contains(msg, "at foo") || !strings.Contains(msg, "网易云音乐") || !strings.Contains(msg, "LX 源接口反馈") {
		t.Fatalf("friendlyResolveError leaked stack or missed LX API attribution: %q", msg)
	}
	if msg := friendlyResolveErrorWithScript("QQ音乐", "星海音源", "empty URL"); !strings.Contains(msg, "LX 源接口「星海音源」反馈") || !strings.Contains(msg, "QQ音乐") {
		t.Fatalf("friendlyResolveErrorWithScript missed script/platform attribution: %q", msg)
	}
}

func TestLXDisabledMeansNoSearch(t *testing.T) {
	m := NewManager(t.TempDir())
	if _, err := m.ImportCode(context.Background(), testLXSource, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	res := m.Search(context.Background(), "Nova", "", 1, 5)
	if res.Total != 0 {
		t.Fatalf("disabled search should be empty: %+v", res)
	}
}

func TestLXSimilarCaseInsensitiveAndCachePruning(t *testing.T) {
	if s1, s2 := lxSimilar("Jay Chou", "jay chou"), lxSimilar("jay chou", "jay chou"); s1 != s2 || s1 < 0.99 {
		t.Fatalf("expected case-insensitive exact match ~1.0, got %v vs %v", s1, s2)
	}

	m := NewManager(t.TempDir())
	old := time.Now().Add(-3 * time.Hour)
	now := time.Now()
	m.mu.Lock()
	m.hits["expired-hit"] = cachedHit{Source: "kw", CreatedAt: old}
	m.hits["fresh-hit"] = cachedHit{Source: "kw", CreatedAt: now}
	m.pruneHitsLocked(now)
	_, hasExpired := m.hits["expired-hit"]
	_, hasFresh := m.hits["fresh-hit"]
	m.mu.Unlock()
	if hasExpired || !hasFresh {
		t.Fatalf("pruneHitsLocked failed: hasExpired=%v hasFresh=%v", hasExpired, hasFresh)
	}

	// Ticket expiration & pruning
	m.mu.Lock()
	m.tickets["old-ticket"] = streamTicket{URL: "old-stream", Create: time.Now().Add(-45 * time.Minute)}
	m.mu.Unlock()
	_ = m.newTicket("new-stream", "New")
	if _, _, ok := m.GetTicket("old-ticket"); ok {
		t.Fatal("expected old-ticket to be pruned")
	}
}

func TestValidateExternalAudioURL(t *testing.T) {
	allowLoopbackAudioURL = false
	cases := []struct {
		scheme string
		host   string
		path   string
	}{
		{"http", "127.0.0.1:8080", "/a.mp3"},
		{"http", "localhost", "/a.mp3"},
		{"http", "sub.localhost", "/a.mp3"},
		{"http", "169.254.1.1", "/a.mp3"},
		{"http", "[::1]", "/a.mp3"},
		{"http", "0.0.0.0", "/a.mp3"},
		{"file", "", "/tmp/a.mp3"},
		{"ftp", "example.com", "/a.mp3"},
	}
	for _, tc := range cases {
		raw := tc.scheme + "://" + tc.host + tc.path
		if err := ValidateExternalAudioURL(raw); err == nil {
			t.Fatalf("expected %q to be blocked", raw)
		}
	}
	if err := ValidateExternalAudioURL("https" + "://example.com/a.mp3"); err != nil {
		t.Fatalf("expected public HTTPS URL to pass, got: %v", err)
	}
}

func TestResolveTokenPrefersHigherQualityAcrossScripts(t *testing.T) {
	prev := allowLoopbackAudioURL
	allowLoopbackAudioURL = true
	t.Cleanup(func() { allowLoopbackAudioURL = prev })

	audioSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/flac")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("fLaCmockaudio"))
	}))
	defer audioSrv.Close()

	// Script A: declares flac + 128k, but fails on flac and only succeeds on 128k.
	scriptA := `
/**
 * @name Script Low Only
 * @version 1.0.0
 */
const { EVENT_NAMES, on, send } = globalThis.lx;
on(EVENT_NAMES.request, async ({ info }) => {
  if (info.type === 'flac') throw new Error('flac unavailable on A');
  return '` + audioSrv.URL + `/low.mp3';
});
send(EVENT_NAMES.inited, {
  sources: { kw: { name: '酷我', type: 'music', actions: ['musicUrl'], qualitys: ['128k', 'flac'] } }
});
`
	// Script B: succeeds on flac.
	scriptB := `
/**
 * @name Script Lossless
 * @version 1.0.0
 */
const { EVENT_NAMES, on, send } = globalThis.lx;
on(EVENT_NAMES.request, async ({ info }) => {
  if (info.type === 'flac') return '` + audioSrv.URL + `/lossless.flac';
  throw new Error('only flac');
});
send(EVENT_NAMES.inited, {
  sources: { kw: { name: '酷我', type: 'music', actions: ['musicUrl'], qualitys: ['flac'] } }
});
`
	m := NewManager(t.TempDir())
	if _, err := m.ImportCode(context.Background(), scriptA, ""); err != nil {
		t.Fatalf("import scriptA: %v", err)
	}
	scB, err := m.ImportCode(context.Background(), scriptB, "")
	if err != nil {
		t.Fatalf("import scriptB: %v", err)
	}
	m.mu.Lock()
	m.hits["tok-q"] = cachedHit{
		Source:    "kw",
		MusicInfo: map[string]any{"name": "TestSong", "singer": "TestArtist"},
		Qualitys:  []string{"128k", "flac"},
		CreatedAt: time.Now(),
	}
	m.mu.Unlock()

	res, err := m.ResolveToken(context.Background(), "tok-q", "flac")
	if err != nil {
		t.Fatalf("ResolveToken: %v", err)
	}
	if res.Quality != "flac" || res.ScriptID != scB.ID {
		t.Fatalf("expected flac from Script B (%s), got quality=%q script=%q url=%q", scB.ID, res.Quality, res.ScriptID, res.URL)
	}
}

func TestRankAndGroupSearchResults(t *testing.T) {
	m := NewManager(t.TempDir())
	st := State{
		Enabled: true,
		Scripts: []Script{
			{
				ID:      "sc1",
				Enabled: true,
				Sources: []SourceInfo{{Key: "tx", Actions: []string{"musicUrl"}, Qualitys: []string{"flac", "320k"}}},
			},
		},
	}
	raw := []SearchResult{
		{Token: "t1", Name: "晴天 (翻唱)", Singer: "路人", Source: "kw", SourceName: "酷我", Interval: "04:29", Qualitys: []string{"flac"}},
		{Token: "t2", Name: "晴天", Singer: "周杰伦", Source: "wy", SourceName: "网易云", Interval: "04:29", Qualitys: []string{"128k"}},
		{Token: "t3", Name: "晴天", Singer: "周杰伦", Source: "tx", SourceName: "QQ音乐", Interval: "04:30", Qualitys: []string{"flac", "320k"}, Cover: "https://example.com/c.jpg"},
		{Token: "t4", Name: "晴天 (Live)", Singer: "周杰伦", Source: "tx", SourceName: "QQ音乐", Interval: "04:45", Qualitys: []string{"flac"}},
	}
	grouped := m.rankAndGroupSearchResults(st, "晴天 周杰伦", raw)
	if len(grouped) != 3 {
		t.Fatalf("expected 3 grouped entries (studio merged + live + cover), got %d", len(grouped))
	}
	if grouped[0].Token != "t3" {
		t.Fatalf("expected QQ lossless supported hit t3 first, got %+v", grouped[0])
	}
	if len(grouped[0].Alternatives) != 1 || grouped[0].Alternatives[0].Token != "t2" {
		t.Fatalf("expected wy hit t2 folded into Alternatives, got %+v", grouped[0].Alternatives)
	}
	if grouped[len(grouped)-1].Token != "t1" {
		t.Fatalf("expected cover hit t1 demoted to last, got %+v", grouped[len(grouped)-1])
	}
}

func TestTestScriptCachesSampleTrackAcrossScripts(t *testing.T) {
	allowLoopbackAudioURL = true
	t.Cleanup(func() { allowLoopbackAudioURL = false })

	audioSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("ID3\x03\x00\x00\x00\x00\x00\x00"))
	}))
	defer audioSrv.Close()

	m := NewManager(t.TempDir())
	if err := os.MkdirAll(m.scriptDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var scripts []Script
	for i := 1; i <= 4; i++ {
		id := fmt.Sprintf("sc-%d", i)
		if err := os.WriteFile(filepath.Join(m.scriptDir, id+".js"), []byte("// mock script"), 0o644); err != nil {
			t.Fatal(err)
		}
		scripts = append(scripts, Script{
			ID:      id,
			Name:    fmt.Sprintf("Mock Script %d", i),
			Enabled: true,
			Sources: []SourceInfo{
				{Key: "kw", Actions: []string{"musicUrl"}, Qualitys: []string{"320k", "128k"}},
				{Key: "tx", Actions: []string{"musicUrl"}, Qualitys: []string{"flac", "320k"}},
				{Key: "wy", Actions: []string{"musicUrl"}, Qualitys: []string{"128k"}},
			},
		})
	}
	rawState, _ := json.Marshal(State{Enabled: true, Scripts: scripts})
	if err := os.WriteFile(m.statePath, rawState, 0o644); err != nil {
		t.Fatal(err)
	}

	origRunHost := runHostFunc
	defer func() { runHostFunc = origRunHost }()

	var searchCalls atomic.Int32
	var perPlatform sync.Map
	runHostFunc = func(ctx context.Context, payload map[string]any) (*hostResult, error) {
		mode, _ := payload["mode"].(string)
		switch mode {
		case "builtin_search":
			searchCalls.Add(1)
			src, _ := payload["source"].(string)
			v, _ := perPlatform.LoadOrStore(src, new(atomic.Int32))
			v.(*atomic.Int32).Add(1)
			time.Sleep(20 * time.Millisecond)
			resBytes, _ := json.Marshal([]map[string]any{{
				"source": src,
				"list": []map[string]any{{
					"name":   "晴天",
					"singer": "周杰伦",
					"id":     "song-" + src,
				}},
			}})
			return &hostResult{OK: true, Result: resBytes}, nil
		case "request":
			urlBytes, _ := json.Marshal(audioSrv.URL + "/track.mp3")
			return &hostResult{OK: true, Result: urlBytes}, nil
		default:
			return &hostResult{OK: false, Error: "unexpected mode"}, nil
		}
	}

	// Test 2 scripts concurrently, then 2 sequentially (4 scripts x 3 platforms = 12 platform probes)
	var wg sync.WaitGroup
	for _, id := range []string{"sc-1", "sc-2"} {
		wg.Add(1)
		go func(scriptID string) {
			defer wg.Done()
			res, err := m.TestScript(context.Background(), scriptID)
			if err != nil || !res.OK || len(res.Platforms) != 3 {
				t.Errorf("TestScript(%s) failed: res=%+v err=%v", scriptID, res, err)
			}
		}(id)
	}
	wg.Wait()
	for _, id := range []string{"sc-3", "sc-4"} {
		res, err := m.TestScript(context.Background(), id)
		if err != nil || !res.OK || len(res.Platforms) != 3 {
			t.Fatalf("TestScript(%s) failed: res=%+v err=%v", id, res, err)
		}
		for _, p := range res.Platforms {
			if p.SampleTrack != "晴天 - 周杰伦" {
				t.Errorf("expected cached SampleTrack '晴天 - 周杰伦', got %q", p.SampleTrack)
			}
		}
	}

	// Must have executed only 3 upstream searches total (1 per platform: kw, tx, wy), not 12!
	if got := searchCalls.Load(); got != 3 {
		t.Fatalf("expected 3 cached builtin_search calls across 4 scripts, got %d", got)
	}
	for _, plat := range []string{"kw", "tx", "wy"} {
		v, ok := perPlatform.Load(plat)
		if !ok || v.(*atomic.Int32).Load() != 1 {
			t.Fatalf("expected exactly 1 builtin_search for %s", plat)
		}
	}
}
