package webdav

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"openmusic/server/internal/model"
	"openmusic/server/internal/scanner"
)

const propfindBody = `<?xml version="1.0" encoding="utf-8" ?>
<D:propfind xmlns:D="DAV:">
  <D:prop>
    <D:resourcetype/>
    <D:getcontentlength/>
    <D:getcontenttype/>
    <D:getlastmodified/>
  </D:prop>
</D:propfind>`

var audioExts = map[string]string{
	".mp3":  "audio/mpeg",
	".flac": "audio/flac",
	".m4a":  "audio/mp4",
	".wav":  "audio/wav",
	".ogg":  "audio/ogg",
	".aac":  "audio/aac",
	".opus": "audio/opus",
}

var coverNames = map[string]bool{
	"cover.jpg":   true,
	"cover.jpeg":  true,
	"cover.png":   true,
	"cover.webp":  true,
	"folder.jpg":  true,
	"folder.jpeg": true,
	"folder.png":  true,
	"front.jpg":   true,
	"front.png":   true,
}

type multistatus struct {
	Responses []davResponse `xml:"response"`
}

type davResponse struct {
	Href     string   `xml:"href"`
	PropStat propStat `xml:"propstat"`
}

type propStat struct {
	Prop   davProp `xml:"prop"`
	Status string  `xml:"status"`
}

type davProp struct {
	ResourceType     resourceType `xml:"resourcetype"`
	GetContentLength string       `xml:"getcontentlength"`
	GetContentType   string       `xml:"getcontenttype"`
	GetLastModified  string       `xml:"getlastmodified"`
}

type resourceType struct {
	Collection *struct{} `xml:"collection"`
}

// Entry represents a discovered WebDAV file or directory.
type Entry struct {
	URL          string
	Name         string
	IsDir        bool
	Size         int64
	ContentType  string
	LastModified time.Time
}

// Client handles WebDAV directory scanning and HTTP Range streaming proxy.
type Client struct {
	HTTPClient *http.Client
	MaxDepth   int
}

// NewClient constructs a WebDAV client with safe defaults.
func NewClient() *Client {
	return &Client{
		HTTPClient: &http.Client{
			Timeout: 0, // Streaming responses rely on request context cancellation
			Transport: &http.Transport{
				ResponseHeaderTimeout: 20 * time.Second,
				MaxIdleConns:          32,
				IdleConnTimeout:       90 * time.Second,
			},
		},
		MaxDepth: 8,
	}
}

// ValidateURL ensures a WebDAV URL uses http or https.
func ValidateURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("invalid url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("WebDAV URL must use http:// or https://")
	}
	if u.Host == "" {
		return errors.New("WebDAV URL must include a host")
	}
	return nil
}

// Test verifies connectivity to a WebDAV source with a Depth: 1 PROPFIND.
func (c *Client) Test(ctx context.Context, src model.Source) (int, error) {
	if err := ValidateURL(src.URL); err != nil {
		return 0, err
	}
	tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	entries, err := c.propfind(tctx, src.URL, src.Username, src.Password)
	if err != nil {
		return 0, err
	}
	return len(entries), nil
}

