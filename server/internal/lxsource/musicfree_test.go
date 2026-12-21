package lxsource

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMusicFreeAutoDetectImportAndShims(t *testing.T) {
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"id":"mf-1","title":"Starlight &amp; Echo","artist":"Auralis","album":"Cosmic","duration":205,"artwork":"https://example.com/art.jpg"}]}`))
			return
		}
		if r.URL.Path == "/plugin.js" {
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte(`module.exports = { platform: "URLPlugin", version: "2.1.0", author: "Community", supportedSearchType: ["music"], async search() { return { isEnd: true, data: [] }; }, async getMediaSource() { return null; } };`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer apiSrv.Close()

	pluginCode := fmt.Sprintf(`
const axios = require('axios');
const CryptoJS = require('crypto-js');
const dayjs = require('dayjs');
const he = require('he');
const qs = require('qs');

module.exports = {
  platform: "MockMF",
  version: "1.2.3",
  author: "Tester",
  supportedSearchType: ["music", "album"],
  async search(query, page, type) {
    const hash = CryptoJS.MD5(query).toString();
    const sha = CryptoJS.SHA256(query).toString(CryptoJS.enc.Base64);
    const stamp = dayjs().format('YYYY-MM-DD');
    const qstr = qs.stringify({ q: query, page, type, hash, sha, stamp });
    const res = await axios.get(%q + '?' + qstr);
    const data = res.data.items.map((it) => ({
      ...it,
      title: he.decode(it.title),
      extraHash: hash,
    }));
    return { isEnd: true, data };
  },
  async getMediaSource(musicItem, quality) {
    return null;
  },
};
`, apiSrv.URL+"/search")

	m := NewManager(t.TempDir())
	sc, err := m.ImportCode(context.Background(), pluginCode, "")
	if err != nil {
		t.Fatalf("ImportCode MusicFree plugin: %v", err)
	}
	if sc.Format != "musicfree" {
		t.Fatalf("expected format=musicfree, got %q", sc.Format)
	}
	if sc.Name != "MockMF" || sc.Version != "1.2.3" || sc.Author != "Tester" {
		t.Fatalf("unexpected MusicFree metadata: %+v", sc)
	}
	if len(sc.Sources) != 1 || sc.Sources[0].Key != "mf:"+sc.ID || sc.Sources[0].Name != "MockMF" {
		t.Fatalf("unexpected MusicFree source info: %+v", sc.Sources)
	}
	if !contains(sc.Sources[0].Actions, "musicUrl") || !contains(sc.Sources[0].Qualitys, "flac") {
		t.Fatalf("unexpected MusicFree source actions/qualities: %+v", sc.Sources[0])
	}

	// Verify ImportURL auto-detects MusicFree plugins as well.
	scURL, err := m.ImportURL(context.Background(), apiSrv.URL+"/plugin.js")
	if err != nil {
		t.Fatalf("ImportURL MusicFree plugin: %v", err)
	}
	if scURL.Format != "musicfree" || scURL.Name != "URLPlugin" {
		t.Fatalf("unexpected ImportURL MusicFree script: %+v", scURL)
	}

	// Verify search exercises axios, crypto-js, dayjs, he, and qs shims.
	sr := m.Search(context.Background(), "Starlight", "mf:"+sc.ID, 1, 20)
	if len(sr.Errors) > 0 {
		t.Fatalf("unexpected search errors: %v", sr.Errors)
	}
	if len(sr.Results) != 1 {
		t.Fatalf("expected 1 search result, got %d (%+v)", len(sr.Results), sr.Results)
	}
	hit := sr.Results[0]
	if hit.Name != "Starlight & Echo" || hit.Singer != "Auralis" || hit.AlbumName != "Cosmic" || hit.Interval != "03:25" {
		t.Fatalf("unexpected mapped SearchResult: %+v", hit)
	}
	if hit.Source != "mf:"+sc.ID || hit.SourceName != "MockMF" || hit.ScriptID != sc.ID || hit.ScriptName != "MockMF" {
		t.Fatalf("unexpected source/script attribution: %+v", hit)
	}
	if hit.Cover != "https://example.com/art.jpg" {
		t.Fatalf("unexpected cover: %q", hit.Cover)
	}
}

func TestMusicFreeSearchMergingWithLX(t *testing.T) {
	m := NewManager(t.TempDir())
	st := State{
		Enabled: true,
		Scripts: []Script{
			{
				ID:      "lx-mf1",
				Format:  "musicfree",
				Name:    "BiliMF",
				Enabled: true,
				Sources: []SourceInfo{{Key: "mf:lx-mf1", Name: "BiliMF", Actions: []string{"musicUrl"}, Qualitys: []string{"flac", "320k", "128k"}}},
			},
		},
	}
	raw := []SearchResult{
		{
			Token:      "lxs-1",
			Name:       "晴天",
			Singer:     "周杰伦",
			Interval:   "04:29",
			Source:     "wy",
			SourceName: "网易云音乐",
			Qualitys:   []string{"128k"},
		},
		{
			Token:      "mfs-1",
			Name:       "晴天",
			Singer:     "周杰伦",
			Interval:   "04:29",
			Source:     "mf:lx-mf1",
			SourceName: "BiliMF",
			ScriptID:   "lx-mf1",
			ScriptName: "BiliMF",
			Cover:      "https://example.com/mf.jpg",
			Qualitys:   []string{"flac", "320k", "128k"},
		},
		{
			Token:      "mfs-2",
			Name:       "独立曲目",
			Singer:     "独立音乐人",
			Interval:   "03:10",
			Source:     "mf:lx-mf1",
			SourceName: "BiliMF",
			ScriptID:   "lx-mf1",
			ScriptName: "BiliMF",
			Qualitys:   []string{"320k"},
		},
	}

	merged := m.rankAndGroupSearchResults(st, "晴天 周杰伦", raw)
	if len(merged) != 2 {
		t.Fatalf("expected 2 merged groups, got %d: %+v", len(merged), merged)
	}
	// Enabled MusicFree lossless hit should rank first and fold the duplicate wy hit into Alternatives.
	if merged[0].Token != "mfs-1" {
		t.Fatalf("expected MusicFree hit mfs-1 ranked first, got %+v", merged[0])
	}
	if len(merged[0].Alternatives) != 1 || merged[0].Alternatives[0].Token != "lxs-1" {
		t.Fatalf("expected wy duplicate folded into Alternatives, got %+v", merged[0].Alternatives)
	}
}

func TestMusicFreeResolveQualityLadderAndLosslessOnly(t *testing.T) {
	prev := allowLoopbackAudioURL
	allowLoopbackAudioURL = true
	t.Cleanup(func() { allowLoopbackAudioURL = prev })

	audioSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/super.flac":
			w.Header().Set("Content-Type", "audio/flac")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("fLaCmocklossless"))
		case "/high.mp3", "/low.mp3":
			w.Header().Set("Content-Type", "audio/mpeg")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("ID3\x03\x00\x00\x00\x00\x00\x00"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer audioSrv.Close()

	// Plugin 1: supports super (flac) + high (320k) + low (128k) depending on track id.
	pluginCode := fmt.Sprintf(`
