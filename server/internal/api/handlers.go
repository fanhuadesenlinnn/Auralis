package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math/rand"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"openmusic/server/internal/auth"
	"openmusic/server/internal/config"
	"openmusic/server/internal/connect"
	"openmusic/server/internal/lxsource"
	"openmusic/server/internal/lyrics"
	"openmusic/server/internal/model"
	"openmusic/server/internal/scanner"
	"openmusic/server/internal/store"
	"openmusic/server/internal/transcode"
	"openmusic/server/internal/webdav"
)

type ctxKey string

const ctxUserKey ctxKey = "openmusic_user"

// Server exposes REST API endpoints, WebSocket Connect, and static Web UI.
type Server struct {
	Cfg        config.Config
	Store      store.Store
	WebDAV     *webdav.Client
	Scraper    lyrics.Scraper
	Hub        *connect.Hub
	LX         *lxsource.Manager
	Sessions   *auth.SessionManager
	scanMu     sync.Mutex
	scanning   bool
	loginMu    sync.Mutex
	loginFails map[string][]time.Time
}

// NewServer creates an API server instance.
func NewServer(cfg config.Config, st store.Store, dav *webdav.Client) *Server {
	var scr lyrics.Scraper
	if cfg.LyricsScraperEnabled {
		scr = lyrics.NewLrcLibScraper(cfg.LyricsScraperURL)
	}
	hub := connect.NewHub()
	hub.AllowedOrigins = cfg.AllowedOrigins
	ttl := time.Duration(cfg.SessionTTLHours) * time.Hour
	if ttl <= 0 {
		ttl = 30 * 24 * time.Hour
	}
	return &Server{
		Cfg:        cfg,
		Store:      st,
		WebDAV:     dav,
		Scraper:    scr,
		Hub:        hub,
		LX:         lxsource.NewManager(cfg.DataDir),
		Sessions:   auth.NewSessionManager(cfg.DataDir, cfg.AuthSecret, ttl),
		loginFails: make(map[string][]time.Time),
	}
}

// LookupUser resolves a user from Store first, falling back to configured ADMIN_USER/ADMIN_PASSWORD.
func (s *Server) LookupUser(username string) (model.User, bool) {
	if u, err := s.Store.GetUser(username); err == nil {
		return u, true
	}
	if s.Cfg.AdminUser != "" && strings.EqualFold(username, s.Cfg.AdminUser) {
		return model.User{
			Username: s.Cfg.AdminUser,
			Password: s.Cfg.AdminPassword,
			Role:     model.RoleAdmin,
		}, true
	}
	return model.User{}, false
}

func (s *Server) currentUsername(r *http.Request) string {
	if u, ok := r.Context().Value(ctxUserKey).(model.User); ok && u.Username != "" {
		return u.Username
	}
	if s.Cfg.AdminUser != "" {
		return s.Cfg.AdminUser
	}
	return "admin"
}

func (s *Server) authenticateRequest(r *http.Request) (model.User, bool) {
	if s.Sessions != nil {
		if u, ok := s.Sessions.AuthenticateRequest(r, s.LookupUser); ok {
			return u, true
		}
	}
	return auth.AuthenticateBasicAuth(r, s.LookupUser)
}

func (s *Server) protect(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.Cfg.APIAuthEnabled {
			next(w, r)
			return
		}
		u, ok := s.authenticateRequest(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
			return
		}
		ctx := context.WithValue(r.Context(), ctxUserKey, u)
		next(w, r.WithContext(ctx))
	}
}

func (s *Server) ensureAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !s.Cfg.APIAuthEnabled {
		return true
	}
	u, ok := r.Context().Value(ctxUserKey).(model.User)
	if !ok || u.Role != model.RoleAdmin {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin role required"})
		return false
	}
	return true
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return s.protect(func(w http.ResponseWriter, r *http.Request) {
		if !s.ensureAdmin(w, r) {
			return
		}
		next(w, r)
	})
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.Cfg.APIAuthEnabled {
		writeJSON(w, http.StatusOK, map[string]any{
			"authEnabled":   false,
			"authenticated": true,
			"user": map[string]any{
				"username": s.Cfg.AdminUser,
				"role":     model.RoleAdmin,
			},
		})
		return
	}
	if u, ok := s.authenticateRequest(r); ok {
		writeJSON(w, http.StatusOK, map[string]any{
			"authEnabled":   true,
			"authenticated": true,
			"user": map[string]any{
				"username": u.Username,
				"role":     u.Role,
			},
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authEnabled":   true,
		"authenticated": false,
		"user":          nil,
	})
}

const (
	loginMaxFails   = 10
	loginFailWindow = 5 * time.Minute
)

func clientIP(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		if idx := strings.IndexByte(xff, ','); idx >= 0 {
			xff = xff[:idx]
		}
		if ip := strings.TrimSpace(xff); ip != "" {
			return ip
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		return xri
	}
	if host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr)); err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func (s *Server) isLoginRateLimited(ip string, now time.Time) bool {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if s.loginFails == nil {
		return false
	}
	cutoff := now.Add(-loginFailWindow)
	raw := s.loginFails[ip]
	kept := raw[:0]
	for _, ts := range raw {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) == 0 {
		delete(s.loginFails, ip)
		return false
	}
	s.loginFails[ip] = kept
	return len(kept) >= loginMaxFails
}

func (s *Server) recordLoginFail(ip string, now time.Time) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if s.loginFails == nil {
		s.loginFails = make(map[string][]time.Time)
	}
	cutoff := now.Add(-loginFailWindow)
	if len(s.loginFails) > 4096 {
		for k, list := range s.loginFails {
			valid := list[:0]
			for _, ts := range list {
				if ts.After(cutoff) {
					valid = append(valid, ts)
				}
			}
			if len(valid) == 0 {
				delete(s.loginFails, k)
			} else {
				s.loginFails[k] = valid
			}
		}
	}
	raw := s.loginFails[ip]
	kept := raw[:0]
	for _, ts := range raw {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	s.loginFails[ip] = append(kept, now)
}

