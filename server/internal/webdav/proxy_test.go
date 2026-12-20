package webdav

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"openmusic/server/internal/model"
)

func davMultistatus(entries ...string) string {
	return `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:">
` + strings.Join(entries, "\n") + `
</D:multistatus>`
}

func davFile(href, size, modified string) string {
	return fmt.Sprintf(`<D:response><D:href>%s</D:href><D:propstat><D:prop>
<D:getcontentlength>%s</D:getcontentlength>
<D:getcontenttype>application/octet-stream</D:getcontenttype>
<D:getlastmodified>%s</D:getlastmodified>
</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>`, href, size, modified)
}

func davDir(href string) string {
	return fmt.Sprintf(`<D:response><D:href>%s</D:href><D:propstat><D:prop>
<D:resourcetype><D:collection/></D:resourcetype>
</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>`, href)
}

func TestValidateURL(t *testing.T) {
	valid := []string{"http://nas.local/dav", "https://nas.local:5006/music/"}
	for _, raw := range valid {
		if err := ValidateURL(raw); err != nil {
			t.Errorf("ValidateURL(%q) unexpected error: %v", raw, err)
		}
	}
	invalid := []string{"", "ftp://nas.local/dav", "file:///etc/passwd", "http://", "not a url"}
	for _, raw := range invalid {
		if err := ValidateURL(raw); err == nil {
			t.Errorf("ValidateURL(%q) should fail", raw)
		}
	}
}

func TestTestConnectivity(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PROPFIND" {
			t.Errorf("method = %s, want PROPFIND", r.Method)
		}
		if r.Header.Get("Depth") != "1" {
			t.Errorf("Depth = %q, want 1", r.Header.Get("Depth"))
		}
		user, pass, ok := r.BasicAuth()
		if !ok || user != "alice" || pass != "secret" {
			t.Errorf("basic auth = %q/%q ok=%v", user, pass, ok)
		}
		w.WriteHeader(http.StatusMultiStatus)
		io.WriteString(w, davMultistatus(davDir("/dav/"), davFile("/dav/a.mp3", "10", "Mon, 02 Jan 2006 15:04:05 GMT")))
	}))
	defer srv.Close()

	c := NewClient()
	n, err := c.Test(context.Background(), model.Source{URL: srv.URL + "/dav", Username: "alice", Password: "secret"})
	if err != nil {
		t.Fatalf("Test failed: %v", err)
	}
	if n != 1 {
		t.Fatalf("entries = %d, want 1 (self entry skipped)", n)
	}
}

func TestTestConnectivityErrors(t *testing.T) {
	c := NewClient()
	if _, err := c.Test(context.Background(), model.Source{URL: "ftp://bad"}); err == nil {
		t.Fatal("invalid URL should fail")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusUnauthorized)
	}))
	defer srv.Close()
	if _, err := c.Test(context.Background(), model.Source{URL: srv.URL}); err == nil {
		t.Fatal("401 PROPFIND should fail")
	}

	badXML := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMultiStatus)
		io.WriteString(w, "<not-xml")
	}))
	defer badXML.Close()
	if _, err := c.Test(context.Background(), model.Source{URL: badXML.URL}); err == nil {
		t.Fatal("malformed XML should fail")
	}
}

