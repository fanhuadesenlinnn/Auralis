package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"math/rand"
	"mime"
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
	"unicode"

	"openmusic/server/internal/auth"
	"openmusic/server/internal/config"
	"openmusic/server/internal/connect"
	"openmusic/server/internal/lxsource"
	"openmusic/server/internal/lyrics"
	"openmusic/server/internal/metadata"
	"openmusic/server/internal/model"
	"openmusic/server/internal/podcast"
	"openmusic/server/internal/scanner"
	"openmusic/server/internal/store"
	"openmusic/server/internal/transcode"
	"openmusic/server/internal/webdav"
)

type ctxKey string

const ctxUserKey ctxKey = "openmusic_user"

type coverFlight struct {
	wg   sync.WaitGroup
	path string
	data []byte
	mime string
	ok   bool
}

const (
	webdavSubDirCacheTTL  = 60 * time.Second
	webdavListCallTimeout = 3 * time.Second
	dirWritableCacheTTL   = 30 * time.Second
)

type webdavSubDirCacheEntry struct {
	subDirs   []string
	expiresAt time.Time
}

type webdavSubDirFlight struct {
	done    chan struct{}
	subDirs []string
	err     error
}

type dirWritableCacheEntry struct {
	writable  bool
	expiresAt time.Time
}

// ScanState represents the live progress and last outcome of library scanning.
type ScanState struct {
	Running    bool              `json:"running"`
	SourceID   string            `json:"sourceId,omitempty"`
	SourceName string            `json:"sourceName,omitempty"`
	Phase      string            `json:"phase,omitempty"`
	Done       int               `json:"done"`
	Total      int               `json:"total"`
	StartedAt  *time.Time        `json:"startedAt,omitempty"`
	FinishedAt *time.Time        `json:"finishedAt,omitempty"`
	LastResult *model.ScanResult `json:"lastResult,omitempty"`
	Error      string            `json:"error,omitempty"`
}

// Server exposes REST API endpoints, WebSocket Connect, and static Web UI.
type Server struct {
	Cfg                config.Config
	Store              store.Store
	WebDAV             *webdav.Client
	Scraper            lyrics.Scraper
	Enricher           *metadata.Enricher
	Hub                *connect.Hub
	LX                 *lxsource.Manager
	Podcasts           *podcast.Manager
	Sessions           *auth.SessionManager
	TranscodeCache     *transcode.Cache
	dlMgr              *downloadManager
	scanMu             sync.Mutex
	scanning           bool
	scanState          ScanState
	loginMu            sync.Mutex
	loginFails         map[string][]time.Time
	coverMu             sync.Mutex
	coverFlights        map[string]*coverFlight
	coverNeg            map[string]time.Time
	dlTargetMu          sync.Mutex
	webdavSubDirCache   map[string]webdavSubDirCacheEntry
	webdavSubDirFlights map[string]*webdavSubDirFlight
	dirWritableCache    map[string]dirWritableCacheEntry
	dlTargetGen         uint64
	maintSummaryMu      sync.Mutex
	maintSummaryCache   map[string]any
	maintSummaryExp     time.Time
	maintSummaryGen     uint64
	maintSummaryFlight  *maintSummaryFlight
	extractSweepCancel  context.CancelFunc
	extractSweepWg      sync.WaitGroup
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
	var tcCache *transcode.Cache
	if strings.TrimSpace(cfg.DataDir) != "" {
		tcCache = transcode.NewCache(filepath.Join(cfg.DataDir, "transcode_cache"), transcode.DefaultCacheMaxBytes)
	}
	s := &Server{
		Cfg:            cfg,
		Store:          st,
		WebDAV:         dav,
		Scraper:        scr,
		Enricher:       metadata.NewEnricher(),
		Hub:            hub,
		LX:             lxsource.NewManager(cfg.DataDir),
		Sessions:       auth.NewSessionManager(cfg.DataDir, cfg.AuthSecret, ttl),
		TranscodeCache: tcCache,
		loginFails:     make(map[string][]time.Time),
		coverFlights:   make(map[string]*coverFlight),
		coverNeg:       make(map[string]time.Time),
	}
	s.dlMgr = newDownloadManager(s)
	s.applyOutboundProxyToClients()
	s.startExtractTmpSweeper()
	s.startYoutubeCacheMaintenance()
	return s
}

// Close gracefully shuts down background workers owned by Server.
func (s *Server) Close() {
	if s.extractSweepCancel != nil {
		s.extractSweepCancel()
		s.extractSweepWg.Wait()
	}
	if s.dlMgr != nil {
		s.dlMgr.Close()
	}
	if s.Podcasts != nil {
		_ = s.Podcasts.Close()
	}
}

// IsScanning reports whether a library scan is currently running.
func (s *Server) IsScanning() bool {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	return s.scanning
}

// GetScanState returns a thread-safe snapshot of the current/last library scan state.
func (s *Server) GetScanState() ScanState {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	cp := s.scanState
	if cp.StartedAt != nil {
		t := *cp.StartedAt
		cp.StartedAt = &t
	}
	if cp.FinishedAt != nil {
		t := *cp.FinishedAt
		cp.FinishedAt = &t
	}
	if cp.LastResult != nil {
		lr := *cp.LastResult
		if len(lr.Errors) > 0 {
			lr.Errors = append([]string(nil), lr.Errors...)
		}
		cp.LastResult = &lr
	}
	return cp
}

func (s *Server) connectUsername(r *http.Request) string {
	if !s.Cfg.APIAuthEnabled {
		return "default"
	}
	if u, ok := r.Context().Value(ctxUserKey).(model.User); ok && strings.TrimSpace(u.Username) != "" {
		return strings.ToLower(strings.TrimSpace(u.Username))
	}
	return "default"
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
		avatarUser := s.Cfg.AdminUser
		if strings.TrimSpace(avatarUser) == "" {
			avatarUser = "admin"
		}
		hasAvatar, avatarURL := s.userAvatarInfo(avatarUser)
		writeJSON(w, http.StatusOK, map[string]any{
			"authEnabled":   false,
			"authenticated": true,
			"user": map[string]any{
				"username":  s.Cfg.AdminUser,
				"role":      model.RoleAdmin,
				"hasAvatar": hasAvatar,
				"avatarUrl": avatarURL,
			},
		})
		return
	}
	if u, ok := s.authenticateRequest(r); ok {
		hasAvatar, avatarURL := s.userAvatarInfo(u.Username)
		writeJSON(w, http.StatusOK, map[string]any{
			"authEnabled":   true,
			"authenticated": true,
			"user": map[string]any{
				"username":  u.Username,
				"role":      u.Role,
				"hasAvatar": hasAvatar,
				"avatarUrl": avatarURL,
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
	hasAvatar, avatarURL := s.userAvatarInfo(u.Username)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"user": map[string]any{
			"username":  u.Username,
			"role":      u.Role,
			"hasAvatar": hasAvatar,
			"avatarUrl": avatarURL,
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
	mux.HandleFunc("/api/auth/avatar", s.protect(s.handleAuthAvatar))
	mux.HandleFunc("/api/library/scan", s.requireAdmin(s.handleScan))
	mux.HandleFunc("/api/library/scan/status", s.protect(s.handleScanStatus))
	mux.HandleFunc("/api/library/duplicates", s.protect(s.handleDuplicates))
	mux.HandleFunc("/api/library/duplicates/auto-clean", s.requireAdmin(s.handleAutoCleanDuplicates))
	mux.HandleFunc("/api/library/enrich-missing", s.requireAdmin(s.handleEnrichMissing))
	mux.HandleFunc("/api/library/enrich-covers", s.requireAdmin(s.handleEnrichMissingCovers))
	mux.HandleFunc("/api/library/enrich-lyrics", s.requireAdmin(s.handleEnrichMissingLyrics))
	mux.HandleFunc("/api/library/enrich-all", s.requireAdmin(s.handleEnrichAll))
	mux.HandleFunc("/api/library/cleanup-genres", s.requireAdmin(s.handleCleanupGenres))
	mux.HandleFunc("/api/library/upgrade-lossless", s.requireAdmin(s.handleLibraryUpgradeLossless))
	mux.HandleFunc("/api/library/upgrade-backups", s.requireAdmin(s.handleUpgradeBackups))
	mux.HandleFunc("/api/library/upgrade-backups/", s.requireAdmin(s.handleUpgradeBackupByID))
	mux.HandleFunc("/api/library/audit", s.requireAdmin(s.handleLibraryAudit))
	mux.HandleFunc("/api/library/audit/repair", s.requireAdmin(s.handleLibraryAuditRepair))
	mux.HandleFunc("/api/library/maintenance/summary", s.requireAdmin(s.handleMaintenanceSummary))
	mux.HandleFunc("/api/library/maintenance/status", s.protect(s.handleMaintenanceStatus))
	mux.HandleFunc("/api/library/maintenance/replaygain", s.requireAdmin(s.handleBatchReplayGain))
	mux.HandleFunc("/api/library/cleanup-orphans", s.requireAdmin(s.handleCleanupOrphans))
	mux.HandleFunc("/api/settings/bootstrap", s.protect(s.handleSettingsBootstrap))
	mux.HandleFunc("/api/settings/upgrade-safety", s.requireAdmin(s.handleUpgradeSafetySettings))
	mux.HandleFunc("/api/settings/network", s.requireAdmin(s.handleNetworkSettings))
	mux.HandleFunc("/api/settings/network/test", s.requireAdmin(s.handleNetworkProxyTest))
	mux.HandleFunc("/api/settings/ext-sources", s.requireAdmin(s.handleExtSourcesSettings))
	mux.HandleFunc("/api/settings/youtube-cookies", s.requireAdmin(s.handleYouTubeCookiesSettings))
	mux.HandleFunc("/api/settings/youtube-cookies/test", s.requireAdmin(s.handleYouTubeCookiesTest))
	mux.HandleFunc("/api/settings/acoustid", s.requireAdmin(s.handleAcoustidSettings))
	mux.HandleFunc("/api/identify", s.protect(s.handleIdentifyUpload))
	mux.HandleFunc("/api/stats", s.protect(s.handleStats))
	mux.HandleFunc("/api/backup/export", s.requireAdmin(s.handleBackupExport))
	mux.HandleFunc("/api/search", s.protect(s.handleSearch))
	mux.HandleFunc("/api/search/facets", s.protect(s.handleSearchFacets))
	mux.HandleFunc("/api/tracks", s.protect(s.handleTracks))
	mux.HandleFunc("/api/tracks/batch", s.protect(s.handleTracksBatch))
	mux.HandleFunc("/api/tracks/", s.protect(s.handleTrackByID))
	mux.HandleFunc("/api/starred", s.protect(s.handleStarred))
	mux.HandleFunc("/api/smart-playlists", s.protect(s.handleSmartPlaylists))
	mux.HandleFunc("/api/albums", s.protect(s.handleAlbums))
	mux.HandleFunc("/api/albums/", s.protect(s.handleAlbumByID))
	mux.HandleFunc("/api/artists", s.protect(s.handleArtists))
	mux.HandleFunc("/api/artists/", s.protect(s.handleArtistByID))
	mux.HandleFunc("/api/playlists", s.protect(s.handlePlaylists))
	mux.HandleFunc("/api/playlists/import", s.protect(s.handlePlaylistImport))
	mux.HandleFunc("/api/playlists/", s.protect(s.handlePlaylistByID))
	mux.HandleFunc("/api/sources", s.protect(s.handleSources))
	mux.HandleFunc("/api/sources/", s.protect(s.handleSourceByID))
	mux.HandleFunc("/api/download-targets", s.protect(s.handleDownloadTargets))
	mux.HandleFunc("/api/downloads", s.protect(s.handleDownloads))
	mux.HandleFunc("/api/downloads/retry-failed", s.requireAdmin(s.handleDownloadsRetryFailed))
	mux.HandleFunc("/api/downloads/", s.protect(s.handleDownloadByID))
	mux.HandleFunc("/api/users", s.requireAdmin(s.handleUsers))
	mux.HandleFunc("/api/users/", s.protect(s.handleUserByName))
	mux.HandleFunc("/api/stream/", s.protect(s.handleStream))
	mux.HandleFunc("/api/lyrics/", s.protect(s.handleLyrics))
	mux.HandleFunc("/api/cover/proxy", s.protect(s.handleCoverProxy))
	mux.HandleFunc("/api/cover/", s.protect(s.handleCover))
	mux.HandleFunc("/api/subsonic/info", s.protect(s.handleSubsonicInfo))
	mux.HandleFunc("/api/connect/devices", s.protect(s.handleConnectDevices))
	mux.HandleFunc("/api/ws/connect", s.protect(s.handleConnectWS))
	mux.HandleFunc("/api/lx/", s.protect(s.handleLX))
	mux.HandleFunc("/api/extract/probe", s.protect(s.handleExtractProbe))
	mux.HandleFunc("/api/extract/download", s.protect(s.handleExtractDownload))
}

var (
	reStylesHref  = regexp.MustCompile(`href="/styles\.css(?:\?[^"]*)?"`)
	reAppScript   = regexp.MustCompile(`src="/js/app\.js(?:\?[^"]*)?"`)
	reSWShellName = regexp.MustCompile(`auralis-shell-v[0-9A-Za-z._-]+`)
)

func computeWebAssetHashAndImportMap(absWebDir string) (string, string) {
	var files []string
	var jsFiles []string
	_ = filepath.WalkDir(absWebDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		switch ext {
		case ".html", ".css", ".js", ".mjs":
			rel, rerr := filepath.Rel(absWebDir, path)
			if rerr == nil {
				slashRel := filepath.ToSlash(rel)
				files = append(files, slashRel)
				if strings.HasPrefix(slashRel, "js/") && (ext == ".js" || ext == ".mjs") {
					jsFiles = append(jsFiles, strings.TrimPrefix(slashRel, "js/"))
				}
			}
		}
		return nil
	})
	sort.Strings(files)
	sort.Strings(jsFiles)

	h := sha256.New()
	for _, rel := range files {
		_, _ = h.Write([]byte(rel))
		_, _ = h.Write([]byte{0})
		if data, err := os.ReadFile(filepath.Join(absWebDir, filepath.FromSlash(rel))); err == nil {
			_, _ = h.Write(data)
		}
		_, _ = h.Write([]byte{0})
	}
	assetHash := hex.EncodeToString(h.Sum(nil))[:8]

	if len(jsFiles) == 0 {
		return assetHash, ""
	}
	imports := make(map[string]string, len(jsFiles))
	jsScope := make(map[string]string, len(jsFiles))
	for _, name := range jsFiles {
		fingerprinted := "/js/" + name + "?v=" + assetHash
		imports["/js/"+name] = fingerprinted
		jsScope["./"+name] = fingerprinted
	}
	imObj := map[string]any{
		"imports": imports,
		"scopes": map[string]any{
			"/js/": jsScope,
		},
	}
	raw, err := json.Marshal(imObj)
	if err != nil {
		return assetHash, ""
	}
	return assetHash, `<script type="importmap">` + string(raw) + `</script>`
}

func renderFingerprintedIndex(raw []byte, assetHash, importMapTag string) []byte {
	htmlStr := string(raw)
	htmlStr = reStylesHref.ReplaceAllString(htmlStr, `href="/styles.css?v=`+assetHash+`"`)
	htmlStr = reAppScript.ReplaceAllString(htmlStr, `src="/js/app.js?v=`+assetHash+`"`)
	if importMapTag != "" && !strings.Contains(htmlStr, `type="importmap"`) {
		if idx := strings.Index(strings.ToLower(htmlStr), "</head>"); idx >= 0 {
			htmlStr = htmlStr[:idx] + "  " + importMapTag + "\n" + htmlStr[idx:]
		}
	}
	return []byte(htmlStr)
}

// RegisterStatic mounts static Web UI serving with automatic asset fingerprinting and SPA fallback on "/".
func (s *Server) RegisterStatic(mux *http.ServeMux) {
	webDir := s.Cfg.WebDir
	absWebDir, err := filepath.Abs(webDir)
	if err != nil {
		absWebDir = filepath.Clean(webDir)
	}
	assetHash, importMapTag := computeWebAssetHashAndImportMap(absWebDir)
	fileServer := http.FileServer(http.Dir(webDir))

	serveIndex := func(w http.ResponseWriter, r *http.Request) {
		indexPath := filepath.Join(absWebDir, "index.html")
		raw, err := os.ReadFile(indexPath)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]string{
				"service": "auralis",
				"version": s.Cfg.Version,
				"message": "Web UI directory not found; REST API and OpenSubsonic /rest/ are active.",
			})
			return
		}
		rendered := renderFingerprintedIndex(raw, assetHash, importMapTag)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, must-revalidate")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(rendered)
		}
	}

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/rest/") {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			serveIndex(w, r)
			return
		}
		if r.URL.Path == "/sw.js" {
			swPath := filepath.Join(absWebDir, "sw.js")
			if raw, err := os.ReadFile(swPath); err == nil {
				patched := reSWShellName.ReplaceAllString(string(raw), "auralis-shell-"+assetHash)
				w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
				w.Header().Set("Cache-Control", "no-cache, must-revalidate")
				w.WriteHeader(http.StatusOK)
				if r.Method != http.MethodHead {
					_, _ = io.WriteString(w, patched)
				}
				return
			}
		}
		clean := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
		target := filepath.Join(absWebDir, clean)
		withinRoot := target == absWebDir || strings.HasPrefix(target, absWebDir+string(os.PathSeparator))
		if withinRoot {
			if info, err := os.Stat(target); err == nil && !info.IsDir() {
				switch strings.ToLower(filepath.Ext(target)) {
				case ".html", ".css", ".js", ".mjs", ".json":
					if r.URL.Query().Get("v") == assetHash {
						w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					} else {
						w.Header().Set("Cache-Control", "no-cache, must-revalidate")
					}
				}
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		serveIndex(w, r)
	})
}