func (s *Server) clearLoginFail(ip string) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	delete(s.loginFails, ip)
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ip := clientIP(r)
	now := time.Now()
	if s.isLoginRateLimited(ip, now) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "登录尝试过于频繁，请 5 分钟后再试"})
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	username := strings.TrimSpace(body.Username)
	u, found := s.LookupUser(username)
	if !found || subtle.ConstantTimeCompare([]byte(body.Password), []byte(u.Password)) != 1 {
		s.recordLoginFail(ip, now)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "用户名或密码错误"})
		return
	}
	s.clearLoginFail(ip)
	token, exp := s.Sessions.Sign(u.Username, u.Role, u.Password)
	s.Sessions.SetCookie(w, r, token, exp)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"user": map[string]any{
			"username": u.Username,
			"role":     u.Role,
		},
	})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.Sessions != nil {
		s.Sessions.ClearCookie(w, r)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// RegisterRoutes mounts REST API and WebSocket Connect endpoints on mux.
func (s *Server) RegisterRoutes(mux *http.ServeMux) {
	// Keep /api/health and /api/auth/* unauthenticated for health probes and Web login flow.
	mux.HandleFunc("/api/health", s.handleHealth)
	mux.HandleFunc("/api/auth/me", s.handleAuthMe)
	mux.HandleFunc("/api/auth/login", s.handleAuthLogin)
	mux.HandleFunc("/api/auth/logout", s.handleAuthLogout)
	mux.HandleFunc("/api/library/scan", s.requireAdmin(s.handleScan))
	mux.HandleFunc("/api/search", s.protect(s.handleSearch))
	mux.HandleFunc("/api/tracks", s.protect(s.handleTracks))
	mux.HandleFunc("/api/tracks/", s.protect(s.handleTrackByID))
	mux.HandleFunc("/api/starred", s.protect(s.handleStarred))
	mux.HandleFunc("/api/smart-playlists", s.protect(s.handleSmartPlaylists))
	mux.HandleFunc("/api/albums", s.protect(s.handleAlbums))
	mux.HandleFunc("/api/albums/", s.protect(s.handleAlbumByID))
	mux.HandleFunc("/api/artists", s.protect(s.handleArtists))
	mux.HandleFunc("/api/artists/", s.protect(s.handleArtistByID))
	mux.HandleFunc("/api/playlists", s.protect(s.handlePlaylists))
	mux.HandleFunc("/api/playlists/", s.protect(s.handlePlaylistByID))
	mux.HandleFunc("/api/sources", s.protect(s.handleSources))
	mux.HandleFunc("/api/sources/", s.protect(s.handleSourceByID))
	mux.HandleFunc("/api/download-targets", s.protect(s.handleDownloadTargets))
	mux.HandleFunc("/api/users", s.requireAdmin(s.handleUsers))
	mux.HandleFunc("/api/users/", s.requireAdmin(s.handleUserByName))
	mux.HandleFunc("/api/stream/", s.protect(s.handleStream))
	mux.HandleFunc("/api/lyrics/", s.protect(s.handleLyrics))
	mux.HandleFunc("/api/cover/", s.protect(s.handleCover))
	mux.HandleFunc("/api/subsonic/info", s.protect(s.handleSubsonicInfo))
	mux.HandleFunc("/api/connect/devices", s.protect(s.handleConnectDevices))
	mux.HandleFunc("/api/ws/connect", s.protect(s.Hub.ServeWS))
	mux.HandleFunc("/api/lx/", s.protect(s.handleLX))
}

// RegisterStatic mounts static Web UI serving with SPA fallback on "/".
func (s *Server) RegisterStatic(mux *http.ServeMux) {
	webDir := s.Cfg.WebDir
	absWebDir, err := filepath.Abs(webDir)
	if err != nil {
		absWebDir = filepath.Clean(webDir)
	}
	fileServer := http.FileServer(http.Dir(webDir))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/rest/") {
			http.NotFound(w, r)
			return
		}
		clean := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
		target := filepath.Join(absWebDir, clean)
		withinRoot := target == absWebDir || strings.HasPrefix(target, absWebDir+string(os.PathSeparator))
		if withinRoot {
			if info, err := os.Stat(target); err == nil && !info.IsDir() {
				switch strings.ToLower(filepath.Ext(target)) {
				case ".html", ".css", ".js", ".mjs", ".json":
					w.Header().Set("Cache-Control", "no-cache, must-revalidate")
				}
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		indexPath := filepath.Join(absWebDir, "index.html")
		if _, err := os.Stat(indexPath); err != nil {
			writeJSON(w, http.StatusOK, map[string]string{
				"service": "auralis",
				"version": s.Cfg.Version,
				"message": "Web UI directory not found; REST API and OpenSubsonic /rest/ are active.",
			})
			return
		}
		w.Header().Set("Cache-Control", "no-cache, must-revalidate")
		http.ServeFile(w, r, indexPath)
	})
}

// ScanAll scans all enabled local and WebDAV sources.
func (s *Server) ScanAll(ctx context.Context) (model.ScanResult, error) {
	s.scanMu.Lock()
	if s.scanning {
		s.scanMu.Unlock()
		return model.ScanResult{}, errors.New("a library scan is already running")
	}
	s.scanning = true
	s.scanMu.Unlock()
	defer func() {
		s.scanMu.Lock()
		s.scanning = false
		s.scanMu.Unlock()
	}()

	start := time.Now()
	sources := s.Store.ListSources()
	var errs []string
	for _, src := range sources {
		if !src.Enabled {
			continue
		}
		switch src.Type {
		case model.SourceLocal:
			tracks, err := scanner.ScanLocalDirWithOptions(src.ID, src.Path, scanner.ScanOptions{
				AlbumMode:       src.AlbumMode,
				FilenamePattern: src.FilenamePattern,
			})
			if err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", src.Name, err))
				continue
			}
			if err := s.Store.ReplaceSourceTracks(src.ID, tracks); err != nil {
				errs = append(errs, fmt.Sprintf("%s: save failed: %v", src.Name, err))
			}
		case model.SourceWebDAV:
			tracks, err := s.WebDAV.Scan(ctx, src)
			if err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", src.Name, err))
				continue
			}
			if err := s.Store.ReplaceSourceTracks(src.ID, tracks); err != nil {
				errs = append(errs, fmt.Sprintf("%s: save failed: %v", src.Name, err))
			}
		}
	}

	trCount, alCount, arCount, srcCount := s.Store.Counts()
	return model.ScanResult{
		StartedAt:  start,
		DurationMs: time.Since(start).Milliseconds(),
		Tracks:     trCount,
		Albums:     alCount,
		Artists:    arCount,
		Sources:    srcCount,
		Errors:     errs,
	}, nil
}

