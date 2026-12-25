package api

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"openmusic/server/internal/config"
	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
	"openmusic/server/internal/webdav"
)

func makeTestPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTestJPEG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeAvatarUploadReq(t *testing.T, method, path, filename string, data []byte, user, pass string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if user != "" {
		req.SetBasicAuth(user, pass)
	}
	return req
}

func TestSanitizeAvatarUserID(t *testing.T) {
	if got, ok := sanitizeAvatarUserID("Alice_01-x"); !ok || got != "alice_01-x" {
		t.Fatalf("sanitizeAvatarUserID(Alice_01-x) = (%q, %v)", got, ok)
	}
	if got, ok := sanitizeAvatarUserID("张三@example.com"); !ok || !strings.HasPrefix(got, "u_") || strings.ContainsAny(got, "/\\.") {
		t.Fatalf("sanitizeAvatarUserID(unicode/email) = (%q, %v)", got, ok)
	}
	bad := []string{"", "   ", ".", "..", "../etc/passwd", "a/b", `a\b`, "a..b", "bad\x00id", "line\nbreak"}
	for _, in := range bad {
		if got, ok := sanitizeAvatarUserID(in); ok {
			t.Errorf("sanitizeAvatarUserID(%q) unexpectedly accepted as %q", in, got)
		}
	}
}

