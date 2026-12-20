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
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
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

// Script is one imported LX custom-source script.
type Script struct {
	ID          string       `json:"id"`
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

// State is persisted at <DATA_DIR>/lx/sources.json.
type State struct {
	Enabled bool     `json:"enabled"`
	Scripts []Script `json:"scripts"`
}

// SearchResult is one normalized LX search hit. Token is opaque and is used
// for resolving with ResolveToken (it keeps the original musicInfo server-side).
type SearchResult struct {
	Token      string `json:"token"`
	Name       string `json:"name"`
	Singer     string `json:"singer"`
	AlbumName  string `json:"albumName"`
	Interval   string `json:"interval"`
	Source     string `json:"source"`
	SourceName string `json:"sourceName"`
	ScriptID   string `json:"scriptId"`
	ScriptName string `json:"scriptName"`
	Cover      string `json:"cover,omitempty"`
}

type SearchResponse struct {
	Results []SearchResult `json:"results"`
	Errors  []string       `json:"errors,omitempty"`
	Total   int            `json:"total"`
}

const (
	maxCachedHits = 4000
	hitTTL        = 2 * time.Hour
	ticketTTL     = 30 * time.Minute
	maxTickets    = 1000
)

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

type ResolveResult struct {
	URL       string `json:"url"`
	StreamURL string `json:"streamUrl"`
	Quality   string `json:"quality"`
	ScriptID  string `json:"scriptId"`
	Source    string `json:"source"`
}

type Manager struct {
	mu        sync.Mutex
	root      string
	statePath string
	scriptDir string
	hostPath  string
	hits      map[string]cachedHit
	tickets   map[string]streamTicket
	searchSeq int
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

// ImportCode validates/imports an LX custom source script.
func (m *Manager) ImportCode(ctx context.Context, code, sourceURL string) (*Script, error) {
	if strings.TrimSpace(code) == "" {
		return nil, errors.New("empty script")
	}
	probe, err := runHost(ctx, map[string]any{"mode": "probe", "code": code, "timeoutMs": 10000})
	if err != nil {
		return nil, err
	}
	if !probe.OK {
		return nil, fmt.Errorf("LX source init failed: %s", probe.Error)
	}
	if len(probe.Sources) == 0 {
		return nil, errors.New("LX source sent no sources in inited")
	}
	meta := parseMeta(code)
	if meta.Name == "" {
		meta.Name = "LX source"
	}
	sha := hashHex(code)
	m.mu.Lock()
	st := m.loadLocked()
	id := m.nextIDLocked(sourceURL, sha)
	sc := Script{ID: id, URL: sourceURL, Name: meta.Name, Description: meta.Description, Version: meta.Version, Author: meta.Author, Homepage: meta.Homepage, SHA256: sha, Size: len(code), Enabled: true, ImportedAt: time.Now().Format(time.RFC3339), Sources: toSourceInfos(probe.Sources)}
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

// Search uses LX Music's built-in provider search (kw/kg/tx/wy/mg) — the same
// five providers and paging limits LX Desktop exposes — then resolves the
// chosen hit through whichever enabled LX custom source supports its platform.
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
	if sourceFilter != "" && sourceFilter != "all" {
		if !contains([]string{"kw", "kg", "tx", "wy", "mg"}, sourceFilter) {
			return out
		}
	} else {
		sourceFilter = "all"
	}
	h, herr := runHost(ctx, map[string]any{"mode": "builtin_search", "query": keyword, "source": sourceFilter, "page": page, "limit": limit})
	if herr != nil {
		out.Errors = append(out.Errors, herr.Error())
		return out
	}
	if !h.OK {
		out.Errors = append(out.Errors, shortErr(h.Error))
		return out
	}
	var srcs []struct {
		Source string           `json:"source"`
		List   []map[string]any `json:"list"`
		Total  int              `json:"total"`
		Error  string           `json:"error"`
	}
	if err := json.Unmarshal(h.Result, &srcs); err != nil {
		out.Errors = append(out.Errors, err.Error())
		return out
	}
	for _, sr := range srcs {
		if sr.Error != "" {
			out.Errors = append(out.Errors, builtinSourceName(sr.Source)+": "+shortErr(sr.Error))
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
			out.Results = append(out.Results, SearchResult{Token: tok, Name: name, Singer: singer, AlbumName: album, Interval: interval, Source: sr.Source, SourceName: builtinSourceName(sr.Source), ScriptID: "", ScriptName: "LX 内置搜索", Cover: cover})
		}
	}
	if sourceFilter == "all" && len(out.Results) > 1 {
		type scoredRes struct {
			res   SearchResult
			score float64
		}
		scored := make([]scoredRes, len(out.Results))
		for i, r := range out.Results {
			scored[i] = scoredRes{res: r, score: lxSimilar(keyword, r.Name+" "+r.Singer)}
		}
		sort.SliceStable(scored, func(i, j int) bool {
			return scored[i].score > scored[j].score
		})
		for i, s := range scored {
			out.Results[i] = s.res
		}
	}
	sumTotal := 0
	for _, sr := range srcs {
		sumTotal += sr.Total
	}
	if sumTotal < len(out.Results) {
		sumTotal = len(out.Results)
	}
	out.Total = sumTotal
	return out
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
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	c2, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	// host + builtin search scripts are written to a temp dir from embedded assets
	dir, err := os.MkdirTemp("", "auralis-lx-host-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "host.mjs"), hostScript, 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "builtin_search.mjs"), builtinSearchScript, 0o644); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(c2, "node", filepath.Join(dir, "host.mjs"))
	cmd.Stdin = bytes.NewReader(b)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("node LX host: %v (%s)", err, shortErr(strings.TrimSpace(stderr.String())))
	}
	for _, line := range strings.Split(stdout.String(), "\n") {
		if strings.HasPrefix(line, "__LX_RESULT__") {
			var hr hostResult
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "__LX_RESULT__")), &hr); err != nil {
				return nil, fmt.Errorf("bad LX host result: %w", err)
			}
			return &hr, nil
		}
	}
	return nil, fmt.Errorf("LX host produced no result: %s", shortErr(strings.TrimSpace(stderr.String())))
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

