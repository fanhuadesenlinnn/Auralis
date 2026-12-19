package lxsource

import (
	"context"
	"testing"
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
	m := NewManager(t.TempDir())
	sc, err := m.ImportCode(context.Background(), testLXSource, "")
	if err != nil {
		t.Fatalf("ImportCode: %v", err)
	}
	if sc.Name != "test lx source" || len(sc.Sources) != 1 || sc.Sources[0].Key != "kw" {
		t.Fatalf("unexpected script: %+v", sc)
	}
	// Unit test avoids live built-in provider network calls: seed one hit token directly.
	m.mu.Lock()
	m.hits["test-hit"] = cachedHit{Source: "kw", MusicInfo: map[string]any{"name": "Nova", "singer": "Auralis"}, Qualitys: []string{"128k", "320k"}}
	m.mu.Unlock()
	rr, err := m.ResolveToken(context.Background(), "test-hit", "320k")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if rr.Quality != "320k" || rr.URL != "https://example.com/320k.mp3" {
		t.Fatalf("resolve result: %+v", rr)
	}
	if url, _, ok := m.GetTicket("does-not-exist"); ok || url != "" {
		t.Fatal("missing ticket should be false")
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