// Scan traverses a WebDAV source recursively and returns indexed tracks.
func (c *Client) Scan(ctx context.Context, src model.Source) ([]model.Track, error) {
	if err := ValidateURL(src.URL); err != nil {
		return nil, err
	}
	baseURL := strings.TrimRight(src.URL, "/") + "/"
	visited := make(map[string]bool)
	dirEntries := make(map[string][]Entry)

	var walk func(current string, depth int) error
	walk = func(current string, depth int) error {
		if depth > c.MaxDepth {
			return nil
		}
		norm := strings.TrimRight(current, "/") + "/"
		if visited[norm] {
			return nil
		}
		visited[norm] = true

		tctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		entries, err := c.propfind(tctx, norm, src.Username, src.Password)
		cancel()
		if err != nil {
			return err
		}
		dirEntries[norm] = entries
		for _, e := range entries {
			if e.IsDir {
				if err := walk(e.URL, depth+1); err != nil {
					// Continue scanning sibling directories when one fails
					continue
				}
			}
		}
		return nil
	}

	if err := walk(baseURL, 0); err != nil {
		return nil, err
	}

	var tracks []model.Track
	now := time.Now()
	for dirURL, entries := range dirEntries {
		folderCover := ""
		lrcByStem := make(map[string]string)
		imgByStem := make(map[string]string)

		for _, e := range entries {
			if e.IsDir {
				continue
			}
			lower := strings.ToLower(e.Name)
			ext := path.Ext(lower)
			stem := strings.TrimSuffix(lower, ext)
			if coverNames[lower] && folderCover == "" {
				folderCover = e.URL
			}
			switch ext {
			case ".lrc":
				lrcByStem[stem] = e.URL
			case ".jpg", ".jpeg", ".png", ".webp":
				imgByStem[stem] = e.URL
			}
		}

		for _, e := range entries {
			if e.IsDir {
				continue
			}
			ext := strings.ToLower(path.Ext(e.Name))
			ct, ok := audioExts[ext]
			if !ok {
				continue
			}
			stemRaw := strings.TrimSuffix(e.Name, path.Ext(e.Name))
			stemLower := strings.ToLower(stemRaw)
			title, artist, trackNum := scanner.ParseFilename(stemRaw)
			albumName, folderArtist := inferFromWebDAVDir(baseURL, dirURL)
			if artist == "" {
				artist = folderArtist
			}
			if artist == "" {
				artist = "Unknown Artist"
			}
			if albumName == "" {
				albumName = "Singles"
			}

			coverURL := imgByStem[stemLower]
			if coverURL == "" {
				coverURL = folderCover
			}
			lyricsURL := lrcByStem[stemLower]

			mod := e.LastModified
			if mod.IsZero() {
				mod = now
			}
			artistID := scanner.StableID("ar", strings.ToLower(artist))
			albumID := scanner.StableID("al", strings.ToLower(artist)+"|"+strings.ToLower(albumName))
			trackID := scanner.StableID("tr", src.ID+"|"+e.URL)

			tracks = append(tracks, model.Track{
				ID:          trackID,
				Title:       title,
				Artist:      artist,
				ArtistID:    artistID,
				Album:       albumName,
				AlbumID:     albumID,
				TrackNumber: trackNum,
				Size:        e.Size,
				Suffix:      strings.TrimPrefix(ext, "."),
				ContentType: ct,
				SourceID:    src.ID,
				SourceType:  model.SourceWebDAV,
				Location:    e.URL,
				CoverPath:   coverURL,
				HasCover:    coverURL != "",
				LyricsPath:  lyricsURL,
				HasLyrics:   lyricsURL != "",
				AddedAt:     now,
				ModifiedAt:  mod,
			})
		}
	}

	sort.Slice(tracks, func(i, j int) bool {
		if tracks[i].Album != tracks[j].Album {
			return tracks[i].Album < tracks[j].Album
		}
		if tracks[i].TrackNumber != tracks[j].TrackNumber {
			return tracks[i].TrackNumber < tracks[j].TrackNumber
		}
		return tracks[i].Title < tracks[j].Title
	})
	return tracks, nil
}

// Stream proxies an audio/image/lyrics resource from WebDAV with HTTP Range passthrough.
func (c *Client) Stream(w http.ResponseWriter, r *http.Request, targetURL string, src model.Source, fallbackContentType string) error {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil)
	if err != nil {
		return err
	}
	if src.Username != "" || src.Password != "" {
		req.SetBasicAuth(src.Username, src.Password)
	}
	if rng := r.Header.Get("Range"); rng != "" {
		req.Header.Set("Range", rng)
	}
	if ifRange := r.Header.Get("If-Range"); ifRange != "" {
		req.Header.Set("If-Range", ifRange)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("upstream webdav returned status %d", resp.StatusCode)
	}

	ct := resp.Header.Get("Content-Type")
	if ct == "" || ct == "application/octet-stream" {
		if fallbackContentType != "" {
			ct = fallbackContentType
		} else if guessed := mime.TypeByExtension(strings.ToLower(path.Ext(targetURL))); guessed != "" {
			ct = guessed
		}
	}
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		w.Header().Set("Content-Length", cl)
	}
	if cr := resp.Header.Get("Content-Range"); cr != "" {
		w.Header().Set("Content-Range", cr)
	}
	if ar := resp.Header.Get("Accept-Ranges"); ar != "" {
		w.Header().Set("Accept-Ranges", ar)
	} else {
		w.Header().Set("Accept-Ranges", "bytes")
	}
	if etag := resp.Header.Get("ETag"); etag != "" {
		w.Header().Set("ETag", etag)
	}
	if lm := resp.Header.Get("Last-Modified"); lm != "" {
		w.Header().Set("Last-Modified", lm)
	}

	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
	return nil
}