func (s *Server) buildExistingTrackMap(sourceID string) map[string]model.Track {
	prevTracks := s.Store.ListTracks(model.TrackQuery{SourceID: sourceID})
	existing := make(map[string]model.Track, len(prevTracks))
	for _, tr := range prevTracks {
		if tr.Location != "" {
			existing[tr.Location] = tr
		}
	}
	return existing
}

const scanLogicVersion = "v2"

func sourceScanSignature(src model.Source) string {
	return model.NormalizeAlbumMode(src.AlbumMode) + "|" + model.NormalizeFilenamePattern(src.FilenamePattern) + "|" + scanLogicVersion
}

func (s *Server) scanSingleSource(ctx context.Context, src model.Source, forceFull bool) error {
	s.scanMu.Lock()
	s.scanState.SourceID = src.ID
	s.scanState.SourceName = src.Name
	s.scanState.Phase = "discovering"
	s.scanState.Done = 0
	s.scanState.Total = 0
	s.scanMu.Unlock()

	sigKey := "scan_sig:" + src.ID
	wantSig := sourceScanSignature(src)
	var existing map[string]model.Track
	if !forceFull {
		if prevSig, ok := s.Store.GetMeta(sigKey); ok && prevSig == wantSig {
			existing = s.buildExistingTrackMap(src.ID)
		}
	}
	onProgress := func(done, total int, phase string) {
		s.scanMu.Lock()
		s.scanState.Done = done
		s.scanState.Total = total
		if phase != "" {
			s.scanState.Phase = phase
		}
		s.scanMu.Unlock()
	}

	switch src.Type {
	case model.SourceLocal:
		tracks, err := scanner.ScanLocalDirIncremental(src.ID, src.Path, scanner.ScanOptions{
			AlbumMode:       src.AlbumMode,
			FilenamePattern: src.FilenamePattern,
		}, existing, onProgress)
		if err != nil {
			return fmt.Errorf("%s: %v", src.Name, err)
		}
		s.scanMu.Lock()
		s.scanState.Phase = "saving"
		s.scanMu.Unlock()
		if err := s.Store.SyncSourceTracks(src.ID, tracks); err != nil {
			return fmt.Errorf("%s: save failed: %v", src.Name, err)
		}
		_ = s.Store.SetMeta(sigKey, wantSig)
	case model.SourceWebDAV:
		tracks, err := s.WebDAV.ScanIncremental(ctx, src, existing, onProgress)
		if err != nil {
			return fmt.Errorf("%s: %v", src.Name, err)
		}
		s.scanMu.Lock()
		s.scanState.Phase = "saving"
		s.scanMu.Unlock()
		if err := s.Store.SyncSourceTracks(src.ID, tracks); err != nil {
			return fmt.Errorf("%s: save failed: %v", src.Name, err)
		}
		_ = s.Store.SetMeta(sigKey, wantSig)
	case model.SourceSubsonic:
		tracks, err := syncSubsonicSource(ctx, src)
		if err != nil {
			return fmt.Errorf("%s: %v", src.Name, err)
		}
		s.scanMu.Lock()
		s.scanState.Phase = "saving"
		s.scanMu.Unlock()
		if err := s.Store.SyncSourceTracks(src.ID, tracks); err != nil {
			return fmt.Errorf("%s: save failed: %v", src.Name, err)
		}
		_ = s.Store.SetMeta(sigKey, wantSig)
	}
	return nil
}

func (s *Server) beginScanLocked(sourceID, sourceName string) time.Time {
	now := time.Now()
	s.scanning = true
	s.scanState.Running = true
	s.scanState.SourceID = sourceID
	s.scanState.SourceName = sourceName
	s.scanState.Phase = "discovering"
	s.scanState.Done = 0
	s.scanState.Total = 0
	s.scanState.StartedAt = &now
	s.scanState.FinishedAt = nil
	s.scanState.Error = ""
	return now
}

func (s *Server) finishScan(start time.Time, errs []string) model.ScanResult {
	trCount, alCount, arCount, srcCount := s.Store.Counts()
	res := model.ScanResult{
		StartedAt:  start,
		DurationMs: time.Since(start).Milliseconds(),
		Tracks:     trCount,
		Albums:     alCount,
		Artists:    arCount,
		Sources:    srcCount,
		Errors:     errs,
	}
	fin := time.Now()
	resCopy := res
	s.scanMu.Lock()
	s.scanning = false
	s.scanState.Running = false
	s.scanState.Phase = "done"
	s.scanState.FinishedAt = &fin
	s.scanState.LastResult = &resCopy
	if len(errs) > 0 {
		s.scanState.Error = strings.Join(errs, "; ")
	} else {
		s.scanState.Error = ""
	}
	s.scanMu.Unlock()
	s.clearCoverNegativeCache()
	s.invalidateMaintenanceSummaryCache()
	return res
}

// ScanAll scans all enabled local and WebDAV sources incrementally.
func (s *Server) ScanAll(ctx context.Context) (model.ScanResult, error) {
	return s.ScanAllWithForce(ctx, false)
}

// ScanAllWithForce scans all enabled sources, optionally bypassing incremental cache.
func (s *Server) ScanAllWithForce(ctx context.Context, forceFull bool) (model.ScanResult, error) {
	s.scanMu.Lock()
	if s.scanning {
		s.scanMu.Unlock()
		return model.ScanResult{}, errors.New("a library scan is already running")
	}
	start := s.beginScanLocked("", "")
	s.scanMu.Unlock()

	return s.runScanAll(ctx, start, forceFull), nil
}

func (s *Server) runScanAll(ctx context.Context, start time.Time, forceFull bool) model.ScanResult {
	sources := s.Store.ListSources()
	var errs []string
	for _, src := range sources {
		if !src.Enabled {
			continue
		}
		if err := s.scanSingleSource(ctx, src, forceFull); err != nil {
			errs = append(errs, err.Error())
		}
	}
	return s.finishScan(start, errs)
}

