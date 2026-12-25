// Package lxsource implements an LX Music custom-source compatible host.
// It lets Auralis import LX Music JavaScript source scripts, query them for
// search results, resolve playable URLs, and proxy audio through the server.
package lxsource

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "embed"
)

//go:embed host.mjs
var hostScript []byte

//go:embed builtin_search.mjs
var builtinSearchScript []byte

// SourceInfo is one platform declaration from an LX script's inited event.
type SourceInfo struct {
	Key                      string   `json:"key"`
	Name                     string   `json:"name"`
	Type                     string   `json:"type,omitempty"`
	Actions                  []string `json:"actions"`
	Qualitys                 []string `json:"qualitys"`
	Features                 []string `json:"features,omitempty"`
	DefaultQuality           string   `json:"defaultQuality,omitempty"`
	SupportSearchSuggestions bool     `json:"supportSearchSuggestions,omitempty"`
}

// Script is one imported LX or MusicFree custom-source script.
type Script struct {
	ID          string       `json:"id"`
	Format      string       `json:"format,omitempty"`
	URL         string       `json:"url,omitempty"`
	Name        string       `json:"name"`
	Description string       `json:"description,omitempty"`
	Version     string       `json:"version,omitempty"`
	Author      string       `json:"author,omitempty"`
	Homepage    string       `json:"homepage,omitempty"`
	SHA256      string       `json:"sha256"`
	Size        int          `json:"size"`
	Enabled     bool         `json:"enabled"`
	ImportedAt  string       `json:"importedAt"`
	Sources     []SourceInfo `json:"sources"`
}

func (s Script) normalizedFormat() string {
	if strings.EqualFold(strings.TrimSpace(s.Format), "musicfree") {
		return "musicfree"
	}
	return "lx"
}

// State is persisted at <DATA_DIR>/lx/sources.json.
type State struct {
	Enabled bool     `json:"enabled"`
	Scripts []Script `json:"scripts"`
}

// SearchResult is one normalized LX search hit. Token is opaque and is used
// for resolving with ResolveToken (it keeps the original musicInfo server-side).
type SearchResult struct {
	Token        string         `json:"token"`
	Name         string         `json:"name"`
	Singer       string         `json:"singer"`
	AlbumName    string         `json:"albumName"`
	Interval     string         `json:"interval"`
	Source       string         `json:"source"`
	SourceName   string         `json:"sourceName"`
	ScriptID     string         `json:"scriptId"`
	ScriptName   string         `json:"scriptName"`
	Cover        string         `json:"cover,omitempty"`
	Qualitys     []string       `json:"qualitys,omitempty"`
	Alternatives []SearchResult `json:"alternatives,omitempty"`
}

type SearchResponse struct {
	Results []SearchResult `json:"results"`
	Errors  []string       `json:"errors,omitempty"`
	Total   int            `json:"total"`
}

const (
	maxCachedHits      = 4000
	hitTTL             = 2 * time.Hour
	ticketTTL          = 30 * time.Minute
	maxTickets         = 1000
	testSampleCacheTTL = 5 * time.Minute
)

var runHostFunc = runHost

type testSampleEntry struct {
	musicInfo map[string]any
	expiresAt time.Time
}

type testSampleFlight struct {
	done      chan struct{}
	musicInfo map[string]any
	err       error
}

type cachedHit struct {
	ScriptID  string
	Source    string
	MusicInfo map[string]any
	Qualitys  []string
	DefaultQ  string
	CreatedAt time.Time
}

type streamTicket struct {
	URL    string
	Name   string
	Create time.Time
}

// ErrNoLosslessSource is returned when LosslessOnly resolution finds no
// lossless (FLAC/Hi-Res) stream across any enabled LX source script.
var ErrNoLosslessSource = errors.New("当前所有启用的 LX 音源均未提供无损音质")

// ResolveOptions controls how ResolveTokenWithOptions selects qualities.
type ResolveOptions struct {
	LosslessOnly bool
}

func IsLosslessQuality(q string) bool {
	switch strings.ToLower(strings.TrimSpace(q)) {
	case "flac", "flac24bit", "hires", "ape", "wav":
		return true
	default:
		return false
	}
}

type ResolveResult struct {
	URL       string `json:"url"`
	StreamURL string `json:"streamUrl"`
	Quality   string `json:"quality"`
	ScriptID  string `json:"scriptId"`
	Source    string `json:"source"`
}

type Manager struct {
	mu                sync.Mutex
	root              string
	statePath         string
	scriptDir         string
	hostPath          string
	hits              map[string]cachedHit
	tickets           map[string]streamTicket
	searchSeq         int
	health            *healthTracker
	testSampleMu      sync.Mutex
	testSamples       map[string]testSampleEntry
	testSampleFlights map[string]*testSampleFlight
}

func (m *Manager) pruneHitsLocked(now time.Time) {
	for k, v := range m.hits {
		if !v.CreatedAt.IsZero() && now.Sub(v.CreatedAt) > hitTTL {
			delete(m.hits, k)
		}
	}
	if len(m.hits) <= maxCachedHits {
		return
	}
	type entry struct {
		key string
		ts  time.Time
	}
	list := make([]entry, 0, len(m.hits))
	for k, v := range m.hits {
		list = append(list, entry{key: k, ts: v.CreatedAt})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ts.Before(list[j].ts) })
	toDrop := len(m.hits) - maxCachedHits
	for i := 0; i < toDrop; i++ {
		delete(m.hits, list[i].key)
	}
}

func (m *Manager) pruneTicketsLocked(now time.Time) {
	for k, v := range m.tickets {
		if now.Sub(v.Create) > ticketTTL {
			delete(m.tickets, k)
		}
	}
	if len(m.tickets) <= maxTickets {
		return
	}
	type entry struct {
		key string
		ts  time.Time
	}
	list := make([]entry, 0, len(m.tickets))
	for k, v := range m.tickets {
		list = append(list, entry{key: k, ts: v.Create})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ts.Before(list[j].ts) })
	toDrop := len(m.tickets) - maxTickets
	for i := 0; i < toDrop; i++ {
		delete(m.tickets, list[i].key)
	}
}

// NewManager creates a manager rooted at <dataDir>/lx. It does not touch disk
// until a script is imported or a setting is changed.
func NewManager(dataDir string) *Manager {
	root := filepath.Join(dataDir, "lx")
	return &Manager{
		root: root, statePath: filepath.Join(root, "sources.json"), scriptDir: filepath.Join(root, "scripts"),
		hostPath: filepath.Join(root, "host.mjs"), hits: map[string]cachedHit{}, tickets: map[string]streamTicket{},
		health:            newHealthTracker(),
		testSamples:       map[string]testSampleEntry{},
		testSampleFlights: map[string]*testSampleFlight{},
	}
}

