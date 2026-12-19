package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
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
	subSrv := opensubsonic.NewHandler(cfg, st, apiSrv)

	if cfg.ScanOnStart {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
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

	mux := http.NewServeMux()
	apiSrv.RegisterRoutes(mux)
	subSrv.RegisterRoutes(mux)
	apiSrv.RegisterStatic(mux)

	handler := withCORS(cfg.AllowedOrigins, withLogging(mux))

	if cfg.AdminUser == "admin" && cfg.AdminPassword == "openmusic" {
		log.Printf("WARNING: using default ADMIN_USER/ADMIN_PASSWORD (admin/openmusic); change them in production")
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
		log.Printf("openmusic %s listening on %s (driver=%s, web=%s, data=%s, apiAuth=%v)",
			cfg.Version, addr, cfg.StoreDriver, cfg.WebDir, cfg.DataDir, cfg.APIAuthEnabled)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server error: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	log.Println("shutting down openmusic...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

func ensureAdminUser(st store.Store, username, password string) {
	if username == "" {
		return
	}
	if _, err := st.GetUser(username); err == nil {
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
	existing := st.ListSources()
	byPath := make(map[string]bool)
	for _, s := range existing {
		if s.Type == model.SourceLocal {
			byPath[filepath.Clean(s.Path)] = true
		}
	}
	for i, d := range dirs {
		clean := filepath.Clean(d)
		if byPath[clean] {
			continue
		}
		name := "Local Library"
		if i > 0 {
			name = fmt.Sprintf("Local Library %d", i+1)
		}
		_, err := st.SaveSource(model.Source{
			ID:       scanner.StableID("src", "local|"+clean),
			Name:     name,
			Type:     model.SourceLocal,
			Path:     clean,
			Enabled:  true,
			ReadOnly: true,
		})
		if err != nil {
			log.Printf("seed local source %s failed: %v", clean, err)
		}
	}
}

func withCORS(allowed string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := allowed
		if origin == "" {
			origin = "*"
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS, HEAD")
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