var lxProbeClient = &http.Client{
	Timeout: 6 * time.Second,
	Transport: &http.Transport{
		ResponseHeaderTimeout: 5 * time.Second,
		IdleConnTimeout:       30 * time.Second,
	},
}

func probeAudioURL(ctx context.Context, rawURL string) error {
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
		return fmt.Errorf("音频直链无法访问")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("上游音频拒绝访问或已失效（HTTP %d）", resp.StatusCode)
	}
	finalURL := ""
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = strings.ToLower(resp.Request.URL.String())
	}
	if strings.Contains(finalURL, "music.163.com/404") || strings.HasSuffix(finalURL, "/404") {
		return errors.New("上游返回 404 无效外链（可能是 VIP 或无版权）")
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "text/") || strings.Contains(ct, "html") || strings.Contains(ct, "json") || strings.Contains(ct, "xml") {
		return errors.New("上游返回了网页/错误数据而非音频流")
	}
	buf, _ := io.ReadAll(io.LimitReader(resp.Body, 64))
	head := strings.ToLower(strings.TrimSpace(string(buf)))
	if strings.HasPrefix(head, "<!doctype") || strings.HasPrefix(head, "<html") || strings.HasPrefix(head, "{\"code\"") || strings.HasPrefix(head, "{\"msg\"") {
		return errors.New("上游返回了无效内容而非音频流")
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
	msg := cleanLXErrText(lastErr)
	lower := strings.ToLower(msg)
	switch {
	case msg == "" || msg == "empty URL":
		return fmt.Sprintf("「%s」音源未返回可播放地址，可能是该源暂不支持此歌曲或需要 VIP", sourceName)
	case strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline exceeded") || strings.Contains(lower, "aborted"):
		return fmt.Sprintf("「%s」音源响应超时，请稍后重试或换其他平台版本", sourceName)
	case strings.Contains(msg, "所有音源均失败"):
		return fmt.Sprintf("所选 LX 源暂时无法解析「%s」该曲目（接口失效或无版权），请尝试其他平台或更换音源", sourceName)
	case strings.Contains(msg, "404") || strings.Contains(msg, "非音频") || strings.Contains(msg, "无效"):
		return msg
	default:
		return fmt.Sprintf("LX 源解析失败（%s）：%s", sourceName, msg)
	}
}

func (m *Manager) ResolveToken(ctx context.Context, token, quality string) (*ResolveResult, error) {
	m.mu.Lock()
	hit, ok := m.hits[token]
	if ok && !hit.CreatedAt.IsZero() && time.Since(hit.CreatedAt) > hitTTL {
		delete(m.hits, token)
		ok = false
	}
	m.mu.Unlock()
	if !ok {
		return nil, errors.New("搜索结果已过期，请重新搜索后再试")
	}
	st := m.Snapshot()
	if !st.Enabled {
		return nil, errors.New("LX 在线音源已关闭，请先在「媒体库与设置」中开启")
	}
	srcName := builtinSourceName(hit.Source)
	candidates := m.candidateScripts(st, hit.Source)
	if len(candidates) == 0 {
		return nil, fmt.Errorf("当前没有启用的 LX 源支持「%s」，请先在「媒体库与设置」中启用或导入对应音源", srcName)
	}
	baseQualities := orderedQualities(hit.Qualitys, quality)
	if len(baseQualities) == 0 {
		baseQualities = []string{"128k"}
	}
	rctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	var lastErr string
	for _, sc := range candidates {
		code, err := m.readCode(sc.ID)
		if err != nil {
			lastErr = err.Error()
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
		for _, q := range qualities {
			if rctx.Err() != nil {
				return nil, errors.New(friendlyResolveError(srcName, "timeout"))
			}
			h, herr := runHost(rctx, map[string]any{"mode": "request", "code": code, "source": hit.Source, "action": "musicUrl", "info": map[string]any{"type": q, "musicInfo": hit.MusicInfo}, "timeoutMs": 10000})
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
				lastErr = "无效的音频链接协议"
				continue
			}
			if err := probeAudioURL(rctx, u); err != nil {
				lastErr = err.Error()
				continue
			}
			tok := m.newTicket(u, sanitizeFilename(fmt.Sprintf("%s - %s [%s]", str(hit.MusicInfo["singer"]), str(hit.MusicInfo["name"]), q))+lxQualityExt(q))
			return &ResolveResult{URL: u, StreamURL: "/api/lx/stream?token=" + tok, Quality: q, ScriptID: sc.ID, Source: hit.Source}, nil
		}
	}
	return nil, errors.New(friendlyResolveError(srcName, lastErr))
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
