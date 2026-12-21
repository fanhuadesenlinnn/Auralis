package podcast

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type parsedFeed struct {
	Title       string
	Author      string
	Description string
	ImageURL    string
	Link        string
	Language    string
	Episodes    []parsedEpisode
}

type parsedEpisode struct {
	GUID               string
	Title              string
	Description        string
	AudioURL           string
	Duration           float64
	PubDate            string
	ImageURL           string
	Chapters           []Chapter
	ExternalChaptersURL string
	TranscriptURL      string
	TranscriptType     string
}

var (
	reHTMLBreak = regexp.MustCompile(`(?i)<(?:br\s*/?|/p|/div|/li|/h[1-6])>`)
	reHTMLTag   = regexp.MustCompile(`<[^>]+>`)
	// Matches timestamp lines such as:
	//   00:00 Intro
	//   [01:23] Topic A
	//   (1:02:30) - Deep Dive
	//   - 12:34: Q&A
	reShownotesTS = regexp.MustCompile(`^\s*(?:[-*•·]\s*)?[\[\(]?(\d{1,2}:\d{2}(?::\d{2})?)[\]\)]?\s*(?:[-–—:|]\s*)?(.+?)\s*$`)
)

// ParseFeed parses an RSS 2.0 (with iTunes/Podlove/Podcasting 2.0 extensions) or Atom 1.0 feed.
func ParseFeed(data []byte) (*parsedFeed, error) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty response", ErrInvalidFeed)
	}

	dec := xml.NewDecoder(bytes.NewReader(trimmed))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil, fmt.Errorf("%w: no root element", ErrInvalidFeed)
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidFeed, err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch strings.ToLower(se.Name.Local) {
		case "rss", "rdf":
			return parseRSS(dec)
		case "feed":
			return parseAtom(dec)
		default:
			return nil, fmt.Errorf("%w: unsupported root element <%s>", ErrInvalidFeed, se.Name.Local)
		}
	}
}

func parseRSS(dec *xml.Decoder) (*parsedFeed, error) {
	feed := &parsedFeed{}
	inChannel := false
	inImage := false

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidFeed, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := strings.ToLower(t.Name.Local)
			space := strings.ToLower(t.Name.Space)
			if local == "channel" {
				inChannel = true
				continue
			}
			if !inChannel {
				continue
			}
			if local == "item" {
				ep, err := parseRSSItem(dec)
				if err != nil {
					return nil, err
				}
				if ep.AudioURL != "" {
					if len(ep.Chapters) == 0 && ep.ExternalChaptersURL == "" {
						ep.Chapters = ExtractShownotesChapters(ep.Description)
					}
					feed.Episodes = append(feed.Episodes, ep)
				}
				continue
			}
			if local == "image" {
				if isItunesNS(space) {
					if href := getAttr(t.Attr, "href"); href != "" {
						feed.ImageURL = href
					}
					_ = skipElement(dec)
				} else {
					inImage = true
				}
				continue
			}
			if inImage {
				if local == "url" {
					text, _ := readElementText(dec)
					if feed.ImageURL == "" && text != "" {
						feed.ImageURL = text
					}
				} else {
					_ = skipElement(dec)
				}
				continue
			}

			switch {
			case local == "title" && !isItunesNS(space):
				text, _ := readElementText(dec)
				if feed.Title == "" && text != "" {
					feed.Title = text
				}
			case local == "author" && isItunesNS(space):
				text, _ := readElementText(dec)
				if text != "" {
					feed.Author = text
				}
			case local == "managingeditor" || (local == "author" && !isItunesNS(space)):
				text, _ := readElementText(dec)
				if feed.Author == "" && text != "" {
					feed.Author = text
				}
			case local == "summary" && isItunesNS(space):
				text, _ := readElementText(dec)
				if text != "" && len(text) >= len(feed.Description) {
					feed.Description = text
				}
			case local == "description":
				text, _ := readElementText(dec)
				if text != "" && (feed.Description == "" || len(text) > len(feed.Description)) {
					feed.Description = text
				}
			case local == "link" && !isAtomNS(space):
				text, _ := readElementText(dec)
				if feed.Link == "" && text != "" {
					feed.Link = text
				}
			case local == "language":
				text, _ := readElementText(dec)
				if feed.Language == "" && text != "" {
					feed.Language = text
				}
			default:
				_ = skipElement(dec)
			}

		case xml.EndElement:
			local := strings.ToLower(t.Name.Local)
			if local == "image" {
				inImage = false
			} else if local == "channel" {
				inChannel = false
			}
		}
	}

	if feed.Title == "" && len(feed.Episodes) == 0 {
		return nil, fmt.Errorf("%w: missing channel title and episodes", ErrInvalidFeed)
	}
	return feed, nil
}