// StreamTrack serves a track stream with HTTP Range passthrough by default,
// or FFmpeg real-time transcoding when format/maxBitRate query params are supplied.
func (s *Server) StreamTrack(w http.ResponseWriter, r *http.Request, id string) {
	tr, err := s.Store.GetTrack(id)
	if err != nil {
		http.Error(w, "track not found", http.StatusNotFound)
		return
	}

	// Check optional FFmpeg transcode parameters (used by both /api/stream/{id} and /rest/stream.view)
	formatParam := r.FormValue("format")
	bitRateParam := r.FormValue("maxBitRate")
	spec, needTranscode, specErr := transcode.ParseSpec(formatParam, bitRateParam)
	if specErr != nil {
		http.Error(w, specErr.Error(), http.StatusBadRequest)
		return
	}

	if dl := r.FormValue("download"); dl == "1" || strings.EqualFold(dl, "true") {
		fn := buildDownloadFilename(tr, spec, needTranscode)
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(fn))
	}

	if needTranscode && r.Method == http.MethodGet {
		if tr.SourceType == model.SourceWebDAV {
			src, err := s.Store.GetSource(tr.SourceID)
			if err != nil {
				http.Error(w, "source not found", http.StatusNotFound)
				return
			}
			rc, err := s.WebDAV.OpenStream(r.Context(), tr.Location, src)
			if err != nil {
				http.Error(w, fmt.Sprintf("webdav open error: %v", err), http.StatusBadGateway)
				return
			}
			defer rc.Close()
			if err := transcode.StreamReader(r.Context(), w, s.Cfg.FFmpegPath, rc, spec); err != nil {
				http.Error(w, fmt.Sprintf("transcode error: %v", err), http.StatusInternalServerError)
			}
			return
		}
		if off, isID3MP4 := scanner.ID3MP4Offset(tr.Location); isID3MP4 {
			// ID3v2-prefixed MP4: feed the MP4 portion (after the tag) to FFmpeg.
			f, err := os.Open(tr.Location)
			if err != nil {
				http.Error(w, "audio file unavailable", http.StatusNotFound)
				return
			}
			defer f.Close()
			st, err := f.Stat()
			if err != nil {
				http.Error(w, "audio file unavailable", http.StatusInternalServerError)
				return
			}
			sr := io.NewSectionReader(f, off, st.Size()-off)
			if err := transcode.StreamReader(r.Context(), w, s.Cfg.FFmpegPath, sr, spec); err != nil {
				http.Error(w, fmt.Sprintf("transcode error: %v", err), http.StatusInternalServerError)
			}
			return
		}
		if err := transcode.StreamLocal(r.Context(), w, s.Cfg.FFmpegPath, tr.Location, spec); err != nil {
			http.Error(w, fmt.Sprintf("transcode error: %v", err), http.StatusInternalServerError)
		}
		return
	}

	// Default: zero-copy HTTP Range passthrough
	if tr.SourceType == model.SourceWebDAV {
		src, err := s.Store.GetSource(tr.SourceID)
		if err != nil {
			http.Error(w, "source not found", http.StatusNotFound)
			return
		}
		if err := s.WebDAV.Stream(w, r, tr.Location, src, tr.ContentType); err != nil {
			http.Error(w, fmt.Sprintf("webdav stream error: %v", err), http.StatusBadGateway)
		}
		return
	}

	f, err := os.Open(tr.Location)
	if err != nil {
		http.Error(w, "audio file unavailable", http.StatusNotFound)
		return
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil {
		http.Error(w, "audio file unavailable", http.StatusInternalServerError)
		return
	}
	if tr.ContentType != "" {
		w.Header().Set("Content-Type", tr.ContentType)
	}
	w.Header().Set("Accept-Ranges", "bytes")
	if off, isID3MP4 := scanner.ID3MP4Offset(tr.Location); isID3MP4 {
		// These .mp3 files are really ID3v2-prefixed MP4/AAC. Serve only the MP4
		// payload from the offset, with the correct MIME type, so Chromium's
		// demuxer can open it and range requests still map to the audio bytes.
		w.Header().Set("Content-Type", "audio/mp4")
		http.ServeContent(w, r, filepath.Base(tr.Location), stat.ModTime(), io.NewSectionReader(f, off, stat.Size()-off))
		return
	}
	http.ServeContent(w, r, filepath.Base(tr.Location), stat.ModTime(), f)
}

