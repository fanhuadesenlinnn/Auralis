package podcast

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
	"time"
)

// OPMLOutline represents a single feed entry parsed from an OPML document.
type OPMLOutline struct {
	Title   string
	FeedURL string
	HTMLURL string
}

// ParseOPML extracts all RSS/Atom feed outlines with an xmlUrl attribute from OPML XML.
func ParseOPML(content string) ([]OPMLOutline, error) {
	content = strings.TrimSpace(strings.TrimPrefix(content, "\ufeff"))
	if content == "" {
		return nil, fmt.Errorf("empty OPML content")
	}

	dec := xml.NewDecoder(strings.NewReader(content))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity

	seen := make(map[string]struct{})
	var out []OPMLOutline
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("parse OPML: %w", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok || !strings.EqualFold(se.Name.Local, "outline") {
			continue
		}
		var feedURL, title, text, htmlURL string
		for _, attr := range se.Attr {
			switch strings.ToLower(attr.Name.Local) {
			case "xmlurl":
				feedURL = strings.TrimSpace(attr.Value)
			case "title":
				title = strings.TrimSpace(attr.Value)
			case "text":
				text = strings.TrimSpace(attr.Value)
			case "htmlurl":
				htmlURL = strings.TrimSpace(attr.Value)
			}
		}
		if feedURL == "" {
			continue
		}
		if _, dup := seen[feedURL]; dup {
			continue
		}
		seen[feedURL] = struct{}{}
		if title == "" {
			title = text
		}
		out = append(out, OPMLOutline{
			Title:   title,
			FeedURL: feedURL,
			HTMLURL: htmlURL,
		})
	}
	return out, nil
}

type opmlDoc struct {
	XMLName xml.Name `xml:"opml"`
	Version string   `xml:"version,attr"`
	Head    opmlHead `xml:"head"`
	Body    opmlBody `xml:"body"`
}

type opmlHead struct {
	Title       string `xml:"title"`
	DateCreated string `xml:"dateCreated"`
}

type opmlBody struct {
	Outlines []opmlOutlineXML `xml:"outline"`
}

type opmlOutlineXML struct {
	Type    string `xml:"type,attr"`
	Text    string `xml:"text,attr"`
	Title   string `xml:"title,attr,omitempty"`
	XMLURL  string `xml:"xmlUrl,attr"`
	HTMLURL string `xml:"htmlUrl,attr,omitempty"`
}

// BuildOPML renders the given podcasts as a valid OPML 2.0 XML document.
func BuildOPML(podcasts []Podcast) (string, error) {
	doc := opmlDoc{
		Version: "2.0",
		Head: opmlHead{
			Title:       "Auralis Podcast Subscriptions",
			DateCreated: time.Now().UTC().Format(time.RFC1123Z),
		},
	}
	doc.Body.Outlines = make([]opmlOutlineXML, 0, len(podcasts))
	for _, p := range podcasts {
		title := strings.TrimSpace(p.Title)
		if title == "" {
			title = p.FeedURL
		}
		doc.Body.Outlines = append(doc.Body.Outlines, opmlOutlineXML{
			Type:    "rss",
			Text:    title,
			Title:   title,
			XMLURL:  p.FeedURL,
			HTMLURL: p.Link,
		})
	}
	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	buf.WriteByte('\n')
	return buf.String(), nil
}