func (m *Manager) ensureDirLocked() error {
	if err := os.MkdirAll(m.scriptDir, 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(m.hostPath); os.IsNotExist(err) {
		if err := os.WriteFile(m.hostPath, hostScript, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) loadLocked() State {
	var st State
	b, err := os.ReadFile(m.statePath)
	if err == nil && len(bytes.TrimSpace(b)) > 0 {
		_ = json.Unmarshal(b, &st)
	}
	if st.Scripts == nil {
		st.Scripts = []Script{}
	}
	return st
}

func (m *Manager) saveLocked(st State) error {
	if err := m.ensureDirLocked(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.statePath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, m.statePath)
}

// Snapshot returns the persisted state.
func (m *Manager) Snapshot() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadLocked()
}

func (m *Manager) SetEnabled(enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.loadLocked()
	st.Enabled = enabled
	return m.saveLocked(st)
}

func (m *Manager) scriptPath(id string) string { return filepath.Join(m.scriptDir, id+".js") }

func (m *Manager) readCode(id string) (string, error) {
	b, err := os.ReadFile(m.scriptPath(id))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (m *Manager) writeCode(id, code string) error {
	if err := m.ensureDirLocked(); err != nil {
		return err
	}
	return os.WriteFile(m.scriptPath(id), []byte(code), 0o644)
}

type scriptMeta struct{ Name, Description, Version, Author, Homepage string }

var metaLine = regexp.MustCompile(`(?m)^\s*\*\s*@([A-Za-z]+)\s+(.+?)\s*$`)

func parseMeta(code string) scriptMeta {
	var out scriptMeta
	head := code
	if i := strings.Index(head, "*/"); i >= 0 && i < 8192 {
		head = head[:i]
	} else if len(head) > 8192 {
		head = head[:8192]
	}
	for _, mm := range metaLine.FindAllStringSubmatch(head, -1) {
		switch strings.ToLower(mm[1]) {
		case "name":
			out.Name = strings.TrimSpace(mm[2])
		case "description":
			out.Description = strings.TrimSpace(mm[2])
		case "version":
			out.Version = strings.TrimSpace(mm[2])
		case "author":
			out.Author = strings.TrimSpace(mm[2])
		case "homepage":
			out.Homepage = strings.TrimSpace(mm[2])
		}
	}
	return out
}

func hashHex(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func (m *Manager) nextIDLocked(url, sha string) string {
	st := m.loadLocked()
	for _, s := range st.Scripts {
		if (url != "" && s.URL == url) || (s.SHA256 == sha) {
			return s.ID
		}
	}
	h := hashHex(url + "|" + sha)
	return "lx-" + h[:10]
}

func (m *Manager) scriptEnabled(st State, id string) bool { return st.Enabled }

// ImportURL downloads a script from http(s) URL then imports its text.
func (m *Manager) ImportURL(ctx context.Context, rawURL string) (*Script, error) {
	rawURL = strings.TrimSpace(rawURL)
	if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
		return nil, errors.New("script URL must start with http:// or https://")
	}
	c2, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(c2, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Auralis LX source importer")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("download script: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 5*1024*1024))
	if err != nil {
		return nil, err
	}
	return m.ImportCode(ctx, string(body), rawURL)
}

// ImportCode validates/imports an LX custom source script or MusicFree JS plugin.
func (m *Manager) ImportCode(ctx context.Context, code, sourceURL string) (*Script, error) {
	if strings.TrimSpace(code) == "" {
		return nil, errors.New("empty script")
	}
	meta := parseMeta(code)
	sha := hashHex(code)

	probe, err := runHost(ctx, map[string]any{"mode": "probe", "code": code, "timeoutMs": 10000})
	if err == nil && probe.OK && len(probe.Sources) > 0 {
		if meta.Name == "" {
			meta.Name = "LX source"
		}
		m.mu.Lock()
		st := m.loadLocked()
		id := m.nextIDLocked(sourceURL, sha)
		sc := Script{
			ID:          id,
			Format:      "lx",
			URL:         sourceURL,
			Name:        meta.Name,
			Description: meta.Description,
			Version:     meta.Version,
			Author:      meta.Author,
			Homepage:    meta.Homepage,
			SHA256:      sha,
			Size:        len(code),
			Enabled:     true,
			ImportedAt:  time.Now().Format(time.RFC3339),
			Sources:     toSourceInfos(probe.Sources),
		}
		replaced := false
		for i := range st.Scripts {
			if st.Scripts[i].ID == id {
				st.Scripts[i] = sc
				replaced = true
				break
			}
		}
		if !replaced {
			st.Scripts = append(st.Scripts, sc)
		}
		st.Enabled = true
		if err := m.writeCode(id, code); err != nil {
			m.mu.Unlock()
			return nil, err
		}
		if err := m.saveLocked(st); err != nil {
			m.mu.Unlock()
			return nil, err
		}
		m.mu.Unlock()
		return &sc, nil
	}

	// Fallback: try probing as a CommonJS MusicFree plugin.
	mfProbe, mfErr := runHost(ctx, map[string]any{"mode": "mf_probe", "code": code, "timeoutMs": 10000})
	if mfErr == nil && mfProbe.OK {
		var mfMeta struct {
			Platform            string   `json:"platform"`
			Version             string   `json:"version"`
			Author              string   `json:"author"`
			SupportedSearchType []string `json:"supportedSearchType"`
		}
		_ = json.Unmarshal(mfProbe.Result, &mfMeta)
		platform := strings.TrimSpace(mfMeta.Platform)
		if platform == "" {
			platform = meta.Name
		}
		if platform == "" {
			platform = "MusicFree Plugin"
		}
		version := strings.TrimSpace(mfMeta.Version)
		if version == "" {
			version = meta.Version
		}
		author := strings.TrimSpace(mfMeta.Author)
		if author == "" {
			author = meta.Author
		}
		m.mu.Lock()
		st := m.loadLocked()
		id := m.nextIDLocked(sourceURL, sha)
		sc := Script{
			ID:          id,
			Format:      "musicfree",
			URL:         sourceURL,
			Name:        platform,
			Description: meta.Description,
			Version:     version,
			Author:      author,
			Homepage:    meta.Homepage,
			SHA256:      sha,
			Size:        len(code),
			Enabled:     true,
			ImportedAt:  time.Now().Format(time.RFC3339),
			Sources: []SourceInfo{{
				Key:      "mf:" + id,
				Name:     platform,
				Type:     "music",
				Actions:  []string{"musicUrl"},
				Qualitys: []string{"flac", "320k", "128k"},
			}},
		}
		replaced := false
		for i := range st.Scripts {
			if st.Scripts[i].ID == id {
				st.Scripts[i] = sc
				replaced = true
				break
			}
		}
		if !replaced {
			st.Scripts = append(st.Scripts, sc)
		}
		st.Enabled = true
		if err := m.writeCode(id, code); err != nil {
			m.mu.Unlock()
			return nil, err
		}
		if err := m.saveLocked(st); err != nil {
			m.mu.Unlock()
			return nil, err
		}
		m.mu.Unlock()
		return &sc, nil
	}

	if err != nil {
		return nil, err
	}
	if !probe.OK {
		return nil, fmt.Errorf("LX source init failed: %s", probe.Error)
	}
	return nil, errors.New("LX source sent no sources in inited")
}

func toSourceInfos(raw map[string]json.RawMessage) []SourceInfo {
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]SourceInfo, 0, len(raw))
	for _, k := range keys {
		var s SourceInfo
		if err := json.Unmarshal(raw[k], &s); err != nil {
			continue
		}
		s.Key = k
		if s.Type == "" {
			s.Type = "music"
		}
		if s.Actions == nil {
			s.Actions = []string{}
		}
		if s.Qualitys == nil {
			s.Qualitys = []string{}
		}
		out = append(out, s)
	}
	return out
}

func (m *Manager) SetScriptEnabled(id string, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.loadLocked()
	for i := range st.Scripts {
		if st.Scripts[i].ID == id {
			st.Scripts[i].Enabled = enabled
			return m.saveLocked(st)
		}
	}
	return errors.New("LX script not found")
}

func (m *Manager) DeleteScript(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.loadLocked()
	for i := range st.Scripts {
		if st.Scripts[i].ID == id {
			st.Scripts = append(st.Scripts[:i], st.Scripts[i+1:]...)
			_ = os.Remove(m.scriptPath(id))
			return m.saveLocked(st)
		}
	}
	return errors.New("LX script not found")
}

func (m *Manager) ReloadScript(ctx context.Context, id string) (*Script, error) {
	m.mu.Lock()
	st := m.loadLocked()
	m.mu.Unlock()
	var cur *Script
	for i := range st.Scripts {
		if st.Scripts[i].ID == id {
			c := st.Scripts[i]
			cur = &c
			break
		}
	}
	if cur == nil {
		return nil, errors.New("LX script not found")
	}
	if cur.URL != "" {
		return m.ImportURL(ctx, cur.URL)
	}
	code, err := m.readCode(id)
	if err != nil {
		return nil, err
	}
	return m.ImportCode(ctx, code, cur.URL)
}

func contains(items []string, v string) bool {
	for _, s := range items {
		if s == v {
			return true
		}
	}
	return false
}

