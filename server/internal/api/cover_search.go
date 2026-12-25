package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"openmusic/server/internal/lxsource"
	"openmusic/server/internal/metadata"
	"openmusic/server/internal/model"
)

const maxRemoteCoverBytes = 8 << 20 // 8 MiB

// allowLoopbackCoverURLForTest is flipped only inside unit tests to permit
// httptest.NewServer loopback URLs while keeping SSRF checks active in production.
var allowLoopbackCoverURLForTest bool

type coverCandidate struct {
	URL         string `json:"url"`
	Source      string `json:"source"`
	SourceLabel string `json:"sourceLabel"`
	Title       string `json:"title"`
	Artist      string `json:"artist"`
	Album       string `json:"album"`
}

func isBlockedCoverIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	return false
}

func validateExternalCoverURL(rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return errors.New("cover url is required")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return errors.New("invalid cover url")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return errors.New("cover url must use http or https")
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return errors.New("cover url missing hostname")
	}
	if allowLoopbackCoverURLForTest {
		return nil
	}
	lowerHost := strings.ToLower(host)
	if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost") {
		return errors.New("cover url host is not allowed")
	}
	if ip := net.ParseIP(host); ip != nil {
		if isBlockedCoverIP(ip) {
			return errors.New("cover url resolves to a blocked private or loopback address")
		}
		return nil
	}
	dctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if addrs, err := net.DefaultResolver.LookupIPAddr(dctx, host); err == nil {
		for _, addr := range addrs {
			if isBlockedCoverIP(addr.IP) {
				return errors.New("cover url resolves to a blocked private or loopback address")
			}
		}
	}
	return nil
}

func isOverseasCoverHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	for _, suffix := range []string{
		"mzstatic.com",
		"apple.com",
		"scdn.co",
		"spotify.com",
		"spotifycdn.com",
		"googleusercontent.com",
		"ytimg.com",
		"coverartarchive.org",
		"archive.org",
		"musicbrainz.org",
	} {
		if h == suffix || strings.HasSuffix(h, "."+suffix) {
			return true
		}
	}
	return false
}

func (s *Server) coverHTTPClient(rawURL string, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	var base *http.Client
	if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil && isOverseasCoverHost(u.Hostname()) {
		base = s.overseasHTTPClient(timeout)
	} else {
		base = &http.Client{Timeout: timeout}
	}
	cp := *base
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return validateExternalCoverURL(req.URL.String())
	}
	return &cp
}

// detectCoverImageExt validates JPEG, PNG, or WebP magic bytes and returns the canonical extension.
func detectCoverImageExt(data []byte) (string, bool) {
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return ".jpg", true
	}
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}) {
		return ".png", true
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return ".webp", true
	}
	return "", false
}

func sanitizeCustomCoverID(id string) string {
	safeID := strings.NewReplacer("/", "_", "\\", "_", "..", "_", "\x00", "").Replace(strings.TrimSpace(id))
	if safeID == "" {
		return "track"
	}
	return safeID
}

const (
	maxCustomCoverDim   = 1000
	maxCustomCoverBytes = 350 * 1024
	customCoverJPEGQual = 88
)

// normalizeCoverForSave downscales oversized custom covers (>1000px) and/or
// re-encodes bloated files (>350KB, e.g. multi-MB PNGs) as high-quality JPEG
// while leaving small valid images untouched.
func normalizeCoverForSave(imgData []byte, ext string) ([]byte, string) {
	if len(imgData) == 0 {
		return imgData, ext
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(imgData))
	if err != nil {
		// Keep WebP or undecodable images intact.
		return imgData, ext
	}
	oversizedDim := cfg.Width > maxCustomCoverDim || cfg.Height > maxCustomCoverDim
	oversizedBytes := len(imgData) > maxCustomCoverBytes
	if !oversizedDim && !oversizedBytes {
		return imgData, ext
	}
	img, _, err := image.Decode(bytes.NewReader(imgData))
	if err != nil {
		return imgData, ext
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return imgData, ext
	}
	var target image.Image = img
	if w > maxCustomCoverDim || h > maxCustomCoverDim {
		var dstW, dstH int
		if w >= h {
			dstW = maxCustomCoverDim
			dstH = int(float64(h) * float64(maxCustomCoverDim) / float64(w))
		} else {
			dstH = maxCustomCoverDim
			dstW = int(float64(w) * float64(maxCustomCoverDim) / float64(h))
		}
		if dstW < 1 {
			dstW = 1
		}
		if dstH < 1 {
			dstH = 1
		}
		target = resizeBilinear(img, dstW, dstH)
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, target, &jpeg.Options{Quality: customCoverJPEGQual}); err != nil {
		return imgData, ext
	}
	encoded := out.Bytes()
	if len(encoded) == 0 {
		return imgData, ext
	}
	if oversizedDim || len(encoded) < len(imgData) {
		return encoded, ".jpg"
	}
	return imgData, ext
}

