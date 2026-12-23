package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"openmusic/server/internal/config"
	"openmusic/server/internal/store"
)

func TestPodcastEndpointsRemoved(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewSQLiteStore(dir)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer st.Close()

	srv := NewServer(config.Config{DataDir: dir}, st, nil)
	defer srv.Close()
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	for _, path := range []string{"/api/podcasts", "/api/podcasts/episodes/latest"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s = %d, want 404", path, rec.Code)
		}
	}
}
