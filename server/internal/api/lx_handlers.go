package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// handleLX is the REST surface for the optional LX custom-source host.
// All routes are under /api/lx/* and only active while the user enables LX in settings.
func (s *Server) handleLX(w http.ResponseWriter, r *http.Request) {
	if s.LX == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "LX source manager unavailable"})
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/lx/")
	switch path {
	case "status":
		if r.Method != http.MethodGet {
			methodNotAllowed(w)
			return
		}
		st := s.LX.Snapshot()
		writeJSON(w, http.StatusOK, map[string]any{"enabled": st.Enabled, "scripts": st.Scripts, "nodeAvailable": nodeAvailable()})
	case "toggle":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		if err := s.LX.SetEnabled(body.Enabled); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"enabled": body.Enabled})
	case "sources":
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, s.LX.Snapshot())
			return
		}
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		var body struct {
			URL    string `json:"url"`
			Script string `json:"script"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		var sc any
		var err error
		if strings.TrimSpace(body.Script) != "" {
			sc, err = s.LX.ImportCode(r.Context(), body.Script, "")
		} else {
			sc, err = s.LX.ImportURL(r.Context(), body.URL)
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"script": sc})
	case "search":
		if r.Method != http.MethodGet {
			methodNotAllowed(w)
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		res := s.LX.Search(r.Context(), r.URL.Query().Get("q"), r.URL.Query().Get("source"), page, limit)
		resp := map[string]any{"results": res.Results, "total": res.Total}
		if len(res.Errors) > 0 {
			resp["errors"] = res.Errors
		}
		writeJSON(w, http.StatusOK, resp)
	case "resolve":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		var body struct {
			Token   string `json:"token"`
			Quality string `json:"quality"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		res, err := s.LX.ResolveToken(r.Context(), body.Token, body.Quality)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, res)
	case "stream":
		s.handleLXStream(w, r)
	default:
		// /api/lx/sources/{id}[/{action}]
		if strings.HasPrefix(path, "sources/") {
			s.handleLXSourceByID(w, r, strings.TrimPrefix(path, "sources/"))
			return
		}
		http.NotFound(w, r)
	}
}

func (s *Server) handleLXSourceByID(w http.ResponseWriter, r *http.Request, rest string) {
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	id := parts[0]
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}
	if id == "" {
		http.NotFound(w, r)
		return
	}
	switch action {
	case "reload":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		sc, err := s.LX.ReloadScript(r.Context(), id)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"script": sc})
	case "toggle":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		if err := s.LX.SetScriptEnabled(id, body.Enabled); err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "enabled": body.Enabled})
	default:
		if r.Method != http.MethodDelete {
			methodNotAllowed(w)
			return
		}
		if err := s.LX.DeleteScript(id); err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) handleLXStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		methodNotAllowed(w)
		return
	}
	rawURL, name, ok := s.LX.GetTicket(r.URL.Query().Get("token"))
	if !ok {
		http.Error(w, "LX stream token not found or expired", http.StatusNotFound)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, rawURL, nil)
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	if rng := r.Header.Get("Range"); rng != "" {
		req.Header.Set("Range", rng)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Auralis LX playback proxy)")
	resp, err := lxStreamHTTPClient.Do(req)
	if err != nil {
		http.Error(w, "LX upstream: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	if resp.Header.Get("Accept-Ranges") == "" {
		w.Header().Set("Accept-Ranges", "bytes")
	}
	if r.URL.Query().Get("download") == "1" {
		fn := strings.TrimSpace(name)
		if fn == "" {
			fn = "auralis-lx-download"
		}
		if !hasAudioExt(fn) {
			fn += extFromContentType(resp.Header.Get("Content-Type"))
		}
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(fn))
	}
	w.WriteHeader(resp.StatusCode)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, resp.Body)
	}
}

var lxStreamHTTPClient = &http.Client{
	Transport: &http.Transport{
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       90 * time.Second,
	},
}

func hasAudioExt(name string) bool {
	lower := strings.ToLower(name)
	for _, ext := range []string{".flac", ".mp3", ".m4a", ".aac", ".ogg", ".opus", ".wav", ".alac"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

func extFromContentType(ct string) string {
	lower := strings.ToLower(ct)
	switch {
	case strings.Contains(lower, "flac"):
		return ".flac"
	case strings.Contains(lower, "ogg") || strings.Contains(lower, "opus"):
		return ".ogg"
	case strings.Contains(lower, "mp4") || strings.Contains(lower, "m4a"):
		return ".m4a"
	case strings.Contains(lower, "aac"):
		return ".aac"
	case strings.Contains(lower, "wav"):
		return ".wav"
	default:
		return ".mp3"
	}
}

func methodNotAllowed(w http.ResponseWriter) {
	writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
}

// nodeAvailable tells the settings UI whether the server can spawn the JS host.
func nodeAvailable() bool { _, err := exec.LookPath("node"); return err == nil }