// ServeCover writes sidecar cover, embedded cover art (APIC/PICTURE/covr), or an SVG placeholder.
func (s *Server) ServeCover(w http.ResponseWriter, r *http.Request, id string) {
	if id == "" {
		s.writePlaceholderCover(w, "Auralis", "")
		return
	}

	const maxCoverCandidates = 6
	var candidates []model.Track
	seen := make(map[string]bool, maxCoverCandidates)
	appendCandidates := func(tracks []model.Track) {
		for _, c := range tracks {
			if len(candidates) >= maxCoverCandidates {
				return
			}
			if c.HasCover && !seen[c.ID] {
				seen[c.ID] = true
				candidates = append(candidates, c)
			}
		}
		for _, c := range tracks {
			if len(candidates) >= maxCoverCandidates {
				return
			}
			if !seen[c.ID] {
				seen[c.ID] = true
				candidates = append(candidates, c)
			}
		}
	}

	if strings.HasPrefix(id, "al-") {
		if _, tracks, err := s.Store.GetAlbum(id); err == nil && len(tracks) > 0 {
			appendCandidates(tracks)
		}
	} else if strings.HasPrefix(id, "ar-") {
		if _, _, tracks, err := s.Store.GetArtist(id); err == nil && len(tracks) > 0 {
			appendCandidates(tracks)
		}
	} else if got, err := s.Store.GetTrack(id); err == nil {
		seen[got.ID] = true
		candidates = append(candidates, got)
		if got.AlbumID != "" {
			if _, tracks, err := s.Store.GetAlbum(got.AlbumID); err == nil && len(tracks) > 0 {
				appendCandidates(tracks)
			}
		}
	}

	if len(candidates) == 0 {
		s.writePlaceholderCover(w, "Auralis", "")
		return
	}

	serveTrackCover := func(target model.Track) bool {
		// 1. Sidecar cover file (local or WebDAV)
		if target.CoverPath != "" {
			if target.SourceType == model.SourceWebDAV {
				if src, err := s.Store.GetSource(target.SourceID); err == nil {
					ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(target.CoverPath)))
					w.Header().Set("Cache-Control", "private, max-age=86400")
					if err := s.WebDAV.Stream(w, r, target.CoverPath, src, ct); err == nil {
						return true
					}
				}
			} else if info, err := os.Stat(target.CoverPath); err == nil && !info.IsDir() {
				w.Header().Set("Cache-Control", "private, max-age=86400")
				http.ServeFile(w, r, target.CoverPath)
				return true
			}
		}

		// 2. Embedded cover art inside local audio file (always attempt even if stale scan missed flag)
		if target.SourceType == model.SourceLocal && target.Location != "" {
			if imgData, mimeType, ok := scanner.ExtractEmbeddedCover(target.Location); ok {
				w.Header().Set("Content-Type", mimeType)
				w.Header().Set("Cache-Control", "private, max-age=86400")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(imgData)
				return true
			}
		}

		// 3. Embedded cover art inside WebDAV audio file via HTTP Range
		if target.SourceType == model.SourceWebDAV && target.Location != "" {
			if src, err := s.Store.GetSource(target.SourceID); err == nil {
				if imgData, mimeType, ok := s.WebDAV.FetchEmbeddedCover(r.Context(), target.Location, src, filepath.Ext(target.Location)); ok {
					w.Header().Set("Content-Type", mimeType)
					w.Header().Set("Cache-Control", "private, max-age=86400")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(imgData)
					return true
				}
			}
		}
		return false
	}

	for _, cand := range candidates {
		if serveTrackCover(cand) {
			return
		}
	}

	s.writePlaceholderCover(w, candidates[0].Album, candidates[0].Artist)
}

// ResolveLyrics resolves lyrics for a track from sidecar file -> local cache -> optional online scraper.
func (s *Server) ResolveLyrics(ctx context.Context, tr model.Track, allowScrape bool) model.LyricsResponse {
	var raw, source string

	// 1. Sidecar .lrc
	if tr.HasLyrics && tr.LyricsPath != "" {
		if tr.SourceType == model.SourceWebDAV {
			if src, err := s.Store.GetSource(tr.SourceID); err == nil {
				if text, err := s.WebDAV.FetchText(ctx, tr.LyricsPath, src, 512*1024); err == nil && strings.TrimSpace(text) != "" {
					raw = text
					source = "webdav"
				}
			}
		} else if data, err := os.ReadFile(tr.LyricsPath); err == nil && len(data) > 0 {
			raw = string(data)
			source = "local"
		}
	}

	// 2. Cached scraped .lrc in DATA_DIR/lyrics_cache
	if raw == "" {
		if cached, ok := lyrics.ReadCached(s.Cfg.DataDir, tr.ID); ok {
			raw = cached
			source = "cache"
		}
	}

	// 3. Optional online LrcLib scraper with local cache writeback
	if raw == "" && allowScrape && s.Scraper != nil {
		if fetched, srcName, err := s.Scraper.Fetch(ctx, tr); err == nil && strings.TrimSpace(fetched) != "" {
			raw = fetched
			source = srcName
			_ = lyrics.WriteCache(s.Cfg.DataDir, tr, fetched)
		}
	}

	if raw == "" {
		return model.LyricsResponse{
			TrackID: tr.ID,
			Synced:  false,
			Raw:     "",
			Lines:   []model.LyricLine{},
		}
	}
	parsed := scanner.ParseLRC(raw)
	parsed.TrackID = tr.ID
	parsed.Source = source
	if parsed.Lines == nil {
		parsed.Lines = []model.LyricLine{}
	}
	return parsed
}