func TestScanRecursesAndParsesEntries(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMultiStatus)
		switch r.URL.Path {
		case "/dav/":
			io.WriteString(w, davMultistatus(
				davDir("/dav/"),
				davDir("/dav/Artist/"),
			))
		case "/dav/Artist/":
			io.WriteString(w, davMultistatus(
				davDir("/dav/Artist/"),
				davDir("/dav/Artist/Album/"),
			))
		case "/dav/Artist/Album/":
			io.WriteString(w, davMultistatus(
				davDir("/dav/Artist/Album/"),
				davFile("/dav/Artist/Album/cover.jpg", "100", "Mon, 02 Jan 2006 15:04:05 GMT"),
				davFile("/dav/Artist/Album/01 - Song One.mp3", "2048", "Mon, 02 Jan 2006 15:04:05 GMT"),
				davFile("/dav/Artist/Album/01 - Song One.lrc", "50", "Mon, 02 Jan 2006 15:04:05 GMT"),
				davFile("/dav/Artist/Album/notes.txt", "5", "Mon, 02 Jan 2006 15:04:05 GMT"),
			))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient()
	src := model.Source{ID: "src_1", URL: srv.URL + "/dav", Username: "u", Password: "p"}
	tracks, err := c.Scan(context.Background(), src)
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	if len(tracks) != 1 {
		t.Fatalf("tracks = %d, want 1", len(tracks))
	}
	tr := tracks[0]
	if tr.Title != "Song One" || tr.TrackNumber != 1 {
		t.Errorf("title/number = %q/%d", tr.Title, tr.TrackNumber)
	}
	if tr.Artist != "Artist" || tr.Album != "Album" {
		t.Errorf("artist/album = %q/%q", tr.Artist, tr.Album)
	}
	if !strings.HasSuffix(tr.Location, "/dav/Artist/Album/01%20-%20Song%20One.mp3") &&
		!strings.HasSuffix(tr.Location, "/dav/Artist/Album/01 - Song One.mp3") {
		t.Errorf("location = %q", tr.Location)
	}
	if !tr.HasCover || !strings.HasSuffix(tr.CoverPath, "cover.jpg") {
		t.Errorf("cover = %q hasCover=%v", tr.CoverPath, tr.HasCover)
	}
	if !tr.HasLyrics || !strings.HasSuffix(tr.LyricsPath, "01%20-%20Song%20One.lrc") &&
		!strings.HasSuffix(tr.LyricsPath, "01 - Song One.lrc") {
		t.Errorf("lyrics = %q hasLyrics=%v", tr.LyricsPath, tr.HasLyrics)
	}
	if tr.SourceID != "src_1" || tr.SourceType != model.SourceWebDAV {
		t.Errorf("source = %q/%q", tr.SourceID, tr.SourceType)
	}
	if tr.Size != 2048 || tr.Suffix != "mp3" || tr.ContentType != "audio/mpeg" {
		t.Errorf("size/suffix/contentType = %d/%q/%q", tr.Size, tr.Suffix, tr.ContentType)
	}
}

func TestScanMaxDepthAndValidation(t *testing.T) {
	c := NewClient()
	if _, err := c.Scan(context.Background(), model.Source{URL: "ftp://x"}); err == nil {
		t.Fatal("invalid URL should fail")
	}

	c.MaxDepth = 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMultiStatus)
		io.WriteString(w, davMultistatus(
			davDir("/"),
			davDir("/sub/"),
		))
	}))
	defer srv.Close()
	tracks, err := c.Scan(context.Background(), model.Source{ID: "s", URL: srv.URL})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	if len(tracks) != 0 {
		t.Fatalf("expected no tracks with MaxDepth=0, got %d", len(tracks))
	}
}

func TestStreamPassesThroughRangeAndHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=0-3" {
			t.Errorf("Range header = %q", r.Header.Get("Range"))
		}
		if r.Header.Get("If-Range") != `"etag1"` {
			t.Errorf("If-Range header = %q", r.Header.Get("If-Range"))
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", "4")
		w.Header().Set("Content-Range", "bytes 0-3/10")
		w.Header().Set("ETag", `"etag1"`)
		w.WriteHeader(http.StatusPartialContent)
		io.WriteString(w, "ABCD")
	}))
	defer srv.Close()

	c := NewClient()
	req := httptest.NewRequest(http.MethodGet, "/api/stream/x", nil)
	req.Header.Set("Range", "bytes=0-3")
	req.Header.Set("If-Range", `"etag1"`)
	rec := httptest.NewRecorder()
	err := c.Stream(rec, req, srv.URL+"/x.mp3", model.Source{}, "audio/mpeg")
	if err != nil {
		t.Fatalf("Stream failed: %v", err)
	}
	if rec.Code != http.StatusPartialContent {
		t.Errorf("status = %d, want 206", rec.Code)
	}
	if rec.Body.String() != "ABCD" {
		t.Errorf("body = %q", rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "audio/mpeg" {
		t.Errorf("content-type = %q", rec.Header().Get("Content-Type"))
	}
	if rec.Header().Get("Content-Range") != "bytes 0-3/10" {
		t.Errorf("content-range = %q", rec.Header().Get("Content-Range"))
	}
	if rec.Header().Get("Accept-Ranges") != "bytes" {
		t.Errorf("accept-ranges = %q", rec.Header().Get("Accept-Ranges"))
	}
	if rec.Header().Get("ETag") != `"etag1"` {
		t.Errorf("etag = %q", rec.Header().Get("ETag"))
	}
}

func TestStreamErrorsOnUpstreamFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer srv.Close()

	c := NewClient()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/stream/x", nil)
	err := c.Stream(rec, req, srv.URL+"/x.mp3", model.Source{}, "audio/mpeg")
	if err == nil {
		t.Fatal("expected error for upstream 401")
	}
	if rec.Code == http.StatusUnauthorized {
		t.Fatal("upstream 401 must not be passed through to client")
	}
}

func TestOpenStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/unauthorized" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		user, pass, _ := r.BasicAuth()
		if user != "u" || pass != "p" {
			t.Errorf("basic auth = %q/%q", user, pass)
		}
		io.WriteString(w, "audio-bytes")
	}))
	defer srv.Close()

	c := NewClient()
	rc, err := c.OpenStream(context.Background(), srv.URL+"/a.mp3", model.Source{Username: "u", Password: "p"})
	if err != nil {
		t.Fatalf("OpenStream failed: %v", err)
	}
	data, _ := io.ReadAll(rc)
	rc.Close()
	if string(data) != "audio-bytes" {
		t.Errorf("data = %q", data)
	}

	if _, err := c.OpenStream(context.Background(), srv.URL+"/unauthorized", model.Source{}); err == nil {
		t.Fatal("expected error on upstream 401")
	}

	if _, err := c.OpenStream(context.Background(), "http://[::1", model.Source{}); err == nil {
		t.Fatal("expected error on invalid URL")
	}
}

func TestFetchText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.lrc":
			io.WriteString(w, "[00:00.00]hello world lyrics")
		case "/missing":
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient()
	text, err := c.FetchText(context.Background(), srv.URL+"/ok.lrc", model.Source{}, 100)
	if err != nil {
		t.Fatalf("FetchText failed: %v", err)
	}
	if text != "[00:00.00]hello world lyrics" {
		t.Errorf("text = %q", text)
	}

	text, err = c.FetchText(context.Background(), srv.URL+"/ok.lrc", model.Source{}, 5)
	if err != nil {
		t.Fatalf("FetchText truncated failed: %v", err)
	}
	if text != "[00:0" {
		t.Errorf("truncated text = %q", text)
	}

	if _, err := c.FetchText(context.Background(), srv.URL+"/missing", model.Source{}, 100); err == nil {
		t.Fatal("expected error on 404")
	}
}

func TestPropfindSkipsSelfAndResolvesRelativeHrefs(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, davMultistatus(
			davDir("/dav/"),
			davFile("song.flac", "99", "Mon, 02 Jan 2006 15:04:05 GMT"),
		))
	}))
	defer srv.Close()

	c := NewClient()
	entries, err := c.propfind(context.Background(), srv.URL+"/dav/", "", "")
	if err != nil {
		t.Fatalf("propfind failed: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1 (self entry skipped)", len(entries))
	}
	if entries[0].Name != "song.flac" || entries[0].Size != 99 || !strings.HasSuffix(entries[0].URL, "/dav/song.flac") {
		t.Errorf("entry = %+v", entries[0])
	}
}

func TestInferFromWebDAVDir(t *testing.T) {
	album, artist := inferFromWebDAVDir("http://h/dav/", "http://h/dav/Artist/Album/")
	if album != "Album" || artist != "Artist" {
		t.Errorf("album/artist = %q/%q", album, artist)
	}
	album, artist = inferFromWebDAVDir("http://h/dav/", "http://h/dav/Singles/")
	if album != "Singles" || artist != "" {
		t.Errorf("album/artist = %q/%q", album, artist)
	}
	album, artist = inferFromWebDAVDir("http://h/dav/", "http://h/dav/")
	if album != "" || artist != "" {
		t.Errorf("root should be empty, got %q/%q", album, artist)
	}
}