func parseRSSItem(dec *xml.Decoder) (parsedEpisode, error) {
	var ep parsedEpisode
	var summary, desc, contentEncoded string
	var bestTranscriptRank int

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ep, fmt.Errorf("%w: %v", ErrInvalidFeed, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := strings.ToLower(t.Name.Local)
			space := strings.ToLower(t.Name.Space)

			switch {
			case local == "title" && !isItunesNS(space):
				text, _ := readElementText(dec)
				if ep.Title == "" {
					ep.Title = text
				}
			case local == "title" && isItunesNS(space):
				text, _ := readElementText(dec)
				if ep.Title == "" {
					ep.Title = text
				}
			case local == "guid":
				text, _ := readElementText(dec)
				if text != "" {
					ep.GUID = text
				}
			case local == "pubdate":
				text, _ := readElementText(dec)
				if text != "" {
					ep.PubDate = normalizePubDate(text)
				}
			case local == "description":
				desc, _ = readElementText(dec)
			case local == "encoded" && isContentNS(space):
				contentEncoded, _ = readElementText(dec)
			case local == "summary" && isItunesNS(space):
				summary, _ = readElementText(dec)
			case local == "duration" && (isItunesNS(space) || space == ""):
				text, _ := readElementText(dec)
				if d := ParseDuration(text); d > 0 {
					ep.Duration = d
				}
			case local == "image" && isItunesNS(space):
				if href := getAttr(t.Attr, "href"); href != "" {
					ep.ImageURL = href
				}
				_ = skipElement(dec)
			case local == "enclosure":
				u := getAttr(t.Attr, "url")
				typ := strings.ToLower(getAttr(t.Attr, "type"))
				if u != "" && (ep.AudioURL == "" || strings.HasPrefix(typ, "audio/")) {
					ep.AudioURL = u
				}
				_ = skipElement(dec)
			case local == "chapters" && isPodloveNS(space):
				chs, err := parsePodloveChapters(dec)
				if err == nil && len(chs) > 0 {
					ep.Chapters = chs
				}
			case local == "chapters" && isPodcastNS(space):
				u := getAttr(t.Attr, "url")
				typ := strings.ToLower(getAttr(t.Attr, "type"))
				if u != "" && (typ == "" || strings.Contains(typ, "json")) {
					ep.ExternalChaptersURL = u
				}
				_ = skipElement(dec)
			case local == "transcript" && isPodcastNS(space):
				u := getAttr(t.Attr, "url")
				typ := strings.TrimSpace(getAttr(t.Attr, "type"))
				if u != "" {
					rank := transcriptTypeRank(typ, u)
					if rank > bestTranscriptRank {
						bestTranscriptRank = rank
						ep.TranscriptURL = u
						ep.TranscriptType = typ
					}
				}
				_ = skipElement(dec)
			default:
				_ = skipElement(dec)
			}

		case xml.EndElement:
			if strings.EqualFold(t.Name.Local, "item") {
				ep.Description = pickBestDescription(contentEncoded, desc, summary)
				if ep.GUID == "" {
					ep.GUID = ep.AudioURL
				}
				if ep.GUID == "" {
					ep.GUID = ep.Title
				}
				return ep, nil
			}
		}
	}

	ep.Description = pickBestDescription(contentEncoded, desc, summary)
	if ep.GUID == "" {
		ep.GUID = ep.AudioURL
	}
	return ep, nil
}

