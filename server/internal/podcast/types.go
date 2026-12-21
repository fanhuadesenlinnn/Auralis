package podcast

import "errors"

var (
	ErrNotFound    = errors.New("podcast or episode not found")
	ErrInvalidFeed = errors.New("invalid podcast feed")
	ErrUnsafeURL   = errors.New("unsafe or disallowed URL")
)

// Podcast represents a subscribed podcast show.
type Podcast struct {
	ID                string `json:"id"`
	FeedURL           string `json:"feedUrl"`
	Title             string `json:"title"`
	Author            string `json:"author"`
	Description       string `json:"description"`
	ImageURL          string `json:"imageUrl"`
	Link              string `json:"link"`
	Language          string `json:"language"`
	ETag              string `json:"-"`
	LastModified      string `json:"-"`
	AutoDownloadCount int    `json:"autoDownloadCount"`
	EpisodeCount      int    `json:"episodeCount"`
	UnplayedCount     int    `json:"unplayedCount"`
	LastFetchedAt     string `json:"lastFetchedAt,omitempty"`
	CreatedAt         string `json:"createdAt"`
	UpdatedAt         string `json:"updatedAt"`
}

// Chapter represents a single navigable chapter within a podcast episode.
type Chapter struct {
	StartSec float64 `json:"startSec"`
	Title    string  `json:"title"`
	URL      string  `json:"url,omitempty"`
	ImageURL string  `json:"imageUrl,omitempty"`
}

// Episode represents a single podcast episode with playback progress and archive state.
type Episode struct {
	ID              string    `json:"id"`
	PodcastID       string    `json:"podcastId"`
	PodcastTitle    string    `json:"podcastTitle,omitempty"`
	PodcastAuthor   string    `json:"podcastAuthor,omitempty"`
	PodcastImageURL string    `json:"podcastImageUrl,omitempty"`
	GUID            string    `json:"guid"`
	Title           string    `json:"title"`
	Description     string    `json:"description"`
	AudioURL        string    `json:"audioUrl"`
	Duration        float64   `json:"duration"`
	PubDate         string    `json:"pubDate,omitempty"`
	ImageURL        string    `json:"imageUrl,omitempty"`
	Chapters        []Chapter `json:"chapters"`
	TranscriptURL   string    `json:"transcriptUrl,omitempty"`
	TranscriptType  string    `json:"transcriptType,omitempty"`
	PositionSec     float64   `json:"positionSec"`
	Completed       bool      `json:"completed"`
	LocalPath       string    `json:"-"`
	Downloaded      bool      `json:"downloaded"`
	DownloadedBytes int64     `json:"downloadedBytes"`
	UpdatedAt       string    `json:"updatedAt"`
}

// TranscriptCue represents a timestamped transcript line.
type TranscriptCue struct {
	TimeSec float64 `json:"timeSec"`
	Text    string  `json:"text"`
}

// DirectoryResult represents a podcast search result from the iTunes directory.
type DirectoryResult struct {
	Title        string `json:"title"`
	Author       string `json:"author"`
	FeedURL      string `json:"feedUrl"`
	ImageURL     string `json:"imageUrl"`
	Genre        string `json:"genre,omitempty"`
	EpisodeCount int    `json:"episodeCount,omitempty"`
	TrackCount   int    `json:"trackCount,omitempty"`
	Country      string `json:"country,omitempty"`
}

// OPMLImportResult summarizes an OPML batch import operation.
type OPMLImportResult struct {
	Total      int      `json:"total"`
	Subscribed int      `json:"subscribed"`
	Existing   int      `json:"existing"`
	Failed     int      `json:"failed"`
	Errors     []string `json:"errors,omitempty"`
}

// RefreshSummary summarizes a refresh-all operation.
type RefreshSummary struct {
	Total       int      `json:"total"`
	Updated     int      `json:"updated"`
	NotModified int      `json:"notModified"`
	NewEpisodes int      `json:"newEpisodes"`
	Failed      int      `json:"failed"`
	Errors      []string `json:"errors,omitempty"`
}
