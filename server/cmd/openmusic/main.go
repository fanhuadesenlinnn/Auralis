package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"openmusic/server/internal/api"
	"openmusic/server/internal/config"
	"openmusic/server/internal/model"
	"openmusic/server/internal/opensubsonic"
	"openmusic/server/internal/scanner"
	"openmusic/server/internal/store"
	"openmusic/server/internal/webdav"
)

func main() {
	cfg := config.Load()

	var st store.Store
	var err error
	if cfg.StoreDriver == "sqlite" {
		st, err = store.NewSQLiteStore(cfg.DataDir)
	} else {
		st, err = store.NewJSONStore(cfg.DataDir)
	}
	if err != nil {
		log.Fatalf("init %s store failed: %v", cfg.StoreDriver, err)
	}
	defer func() { _ = st.Close() }()

	// Seed primary admin user and configured local music directories if not already present.
	ensureAdminUser(st, cfg.AdminUser, cfg.AdminPassword)
	ensureLocalSources(st, cfg.MusicDirs)

	dav := webdav.NewClient()
	apiSrv := api.NewServer(cfg, st, dav)
	defer apiSrv.Close()
	subSrv := opensubsonic.NewHandler(cfg, st, apiSrv)

	bgCtx, bgCancel := context.WithCancel(context.Background())
	defer bgCancel()

	if cfg.ScanOnStart {
		go func() {
			ctx, cancel := context.WithTimeout(bgCtx, 5*time.Minute)
			defer cancel()
			res, err := apiSrv.ScanAll(ctx)
			if err != nil {
				log.Printf("initial scan skipped: %v", err)
				return
			}
			log.Printf("initial scan done in %dms: %d tracks, %d albums, %d artists (%d errors)",
				res.DurationMs, res.Tracks, res.Albums, res.Artists, len(res.Errors))
		}()
	}

	if cfg.ScanInterval > 0 {
		go func() {
			ticker := time.NewTicker(cfg.ScanInterval)
			defer ticker.Stop()
			log.Printf("scheduled auto-scan enabled (interval=%s)", cfg.ScanInterval)
			for {
				select {
				case <-bgCtx.Done():
					return
				case <-ticker.C:
					ctx, cancel := context.WithTimeout(bgCtx, 10*time.Minute)
					res, err := apiSrv.ScanAll(ctx)
					cancel()
					if err != nil {
						log.Printf("scheduled scan skipped: %v", err)
						continue
					}
					log.Printf("scheduled scan done in %dms: %d tracks, %d albums, %d artists (%d errors)",
						res.DurationMs, res.Tracks, res.Albums, res.Artists, len(res.Errors))
				}
			}
		}()
	}

	mux := http.NewServeMux()
	apiSrv.RegisterRoutes(mux)
	subSrv.RegisterRoutes(mux)
	apiSrv.RegisterStatic(mux)

	handler := withCORS(cfg.AllowedOrigins, withLogging(mux))

	if cfg.AdminUser == "admin" && (cfg.AdminPassword == "openmusic" || cfg.AdminPassword == "change-me-please") {
		log.Printf("WARNING: using default ADMIN_USER/ADMIN_PASSWORD (%s/%s); change them in production", cfg.AdminUser, cfg.AdminPassword)
	}
	if cfg.AllowedOrigins == "*" {
		log.Printf("WARNING: ALLOWED_ORIGINS is set to '*'; consider restricting it in production")
	}
	if !cfg.APIAuthEnabled {
		log.Printf("INFO: Web API (/api/*) authentication is disabled (API_AUTH_ENABLED=false)")
	}

	addr := ":" + cfg.Port
	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("auralis %s listening on %s (driver=%s, web=%s, data=%s, apiAuth=%v)",
			cfg.Version, addr, cfg.StoreDriver, cfg.WebDir, cfg.DataDir, cfg.APIAuthEnabled)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server error: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	log.Println("shutting down auralis...")
	bgCancel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

func isDefaultAdminPassword(pw string) bool {
	return pw == "" || pw == "openmusic" || pw == "change-me-please"
}

func ensureAdminUser(st store.Store, username, password string) {
	if username == "" {
		return
	}
	if existing, err := st.GetUser(username); err == nil {
		// Sync password from .env / environment when updated to a non-default password
		// (or when replacing a still-default password in SQLite).
		if password != "" && existing.Password != password && (!isDefaultAdminPassword(password) || isDefaultAdminPassword(existing.Password)) {
			existing.Password = password
			if existing.Role != model.RoleAdmin {
				existing.Role = model.RoleAdmin
			}
			if _, err := st.SaveUser(existing); err != nil {
				log.Printf("sync admin user %s password failed: %v", username, err)
			} else {
				log.Printf("synced admin user %s password from environment", username)
			}
		}
		return
	}
	_, err := st.SaveUser(model.User{
		Username: username,
		Password: password,
		Role:     model.RoleAdmin,
	})
	if err != nil {
		log.Printf("seed admin user %s failed: %v", username, err)
	}
}

func ensureLocalSources(st store.Store, dirs []string) {
	if len(dirs) == 0 {
		return
	}
	if v, ok := st.GetMeta("defaultSourcesSeeded"); ok && v == "1" {
		return
	}
	existing := st.ListSources()
	if len(existing) > 0 {
		// Existing deployments already configured their sources; don't re-seed deleted defaults.
		_ = st.SetMeta("defaultSourcesSeeded", "1")
		return
	}
	for i, d := range dirs {
		clean := filepath.Clean(d)
		name := "Local Library"
		if i > 0 {
			name = fmt.Sprintf("Local Library %d", i+1)
		}
		_, err := st.SaveSource(model.Source{
			ID:              scanner.StableID("src", "local|"+clean),
			Name:            name,
			Type:            model.SourceLocal,
			Path:            clean,
			Enabled:         true,
			ReadOnly:        false,
			AlbumMode:       model.AlbumModeTags,
			FilenamePattern: model.FilenameTitleArtist,
		})
		if err != nil {
			log.Printf("seed local source %s failed: %v", clean, err)
		}
	}
	_ = st.SetMeta("defaultSourcesSeeded", "1")
}

func isDesktopAppOrigin(origin string) bool {
	o := strings.ToLower(strings.TrimRight(strings.TrimSpace(origin), "/"))
	return o == "tauri://localhost" || o == "http://tauri.localhost" || o == "https://tauri.localhost"
}

func matchOriginPattern(pattern, origin string) bool {
	if strings.EqualFold(pattern, origin) {
		return true
	}
	if !strings.Contains(pattern, "*.") {
		return false
	}
	origURL, err := url.Parse(origin)
	if err != nil || origURL.Hostname() == "" {
		return false
	}
	patScheme := ""
	patHost := pattern
	if idx := strings.Index(pattern, "://"); idx >= 0 {
		patScheme = strings.ToLower(pattern[:idx])
		patHost = pattern[idx+3:]
	}
	if patScheme != "" && !strings.EqualFold(patScheme, origURL.Scheme) {
		return false
	}
	patHost = strings.TrimRight(patHost, "/")
	patPort := ""
	if h, p, err := net.SplitHostPort(patHost); err == nil {
		patHost = h
		patPort = p
	}
	if patPort != "" && origURL.Port() != patPort {
		return false
	}
	if !strings.HasPrefix(patHost, "*.") {
		return false
	}
	suffix := strings.ToLower(patHost[1:]) // includes leading dot, e.g. ".heiyu.space"
	origHost := strings.ToLower(origURL.Hostname())
	return len(origHost) > len(suffix) && strings.HasSuffix(origHost, suffix)
}

func matchAllowedOrigin(allowed, reqOrigin string) (string, bool) {
	a := strings.TrimSpace(allowed)
	if a == "" || a == "*" {
		return "*", false
	}
	if reqOrigin == "" {
		return "", false
	}
	cleanReq := strings.TrimRight(strings.TrimSpace(reqOrigin), "/")
	if isDesktopAppOrigin(cleanReq) {
		return reqOrigin, true
	}
	for _, candidate := range strings.Split(a, ",") {
		c := strings.TrimRight(strings.TrimSpace(candidate), "/")
		if c != "" && matchOriginPattern(c, cleanReq) {
			return reqOrigin, true
		}
	}
	return "", false
}

func withCORS(allowed string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqOrigin := r.Header.Get("Origin")
		allowOrigin, withCredentials := matchAllowedOrigin(allowed, reqOrigin)
		if allowOrigin != "" {
			w.Header().Set("Access-Control-Allow-Origin", allowOrigin)
			if allowOrigin != "*" {
				w.Header().Add("Vary", "Origin")
			}
			if withCredentials {
				w.Header().Set("Access-Control-Allow-Credentials", "true")
			}
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS, HEAD")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Range, Authorization")
		w.Header().Set("Access-Control-Expose-Headers", "Content-Length, Content-Range, Accept-Ranges")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s (%s)", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}