func parseAtom(dec *xml.Decoder) (*parsedFeed, error) {
	feed := &parsedFeed{}
	inAuthor := false

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidFeed, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := strings.ToLower(t.Name.Local)
			switch local {
			case "entry":
				ep, err := parseAtomEntry(dec)
				if err != nil {
					return nil, err
				}
				if ep.AudioURL != "" {
					if len(ep.Chapters) == 0 && ep.ExternalChaptersURL == "" {
						ep.Chapters = ExtractShownotesChapters(ep.Description)
					}
					feed.Episodes = append(feed.Episodes, ep)
				}
			case "title":
				text, _ := readElementText(dec)
				if feed.Title == "" {
					feed.Title = text
				}
			case "subtitle":
				text, _ := readElementText(dec)
				if feed.Description == "" {
					feed.Description = text
				}
			case "logo", "icon":
				text, _ := readElementText(dec)
				if feed.ImageURL == "" && text != "" {
					feed.ImageURL = text
				}
			case "link":
				rel := strings.ToLower(getAttr(t.Attr, "rel"))
				href := getAttr(t.Attr, "href")
				if href != "" && (rel == "" || rel == "alternate") && feed.Link == "" {
					feed.Link = href
				}
				_ = skipElement(dec)
			case "author":
				inAuthor = true
			case "name":
				if inAuthor {
					text, _ := readElementText(dec)
					if feed.Author == "" && text != "" {
						feed.Author = text
					}
				} else {
					_ = skipElement(dec)
				}
			default:
				_ = skipElement(dec)
			}
		case xml.EndElement:
			if strings.EqualFold(t.Name.Local, "author") {
				inAuthor = false
			}
		}
	}

	if feed.Title == "" && len(feed.Episodes) == 0 {
		return nil, fmt.Errorf("%w: empty atom feed", ErrInvalidFeed)
	}
	return feed, nil
}

func parseAtomEntry(dec *xml.Decoder) (parsedEpisode, error) {
	var ep parsedEpisode
	var summary, content string
	var bestTranscriptRank int

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ep, fmt.Errorf("%w: %v", ErrInvalidFeed, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := strings.ToLower(t.Name.Local)
			space := strings.ToLower(t.Name.Space)
			switch {
			case local == "id":
				ep.GUID, _ = readElementText(dec)
			case local == "title":
				ep.Title, _ = readElementText(dec)
			case local == "summary":
				summary, _ = readElementText(dec)
			case local == "content":
				content, _ = readElementText(dec)
			case local == "published" || local == "updated":
				text, _ := readElementText(dec)
				if ep.PubDate == "" && text != "" {
					ep.PubDate = normalizePubDate(text)
				}
			case local == "link":
				rel := strings.ToLower(getAttr(t.Attr, "rel"))
				href := getAttr(t.Attr, "href")
				typ := strings.ToLower(getAttr(t.Attr, "type"))
				if rel == "enclosure" && href != "" && (ep.AudioURL == "" || strings.HasPrefix(typ, "audio/")) {
					ep.AudioURL = href
				}
				_ = skipElement(dec)
			case local == "duration" && isItunesNS(space):
				text, _ := readElementText(dec)
				if d := ParseDuration(text); d > 0 {
					ep.Duration = d
				}
			case local == "image" && isItunesNS(space):
				if href := getAttr(t.Attr, "href"); href != "" {
					ep.ImageURL = href
				}
				_ = skipElement(dec)
			case local == "chapters" && isPodloveNS(space):
				chs, err := parsePodloveChapters(dec)
				if err == nil && len(chs) > 0 {
					ep.Chapters = chs
				}
			case local == "chapters" && isPodcastNS(space):
				if u := getAttr(t.Attr, "url"); u != "" {
					ep.ExternalChaptersURL = u
				}
				_ = skipElement(dec)
			case local == "transcript" && isPodcastNS(space):
				u := getAttr(t.Attr, "url")
				typ := strings.TrimSpace(getAttr(t.Attr, "type"))
				if u != "" {
					rank := transcriptTypeRank(typ, u)
					if rank > bestTranscriptRank {
						bestTranscriptRank = rank
						ep.TranscriptURL = u
						ep.TranscriptType = typ
					}
				}
				_ = skipElement(dec)
			default:
				_ = skipElement(dec)
			}
		case xml.EndElement:
			if strings.EqualFold(t.Name.Local, "entry") {
				ep.Description = pickBestDescription(content, summary, "")
				if ep.GUID == "" {
					ep.GUID = ep.AudioURL
				}
				return ep, nil
			}
		}
	}
	ep.Description = pickBestDescription(content, summary, "")
	if ep.GUID == "" {
		ep.GUID = ep.AudioURL
	}
	return ep, nil
}

