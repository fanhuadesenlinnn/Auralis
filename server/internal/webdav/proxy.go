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
	"sync"
	"sync/atomic"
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
	".webm": "audio/webm",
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
	return c.ScanIncremental(ctx, src, nil, nil)
}

// ScanIncremental traverses a WebDAV source recursively, skips FetchHeadMeta for
// entries whose (URL, Size, LastModified) match existing[URL] (preserving AddedAt),
// and fetches metadata for new/changed files using a bounded 5-worker pool.
func (c *Client) ScanIncremental(
	ctx context.Context,
	src model.Source,
	existing map[string]model.Track,
	onProgress func(done, total int, phase string),
) ([]model.Track, error) {
	if err := ValidateURL(src.URL); err != nil {
		return nil, err
	}
	if onProgress != nil {
		onProgress(0, 0, "discovering")
	}

	baseURL := strings.TrimRight(src.URL, "/") + "/"
	visited := make(map[string]bool)
	dirEntries := make(map[string][]Entry)

	var walk func(current string, depth int) error
	walk = func(current string, depth int) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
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
					if ctx.Err() != nil {
						return ctx.Err()
					}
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

	type audioJob struct {
		idx       int
		entry     Entry
		ext       string
		ct        string
		dirURL    string
		coverURL  string
		lyricsURL string
		prev      model.Track
		hasPrev   bool
	}

	now := time.Now()
	albumMode := model.NormalizeAlbumMode(src.AlbumMode)
	filenamePattern := model.NormalizeFilenamePattern(src.FilenamePattern)

	var jobs []audioJob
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
			coverURL := imgByStem[stemLower]
			if coverURL == "" {
				coverURL = folderCover
			}
			lyricsURL := lrcByStem[stemLower]
			var prev model.Track
			var hasPrev bool
			if existing != nil {
				prev, hasPrev = existing[e.URL]
			}
			jobs = append(jobs, audioJob{
				idx:       len(jobs),
				entry:     e,
				ext:       ext,
				ct:        ct,
				dirURL:    dirURL,
				coverURL:  coverURL,
				lyricsURL: lyricsURL,
				prev:      prev,
				hasPrev:   hasPrev,
			})
		}
	}

	total := len(jobs)
	if onProgress != nil {
		onProgress(0, total, "scanning")
	}

	tracks := make([]model.Track, total)
	var doneCount atomic.Int64
	var progressMu sync.Mutex
	reportProgress := func() {
		d := int(doneCount.Add(1))
		if onProgress != nil {
			progressMu.Lock()
			onProgress(d, total, "scanning")
			progressMu.Unlock()
		}
	}

	var toFetch []audioJob
	for _, job := range jobs {
		if job.hasPrev && webdavEntryUnchanged(job.entry, job.prev) {
			tr := job.prev
			tr.SourceID = src.ID
			tr.CoverPath = job.coverURL
			tr.LyricsPath = job.lyricsURL
			tr.HasCover = job.coverURL != "" || tr.EmbeddedCover
			tr.HasLyrics = job.lyricsURL != ""
			if tr.AddedAt.IsZero() {
				tr.AddedAt = now
			}
			tracks[job.idx] = tr
			reportProgress()
			continue
		}
		toFetch = append(toFetch, job)
	}

	if len(toFetch) > 0 {
		const maxWorkers = 5
		workers := maxWorkers
		if len(toFetch) < workers {
			workers = len(toFetch)
		}
		jobCh := make(chan audioJob, len(toFetch))
		for _, j := range toFetch {
			jobCh <- j
		}
		close(jobCh)

		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for job := range jobCh {
					e := job.entry
					stemRaw := strings.TrimSuffix(e.Name, path.Ext(e.Name))
					title, artist, trackNum := scanner.ParseFilenameWithPattern(stemRaw, filenamePattern)
					folderAlbum, folderArtist := inferFromWebDAVDir(baseURL, job.dirURL)
					relDir := webDAVRelDir(baseURL, job.dirURL)
					albumName := folderAlbum
					if artist == "" && albumMode != model.AlbumModeFolder {
						artist = folderArtist
					}

					albumArtist := ""
					year := 0
					genre := ""
					discNum := 0
					duration := 0
					bitRate := 0
					rgTrack := 0.0
					rgAlbum := 0.0
					embeddedCover := false
					suffix := strings.TrimPrefix(job.ext, ".")
					ct := job.ct
					if ctx.Err() == nil {
						if meta, ok := c.FetchHeadMeta(ctx, e.URL, src, job.ext, e.Size); ok {
							if meta.Title != "" {
								title = meta.Title
							}
							if meta.Artist != "" {
								artist = meta.Artist
							}
							if meta.AlbumArtist != "" {
								albumArtist = meta.AlbumArtist
							}
							if albumMode != model.AlbumModeFolder && meta.Album != "" {
								albumName = meta.Album
							}
							if meta.Year > 0 {
								year = meta.Year
							}
							if meta.Genre != "" {
								genre = meta.Genre
							}
							if meta.Track > 0 {
								trackNum = meta.Track
							}
							if meta.Disc > 0 {
								discNum = meta.Disc
							}
							if meta.Duration > 0 {
								duration = meta.Duration
							}
							if meta.BitRate > 0 {
								bitRate = meta.BitRate
							}
							rgTrack = meta.ReplayGainTrack
							rgAlbum = meta.ReplayGainAlbum
							embeddedCover = meta.HasEmbeddedArt
							if meta.ContainerExt != "" {
								suffix = strings.TrimPrefix(strings.ToLower(meta.ContainerExt), ".")
								if mapped, okCT := audioExts["."+suffix]; okCT {
									ct = mapped
								}
							}
						}
					}

					if albumMode == model.AlbumModeFolder {
						albumName = folderAlbum
					}
					if title == "" {
						title = stemRaw
					}
					if artist == "" {
						artist = "Unknown Artist"
					}

					mod := e.LastModified
					if mod.IsZero() {
						mod = now
					}
					addedAt := now
					if job.hasPrev && !job.prev.AddedAt.IsZero() {
						addedAt = job.prev.AddedAt
					}

					artistID := scanner.StableID("ar", strings.ToLower(artist))
					albumID := ""
					if albumName != "" {
						if albumMode == model.AlbumModeFolder && relDir != "" {
							albumID = scanner.StableID("al", src.ID+"|"+relDir)
						} else {
							albumGroupArtist := albumArtist
							if albumGroupArtist == "" {
								albumGroupArtist = artist
							}
							albumID = scanner.StableID("al", strings.ToLower(albumGroupArtist)+"|"+strings.ToLower(albumName))
						}
					}
					trackID := scanner.StableID("tr", src.ID+"|"+e.URL)

					tracks[job.idx] = model.Track{
						ID:              trackID,
						Title:           title,
						Artist:          artist,
						ArtistID:        artistID,
						AlbumArtist:     albumArtist,
						Album:           albumName,
						AlbumID:         albumID,
						Genre:           genre,
						Year:            year,
						TrackNumber:     trackNum,
						DiscNumber:      discNum,
						Duration:        duration,
						Size:            e.Size,
						BitRate:         bitRate,
						Suffix:          suffix,
						ContentType:     ct,
						SourceID:        src.ID,
						SourceType:      model.SourceWebDAV,
						Location:        e.URL,
						CoverPath:       job.coverURL,
						EmbeddedCover:   embeddedCover,
						HasCover:        job.coverURL != "" || embeddedCover,
						LyricsPath:      job.lyricsURL,
						HasLyrics:       job.lyricsURL != "",
						ReplayGainTrack: rgTrack,
						ReplayGainAlbum: rgAlbum,
						AddedAt:         addedAt,
						ModifiedAt:      mod,
					}
					reportProgress()
				}
			}()
		}
		wg.Wait()
	}

	if albumMode != model.AlbumModeFolder {
		scanner.ConsolidateCompilationAlbums(tracks)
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

func webdavEntryUnchanged(e Entry, prev model.Track) bool {
	// A lossless label with no bitrate was usually a mis-sniffed file. Re-read it.
	if prev.BitRate == 0 && (prev.Suffix == "flac" || strings.EqualFold(prev.ContentType, "audio/flac")) {
		return false
	}
	// Force re-scan when duration is missing on real-sized or container-sensitive audio files,
	// when OGG has corrupt prefix-derived bitrate (>1000 kbps), or when genre needs normalization.
	if prev.Duration == 0 && (e.Size >= 16384 || prev.Suffix == "ogg" || prev.Suffix == "opus" || prev.Suffix == "m4a" || prev.Suffix == "mp4") {
		return false
	}
	if (prev.Suffix == "ogg" || prev.Suffix == "opus") && prev.BitRate > 1000 {
		return false
	}
	if scanner.NormalizeGenre(prev.Genre) != prev.Genre {
		return false
	}
	if prev.Location != e.URL || prev.Size != e.Size {
		return false
	}
	if e.LastModified.IsZero() {
		return false
	}
	return prev.ModifiedAt.Unix() == e.LastModified.Unix()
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

const (
	maxHeadMetaBytes    = 262144
	oggTailMetaBytes    = 65536
	mp4TailMetaBytes    = 262144
)

func (c *Client) fetchRangeBytes(ctx context.Context, targetURL string, src model.Source, start, end int64, maxBytes int64) ([]byte, bool) {
	if start < 0 || end < start {
		return nil, false
	}
	tctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	if src.Username != "" || src.Password != "" {
		req.SetBasicAuth(src.Username, src.Password)
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil && len(data) == 0 {
		return nil, false
	}
	return data, len(data) > 0
}

// FetchHeadMeta fetches the first 256 KiB of a WebDAV audio file via HTTP Range
// and attempts to parse embedded FLAC/ID3v2/MP4/Ogg metadata tags. For Ogg/Opus
// and non-faststart MP4/M4A files whose duration lives at the end of the file,
// it performs a targeted tail Range request to resolve true duration & bitrate.
func (c *Client) FetchHeadMeta(ctx context.Context, targetURL string, src model.Source, ext string, totalSize int64) (scanner.AudioMeta, bool) {
	data, okRange := c.fetchRangeBytes(ctx, targetURL, src, 0, maxHeadMetaBytes-1, maxHeadMetaBytes)
	if !okRange {
		return scanner.AudioMeta{}, false
	}
	parseExt := strings.ToLower(ext)
	if parseExt != "" && !strings.HasPrefix(parseExt, ".") {
		parseExt = "." + parseExt
	}
	if sniffed := scanner.SniffAudioExt(data); sniffed != "" {
		parseExt = sniffed
	}
	meta, ok := scanner.ParseAudioMetaFromBytes(parseExt, data, totalSize)

	// Ogg/Opus: granule position for true duration is in the final pages of the file.
	if (parseExt == ".ogg" || parseExt == ".opus") && totalSize > int64(len(data)) && meta.Duration == 0 {
		tailStart := totalSize - oggTailMetaBytes
		if tailStart < 0 {
			tailStart = 0
		}
		if tailBytes, okTail := c.fetchRangeBytes(ctx, targetURL, src, tailStart, totalSize-1, oggTailMetaBytes); okTail {
			if dur, br, okDur := scanner.ParseOggDurationFromTail(data, tailBytes, totalSize); okDur && dur > 0 {
				meta.Duration = dur
				if br > 0 {
					meta.BitRate = br
				}
				ok = true
			}
		}
	}

	// Non-faststart MP4/M4A: trailing moov box lives at the end of the file.
	if (parseExt == ".m4a" || parseExt == ".mp4" || parseExt == ".aac") && totalSize > int64(len(data)) && meta.Duration == 0 {
		tailStart := totalSize - mp4TailMetaBytes
		if tailStart < 0 {
			tailStart = 0
		}
		if tailBytes, okTail := c.fetchRangeBytes(ctx, targetURL, src, tailStart, totalSize-1, mp4TailMetaBytes); okTail {
			if tailMeta, okMP4 := scanner.ParseMP4MetaFromTail(tailBytes, totalSize); okMP4 {
				if meta.Title == "" {
					meta.Title = tailMeta.Title
				}
				if meta.Artist == "" {
					meta.Artist = tailMeta.Artist
				}
				if meta.AlbumArtist == "" {
					meta.AlbumArtist = tailMeta.AlbumArtist
				}
				if meta.Album == "" {
					meta.Album = tailMeta.Album
				}
				if meta.Genre == "" {
					meta.Genre = tailMeta.Genre
				}
				if meta.Year == 0 {
					meta.Year = tailMeta.Year
				}
				if meta.Track == 0 {
					meta.Track = tailMeta.Track
				}
				if meta.Disc == 0 {
					meta.Disc = tailMeta.Disc
				}
				if tailMeta.Duration > 0 {
					meta.Duration = tailMeta.Duration
				}
				if tailMeta.BitRate > 0 {
					meta.BitRate = tailMeta.BitRate
				}
				if tailMeta.HasEmbeddedArt {
					meta.HasEmbeddedArt = true
				}
				ok = true
			}
		}
	}

	meta.Genre = scanner.NormalizeGenre(meta.Genre)
	if parseExt != "" && !strings.EqualFold(parseExt, ext) {
		meta.ContainerExt = parseExt
		ok = true
	}
	return meta, ok
}

const maxWebDAVCoverBytes = 4 * 1024 * 1024

// FetchEmbeddedCover fetches up to 4 MiB of a WebDAV audio file via HTTP Range
// and extracts embedded cover art (APIC/PIC/PICTURE/covr).
func (c *Client) FetchEmbeddedCover(ctx context.Context, targetURL string, src model.Source, ext string) ([]byte, string, bool) {
	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, "", false
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", maxWebDAVCoverBytes-1))
	if src.Username != "" || src.Password != "" {
		req.SetBasicAuth(src.Username, src.Password)
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
		return nil, "", false
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxWebDAVCoverBytes))
	if err != nil && len(data) == 0 {
		return nil, "", false
	}
	return scanner.ExtractEmbeddedCoverFromBytes(ext, data)
}

// ListSubDirs returns sorted immediate non-hidden subdirectory names under src.URL.
func (c *Client) ListSubDirs(ctx context.Context, src model.Source) ([]string, error) {
	if err := ValidateURL(src.URL); err != nil {
		return nil, err
	}
	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	entries, err := c.propfind(tctx, strings.TrimRight(src.URL, "/")+"/", src.Username, src.Password)
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir && e.Name != "" && !strings.HasPrefix(e.Name, ".") {
			dirs = append(dirs, e.Name)
		}
	}
	sort.Strings(dirs)
	return dirs, nil
}

// JoinURL safely appends relative path segments (percent-encoded) onto a base WebDAV URL.
func JoinURL(baseURL string, relParts ...string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return "", err
	}
	basePath := strings.TrimRight(u.EscapedPath(), "/")
	var b strings.Builder
	b.WriteString(basePath)
	for _, p := range relParts {
		p = strings.TrimSpace(p)
		if p == "" || p == "." || p == ".." {
			continue
		}
		b.WriteByte('/')
		b.WriteString(url.PathEscape(p))
	}
	out := *u
	out.RawPath = b.String()
	decoded, err := url.PathUnescape(out.RawPath)
	if err != nil {
		decoded = out.RawPath
	}
	out.Path = decoded
	return out.String(), nil
}

