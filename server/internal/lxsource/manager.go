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

type cachedHit struct {
	ScriptID  string
	Source    string
	MusicInfo map[string]any
	Qualitys  []string
	DefaultQ  string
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
	st := m.loadLocked()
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
func (m *Manager) Search(ctx context.Context, keyword, sourceFilter string, page, limit int) SearchResponse {
	keyword = strings.TrimSpace(keyword)
	out := SearchResponse{Results: []SearchResult{}}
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
		limit = 20
	}
	for _, sc := range st.Scripts {
		if !sc.Enabled {
			continue
		}
		code, err := m.readCode(sc.ID)
		if err != nil {
			out.Errors = append(out.Errors, sc.Name+": script file missing")
			continue
		}
		for _, si := range sc.Sources {
			if sourceFilter != "" && si.Key != sourceFilter {
				continue
			}
			if !contains(si.Actions, "search") {
				continue
			}
			info := map[string]any{"keyword": keyword, "page": page, "limit": limit}
			h, herr := runHost(ctx, map[string]any{"mode": "request", "code": code, "source": si.Key, "action": "search", "info": info, "timeoutMs": 20000})
			if herr != nil {
				out.Errors = append(out.Errors, sc.Name+" "+si.Key+": "+herr.Error())
				continue
			}
			if !h.OK {
				out.Errors = append(out.Errors, sc.Name+" "+si.Key+": "+shortErr(h.Error))
				continue
			}
			var arr []map[string]any
			if err := json.Unmarshal(h.Result, &arr); err != nil {
				// Some sources may return {list:[...]} or {songs:[...]}
				var wrap map[string]json.RawMessage
				if json.Unmarshal(h.Result, &wrap) == nil {
					for _, v := range wrap {
						if json.Unmarshal(v, &arr) == nil && len(arr) > 0 {
							break
						}
					}
				}
			}
			for _, it := range arr {
				name := str(it["name"])
				singer := str(it["singer"])
				album := str(it["albumName"])
				interval := str(it["interval"])
				cover := ""
				if meta, ok := it["meta"].(map[string]any); ok {
					cover = str(meta["picture"])
				}
				mi := map[string]any{}
				for k, v := range it {
					mi[k] = v
				}
				m.searchSeq++
				tok := "lxs-" + fmt.Sprintf("%d-%s", m.searchSeq, hashHex(fmt.Sprintf("%s|%s|%s|%s|%s", sc.ID, si.Key, name, singer, fmt.Sprint(it["id"])))[:12])
				m.mu.Lock()
				m.hits[tok] = cachedHit{ScriptID: sc.ID, Source: si.Key, MusicInfo: mi, Qualitys: si.Qualitys, DefaultQ: si.DefaultQuality}
				m.mu.Unlock()
				out.Results = append(out.Results, SearchResult{Token: tok, Name: name, Singer: singer, AlbumName: album, Interval: interval, Source: si.Key, SourceName: si.Name, ScriptID: sc.ID, ScriptName: sc.Name, Cover: cover})
			}
		}
	}
	out.Total = len(out.Results)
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
	c2, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// host script is written to a temp path from the embedded asset to keep the package self-contained
	tmp, err := os.CreateTemp("", "auralis-lx-host-*.mjs")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(hostScript); err != nil {
		tmp.Close()
		return nil, err
	}
	tmp.Close()
	cmd := exec.CommandContext(c2, "node", tmp.Name())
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
func (m *Manager) ResolveToken(ctx context.Context, token, quality string) (*ResolveResult, error) {
	m.mu.Lock()
	hit, ok := m.hits[token]
	m.mu.Unlock()
	if !ok {
		return nil, errors.New("LX search result expired; search again")
	}
	st := m.Snapshot()
	sc, ok := m.entryFor(st, hit.ScriptID)
	if !ok {
		return nil, errors.New("LX script no longer installed")
	}
	if !sc.Enabled || !st.Enabled {
		return nil, errors.New("LX source disabled")
	}
	code, err := m.readCode(sc.ID)
	if err != nil {
		return nil, err
	}
	qualities := orderedQualities(hit.Qualitys, quality)
	if len(qualities) == 0 {
		qualities = []string{"128k"}
	}
	var lastErr string
	for _, q := range qualities {
		h, herr := runHost(ctx, map[string]any{"mode": "request", "code": code, "source": hit.Source, "action": "musicUrl", "info": map[string]any{"type": q, "musicInfo": hit.MusicInfo}, "timeoutMs": 25000})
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
			lastErr = "non-http URL"
			continue
		}
		tok := m.newTicket(u, fmt.Sprintf("%s - %s [%s]", str(hit.MusicInfo["singer"]), str(hit.MusicInfo["name"]), q))
		return &ResolveResult{URL: u, StreamURL: "/api/lx/stream?token=" + tok, Quality: q, ScriptID: sc.ID, Source: hit.Source}, nil
	}
	return nil, fmt.Errorf("all qualities failed: %s", lastErr)
}

func orderedQualities(allowed []string, requested string) []string {
	if len(allowed) == 0 {
		return []string{"128k"}
	}
	q := normalizeQuality(requested, allowed)
	out := []string{}
	if q != "" {
		out = append(out, q)
	}
	rest := append([]string{}, allowed...)
	sort.SliceStable(rest, func(i, j int) bool { return qualityRank(rest[i]) < qualityRank(rest[j]) })
	for _, r := range rest {
		if r != q {
			out = append(out, r)
		}
	}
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
	m.mu.Lock()
	m.tickets[tok] = streamTicket{URL: url, Name: name, Create: time.Now()}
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
	if time.Since(t.Create) > 30*time.Minute {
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