func TestUserAvatarUploadServeDeleteAndEnrichment(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.NewJSONStore(tmp)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = st.SaveUser(model.User{Username: "alice", Password: "alicepass", Role: model.RoleListener})
	_, _ = st.SaveUser(model.User{Username: "bob", Password: "bobpass", Role: model.RoleListener})

	srv := NewServer(config.Config{
		DataDir:        tmp,
		AdminUser:      "admin",
		AdminPassword:  "secret",
		APIAuthEnabled: true,
	}, st, webdav.NewClient())
	defer srv.Close()

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	// 1. Unauthenticated requests rejected
	if rec := doJSON(t, mux, http.MethodPut, "/api/auth/avatar", "", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth PUT avatar = %d, want 401", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodDelete, "/api/auth/avatar", "", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth DELETE avatar = %d, want 401", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/users/alice/avatar", "", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET avatar = %d, want 401", rec.Code)
	}

	// 2. Before upload: GET avatar returns 404, /api/auth/me reports hasAvatar=false
	if rec := doJSON(t, mux, http.MethodGet, "/api/users/alice/avatar", "", "alice", "alicepass"); rec.Code != http.StatusNotFound {
		t.Fatalf("missing avatar = %d, want 404", rec.Code)
	}
	meRec := doJSON(t, mux, http.MethodGet, "/api/auth/me", "", "alice", "alicepass")
	var meBefore struct {
		User struct {
			Username  string `json:"username"`
			HasAvatar bool   `json:"hasAvatar"`
			AvatarURL string `json:"avatarUrl"`
		} `json:"user"`
	}
	if err := json.Unmarshal(meRec.Body.Bytes(), &meBefore); err != nil {
		t.Fatal(err)
	}
	if meBefore.User.HasAvatar || meBefore.User.AvatarURL != "" {
		t.Fatalf("expected no avatar initially, got %+v", meBefore.User)
	}

	// 3. Reject non-image magic bytes (SVG/HTML/GIF)
	for name, payload := range map[string][]byte{
		"svg":  []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
		"gif":  []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"),
		"text": []byte("hello world"),
	} {
		req := makeAvatarUploadReq(t, http.MethodPut, "/api/auth/avatar", name+".jpg", payload, "alice", "alicepass")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("upload %s status = %d, want 400 (body=%s)", name, rec.Code, rec.Body.String())
		}
	}

	// 4. Reject oversized file (> 4 MiB)
	oversized := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, make([]byte, maxAvatarBytes+128)...)
	overReq := makeAvatarUploadReq(t, http.MethodPut, "/api/auth/avatar", "huge.jpg", oversized, "alice", "alicepass")
	overRec := httptest.NewRecorder()
	mux.ServeHTTP(overRec, overReq)
	if overRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized upload status = %d, want 413 (body=%s)", overRec.Code, overRec.Body.String())
	}

	// 5. Non-admin uploads non-square PNG (400x200) -> center-cropped & resized to 256x256 JPEG (mode 0644)
	pngBytes := makeTestPNG(t, 400, 200, color.RGBA{R: 40, G: 180, B: 120, A: 255})
	upReq := makeAvatarUploadReq(t, http.MethodPut, "/api/auth/avatar", "me.png", pngBytes, "alice", "alicepass")
	upRec := httptest.NewRecorder()
	mux.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusOK {
		t.Fatalf("PNG upload status = %d body=%s", upRec.Code, upRec.Body.String())
	}
	var upResp struct {
		OK        bool   `json:"ok"`
		HasAvatar bool   `json:"hasAvatar"`
		AvatarURL string `json:"avatarUrl"`
	}
	if err := json.Unmarshal(upRec.Body.Bytes(), &upResp); err != nil {
		t.Fatal(err)
	}
	if !upResp.OK || !upResp.HasAvatar || !strings.HasPrefix(upResp.AvatarURL, "/api/users/alice/avatar?t=") {
		t.Fatalf("unexpected upload response: %+v", upResp)
	}

	savedPath := filepath.Join(tmp, "avatars", "alice.jpg")
	fi, err := os.Stat(savedPath)
	if err != nil {
		t.Fatalf("avatar file missing: %v", err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Fatalf("avatar file mode = %o, want 0644", fi.Mode().Perm())
	}
	savedRaw, err := os.ReadFile(savedPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(savedRaw))
	if err != nil || format != "jpeg" || cfg.Width != 256 || cfg.Height != 256 {
		t.Fatalf("decoded saved avatar = (%dx%d %q err=%v), want 256x256 jpeg", cfg.Width, cfg.Height, format, err)
	}

	// 6. GET /api/users/alice/avatar works for non-admin with exact headers
	getRec := doJSON(t, mux, http.MethodGet, "/api/users/alice/avatar", "", "bob", "bobpass")
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET avatar = %d", getRec.Code)
	}
	if ct := getRec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("Content-Type = %q, want image/jpeg", ct)
	}
	if cc := getRec.Header().Get("Cache-Control"); cc != "private, max-age=3600" {
		t.Errorf("Cache-Control = %q, want private, max-age=3600", cc)
	}
	if nosniff := getRec.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", nosniff)
	}

	// 7. /api/auth/me and /api/users include hasAvatar & avatarUrl
	meAfterRec := doJSON(t, mux, http.MethodGet, "/api/auth/me", "", "alice", "alicepass")
	var meAfter struct {
		User struct {
			HasAvatar bool   `json:"hasAvatar"`
			AvatarURL string `json:"avatarUrl"`
		} `json:"user"`
	}
	_ = json.Unmarshal(meAfterRec.Body.Bytes(), &meAfter)
	if !meAfter.User.HasAvatar || meAfter.User.AvatarURL != "/api/users/alice/avatar" {
		t.Fatalf("/api/auth/me after upload = %+v", meAfter.User)
	}

	usersRec := doJSON(t, mux, http.MethodGet, "/api/users", "", "admin", "secret")
	if usersRec.Code != http.StatusOK {
		t.Fatalf("GET /api/users = %d", usersRec.Code)
	}
	var usersPayload struct {
		Users []userWithAvatar `json:"users"`
	}
	if err := json.Unmarshal(usersRec.Body.Bytes(), &usersPayload); err != nil {
		t.Fatal(err)
	}
	foundAlice, foundBob := false, false
	for _, u := range usersPayload.Users {
		if u.Username == "alice" {
			foundAlice = true
			if !u.HasAvatar || u.AvatarURL != "/api/users/alice/avatar" {
				t.Errorf("alice in /api/users = %+v", u)
			}
		}
		if u.Username == "bob" {
			foundBob = true
			if u.HasAvatar || u.AvatarURL != "" {
				t.Errorf("bob in /api/users = %+v", u)
			}
		}
	}
	if !foundAlice || !foundBob {
		t.Fatalf("expected alice and bob in /api/users, got %+v", usersPayload.Users)
	}

	// 8. JPEG and WebP uploads succeed
	jpgReq := makeAvatarUploadReq(t, http.MethodPut, "/api/auth/avatar", "tall.jpg", makeTestJPEG(t, 120, 300, color.RGBA{R: 200, G: 80, B: 60, A: 255}), "alice", "alicepass")
	jpgRec := httptest.NewRecorder()
	mux.ServeHTTP(jpgRec, jpgReq)
	if jpgRec.Code != http.StatusOK {
		t.Fatalf("JPEG upload = %d %s", jpgRec.Code, jpgRec.Body.String())
	}

	origWebP := webpDecodeFunc
	defer func() { webpDecodeFunc = origWebP }()
	webpDecodeFunc = func(ctx context.Context, ffmpegPath string, raw []byte) (image.Image, error) {
		return image.NewRGBA(image.Rect(0, 0, 320, 180)), nil
	}
	fakeWebP := append([]byte("RIFF\x10\x00\x00\x00WEBP"), make([]byte, 16)...)
	webpReq := makeAvatarUploadReq(t, http.MethodPut, "/api/auth/avatar", "pic.webp", fakeWebP, "alice", "alicepass")
	webpRec := httptest.NewRecorder()
	mux.ServeHTTP(webpRec, webpReq)
	if webpRec.Code != http.StatusOK {
		t.Fatalf("WebP upload = %d %s", webpRec.Code, webpRec.Body.String())
	}

	// 9. Non-admin still cannot delete users (403)
	if rec := doJSON(t, mux, http.MethodDelete, "/api/users/bob", "", "alice", "alicepass"); rec.Code != http.StatusForbidden {
		t.Fatalf("listener DELETE /api/users/bob = %d, want 403", rec.Code)
	}

	// 10. DELETE /api/auth/avatar removes avatar and resets /api/auth/me
	delRec := doJSON(t, mux, http.MethodDelete, "/api/auth/avatar", "", "alice", "alicepass")
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE avatar = %d %s", delRec.Code, delRec.Body.String())
	}
	var delResp struct {
		OK        bool   `json:"ok"`
		HasAvatar bool   `json:"hasAvatar"`
		AvatarURL string `json:"avatarUrl"`
	}
	_ = json.Unmarshal(delRec.Body.Bytes(), &delResp)
	if !delResp.OK || delResp.HasAvatar || delResp.AvatarURL != "" {
		t.Fatalf("unexpected DELETE response: %+v", delResp)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/api/users/alice/avatar", "", "alice", "alicepass"); rec.Code != http.StatusNotFound {
		t.Fatalf("GET deleted avatar = %d, want 404", rec.Code)
	}
}