func (m *Manager) entryFor(st State, scriptID string) (Script, bool) {
	for _, s := range st.Scripts {
		if s.ID == scriptID {
			return s, true
		}
	}
	return Script{}, false
}

func (m *Manager) sourceInfo(sc Script, key string) (SourceInfo, bool) {
	for _, s := range sc.Sources {
		if s.Key == key {
			return s, true
		}
	}
	return SourceInfo{}, false
}

func normalizeQuality(q string, allowed []string) string {
	q = strings.ToLower(strings.TrimSpace(q))
	if q != "" && (len(allowed) == 0 || contains(allowed, q)) {
		return q
	}
	return ""
}

func qualityRank(q string) int {
	switch strings.ToLower(q) {
	case "master":
		return 0
	case "atmos":
		return 1
	case "hires":
		return 2
	case "flac24bit":
		return 3
	case "flac":
		return 4
	case "320k":
		return 5
	case "128k":
		return 6
	}
	return 10
}

// Search asks every enabled script/source that advertises the search action.
// lxSimilar mirrors the similarity function used by LX's all-source search sort.
func lxSimilar(a, b string) float64 {
	ar, br := []rune(strings.ToLower(strings.TrimSpace(a))), []rune(strings.ToLower(strings.TrimSpace(b)))
	if len(ar) == 0 || len(br) == 0 {
		return 0
	}
	if len(ar) > len(br) {
		ar, br = br, ar
	}
	mp := make([]int, len(br)+1)
	for i := range mp {
		mp[i] = i
	}
	for i := 1; i <= len(ar); i++ {
		lt := mp[0]
		mp[0]++
		for j := 1; j <= len(br); j++ {
			tmp := mp[j] + 1
			if mp[j-1]+1 < tmp {
				tmp = mp[j-1] + 1
			}
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			if lt+cost < tmp {
				tmp = lt + cost
			}
			lt = mp[j]
			mp[j] = tmp
		}
	}
	return 1 - float64(mp[len(br)])/float64(len(br))
}

func builtinSourceName(key string) string {
	switch key {
	case "kw":
		return "酷我音乐"
	case "kg":
		return "酷狗音乐"
	case "tx":
		return "QQ音乐"
	case "wy":
		return "网易云音乐"
	case "mg":
		return "咪咕音乐"
	}
	return key
}

func qualitysFromItem(it map[string]any) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(v any) {
		if t, ok := v.(map[string]any); ok {
			if q := str(t["type"]); q != "" && !seen[q] {
				seen[q] = true
				out = append(out, q)
			}
		}
	}
	if mq, ok := it["meta"].(map[string]any); ok {
		if arr, ok := mq["qualitys"].([]any); ok {
			for _, x := range arr {
				add(x)
			}
		}
	}
	if arr, ok := it["types"].([]any); ok {
		for _, x := range arr {
			add(x)
		}
	}
	return out
}

func formatMFDuration(v any) string {
	switch d := v.(type) {
	case string:
		s := strings.TrimSpace(d)
		if s == "" {
			return ""
		}
		if strings.Contains(s, ":") {
			return s
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && f > 0 {
			sec := int(f + 0.5)
			return fmt.Sprintf("%02d:%02d", sec/60, sec%60)
		}
		return ""
	case float64:
		if d <= 0 {
			return ""
		}
		sec := int(d + 0.5)
		return fmt.Sprintf("%02d:%02d", sec/60, sec%60)
	case int:
		if d <= 0 {
			return ""
		}
		return fmt.Sprintf("%02d:%02d", d/60, d%60)
	default:
		return ""
	}
}

func mfQualitiesFromItem(it map[string]any) []string {
	if qm, ok := it["qualities"].(map[string]any); ok && len(qm) > 0 {
		out := make([]string, 0, 3)
		if qm["super"] != nil {
			out = append(out, "flac")
		}
		if qm["high"] != nil {
			out = append(out, "320k")
		}
		if qm["standard"] != nil || qm["low"] != nil {
			out = append(out, "128k")
		}
		if len(out) > 0 {
			return out
		}
	}
	return []string{"flac", "320k", "128k"}
}

// Search uses LX Music's built-in provider search (kw/kg/tx/wy/mg) — the same
// five providers and paging limits LX Desktop exposes — plus any enabled
// MusicFree JS plugins, then resolves the chosen hit through the owning source.
func (m *Manager) Search(ctx context.Context, keyword, sourceFilter string, page, limit int) SearchResponse {
	out := SearchResponse{Results: []SearchResult{}}
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return out
	}
	st := m.Snapshot()
	if !st.Enabled {
		return out
	}
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 50 {
		limit = 30
	}
	sourceFilter = strings.TrimSpace(sourceFilter)
	if sourceFilter == "" {
		sourceFilter = "all"
	}
	isBuiltinFilter := sourceFilter == "all" || contains([]string{"kw", "kg", "tx", "wy", "mg"}, sourceFilter)
	isMFFilter := sourceFilter == "all" || strings.HasPrefix(sourceFilter, "mf:")
	if !isBuiltinFilter && !isMFFilter {
		return out
	}

	var mfScripts []Script
	if isMFFilter {
		for _, sc := range st.Scripts {
			if !sc.Enabled || sc.normalizedFormat() != "musicfree" {
				continue
			}
			if sourceFilter == "all" || sourceFilter == "mf:"+sc.ID {
				mfScripts = append(mfScripts, sc)
			}
		}
	}

	type builtinSrc struct {
		Source string           `json:"source"`
		List   []map[string]any `json:"list"`
		Total  int              `json:"total"`
		Error  string           `json:"error"`
	}
	var (
		resMu       sync.Mutex
		builtinSrcs []builtinSrc
		mfTotal     int
		wg          sync.WaitGroup
	)

	if isBuiltinFilter {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h, herr := runHost(ctx, map[string]any{"mode": "builtin_search", "query": keyword, "source": sourceFilter, "page": page, "limit": limit})
			if herr != nil {
				resMu.Lock()
				out.Errors = append(out.Errors, "LX 源接口反馈搜索异常："+herr.Error())
				resMu.Unlock()
				return
			}
			if !h.OK {
				resMu.Lock()
				out.Errors = append(out.Errors, "LX 源接口反馈搜索失败："+shortErr(h.Error))
				resMu.Unlock()
				return
			}
			var srcs []builtinSrc
			if err := json.Unmarshal(h.Result, &srcs); err != nil {
				resMu.Lock()
				out.Errors = append(out.Errors, "LX 源接口返回数据解析失败："+err.Error())
				resMu.Unlock()
				return
			}
			var localResults []SearchResult
			var localErrors []string
			for _, sr := range srcs {
				if sr.Error != "" {
					localErrors = append(localErrors, fmt.Sprintf("LX 源接口（%s）反馈失败：%s", builtinSourceName(sr.Source), shortErr(sr.Error)))
					continue
				}
				for _, it := range sr.List {
					name := str(it["name"])
					singer := str(it["singer"])
					album := str(it["albumName"])
					if album == "" {
						if mm, ok := it["meta"].(map[string]any); ok {
							album = str(mm["albumName"])
						}
					}
					interval := str(it["interval"])
					cover := str(it["img"])
					if cover == "" {
						if mm, ok := it["meta"].(map[string]any); ok {
							cover = str(mm["picUrl"])
						}
					}
					q := qualitysFromItem(it)
					now := time.Now()
					m.mu.Lock()
					m.searchSeq++
					seq := m.searchSeq
					tok := "lxs-" + fmt.Sprintf("%d-%s", seq, hashHex(fmt.Sprintf("builtin|%s|%s|%s|%s", sr.Source, name, singer, fmt.Sprint(it["id"])))[:12])
					m.hits[tok] = cachedHit{Source: sr.Source, MusicInfo: it, Qualitys: q, CreatedAt: now}
					m.pruneHitsLocked(now)
					m.mu.Unlock()
					localResults = append(localResults, SearchResult{Token: tok, Name: name, Singer: singer, AlbumName: album, Interval: interval, Source: sr.Source, SourceName: builtinSourceName(sr.Source), ScriptID: "", ScriptName: "LX 内置搜索", Cover: cover, Qualitys: q})
				}
			}
			resMu.Lock()
			builtinSrcs = srcs
			out.Errors = append(out.Errors, localErrors...)
			out.Results = append(out.Results, localResults...)
			resMu.Unlock()
		}()
	}

	for _, sc := range mfScripts {
		sc := sc
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, err := m.readCode(sc.ID)
			if err != nil {
				resMu.Lock()
				out.Errors = append(out.Errors, fmt.Sprintf("MusicFree 插件「%s」读取失败：%s", sc.Name, shortErr(err.Error())))
				resMu.Unlock()
				return
			}
			h, herr := runHost(ctx, map[string]any{
				"mode":      "mf_search",
				"code":      code,
				"query":     keyword,
				"page":      page,
				"timeoutMs": 12000,
			})
			if herr != nil {
				resMu.Lock()
				out.Errors = append(out.Errors, fmt.Sprintf("MusicFree 插件「%s」搜索异常：%s", sc.Name, shortErr(herr.Error())))
				resMu.Unlock()
				return
			}
			if !h.OK {
				resMu.Lock()
				out.Errors = append(out.Errors, fmt.Sprintf("MusicFree 插件「%s」搜索失败：%s", sc.Name, shortErr(h.Error)))
				resMu.Unlock()
				return
			}
			var mfRes struct {
				IsEnd bool             `json:"isEnd"`
				Data  []map[string]any `json:"data"`
			}
			if err := json.Unmarshal(h.Result, &mfRes); err != nil {
				resMu.Lock()
				out.Errors = append(out.Errors, fmt.Sprintf("MusicFree 插件「%s」搜索结果解析失败：%s", sc.Name, shortErr(err.Error())))
				resMu.Unlock()
				return
			}
			srcKey := "mf:" + sc.ID
			localResults := make([]SearchResult, 0, len(mfRes.Data))
			for _, it := range mfRes.Data {
				if len(localResults) >= limit {
					break
				}
				name := strings.TrimSpace(str(it["title"]))
				if name == "" {
					name = strings.TrimSpace(str(it["name"]))
				}
				if name == "" {
					continue
				}
				singer := strings.TrimSpace(str(it["artist"]))
				if singer == "" {
					singer = strings.TrimSpace(str(it["singer"]))
				}
				album := strings.TrimSpace(str(it["album"]))
				if album == "" {
					album = strings.TrimSpace(str(it["albumName"]))
				}
				interval := formatMFDuration(it["duration"])
				cover := strings.TrimSpace(str(it["artwork"]))
				if cover == "" {
					cover = strings.TrimSpace(str(it["cover"]))
				}
				if cover == "" {
					cover = strings.TrimSpace(str(it["img"]))
				}
				quals := mfQualitiesFromItem(it)
				now := time.Now()
				m.mu.Lock()
				m.searchSeq++
				seq := m.searchSeq
				tok := "mfs-" + fmt.Sprintf("%d-%s", seq, hashHex(fmt.Sprintf("mf|%s|%s|%s|%s", sc.ID, name, singer, fmt.Sprint(it["id"])))[:12])
				m.hits[tok] = cachedHit{
					ScriptID:  sc.ID,
					Source:    srcKey,
					MusicInfo: it,
					Qualitys:  quals,
					CreatedAt: now,
				}
				m.pruneHitsLocked(now)
				m.mu.Unlock()
				localResults = append(localResults, SearchResult{
					Token:      tok,
					Name:       name,
					Singer:     singer,
					AlbumName:  album,
					Interval:   interval,
					Source:     srcKey,
					SourceName: sc.Name,
					ScriptID:   sc.ID,
					ScriptName: sc.Name,
					Cover:      cover,
					Qualitys:   quals,
				})
			}
			resMu.Lock()
			mfTotal += len(mfRes.Data)
			out.Results = append(out.Results, localResults...)
			resMu.Unlock()
		}()
	}

	wg.Wait()

	if sourceFilter == "all" && len(out.Results) > 1 {
		out.Results = m.rankAndGroupSearchResults(st, keyword, out.Results)
	}
	sumTotal := mfTotal
	for _, sr := range builtinSrcs {
		sumTotal += sr.Total
	}
	if sumTotal < len(out.Results) {
		sumTotal = len(out.Results)
	}
	out.Total = sumTotal
	return out
}

