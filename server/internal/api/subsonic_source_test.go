package api

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"openmusic/server/internal/config"
	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
	"openmusic/server/internal/webdav"
)

func verifySubsonicTokenAuth(r *http.Request, wantUser, wantPass string) bool {
	q := r.URL.Query()
	if q.Get("u") != wantUser || q.Get("v") != "1.16.1" || q.Get("c") != "Auralis" || q.Get("f") != "json" {
		return false
	}
	salt := q.Get("s")
	tok := q.Get("t")
	if salt == "" || tok == "" {
		return false
	}
	sum := md5.Sum([]byte(wantPass + salt))
	return hex.EncodeToString(sum[:]) == tok
}

func newMockSubsonicServer(t *testing.T, wantUser, wantPass string, audioPayload, coverPayload []byte) (*httptest.Server, *int32) {
	t.Helper()
	var getAlbumCalls int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !verifySubsonicTokenAuth(r, wantUser, wantPass) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"subsonic-response": map[string]any{
					"status": "failed",
					"error": map[string]any{
						"code":    40,
						"message": "Wrong username or password",
					},
				},
			})
			return
		}

		switch r.URL.Path {
		case "/rest/ping.view":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"subsonic-response": map[string]any{
					"status":  "ok",
					"version": "1.16.1",
				},
			})

		case "/rest/getAlbumList2.view":
			q := r.URL.Query()
			if q.Get("type") != "alphabeticalByName" {
				http.Error(w, "unexpected type", http.StatusBadRequest)
				return
			}
			offset, _ := strconv.Atoi(q.Get("offset"))
			var albums []map[string]any
			if offset == 0 {
				albums = []map[string]any{
					{"id": "al-1", "name": "Fantasy", "artist": "Jay Chou", "coverArt": "cov-al-1", "year": 2001},
					{"id": "al-2", "name": "Still Fantasy", "artist": "Jay Chou", "coverArt": "cov-al-2", "year": 2006},
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"subsonic-response": map[string]any{
					"status": "ok",
					"albumList2": map[string]any{
						"album": albums,
					},
				},
			})

		case "/rest/getAlbum.view":
			atomic.AddInt32(&getAlbumCalls, 1)
			id := r.URL.Query().Get("id")
			w.Header().Set("Content-Type", "application/json")
			switch id {
			case "al-1":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"subsonic-response": map[string]any{
						"status": "ok",
						"album": map[string]any{
							"id":       "al-1",
							"name":     "Fantasy",
							"artist":   "Jay Chou",
							"coverArt": "cov-al-1",
							"year":     2001,
							"song": []map[string]any{
								{
									"id":          "song-1",
									"title":       "Simple Love",
									"album":       "Fantasy",
									"artist":      "Jay Chou",
									"track":       1,
									"discNumber":  1,
									"year":        2001,
									"genre":       "Pop",
									"coverArt":    "cov-1",
									"size":        len(audioPayload),
									"contentType": "audio/flac",
									"suffix":      "flac",
									"duration":    270,
									"bitRate":     950,
									"created":     "2026-01-01T00:00:00Z",
								},
								{
									"id":          "song-2",
									"title":       "Nunchucks",
									"album":       "Fantasy",
									"artist":      "Jay Chou",
									"track":       2,
									"discNumber":  1,
									"year":        2001,
									"genre":       "Pop",
									"coverArt":    "",
									"size":        len(audioPayload),
									"contentType": "audio/mpeg",
									"suffix":      "mp3",
									"duration":    201,
									"bitRate":     320,
								},
							},
						},
					},
				})
			case "al-2":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"subsonic-response": map[string]any{
						"status": "ok",
						"album": map[string]any{
							"id":       "al-2",
							"name":     "Still Fantasy",
							"artist":   "Jay Chou",
							"coverArt": "cov-al-2",
							"year":     2006,
							"song": []map[string]any{
								{
									"id":          "song-3",
									"title":       "Faraway",
									"album":       "Still Fantasy",
									"artist":      "Jay Chou",
									"track":       1,
									"discNumber":  1,
									"year":        2006,
									"coverArt":    "cov-3",
									"size":        len(audioPayload),
									"contentType": "audio/flac",
									"suffix":      "flac",
									"duration":    245,
									"bitRate":     1024,
								},
							},
						},
					},
				})
			default:
				http.NotFound(w, r)
			}

		case "/rest/stream.view":
			if r.URL.Query().Get("id") == "" {
				http.Error(w, "missing id", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "audio/flac")
			w.Header().Set("Accept-Ranges", "bytes")
			if rng := r.Header.Get("Range"); strings.HasPrefix(rng, "bytes=") {
				spec := strings.TrimPrefix(rng, "bytes=")
				parts := strings.SplitN(spec, "-", 2)
				start, _ := strconv.Atoi(parts[0])
				end := len(audioPayload) - 1
				if len(parts) == 2 && parts[1] != "" {
					if e, err := strconv.Atoi(parts[1]); err == nil && e < len(audioPayload) {
						end = e
					}
				}
				chunk := audioPayload[start : end+1]
				w.Header().Set("Content-Range", "bytes "+strconv.Itoa(start)+"-"+strconv.Itoa(end)+"/"+strconv.Itoa(len(audioPayload)))
				w.Header().Set("Content-Length", strconv.Itoa(len(chunk)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(chunk)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(audioPayload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(audioPayload)

		case "/rest/getCoverArt.view":
			if r.URL.Query().Get("id") == "" || r.URL.Query().Get("size") != "500" {
				http.Error(w, "missing id or size", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Content-Length", strconv.Itoa(len(coverPayload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(coverPayload)

		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &getAlbumCalls
}

func TestSubsonicAuthParamsAndSync(t *testing.T) {
	audioPayload := []byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	coverPayload := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10}

	mock, albumCalls := newMockSubsonicServer(t, "alice", "s3cr3t!", audioPayload, coverPayload)

	// Verify subsonicAuthParams directly
	params := subsonicAuthParams("alice", "s3cr3t!")
	if params.Get("u") != "alice" || params.Get("v") != "1.16.1" || params.Get("c") != "Auralis" || params.Get("f") != "json" {
		t.Fatalf("unexpected auth params: %v", params)
	}
	wantSum := md5.Sum([]byte("s3cr3t!" + params.Get("s")))
	if params.Get("t") != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("token mismatch: got %q, want %q", params.Get("t"), hex.EncodeToString(wantSum[:]))
	}

	// Bad credentials fail ping/sync
	badSrc := model.Source{ID: "src-bad", Name: "Bad", Type: model.SourceSubsonic, URL: mock.URL, Username: "alice", Password: "wrong"}
	if _, err := syncSubsonicSource(context.Background(), badSrc); err == nil {
		t.Fatalf("expected error on bad credentials")
	}

	// Valid sync
	src := model.Source{ID: "src-sub-1", Name: "Navidrome", Type: model.SourceSubsonic, URL: mock.URL, Username: "alice", Password: "s3cr3t!", Enabled: true}
	tracks, err := syncSubsonicSource(context.Background(), src)
	if err != nil {
		t.Fatalf("syncSubsonicSource failed: %v", err)
	}
	if len(tracks) != 3 {
		t.Fatalf("expected 3 tracks, got %d", len(tracks))
	}
	if atomic.LoadInt32(albumCalls) != 2 {
		t.Fatalf("expected 2 getAlbum calls, got %d", atomic.LoadInt32(albumCalls))
	}

	byLoc := make(map[string]model.Track, len(tracks))
	for _, tr := range tracks {
		byLoc[tr.Location] = tr
		if tr.SourceType != model.SourceSubsonic {
			t.Errorf("track %s: expected SourceSubsonic, got %s", tr.Location, tr.SourceType)
		}
		if tr.SourceID != src.ID {
			t.Errorf("track %s: expected SourceID=%s, got %s", tr.Location, src.ID, tr.SourceID)
		}
		wantKey := store.CanonicalTrackKey(tr.Artist, tr.Title)
		if tr.CanonicalKey != wantKey {
			t.Errorf("track %s: expected CanonicalKey=%q, got %q", tr.Location, wantKey, tr.CanonicalKey)
		}
	}

	s1 := byLoc["song-1"]
	if s1.CoverPath != "subsonic:cov-1" || !s1.HasCover {
		t.Errorf("song-1 cover mismatch: CoverPath=%q HasCover=%v", s1.CoverPath, s1.HasCover)
	}
	s2 := byLoc["song-2"]
	if s2.CoverPath != "" || s2.HasCover {
		t.Errorf("song-2 should have no cover: CoverPath=%q HasCover=%v", s2.CoverPath, s2.HasCover)
	}
}

func TestSubsonicEndToEndHandlers(t *testing.T) {
	audioPayload := []byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	coverPayload := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 0x4a, 0x46}

	mock, _ := newMockSubsonicServer(t, "navuser", "navpass", audioPayload, coverPayload)

	tmp := t.TempDir()
	st, err := store.NewJSONStore(tmp)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(config.Config{
		Version:       "0.1.0-test",
		DataDir:       tmp,
		AdminUser:     "admin",
		AdminPassword: "secret",
		PublicURL:     "http://localhost:8080",
	}, st, webdav.NewClient())
	t.Cleanup(srv.Close)

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	// 1. POST /api/sources with bad password fails ping validation
	badBody := bytes.NewBufferString(`{"name":"Navidrome","type":"subsonic","url":"` + mock.URL + `","username":"navuser","password":"wrong"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/sources", badBody)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad subsonic creds, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. POST /api/sources with valid credentials succeeds & masks password
	goodBody := bytes.NewBufferString(`{"name":"Navidrome","type":"subsonic","url":"` + mock.URL + `","username":"navuser","password":"navpass"}`)
	req = httptest.NewRequest(http.MethodPost, "/api/sources", goodBody)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on valid subsonic source, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "navpass") {
		t.Fatalf("password leaked in response: %s", rec.Body.String())
	}
	var created model.Source
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created source: %v", err)
	}
	if created.Type != model.SourceSubsonic {
		t.Fatalf("expected type subsonic, got %q", created.Type)
	}

	// 3. PUT /api/sources/{id} updates name and URL
	putBody := bytes.NewBufferString(`{"name":"Navidrome Home","url":"` + mock.URL + `"}`)
	req = httptest.NewRequest(http.MethodPut, "/api/sources/"+created.ID, putBody)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on PUT /api/sources/{id}, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. POST /api/sources/{id}/test succeeds
	req = httptest.NewRequest(http.MethodPost, "/api/sources/"+created.ID+"/test", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("expected test ok=true, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. POST /api/sources/{id}/scan syncs tracks into store
	req = httptest.NewRequest(http.MethodPost, "/api/sources/"+created.ID+"/scan", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on scan, got %d: %s", rec.Code, rec.Body.String())
	}
	tracks := st.ListTracks(model.TrackQuery{SourceID: created.ID})
	if len(tracks) != 3 {
		t.Fatalf("expected 3 tracks in store after scan, got %d", len(tracks))
	}

	var trackWithCover model.Track
	for _, tr := range tracks {
		if tr.Location == "song-1" {
			trackWithCover = tr
			break
		}
	}
	if trackWithCover.ID == "" {
		t.Fatalf("song-1 not found in synced tracks")
	}

	// 6. GET /api/stream/{trackID} with Range header proxies 206 Partial Content
	req = httptest.NewRequest(http.MethodGet, "/api/stream/"+trackWithCover.ID, nil)
	req.Header.Set("Range", "bytes=0-9")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content for range stream, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "0123456789" {
		t.Fatalf("expected bytes 0-9, got %q", rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "audio/flac" {
		t.Fatalf("expected Content-Type audio/flac, got %q", rec.Header().Get("Content-Type"))
	}
	if rec.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("expected Accept-Ranges bytes, got %q", rec.Header().Get("Accept-Ranges"))
	}
	if rec.Header().Get("Content-Length") != "10" {
		t.Fatalf("expected Content-Length 10, got %q", rec.Header().Get("Content-Length"))
	}

	// 7. GET /api/cover/{trackID} proxies /rest/getCoverArt.view with Cache-Control
	req = httptest.NewRequest(http.MethodGet, "/api/cover/"+trackWithCover.ID, nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for cover, got %d", rec.Code)
	}
	if !bytes.Equal(rec.Body.Bytes(), coverPayload) {
		t.Fatalf("cover body mismatch: got %x, want %x", rec.Body.Bytes(), coverPayload)
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, max-age=604800, stale-while-revalidate=2592000" {
		t.Fatalf("unexpected Cache-Control: %q", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "image/jpeg" {
		t.Fatalf("unexpected Content-Type: %q", got)
	}
}