func TestWebDAVEnsureDirPutAndListSubDirs(t *testing.T) {
	var methods []string
	var putBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method+" "+r.URL.Path)
		switch r.Method {
		case "PROPFIND":
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, davMultistatus(
				davDir("/dav/"),
				davDir("/dav/Lossless/"),
				davDir("/dav/.hidden/"),
				davFile("/dav/song.flac", "10", "Mon, 01 Jan 2024 00:00:00 GMT"),
			))
		case "MKCOL":
			if strings.Contains(r.URL.Path, "Existing") {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			w.WriteHeader(http.StatusCreated)
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			putBody = string(b)
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	cli := NewClient()
	src := model.Source{ID: "src-dav", Name: "DAV", Type: model.SourceWebDAV, URL: srv.URL + "/dav", Enabled: true}

	dirs, err := cli.ListSubDirs(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) != 1 || dirs[0] != "Lossless" {
		t.Fatalf("ListSubDirs = %v, want [Lossless]", dirs)
	}
	if err := cli.EnsureDir(context.Background(), src, []string{"Existing", "New Folder"}); err != nil {
		t.Fatal(err)
	}
	targetURL, err := JoinURL(src.URL, "Existing", "New Folder", "歌名 - 歌手.flac")
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.PutFile(context.Background(), targetURL, src, strings.NewReader("audio-bytes"), 11, "audio/flac"); err != nil {
		t.Fatal(err)
	}
	if putBody != "audio-bytes" {
		t.Fatalf("putBody = %q, want audio-bytes", putBody)
	}
	if len(methods) < 4 {
		t.Fatalf("unexpected methods: %v", methods)
	}
}

func TestWebDAVScanRangeTitleArtistAndFolderMode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PROPFIND":
			w.WriteHeader(http.StatusMultiStatus)
			if strings.HasSuffix(r.URL.Path, "/dav/") {
				_, _ = io.WriteString(w, davMultistatus(
					davDir("/dav/"),
					davFile("/dav/%E5%A5%BD%E6%97%A5%E5%AD%90%20-%20%E5%AE%8B%E7%A5%96%E8%8B%B1.flac", "100", "Mon, 01 Jan 2024 00:00:00 GMT"),
					davDir("/dav/%E5%90%88%E9%9B%86/"),
				))
				return
			}
			_, _ = io.WriteString(w, davMultistatus(
				davDir("/dav/%E5%90%88%E9%9B%86/"),
				davFile("/dav/%E5%90%88%E9%9B%86/%E9%80%9D%E5%8E%BB%E6%97%A5%E5%AD%90%20-%20BEYOND.flac", "200", "Mon, 01 Jan 2024 00:00:00 GMT"),
				davFile("/dav/%E5%90%88%E9%9B%86/%E4%BC%A4%E5%BF%83%E5%A4%AA%E5%B9%B3%E6%B4%8B%20-%20%E4%BB%BB%E8%B4%A4%E9%BD%90.flac", "200", "Mon, 01 Jan 2024 00:00:00 GMT"),
			))
		case http.MethodGet:
			if r.Header.Get("Range") == "" {
				t.Errorf("expected Range header for head metadata probe")
			}
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, "notflac")
		}
	}))
	defer srv.Close()

	cli := NewClient()
	src := model.Source{
		ID:              "src-dav",
		Name:            "DAV",
		Type:            model.SourceWebDAV,
		URL:             srv.URL + "/dav",
		Enabled:         true,
		AlbumMode:       model.AlbumModeFolder,
		FilenamePattern: model.FilenameTitleArtist,
	}
	tracks, err := cli.Scan(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) != 3 {
		t.Fatalf("len(tracks) = %d, want 3", len(tracks))
	}
	var compID string
	for _, tr := range tracks {
		switch tr.Title {
		case "好日子":
			if tr.Artist != "宋祖英" || tr.Album != "" || tr.AlbumID != "" {
				t.Errorf("root track = %+v", tr)
			}
		case "逝去日子", "伤心太平洋":
			if tr.Album != "合集" || tr.AlbumID == "" {
				t.Errorf("folder track = %+v", tr)
			}
			if compID == "" {
				compID = tr.AlbumID
			} else if compID != tr.AlbumID {
				t.Errorf("compilation albumID mismatch: %q vs %q", compID, tr.AlbumID)
			}
		default:
			t.Errorf("unexpected track title/artist: %q / %q", tr.Title, tr.Artist)
		}
	}
}