func lxSearchQualityBonus(quals []string) float64 {
	best := 0.0
	for _, q := range quals {
		switch strings.ToLower(strings.TrimSpace(q)) {
		case "flac24bit", "hires":
			if 0.14 > best {
				best = 0.14
			}
		case "flac":
			if 0.10 > best {
				best = 0.10
			}
		case "320k":
			if 0.04 > best {
				best = 0.04
			}
		}
	}
	return best
}

func lxSearchIntervalSec(s string) int {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) == 2 {
		m, err1 := strconv.Atoi(parts[0])
		sec, err2 := strconv.Atoi(parts[1])
		if err1 == nil && err2 == nil {
			return m*60 + sec
		}
	}
	return 0
}

func lxSearchVersionBucket(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "伴奏") || strings.Contains(lower, "instrumental") || strings.Contains(lower, "karaoke"):
		return "inst"
	case strings.Contains(lower, "dj版") || strings.Contains(lower, "dj ") || strings.Contains(lower, "remix"):
		return "dj"
	case strings.Contains(lower, "live") || strings.Contains(lower, "现场") || strings.Contains(lower, "現場"):
		return "live"
	case strings.Contains(lower, "翻唱") || strings.Contains(lower, "cover"):
		return "cover"
	default:
		return "std"
	}
}