// EnsureDir creates each missing directory segment under src.URL using WebDAV MKCOL.
func (c *Client) EnsureDir(ctx context.Context, src model.Source, relParts []string) error {
	if len(relParts) == 0 {
		return nil
	}
	if err := ValidateURL(src.URL); err != nil {
		return err
	}
	var cur []string
	for _, part := range relParts {
		part = strings.TrimSpace(part)
		if part == "" || part == "." || part == ".." {
			continue
		}
		cur = append(cur, part)
		dirURL, err := JoinURL(src.URL, cur...)
		if err != nil {
			return err
		}
		dirURL = strings.TrimRight(dirURL, "/") + "/"
		tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		req, err := http.NewRequestWithContext(tctx, "MKCOL", dirURL, nil)
		if err != nil {
			cancel()
			return err
		}
		if src.Username != "" || src.Password != "" {
			req.SetBasicAuth(src.Username, src.Password)
		}
		resp, err := c.HTTPClient.Do(req)
		cancel()
		if err != nil {
			return fmt.Errorf("MKCOL %s: %w", dirURL, err)
		}
		_ = resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusCreated, http.StatusOK, http.StatusNoContent,
			http.StatusMethodNotAllowed, http.StatusMovedPermanently, http.StatusFound:
			// Created or already exists
		default:
			return fmt.Errorf("MKCOL %s returned status %d", dirURL, resp.StatusCode)
		}
	}
	return nil
}