func (s *Server) writePlaceholderCover(w http.ResponseWriter, title, subtitle string) {
	if strings.TrimSpace(title) == "" {
		title = "Auralis"
	}
	initials := firstRuneUpper(title)
	hue := hashHue(title + subtitle)
	hue2 := (hue + 48) % 360

	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 400 400" width="400" height="400">
  <defs>
    <linearGradient id="g" x1="0" y1="0" x2="1" y2="1">
      <stop offset="0%%" stop-color="hsl(%d, 68%%, 52%%)"/>
      <stop offset="100%%" stop-color="hsl(%d, 72%%, 30%%)"/>
    </linearGradient>
  </defs>
  <rect width="400" height="400" rx="28" fill="url(#g)"/>
  <circle cx="200" cy="180" r="76" fill="rgba(255,255,255,0.16)"/>
  <text x="200" y="204" text-anchor="middle" font-family="-apple-system, BlinkMacSystemFont, sans-serif" font-size="68" font-weight="700" fill="rgba(255,255,255,0.95)">%s</text>
  <text x="200" y="315" text-anchor="middle" font-family="-apple-system, BlinkMacSystemFont, sans-serif" font-size="22" font-weight="600" fill="rgba(255,255,255,0.92)">%s</text>
  <text x="200" y="346" text-anchor="middle" font-family="-apple-system, BlinkMacSystemFont, sans-serif" font-size="16" fill="rgba(255,255,255,0.72)">%s</text>
</svg>`, hue, hue2, html.EscapeString(initials), html.EscapeString(truncateRunes(title, 20)), html.EscapeString(truncateRunes(subtitle, 24)))

	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, svg)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tracks, albums, artists, sources := s.Store.Counts()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":      "ok",
		"version":     s.Cfg.Version,
		"storeDriver": s.Cfg.StoreDriver,
		"trackCount":  tracks,
		"albumCount":  albums,
		"artistCount": artists,
		"sourceCount": sources,
		"timestamp":   time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleScan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	res, err := s.ScanAll(r.Context())
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) annotateStarred(username string, tracks []model.Track) []model.Track {
	if len(tracks) == 0 {
		return tracks
	}
	starred := s.Store.ListStarredTracks(username)
	if len(starred) == 0 {
		return tracks
	}
	starSet := make(map[string]bool, len(starred))
	canonSet := make(map[string]bool, len(starred))
	for _, st := range starred {
		starSet[st.ID] = true
		ck := st.CanonicalKey
		if ck == "" {
			ck = store.CanonicalTrackKey(st.Artist, st.Title)
		}
		if ck != "" {
			canonSet[ck] = true
		}
	}
	for i := range tracks {
		if starSet[tracks[i].ID] {
			tracks[i].Starred = true
			continue
		}
		ck := tracks[i].CanonicalKey
		if ck == "" {
			ck = store.CanonicalTrackKey(tracks[i].Artist, tracks[i].Title)
		}
		if ck != "" && canonSet[ck] {
			tracks[i].Starred = true
		}
	}
	return tracks
}

func (s *Server) handleTracks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	if limit < 0 {
		limit = 0
	}
	if offset < 0 {
		offset = 0
	}
	tq := model.TrackQuery{
		Query:    q.Get("q"),
		AlbumID:  q.Get("albumId"),
		ArtistID: q.Get("artistId"),
		SourceID: q.Get("sourceId"),
		Sort:     q.Get("sort"),
		Limit:    limit,
		Offset:   offset,
	}
	total := s.Store.CountTracks(tq)
	tracks := s.annotateStarred(s.currentUsername(r), s.Store.ListTracks(tq))
	if tracks == nil {
		tracks = []model.Track{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tracks": tracks,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

func (s *Server) handleTrackByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/tracks/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	id := parts[0]
	user := s.currentUsername(r)

	// POST/DELETE /api/tracks/{id}/star
	if len(parts) == 2 && parts[1] == "star" {
		switch r.Method {
		case http.MethodPost:
			if err := s.Store.StarTrack(user, id); err != nil {
				snap, ok := decodeTrackSnapshot(r, id)
				if !ok {
					writeJSON(w, http.StatusNotFound, map[string]string{"error": "track not found"})
					return
				}
				if err2 := s.Store.StarTrackSnapshot(user, snap); err2 != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err2.Error()})
					return
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"trackId": id, "starred": true})
		case http.MethodDelete:
			_ = s.Store.UnstarTrack(user, id)
			writeJSON(w, http.StatusOK, map[string]any{"trackId": id, "starred": false})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
		return
	}

	// POST /api/tracks/{id}/scrobble
	if len(parts) == 2 && parts[1] == "scrobble" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		now := time.Now()
		if err := s.Store.RecordPlay(user, id, now); err != nil {
			snap, ok := decodeTrackSnapshot(r, id)
			if !ok {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "track not found"})
				return
			}
			if err2 := s.Store.RecordPlaySnapshot(user, snap, now); err2 != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err2.Error()})
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"trackId": id, "recorded": true})
		return
	}

	if len(parts) > 1 {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tr, err := s.Store.GetTrack(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "track not found"})
		return
	}
	tr.Starred = s.Store.IsTrackStarred(user, tr.ID)
	writeJSON(w, http.StatusOK, tr)
}

func (s *Server) handleStarred(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tracks := s.Store.ListStarredTracks(s.currentUsername(r))
	if tracks == nil {
		tracks = []model.Track{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tracks": tracks,
		"total":  len(tracks),
	})
}

func (s *Server) handleSmartPlaylists(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	user := s.currentUsername(r)
	frequent := s.annotateStarred(user, s.Store.ListFrequentTracks(user, 25))
	recent := s.annotateStarred(user, s.Store.ListRecentTracks(user, 25))
	starred := s.Store.ListStarredTracks(user)

	// Daily Mix: deterministic daily shuffle seeded by YYYY-MM-DD + username
	all := s.annotateStarred(user, s.Store.ListTracks(model.TrackQuery{Limit: 300}))
	daily := make([]model.Track, len(all))
	copy(daily, all)
	daySeed := time.Now().UTC().Format("2006-01-02") + "|" + user
	rng := rand.New(rand.NewSource(int64(hashHue(daySeed))*1000003 + int64(len(daily))))
	rng.Shuffle(len(daily), func(i, j int) { daily[i], daily[j] = daily[j], daily[i] })
	if len(daily) > 20 {
		daily = daily[:20]
	}

	makeSmart := func(id, name, desc string, list []model.Track) model.SmartPlaylist {
		if list == nil {
			list = []model.Track{}
		}
		coverID := ""
		if len(list) > 0 {
			coverID = list[0].ID
		}
		return model.SmartPlaylist{
			ID:          id,
			Name:        name,
			Description: desc,
			CoverID:     coverID,
			TrackCount:  len(list),
			Tracks:      list,
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"playlists": []model.SmartPlaylist{
			makeSmart("smart-daily", "今日推荐", "根据每日种子生成的个性化精选", daily),
			makeSmart("smart-frequent", "最近常听", "按播放次数排序的高频曲目", frequent),
			makeSmart("smart-recent", "最近播放", "最近聆听过的曲目记录", recent),
			makeSmart("smart-starred", "我的收藏", "已标星喜爱的全部歌曲", starred),
		},
	})
}

func (s *Server) handleAlbums(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	albums := s.Store.ListAlbums(q.Get("q"), q.Get("artistId"), q.Get("sort"))
	if albums == nil {
		albums = []model.Album{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"albums": albums,
		"total":  len(albums),
	})
}

func (s *Server) handleAlbumByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/albums/")
	if id == "" || strings.Contains(id, "/") {
		http.NotFound(w, r)
		return
	}
	al, tracks, err := s.Store.GetAlbum(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "album not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"album":  al,
		"tracks": s.annotateStarred(s.currentUsername(r), tracks),
	})
}

func (s *Server) handleArtists(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	artists := s.Store.ListArtists(r.URL.Query().Get("q"))
	if artists == nil {
		artists = []model.Artist{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"artists": artists,
		"total":   len(artists),
	})
}

func (s *Server) handleArtistByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/artists/")
	if id == "" || strings.Contains(id, "/") {
		http.NotFound(w, r)
		return
	}
	ar, albums, tracks, err := s.Store.GetArtist(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "artist not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"artist": ar,
		"albums": albums,
		"tracks": s.annotateStarred(s.currentUsername(r), tracks),
	})
}

func (s *Server) handlePlaylists(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		pls := s.Store.ListPlaylists()
		if pls == nil {
			pls = []model.Playlist{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"playlists": pls})
	case http.MethodPost:
		var body struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
			return
		}
		if strings.TrimSpace(body.Name) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "playlist name is required"})
			return
		}
		pl, err := s.Store.CreatePlaylist(body.Name, body.Description)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, pl)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handlePlaylistByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/playlists/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	id := parts[0]

	if len(parts) == 2 && parts[1] == "tracks" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			TrackID    string `json:"trackId"`
			Title      string `json:"title"`
			Artist     string `json:"artist"`
			Album      string `json:"album"`
			Duration   int    `json:"duration"`
			Cover      string `json:"cover"`
			SourceType string `json:"sourceType"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.TrackID) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "trackId is required"})
			return
		}
		var pl model.Playlist
		var err error
		if _, getErr := s.Store.GetTrack(body.TrackID); getErr == nil {
			pl, err = s.Store.AddTrackToPlaylist(id, body.TrackID)
		} else if strings.TrimSpace(body.Title) != "" {
			st := model.SourceType(strings.TrimSpace(body.SourceType))
			if st == "" {
				st = model.SourceOnline
			}
			pl, err = s.Store.AddTrackSnapshotToPlaylist(id, model.TrackSnapshot{
				TrackID:    strings.TrimSpace(body.TrackID),
				Title:      strings.TrimSpace(body.Title),
				Artist:     strings.TrimSpace(body.Artist),
				Album:      strings.TrimSpace(body.Album),
				Duration:   body.Duration,
				CoverURL:   strings.TrimSpace(body.Cover),
				SourceType: string(st),
			})
		} else {
			pl, err = s.Store.AddTrackToPlaylist(id, body.TrackID)
		}
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, pl)
		return
	}

	if len(parts) == 3 && parts[1] == "tracks" {
		if r.Method != http.MethodDelete {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		pl, err := s.Store.RemoveTrackFromPlaylist(id, parts[2])
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, pl)
		return
	}

	if len(parts) > 1 {
		http.NotFound(w, r)
		return
	}

	switch r.Method {
	case http.MethodGet:
		pl, tracks, err := s.Store.GetPlaylist(id)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "playlist not found"})
			return
		}
		if pl.TrackIDs == nil {
			pl.TrackIDs = []string{}
		}
		if tracks == nil {
			tracks = []model.Track{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"playlist": pl,
			"tracks":   s.annotateStarred(s.currentUsername(r), tracks),
		})
	case http.MethodPut:
		var body struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
			return
		}
		pl, err := s.Store.UpdatePlaylist(id, body.Name, body.Description)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, pl)
	case http.MethodDelete:
		if err := s.Store.DeletePlaylist(id); err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleSources(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		raw := s.Store.ListSources()
		masked := make([]model.Source, 0, len(raw))
		for _, src := range raw {
			masked = append(masked, src.Masked())
		}
		writeJSON(w, http.StatusOK, map[string]any{"sources": masked})
	case http.MethodPost:
		if s.Cfg.APIAuthEnabled {
			if u, ok := r.Context().Value(ctxUserKey).(model.User); !ok || u.Role != model.RoleAdmin {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin role required"})
				return
			}
		}
		var req struct {
			Name            string           `json:"name"`
			Type            model.SourceType `json:"type"`
			Path            string           `json:"path"`
			URL             string           `json:"url"`
			Username        string           `json:"username"`
			Password        string           `json:"password"`
			Enabled         *bool            `json:"enabled"`
			AlbumMode       string           `json:"albumMode"`
			FilenamePattern string           `json:"filenamePattern"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
			return
		}
		if strings.TrimSpace(req.Name) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "source name is required"})
			return
		}
		if req.Type == "" {
			req.Type = model.SourceWebDAV
		}
		if req.Type == model.SourceWebDAV {
			if err := webdav.ValidateURL(req.URL); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
		} else if req.Type == model.SourceLocal {
			if strings.TrimSpace(req.Path) == "" {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "local path is required"})
				return
			}
		} else {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported source type"})
			return
		}
		enabled := true
		if req.Enabled != nil {
			enabled = *req.Enabled
		}
		saved, err := s.Store.SaveSource(model.Source{
			Name:            strings.TrimSpace(req.Name),
			Type:            req.Type,
			Path:            strings.TrimSpace(req.Path),
			URL:             strings.TrimSpace(req.URL),
			Username:        strings.TrimSpace(req.Username),
			Password:        req.Password,
			Enabled:         enabled,
			AlbumMode:       model.NormalizeAlbumMode(req.AlbumMode),
			FilenamePattern: model.NormalizeFilenamePattern(req.FilenamePattern),
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, saved.Masked())
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleSourceByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/sources/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	id := parts[0]

	if len(parts) == 2 && parts[1] == "test" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		src, err := s.Store.GetSource(id)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
			return
		}
		if src.Type == model.SourceLocal {
			fi, err := os.Stat(src.Path)
			if err != nil || !fi.IsDir() {
				writeJSON(w, http.StatusOK, map[string]any{"ok": false, "message": "local directory not accessible"})
				return
			}
			entries, _ := os.ReadDir(src.Path)
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "local directory accessible", "discoveredFiles": len(entries)})
			return
		}
		count, err := s.WebDAV.Test(r.Context(), src)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "WebDAV connection succeeded", "discoveredFiles": count})
		return
	}

	if len(parts) > 1 {
		http.NotFound(w, r)
		return
	}

	if r.Method != http.MethodGet && s.Cfg.APIAuthEnabled {
		if u, ok := r.Context().Value(ctxUserKey).(model.User); !ok || u.Role != model.RoleAdmin {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin role required"})
			return
		}
	}

	switch r.Method {
	case http.MethodGet:
		src, err := s.Store.GetSource(id)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
			return
		}
		writeJSON(w, http.StatusOK, src.Masked())
	case http.MethodPut:
		existing, err := s.Store.GetSource(id)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
			return
		}
		if existing.ReadOnly {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "read-only source cannot be modified"})
			return
		}
		var req struct {
			Name            string  `json:"name"`
			Path            string  `json:"path"`
			URL             string  `json:"url"`
			Username        *string `json:"username"`
			Password        *string `json:"password"`
			Enabled         *bool   `json:"enabled"`
			AlbumMode       *string `json:"albumMode"`
			FilenamePattern *string `json:"filenamePattern"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
			return
		}
		if strings.TrimSpace(req.Name) != "" {
			existing.Name = strings.TrimSpace(req.Name)
		}
		if existing.Type == model.SourceWebDAV && strings.TrimSpace(req.URL) != "" {
			if err := webdav.ValidateURL(req.URL); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			existing.URL = strings.TrimSpace(req.URL)
		}
		if existing.Type == model.SourceLocal && strings.TrimSpace(req.Path) != "" {
			existing.Path = strings.TrimSpace(req.Path)
		}
		if req.Username != nil {
			existing.Username = strings.TrimSpace(*req.Username)
		}
		if req.Password != nil && *req.Password != "" {
			existing.Password = *req.Password
		}
		if req.Enabled != nil {
			existing.Enabled = *req.Enabled
		}
		if req.AlbumMode != nil {
			existing.AlbumMode = model.NormalizeAlbumMode(*req.AlbumMode)
		}
		if req.FilenamePattern != nil {
			existing.FilenamePattern = model.NormalizeFilenamePattern(*req.FilenamePattern)
		}
		saved, err := s.Store.SaveSource(existing)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, saved.Masked())
	case http.MethodDelete:
		existing, err := s.Store.GetSource(id)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
			return
		}
		if existing.ReadOnly {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "read-only source cannot be deleted"})
			return
		}
		if err := s.Store.DeleteSource(id); err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		raw := s.Store.ListUsers()
		out := make([]model.User, 0, len(raw))
		for _, u := range raw {
			out = append(out, u.Masked())
		}
		writeJSON(w, http.StatusOK, map[string]any{"users": out})
	case http.MethodPost:
		var req struct {
			Username string         `json:"username"`
			Password string         `json:"password"`
			Role     model.UserRole `json:"role"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
			return
		}
		uname := strings.TrimSpace(req.Username)
		if uname == "" || strings.TrimSpace(req.Password) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "username and password are required"})
			return
		}
		if len(uname) > 64 || strings.ContainsAny(uname, "|/\\ \t\r\n") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "用户名长度不能超过 64 且不能包含空格、斜杠、竖线或控制字符"})
			return
		}
		for _, r := range uname {
			if r < 32 || r == 127 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "用户名不能包含控制字符"})
				return
			}
		}
		saved, err := s.Store.SaveUser(model.User{
			Username: uname,
			Password: req.Password,
			Role:     req.Role,
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, saved.Masked())
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleUserByName(w http.ResponseWriter, r *http.Request) {
	uname := strings.TrimPrefix(r.URL.Path, "/api/users/")
	if uname == "" || strings.Contains(uname, "/") {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if strings.EqualFold(uname, s.Cfg.AdminUser) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "primary admin user cannot be deleted"})
		return
	}
	if err := s.Store.DeleteUser(uname); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "user not found"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/stream/")
	if id == "" || strings.Contains(id, "/") {
		http.NotFound(w, r)
		return
	}
	s.StreamTrack(w, r, id)
}

func (s *Server) handleLyrics(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/lyrics/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	id := parts[0]

	// POST /api/lyrics/{id}/fetch triggers explicit online LrcLib scraping (supports force re-fetch & online LX tracks)
	if len(parts) == 2 && parts[1] == "fetch" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Force    bool   `json:"force"`
			Title    string `json:"title"`
			Artist   string `json:"artist"`
			Album    string `json:"album"`
			Duration int    `json:"duration"`
		}
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		force := body.Force || r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"

		tr, err := s.Store.GetTrack(id)
		if err != nil {
			if strings.TrimSpace(body.Title) == "" {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "track not found"})
				return
			}
			tr = model.Track{
				ID:         id,
				Title:      strings.TrimSpace(body.Title),
				Artist:     strings.TrimSpace(body.Artist),
				Album:      strings.TrimSpace(body.Album),
				Duration:   body.Duration,
				SourceType: model.SourceOnline,
			}
		}

		if force && s.Scraper != nil {
			if fetched, srcName, err := s.Scraper.Fetch(r.Context(), tr); err == nil && strings.TrimSpace(fetched) != "" {
				_ = lyrics.WriteCache(s.Cfg.DataDir, tr, fetched)
				parsed := scanner.ParseLRC(fetched)
				parsed.TrackID = tr.ID
				parsed.Source = srcName
				if parsed.Lines == nil {
					parsed.Lines = []model.LyricLine{}
				}
				writeJSON(w, http.StatusOK, parsed)
				return
			}
		}

		res := s.ResolveLyrics(r.Context(), tr, true)
		writeJSON(w, http.StatusOK, res)
		return
	}

	if len(parts) > 1 {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	tr, err := s.Store.GetTrack(id)
	if err != nil {
		qTitle := strings.TrimSpace(r.URL.Query().Get("title"))
		if qTitle == "" {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "track not found"})
			return
		}
		dur, _ := strconv.Atoi(r.URL.Query().Get("duration"))
		tr = model.Track{
			ID:         id,
			Title:      qTitle,
			Artist:     strings.TrimSpace(r.URL.Query().Get("artist")),
			Album:      strings.TrimSpace(r.URL.Query().Get("album")),
			Duration:   dur,
			SourceType: model.SourceOnline,
		}
	}

	allowScrape := r.URL.Query().Get("scrape") == "true" || r.URL.Query().Get("scrape") == "1"
	res := s.ResolveLyrics(r.Context(), tr, allowScrape)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleCover(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/cover/")
	s.ServeCover(w, r, id)
}

func (s *Server) handleConnectDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": s.Hub.ListDevices()})
}

type downloadTargetInfo struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Type            string   `json:"type"`
	Path            string   `json:"path"`
	AlbumMode       string   `json:"albumMode,omitempty"`
	FilenamePattern string   `json:"filenamePattern,omitempty"`
	Writable        bool     `json:"writable"`
	ReadOnly        bool     `json:"readOnly"`
	SubDirs         []string `json:"subDirs"`
}

func (s *Server) handleDownloadTargets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sources := s.Store.ListSources()
	targets := make([]downloadTargetInfo, 0)
	for _, src := range sources {
		if !src.Enabled {
			continue
		}
		if src.Type == model.SourceLocal && strings.TrimSpace(src.Path) != "" {
			writable := isDirWritable(src.Path)
			subDirs := make([]string, 0)
			if entries, err := os.ReadDir(src.Path); err == nil {
				for _, e := range entries {
					if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
						subDirs = append(subDirs, e.Name())
					}
				}
				sort.Strings(subDirs)
			}
			targets = append(targets, downloadTargetInfo{
				ID:              src.ID,
				Name:            src.Name,
				Type:            string(model.SourceLocal),
				Path:            src.Path,
				AlbumMode:       model.NormalizeAlbumMode(src.AlbumMode),
				FilenamePattern: model.NormalizeFilenamePattern(src.FilenamePattern),
				Writable:        writable,
				ReadOnly:        !writable,
				SubDirs:         subDirs,
			})
		} else if src.Type == model.SourceWebDAV && strings.TrimSpace(src.URL) != "" {
			subDirs, err := s.WebDAV.ListSubDirs(r.Context(), src)
			if err != nil {
				subDirs = make([]string, 0)
			}
			if subDirs == nil {
				subDirs = make([]string, 0)
			}
			targets = append(targets, downloadTargetInfo{
				ID:              src.ID,
				Name:            src.Name,
				Type:            string(model.SourceWebDAV),
				Path:            src.URL,
				AlbumMode:       model.NormalizeAlbumMode(src.AlbumMode),
				FilenamePattern: model.NormalizeFilenamePattern(src.FilenamePattern),
				Writable:        true,
				ReadOnly:        false,
				SubDirs:         subDirs,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"targets": targets})
}

func isDirWritable(dir string) bool {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	f, err := os.CreateTemp(dir, ".auralis-write-test-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func decodeTrackSnapshot(r *http.Request, id string) (model.TrackSnapshot, bool) {
	if r.Body == nil {
		return model.TrackSnapshot{}, false
	}
	var body struct {
		Title      string `json:"title"`
		Artist     string `json:"artist"`
		Album      string `json:"album"`
		Duration   int    `json:"duration"`
		Cover      string `json:"cover"`
		SourceType string `json:"sourceType"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return model.TrackSnapshot{}, false
	}
	if strings.TrimSpace(body.Title) == "" {
		return model.TrackSnapshot{}, false
	}
	st := model.SourceType(strings.TrimSpace(body.SourceType))
	if st == "" {
		st = model.SourceOnline
	}
	return model.TrackSnapshot{
		TrackID:    id,
		Title:      strings.TrimSpace(body.Title),
		Artist:     strings.TrimSpace(body.Artist),
		Album:      strings.TrimSpace(body.Album),
		Duration:   body.Duration,
		CoverURL:   strings.TrimSpace(body.Cover),
		SourceType: string(st),
	}, true
}