// rankAndGroupSearchResults scores multi-platform hits by keyword relevance,
// enabled-script availability, declared audio quality, and variant cleanliness,
// then folds duplicate songs across platforms into a single primary hit with
// alternative platform sources attached.
func (m *Manager) rankAndGroupSearchResults(st State, keyword string, results []SearchResult) []SearchResult {
	supportedPlatform := make(map[string]bool)
	for _, src := range []string{"kw", "kg", "tx", "wy", "mg"} {
		if len(m.candidateScripts(st, src)) > 0 {
			supportedPlatform[src] = true
		}
	}
	for _, sc := range st.Scripts {
		if sc.Enabled && sc.normalizedFormat() == "musicfree" {
			supportedPlatform["mf:"+sc.ID] = true
		}
	}
	lowerKw := strings.ToLower(strings.TrimSpace(keyword))

	type scoredHit struct {
		res    SearchResult
		score  float64
		durSec int
		ver    string
		gKey   string
	}
	scored := make([]scoredHit, len(results))
	for i, r := range results {
		sc := lxSimilar(keyword, r.Name+" "+r.Singer)
		if nameSim := lxSimilar(keyword, r.Name); nameSim > sc {
			sc = sc*0.4 + nameSim*0.6
		}
		if supportedPlatform[r.Source] {
			sc += 0.22
		}
		sc += lxSearchQualityBonus(r.Qualitys)
		if strings.TrimSpace(r.Cover) != "" {
			sc += 0.02
		}
		if strings.TrimSpace(r.AlbumName) != "" {
			sc += 0.01
		}
		ver := lxSearchVersionBucket(r.Name)
		if ver != "std" {
			wantThis := (ver == "live" && (strings.Contains(lowerKw, "live") || strings.Contains(lowerKw, "现场"))) ||
				(ver == "dj" && (strings.Contains(lowerKw, "dj") || strings.Contains(lowerKw, "remix"))) ||
				(ver == "inst" && (strings.Contains(lowerKw, "伴奏") || strings.Contains(lowerKw, "纯音乐"))) ||
				(ver == "cover" && (strings.Contains(lowerKw, "翻唱") || strings.Contains(lowerKw, "cover")))
			if !wantThis {
				if ver == "live" {
					sc -= 0.08
				} else {
					sc -= 0.30
				}
			}
		}
		normTitle := strings.ToLower(strings.TrimSpace(r.Name))
		normSinger := strings.ToLower(strings.TrimSpace(r.Singer))
		scored[i] = scoredHit{
			res:    r,
			score:  sc,
			durSec: lxSearchIntervalSec(r.Interval),
			ver:    ver,
			gKey:   normTitle + "|" + normSinger + "|" + ver,
		}
	}

	sort.SliceStable(scored, func(i, j int) bool {
		return scored[i].score > scored[j].score
	})

	type group struct {
		primary scoredHit
		alts    []SearchResult
	}
	var groups []group
	byKey := make(map[string][]int)

	for _, item := range scored {
		matchedIdx := -1
		if candIdxs, ok := byKey[item.gKey]; ok {
			for _, gi := range candIdxs {
				pDur := groups[gi].primary.durSec
				if pDur == 0 || item.durSec == 0 || absInt(pDur-item.durSec) <= 6 {
					matchedIdx = gi
					break
				}
			}
		}
		if matchedIdx < 0 {
			gi := len(groups)
			groups = append(groups, group{primary: item})
			byKey[item.gKey] = append(byKey[item.gKey], gi)
		} else {
			// Avoid duplicating the exact same platform twice inside alternatives
			dupSrc := groups[matchedIdx].primary.res.Source == item.res.Source
			if !dupSrc {
				for _, a := range groups[matchedIdx].alts {
					if a.Source == item.res.Source {
						dupSrc = true
						break
					}
				}
			}
			if !dupSrc && len(groups[matchedIdx].alts) < 4 {
				groups[matchedIdx].alts = append(groups[matchedIdx].alts, item.res)
			}
		}
	}

	out := make([]SearchResult, 0, len(groups))
	for _, g := range groups {
		p := g.primary.res
		if len(g.alts) > 0 {
			p.Alternatives = g.alts
		}
		out = append(out, p)
	}
	return out
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func str(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}
func shortErr(s string) string {
	if len(s) > 300 {
		return s[:300]
	}
	return s
}

type hostResult struct {
	OK      bool
	Sources map[string]json.RawMessage
	Result  json.RawMessage
	Error   string
}

func runHost(ctx context.Context, payload map[string]any) (*hostResult, error) {
	return globalNodePool.run(ctx, payload)
}

// ResolveToken resolves a search hit token by calling the script's musicUrl.
// It tries requested quality first, then lower supported qualities on failure.
func (m *Manager) candidateScripts(st State, source string) []Script {
	out := []Script{}
	for _, sc := range st.Scripts {
		if !sc.Enabled {
			continue
		}
		if si, ok := m.sourceInfo(sc, source); ok && contains(si.Actions, "musicUrl") {
			out = append(out, sc)
		}
	}
	return out
}

// allowLoopbackAudioURL is a test-only hook allowing httptest.NewServer loopback URLs.
var allowLoopbackAudioURL = false

func isBlockedAudioIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() && !allowLoopbackAudioURL {
		return true
	}
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
		return true
	}
	return false
}

// ValidateExternalAudioURL blocks non-HTTP(S) schemes, localhost, loopback, link-local
// (169.254.0.0/16 & fe80::/10), and unspecified addresses to prevent SSRF.
func ValidateExternalAudioURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return errors.New("LX 源接口返回了无效的音频链接")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return errors.New("LX 源接口返回了不支持的音频链接协议")
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return errors.New("LX 源接口返回的音频链接缺少主机名")
	}
	lowerHost := strings.ToLower(host)
	if !allowLoopbackAudioURL && (lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost")) {
		return errors.New("LX 源接口返回了不允许访问的本地地址")
	}
	if ip := net.ParseIP(host); ip != nil {
		if isBlockedAudioIP(ip) {
			return errors.New("LX 源接口返回了不允许访问的内网或保留地址")
		}
		return nil
	}
	dctx, dcancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer dcancel()
	if addrs, err := net.DefaultResolver.LookupIPAddr(dctx, host); err == nil {
		for _, addr := range addrs {
			if isBlockedAudioIP(addr.IP) {
				return errors.New("LX 源接口返回了不允许访问的内网或保留地址")
			}
		}
	}
	return nil
}

var lxProbeClient = &http.Client{
	Timeout: 6 * time.Second,
	Transport: &http.Transport{
		ResponseHeaderTimeout: 5 * time.Second,
		IdleConnTimeout:       30 * time.Second,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return ValidateExternalAudioURL(req.URL.String())
	},
}

func probeAudioURL(ctx context.Context, rawURL string) error {
	if err := ValidateExternalAudioURL(rawURL); err != nil {
		return err
	}
	pctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Auralis LX audio probe)")
	req.Header.Set("Range", "bytes=0-1023")
	resp, err := lxProbeClient.Do(req)
	if err != nil {
		return fmt.Errorf("LX 源接口返回的音频链接无法访问")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("LX 源接口返回的音频链接拒绝访问或已失效（HTTP %d）", resp.StatusCode)
	}
	finalURL := ""
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = strings.ToLower(resp.Request.URL.String())
	}
	if strings.Contains(finalURL, "music.163.com/404") || strings.HasSuffix(finalURL, "/404") {
		return errors.New("LX 源接口返回了 404 无效外链（可能是 VIP 或无版权）")
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "text/") || strings.Contains(ct, "html") || strings.Contains(ct, "json") || strings.Contains(ct, "xml") {
		return errors.New("LX 源接口返回了网页或错误数据而非音频流")
	}
	buf, _ := io.ReadAll(io.LimitReader(resp.Body, 64))
	head := strings.ToLower(strings.TrimSpace(string(buf)))
	if strings.HasPrefix(head, "<!doctype") || strings.HasPrefix(head, "<html") || strings.HasPrefix(head, "{\"code\"") || strings.HasPrefix(head, "{\"msg\"") {
		return errors.New("LX 源接口返回了无效内容而非音频流")
	}
	return nil
}

func intersectQualities(requested []string, supported []string) []string {
	if len(supported) == 0 {
		return requested
	}
	allow := make(map[string]bool, len(supported))
	for _, s := range supported {
		allow[strings.ToLower(strings.TrimSpace(s))] = true
	}
	var out []string
	for _, r := range requested {
		if allow[strings.ToLower(strings.TrimSpace(r))] {
			out = append(out, r)
		}
	}
	return out
}

func cleanLXErrText(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	s = strings.TrimPrefix(s, "Error: ")
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}

func friendlyResolveError(sourceName, lastErr string) string {
	return friendlyResolveErrorWithScript(sourceName, "", lastErr)
}

func friendlyResolveErrorWithScript(sourceName, scriptName, lastErr string) string {
	msg := cleanLXErrText(lastErr)
	lower := strings.ToLower(msg)
	prefix := "LX 源接口"
	if strings.TrimSpace(scriptName) != "" {
		prefix = fmt.Sprintf("LX 源接口「%s」", strings.TrimSpace(scriptName))
	}
	switch {
	case msg == "" || msg == "empty URL":
		return fmt.Sprintf("%s反馈「%s」暂无可播放地址（可能暂不支持此歌曲或需要 VIP）", prefix, sourceName)
	case strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline exceeded") || strings.Contains(lower, "aborted"):
		return fmt.Sprintf("%s反馈「%s」响应超时，当前接口不可用，请稍后重试或切换其他平台/音源", prefix, sourceName)
	case strings.Contains(msg, "所有音源均失败"):
		return fmt.Sprintf("%s反馈「%s」该曲目不可用（接口失效、限流或无版权），请尝试其他平台或更换 LX 源", prefix, sourceName)
	case strings.HasPrefix(msg, "LX 源接口"):
		if strings.TrimSpace(scriptName) != "" && !strings.Contains(msg, scriptName) {
			return fmt.Sprintf("%s（%s）：%s", prefix, sourceName, strings.TrimPrefix(msg, "LX 源接口"))
		}
		return msg
	case strings.Contains(msg, "404") || strings.Contains(msg, "非音频") || strings.Contains(msg, "无效"):
		return fmt.Sprintf("%s反馈「%s」不可用：%s", prefix, sourceName, msg)
	default:
		return fmt.Sprintf("%s反馈「%s」不可用：%s", prefix, sourceName, msg)
	}
}

