package podcast

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseFeedRSSAndChaptersAndTimestamps(t *testing.T) {
	rssXML := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"
     xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd"
     xmlns:psc="http://podlove.org/simple-chapters"
     xmlns:podcast="https://podcastindex.org/namespace/1.0"
     xmlns:content="http://purl.org/rss/1.0/modules/content/">
  <channel>
    <title>Tech Deep Dive</title>
    <link>https://example.com/tech</link>
    <language>zh-cn</language>
    <description>Weekly engineering stories</description>
    <itunes:author>Alice &amp; Bob</itunes:author>
    <itunes:image href="https://example.com/cover.jpg"/>
    <item>
      <guid>ep-guid-1</guid>
      <title>Episode 1: Podlove Chapters</title>
      <pubDate>Mon, 20 Oct 2025 08:00:00 +0000</pubDate>
      <itunes:duration>01:02:03</itunes:duration>
      <itunes:summary>Summary 1</itunes:summary>
      <enclosure url="https://cdn.example.com/ep1.mp3" type="audio/mpeg" length="12345"/>
      <psc:chapters version="1.2">
        <psc:chapter start="00:00:00" title="Intro"/>
        <psc:chapter start="00:10:30" title="Architecture" href="https://example.com/arch"/>
      </psc:chapters>
      <podcast:transcript url="https://cdn.example.com/ep1.vtt" type="text/vtt"/>
    </item>
    <item>
      <guid>ep-guid-2</guid>
      <title>Episode 2: Shownotes Fallback</title>
      <pubDate>Sun, 19 Oct 2025 08:00:00 +0000</pubDate>
      <itunes:duration>15:30</itunes:duration>
      <content:encoded><![CDATA[<p>Highlights:</p><p>00:00 Welcome<br/>[05:15] Main Topic<br/>12:40 - Q&amp;A</p>]]></content:encoded>
      <enclosure url="https://cdn.example.com/ep2.m4a" type="audio/mp4" length="9999"/>
    </item>
    <item>
      <guid>ep-guid-3</guid>
      <title>Episode 3: Seconds Duration &amp; JSON Chapters</title>
      <itunes:duration>3661</itunes:duration>
      <enclosure url="https://cdn.example.com/ep3.mp3" type="audio/mpeg"/>
      <podcast:chapters url="https://cdn.example.com/ep3.chapters.json" type="application/json+chapters"/>
    </item>
  </channel>
</rss>`

	feed, err := ParseFeed([]byte(rssXML))
	if err != nil {
		t.Fatalf("ParseFeed RSS: %v", err)
	}
	if feed.Title != "Tech Deep Dive" || feed.Author != "Alice & Bob" || feed.ImageURL != "https://example.com/cover.jpg" {
		t.Fatalf("unexpected feed metadata: %+v", feed)
	}
	if len(feed.Episodes) != 3 {
		t.Fatalf("expected 3 episodes, got %d", len(feed.Episodes))
	}

	ep1 := feed.Episodes[0]
	if ep1.Duration != 3723 {
		t.Fatalf("ep1 duration = %v, want 3723", ep1.Duration)
	}
	if len(ep1.Chapters) != 2 || ep1.Chapters[1].StartSec != 630 || ep1.Chapters[1].Title != "Architecture" {
		t.Fatalf("ep1 Podlove chapters mismatch: %+v", ep1.Chapters)
	}
	if ep1.TranscriptURL != "https://cdn.example.com/ep1.vtt" || ep1.TranscriptType != "text/vtt" {
		t.Fatalf("ep1 transcript mismatch: %q %q", ep1.TranscriptURL, ep1.TranscriptType)
	}

	ep2 := feed.Episodes[1]
	if ep2.Duration != 930 {
		t.Fatalf("ep2 duration = %v, want 930", ep2.Duration)
	}
	if len(ep2.Chapters) != 3 || ep2.Chapters[0].StartSec != 0 || ep2.Chapters[1].StartSec != 315 || ep2.Chapters[2].Title != "Q&A" {
		t.Fatalf("ep2 shownotes chapters mismatch: %+v", ep2.Chapters)
	}

	ep3 := feed.Episodes[2]
	if ep3.Duration != 3661 {
		t.Fatalf("ep3 duration = %v, want 3661", ep3.Duration)
	}
	if ep3.ExternalChaptersURL != "https://cdn.example.com/ep3.chapters.json" {
		t.Fatalf("ep3 external chapters url = %q", ep3.ExternalChaptersURL)
	}
}

func TestParseFeedAtomFallback(t *testing.T) {
	atomXML := `<?xml version="1.0" encoding="utf-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <title>Atom Show</title>
  <subtitle>An Atom podcast</subtitle>
  <link href="https://example.com/atom"/>
  <author><name>Carol</name></author>
  <logo>https://example.com/logo.png</logo>
  <entry>
    <id>atom-ep-1</id>
    <title>Atom Episode 1</title>
    <published>2025-11-01T10:00:00Z</published>
    <summary>00:00 Intro
02:30 Deep Dive</summary>
    <link rel="enclosure" type="audio/mpeg" href="https://cdn.example.com/atom1.mp3"/>
  </entry>
</feed>`

	feed, err := ParseFeed([]byte(atomXML))
	if err != nil {
		t.Fatalf("ParseFeed Atom: %v", err)
	}
	if feed.Title != "Atom Show" || feed.Author != "Carol" || feed.ImageURL != "https://example.com/logo.png" {
		t.Fatalf("unexpected atom metadata: %+v", feed)
	}
	if len(feed.Episodes) != 1 || feed.Episodes[0].AudioURL != "https://cdn.example.com/atom1.mp3" {
		t.Fatalf("unexpected atom episodes: %+v", feed.Episodes)
	}
	if len(feed.Episodes[0].Chapters) != 2 || feed.Episodes[0].Chapters[1].StartSec != 150 {
		t.Fatalf("unexpected atom extracted chapters: %+v", feed.Episodes[0].Chapters)
	}
}

func TestTranscriptParserVTTAndSRT(t *testing.T) {
	vtt := "WEBVTT\n\nNOTE ignore this\n\n00:00.500 --> 00:03.000\n<v Alice>Hello world</v>\n\n01:02:03.250 --> 01:02:05.000\n<i>Final line</i>\n"
	cues := ParseTranscript(vtt)
	if len(cues) != 2 {
		t.Fatalf("vtt cues len = %d, want 2: %+v", len(cues), cues)
	}
	if cues[0].TimeSec != 0.5 || cues[0].Text != "Alice: Hello world" {
		t.Fatalf("vtt cue[0] = %+v", cues[0])
	}
	if cues[1].TimeSec != 3723.25 || cues[1].Text != "Final line" {
		t.Fatalf("vtt cue[1] = %+v", cues[1])
	}

	srt := "1\r\n00:00:01,500 --> 00:00:04,000\r\nFirst line\r\nSecond line\r\n\r\n2\r\n00:01:10,000 --> 00:01:15,000\r\nNext cue\r\n"
	srtCues := ParseTranscript(srt)
	if len(srtCues) != 2 || srtCues[0].TimeSec != 1.5 || srtCues[0].Text != "First line Second line" || srtCues[1].TimeSec != 70 {
		t.Fatalf("srt cues mismatch: %+v", srtCues)
	}
}

func TestOPMLParseAndBuild(t *testing.T) {
	sample := `<?xml version="1.0" encoding="UTF-8"?>
<opml version="2.0">
  <head><title>My Feeds</title></head>
  <body>
    <outline text="Tech">
      <outline type="rss" text="Show A" xmlUrl="https://example.com/a.xml" htmlUrl="https://example.com/a"/>
      <outline type="rss" title="Show B" xmlUrl="https://example.com/b.xml"/>
      <outline type="rss" text="Dup A" xmlUrl="https://example.com/a.xml"/>
    </outline>
  </body>
</opml>`

	outlines, err := ParseOPML(sample)
	if err != nil {
		t.Fatalf("ParseOPML: %v", err)
	}
	if len(outlines) != 2 || outlines[0].FeedURL != "https://example.com/a.xml" || outlines[1].Title != "Show B" {
		t.Fatalf("unexpected outlines: %+v", outlines)
	}

	xmlOut, err := BuildOPML([]Podcast{
		{Title: "Show A", FeedURL: "https://example.com/a.xml", Link: "https://example.com/a"},
	})
	if err != nil {
		t.Fatalf("BuildOPML: %v", err)
	}
	if !strings.Contains(xmlOut, `<opml version="2.0">`) || !strings.Contains(xmlOut, `xmlUrl="https://example.com/a.xml"`) {
		t.Fatalf("unexpected OPML output:\n%s", xmlOut)
	}
	roundtrip, err := ParseOPML(xmlOut)
	if err != nil || len(roundtrip) != 1 || roundtrip[0].FeedURL != "https://example.com/a.xml" {
		t.Fatalf("OPML roundtrip failed: %+v err=%v", roundtrip, err)
	}
}

func TestSSRFProtection(t *testing.T) {
	ctx := context.Background()
	blocked := []string{
		"http://127.0.0.1/feed.xml",
		"http://localhost:8080/feed.xml",
		"http://10.0.0.5/audio.mp3",
		"http://192.168.1.10/audio.mp3",
		"http://169.254.169.254/latest/meta-data/",
		"file:///etc/passwd",
	}
	for _, u := range blocked {
		if _, err := ValidateExternalURL(ctx, u, false); !errors.Is(err, ErrUnsafeURL) {
			t.Errorf("ValidateExternalURL(%q) err = %v, want ErrUnsafeURL", u, err)
		}
	}
}

func TestManagerEndToEndWorkflow(t *testing.T) {
	var feedRequests atomic.Int32
	audioPayload := []byte("ID3\x03\x00\x00\x00\x00\x00\x00fake-mp3-audio-payload-1234567890")

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed.xml":
			feedRequests.Add(1)
			if r.Header.Get("If-None-Match") == `"etag-v1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"etag-v1"`)
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd" xmlns:podcast="https://podcastindex.org/namespace/1.0">
  <channel>
    <title>Auralis Test Cast</title>
    <itunes:author>Host</itunes:author>
    <item>
      <guid>g1</guid>
      <title>Ep One</title>
      <pubDate>Tue, 21 Oct 2025 10:00:00 +0000</pubDate>
      <itunes:duration>100</itunes:duration>
      <enclosure url="` + srv.URL + `/ep1.mp3" type="audio/mpeg"/>
      <podcast:chapters url="` + srv.URL + `/ep1.chapters.json" type="application/json+chapters"/>
      <podcast:transcript url="` + srv.URL + `/ep1.vtt" type="text/vtt"/>
    </item>
  </channel>
</rss>`))
		case "/ep1.chapters.json":
			w.Header().Set("Content-Type", "application/json+chapters")
			_, _ = w.Write([]byte(`{"version":"1.2.0","chapters":[{"startTime":0,"title":"Start"},{"startTime":45,"title":"Middle"}]}`))
		case "/ep1.vtt":
			w.Header().Set("Content-Type", "text/vtt")
			_, _ = w.Write([]byte("WEBVTT\n\n00:00.000 --> 00:05.000\nHello listeners\n"))
		case "/ep1.mp3":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write(audioPayload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mgr := NewManager(t.TempDir(), nil)
	mgr.AllowPrivateURLs = true
	mgr.AutoCleanupCompleted = true
	mgr.StartAutoRefresh(time.Hour)
	defer mgr.Close()

	ctx := context.Background()

	// 1. Subscribe
	pod, eps, err := mgr.Subscribe(ctx, srv.URL+"/feed.xml")
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	if pod.Title != "Auralis Test Cast" || len(eps) != 1 {
		t.Fatalf("unexpected subscribe result: pod=%+v eps=%d", pod, len(eps))
	}
	ep := eps[0]
	if len(ep.Chapters) != 2 || ep.Chapters[1].StartSec != 45 || ep.Chapters[1].Title != "Middle" {
		t.Fatalf("expected external JSON chapters to be resolved, got %+v", ep.Chapters)
	}

	// 2. Conditional refresh -> 304 Not Modified
	_, newEps, notMod, err := mgr.RefreshPodcast(ctx, pod.ID)
	if err != nil {
		t.Fatalf("RefreshPodcast: %v", err)
	}
	if !notMod || newEps != 0 {
		t.Fatalf("expected 304 notModified=true, got notMod=%v newEps=%d", notMod, newEps)
	}

	// 3. Transcript fetch
	cues, err := mgr.GetTranscript(ctx, ep.ID)
	if err != nil || len(cues) != 1 || cues[0].Text != "Hello listeners" {
		t.Fatalf("GetTranscript: cues=%+v err=%v", cues, err)
	}

	// 4. Download archive
	dlEp, err := mgr.DownloadEpisode(ctx, ep.ID)
	if err != nil {
		t.Fatalf("DownloadEpisode: %v", err)
	}
	if !dlEp.Downloaded || dlEp.DownloadedBytes != int64(len(audioPayload)) || dlEp.LocalPath == "" {
		t.Fatalf("unexpected downloaded episode state: %+v", dlEp)
	}
	if _, err := os.Stat(dlEp.LocalPath); err != nil {
		t.Fatalf("expected archive file on disk: %v", err)
	}
	archivePath := dlEp.LocalPath

	// 5. Progress auto-complete (>= 95%) + auto-cleanup local archive
	progEp, err := mgr.UpdateProgress(ep.ID, 96, 100, nil)
	if err != nil {
		t.Fatalf("UpdateProgress: %v", err)
	}
	if !progEp.Completed {
		t.Fatalf("expected auto-completed at 96/100, got %+v", progEp)
	}
	if progEp.Downloaded {
		t.Fatalf("expected AutoCleanupCompleted to clear downloaded state")
	}
	if _, err := os.Stat(archivePath); !os.IsNotExist(err) {
		t.Fatalf("expected archive file to be removed on auto-cleanup, stat err=%v", err)
	}

	// 6. Export & Import OPML
	opmlXML, err := mgr.ExportOPML()
	if err != nil {
		t.Fatalf("ExportOPML: %v", err)
	}
	impRes, err := mgr.ImportOPML(ctx, opmlXML)
	if err != nil {
		t.Fatalf("ImportOPML: %v", err)
	}
	if impRes.Total != 1 || impRes.Existing != 1 || impRes.Subscribed != 0 {
		t.Fatalf("unexpected OPML re-import result: %+v", impRes)
	}

	// 7. Delete podcast
	if err := mgr.DeletePodcast(pod.ID); err != nil {
		t.Fatalf("DeletePodcast: %v", err)
	}
	pods, err := mgr.ListPodcasts()
	if err != nil || len(pods) != 0 {
		t.Fatalf("expected 0 podcasts after delete, got %d err=%v", len(pods), err)
	}
}

func TestSearchDirectoryCNMergeUS(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		country := r.URL.Query().Get("country")
		w.Header().Set("Content-Type", "application/json")
		if country == "cn" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"resultCount": 2,
				"results": []map[string]any{
					{"collectionName": "CN Show 1", "artistName": "A", "feedUrl": "https://ex.com/1.xml", "artworkUrl600": "https://ex.com/1.jpg"},
					{"collectionName": "Shared Show", "artistName": "B", "feedUrl": "https://ex.com/shared.xml", "artworkUrl600": "https://ex.com/s.jpg"},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"resultCount": 2,
			"results": []map[string]any{
				{"collectionName": "Shared Show", "artistName": "B", "feedUrl": "https://ex.com/shared.xml", "artworkUrl600": "https://ex.com/s.jpg"},
				{"collectionName": "US Show 1", "artistName": "C", "feedUrl": "https://ex.com/us1.xml", "artworkUrl600": "https://ex.com/u1.jpg"},
			},
		})
	}))
	defer srv.Close()

	mgr := NewManager(t.TempDir(), nil)
	mgr.itunesSearchURL = srv.URL
	defer mgr.Close()

	results, err := mgr.SearchDirectory(context.Background(), "tech")
	if err != nil {
		t.Fatalf("SearchDirectory: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("expected 3 deduplicated results (2 cn + 1 unique us), got %d: %+v", len(results), results)
	}
	if results[0].FeedURL != "https://ex.com/1.xml" || results[2].FeedURL != "https://ex.com/us1.xml" {
		t.Fatalf("unexpected merge order: %+v", results)
	}
}