// ScanSource scans a single local or WebDAV source incrementally.
func (s *Server) ScanSource(ctx context.Context, sourceID string) (model.ScanResult, error) {
	return s.ScanSourceWithForce(ctx, sourceID, false)
}

// ScanSourceWithForce scans a single source, optionally bypassing incremental cache.
func (s *Server) ScanSourceWithForce(ctx context.Context, sourceID string, forceFull bool) (model.ScanResult, error) {
	src, err := s.Store.GetSource(sourceID)
	if err != nil {
		return model.ScanResult{}, err
	}
	s.scanMu.Lock()
	if s.scanning {
		s.scanMu.Unlock()
		return model.ScanResult{}, errors.New("a library scan is already running")
	}
	start := s.beginScanLocked(src.ID, src.Name)
	s.scanMu.Unlock()

	return s.runScanSource(ctx, src, start, forceFull), nil
}

func (s *Server) runScanSource(ctx context.Context, src model.Source, start time.Time, forceFull bool) model.ScanResult {
	var errs []string
	if err := s.scanSingleSource(ctx, src, forceFull); err != nil {
		errs = append(errs, err.Error())
	}
	return s.finishScan(start, errs)
}

func (s *Server) startAsyncScanAll(forceFull bool) (ScanState, error) {
	s.scanMu.Lock()
	if s.scanning {
		s.scanMu.Unlock()
		return ScanState{}, errors.New("a library scan is already running")
	}
	start := s.beginScanLocked("", "")
	state := s.scanState
	s.scanMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		s.runScanAll(ctx, start, forceFull)
	}()
	return state, nil
}

func (s *Server) startAsyncScanSource(sourceID string, forceFull bool) (ScanState, error) {
	src, err := s.Store.GetSource(sourceID)
	if err != nil {
		return ScanState{}, err
	}
	s.scanMu.Lock()
	if s.scanning {
		s.scanMu.Unlock()
		return ScanState{}, errors.New("a library scan is already running")
	}
	start := s.beginScanLocked(src.ID, src.Name)
	state := s.scanState
	s.scanMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		s.runScanSource(ctx, src, start, forceFull)
	}()
	return state, nil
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

	var offsetSec float64
	rawOffset := strings.TrimSpace(r.FormValue("offset"))
	if rawOffset == "" {
		rawOffset = strings.TrimSpace(r.FormValue("timeOffset"))
	}
	if rawOffset != "" {
		if v, err := strconv.ParseFloat(rawOffset, 64); err == nil && v > 0 {
			offsetSec = v
		}
	}

	if dl := r.FormValue("download"); dl == "1" || strings.EqualFold(dl, "true") {
		fn := buildDownloadFilename(tr, spec, needTranscode)
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(fn))
	}

	if needTranscode && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		if tr.SourceType == model.SourceWebDAV {
			src, err := s.Store.GetSource(tr.SourceID)
			if err != nil {
				http.Error(w, "source not found", http.StatusNotFound)
				return
			}
			openSrc := func() (io.ReadCloser, error) {
				return s.WebDAV.OpenStream(r.Context(), tr.Location, src)
			}
			if err := transcode.StreamReaderCached(r.Context(), w, r, s.TranscodeCache, tr.ID, s.Cfg.FFmpegPath, openSrc, spec, offsetSec); err != nil {
				http.Error(w, fmt.Sprintf("transcode error: %v", err), http.StatusBadGateway)
			}
			return
		}
		if tr.SourceType == model.SourceSubsonic {
			src, err := s.Store.GetSource(tr.SourceID)
			if err != nil {
				http.Error(w, "source not found", http.StatusNotFound)
				return
			}
			openSrc := func() (io.ReadCloser, error) {
				return openSubsonicStream(r.Context(), tr, src)
			}
			if err := transcode.StreamReaderCached(r.Context(), w, r, s.TranscodeCache, tr.ID, s.Cfg.FFmpegPath, openSrc, spec, offsetSec); err != nil {
				http.Error(w, fmt.Sprintf("transcode error: %v", err), http.StatusBadGateway)
			}
			return
		}
		if off, isID3MP4 := scanner.ID3MP4Offset(tr.Location); isID3MP4 {
			// ID3v2-prefixed MP4: feed the MP4 portion (after the tag) to FFmpeg.
			openSrc := func() (io.ReadCloser, error) {
				f, err := os.Open(tr.Location)
				if err != nil {
					return nil, err
				}
				st, err := f.Stat()
				if err != nil {
					_ = f.Close()
					return nil, err
				}
				return &sectionReadCloser{SectionReader: io.NewSectionReader(f, off, st.Size()-off), closer: f}, nil
			}
			if err := transcode.StreamReaderCached(r.Context(), w, r, s.TranscodeCache, tr.ID, s.Cfg.FFmpegPath, openSrc, spec, offsetSec); err != nil {
				http.Error(w, fmt.Sprintf("transcode error: %v", err), http.StatusInternalServerError)
			}
			return
		}
		if err := transcode.StreamLocalCached(r.Context(), w, r, s.TranscodeCache, tr.ID, s.Cfg.FFmpegPath, tr.Location, spec, offsetSec); err != nil {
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
	if tr.SourceType == model.SourceSubsonic {
		src, err := s.Store.GetSource(tr.SourceID)
		if err != nil {
			http.Error(w, "source not found", http.StatusNotFound)
			return
		}
		if err := streamSubsonicTrack(w, r, tr, src); err != nil {
			http.Error(w, fmt.Sprintf("subsonic stream error: %v", err), http.StatusBadGateway)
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

type sectionReadCloser struct {
	*io.SectionReader
	closer io.Closer
}

func (s *sectionReadCloser) Close() error {
	if s.closer != nil {
		return s.closer.Close()
	}
	return nil
}

const coverNegTTL = 5 * time.Minute

func coverCacheKeyHash(trackID string) string {
	sum := sha256.Sum256([]byte(trackID))
	return hex.EncodeToString(sum[:])
}

func coverExtFromMIME(mimeType string) string {
	low := strings.ToLower(strings.TrimSpace(mimeType))
	switch {
	case strings.Contains(low, "png"):
		return ".png"
	case strings.Contains(low, "webp"):
		return ".webp"
	case strings.Contains(low, "gif"):
		return ".gif"
	default:
		return ".jpg"
	}
}

func (s *Server) coverCacheDir() string {
	if strings.TrimSpace(s.Cfg.DataDir) == "" {
		return ""
	}
	return filepath.Join(s.Cfg.DataDir, "cover_cache")
}

func (s *Server) findCachedCoverFile(trackID string) (string, bool) {
	dir := s.coverCacheDir()
	if dir == "" || trackID == "" {
		return "", false
	}
	hash := coverCacheKeyHash(trackID)
	for _, ext := range []string{".jpg", ".png", ".webp", ".gif"} {
		p := filepath.Join(dir, hash+ext)
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 {
			return p, true
		}
	}
	return "", false
}

// SaveTrackCoverToCache stores raw cover bytes under <DATA_DIR>/cover_cache/<sha256>.<ext>
// and clears any negative-hit entry for trackID.
func (s *Server) SaveTrackCoverToCache(trackID string, data []byte, mimeType string) (string, error) {
	if len(data) == 0 || trackID == "" {
		return "", errors.New("empty cover data")
	}
	dir := s.coverCacheDir()
	if dir == "" {
		return "", nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if mimeType == "" {
		mimeType = http.DetectContentType(data)
	}
	ext := coverExtFromMIME(mimeType)
	finalPath := filepath.Join(dir, coverCacheKeyHash(trackID)+ext)
	tmpFile, err := os.CreateTemp(dir, ".cover-*.tmp")
	if err != nil {
		return "", err
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	_ = os.Chmod(tmpPath, 0o644)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	s.coverMu.Lock()
	delete(s.coverNeg, trackID)
	s.coverMu.Unlock()
	return finalPath, nil
}

func (s *Server) isCoverNegativeHit(trackID string) bool {
	s.coverMu.Lock()
	defer s.coverMu.Unlock()
	if s.coverNeg == nil {
		return false
	}
	exp, ok := s.coverNeg[trackID]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(s.coverNeg, trackID)
		return false
	}
	return true
}

func (s *Server) markCoverNegativeHit(trackID string) {
	if trackID == "" {
		return
	}
	s.coverMu.Lock()
	defer s.coverMu.Unlock()
	if s.coverNeg == nil {
		s.coverNeg = make(map[string]time.Time)
	}
	if len(s.coverNeg) > 8192 {
		now := time.Now()
		for k, exp := range s.coverNeg {
			if now.After(exp) {
				delete(s.coverNeg, k)
			}
		}
	}
	s.coverNeg[trackID] = time.Now().Add(coverNegTTL)
}

func (s *Server) clearCoverNegativeCache() {
	s.coverMu.Lock()
	s.coverNeg = make(map[string]time.Time)
	s.coverMu.Unlock()
}

func (s *Server) invalidateCoverCache(trackID string) {
	if trackID == "" {
		return
	}
	s.coverMu.Lock()
	delete(s.coverNeg, trackID)
	s.coverMu.Unlock()

	dir := s.coverCacheDir()
	if dir == "" {
		return
	}
	hash := coverCacheKeyHash(trackID)
	if matches, err := filepath.Glob(filepath.Join(dir, hash+"*")); err == nil {
		for _, m := range matches {
			_ = os.Remove(m)
		}
	}
}

func parseRequestedCoverSize(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return 0
	}
	if v < 64 {
		return 64
	}
	if v > 1200 {
		return 1200
	}
	return v
}

// resizeBilinear scales src to dstW x dstH using pure-Go bilinear interpolation.
func resizeBilinear(src image.Image, dstW, dstH int) *image.RGBA {
	sb := src.Bounds()
	srcW := sb.Dx()
	srcH := sb.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	if srcW <= 0 || srcH <= 0 || dstW <= 0 || dstH <= 0 {
		return dst
	}
	xRatio := float64(srcW) / float64(dstW)
	yRatio := float64(srcH) / float64(dstH)
	for y := 0; y < dstH; y++ {
		sy := (float64(y)+0.5)*yRatio - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(sy)
		y1 := y0 + 1
		if y1 >= srcH {
			y1 = srcH - 1
		}
		fy := sy - float64(y0)
		for x := 0; x < dstW; x++ {
			sx := (float64(x)+0.5)*xRatio - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(sx)
			x1 := x0 + 1
			if x1 >= srcW {
				x1 = srcW - 1
			}
			fx := sx - float64(x0)

			r00, g00, b00, a00 := src.At(sb.Min.X+x0, sb.Min.Y+y0).RGBA()
			r10, g10, b10, a10 := src.At(sb.Min.X+x1, sb.Min.Y+y0).RGBA()
			r01, g01, b01, a01 := src.At(sb.Min.X+x0, sb.Min.Y+y1).RGBA()
			r11, g11, b11, a11 := src.At(sb.Min.X+x1, sb.Min.Y+y1).RGBA()

			w00 := (1 - fx) * (1 - fy)
			w10 := fx * (1 - fy)
			w01 := (1 - fx) * fy
			w11 := fx * fy

			r := uint8((float64(r00)*w00 + float64(r10)*w10 + float64(r01)*w01 + float64(r11)*w11) / 257.0)
			g := uint8((float64(g00)*w00 + float64(g10)*w10 + float64(g01)*w01 + float64(g11)*w11) / 257.0)
			b := uint8((float64(b00)*w00 + float64(b10)*w10 + float64(b01)*w01 + float64(b11)*w11) / 257.0)
			a := uint8((float64(a00)*w00 + float64(a10)*w10 + float64(a01)*w01 + float64(a11)*w11) / 257.0)

			dst.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: a})
		}
	}
	return dst
}

func resizeCoverJPEG(raw []byte, maxDim int) ([]byte, bool) {
	if maxDim <= 0 || len(raw) == 0 {
		return nil, false
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, false
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, false
	}
	if w <= maxDim && h <= maxDim {
		return nil, false
	}
	var dstW, dstH int
	if w >= h {
		dstW = maxDim
		dstH = int(float64(h) * float64(maxDim) / float64(w))
	} else {
		dstH = maxDim
		dstW = int(float64(w) * float64(maxDim) / float64(h))
	}
	if dstW < 1 {
		dstW = 1
	}
	if dstH < 1 {
		dstH = 1
	}
	scaled := resizeBilinear(img, dstW, dstH)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, scaled, &jpeg.Options{Quality: 85}); err != nil {
		return nil, false
	}
	return out.Bytes(), true
}