func (m *Manager) ResolveToken(ctx context.Context, token, quality string) (*ResolveResult, error) {
	return m.ResolveTokenWithOptions(ctx, token, quality, ResolveOptions{})
}

func (m *Manager) ResolveTokenWithOptions(ctx context.Context, token, quality string, opts ResolveOptions) (*ResolveResult, error) {
	m.mu.Lock()
	hit, ok := m.hits[token]
	if ok && !hit.CreatedAt.IsZero() && time.Since(hit.CreatedAt) > hitTTL {
		delete(m.hits, token)
		ok = false
	}
	m.mu.Unlock()
	if !ok {
		return nil, errors.New("LX 源搜索结果已过期，请重新搜索后再试")
	}
	st := m.Snapshot()
	if !st.Enabled {
		return nil, errors.New("LX 在线音源已关闭，请先在「媒体库与设置」中开启")
	}
	if strings.HasPrefix(hit.Source, "mf:") {
		return m.resolveMusicFreeToken(ctx, st, hit, quality, opts)
	}
	srcName := builtinSourceName(hit.Source)
	candidates := m.candidateScripts(st, hit.Source)
	if len(candidates) == 0 {
		return nil, fmt.Errorf("LX 源接口不可用：当前没有启用的 LX 源支持「%s」，请先在「媒体库与设置」中启用或导入对应音源", srcName)
	}
	baseQualities := orderedQualities(hit.Qualitys, quality)
	if len(baseQualities) == 0 {
		baseQualities = []string{"128k"}
	}
	rctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()

	// Prepare candidate scripts and build a unified quality ladder (highest -> lowest)
	// so we try every enabled script at the desired higher quality before falling back
	// to a lower quality on an earlier script.
	type preparedScript struct {
		sc        Script
		code      string
		qualities []string
		hasQual   map[string]bool
	}
	prepared := make([]preparedScript, 0, len(candidates))
	ladderSet := make(map[string]bool)
	var ladder []string
	var lastErr, lastScriptName string
	for _, sc := range candidates {
		code, err := m.readCode(sc.ID)
		if err != nil {
			lastErr = err.Error()
			lastScriptName = sc.Name
			continue
		}
		var supported []string
		if si, ok := m.sourceInfo(sc, hit.Source); ok {
			supported = si.Qualitys
		}
		qualities := intersectQualities(baseQualities, supported)
		if len(qualities) == 0 {
			qualities = orderedQualities(supported, quality)
		}
		if len(qualities) == 0 {
			qualities = []string{"128k"}
		}
		qMap := make(map[string]bool, len(qualities))
		for _, q := range qualities {
			if opts.LosslessOnly && !IsLosslessQuality(q) {
				continue
			}
			qMap[q] = true
			if !ladderSet[q] {
				ladderSet[q] = true
				ladder = append(ladder, q)
			}
		}
		if len(qMap) == 0 {
			continue
		}
		prepared = append(prepared, preparedScript{sc: sc, code: code, qualities: qualities, hasQual: qMap})
	}
	ladder = orderedQualities(ladder, quality)
	if opts.LosslessOnly && len(ladder) == 0 {
		return nil, ErrNoLosslessSource
	}

	for _, q := range ladder {
		// Partition scripts supporting quality q into healthy vs cooling-down,
		// then sort healthy scripts by adaptive health score (success rate + speed).
		var healthy, cooling []preparedScript
		for _, ps := range prepared {
			if !ps.hasQual[q] {
				continue
			}
			if m.health != nil && m.health.isCoolingDown(ps.sc.ID, hit.Source, q) {
				cooling = append(cooling, ps)
			} else {
				healthy = append(healthy, ps)
			}
		}
		sort.SliceStable(healthy, func(i, j int) bool {
			return m.health.score(healthy[i].sc.ID, hit.Source, q) > m.health.score(healthy[j].sc.ID, hit.Source, q)
		})
		ordered := healthy
		if len(ordered) == 0 {
			ordered = cooling
		}
		for _, ps := range ordered {
			lastScriptName = ps.sc.Name
			if rctx.Err() != nil {
				return nil, errors.New(friendlyResolveErrorWithScript(srcName, ps.sc.Name, "timeout"))
			}
			start := time.Now()
			h, herr := runHost(rctx, map[string]any{"mode": "request", "code": ps.code, "source": hit.Source, "action": "musicUrl", "info": map[string]any{"type": q, "musicInfo": hit.MusicInfo}, "timeoutMs": 10000})
			elapsed := time.Since(start)
			if herr != nil {
				m.health.record(ps.sc.ID, hit.Source, q, false, elapsed)
				lastErr = herr.Error()
				continue
			}
			if !h.OK {
				m.health.record(ps.sc.ID, hit.Source, q, false, elapsed)
				lastErr = h.Error
				continue
			}
			u := extractURL(h.Result)
			if u == "" {
				m.health.record(ps.sc.ID, hit.Source, q, false, elapsed)
				lastErr = "empty URL"
				continue
			}
			if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
				m.health.record(ps.sc.ID, hit.Source, q, false, elapsed)
				lastErr = "返回了无效的音频链接协议"
				continue
			}
			if err := probeAudioURL(rctx, u); err != nil {
				m.health.record(ps.sc.ID, hit.Source, q, false, elapsed)
				lastErr = err.Error()
				continue
			}
			m.health.record(ps.sc.ID, hit.Source, q, true, elapsed)
			tok := m.newTicket(u, sanitizeFilename(fmt.Sprintf("%s - %s [%s]", str(hit.MusicInfo["singer"]), str(hit.MusicInfo["name"]), q))+lxQualityExt(q))
			return &ResolveResult{URL: u, StreamURL: "/api/lx/stream?token=" + tok, Quality: q, ScriptID: ps.sc.ID, Source: hit.Source}, nil
		}
	}
	if opts.LosslessOnly {
		return nil, ErrNoLosslessSource
	}
	return nil, errors.New(friendlyResolveErrorWithScript(srcName, lastScriptName, lastErr))
}

func normalizeMFRequestedQuality(q string) string {
	switch strings.ToLower(strings.TrimSpace(q)) {
	case "super", "flac", "flac24bit", "hires", "master", "atmos":
		return "flac"
	case "high", "320k":
		return "320k"
	case "standard", "low", "128k":
		return "128k"
	default:
		return "flac"
	}
}

