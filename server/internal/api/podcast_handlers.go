package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"openmusic/server/internal/podcast"
)

// registerPodcastRoutes mounts all Podcast REST API endpoints on mux.
func (s *Server) registerPodcastRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/podcasts/search", s.protect(s.handlePodcastSearch))
	mux.HandleFunc("/api/podcasts/refresh", s.requireAdmin(s.handlePodcastRefreshAll))
	mux.HandleFunc("/api/podcasts/opml/import", s.requireAdmin(s.handlePodcastOPMLImport))
	mux.HandleFunc("/api/podcasts/opml/export", s.protect(s.handlePodcastOPMLExport))
	mux.HandleFunc("/api/podcasts/episodes/latest", s.protect(s.handlePodcastLatestEpisodes))
	mux.HandleFunc("/api/podcasts/episodes/", s.protect(s.handlePodcastEpisodeByID))
	mux.HandleFunc("/api/podcasts", s.protect(s.handlePodcastsRoot))
	mux.HandleFunc("/api/podcasts/", s.protect(s.handlePodcastByID))
}

func (s *Server) ensurePodcastsReady(w http.ResponseWriter) bool {
	if s == nil || s.Podcasts == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "podcast subsystem not initialized"})
		return false
	}
	return true
}

func writePodcastErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, podcast.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	case errors.Is(err, podcast.ErrUnsafeURL), errors.Is(err, podcast.ErrInvalidFeed):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
}

func (s *Server) handlePodcastSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensurePodcastsReady(w) {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, http.StatusOK, map[string]any{"results": []podcast.DirectoryResult{}})
		return
	}
	results, err := s.Podcasts.SearchDirectory(r.Context(), q)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (s *Server) handlePodcastsRoot(w http.ResponseWriter, r *http.Request) {
	if !s.ensurePodcastsReady(w) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		podcasts, err := s.Podcasts.ListPodcasts()
		if err != nil {
			writePodcastErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"podcasts": podcasts})
	case http.MethodPost:
		if !s.ensureAdmin(w, r) {
			return
		}
		var body struct {
			FeedURL string `json:"feedUrl"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
			return
		}
		feedURL := strings.TrimSpace(body.FeedURL)
		if feedURL == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "feedUrl is required"})
			return
		}
		pod, eps, err := s.Podcasts.Subscribe(r.Context(), feedURL)
		if err != nil {
			writePodcastErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"podcast":  pod,
			"episodes": eps,
		})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handlePodcastRefreshAll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensurePodcastsReady(w) {
		return
	}
	summary := s.Podcasts.RefreshAll(r.Context())
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) handlePodcastOPMLImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensurePodcastsReady(w) {
		return
	}
	var body struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	if strings.TrimSpace(body.Content) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "content is required"})
		return
	}
	res, err := s.Podcasts.ImportOPML(r.Context(), body.Content)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total":      res.Total,
		"imported":   res.Subscribed,
		"subscribed": res.Subscribed,
		"existing":   res.Existing,
		"failed":     res.Failed,
		"errors":     res.Errors,
	})
}

func (s *Server) handlePodcastOPMLExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensurePodcastsReady(w) {
		return
	}
	xmlOut, err := s.Podcasts.ExportOPML()
	if err != nil {
		writePodcastErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/x-opml+xml; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="auralis-podcasts.opml"`)
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, xmlOut)
}

func (s *Server) handlePodcastLatestEpisodes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensurePodcastsReady(w) {
		return
	}
	filter := strings.TrimSpace(r.URL.Query().Get("filter"))
	limit := 60
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	eps, err := s.Podcasts.ListLatestEpisodes(filter, limit)
	if err != nil {
		writePodcastErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"episodes": eps})
}