func serveCoverFileWithETag(w http.ResponseWriter, r *http.Request, filePath string) bool {
	info, err := os.Stat(filePath)
	if err != nil || info.IsDir() {
		return false
	}
	etag := fmt.Sprintf(`"%s-%d-%d"`, filepath.Base(filePath), info.Size(), info.ModTime().Unix())
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=604800, stale-while-revalidate=2592000")
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && inm == etag {
		w.WriteHeader(http.StatusNotModified)
		return true
	}
	http.ServeFile(w, r, filePath)
	return true
}

func (s *Server) serveCoverPathOrBytes(w http.ResponseWriter, r *http.Request, trackID, origPath string, rawBytes []byte, mimeType string, reqSize int) bool {
	dir := s.coverCacheDir()
	hash := coverCacheKeyHash(trackID)

	if reqSize > 0 {
		if dir != "" && trackID != "" {
			resizedPath := filepath.Join(dir, fmt.Sprintf("%s_%d.jpg", hash, reqSize))
			if serveCoverFileWithETag(w, r, resizedPath) {
				return true
			}
			srcBytes := rawBytes
			if len(srcBytes) == 0 && origPath != "" {
				srcBytes, _ = os.ReadFile(origPath)
			}
			if resized, ok := resizeCoverJPEG(srcBytes, reqSize); ok {
				if err := os.MkdirAll(dir, 0o755); err == nil {
					if tmpFile, err := os.CreateTemp(dir, ".thumb-*.tmp"); err == nil {
						tmpPath := tmpFile.Name()
						_, wErr := tmpFile.Write(resized)
						cErr := tmpFile.Close()
						if wErr == nil && cErr == nil {
							_ = os.Chmod(tmpPath, 0o644)
							if os.Rename(tmpPath, resizedPath) == nil {
								return serveCoverFileWithETag(w, r, resizedPath)
							}
						}
						_ = os.Remove(tmpPath)
					}
				}
				w.Header().Set("Content-Type", "image/jpeg")
				w.Header().Set("Cache-Control", "private, max-age=604800, stale-while-revalidate=2592000")
				w.WriteHeader(http.StatusOK)
				if r.Method != http.MethodHead {
					_, _ = w.Write(resized)
				}
				return true
			}
		} else {
			srcBytes := rawBytes
			if len(srcBytes) == 0 && origPath != "" {
				srcBytes, _ = os.ReadFile(origPath)
			}
			if resized, ok := resizeCoverJPEG(srcBytes, reqSize); ok {
				w.Header().Set("Content-Type", "image/jpeg")
				w.Header().Set("Cache-Control", "private, max-age=604800, stale-while-revalidate=2592000")
				w.WriteHeader(http.StatusOK)
				if r.Method != http.MethodHead {
					_, _ = w.Write(resized)
				}
				return true
			}
		}
	}

	if origPath != "" {
		return serveCoverFileWithETag(w, r, origPath)
	}
	if len(rawBytes) > 0 {
		if mimeType == "" {
			mimeType = http.DetectContentType(rawBytes)
		}
		sum := sha256.Sum256(rawBytes)
		etag := fmt.Sprintf(`"%s"`, hex.EncodeToString(sum[:8]))
		w.Header().Set("ETag", etag)
		w.Header().Set("Content-Type", mimeType)
		w.Header().Set("Cache-Control", "private, max-age=604800, stale-while-revalidate=2592000")
		if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && inm == etag {
			w.WriteHeader(http.StatusNotModified)
			return true
		}
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(rawBytes)
		}
		return true
	}
	return false
}

// resolveTrackCover resolves a track's cover via disk cache, local/WebDAV sidecar, or embedded art,
// using per-track singleflight deduplication and a negative-hit TTL map.
func (s *Server) resolveTrackCover(ctx context.Context, target model.Track) (string, []byte, string, bool) {
	// Fast path: disk cache hit
	if cachedPath, ok := s.findCachedCoverFile(target.ID); ok {
		return cachedPath, nil, "", true
	}
	// Fast path: negative-hit TTL (avoid repeatedly probing coverless WebDAV tracks)
	if s.isCoverNegativeHit(target.ID) {
		return "", nil, "", false
	}

	// Singleflight deduplication per track ID
	s.coverMu.Lock()
	if s.coverFlights == nil {
		s.coverFlights = make(map[string]*coverFlight)
	}
	if fl, inFlight := s.coverFlights[target.ID]; inFlight {
		s.coverMu.Unlock()
		fl.wg.Wait()
		return fl.path, fl.data, fl.mime, fl.ok
	}
	fl := &coverFlight{}
	fl.wg.Add(1)
	s.coverFlights[target.ID] = fl
	s.coverMu.Unlock()

	defer func() {
		s.coverMu.Lock()
		delete(s.coverFlights, target.ID)
		s.coverMu.Unlock()
		fl.wg.Done()
	}()

	// Re-check disk cache under flight leadership
	if cachedPath, ok := s.findCachedCoverFile(target.ID); ok {
		fl.path, fl.ok = cachedPath, true
		return fl.path, nil, "", true
	}

	var imgData []byte
	var mimeType string
	var localSidecar string

	// 1. Sidecar or custom cover file (local path or WebDAV URL)
	if target.CoverPath != "" {
		isRemoteURL := strings.HasPrefix(target.CoverPath, "http://") || strings.HasPrefix(target.CoverPath, "https://")
		if isRemoteURL && target.SourceType == model.SourceWebDAV {
			if src, err := s.Store.GetSource(target.SourceID); err == nil {
				if rc, err := s.WebDAV.OpenStream(ctx, target.CoverPath, src); err == nil {
					data, rerr := io.ReadAll(io.LimitReader(rc, 10*1024*1024))
					_ = rc.Close()
					if rerr == nil && len(data) > 0 {
						imgData = data
						mimeType = mime.TypeByExtension(strings.ToLower(filepath.Ext(target.CoverPath)))
						if mimeType == "" {
							mimeType = http.DetectContentType(data)
						}
					}
				}
			}
		} else if info, err := os.Stat(target.CoverPath); err == nil && !info.IsDir() {
			localSidecar = target.CoverPath
		}
	}

	// 2. Embedded cover art inside local audio file
	if localSidecar == "" && len(imgData) == 0 && target.SourceType == model.SourceLocal && target.Location != "" {
		if data, mt, ok := scanner.ExtractEmbeddedCover(target.Location); ok && len(data) > 0 {
			imgData = data
			mimeType = mt
		}
	}

	// 3. Embedded cover art inside WebDAV audio file via HTTP Range
	if localSidecar == "" && len(imgData) == 0 && target.SourceType == model.SourceWebDAV && target.Location != "" {
		if src, err := s.Store.GetSource(target.SourceID); err == nil {
			if data, mt, ok := s.WebDAV.FetchEmbeddedCover(ctx, target.Location, src, filepath.Ext(target.Location)); ok && len(data) > 0 {
				imgData = data
				mimeType = mt
			}
		}
	}

	if localSidecar != "" {
		fl.path = localSidecar
		fl.ok = true
		return fl.path, nil, "", true
	}
	if len(imgData) > 0 {
		if savedPath, err := s.SaveTrackCoverToCache(target.ID, imgData, mimeType); err == nil && savedPath != "" {
			fl.path = savedPath
			fl.data = imgData
			fl.mime = mimeType
			fl.ok = true
			return fl.path, fl.data, fl.mime, true
		}
		fl.data = imgData
		fl.mime = mimeType
		fl.ok = true
		return "", fl.data, fl.mime, true
	}

	s.markCoverNegativeHit(target.ID)
	return "", nil, "", false
}

// ServeCover writes sidecar cover, embedded cover art (APIC/PICTURE/covr), or an SVG placeholder.
func (s *Server) ServeCover(w http.ResponseWriter, r *http.Request, id string) {
	if id == "" {
		s.writePlaceholderCover(w, "Auralis", "")
		return
	}
	reqSize := parseRequestedCoverSize(r.FormValue("size"))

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

	for _, cand := range candidates {
		if strings.HasPrefix(cand.CoverPath, "subsonic:") {
			coverID := strings.TrimPrefix(cand.CoverPath, "subsonic:")
			if coverID != "" {
				if src, err := s.Store.GetSource(cand.SourceID); err == nil {
					if serveSubsonicCover(w, r, coverID, src) {
						return
					}
				}
			}
		}
		path, data, mt, ok := s.resolveTrackCover(r.Context(), cand)
		if ok && s.serveCoverPathOrBytes(w, r, cand.ID, path, data, mt, reqSize) {
			return
		}
	}

	s.writePlaceholderCover(w, candidates[0].Album, candidates[0].Artist)
}

var (
	neteaseLyricsHTTPClient = &http.Client{Timeout: 6 * time.Second}
	neteaseLyricsFetcher    = lyrics.FetchNetEaseLyrics
)

// lyricsCacheKeyForTrack derives a stable cache filename key. For ephemeral online
// lx: tokens, it hashes the canonical "artist|title" key so repeated searches do
// not create duplicate cache files.
func lyricsCacheKeyForTrack(tr model.Track) string {
	id := strings.TrimSpace(tr.ID)
	if strings.HasPrefix(id, "lx:") || tr.SourceType == model.SourceOnline {
		ck := store.CanonicalTrackKey(tr.Artist, tr.Title)
		if ck != "" {
			sum := sha256.Sum256([]byte(ck))
			return "online-" + hex.EncodeToString(sum[:12])
		}
	}
	return id
}

func isChineseTrackMeta(title, artist string) bool {
	hasHan := false
	for _, r := range title + " " + artist {
		if (r >= 0x3040 && r <= 0x30ff) || unicode.Is(unicode.Hangul, r) {
			return false
		}
		if unicode.Is(unicode.Han, r) {
			hasHan = true
		}
	}
	return hasHan
}

// fetchOnlineLyrics queries NetEase (lv=1&tv=1) and LrcLib with language-aware priority:
// - Chinese/CJK tracks: NetEase Simplified first, falling back to LrcLib.
// - Foreign tracks (EN/JP/KR): NetEase bilingual (lv=1&tv=1) or LrcLib fallback.
func (s *Server) fetchOnlineLyrics(ctx context.Context, tr model.Track) (string, string) {
	if strings.TrimSpace(tr.Title) == "" {
		return "", ""
	}
	tryNetEase := func() (string, bool) {
		if neteaseLyricsFetcher == nil {
			return "", false
		}
		nctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		raw, err := neteaseLyricsFetcher(nctx, neteaseLyricsHTTPClient, tr.Title, tr.Artist, tr.Album, tr.Duration)
		if err == nil && strings.TrimSpace(raw) != "" {
			return raw, true
		}
		return "", false
	}
	tryScraper := func() (string, string, bool) {
		if s.Scraper == nil {
			return "", "", false
		}
		fetched, srcName, err := s.Scraper.Fetch(ctx, tr)
		if err == nil && strings.TrimSpace(fetched) != "" {
			if srcName == "" {
				srcName = "lrclib"
			}
			return fetched, srcName, true
		}
		return "", "", false
	}

	if isChineseTrackMeta(tr.Title, tr.Artist) {
		if raw, ok := tryNetEase(); ok {
			return raw, "netease"
		}
		if raw, src, ok := tryScraper(); ok {
			return raw, src
		}
		return "", ""
	}

	// Foreign / JP / KR tracks: prefer NetEase bilingual synced lyrics when available,
	// falling back to LrcLib.
	neRaw, neOK := tryNetEase()
	if neOK {
		neParsed := scanner.ParseLRC(neRaw)
		if neParsed.Synced && len(neParsed.Lines) >= 2 {
			return neRaw, "netease"
		}
	}
	if raw, src, ok := tryScraper(); ok {
		return raw, src
	}
	if neOK {
		return neRaw, "netease"
	}
	return "", ""
}