func (m *Manager) resolveMusicFreeToken(ctx context.Context, st State, hit cachedHit, quality string, opts ResolveOptions) (*ResolveResult, error) {
	scriptID := strings.TrimSpace(hit.ScriptID)
	if scriptID == "" {
		scriptID = strings.TrimPrefix(hit.Source, "mf:")
	}
	sc, ok := m.entryFor(st, scriptID)
	if !ok || !sc.Enabled {
		return nil, fmt.Errorf("MusicFree 插件不可用：对应的音源插件未启用或已删除")
	}
	code, err := m.readCode(sc.ID)
	if err != nil {
		return nil, fmt.Errorf("读取 MusicFree 插件「%s」失败：%w", sc.Name, err)
	}

	type mfStep struct {
		lxQ string
		mfQ string
	}
	var steps []mfStep
	if opts.LosslessOnly {
		steps = []mfStep{{lxQ: "flac", mfQ: "super"}}
	} else {
		reqQ := normalizeMFRequestedQuality(quality)
		order := orderedQualities([]string{"flac", "320k", "128k"}, reqQ)
		for _, q := range order {
			switch q {
			case "flac":
				steps = append(steps, mfStep{lxQ: "flac", mfQ: "super"})
			case "320k":
				steps = append(steps, mfStep{lxQ: "320k", mfQ: "high"})
			case "128k":
				steps = append(steps, mfStep{lxQ: "128k", mfQ: "standard"})
				steps = append(steps, mfStep{lxQ: "128k", mfQ: "low"})
			}
		}
	}

	rctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()

	var lastErr string
	for _, step := range steps {
		if rctx.Err() != nil {
			if opts.LosslessOnly {
				return nil, ErrNoLosslessSource
			}
			return nil, errors.New(friendlyResolveErrorWithScript(sc.Name, sc.Name, "timeout"))
		}
		start := time.Now()
		h, herr := runHost(rctx, map[string]any{
			"mode":      "mf_media",
			"code":      code,
			"musicItem": hit.MusicInfo,
			"quality":   step.mfQ,
			"timeoutMs": 10000,
		})
		elapsed := time.Since(start)
		if herr != nil {
			m.health.record(sc.ID, hit.Source, step.lxQ, false, elapsed)
			lastErr = herr.Error()
			continue
		}
		if !h.OK {
			m.health.record(sc.ID, hit.Source, step.lxQ, false, elapsed)
			lastErr = h.Error
			continue
		}
		u := extractURL(h.Result)
		if u == "" {
			m.health.record(sc.ID, hit.Source, step.lxQ, false, elapsed)
			lastErr = "empty URL"
			continue
		}
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			m.health.record(sc.ID, hit.Source, step.lxQ, false, elapsed)
			lastErr = "返回了无效的音频链接协议"
			continue
		}
		if err := probeAudioURL(rctx, u); err != nil {
			m.health.record(sc.ID, hit.Source, step.lxQ, false, elapsed)
			lastErr = err.Error()
			continue
		}
		m.health.record(sc.ID, hit.Source, step.lxQ, true, elapsed)
		artist := str(hit.MusicInfo["artist"])
		if artist == "" {
			artist = str(hit.MusicInfo["singer"])
		}
		title := str(hit.MusicInfo["title"])
		if title == "" {
			title = str(hit.MusicInfo["name"])
		}
		tok := m.newTicket(u, sanitizeFilename(fmt.Sprintf("%s - %s [%s]", artist, title, step.lxQ))+lxQualityExt(step.lxQ))
		return &ResolveResult{
			URL:       u,
			StreamURL: "/api/lx/stream?token=" + tok,
			Quality:   step.lxQ,
			ScriptID:  sc.ID,
			Source:    hit.Source,
		}, nil
	}
	if opts.LosslessOnly {
		return nil, ErrNoLosslessSource
	}
	return nil, errors.New(friendlyResolveErrorWithScript(sc.Name, sc.Name, lastErr))
}

// ScriptPlatformTestResult describes the availability probe for one platform declared by an LX script.
type ScriptPlatformTestResult struct {
	Source         string   `json:"source"`
	SourceName     string   `json:"sourceName"`
	OK             bool     `json:"ok"`
	HighestQuality string   `json:"highestQuality,omitempty"`
	DeclaredMax    string   `json:"declaredMax,omitempty"`
	TestedQualities []string `json:"testedQualities,omitempty"`
	LatencyMs      int64    `json:"latencyMs"`
	SampleTrack    string   `json:"sampleTrack,omitempty"`
	Error          string   `json:"error,omitempty"`
}

// ScriptTestResult summarizes an on-demand availability & max-quality test of one LX script.
type ScriptTestResult struct {
	ScriptID           string                     `json:"scriptId"`
	ScriptName         string                     `json:"scriptName"`
	OK                 bool                       `json:"ok"`
	HighestQuality     string                     `json:"highestQuality,omitempty"`
	DeclaredMaxQuality string                     `json:"declaredMaxQuality,omitempty"`
	LatencyMs          int64                      `json:"latencyMs"`
	Summary            string                     `json:"summary"`
	Platforms          []ScriptPlatformTestResult `json:"platforms"`
}

var lxQualityRankOrder = []string{"master", "atmos", "hires", "flac24bit", "flac", "320k", "128k"}

func rankLXQuality(q string) int {
	ql := strings.ToLower(strings.TrimSpace(q))
	for i, k := range lxQualityRankOrder {
		if k == ql {
			return len(lxQualityRankOrder) - i
		}
	}
	return 0
}

func sortLXQualitiesDesc(qs []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(qs))
	for _, q := range qs {
		ql := strings.ToLower(strings.TrimSpace(q))
		if ql == "" || seen[ql] {
			continue
		}
		seen[ql] = true
		out = append(out, ql)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return rankLXQuality(out[i]) > rankLXQuality(out[j])
	})
	return out
}