// PutFile uploads a file to WebDAV via HTTP PUT.
func (c *Client) PutFile(ctx context.Context, targetURL string, src model.Source, body io.Reader, size int64, contentType string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, targetURL, body)
	if err != nil {
		return err
	}
	if size >= 0 {
		req.ContentLength = size
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if src.Username != "" || src.Password != "" {
		req.SetBasicAuth(src.Username, src.Password)
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("PUT %s returned status %d", targetURL, resp.StatusCode)
	}
	return nil
}

// DeleteFile deletes a file from WebDAV via HTTP DELETE with Basic Auth.
func (c *Client) DeleteFile(ctx context.Context, targetURL string, src model.Source) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, targetURL, nil)
	if err != nil {
		return err
	}
	if src.Username != "" || src.Password != "" {
		req.SetBasicAuth(src.Username, src.Password)
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("DELETE %s returned status %d", targetURL, resp.StatusCode)
	}
	return nil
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

func webDAVRelDir(baseURL, dirURL string) string {
	bu, err1 := url.Parse(baseURL)
	du, err2 := url.Parse(dirURL)
	if err1 != nil || err2 != nil {
		return ""
	}
	bp := bu.Path
	dp := du.Path
	if d, err := url.PathUnescape(bu.EscapedPath()); err == nil {
		bp = d
	}
	if d, err := url.PathUnescape(du.EscapedPath()); err == nil {
		dp = d
	}
	rel := strings.Trim(strings.TrimPrefix(dp, bp), "/")
	if rel == "." {
		return ""
	}
	return rel
}

func inferFromWebDAVDir(baseURL, dirURL string) (album, artist string) {
	rel := webDAVRelDir(baseURL, dirURL)
	if rel == "" {
		return "", ""
	}
	parts := strings.Split(rel, "/")
	if len(parts) == 1 {
		return parts[0], ""
	}
	return parts[len(parts)-1], parts[len(parts)-2]
}
