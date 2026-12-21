package podcast

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const defaultITunesSearchURL = "https://itunes.apple.com/search"

type itunesSearchResponse struct {
	ResultCount int `json:"resultCount"`
	Results     []struct {
		CollectionName string `json:"collectionName"`
		TrackName      string `json:"trackName"`
		ArtistName     string `json:"artistName"`
		FeedURL        string `json:"feedUrl"`
		ArtworkURL600  string `json:"artworkUrl600"`
		ArtworkURL100  string `json:"artworkUrl100"`
		PrimaryGenre   string `json:"primaryGenreName"`
		TrackCount     int    `json:"trackCount"`
	} `json:"results"`
}

// SearchDirectory searches the iTunes Podcasts directory (country=cn, merging country=us if <5 results).
func (m *Manager) SearchDirectory(ctx context.Context, query string) ([]DirectoryResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return []DirectoryResult{}, nil
	}

	cnResults, errCN := m.searchITunesCountry(ctx, query, "cn")
	if len(cnResults) >= 5 {
		return cnResults, nil
	}

	usResults, errUS := m.searchITunesCountry(ctx, query, "us")
	if len(cnResults) == 0 && len(usResults) == 0 {
		if errCN != nil {
			return nil, errCN
		}
		if errUS != nil {
			return nil, errUS
		}
		return []DirectoryResult{}, nil
	}

	merged := make([]DirectoryResult, 0, len(cnResults)+len(usResults))
	seen := make(map[string]struct{}, len(cnResults)+len(usResults))
	for _, r := range cnResults {
		if _, dup := seen[r.FeedURL]; dup {
			continue
		}
		seen[r.FeedURL] = struct{}{}
		merged = append(merged, r)
	}
	for _, r := range usResults {
		if _, dup := seen[r.FeedURL]; dup {
			continue
		}
		seen[r.FeedURL] = struct{}{}
		merged = append(merged, r)
		if len(merged) >= 20 {
			break
		}
	}
	return merged, nil
}

func (m *Manager) searchITunesCountry(ctx context.Context, query, country string) ([]DirectoryResult, error) {
	base := m.itunesSearchURL
	if strings.TrimSpace(base) == "" {
		base = defaultITunesSearchURL
	}
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("term", query)
	q.Set("media", "podcast")
	q.Set("entity", "podcast")
	q.Set("limit", "20")
	q.Set("country", country)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", podcastUserAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := m.HTTPClient(10 * time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("iTunes search HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}

	var parsed itunesSearchResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}

	out := make([]DirectoryResult, 0, len(parsed.Results))
	seen := make(map[string]struct{}, len(parsed.Results))
	for _, r := range parsed.Results {
		feedURL := strings.TrimSpace(r.FeedURL)
		if feedURL == "" {
			continue
		}
		if _, dup := seen[feedURL]; dup {
			continue
		}
		seen[feedURL] = struct{}{}
		title := strings.TrimSpace(r.CollectionName)
		if title == "" {
			title = strings.TrimSpace(r.TrackName)
		}
		img := strings.TrimSpace(r.ArtworkURL600)
		if img == "" {
			img = strings.TrimSpace(r.ArtworkURL100)
		}
		out = append(out, DirectoryResult{
			Title:        title,
			Author:       strings.TrimSpace(r.ArtistName),
			FeedURL:      feedURL,
			ImageURL:     img,
			Genre:        strings.TrimSpace(r.PrimaryGenre),
			EpisodeCount: r.TrackCount,
			TrackCount:   r.TrackCount,
			Country:      country,
		})
	}
	return out, nil
}