func cloneMusicInfo(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

// getTestSampleTrack fetches and caches a sample track metadata object for the given
// platform ("晴天") with a 5-minute TTL and singleflight deduplication so batch testing
// multiple scripts does not repeat identical upstream searches.
func (m *Manager) getTestSampleTrack(ctx context.Context, platform string) (map[string]any, error) {
	now := time.Now()
	m.testSampleMu.Lock()
	if m.testSamples == nil {
		m.testSamples = make(map[string]testSampleEntry)
	}
	if m.testSampleFlights == nil {
		m.testSampleFlights = make(map[string]*testSampleFlight)
	}
	if ent, ok := m.testSamples[platform]; ok && now.Before(ent.expiresAt) && ent.musicInfo != nil {
		cp := cloneMusicInfo(ent.musicInfo)
		m.testSampleMu.Unlock()
		return cp, nil
	}
	flight, inFlight := m.testSampleFlights[platform]
	if !inFlight {
		flight = &testSampleFlight{done: make(chan struct{})}
		m.testSampleFlights[platform] = flight
		go func() {
			sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			sh, serr := runHostFunc(sctx, map[string]any{
				"mode":   "builtin_search",
				"query":  "晴天",
				"source": platform,
				"page":   1,
				"limit":  3,
			})
			var info map[string]any
			var err error
			if serr != nil || sh == nil || !sh.OK {
				errTxt := "内置搜索失败"
				if serr != nil {
					errTxt = serr.Error()
				} else if sh != nil && sh.Error != "" {
					errTxt = sh.Error
				}
				err = errors.New(errTxt)
			} else {
				var srcs []struct {
					Source string           `json:"source"`
					List   []map[string]any `json:"list"`
					Error  string           `json:"error"`
				}
				if uerr := json.Unmarshal(sh.Result, &srcs); uerr != nil || len(srcs) == 0 || len(srcs[0].List) == 0 {
					errTxt := "搜索未返回测试曲目"
					if len(srcs) > 0 && srcs[0].Error != "" {
						errTxt = srcs[0].Error
					}
					err = errors.New(errTxt)
				} else {
					info = srcs[0].List[0]
				}
			}
			flight.musicInfo = info
			flight.err = err
			m.testSampleMu.Lock()
			if err == nil && info != nil {
				m.testSamples[platform] = testSampleEntry{
					musicInfo: cloneMusicInfo(info),
					expiresAt: time.Now().Add(testSampleCacheTTL),
				}
			}
			delete(m.testSampleFlights, platform)
			m.testSampleMu.Unlock()
			close(flight.done)
		}()
	}
	m.testSampleMu.Unlock()

	select {
	case <-flight.done:
		if flight.err != nil {
			return nil, flight.err
		}
		return cloneMusicInfo(flight.musicInfo), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// TestScript probes a specific LX custom source script by fetching sample tracks
// from LX's built-in search and resolving musicUrl from highest declared quality down,
// verifying that the returned audio URL actually passes probeAudioURL.
func (m *Manager) TestScript(ctx context.Context, id string) (*ScriptTestResult, error) {
	st := m.Snapshot()
	var sc Script
	found := false
	for _, item := range st.Scripts {
		if item.ID == id {
			sc = item
			found = true
			break
		}
	}
	if !found {
		return nil, errors.New("未找到指定的 LX 源脚本")
	}
	code, err := m.readCode(sc.ID)
	if err != nil {
		return nil, fmt.Errorf("读取 LX 源脚本失败：%w", err)
	}

	preferredOrder := []string{"kw", "tx", "wy", "kg", "mg"}
	var targets []SourceInfo
	for _, key := range preferredOrder {
		if si, ok := m.sourceInfo(sc, key); ok && contains(si.Actions, "musicUrl") {
			targets = append(targets, si)
		}
	}
	for _, si := range sc.Sources {
		if !contains(si.Actions, "musicUrl") || contains(preferredOrder, si.Key) {
			continue
		}
		targets = append(targets, si)
	}
	if len(targets) == 0 {
		return &ScriptTestResult{
			ScriptID:   sc.ID,
			ScriptName: sc.Name,
			OK:         false,
			Summary:    fmt.Sprintf("LX 源接口「%s」未声明任何支持播放（musicUrl）的平台", sc.Name),
			Platforms:  []ScriptPlatformTestResult{},
		}, nil
	}
	if len(targets) > 3 {
		targets = targets[:3]
	}

	tctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	totalStart := time.Now()

	res := &ScriptTestResult{
		ScriptID:   sc.ID,
		ScriptName: sc.Name,
		Platforms:  make([]ScriptPlatformTestResult, 0, len(targets)),
	}
	for _, si := range sc.Sources {
		if !contains(si.Actions, "musicUrl") {
			continue
		}
		sorted := sortLXQualitiesDesc(si.Qualitys)
		if len(sorted) > 0 && rankLXQuality(sorted[0]) > rankLXQuality(res.DeclaredMaxQuality) {
			res.DeclaredMaxQuality = sorted[0]
		}
	}

	results := make([]ScriptPlatformTestResult, len(targets))
	var wg sync.WaitGroup
	for i, si := range targets {
		wg.Add(1)
		go func(idx int, si SourceInfo) {
			defer wg.Done()
			pctx, pcancel := context.WithTimeout(tctx, 18*time.Second)
			defer pcancel()
			pStart := time.Now()
			srcName := builtinSourceName(si.Key)
			quals := sortLXQualitiesDesc(si.Qualitys)
			if len(quals) == 0 {
				quals = []string{"flac", "320k", "128k"}
			}
			pr := ScriptPlatformTestResult{
				Source:      si.Key,
				SourceName:  srcName,
				DeclaredMax: quals[0],
			}

			// Fetch (or reuse cached) sample track metadata from built-in search for this platform
			musicInfo, serr := m.getTestSampleTrack(pctx, si.Key)
			if serr != nil {
				pr.Error = friendlyResolveErrorWithScript(srcName, sc.Name, serr.Error())
				pr.LatencyMs = time.Since(pStart).Milliseconds()
				results[idx] = pr
				return
			}
			pr.SampleTrack = strings.TrimSpace(str(musicInfo["name"]) + " - " + str(musicInfo["singer"]))

			// Try qualities from highest to lowest (cap to 4 attempts per platform to keep test snappy)
			tryQuals := quals
			if len(tryQuals) > 4 {
				tryQuals = []string{quals[0], quals[1], "320k", "128k"}
				tryQuals = sortLXQualitiesDesc(tryQuals)
			}
			var lastErr string
			for _, q := range tryQuals {
				pr.TestedQualities = append(pr.TestedQualities, q)
				h, herr := runHostFunc(pctx, map[string]any{
					"mode":      "request",
					"code":      code,
					"source":    si.Key,
					"action":    "musicUrl",
					"info":      map[string]any{"type": q, "musicInfo": musicInfo},
					"timeoutMs": 9000,
				})
				if herr != nil {
					lastErr = herr.Error()
					continue
				}
				if !h.OK {
					lastErr = h.Error
					continue
				}
				u := extractURL(h.Result)
				if u == "" {
					lastErr = "empty URL"
					continue
				}
				if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
					lastErr = "返回了无效的音频链接协议"
					continue
				}
				if err := probeAudioURL(pctx, u); err != nil {
					lastErr = err.Error()
					continue
				}
				pr.OK = true
				pr.HighestQuality = q
				break
			}
			if !pr.OK {
				pr.Error = friendlyResolveErrorWithScript(srcName, sc.Name, lastErr)
			}
			pr.LatencyMs = time.Since(pStart).Milliseconds()
			results[idx] = pr
		}(i, si)
	}
	wg.Wait()

	res.Platforms = results
	res.LatencyMs = time.Since(totalStart).Milliseconds()
	okCount := 0
	for _, p := range res.Platforms {
		if p.OK {
			okCount++
			if rankLXQuality(p.HighestQuality) > rankLXQuality(res.HighestQuality) {
				res.HighestQuality = p.HighestQuality
			}
		}
	}
	res.OK = okCount > 0
	if res.OK {
		res.Summary = fmt.Sprintf("可用（%d/%d 个测试平台通过）· 实测最高音质：%s", okCount, len(res.Platforms), strings.ToUpper(res.HighestQuality))
	} else if len(res.Platforms) > 0 && res.Platforms[0].Error != "" {
		res.Summary = res.Platforms[0].Error
	} else {
		res.Summary = fmt.Sprintf("LX 源接口「%s」测试未通过，所有测试平台均无法解析可用音频", sc.Name)
	}
	return res, nil
}

func lxQualityExt(q string) string {
	switch strings.ToLower(strings.TrimSpace(q)) {
	case "flac", "flac24bit", "hires", "atmos", "master":
		return ".flac"
	default:
		return ".mp3"
	}
}

func sanitizeFilename(name string) string {
	r := strings.NewReplacer("/", "_", "\\", "_", ":", " ", "*", "", "?", "", "\"", "", "<", "", ">", "", "|", "")
	clean := strings.TrimSpace(r.Replace(name))
	if clean == "" {
		return "auralis-track"
	}
	return clean
}

func orderedQualities(allowed []string, requested string) []string {
	if len(allowed) == 0 {
		return []string{"128k"}
	}
	q := normalizeQuality(requested, allowed)
	reqRank := qualityRank(requested)
	out := []string{}
	if q != "" {
		out = append(out, q)
	}
	lowerOrEq := []string{}
	higher := []string{}
	for _, r := range allowed {
		if r == q {
			continue
		}
		if qualityRank(r) >= reqRank {
			lowerOrEq = append(lowerOrEq, r)
		} else {
			higher = append(higher, r)
		}
	}
	// Step down smoothly from requested quality first (e.g. flac -> 320k -> 128k),
	// then try higher available qualities only if all lower tiers fail.
	sort.SliceStable(lowerOrEq, func(i, j int) bool { return qualityRank(lowerOrEq[i]) < qualityRank(lowerOrEq[j]) })
	sort.SliceStable(higher, func(i, j int) bool { return qualityRank(higher[i]) > qualityRank(higher[j]) })
	out = append(out, lowerOrEq...)
	out = append(out, higher...)
	return out
}

func extractURL(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil {
		for _, k := range []string{"url", "musicUrl", "src"} {
			if v, ok := obj[k].(string); ok && v != "" {
				return v
			}
		}
	}
	return ""
}

func randomToken() string { b := make([]byte, 18); _, _ = rand.Read(b); return hex.EncodeToString(b) }

func (m *Manager) newTicket(url, name string) string {
	tok := "lxt-" + randomToken()
	now := time.Now()
	m.mu.Lock()
	m.tickets[tok] = streamTicket{URL: url, Name: name, Create: now}
	m.pruneTicketsLocked(now)
	m.mu.Unlock()
	return tok
}

func (m *Manager) GetTicket(token string) (string, string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tickets[token]
	if !ok {
		return "", "", false
	}
	if time.Since(t.Create) > ticketTTL {
		delete(m.tickets, token)
		return "", "", false
	}
	return t.URL, t.Name, true
}

// StatusCounts is a convenience for health/status UI.
func (m *Manager) StatusCounts() (int, int) {
	st := m.Snapshot()
	n := 0
	for _, s := range st.Scripts {
		if s.Enabled {
			n++
		}
	}
	return len(st.Scripts), n
}
