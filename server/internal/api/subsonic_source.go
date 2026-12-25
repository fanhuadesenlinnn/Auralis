package api

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"openmusic/server/internal/model"
	"openmusic/server/internal/scanner"
	"openmusic/server/internal/store"
)

const (
	subsonicAPIVersion     = "1.16.1"
	subsonicClientName     = "Auralis"
	subsonicAlbumPageSize  = 500
	subsonicSyncWorkers    = 4
	subsonicCoverCacheCtrl = "private, max-age=604800, stale-while-revalidate=2592000"
)

var (
	subsonicHTTPClient = &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			MaxIdleConns:    32,
			IdleConnTimeout: 90 * time.Second,
		},
	}
	subsonicStreamClient = &http.Client{
		Timeout: 0, // Streaming relies on request context cancellation
		Transport: &http.Transport{
			ResponseHeaderTimeout: 20 * time.Second,
			MaxIdleConns:          32,
			IdleConnTimeout:       90 * time.Second,
		},
	}
)

func validateSubsonicURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("invalid subsonic url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("Subsonic URL must use http:// or https://")
	}
	if strings.TrimSpace(u.Host) == "" {
		return errors.New("Subsonic URL must include a host")
	}
	return nil
}

func randomSubsonicSalt() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("%x", time.Now().UnixNano())
}

// subsonicAuthParams builds standard Subsonic token authentication query params:
// u=<username>&t=md5(password+salt)&s=<salt>&v=1.16.1&c=Auralis&f=json.
func subsonicAuthParams(username, password string) url.Values {
	salt := randomSubsonicSalt()
	sum := md5.Sum([]byte(password + salt))
	token := hex.EncodeToString(sum[:])

	q := url.Values{}
	q.Set("u", username)
	q.Set("t", token)
	q.Set("s", salt)
	q.Set("v", subsonicAPIVersion)
	q.Set("c", subsonicClientName)
	q.Set("f", "json")
	return q
}

func buildSubsonicURL(baseURL, endpoint string, params url.Values) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		return "", errors.New("empty subsonic base url")
	}
	ep := strings.TrimLeft(endpoint, "/")
	var full string
	if strings.HasSuffix(trimmed, "/rest") {
		full = trimmed + "/" + ep
	} else {
		full = trimmed + "/rest/" + ep
	}
	u, err := url.Parse(full)
	if err != nil {
		return "", err
	}
	u.RawQuery = params.Encode()
	return u.String(), nil
}

type subsonicAPIError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type subsonicPingEnvelope struct {
	SubsonicResponse struct {
		Status string            `json:"status"`
		Error  *subsonicAPIError `json:"error,omitempty"`
	} `json:"subsonic-response"`
}

type subsonicAlbumSummary struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Artist   string `json:"artist"`
	CoverArt string `json:"coverArt"`
	Year     int    `json:"year"`
}

type subsonicAlbumList2Envelope struct {
	SubsonicResponse struct {
		Status     string            `json:"status"`
		Error      *subsonicAPIError `json:"error,omitempty"`
		AlbumList2 struct {
			Album []subsonicAlbumSummary `json:"album"`
		} `json:"albumList2"`
	} `json:"subsonic-response"`
}

type subsonicSong struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Album       string `json:"album"`
	Artist      string `json:"artist"`
	Track       int    `json:"track"`
	DiscNumber  int    `json:"discNumber"`
	Year        int    `json:"year"`
	Genre       string `json:"genre"`
	CoverArt    string `json:"coverArt"`
	Size        int64  `json:"size"`
	ContentType string `json:"contentType"`
	Suffix      string `json:"suffix"`
	Duration    int    `json:"duration"`
	BitRate     int    `json:"bitRate"`
	Created     string `json:"created"`
}

type subsonicAlbumEnvelope struct {
	SubsonicResponse struct {
		Status string            `json:"status"`
		Error  *subsonicAPIError `json:"error,omitempty"`
		Album  struct {
			ID       string         `json:"id"`
			Name     string         `json:"name"`
			Artist   string         `json:"artist"`
			CoverArt string         `json:"coverArt"`
			Year     int            `json:"year"`
			Song     []subsonicSong `json:"song"`
		} `json:"album"`
	} `json:"subsonic-response"`
}

func subsonicStatusError(status string, apiErr *subsonicAPIError) error {
	if status == "ok" {
		return nil
	}
	if apiErr != nil && strings.TrimSpace(apiErr.Message) != "" {
		return fmt.Errorf("subsonic error (%d): %s", apiErr.Code, apiErr.Message)
	}
	if status == "" {
		return errors.New("invalid subsonic response: missing status")
	}
	return fmt.Errorf("subsonic error: status=%s", status)
}

func doSubsonicJSON(ctx context.Context, src model.Source, endpoint string, extra url.Values, out any) error {
	params := subsonicAuthParams(src.Username, src.Password)
	for k, vals := range extra {
		for _, v := range vals {
			params.Set(k, v)
		}
	}
	targetURL, err := buildSubsonicURL(src.URL, endpoint, params)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return err
	}
	resp, err := subsonicHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("subsonic %s returned status %d", endpoint, resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16*1024*1024)).Decode(out); err != nil {
		return fmt.Errorf("decode subsonic %s response: %w", endpoint, err)
	}
	return nil
}