func applyLyricsScript(res model.LyricsResponse, script string) model.LyricsResponse {
	if strings.EqualFold(strings.TrimSpace(script), "orig") || strings.TrimSpace(res.Raw) == "" {
		return res
	}
	converted := store.ConvertLyricsToSimplified(res.Raw)
	if converted == res.Raw {
		return res
	}
	parsed := scanner.ParseLRC(converted)
	parsed.TrackID = res.TrackID
	parsed.Source = res.Source
	if parsed.Lines == nil {
		parsed.Lines = []model.LyricLine{}
	}
	return parsed
}

func previewLyricSnippet(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	parts := make([]string, 0, 3)
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		clean := strings.TrimSpace(lrcTimePrefixRe.ReplaceAllString(ln, ""))
		if clean == "" || strings.HasPrefix(clean, "[") {
			continue
		}
		parts = append(parts, clean)
		if len(parts) >= 3 {
			break
		}
	}
	joined := strings.Join(parts, " / ")
	runes := []rune(joined)
	if len(runes) > 120 {
		return string(runes[:120]) + "…"
	}
	return joined
}

// ResolveLyrics resolves lyrics for a track from sidecar file -> embedded audio tags -> local cache/custom -> optional online scraper.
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

	// 2. Embedded lyrics inside audio file (ID3v2 USLT/ULT, FLAC/Ogg VorbisComment, MP4 ©lyr)
	if raw == "" && tr.Location != "" {
		if tr.SourceType == model.SourceLocal {
			if text, ok := scanner.ExtractEmbeddedLyrics(tr.Location); ok && strings.TrimSpace(text) != "" {
				raw = text
				source = "embedded"
			}
		} else if tr.SourceType == model.SourceWebDAV && s.WebDAV != nil {
			if src, err := s.Store.GetSource(tr.SourceID); err == nil {
				if text, ok := s.extractWebDAVEmbeddedLyrics(ctx, tr.Location, src, tr.Suffix); ok && strings.TrimSpace(text) != "" {
					raw = text
					source = "embedded"
				}
			}
		}
	}

	// 3. Cached/custom .lrc in DATA_DIR/lyrics_cache (canonical key for online lx: tracks)
	cacheKey := lyricsCacheKeyForTrack(tr)
	if raw == "" {
		if cached, ok := lyrics.ReadCached(s.Cfg.DataDir, cacheKey); ok {
			raw = cached
			source = "cache"
		} else if cacheKey != tr.ID {
			if cached, ok := lyrics.ReadCached(s.Cfg.DataDir, tr.ID); ok {
				raw = cached
				source = "cache"
			}
		}
	}

	// 4. Optional online NetEase + LrcLib scraper with non-destructive original cache writeback
	if raw == "" && allowScrape {
		if fetched, srcName := s.fetchOnlineLyrics(ctx, tr); strings.TrimSpace(fetched) != "" {
			raw = fetched
			source = srcName
			cacheTr := tr
			cacheTr.ID = cacheKey
			_ = lyrics.WriteCache(s.Cfg.DataDir, cacheTr, fetched)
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

func (s *Server) extractWebDAVEmbeddedLyrics(ctx context.Context, targetURL string, src model.Source, suffix string) (string, bool) {
	if s.WebDAV == nil || s.WebDAV.HTTPClient == nil {
		return "", false
	}
	const maxHead = 512 * 1024
	tctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", maxHead-1))
	if src.Username != "" || src.Password != "" {
		req.SetBasicAuth(src.Username, src.Password)
	}
	resp, err := s.WebDAV.HTTPClient.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxHead))
	if err != nil && len(data) == 0 {
		return "", false
	}
	ext := suffix
	if ext == "" {
		ext = filepath.Ext(targetURL)
	}
	return scanner.ExtractEmbeddedLyricsFromBytes(ext, data)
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

func (s *Server) buildHealthPayload() map[string]any {
	tracks, albums, artists, sources := s.Store.Counts()
	return map[string]any{
		"status":      "ok",
		"version":     s.Cfg.Version,
		"storeDriver": s.Cfg.StoreDriver,
		"trackCount":  tracks,
		"albumCount":  albums,
		"artistCount": artists,
		"sourceCount": sources,
		"timestamp":   time.Now().UTC().Format(time.RFC3339),
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, s.buildHealthPayload())
}

func (s *Server) handleScan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	asyncParam := strings.TrimSpace(r.URL.Query().Get("async"))
	forceParam := strings.TrimSpace(r.URL.Query().Get("force"))
	forceFull := forceParam == "1" || strings.EqualFold(forceParam, "true")
	if asyncParam == "1" || strings.EqualFold(asyncParam, "true") {
		state, err := s.startAsyncScanAll(forceFull)
		if err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusAccepted, state)
		return
	}
	res, err := s.ScanAllWithForce(r.Context(), forceFull)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleScanStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, s.GetScanState())
}

func (s *Server) handleDuplicates(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	groups := s.Store.ListDuplicateTracks()
	if groups == nil {
		groups = [][]model.Track{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": groups})
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rangeKey := r.URL.Query().Get("range")
	stats := s.Store.GetListeningStats(s.currentUsername(r), rangeKey)
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) handleBackupExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tmpDir, err := os.MkdirTemp("", "auralis-backup-*")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create temp backup dir"})
		return
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	filename := fmt.Sprintf("auralis-backup-%s.db", time.Now().Format("20060102"))
	tmpPath := filepath.Join(tmpDir, filename)
	if err := s.Store.BackupToFile(tmpPath); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "backup failed: " + err.Error()})
		return
	}
	f, err := os.Open(tmpPath)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read backup file"})
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	if fi, err := f.Stat(); err == nil {
		w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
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

// handleTracksBatch handles POST /api/tracks/batch for instant session hydration.
func (s *Server) handleTracksBatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	if len(body.IDs) > 500 {
		body.IDs = body.IDs[:500]
	}
	tracks := make([]model.Track, 0, len(body.IDs))
	for _, rawID := range body.IDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if tr, err := s.Store.GetTrack(id); err == nil {
			tracks = append(tracks, tr)
		}
	}
	tracks = s.annotateStarred(s.currentUsername(r), tracks)
	writeJSON(w, http.StatusOK, map[string]any{
		"tracks": tracks,
	})
}