func (s *Server) saveCustomCoverFile(trackID string, imgData []byte, ext string) (string, error) {
	imgData, ext = normalizeCoverForSave(imgData, ext)
	coverDir := filepath.Join(s.Cfg.DataDir, "custom_covers")
	if err := os.MkdirAll(coverDir, 0o755); err != nil {
		return "", fmt.Errorf("failed to create custom covers directory: %w", err)
	}
	safeID := sanitizeCustomCoverID(trackID)
	for _, oldExt := range []string{".jpg", ".png", ".webp"} {
		if oldExt != ext {
			_ = os.Remove(filepath.Join(coverDir, safeID+oldExt))
		}
	}
	finalPath := filepath.Join(coverDir, safeID+ext)
	tmpFile, err := os.CreateTemp(coverDir, ".custom-cover-*.tmp")
	if err != nil {
		return "", fmt.Errorf("failed to write custom cover: %w", err)
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(imgData); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("failed to write custom cover: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("failed to save custom cover: %w", err)
	}
	_ = os.Chmod(tmpPath, 0o644)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("failed to save custom cover: %w", err)
	}
	return finalPath, nil
}

// POST /api/tracks/{id}/cover-candidates (admin only)
func (s *Server) handleTrackCoverCandidates(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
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
	var body struct {
		Title  string `json:"title"`
		Artist string `json:"artist"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	title := strings.TrimSpace(body.Title)
	if title == "" {
		title = strings.TrimSpace(tr.Title)
	}
	artist := strings.TrimSpace(body.Artist)
	if artist == "" {
		artist = strings.TrimSpace(tr.Artist)
	}

	query := title
	if artist != "" && !strings.EqualFold(artist, "unknown artist") {
		if query != "" {
			query = query + " " + artist
		} else {
			query = artist
		}
	}
	extCfg := s.getExtSourcesConfig()

	var (
		wg            sync.WaitGroup
		itunesMatches []metadata.Match
		lxResults     []lxsource.SearchResult
		ytmHits       []extAudioHit
		mbCoverURL    string
		mbAlbum       string
	)

	wg.Add(1)
	go func() {
		defer wg.Done()
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		if matches, err := s.getEnricher().Lookup(ctx, title, artist); err == nil {
			itunesMatches = matches
		}
	}()

	if s.LX != nil && s.LX.Snapshot().Enabled && query != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			defer cancel()
			res := s.LX.Search(ctx, query, "all", 1, 12)
			lxResults = res.Results
		}()
	}

	if extCfg.YTMEnabled && query != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
			defer cancel()
			if hits, err := searchYouTubeMusic(ctx, s.overseasHTTPClient(6*time.Second), query, 8); err == nil {
				ytmHits = hits
			}
		}()
	}

	if extCfg.MusicBrainzEnabled && title != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
			defer cancel()
			if u, alb, ok := lookupMusicBrainzCover(ctx, s.overseasHTTPClient(6*time.Second), title, artist, tr.Album); ok {
				mbCoverURL = u
				mbAlbum = alb
			}
		}()
	}

	wg.Wait()

	candidates := make([]coverCandidate, 0, len(itunesMatches)+len(lxResults)+len(ytmHits)+1)
	seen := make(map[string]struct{})

	for _, m := range itunesMatches {
		u := strings.TrimSpace(m.CoverURL)
		if u == "" {
			continue
		}
		if _, dup := seen[u]; dup {
			continue
		}
		seen[u] = struct{}{}
		candidates = append(candidates, coverCandidate{
			URL:         u,
			Source:      "itunes",
			SourceLabel: "iTunes 高清",
			Title:       m.Title,
			Artist:      m.Artist,
			Album:       m.Album,
		})
	}

	for _, hit := range lxResults {
		u := strings.TrimSpace(hit.Cover)
		if u == "" {
			continue
		}
		if _, dup := seen[u]; dup {
			continue
		}
		seen[u] = struct{}{}
		srcCode := strings.TrimSpace(hit.Source)
		src := "lx"
		if srcCode != "" {
			src = "lx:" + srcCode
		}
		label := strings.TrimSpace(hit.SourceName)
		if label == "" {
			label = srcCode
		}
		if label == "" {
			label = "LX 音源"
		} else {
			label = "LX " + label
		}
		candidates = append(candidates, coverCandidate{
			URL:         u,
			Source:      src,
			SourceLabel: label,
			Title:       hit.Name,
			Artist:      hit.Singer,
			Album:       hit.AlbumName,
		})
	}

	for _, hit := range ytmHits {
		u := upgradeYTMCoverURL(hit.Cover)
		if u == "" {
			continue
		}
		if _, dup := seen[u]; dup {
			continue
		}
		seen[u] = struct{}{}
		label := strings.TrimSpace(hit.SourceName)
		if label == "" {
			label = "YouTube Music"
		}
		candidates = append(candidates, coverCandidate{
			URL:         u,
			Source:      "ytm",
			SourceLabel: label,
			Title:       hit.Title,
			Artist:      hit.Artist,
			Album:       hit.Album,
		})
	}

	if u := strings.TrimSpace(mbCoverURL); u != "" {
		if _, dup := seen[u]; !dup {
			seen[u] = struct{}{}
			alb := strings.TrimSpace(mbAlbum)
			if alb == "" {
				alb = tr.Album
			}
			candidates = append(candidates, coverCandidate{
				URL:         u,
				Source:      "musicbrainz",
				SourceLabel: "MusicBrainz",
				Title:       title,
				Artist:      artist,
				Album:       alb,
			})
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"candidates": candidates,
	})
}

func coverContentTypeForExt(ext string) string {
	switch ext {
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	default:
		return "image/jpeg"
	}
}

// GET /api/cover/proxy?url=... (authenticated)
// Proxies external cover preview thumbnails through the server (and its outbound proxy
// for overseas hosts) with strict SSRF protection, size cap, and image magic-byte validation.
func (s *Server) handleCoverProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if err := validateExternalCoverURL(rawURL); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	fetchCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid cover url"})
		return
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Auralis cover proxy)")

	client := s.coverHTTPClient(rawURL, 10*time.Second)
	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "failed to fetch cover image: " + err.Error()})
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": fmt.Sprintf("upstream cover host returned HTTP %d", resp.StatusCode)})
		return
	}

	imgData, err := io.ReadAll(io.LimitReader(resp.Body, maxRemoteCoverBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "failed to read cover image"})
		return
	}
	if len(imgData) == 0 {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "empty cover image"})
		return
	}
	if len(imgData) > maxRemoteCoverBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "cover image exceeds 8 MiB limit"})
		return
	}

	ext, ok := detectCoverImageExt(imgData)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported image format; use JPEG, PNG, or WebP"})
		return
	}

	w.Header().Set("Content-Type", coverContentTypeForExt(ext))
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(len(imgData)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(imgData)
	}
}

// POST /api/tracks/{id}/cover-url (admin only)
func (s *Server) handleTrackCoverURL(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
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
	var body struct {
		URL          string `json:"url"`
		ApplyToAlbum bool   `json:"applyToAlbum"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	rawURL := strings.TrimSpace(body.URL)
	if err := validateExternalCoverURL(rawURL); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	fetchCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid cover url"})
		return
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Auralis cover fetcher)")

	client := s.coverHTTPClient(rawURL, 10*time.Second)
	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "failed to download cover image: " + err.Error()})
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": fmt.Sprintf("upstream cover host returned HTTP %d", resp.StatusCode)})
		return
	}

	imgData, err := io.ReadAll(io.LimitReader(resp.Body, maxRemoteCoverBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "failed to read cover image"})
		return
	}
	if len(imgData) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "empty cover image"})
		return
	}
	if len(imgData) > maxRemoteCoverBytes {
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

	if body.ApplyToAlbum && strings.TrimSpace(tr.AlbumID) != "" {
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
}