func (s *Server) handleSubsonicInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"serverUrl":   s.Cfg.PublicURL,
		"username":    s.currentUsername(r),
		"hasPassword": true,
		"password":    "********",
		"apiVersion":  "1.16.1",
		"storeDriver": s.Cfg.StoreDriver,
		"endpoints": []string{
			"/rest/ping.view",
			"/rest/getLicense.view",
			"/rest/getMusicFolders.view",
			"/rest/getArtists.view",
			"/rest/getArtist.view",
			"/rest/getAlbumList2.view",
			"/rest/getAlbum.view",
			"/rest/getSong.view",
			"/rest/stream.view",
			"/rest/download.view",
			"/rest/getCoverArt.view",
			"/rest/search3.view",
			"/rest/star.view",
			"/rest/unstar.view",
			"/rest/getStarred2.view",
			"/rest/getPlaylists.view",
			"/rest/getPlaylist.view",
			"/rest/createPlaylist.view",
			"/rest/updatePlaylist.view",
			"/rest/deletePlaylist.view",
			"/rest/getLyrics.view",
			"/rest/getLyricsBySongId.view",
			"/rest/scrobble.view",
			"/rest/getOpenSubsonicExtensions.view",
		},
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func firstRuneUpper(s string) string {
	for _, r := range strings.TrimSpace(s) {
		return strings.ToUpper(string(r))
	}
	return "M"
}

func truncateRunes(s string, max int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= max {
		return string(runes)
	}
	return string(runes[:max-1]) + "…"
}

func buildDownloadFilename(tr model.Track, spec transcode.Spec, needTranscode bool) string {
	var ext string
	if needTranscode {
		switch strings.ToLower(spec.Format) {
		case "opus", "ogg":
			ext = ".ogg"
		case "aac":
			ext = ".aac"
		case "flac":
			ext = ".flac"
		default:
			ext = ".mp3"
		}
	} else if s := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(tr.Suffix)), "."); s != "" {
		ext = "." + s
	} else {
		ext = ".mp3"
	}
	base := strings.TrimSpace(tr.Title)
	if artist := strings.TrimSpace(tr.Artist); artist != "" && base != "" {
		base = artist + " - " + base
	} else if base == "" {
		base = tr.ID
	}
	replacer := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_", "\r", "", "\n", "")
	base = strings.TrimSpace(replacer.Replace(base))
	if base == "" {
		base = "track"
	}
	return base + ext
}

func hashHue(s string) int {
	h := 2166136261
	for i := 0; i < len(s); i++ {
		h ^= int(s[i])
		h *= 16777619
		if h < 0 {
			h = -h
		}
	}
	return h % 360
}