// pingSubsonicSource verifies connectivity and credentials against /rest/ping.view.
func pingSubsonicSource(ctx context.Context, src model.Source) error {
	if err := validateSubsonicURL(src.URL); err != nil {
		return err
	}
	var env subsonicPingEnvelope
	if err := doSubsonicJSON(ctx, src, "ping.view", nil, &env); err != nil {
		return err
	}
	return subsonicStatusError(env.SubsonicResponse.Status, env.SubsonicResponse.Error)
}

// syncSubsonicSource verifies connectivity via /rest/ping.view, pages through
// /rest/getAlbumList2.view, and fetches album tracks via /rest/getAlbum.view
// with bounded concurrency (4 workers).
func syncSubsonicSource(ctx context.Context, src model.Source) ([]model.Track, error) {
	if err := pingSubsonicSource(ctx, src); err != nil {
		return nil, fmt.Errorf("subsonic ping failed: %w", err)
	}

	var albums []subsonicAlbumSummary
	seenAlbums := make(map[string]struct{})
	for offset := 0; ; offset += subsonicAlbumPageSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		extra := url.Values{}
		extra.Set("type", "alphabeticalByName")
		extra.Set("size", strconv.Itoa(subsonicAlbumPageSize))
		extra.Set("offset", strconv.Itoa(offset))

		var env subsonicAlbumList2Envelope
		if err := doSubsonicJSON(ctx, src, "getAlbumList2.view", extra, &env); err != nil {
			return nil, fmt.Errorf("getAlbumList2 offset=%d: %w", offset, err)
		}
		if err := subsonicStatusError(env.SubsonicResponse.Status, env.SubsonicResponse.Error); err != nil {
			return nil, fmt.Errorf("getAlbumList2 offset=%d: %w", offset, err)
		}
		page := env.SubsonicResponse.AlbumList2.Album
		if len(page) == 0 {
			break
		}
		for _, al := range page {
			if al.ID == "" {
				continue
			}
			if _, ok := seenAlbums[al.ID]; ok {
				continue
			}
			seenAlbums[al.ID] = struct{}{}
			albums = append(albums, al)
		}
		if len(page) < subsonicAlbumPageSize {
			break
		}
	}

	if len(albums) == 0 {
		return []model.Track{}, nil
	}

	workerCount := subsonicSyncWorkers
	if len(albums) < workerCount {
		workerCount = len(albums)
	}

	albumCh := make(chan subsonicAlbumSummary, len(albums))
	for _, al := range albums {
		albumCh <- al
	}
	close(albumCh)

	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		all      []model.Track
		seenSong = make(map[string]struct{})
		firstErr error
	)

	now := time.Now()
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for al := range albumCh {
				if err := ctx.Err(); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					return
				}
				extra := url.Values{}
				extra.Set("id", al.ID)
				var env subsonicAlbumEnvelope
				if err := doSubsonicJSON(ctx, src, "getAlbum.view", extra, &env); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = fmt.Errorf("getAlbum %s: %w", al.ID, err)
					}
					mu.Unlock()
					continue
				}
				if err := subsonicStatusError(env.SubsonicResponse.Status, env.SubsonicResponse.Error); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = fmt.Errorf("getAlbum %s: %w", al.ID, err)
					}
					mu.Unlock()
					continue
				}

				albumName := strings.TrimSpace(env.SubsonicResponse.Album.Name)
				if albumName == "" {
					albumName = strings.TrimSpace(al.Name)
				}
				albumArtist := strings.TrimSpace(env.SubsonicResponse.Album.Artist)
				if albumArtist == "" {
					albumArtist = strings.TrimSpace(al.Artist)
				}
				albumYear := env.SubsonicResponse.Album.Year
				if albumYear == 0 {
					albumYear = al.Year
				}

				localTracks := make([]model.Track, 0, len(env.SubsonicResponse.Album.Song))
				for _, song := range env.SubsonicResponse.Album.Song {
					songID := strings.TrimSpace(song.ID)
					if songID == "" {
						continue
					}
					title := strings.TrimSpace(song.Title)
					if title == "" {
						title = songID
					}
					artist := strings.TrimSpace(song.Artist)
					if artist == "" {
						artist = albumArtist
					}
					if artist == "" {
						artist = "Unknown Artist"
					}
					trAlbum := strings.TrimSpace(song.Album)
					if trAlbum == "" {
						trAlbum = albumName
					}
					year := song.Year
					if year == 0 {
						year = albumYear
					}
					suffix := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(song.Suffix), "."))
					ct := strings.TrimSpace(song.ContentType)
					if ct == "" && suffix != "" {
						ct = mime.TypeByExtension("." + suffix)
					}
					if ct == "" {
						ct = "audio/mpeg"
					}

					artistID := scanner.StableID("ar", strings.ToLower(artist))
					albumID := ""
					if trAlbum != "" {
						groupArtist := albumArtist
						if groupArtist == "" {
							groupArtist = artist
						}
						albumID = scanner.StableID("al", strings.ToLower(groupArtist)+"|"+strings.ToLower(trAlbum))
					}

					coverPath := ""
					hasCover := false
					if coverArt := strings.TrimSpace(song.CoverArt); coverArt != "" {
						coverPath = "subsonic:" + coverArt
						hasCover = true
					}

					addedAt := now
					if ts := strings.TrimSpace(song.Created); ts != "" {
						if parsed, err := time.Parse(time.RFC3339Nano, ts); err == nil {
							addedAt = parsed
						} else if parsed, err := time.Parse(time.RFC3339, ts); err == nil {
							addedAt = parsed
						}
					}

					localTracks = append(localTracks, model.Track{
						ID:           scanner.StableID("tr", src.ID+"|"+songID),
						Title:        title,
						Artist:       artist,
						ArtistID:     artistID,
						AlbumArtist:  albumArtist,
						Album:        trAlbum,
						AlbumID:      albumID,
						Genre:        scanner.NormalizeGenre(song.Genre),
						Year:         year,
						TrackNumber:  song.Track,
						DiscNumber:   song.DiscNumber,
						Duration:     song.Duration,
						Size:         song.Size,
						BitRate:      song.BitRate,
						Suffix:       suffix,
						ContentType:  ct,
						SourceID:     src.ID,
						SourceType:   model.SourceSubsonic,
						Location:     songID,
						CoverPath:    coverPath,
						HasCover:     hasCover,
						CanonicalKey: store.CanonicalTrackKey(artist, title),
						AddedAt:      addedAt,
						ModifiedAt:   addedAt,
					})
				}

				mu.Lock()
				for _, tr := range localTracks {
					if _, dup := seenSong[tr.Location]; dup {
						continue
					}
					seenSong[tr.Location] = struct{}{}
					all = append(all, tr)
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if len(all) == 0 && firstErr != nil {
		return nil, firstErr
	}

	sort.Slice(all, func(i, j int) bool {
		if all[i].Album != all[j].Album {
			return all[i].Album < all[j].Album
		}
		if all[i].DiscNumber != all[j].DiscNumber {
			return all[i].DiscNumber < all[j].DiscNumber
		}
		if all[i].TrackNumber != all[j].TrackNumber {
			return all[i].TrackNumber < all[j].TrackNumber
		}
		return all[i].Title < all[j].Title
	})
	return all, nil
}