module.exports = {
  platform: "QualityMF",
  version: "1.0.0",
  supportedSearchType: ["music"],
  async search(query, page, type) {
    return {
      isEnd: true,
      data: [
        { id: "track-lossless", title: "Lossless Track", artist: "Artist A", duration: 180 },
        { id: "track-high-only", title: "High Only Track", artist: "Artist B", duration: 200 },
        { id: "track-low-only", title: "Low Only Track", artist: "Artist C", duration: 210 }
      ]
    };
  },
  async getMediaSource(musicItem, quality) {
    if (musicItem.id === "track-lossless" && quality === "super") {
      return { url: %q };
    }
    if (musicItem.id === "track-high-only" && quality === "high") {
      return { url: %q };
    }
    if (musicItem.id === "track-low-only" && quality === "low") {
      return { url: %q };
    }
    return null;
  }
};
`, audioSrv.URL+"/super.flac", audioSrv.URL+"/high.mp3", audioSrv.URL+"/low.mp3")

	m := NewManager(t.TempDir())
	sc, err := m.ImportCode(context.Background(), pluginCode, "")
	if err != nil {
		t.Fatalf("ImportCode: %v", err)
	}

	sr := m.Search(context.Background(), "Track", "mf:"+sc.ID, 1, 10)
	if len(sr.Results) != 3 {
		t.Fatalf("expected 3 results, got %d (errors=%v)", len(sr.Results), sr.Errors)
	}

	tokenByName := map[string]string{}
	for _, r := range sr.Results {
		tokenByName[r.Name] = r.Token
	}

	// 1. Quality-first: flac -> super succeeds with flac.
	res, err := m.ResolveTokenWithOptions(context.Background(), tokenByName["Lossless Track"], "flac", ResolveOptions{LosslessOnly: true})
	if err != nil {
		t.Fatalf("expected lossless resolve to succeed: %v", err)
	}
	if res.Quality != "flac" || res.URL != audioSrv.URL+"/super.flac" || res.ScriptID != sc.ID || res.Source != "mf:"+sc.ID {
		t.Fatalf("unexpected lossless resolve result: %+v", res)
	}

	// 2. Fallback ladder: super fails -> high succeeds with 320k.
	res, err = m.ResolveToken(context.Background(), tokenByName["High Only Track"], "flac")
	if err != nil {
		t.Fatalf("expected fallback to high/320k: %v", err)
	}
	if res.Quality != "320k" || res.URL != audioSrv.URL+"/high.mp3" {
		t.Fatalf("expected 320k fallback, got %+v", res)
	}

	// 3. Fallback ladder: super/high/standard fail -> low succeeds with 128k.
	res, err = m.ResolveToken(context.Background(), tokenByName["Low Only Track"], "flac")
	if err != nil {
		t.Fatalf("expected fallback to low/128k: %v", err)
	}
	if res.Quality != "128k" || res.URL != audioSrv.URL+"/low.mp3" {
		t.Fatalf("expected 128k fallback from low, got %+v", res)
	}

	// 4. LosslessOnly rejection: when super is unavailable, must return ErrNoLosslessSource.
	_, err = m.ResolveTokenWithOptions(context.Background(), tokenByName["High Only Track"], "flac", ResolveOptions{LosslessOnly: true})
	if !errors.Is(err, ErrNoLosslessSource) {
		t.Fatalf("expected ErrNoLosslessSource when super unavailable, got: %v", err)
	}
	if !strings.Contains(err.Error(), "无损") {
		t.Fatalf("unexpected ErrNoLosslessSource text: %v", err)
	}
}