// OpenStream opens a raw GET stream from WebDAV (used as stdin for ffmpeg transcoding).
func (c *Client) OpenStream(ctx context.Context, targetURL string, src model.Source) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	if src.Username != "" || src.Password != "" {
		req.SetBasicAuth(src.Username, src.Password)
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("upstream webdav returned status %d", resp.StatusCode)
	}
	return resp.Body, nil
}

// FetchText retrieves a small text file (such as .lrc lyrics) from WebDAV.
func (c *Client) FetchText(ctx context.Context, targetURL string, src model.Source, maxBytes int64) (string, error) {
	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", err
	}
	if src.Username != "" || src.Password != "" {
		req.SetBasicAuth(src.Username, src.Password)
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("webdav returned status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (c *Client) propfind(ctx context.Context, targetURL, user, pass string) ([]Entry, error) {
	req, err := http.NewRequestWithContext(ctx, "PROPFIND", targetURL, bytes.NewBufferString(propfindBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Depth", "1")
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	if user != "" || pass != "" {
		req.SetBasicAuth(user, pass)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusMultiStatus && resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("PROPFIND %s returned status %d", targetURL, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return nil, err
	}

	var ms multistatus
	if err := xml.Unmarshal(body, &ms); err != nil {
		return nil, fmt.Errorf("parse webdav xml: %w", err)
	}

	baseParsed, err := url.Parse(targetURL)
	if err != nil {
		return nil, err
	}
	basePathNorm := strings.TrimRight(baseParsed.EscapedPath(), "/")

	var entries []Entry
	for _, r := range ms.Responses {
		href := strings.TrimSpace(r.Href)
		if href == "" {
			continue
		}
		refParsed, err := url.Parse(href)
		if err != nil {
			continue
		}
		resolved := baseParsed.ResolveReference(refParsed)
		resolvedPathNorm := strings.TrimRight(resolved.EscapedPath(), "/")
		// Skip the directory itself returned in PROPFIND Depth: 1
		if resolvedPathNorm == basePathNorm {
			continue
		}

		decodedPath, err := url.PathUnescape(resolved.EscapedPath())
		if err != nil {
			decodedPath = resolved.Path
		}
		name := path.Base(strings.TrimRight(decodedPath, "/"))
		isDir := r.PropStat.Prop.ResourceType.Collection != nil || strings.HasSuffix(href, "/")
		size, _ := strconv.ParseInt(strings.TrimSpace(r.PropStat.Prop.GetContentLength), 10, 64)
		modTime, _ := http.ParseTime(strings.TrimSpace(r.PropStat.Prop.GetLastModified))

		entries = append(entries, Entry{
			URL:          resolved.String(),
			Name:         name,
			IsDir:        isDir,
			Size:         size,
			ContentType:  strings.TrimSpace(r.PropStat.Prop.GetContentType),
			LastModified: modTime,
		})
	}
	return entries, nil
}

func inferFromWebDAVDir(baseURL, dirURL string) (album, artist string) {
	bu, err1 := url.Parse(baseURL)
	du, err2 := url.Parse(dirURL)
	if err1 != nil || err2 != nil {
		return "", ""
	}
	rel := strings.Trim(strings.TrimPrefix(du.Path, bu.Path), "/")
	if rel == "" {
		return "", ""
	}
	parts := strings.Split(rel, "/")
	if len(parts) == 1 {
		return parts[0], ""
	}
	return parts[len(parts)-1], parts[len(parts)-2]
}