func (s *Server) handlePodcastByID(w http.ResponseWriter, r *http.Request) {
	if !s.ensurePodcastsReady(w) {
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/podcasts/"), "/")
	if rest == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing podcast id"})
		return
	}
	parts := strings.Split(rest, "/")
	id, err := url.PathUnescape(parts[0])
	if err != nil || strings.TrimSpace(id) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid podcast id"})
		return
	}

	if len(parts) == 2 && parts[1] == "refresh" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !s.ensureAdmin(w, r) {
			return
		}
		pod, newEps, notMod, rerr := s.Podcasts.RefreshPodcast(r.Context(), id)
		if rerr != nil {
			writePodcastErr(w, rerr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"podcast":     pod,
			"newEpisodes": newEps,
			"notModified": notMod,
		})
		return
	}

	if len(parts) != 1 {
		http.NotFound(w, r)
		return
	}

	switch r.Method {
	case http.MethodGet:
		pod, eps, gerr := s.Podcasts.GetPodcast(id)
		if gerr != nil {
			writePodcastErr(w, gerr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"podcast":  pod,
			"episodes": eps,
		})
	case http.MethodPatch:
		if !s.ensureAdmin(w, r) {
			return
		}
		var body struct {
			AutoDownloadCount int `json:"autoDownloadCount"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
			return
		}
		pod, uerr := s.Podcasts.UpdatePodcast(r.Context(), id, body.AutoDownloadCount)
		if uerr != nil {
			writePodcastErr(w, uerr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"podcast": pod})
	case http.MethodDelete:
		if !s.ensureAdmin(w, r) {
			return
		}
		if derr := s.Podcasts.DeletePodcast(id); derr != nil {
			writePodcastErr(w, derr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handlePodcastEpisodeByID(w http.ResponseWriter, r *http.Request) {
	if !s.ensurePodcastsReady(w) {
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/podcasts/episodes/"), "/")
	if rest == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing episode id"})
		return
	}
	parts := strings.Split(rest, "/")
	id, err := url.PathUnescape(parts[0])
	if err != nil || strings.TrimSpace(id) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid episode id"})
		return
	}

	if len(parts) == 1 {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		ep, gerr := s.Podcasts.GetEpisode(id)
		if gerr != nil {
			writePodcastErr(w, gerr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"episode": ep})
		return
	}

	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}

	switch parts[1] {
	case "progress":
		if r.Method != http.MethodPut {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			PositionSec float64 `json:"positionSec"`
			Duration    float64 `json:"duration"`
			Completed   *bool   `json:"completed"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
			return
		}
		ep, uerr := s.Podcasts.UpdateProgress(id, body.PositionSec, body.Duration, body.Completed)
		if uerr != nil {
			writePodcastErr(w, uerr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"episode": ep})

	case "stream":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		s.handlePodcastEpisodeStream(w, r, id)

	case "download":
		if !s.ensureAdmin(w, r) {
			return
		}
		switch r.Method {
		case http.MethodPost:
			ep, derr := s.Podcasts.DownloadEpisode(r.Context(), id)
			if derr != nil {
				writePodcastErr(w, derr)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"episode": ep})
		case http.MethodDelete:
			ep, derr := s.Podcasts.DeleteEpisodeDownload(id)
			if derr != nil {
				writePodcastErr(w, derr)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"episode": ep})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}

	case "transcript":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		cues, terr := s.Podcasts.GetTranscript(r.Context(), id)
		if terr != nil {
			writePodcastErr(w, terr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"cues": cues})

	default:
		http.NotFound(w, r)
	}
}

func (s *Server) handlePodcastEpisodeStream(w http.ResponseWriter, r *http.Request, episodeID string) {
	ep, err := s.Podcasts.GetEpisode(episodeID)
	if err != nil {
		writePodcastErr(w, err)
		return
	}

	// Serve local archive directly with full HTTP Range support via http.ServeFile.
	if ep.Downloaded && ep.LocalPath != "" {
		if st, serr := os.Stat(ep.LocalPath); serr == nil && !st.IsDir() {
			http.ServeFile(w, r, ep.LocalPath)
			return
		}
	}

	if strings.TrimSpace(ep.AudioURL) == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "episode audio URL is empty"})
		return
	}
	if _, err := podcast.ValidateExternalURL(r.Context(), ep.AudioURL, s.Podcasts.AllowPrivateURLs); err != nil {
		writePodcastErr(w, err)
		return
	}

	method := http.MethodGet
	if r.Method == http.MethodHead {
		method = http.MethodHead
	}
	upReq, err := http.NewRequestWithContext(r.Context(), method, ep.AudioURL, nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	upReq.Header.Set("User-Agent", "AuralisPodcast/1.0")
	if rng := r.Header.Get("Range"); rng != "" {
		upReq.Header.Set("Range", rng)
	}
	if ifRange := r.Header.Get("If-Range"); ifRange != "" {
		upReq.Header.Set("If-Range", ifRange)
	}

	// Use a client derived from overseasHTTPClient (via Podcasts.HTTPClient) with no whole-request timeout
	// so long audio streams are not cut off mid-playback.
	baseClient := s.Podcasts.HTTPClient(30 * time.Second)
	streamClient := &http.Client{
		Transport: baseClient.Transport,
		Timeout:   0,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 8 {
				return errors.New("too many redirects")
			}
			_, verr := podcast.ValidateExternalURL(req.Context(), req.URL.String(), s.Podcasts.AllowPrivateURLs)
			return verr
		},
	}

	resp, err := streamClient.Do(upReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	defer resp.Body.Close()

	for _, hdr := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if v := resp.Header.Get(hdr); v != "" {
			w.Header().Set(hdr, v)
		}
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "audio/mpeg")
	}
	w.WriteHeader(resp.StatusCode)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, resp.Body)
	}
}