func parsePodloveChapters(dec *xml.Decoder) ([]Chapter, error) {
	var chapters []Chapter
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if strings.EqualFold(t.Name.Local, "chapter") {
				startStr := getAttr(t.Attr, "start")
				title := getAttr(t.Attr, "title")
				href := getAttr(t.Attr, "href")
				img := getAttr(t.Attr, "image")
				if startSec := ParseDuration(startStr); title != "" {
					chapters = append(chapters, Chapter{
						StartSec: startSec,
						Title:    title,
						URL:      href,
						ImageURL: img,
					})
				}
			}
			_ = skipElement(dec)
		case xml.EndElement:
			if strings.EqualFold(t.Name.Local, "chapters") {
				sort.Slice(chapters, func(i, j int) bool {
					return chapters[i].StartSec < chapters[j].StartSec
				})
				return chapters, nil
			}
		}
	}
	return chapters, nil
}

type podcasting2ChaptersDoc struct {
	Version  string `json:"version"`
	Chapters []struct {
		StartTime float64 `json:"startTime"`
		Title     string  `json:"title"`
		URL       string  `json:"url"`
		Img       string  `json:"img"`
	} `json:"chapters"`
}

func fetchPodcasting2Chapters(ctx context.Context, client *http.Client, chaptersURL string, allowPrivate bool) ([]Chapter, error) {
	if _, err := ValidateExternalURL(ctx, chaptersURL, allowPrivate); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, chaptersURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", podcastUserAgent)
	resp, err := wrapClientWithSSRFCheck(client, allowPrivate).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("chapters HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	var doc podcasting2ChaptersDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	out := make([]Chapter, 0, len(doc.Chapters))
	for _, c := range doc.Chapters {
		title := strings.TrimSpace(c.Title)
		if title == "" {
			continue
		}
		start := c.StartTime
		if start < 0 {
			start = 0
		}
		out = append(out, Chapter{
			StartSec: start,
			Title:    title,
			URL:      strings.TrimSpace(c.URL),
			ImageURL: strings.TrimSpace(c.Img),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].StartSec < out[j].StartSec
	})
	return out, nil
}

// ExtractShownotesChapters extracts timestamped chapters (HH:MM:SS or MM:SS) from shownotes text/HTML.
func ExtractShownotesChapters(description string) []Chapter {
	if strings.TrimSpace(description) == "" {
		return []Chapter{}
	}
	// Convert block-level HTML breaks to newlines before stripping tags.
	plain := reHTMLBreak.ReplaceAllString(description, "\n")
	plain = reHTMLTag.ReplaceAllString(plain, "")
	plain = html.UnescapeString(plain)
	plain = strings.ReplaceAll(plain, "\r\n", "\n")
	plain = strings.ReplaceAll(plain, "\r", "\n")

	lines := strings.Split(plain, "\n")
	chapters := make([]Chapter, 0, 8)
	seenSec := make(map[int]struct{})

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		m := reShownotesTS.FindStringSubmatch(line)
		if len(m) != 3 {
			continue
		}
		tsStr := m[1]
		title := strings.TrimSpace(m[2])
		if title == "" {
			continue
		}
		sec := ParseDuration(tsStr)
		// Sanity guard: skip impossible timestamps (> 24h) or duplicate exact second.
		if sec < 0 || sec > 24*3600 {
			continue
		}
		key := int(sec)
		if _, dup := seenSec[key]; dup {
			continue
		}
		seenSec[key] = struct{}{}
		chapters = append(chapters, Chapter{
			StartSec: sec,
			Title:    title,
		})
	}

	// Require at least 2 timestamps so a lone time mention in prose isn't mistaken for chapters,
	// unless it starts at 00:00.
	if len(chapters) < 2 && !(len(chapters) == 1 && chapters[0].StartSec == 0) {
		return []Chapter{}
	}
	sort.Slice(chapters, func(i, j int) bool {
		return chapters[i].StartSec < chapters[j].StartSec
	})
	return chapters
}