// SimilarTracks computes up to limit similar tracks for seedID using artist, genre, album,
// co-starred, and co-playlisted signals.
func (s *Server) SimilarTracks(username, seedID string, limit int, exclude map[string]bool) ([]model.Track, error) {
	seed, err := s.Store.GetTrack(seedID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 25
	}
	if limit > 50 {
		limit = 50
	}

	excl := make(map[string]bool, len(exclude)+1)
	for k, v := range exclude {
		if v {
			excl[k] = true
		}
	}
	excl[seed.ID] = true

	// Build co-playlisted set
	coPlaylist := make(map[string]bool)
	for _, pl := range s.Store.ListPlaylists() {
		hasSeed := false
		for _, tid := range pl.TrackIDs {
			if tid == seed.ID {
				hasSeed = true
				break
			}
		}
		if hasSeed {
			for _, tid := range pl.TrackIDs {
				if tid != seed.ID {
					coPlaylist[tid] = true
				}
			}
		}
	}

	// Build co-starred set
	coStarred := make(map[string]bool)
	if s.Store.IsTrackStarred(username, seed.ID) {
		for _, st := range s.Store.ListStarredTracks(username) {
			if st.ID != seed.ID {
				coStarred[st.ID] = true
			}
		}
	}

	all := s.Store.ListTracks(model.TrackQuery{})
	type scoredTrack struct {
		tr    model.Track
		score int
		tie   int
	}
	scored := make([]scoredTrack, 0, len(all))
	seedGenre := strings.ToLower(strings.TrimSpace(seed.Genre))
	seedArtist := strings.ToLower(strings.TrimSpace(seed.Artist))

	for _, tr := range all {
		if excl[tr.ID] || tr.Unavailable {
			continue
		}
		sc := 0
		if (seed.ArtistID != "" && tr.ArtistID == seed.ArtistID) ||
			(seedArtist != "" && strings.EqualFold(strings.TrimSpace(tr.Artist), seedArtist)) {
			sc += 50
		}
		if seedGenre != "" && strings.EqualFold(strings.TrimSpace(tr.Genre), seedGenre) {
			sc += 30
		}
		if seed.AlbumID != "" && tr.AlbumID == seed.AlbumID {
			sc += 20
		}
		if coPlaylist[tr.ID] {
			sc += 35
		}
		if coStarred[tr.ID] {
			sc += 25
		}
		if seed.Year > 0 && tr.Year > 0 {
			diff := seed.Year - tr.Year
			if diff < 0 {
				diff = -diff
			}
			if diff <= 5 {
				sc += 10
			}
		}
		scored = append(scored, scoredTrack{
			tr:    tr,
			score: sc,
			tie:   hashHue(seed.ID + "|" + tr.ID),
		})
	}

	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		if scored[i].tie != scored[j].tie {
			return scored[i].tie < scored[j].tie
		}
		return scored[i].tr.ID < scored[j].tr.ID
	})

	if len(scored) > limit {
		scored = scored[:limit]
	}
	out := make([]model.Track, 0, len(scored))
	for _, item := range scored {
		out = append(out, item.tr)
	}
	return s.annotateStarred(username, out), nil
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

	if len(parts) == 2 && parts[1] == "identify" {
		s.handleIdentifyTrack(w, r, id)
		return
	}
	if len(parts) == 2 && parts[1] == "replaygain" {
		s.handleReplayGain(w, r, id)
		return
	}
	if len(parts) == 2 && parts[1] == "audio-lock" {
		s.handleTrackAudioLock(w, r, id)
		return
	}
	if len(parts) == 2 && parts[1] == "analyze-quality" {
		s.handleTrackAnalyzeQuality(w, r, id)
		return
	}

	// GET /api/tracks/{id}/similar
	if len(parts) == 2 && parts[1] == "similar" {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 {
			limit = 25
		}
		exclude := make(map[string]bool)
		for _, raw := range r.URL.Query()["exclude"] {
			for _, item := range strings.Split(raw, ",") {
				if trimmed := strings.TrimSpace(item); trimmed != "" {
					exclude[trimmed] = true
				}
			}
		}
		tracks, err := s.SimilarTracks(user, id, limit, exclude)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "track not found"})
			return
		}
		if tracks == nil {
			tracks = []model.Track{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"tracks": tracks})
		return
	}

	// PUT /api/tracks/{id}/cover (admin only)
	if len(parts) == 2 && parts[1] == "cover" {
		if r.Method != http.MethodPut && r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !s.ensureAdmin(w, r) {
			return
		}
		tr, err := s.Store.GetTrack(id)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "track not found"})
			return
		}
		const maxCoverUpload = 8 << 20 // 8 MiB
		var imgData []byte
		applyToAlbumRaw := strings.TrimSpace(r.URL.Query().Get("applyToAlbum"))
		ctHeader := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if strings.HasPrefix(ctHeader, "multipart/form-data") {
			r.Body = http.MaxBytesReader(w, r.Body, maxCoverUpload+128*1024)
			if err := r.ParseMultipartForm(maxCoverUpload); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid multipart upload or file exceeds 8 MiB"})
				return
			}
			defer func() {
				if r.MultipartForm != nil {
					_ = r.MultipartForm.RemoveAll()
				}
			}()
			if v := strings.TrimSpace(r.FormValue("applyToAlbum")); v != "" {
				applyToAlbumRaw = v
			}
			f, _, err := r.FormFile("file")
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing 'file' form field"})
				return
			}
			defer f.Close()
			data, err := io.ReadAll(io.LimitReader(f, maxCoverUpload+1))
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read uploaded file"})
				return
			}
			imgData = data
		} else {
			data, err := io.ReadAll(io.LimitReader(r.Body, maxCoverUpload+1))
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read image body"})
				return
			}
			imgData = data
		}
		if len(imgData) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "empty cover image"})
			return
		}
		if len(imgData) > maxCoverUpload {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "cover image exceeds 8 MiB limit"})
			return
		}
		ext, ok := detectCoverImageExt(imgData)
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported image format; use JPEG, PNG, or WebP"})
			return
		}
		finalPath, err := s.saveCustomCoverFile(id, imgData, ext)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if _, err := s.Store.SaveTrackOverride(model.TrackOverride{
			TrackID:   id,
			CoverPath: &finalPath,
		}); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		s.invalidateCoverCache(id)
		updatedCount := 1
		applyToAlbum := applyToAlbumRaw == "1" || strings.EqualFold(applyToAlbumRaw, "true")
		if applyToAlbum && strings.TrimSpace(tr.AlbumID) != "" {
			albumTracks := s.Store.ListTracks(model.TrackQuery{AlbumID: tr.AlbumID})
			for _, at := range albumTracks {
				if at.ID == "" || at.ID == id {
					continue
				}
				p := finalPath
				if _, err := s.Store.SaveTrackOverride(model.TrackOverride{
					TrackID:   at.ID,
					CoverPath: &p,
				}); err == nil {
					s.invalidateCoverCache(at.ID)
					updatedCount++
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"updatedCount": updatedCount,
		})
		return
	}

	if len(parts) == 2 && parts[1] == "cover-candidates" {
		s.handleTrackCoverCandidates(w, r, id)
		return
	}

	if len(parts) == 2 && parts[1] == "cover-url" {
		s.handleTrackCoverURL(w, r, id)
		return
	}

	if len(parts) == 2 && parts[1] == "enrich" {
		s.handleTrackEnrich(w, r, id)
		return
	}

	if len(parts) > 1 {
		http.NotFound(w, r)
		return
	}

	switch r.Method {
	case http.MethodGet:
		tr, err := s.Store.GetTrack(id)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "track not found"})
			return
		}
		tr.Starred = s.Store.IsTrackStarred(user, tr.ID)
		writeJSON(w, http.StatusOK, tr)
	case http.MethodPatch:
		if !s.ensureAdmin(w, r) {
			return
		}
		var body struct {
			Title       *string `json:"title"`
			Artist      *string `json:"artist"`
			Album       *string `json:"album"`
			AlbumArtist *string `json:"albumArtist"`
			Genre       *string `json:"genre"`
			Year        *int    `json:"year"`
			TrackNumber *int    `json:"trackNumber"`
			DiscNumber  *int    `json:"discNumber"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
			return
		}
		updated, err := s.Store.SaveTrackOverride(model.TrackOverride{
			TrackID:     id,
			Title:       body.Title,
			Artist:      body.Artist,
			Album:       body.Album,
			AlbumArtist: body.AlbumArtist,
			Genre:       body.Genre,
			Year:        body.Year,
			TrackNumber: body.TrackNumber,
			DiscNumber:  body.DiscNumber,
		})
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "track not found"})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		updated.Starred = s.Store.IsTrackStarred(user, updated.ID)
		writeJSON(w, http.StatusOK, updated)
	case http.MethodDelete:
		if !s.ensureAdmin(w, r) {
			return
		}
		tr, err := s.Store.GetTrack(id)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "track not found"})
			return
		}
		if err := s.Store.DeleteTrack(id); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		s.invalidateCoverCache(id)
		s.invalidateMaintenanceSummaryCache()
		delFile := strings.TrimSpace(r.URL.Query().Get("deleteFile"))
		fileDeleted := false
		if delFile == "1" || strings.EqualFold(delFile, "true") {
			if tr.SourceType == model.SourceLocal && tr.Location != "" {
				if err := os.Remove(tr.Location); err == nil {
					fileDeleted = true
				}
			} else if tr.SourceType == model.SourceWebDAV && tr.Location != "" && s.WebDAV != nil {
				if src, err := s.Store.GetSource(tr.SourceID); err == nil {
					if err := s.WebDAV.DeleteFile(r.Context(), tr.Location, src); err == nil {
						fileDeleted = true
					}
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": id, "fileDeleted": fileDeleted})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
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

	library := s.Store.ListTracks(model.TrackQuery{})
	var lossless, recentAdded, unplayed []model.Track
	cutoff := time.Now().Add(-30 * 24 * time.Hour)
	for _, tr := range library {
		if tr.Unavailable {
			continue
		}
		if store.IsLosslessTrack(tr) {
			lossless = append(lossless, tr)
		}
		if !tr.AddedAt.IsZero() && tr.AddedAt.After(cutoff) {
			recentAdded = append(recentAdded, tr)
		}
		if tr.PlayCount == 0 {
			unplayed = append(unplayed, tr)
		}
	}
	if len(lossless) > 200 {
		lossless = lossless[:200]
	}
	if len(recentAdded) > 200 {
		recentAdded = recentAdded[:200]
	}
	if len(unplayed) > 200 {
		unplayed = unplayed[:200]
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"playlists": []model.SmartPlaylist{
			makeSmart("smart-daily", "今日推荐", "根据每日种子生成的个性化精选", daily),
			makeSmart("smart-frequent", "最近常听", "按播放次数排序的高频曲目", frequent),
			makeSmart("smart-recent", "最近播放", "最近聆听过的曲目记录", recent),
			makeSmart("smart-starred", "我的收藏", "已标星喜爱的全部歌曲", starred),
			makeSmart("smart-lossless", "无损", "曲库里的无损文件", lossless),
			makeSmart("smart-added", "最近加入", "最近 30 天入库的歌", recentAdded),
			makeSmart("smart-unplayed", "还没听过", "播放次数为 0 的歌", unplayed),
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
		trackID := parts[2]
		switch r.Method {
		case http.MethodDelete:
			pl, err := s.Store.RemoveTrackFromPlaylist(id, trackID)
			if err != nil {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, pl)
			return
		case http.MethodPatch:
			if !s.ensureAdmin(w, r) {
				return
			}
			var body struct {
				TargetTrackID string `json:"targetTrackId"`
				Title         string `json:"title"`
				Artist        string `json:"artist"`
				Album         string `json:"album"`
				AutoBackfill  bool   `json:"autoBackfill"`
				Quality       string `json:"quality"`
				SourceID      string `json:"sourceId"`
				SubDir        string `json:"subDir"`
				Organize      bool   `json:"organize"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
				return
			}
			if targetID := strings.TrimSpace(body.TargetTrackID); targetID != "" {
				pl, err := s.Store.LinkPlaylistTrackToExisting(id, trackID, targetID)
				if err != nil {
					if errors.Is(err, store.ErrNotFound) {
						writeJSON(w, http.StatusNotFound, map[string]string{"error": "playlist or track not found"})
						return
					}
					writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
					return
				}
				writeJSON(w, http.StatusOK, map[string]any{
					"playlist": pl,
					"linked":   true,
				})
				return
			}
			pl, resolved, err := s.Store.UpdatePlaylistTrackSnapshot(id, trackID, body.Title, body.Artist, body.Album)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					writeJSON(w, http.StatusNotFound, map[string]string{"error": "playlist or track not found"})
					return
				}
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			backfillQueued := 0
			backfillError := ""
			if resolved.Unavailable && body.AutoBackfill {
				q, _, _, _, bfErr := s.enqueuePlaylistBackfill(
					id,
					strings.TrimSpace(body.SourceID),
					strings.TrimSpace(body.SubDir),
					strings.TrimSpace(body.Quality),
					body.Organize,
					true,
					map[string]bool{resolved.ID: true},
				)
				backfillQueued = q
				if bfErr != nil {
					backfillError = bfErr.Error()
				}
			}
			resp := map[string]any{
				"playlist":       pl,
				"track":          resolved,
				"matchedLocal":   !resolved.Unavailable,
				"backfillQueued": backfillQueued,
			}
			if backfillError != "" {
				resp["backfillError"] = backfillError
			}
			writeJSON(w, http.StatusOK, resp)
			return
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
	}

	if len(parts) == 2 && parts[1] == "backfill" {
		s.handlePlaylistBackfill(w, r, id)
		return
	}

	if len(parts) == 2 && parts[1] == "rebind" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !s.ensureAdmin(w, r) {
			return
		}
		rebound, err := s.Store.RebindMissingPlaylistTracks(id)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "playlist not found"})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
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
			"rebound":  rebound,
			"playlist": pl,
			"tracks":   s.annotateStarred(s.currentUsername(r), tracks),
		})
		return
	}

	if len(parts) == 2 && parts[1] == "order" {
		if r.Method != http.MethodPut {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			TrackIDs []string `json:"trackIds"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
			return
		}
		pl, err := s.Store.ReorderPlaylistTracks(id, body.TrackIDs)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "playlist not found"})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, pl)
		return
	}

	if len(parts) == 2 && parts[1] == "export" {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		pl, tracks, err := s.Store.GetPlaylist(id)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "playlist not found"})
			return
		}
		format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
		if format == "" {
			format = "m3u8"
		}
		safeName := sanitizePathSegment(pl.Name)
		if safeName == "" {
			safeName = pl.ID
		}
		if format == "json" {
			type exportedTrack struct {
				TrackID  string `json:"trackId,omitempty"`
				Title    string `json:"title"`
				Artist   string `json:"artist"`
				Album    string `json:"album,omitempty"`
				Duration int    `json:"duration,omitempty"`
				Location string `json:"location,omitempty"`
			}
			items := make([]exportedTrack, 0, len(tracks))
			for _, tr := range tracks {
				items = append(items, exportedTrack{
					TrackID:  tr.ID,
					Title:    tr.Title,
					Artist:   tr.Artist,
					Album:    tr.Album,
					Duration: tr.Duration,
					Location: tr.Location,
				})
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(safeName+".json"))
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":        pl.Name,
				"description": pl.Description,
				"exportedAt":  time.Now().UTC().Format(time.RFC3339),
				"tracks":      items,
			})
			return
		}
		var b strings.Builder
		b.WriteString("#EXTM3U\n")
		for _, tr := range tracks {
			dur := tr.Duration
			if dur < 0 {
				dur = 0
			}
			display := tr.Title
			if strings.TrimSpace(tr.Artist) != "" {
				display = tr.Artist + " - " + tr.Title
			}
			b.WriteString(fmt.Sprintf("#EXTINF:%d,%s\n", dur, display))
			loc := tr.Location
			if loc == "" {
				loc = tr.ID
			}
			b.WriteString(loc + "\n")
		}
		w.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(safeName+".m3u8"))
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, b.String())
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
			"playlist":       pl,
			"tracks":         s.annotateStarred(s.currentUsername(r), tracks),
			"backfillStatus": s.buildPlaylistBackfillStatus(tracks),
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

type importedTrackEntry struct {
	Title    string `json:"title"`
	Artist   string `json:"artist"`
	Album    string `json:"album"`
	Duration int    `json:"duration"`
	Location string `json:"location"`
}

func parseM3UEntries(content string) []importedTrackEntry {
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\r", "\n"), "\n")
	var out []importedTrackEntry
	var pending *importedTrackEntry
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#EXTINF:") {
			rest := strings.TrimPrefix(line, "#EXTINF:")
			dur := 0
			display := ""
			if comma := strings.IndexByte(rest, ','); comma >= 0 {
				if d, err := strconv.Atoi(strings.TrimSpace(rest[:comma])); err == nil && d > 0 {
					dur = d
				}
				display = strings.TrimSpace(rest[comma+1:])
			}
			var artist, title string
			if parts := strings.SplitN(display, " - ", 2); len(parts) == 2 {
				artist = strings.TrimSpace(parts[0])
				title = strings.TrimSpace(parts[1])
			} else {
				title = display
			}
			pending = &importedTrackEntry{
				Title:    title,
				Artist:   artist,
				Duration: dur,
			}
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		if pending != nil {
			pending.Location = line
			if pending.Title == "" {
				stem := strings.TrimSuffix(filepath.Base(line), filepath.Ext(line))
				t, a, _ := scanner.ParseFilename(stem)
				pending.Title = t
				if pending.Artist == "" {
					pending.Artist = a
				}
			}
			out = append(out, *pending)
			pending = nil
		} else {
			stem := strings.TrimSuffix(filepath.Base(line), filepath.Ext(line))
			t, a, _ := scanner.ParseFilename(stem)
			out = append(out, importedTrackEntry{
				Title:    t,
				Artist:   a,
				Location: line,
			})
		}
	}
	if pending != nil && pending.Title != "" {
		out = append(out, *pending)
	}
	return out
}

func (s *Server) handlePlaylistImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Name         string               `json:"name"`
		Description  string               `json:"description"`
		Format       string               `json:"format"`
		URL          string               `json:"url"`
		Content      string               `json:"content"`
		Tracks       []importedTrackEntry `json:"tracks"`
		AutoBackfill bool                 `json:"autoBackfill"`
		SourceID     string               `json:"sourceId"`
		SubDir       string               `json:"subDir"`
		Quality      string               `json:"quality"`
		Organize     bool                 `json:"organize"`
		SaveLyrics   *bool                `json:"saveLyrics"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}

	fetchedPlatform := ""
	entries := body.Tracks
	if len(entries) == 0 && strings.TrimSpace(body.URL) != "" {
		fetched, fetchErr := fetchExternalPlaylist(r.Context(), body.URL, s.overseasHTTPClient(15*time.Second))
		if fetchErr != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": fetchErr.Error()})
			return
		}
		fetchedPlatform = fetched.Platform
		entries = fetched.Tracks
		if strings.TrimSpace(body.Name) == "" && fetched.Name != "" {
			body.Name = fetched.Name
		}
		if strings.TrimSpace(body.Description) == "" && fetched.Description != "" {
			body.Description = fetched.Description
		}
	}
	if len(entries) == 0 && strings.TrimSpace(body.Content) != "" {
		fmtKey := strings.ToLower(strings.TrimSpace(body.Format))
		trimmed := strings.TrimSpace(body.Content)
		switch {
		case fmtKey == "json" || (fmtKey == "" && (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "["))):
			var obj struct {
				Name        string               `json:"name"`
				Description string               `json:"description"`
				Tracks      []importedTrackEntry `json:"tracks"`
			}
			if err := json.Unmarshal([]byte(trimmed), &obj); err == nil && len(obj.Tracks) > 0 {
				entries = obj.Tracks
				if strings.TrimSpace(body.Name) == "" && strings.TrimSpace(obj.Name) != "" {
					body.Name = obj.Name
				}
				if strings.TrimSpace(body.Description) == "" && strings.TrimSpace(obj.Description) != "" {
					body.Description = obj.Description
				}
			} else {
				var arr []importedTrackEntry
				if err := json.Unmarshal([]byte(trimmed), &arr); err != nil {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json playlist content"})
					return
				}
				entries = arr
			}
		case fmtKey == "csv" || fmtKey == "tsv":
			entries = parseCSVPlaylistEntries(trimmed)
		case fmtKey == "txt" || fmtKey == "text":
			entries = parsePlainTextPlaylistEntries(trimmed, false)
		case fmtKey == "txt-artist-first":
			entries = parsePlainTextPlaylistEntries(trimmed, true)
		case fmtKey == "m3u" || fmtKey == "m3u8":
			entries = parseM3UEntries(trimmed)
		default:
			if strings.Contains(trimmed, "#EXTM3U") || strings.Contains(trimmed, "#EXTINF:") {
				entries = parseM3UEntries(trimmed)
			} else if csvEntries := parseCSVPlaylistEntries(trimmed); len(csvEntries) > 0 {
				entries = csvEntries
			} else {
				entries = parsePlainTextPlaylistEntries(trimmed, false)
			}
		}
	}
	if len(entries) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未能解析出任何曲目，请检查链接或歌单格式"})
		return
	}

	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = "Imported Playlist"
	}
	pl, err := s.Store.CreatePlaylist(name, strings.TrimSpace(body.Description))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	allTracks := s.Store.ListTracks(model.TrackQuery{})
	byLocation := make(map[string]model.Track, len(allTracks))
	byCanon := make(map[string][]model.Track, len(allTracks))
	for _, tr := range allTracks {
		if tr.Location != "" {
			byLocation[tr.Location] = tr
		}
		ck := tr.CanonicalKey
		if ck == "" {
			ck = store.CanonicalTrackKey(tr.Artist, tr.Title)
		}
		if ck != "" {
			byCanon[ck] = append(byCanon[ck], tr)
		}
	}

	matchedCount := 0
	unmatchedCount := 0
	deduplicated := 0
	for _, entry := range entries {
		title := strings.TrimSpace(entry.Title)
		artist := strings.TrimSpace(entry.Artist)
		album := strings.TrimSpace(entry.Album)
		loc := strings.TrimSpace(entry.Location)
		if title == "" && loc == "" {
			continue
		}

		var matched model.Track
		found := false
		if loc != "" {
			if tr, ok := byLocation[loc]; ok {
				matched = tr
				found = true
			}
		}
		ck := store.CanonicalTrackKey(artist, title)
		if !found && ck != "" {
			if cands := byCanon[ck]; len(cands) > 0 {
				if best, ok := store.PickBestTrack(cands, entry.Duration); ok {
					matched = best
					found = true
				}
			}
		}

		prevLen := len(pl.TrackIDs)
		if found {
			if updated, err := s.Store.AddTrackToPlaylist(pl.ID, matched.ID); err == nil {
				pl = updated
			}
			if len(pl.TrackIDs) == prevLen {
				deduplicated++
			} else {
				matchedCount++
			}
		} else {
			if title == "" {
				title = loc
			}
			snapID := scanner.StableID("imp", ck+"|"+title+"|"+artist+"|"+album)
			snap := model.TrackSnapshot{
				TrackID:      snapID,
				CanonicalKey: ck,
				Title:        title,
				Artist:       artist,
				Album:        album,
				Duration:     entry.Duration,
				SourceType:   string(model.SourceOnline),
			}
			if updated, err := s.Store.AddTrackSnapshotToPlaylist(pl.ID, snap); err == nil {
				pl = updated
			}
			if len(pl.TrackIDs) == prevLen {
				deduplicated++
			} else {
				unmatchedCount++
			}
		}
	}

	backfillQueued := 0
	backfillError := ""
	if body.AutoBackfill && unmatchedCount > 0 {
		isAdmin := !s.Cfg.APIAuthEnabled
		if u, ok := r.Context().Value(ctxUserKey).(model.User); ok && u.Role == model.RoleAdmin {
			isAdmin = true
		}
		if isAdmin {
			saveLyrics := true
			if body.SaveLyrics != nil {
				saveLyrics = *body.SaveLyrics
			}
			q, _, _, _, bfErr := s.enqueuePlaylistBackfill(
				pl.ID,
				strings.TrimSpace(body.SourceID),
				strings.TrimSpace(body.SubDir),
				strings.TrimSpace(body.Quality),
				body.Organize,
				saveLyrics,
				nil,
			)
			backfillQueued = q
			if bfErr != nil {
				backfillError = bfErr.Error()
			}
		}
	}

	resp := map[string]any{
		"playlist":       pl,
		"matched":        matchedCount,
		"unmatched":      unmatchedCount,
		"deduplicated":   deduplicated,
		"total":          matchedCount + unmatchedCount,
		"backfillQueued": backfillQueued,
		"backfillError":  backfillError,
	}
	if fetchedPlatform == "spotify" && len(entries) == 100 {
		resp["warning"] = "Spotify 公开链接受官方 Embed 页面限制最多仅返回前 100 首；若原歌单超过 100 首，请使用 Exportify 导出 CSV 上传"
	}
	writeJSON(w, http.StatusCreated, resp)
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
		} else if req.Type == model.SourceSubsonic {
			if err := validateSubsonicURL(req.URL); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			if strings.TrimSpace(req.Username) == "" || strings.TrimSpace(req.Password) == "" {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "username and password are required for subsonic source"})
				return
			}
			probe := model.Source{
				Type:     model.SourceSubsonic,
				URL:      strings.TrimSpace(req.URL),
				Username: strings.TrimSpace(req.Username),
				Password: req.Password,
			}
			if err := pingSubsonicSource(r.Context(), probe); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("subsonic connection failed: %v", err)})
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
		s.invalidateDownloadTargetCaches()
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
		if src.Type == model.SourceSubsonic {
			if err := pingSubsonicSource(r.Context(), src); err != nil {
				writeJSON(w, http.StatusOK, map[string]any{"ok": false, "message": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "Subsonic connection succeeded"})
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

	if len(parts) == 2 && parts[1] == "scan" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !s.ensureAdmin(w, r) {
			return
		}
		if _, err := s.Store.GetSource(id); err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
			return
		}
		asyncParam := strings.TrimSpace(r.URL.Query().Get("async"))
		forceParam := strings.TrimSpace(r.URL.Query().Get("force"))
		forceFull := forceParam == "1" || strings.EqualFold(forceParam, "true")
		if asyncParam == "1" || strings.EqualFold(asyncParam, "true") {
			state, err := s.startAsyncScanSource(id, forceFull)
			if err != nil {
				writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusAccepted, state)
			return
		}
		res, err := s.ScanSourceWithForce(r.Context(), id, forceFull)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "source not found"})
				return
			}
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, res)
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
		if existing.Type == model.SourceSubsonic && strings.TrimSpace(req.URL) != "" {
			if err := validateSubsonicURL(req.URL); err != nil {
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
		s.invalidateDownloadTargetCaches()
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
		s.invalidateDownloadTargetCaches()
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"users": s.listUsersWithAvatar()})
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
		s.invalidateDownloadTargetCaches()
		writeJSON(w, http.StatusCreated, saved.Masked())
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleUserByName(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/users/")
	if rest == "" {
		http.NotFound(w, r)
		return
	}
	parts := strings.Split(rest, "/")
	if len(parts) == 2 && parts[0] != "" && parts[1] == "avatar" {
		s.handleGetUserAvatar(w, r, parts[0])
		return
	}
	if !s.ensureAdmin(w, r) {
		return
	}
	if len(parts) != 1 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	uname := parts[0]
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
	if p, ok := s.avatarFilePath(uname); ok {
		_ = os.Remove(p)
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
			Script   string `json:"script"`
		}
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		force := body.Force || r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"
		scriptParam := strings.TrimSpace(r.URL.Query().Get("script"))
		if scriptParam == "" {
			scriptParam = strings.TrimSpace(body.Script)
		}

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

		if force {
			if fetched, srcName := s.fetchOnlineLyrics(r.Context(), tr); strings.TrimSpace(fetched) != "" {
				cacheTr := tr
				cacheTr.ID = lyricsCacheKeyForTrack(tr)
				_ = lyrics.WriteCache(s.Cfg.DataDir, cacheTr, fetched)
				parsed := scanner.ParseLRC(fetched)
				parsed.TrackID = tr.ID
				parsed.Source = srcName
				if parsed.Lines == nil {
					parsed.Lines = []model.LyricLine{}
				}
				writeJSON(w, http.StatusOK, applyLyricsScript(parsed, scriptParam))
				return
			}
		}

		res := s.ResolveLyrics(r.Context(), tr, true)
		writeJSON(w, http.StatusOK, applyLyricsScript(res, scriptParam))
		return
	}

	// GET /api/lyrics/{id}/search searches candidate lyrics from NetEase + LrcLib for manual picking
	if len(parts) == 2 && parts[1] == "search" {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		title := strings.TrimSpace(r.URL.Query().Get("title"))
		artist := strings.TrimSpace(r.URL.Query().Get("artist"))
		album := strings.TrimSpace(r.URL.Query().Get("album"))
		duration, _ := strconv.Atoi(r.URL.Query().Get("duration"))
		if q != "" && title == "" {
			title = q
		}
		if title == "" && artist == "" {
			if tr, err := s.Store.GetTrack(id); err == nil {
				title = tr.Title
				artist = tr.Artist
				if album == "" {
					album = tr.Album
				}
				if duration == 0 {
					duration = tr.Duration
				}
			}
		}
		if title == "" && artist == "" {
			writeJSON(w, http.StatusOK, map[string]any{"candidates": []lyrics.Candidate{}})
			return
		}
		type lyricsCandidateSearcher interface {
			SearchCandidates(ctx context.Context, title, artist string) ([]lyrics.Candidate, error)
		}

		var (
			wg       sync.WaitGroup
			lrcCands []lyrics.Candidate
			lrcErr   error
			neCand   *lyrics.Candidate
		)

		if searcher, ok := s.Scraper.(lyricsCandidateSearcher); ok && searcher != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				lrcCands, lrcErr = searcher.SearchCandidates(r.Context(), title, artist)
			}()
		}

		if neteaseLyricsFetcher != nil && title != "" {
			wg.Add(1)
			go func() {
				defer wg.Done()
				nctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
				defer cancel()
				if raw, err := neteaseLyricsFetcher(nctx, neteaseLyricsHTTPClient, title, artist, album, duration); err == nil && strings.TrimSpace(raw) != "" {
					parsed := scanner.ParseLRC(raw)
					neCand = &lyrics.Candidate{
						Title:    title,
						Artist:   artist,
						Album:    album,
						Duration: duration,
						Synced:   parsed.Synced,
						Preview:  previewLyricSnippet(raw),
						Raw:      raw,
						Source:   "netease",
					}
				}
			}()
		}

		wg.Wait()

		cands := make([]lyrics.Candidate, 0, len(lrcCands)+1)
		if neCand != nil {
			cands = append(cands, *neCand)
		}
		cands = append(cands, lrcCands...)
		if len(cands) == 0 && lrcErr != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": lrcErr.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"candidates": cands})
		return
	}

	if len(parts) > 1 {
		http.NotFound(w, r)
		return
	}

	if r.Method == http.MethodPut {
		var body struct {
			Raw    string `json:"raw"`
			Title  string `json:"title"`
			Artist string `json:"artist"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 2*1024*1024)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
			return
		}
		cacheKey := id
		if strings.HasPrefix(id, "lx:") {
			qTitle := strings.TrimSpace(body.Title)
			if qTitle == "" {
				qTitle = strings.TrimSpace(r.URL.Query().Get("title"))
			}
			qArtist := strings.TrimSpace(body.Artist)
			if qArtist == "" {
				qArtist = strings.TrimSpace(r.URL.Query().Get("artist"))
			}
			if qTitle != "" {
				cacheKey = lyricsCacheKeyForTrack(model.Track{ID: id, Title: qTitle, Artist: qArtist, SourceType: model.SourceOnline})
			}
		}
		if err := lyrics.SaveCustom(s.Cfg.DataDir, cacheKey, body.Raw); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		parsed := scanner.ParseLRC(body.Raw)
		parsed.TrackID = id
		if strings.TrimSpace(body.Raw) != "" {
			parsed.Source = "custom"
		}
		if parsed.Lines == nil {
			parsed.Lines = []model.LyricLine{}
		}
		writeJSON(w, http.StatusOK, parsed)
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
	writeJSON(w, http.StatusOK, applyLyricsScript(res, r.URL.Query().Get("script")))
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
	writeJSON(w, http.StatusOK, map[string]any{"devices": s.Hub.ListDevicesForUser(s.connectUsername(r))})
}

func (s *Server) handleConnectWS(w http.ResponseWriter, r *http.Request) {
	s.Hub.ServeWSForUser(w, r, s.connectUsername(r))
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

func (s *Server) invalidateDownloadTargetCaches() {
	if s == nil {
		return
	}
	s.dlTargetMu.Lock()
	s.dlTargetGen++
	s.webdavSubDirCache = nil
	s.dirWritableCache = nil
	s.dlTargetMu.Unlock()
}

func (s *Server) cachedIsDirWritable(dir string) bool {
	key := filepath.Clean(dir)
	now := time.Now()
	s.dlTargetMu.Lock()
	if s.dirWritableCache != nil {
		if ent, ok := s.dirWritableCache[key]; ok && now.Before(ent.expiresAt) {
			s.dlTargetMu.Unlock()
			return ent.writable
		}
	}
	gen := s.dlTargetGen
	s.dlTargetMu.Unlock()

	writable := isDirWritable(dir)

	s.dlTargetMu.Lock()
	if s.dlTargetGen == gen {
		if s.dirWritableCache == nil {
			s.dirWritableCache = make(map[string]dirWritableCacheEntry)
		}
		s.dirWritableCache[key] = dirWritableCacheEntry{
			writable:  writable,
			expiresAt: time.Now().Add(dirWritableCacheTTL),
		}
	}
	s.dlTargetMu.Unlock()
	return writable
}

func (s *Server) cachedWebDAVListSubDirs(ctx context.Context, src model.Source) []string {
	if s.WebDAV == nil {
		return make([]string, 0)
	}
	key := src.ID + "|" + src.URL + "|" + src.Username
	now := time.Now()

	s.dlTargetMu.Lock()
	if s.webdavSubDirCache != nil {
		if ent, ok := s.webdavSubDirCache[key]; ok && now.Before(ent.expiresAt) {
			out := append([]string(nil), ent.subDirs...)
			s.dlTargetMu.Unlock()
			if out == nil {
				return make([]string, 0)
			}
			return out
		}
	}
	if s.webdavSubDirFlights == nil {
		s.webdavSubDirFlights = make(map[string]*webdavSubDirFlight)
	}
	flight, inFlight := s.webdavSubDirFlights[key]
	if !inFlight {
		gen := s.dlTargetGen
		flight = &webdavSubDirFlight{done: make(chan struct{})}
		s.webdavSubDirFlights[key] = flight
		go func() {
			callCtx, cancel := context.WithTimeout(context.Background(), webdavListCallTimeout)
			defer cancel()
			subDirs, err := s.WebDAV.ListSubDirs(callCtx, src)
			if err != nil || subDirs == nil {
				subDirs = make([]string, 0)
			}
			flight.subDirs = subDirs
			flight.err = err
			s.dlTargetMu.Lock()
			if err == nil && s.dlTargetGen == gen {
				if s.webdavSubDirCache == nil {
					s.webdavSubDirCache = make(map[string]webdavSubDirCacheEntry)
				}
				s.webdavSubDirCache[key] = webdavSubDirCacheEntry{
					subDirs:   append([]string(nil), subDirs...),
					expiresAt: time.Now().Add(webdavSubDirCacheTTL),
				}
			}
			if s.webdavSubDirFlights[key] == flight {
				delete(s.webdavSubDirFlights, key)
			}
			s.dlTargetMu.Unlock()
			close(flight.done)
		}()
	}
	s.dlTargetMu.Unlock()

	select {
	case <-flight.done:
		if flight.err != nil || flight.subDirs == nil {
			return make([]string, 0)
		}
		return append([]string(nil), flight.subDirs...)
	case <-ctx.Done():
		return make([]string, 0)
	}
}

func (s *Server) handleSettingsBootstrap(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	isAdmin := true
	if s.Cfg.APIAuthEnabled {
		u, ok := r.Context().Value(ctxUserKey).(model.User)
		isAdmin = ok && u.Role == model.RoleAdmin
	}

	sources := make([]model.Source, 0)
	users := make([]userWithAvatar, 0)
	lxStatus := map[string]any{
		"enabled":       false,
		"scripts":       []lxsource.Script{},
		"nodeAvailable": false,
	}
	network := map[string]any{
		"proxyUrl":       "",
		"configured":     false,
		"hasCredentials": false,
		"scope":          []string{"spotify", "apple_music", "itunes", "lrclib"},
	}
	extSources := defaultExtSourcesConfig()
	youtubeCookies := youtubeCookiesStatusResponse{
		Configured: false,
		Status:     "unconfigured",
	}
	acoustid := map[string]any{
		"client":  "",
		"fromEnv": false,
	}
	upgradeSafety := store.DefaultUpgradeSafetyConfig()

	if isAdmin {
		rawSources := s.Store.ListSources()
		sources = make([]model.Source, 0, len(rawSources))
		for _, src := range rawSources {
			sources = append(sources, src.Masked())
		}
		users = s.listUsersWithAvatar()
		if s.LX != nil {
			st := s.LX.Snapshot()
			scripts := st.Scripts
			if scripts == nil {
				scripts = []lxsource.Script{}
			}
			lxStatus = map[string]any{
				"enabled":       st.Enabled,
				"scripts":       scripts,
				"nodeAvailable": nodeAvailable(),
			}
		}
		rawProxy := s.getOutboundProxyRaw()
		network = map[string]any{
			"proxyUrl":       maskProxyURL(rawProxy),
			"configured":     rawProxy != "",
			"hasCredentials": strings.Contains(rawProxy, "@"),
			"scope":          []string{"spotify", "apple_music", "itunes", "lrclib"},
		}
		extSources = s.getExtSourcesConfig()
		youtubeCookies = s.getYouTubeCookiesStatus()
		storedAcoustid, _ := s.Store.GetMeta("acoustid_client")
		acoustid = map[string]any{
			"client":  storedAcoustid,
			"fromEnv": strings.TrimSpace(os.Getenv("ACOUSTID_CLIENT")) != "",
		}
		upgradeSafety = s.Store.GetUpgradeSafetyConfig()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"sources":        sources,
		"subsonicInfo":   s.buildSubsonicInfoPayload(r),
		"users":          users,
		"lxStatus":       lxStatus,
		"health":         s.buildHealthPayload(),
		"network":        network,
		"extSources":     extSources,
		"youtubeCookies": youtubeCookies,
		"acoustid":       acoustid,
		"upgradeSafety":  upgradeSafety,
	})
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
			writable := s.cachedIsDirWritable(src.Path)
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
			subDirs := s.cachedWebDAVListSubDirs(r.Context(), src)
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

func (s *Server) buildSubsonicInfoPayload(r *http.Request) map[string]any {
	return map[string]any{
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
			"/rest/getUser.view",
			"/rest/getGenres.view",
			"/rest/getSongsByGenre.view",
			"/rest/getRandomSongs.view",
			"/rest/getArtists.view",
			"/rest/getArtist.view",
			"/rest/getArtistInfo2.view",
			"/rest/getAlbumList.view",
			"/rest/getAlbumList2.view",
			"/rest/getAlbum.view",
			"/rest/getAlbumInfo2.view",
			"/rest/getSong.view",
			"/rest/getSimilarSongs2.view",
			"/rest/getTopSongs.view",
			"/rest/stream.view",
			"/rest/download.view",
			"/rest/getCoverArt.view",
			"/rest/search3.view",
			"/rest/star.view",
			"/rest/unstar.view",
			"/rest/getStarred.view",
			"/rest/getStarred2.view",
			"/rest/getPlaylists.view",
			"/rest/getPlaylist.view",
			"/rest/createPlaylist.view",
			"/rest/updatePlaylist.view",
			"/rest/deletePlaylist.view",
			"/rest/getPlayQueue.view",
			"/rest/savePlayQueue.view",
			"/rest/getScanStatus.view",
			"/rest/startScan.view",
			"/rest/getLyrics.view",
			"/rest/getLyricsBySongId.view",
			"/rest/scrobble.view",
			"/rest/getOpenSubsonicExtensions.view",
		},
	}
}

func (s *Server) handleSubsonicInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, s.buildSubsonicInfoPayload(r))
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