func openSubsonicStream(ctx context.Context, tr model.Track, src model.Source) (io.ReadCloser, error) {
	params := subsonicAuthParams(src.Username, src.Password)
	params.Set("id", tr.Location)
	targetURL, err := buildSubsonicURL(src.URL, "stream.view", params)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := subsonicStreamClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("upstream subsonic stream returned status %d", resp.StatusCode)
	}
	return resp.Body, nil
}

// streamSubsonicTrack proxies /rest/stream.view?id=<tr.Location> with Range and
// audio content headers forwarded cleanly.
func streamSubsonicTrack(w http.ResponseWriter, r *http.Request, tr model.Track, src model.Source) error {
	params := subsonicAuthParams(src.Username, src.Password)
	params.Set("id", tr.Location)
	targetURL, err := buildSubsonicURL(src.URL, "stream.view", params)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil)
	if err != nil {
		return err
	}
	if rng := r.Header.Get("Range"); rng != "" {
		req.Header.Set("Range", rng)
	}
	if ifRange := r.Header.Get("If-Range"); ifRange != "" {
		req.Header.Set("If-Range", ifRange)
	}

	resp, err := subsonicStreamClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("upstream subsonic stream returned status %d", resp.StatusCode)
	}

	ct := resp.Header.Get("Content-Type")
	if ct == "" || ct == "application/octet-stream" {
		if tr.ContentType != "" {
			ct = tr.ContentType
		} else if tr.Suffix != "" {
			ct = mime.TypeByExtension("." + tr.Suffix)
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
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, resp.Body)
	}
	return nil
}

// serveSubsonicCover proxies /rest/getCoverArt.view?id=<coverID>&size=500 with
// long-lived private cache headers. Returns true if the cover was served.
func serveSubsonicCover(w http.ResponseWriter, r *http.Request, coverID string, src model.Source) bool {
	params := subsonicAuthParams(src.Username, src.Password)
	params.Set("id", coverID)
	params.Set("size", "500")
	targetURL, err := buildSubsonicURL(src.URL, "getCoverArt.view", params)
	if err != nil {
		return false
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil)
	if err != nil {
		return false
	}
	resp, err := subsonicHTTPClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return false
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "image/jpeg"
	}
	w.Header().Set("Content-Type", ct)
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		w.Header().Set("Content-Length", cl)
	}
	w.Header().Set("Cache-Control", subsonicCoverCacheCtrl)
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, resp.Body)
	}
	return true
}