// ParseDuration parses iTunes/Podlove durations in "HH:MM:SS", "MM:SS", or raw seconds.
func ParseDuration(raw string) float64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	raw = strings.ReplaceAll(raw, ",", ".")
	if !strings.Contains(raw, ":") {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v < 0 {
			return 0
		}
		return v
	}
	parts := strings.Split(raw, ":")
	switch len(parts) {
	case 2:
		m, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		s, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		if err1 != nil || err2 != nil || m < 0 || s < 0 {
			return 0
		}
		return m*60 + s
	case 3:
		h, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		m, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		s, err3 := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
		if err1 != nil || err2 != nil || err3 != nil || h < 0 || m < 0 || s < 0 {
			return 0
		}
		return h*3600 + m*60 + s
	default:
		return 0
	}
}

func normalizePubDate(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	layouts := []string{
		time.RFC1123Z,
		time.RFC1123,
		time.RFC822Z,
		time.RFC822,
		time.RFC3339,
		time.RFC3339Nano,
		"Mon, 2 Jan 2006 15:04:05 -0700",
		"Mon, 2 Jan 2006 15:04:05 MST",
		"2 Jan 2006 15:04:05 -0700",
		"2 Jan 2006 15:04:05 MST",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return raw
}

func readElementText(dec *xml.Decoder) (string, error) {
	var sb strings.Builder
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return strings.TrimSpace(sb.String()), err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 1 {
				sb.Write(t)
			}
		}
	}
	return strings.TrimSpace(sb.String()), nil
}

func skipElement(dec *xml.Decoder) error {
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		}
	}
	return nil
}

func getAttr(attrs []xml.Attr, name string) string {
	for _, a := range attrs {
		if strings.EqualFold(a.Name.Local, name) {
			return strings.TrimSpace(a.Value)
		}
	}
	return ""
}

func isItunesNS(space string) bool {
	return space == "itunes" || strings.Contains(space, "itunes.com/dtds/podcast")
}

func isPodloveNS(space string) bool {
	return space == "psc" || strings.Contains(space, "podlove.org/simple-chapters")
}

func isPodcastNS(space string) bool {
	return space == "podcast" || strings.Contains(space, "podcastindex.org")
}

func isContentNS(space string) bool {
	return space == "content" || strings.Contains(space, "purl.org/rss/1.0/modules/content")
}

func isAtomNS(space string) bool {
	return space == "atom" || strings.Contains(space, "w3.org/2005/atom")
}

func transcriptTypeRank(typ, rawURL string) int {
	t := strings.ToLower(strings.TrimSpace(typ))
	u := strings.ToLower(strings.TrimSpace(rawURL))
	switch {
	case strings.Contains(t, "vtt") || strings.HasSuffix(u, ".vtt"):
		return 3
	case strings.Contains(t, "srt") || strings.Contains(t, "subrip") || strings.HasSuffix(u, ".srt"):
		return 2
	case strings.Contains(t, "text/plain"):
		return 1
	default:
		return 1
	}
}

func pickBestDescription(candidates ...string) string {
	best := ""
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if len(c) > len(best) {
			best = c
		}
	}
	return best
}
