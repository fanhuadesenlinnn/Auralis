package podcast

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	podcastUserAgent    = "AuralisPodcast/1.0 (+https://github.com/fanhuadesenlinnn/Auralis)"
	maxFeedBytes        = 16 << 20  // 16 MiB
	maxTranscriptBytes  = 10 << 20  // 10 MiB
	maxAudioArchiveSize = 512 << 20 // 512 MiB
	defaultRefreshEvery = 2 * time.Hour
)

// Manager manages podcast subscriptions, episodes, playback progress, archives,
// directory search, OPML import/export, and background feed refreshes.
type Manager struct {
	dataDir              string
	db                   *sql.DB
	initErr              error
	mu                   sync.Mutex
	HTTPClientFn         func(timeout time.Duration) *http.Client
	AllowPrivateURLs     bool
	AutoCleanupCompleted bool
	itunesSearchURL      string

	loopMu   sync.Mutex
	stopCh   chan struct{}
	loopDone chan struct{}
	closed   bool
}

// NewManager opens (or creates) <dataDir>/podcasts.db in WAL mode and returns a Manager.
func NewManager(dataDir string, httpClientFn func(timeout time.Duration) *http.Client) *Manager {
	m := &Manager{
		dataDir:      strings.TrimSpace(dataDir),
		HTTPClientFn: httpClientFn,
	}

	var dbPath string
	if m.dataDir == "" {
		dbPath = ":memory:"
	} else {
		if err := os.MkdirAll(m.dataDir, 0o755); err != nil {
			m.initErr = fmt.Errorf("create podcast data dir: %w", err)
			return m
		}
		dbPath = filepath.Join(m.dataDir, "podcasts.db")
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		m.initErr = fmt.Errorf("open podcasts.db: %w", err)
		return m
	}
	db.SetMaxOpenConns(1)
	m.db = db

	if err := m.initSchema(); err != nil {
		m.initErr = fmt.Errorf("init podcasts schema: %w", err)
		_ = db.Close()
		m.db = nil
	}
	return m
}

func (m *Manager) initSchema() error {
	pragmas := []string{
		`PRAGMA journal_mode = WAL;`,
		`PRAGMA synchronous = NORMAL;`,
		`PRAGMA foreign_keys = ON;`,
		`PRAGMA busy_timeout = 5000;`,
	}
	for _, p := range pragmas {
		if _, err := m.db.Exec(p); err != nil {
			return err
		}
	}

	schema := `
CREATE TABLE IF NOT EXISTS podcasts (
	id TEXT PRIMARY KEY,
	feed_url TEXT NOT NULL UNIQUE,
	title TEXT NOT NULL DEFAULT '',
	author TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	image_url TEXT NOT NULL DEFAULT '',
	link TEXT NOT NULL DEFAULT '',
	language TEXT NOT NULL DEFAULT '',
	etag TEXT NOT NULL DEFAULT '',
	last_modified TEXT NOT NULL DEFAULT '',
	auto_download_count INTEGER NOT NULL DEFAULT 0,
	last_fetched_at TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS episodes (
	id TEXT PRIMARY KEY,
	podcast_id TEXT NOT NULL,
	guid TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	audio_url TEXT NOT NULL DEFAULT '',
	duration REAL NOT NULL DEFAULT 0,
	pub_date TEXT NOT NULL DEFAULT '',
	image_url TEXT NOT NULL DEFAULT '',
	chapters_json TEXT NOT NULL DEFAULT '[]',
	transcript_url TEXT NOT NULL DEFAULT '',
	transcript_type TEXT NOT NULL DEFAULT '',
	position_sec REAL NOT NULL DEFAULT 0,
	completed INTEGER NOT NULL DEFAULT 0,
	local_path TEXT NOT NULL DEFAULT '',
	downloaded_bytes INTEGER NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL,
	UNIQUE(podcast_id, guid),
	FOREIGN KEY(podcast_id) REFERENCES podcasts(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_episodes_podcast_pub ON episodes(podcast_id, pub_date DESC);
CREATE INDEX IF NOT EXISTS idx_episodes_pub ON episodes(pub_date DESC);
`
	_, err := m.db.Exec(schema)
	return err
}

func (m *Manager) ready() error {
	if m == nil {
		return errors.New("podcast manager is nil")
	}
	if m.initErr != nil {
		return m.initErr
	}
	if m.db == nil {
		return errors.New("podcast database is closed")
	}
	return nil
}

// HTTPClient returns an HTTP client using HTTPClientFn if configured.
func (m *Manager) HTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	if m != nil && m.HTTPClientFn != nil {
		if c := m.HTTPClientFn(timeout); c != nil {
			return c
		}
	}
	return &http.Client{Timeout: timeout}
}

// StartAutoRefresh launches a background goroutine that periodically refreshes all feeds.
func (m *Manager) StartAutoRefresh(interval time.Duration) {
	if m == nil || m.ready() != nil {
		return
	}
	if interval <= 0 {
		interval = defaultRefreshEvery
	}

	m.loopMu.Lock()
	defer m.loopMu.Unlock()
	if m.closed || m.stopCh != nil {
		return
	}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	m.stopCh = stopCh
	m.loopDone = doneCh

	go func() {
		defer close(doneCh)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				_ = m.RefreshAll(ctx)
				cancel()
			}
		}
	}()
}

// Close stops the background refresh loop and closes the SQLite database.
func (m *Manager) Close() error {
	if m == nil {
		return nil
	}
	m.loopMu.Lock()
	if m.closed {
		m.loopMu.Unlock()
		return nil
	}
	m.closed = true
	stopCh := m.stopCh
	doneCh := m.loopDone
	m.stopCh = nil
	m.loopDone = nil
	m.loopMu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}
	if doneCh != nil {
		<-doneCh
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.db != nil {
		err := m.db.Close()
		m.db = nil
		return err
	}
	return nil
}

func makeID(prefix string, parts ...string) string {
	h := sha256.New()
	for i, p := range parts {
		if i > 0 {
			_, _ = h.Write([]byte{0})
		}
		_, _ = h.Write([]byte(p))
	}
	return prefix + hex.EncodeToString(h.Sum(nil))[:16]
}

// Subscribe fetches and parses feedURL, then creates or updates the podcast and its episodes.
func (m *Manager) Subscribe(ctx context.Context, feedURL string) (Podcast, []Episode, error) {
	if err := m.ready(); err != nil {
		return Podcast{}, nil, err
	}
	feedURL = strings.TrimSpace(feedURL)
	if _, err := ValidateExternalURL(ctx, feedURL, m.AllowPrivateURLs); err != nil {
		return Podcast{}, nil, err
	}

	// Check if already subscribed so we can pass conditional headers or update cleanly.
	var existingID, existingETag, existingLastMod string
	m.mu.Lock()
	_ = m.db.QueryRow(`SELECT id, etag, last_modified FROM podcasts WHERE feed_url = ?`, feedURL).Scan(&existingID, &existingETag, &existingLastMod)
	m.mu.Unlock()

	if existingID != "" {
		_, _, _, err := m.RefreshPodcast(ctx, existingID)
		if err != nil {
			return Podcast{}, nil, err
		}
		return m.GetPodcast(existingID)
	}

	parsed, etag, lastMod, _, err := m.fetchAndParseFeed(ctx, feedURL, "", "")
	if err != nil {
		return Podcast{}, nil, err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	podID := makeID("pod-", feedURL)
	title := strings.TrimSpace(parsed.Title)
	if title == "" {
		title = feedURL
	}

	m.mu.Lock()
	tx, err := m.db.Begin()
	if err != nil {
		m.mu.Unlock()
		return Podcast{}, nil, err
	}
	_, err = tx.Exec(`
		INSERT INTO podcasts (
			id, feed_url, title, author, description, image_url, link, language,
			etag, last_modified, auto_download_count, last_fetched_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?)
		ON CONFLICT(feed_url) DO UPDATE SET
			title = excluded.title,
			author = excluded.author,
			description = excluded.description,
			image_url = excluded.image_url,
			link = excluded.link,
			language = excluded.language,
			etag = excluded.etag,
			last_modified = excluded.last_modified,
			last_fetched_at = excluded.last_fetched_at,
			updated_at = excluded.updated_at
	`, podID, feedURL, title, parsed.Author, parsed.Description, parsed.ImageURL, parsed.Link, parsed.Language,
		etag, lastMod, now, now, now)
	if err != nil {
		_ = tx.Rollback()
		m.mu.Unlock()
		return Podcast{}, nil, err
	}

	// Re-fetch canonical ID in case of concurrent subscribe on same feed_url.
	_ = tx.QueryRow(`SELECT id FROM podcasts WHERE feed_url = ?`, feedURL).Scan(&podID)

	if _, err := upsertEpisodesTx(tx, podID, parsed.Episodes, now); err != nil {
		_ = tx.Rollback()
		m.mu.Unlock()
		return Podcast{}, nil, err
	}
	if err := tx.Commit(); err != nil {
		m.mu.Unlock()
		return Podcast{}, nil, err
	}
	m.mu.Unlock()

	return m.GetPodcast(podID)
}

func upsertEpisodesTx(tx *sql.Tx, podcastID string, items []parsedEpisode, now string) (int, error) {
	newCount := 0
	for _, ep := range items {
		if strings.TrimSpace(ep.AudioURL) == "" {
			continue
		}
		guid := strings.TrimSpace(ep.GUID)
		if guid == "" {
			guid = ep.AudioURL
		}
		epID := makeID("ep-", podcastID, guid)
		chapters := ep.Chapters
		if chapters == nil {
			chapters = []Chapter{}
		}
		chaptersBytes, _ := json.Marshal(chapters)

		var existing string
		err := tx.QueryRow(`SELECT id FROM episodes WHERE podcast_id = ? AND guid = ?`, podcastID, guid).Scan(&existing)
		if errors.Is(err, sql.ErrNoRows) {
			newCount++
		}

		_, err = tx.Exec(`
			INSERT INTO episodes (
				id, podcast_id, guid, title, description, audio_url, duration, pub_date,
				image_url, chapters_json, transcript_url, transcript_type,
				position_sec, completed, local_path, downloaded_bytes, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, '', 0, ?)
			ON CONFLICT(podcast_id, guid) DO UPDATE SET
				title = excluded.title,
				description = excluded.description,
				audio_url = excluded.audio_url,
				duration = CASE WHEN excluded.duration > 0 THEN excluded.duration ELSE episodes.duration END,
				pub_date = CASE WHEN excluded.pub_date != '' THEN excluded.pub_date ELSE episodes.pub_date END,
				image_url = CASE WHEN excluded.image_url != '' THEN excluded.image_url ELSE episodes.image_url END,
				chapters_json = CASE WHEN excluded.chapters_json != '[]' THEN excluded.chapters_json ELSE episodes.chapters_json END,
				transcript_url = CASE WHEN excluded.transcript_url != '' THEN excluded.transcript_url ELSE episodes.transcript_url END,
				transcript_type = CASE WHEN excluded.transcript_type != '' THEN excluded.transcript_type ELSE episodes.transcript_type END,
				updated_at = excluded.updated_at
		`, epID, podcastID, guid, ep.Title, ep.Description, ep.AudioURL, ep.Duration, ep.PubDate,
			ep.ImageURL, string(chaptersBytes), ep.TranscriptURL, ep.TranscriptType, now)
		if err != nil {
			return newCount, err
		}
	}
	return newCount, nil
}

func (m *Manager) fetchAndParseFeed(ctx context.Context, feedURL, etag, lastModified string) (*parsedFeed, string, string, bool, error) {
	if _, err := ValidateExternalURL(ctx, feedURL, m.AllowPrivateURLs); err != nil {
		return nil, "", "", false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, "", "", false, err
	}
	req.Header.Set("User-Agent", podcastUserAgent)
	req.Header.Set("Accept", "application/rss+xml, application/atom+xml, application/xml, text/xml;q=0.9, */*;q=0.8")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if lastModified != "" {
		req.Header.Set("If-Modified-Since", lastModified)
	}

	client := wrapClientWithSSRFCheck(m.HTTPClient(25*time.Second), m.AllowPrivateURLs)
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", "", false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		return nil, etag, lastModified, true, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", "", false, fmt.Errorf("feed HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFeedBytes))
	if err != nil {
		return nil, "", "", false, err
	}
	parsed, err := ParseFeed(body)
	if err != nil {
		return nil, "", "", false, err
	}

	// Resolve Podcasting 2.0 external JSON chapters for up to 20 most recent episodes.
	chapClient := m.HTTPClient(8 * time.Second)
	fetchedExternal := 0
	for i := range parsed.Episodes {
		if len(parsed.Episodes[i].Chapters) == 0 && parsed.Episodes[i].ExternalChaptersURL != "" && fetchedExternal < 20 {
			fetchedExternal++
			if chs, cerr := fetchPodcasting2Chapters(ctx, chapClient, parsed.Episodes[i].ExternalChaptersURL, m.AllowPrivateURLs); cerr == nil && len(chs) > 0 {
				parsed.Episodes[i].Chapters = chs
			} else {
				parsed.Episodes[i].Chapters = ExtractShownotesChapters(parsed.Episodes[i].Description)
			}
		}
	}

	newETag := strings.TrimSpace(resp.Header.Get("ETag"))
	newLastMod := strings.TrimSpace(resp.Header.Get("Last-Modified"))
	return parsed, newETag, newLastMod, false, nil
}

// ListPodcasts returns all subscribed podcasts with episode & unplayed counts.
func (m *Manager) ListPodcasts() ([]Podcast, error) {
	if err := m.ready(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	rows, err := m.db.Query(`
		SELECT
			p.id, p.feed_url, p.title, p.author, p.description, p.image_url, p.link, p.language,
			p.etag, p.last_modified, p.auto_download_count, p.last_fetched_at, p.created_at, p.updated_at,
			COUNT(e.id) AS episode_count,
			COALESCE(SUM(CASE WHEN e.completed = 0 THEN 1 ELSE 0 END), 0) AS unplayed_count
		FROM podcasts p
		LEFT JOIN episodes e ON e.podcast_id = p.id
		GROUP BY p.id
		ORDER BY p.created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Podcast, 0)
	for rows.Next() {
		var p Podcast
		if err := rows.Scan(
			&p.ID, &p.FeedURL, &p.Title, &p.Author, &p.Description, &p.ImageURL, &p.Link, &p.Language,
			&p.ETag, &p.LastModified, &p.AutoDownloadCount, &p.LastFetchedAt, &p.CreatedAt, &p.UpdatedAt,
			&p.EpisodeCount, &p.UnplayedCount,
		); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetPodcast returns a single podcast and its episodes ordered newest first.
func (m *Manager) GetPodcast(id string) (Podcast, []Episode, error) {
	if err := m.ready(); err != nil {
		return Podcast{}, nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	var p Podcast
	err := m.db.QueryRow(`
		SELECT
			p.id, p.feed_url, p.title, p.author, p.description, p.image_url, p.link, p.language,
			p.etag, p.last_modified, p.auto_download_count, p.last_fetched_at, p.created_at, p.updated_at,
			COUNT(e.id) AS episode_count,
			COALESCE(SUM(CASE WHEN e.completed = 0 THEN 1 ELSE 0 END), 0) AS unplayed_count
		FROM podcasts p
		LEFT JOIN episodes e ON e.podcast_id = p.id
		WHERE p.id = ?
		GROUP BY p.id
	`, id).Scan(
		&p.ID, &p.FeedURL, &p.Title, &p.Author, &p.Description, &p.ImageURL, &p.Link, &p.Language,
		&p.ETag, &p.LastModified, &p.AutoDownloadCount, &p.LastFetchedAt, &p.CreatedAt, &p.UpdatedAt,
		&p.EpisodeCount, &p.UnplayedCount,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Podcast{}, nil, ErrNotFound
	}
	if err != nil {
		return Podcast{}, nil, err
	}

	rows, err := m.db.Query(`
		SELECT
			e.id, e.podcast_id, p.title, p.author, p.image_url,
			e.guid, e.title, e.description, e.audio_url, e.duration, e.pub_date,
			e.image_url, e.chapters_json, e.transcript_url, e.transcript_type,
			e.position_sec, e.completed, e.local_path, e.downloaded_bytes, e.updated_at
		FROM episodes e
		JOIN podcasts p ON p.id = e.podcast_id
		WHERE e.podcast_id = ?
		ORDER BY e.pub_date DESC, e.updated_at DESC
	`, id)
	if err != nil {
		return Podcast{}, nil, err
	}
	defer rows.Close()

	eps := make([]Episode, 0)
	for rows.Next() {
		ep, err := scanEpisodeRow(rows)
		if err != nil {
			return Podcast{}, nil, err
		}
		eps = append(eps, ep)
	}
	return p, eps, rows.Err()
}

// UpdatePodcast updates podcast settings (e.g. autoDownloadCount) and triggers auto-download if > 0.
func (m *Manager) UpdatePodcast(ctx context.Context, id string, autoDownloadCount int) (Podcast, error) {
	if err := m.ready(); err != nil {
		return Podcast{}, err
	}
	if autoDownloadCount < 0 {
		autoDownloadCount = 0
	}
	if autoDownloadCount > 50 {
		autoDownloadCount = 50
	}
	now := time.Now().UTC().Format(time.RFC3339)

	m.mu.Lock()
	res, err := m.db.Exec(`UPDATE podcasts SET auto_download_count = ?, updated_at = ? WHERE id = ?`, autoDownloadCount, now, id)
	m.mu.Unlock()
	if err != nil {
		return Podcast{}, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return Podcast{}, ErrNotFound
	}
	if autoDownloadCount > 0 {
		m.enforceAutoDownload(ctx, id, autoDownloadCount)
	}
	p, _, err := m.GetPodcast(id)
	return p, err
}

// DeletePodcast removes a podcast subscription, its episodes, and any local audio archive files.
func (m *Manager) DeletePodcast(id string) error {
	if err := m.ready(); err != nil {
		return err
	}
	m.mu.Lock()
	res, err := m.db.Exec(`DELETE FROM podcasts WHERE id = ?`, id)
	m.mu.Unlock()
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	if m.dataDir != "" {
		_ = os.RemoveAll(filepath.Join(m.dataDir, "podcasts", sanitizePathSegment(id)))
	}
	return nil
}

// RefreshPodcast refreshes a single podcast feed using conditional GET (ETag / Last-Modified).
func (m *Manager) RefreshPodcast(ctx context.Context, id string) (Podcast, int, bool, error) {
	if err := m.ready(); err != nil {
		return Podcast{}, 0, false, err
	}

	var feedURL, etag, lastMod string
	var autoDownloadCount int
	m.mu.Lock()
	err := m.db.QueryRow(`SELECT feed_url, etag, last_modified, auto_download_count FROM podcasts WHERE id = ?`, id).
		Scan(&feedURL, &etag, &lastMod, &autoDownloadCount)
	m.mu.Unlock()
	if errors.Is(err, sql.ErrNoRows) {
		return Podcast{}, 0, false, ErrNotFound
	}
	if err != nil {
		return Podcast{}, 0, false, err
	}

	parsed, newETag, newLastMod, notModified, err := m.fetchAndParseFeed(ctx, feedURL, etag, lastMod)
	if err != nil {
		return Podcast{}, 0, false, err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	if notModified {
		m.mu.Lock()
		_, _ = m.db.Exec(`UPDATE podcasts SET last_fetched_at = ? WHERE id = ?`, now, id)
		m.mu.Unlock()
		p, _, gerr := m.GetPodcast(id)
		return p, 0, true, gerr
	}

	m.mu.Lock()
	tx, err := m.db.Begin()
	if err != nil {
		m.mu.Unlock()
		return Podcast{}, 0, false, err
	}
	_, err = tx.Exec(`
		UPDATE podcasts SET
			title = CASE WHEN ? != '' THEN ? ELSE title END,
			author = CASE WHEN ? != '' THEN ? ELSE author END,
			description = CASE WHEN ? != '' THEN ? ELSE description END,
			image_url = CASE WHEN ? != '' THEN ? ELSE image_url END,
			link = CASE WHEN ? != '' THEN ? ELSE link END,
			language = CASE WHEN ? != '' THEN ? ELSE language END,
			etag = ?,
			last_modified = ?,
			last_fetched_at = ?,
			updated_at = ?
		WHERE id = ?
	`, parsed.Title, parsed.Title, parsed.Author, parsed.Author, parsed.Description, parsed.Description,
		parsed.ImageURL, parsed.ImageURL, parsed.Link, parsed.Link, parsed.Language, parsed.Language,
		newETag, newLastMod, now, now, id)
	if err != nil {
		_ = tx.Rollback()
		m.mu.Unlock()
		return Podcast{}, 0, false, err
	}

	newCount, err := upsertEpisodesTx(tx, id, parsed.Episodes, now)
	if err != nil {
		_ = tx.Rollback()
		m.mu.Unlock()
		return Podcast{}, 0, false, err
	}
	if err := tx.Commit(); err != nil {
		m.mu.Unlock()
		return Podcast{}, 0, false, err
	}
	m.mu.Unlock()

	if autoDownloadCount > 0 {
		m.enforceAutoDownload(ctx, id, autoDownloadCount)
	}

	p, _, gerr := m.GetPodcast(id)
	return p, newCount, false, gerr
}

// RefreshAll refreshes all subscribed podcasts concurrently (up to 4 workers).
func (m *Manager) RefreshAll(ctx context.Context) RefreshSummary {
	summary := RefreshSummary{}
	podcasts, err := m.ListPodcasts()
	if err != nil {
		summary.Errors = append(summary.Errors, err.Error())
		return summary
	}
	summary.Total = len(podcasts)
	if len(podcasts) == 0 {
		return summary
	}

	var mu sync.Mutex
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, p := range podcasts {
		p := p
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				mu.Lock()
				summary.Failed++
				summary.Errors = append(summary.Errors, fmt.Sprintf("%s: %v", p.Title, ctx.Err()))
				mu.Unlock()
				return
			}
			_, newEps, notMod, rerr := m.RefreshPodcast(ctx, p.ID)
			mu.Lock()
			if rerr != nil {
				summary.Failed++
				summary.Errors = append(summary.Errors, fmt.Sprintf("%s: %v", p.Title, rerr))
			} else if notMod {
				summary.NotModified++
			} else {
				summary.Updated++
				summary.NewEpisodes += newEps
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	return summary
}

// ListLatestEpisodes returns recent episodes across all subscribed podcasts.
// filter supports "all", "unplayed", or "downloaded".
func (m *Manager) ListLatestEpisodes(filter string, limit int) ([]Episode, error) {
	if err := m.ready(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 60
	}
	if limit > 200 {
		limit = 200
	}

	where := ""
	switch strings.ToLower(strings.TrimSpace(filter)) {
	case "unplayed":
		where = "WHERE e.completed = 0"
	case "downloaded":
		where = "WHERE e.local_path != ''"
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	q := fmt.Sprintf(`
		SELECT
			e.id, e.podcast_id, p.title, p.author, p.image_url,
			e.guid, e.title, e.description, e.audio_url, e.duration, e.pub_date,
			e.image_url, e.chapters_json, e.transcript_url, e.transcript_type,
			e.position_sec, e.completed, e.local_path, e.downloaded_bytes, e.updated_at
		FROM episodes e
		JOIN podcasts p ON p.id = e.podcast_id
		%s
		ORDER BY e.pub_date DESC, e.updated_at DESC
		LIMIT ?
	`, where)

	rows, err := m.db.Query(q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	eps := make([]Episode, 0)
	for rows.Next() {
		ep, err := scanEpisodeRow(rows)
		if err != nil {
			return nil, err
		}
		eps = append(eps, ep)
	}
	return eps, rows.Err()
}

// GetEpisode returns a single episode by ID.
func (m *Manager) GetEpisode(id string) (Episode, error) {
	if err := m.ready(); err != nil {
		return Episode{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	row := m.db.QueryRow(`
		SELECT
			e.id, e.podcast_id, p.title, p.author, p.image_url,
			e.guid, e.title, e.description, e.audio_url, e.duration, e.pub_date,
			e.image_url, e.chapters_json, e.transcript_url, e.transcript_type,
			e.position_sec, e.completed, e.local_path, e.downloaded_bytes, e.updated_at
		FROM episodes e
		JOIN podcasts p ON p.id = e.podcast_id
		WHERE e.id = ?
	`, id)
	ep, err := scanEpisodeRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Episode{}, ErrNotFound
	}
	return ep, err
}

// UpdateProgress updates episode playback position and completion state.
// Auto-marks completed when duration > 0 && positionSec >= duration*0.95.
// If AutoCleanupCompleted is true and the episode becomes completed, removes local archive.
func (m *Manager) UpdateProgress(id string, positionSec float64, duration float64, completed *bool) (Episode, error) {
	if err := m.ready(); err != nil {
		return Episode{}, err
	}
	if positionSec < 0 {
		positionSec = 0
	}

	m.mu.Lock()
	var existingDur float64
	var existingCompletedInt int
	var localPath string
	err := m.db.QueryRow(`SELECT duration, completed, local_path FROM episodes WHERE id = ?`, id).
		Scan(&existingDur, &existingCompletedInt, &localPath)
	if errors.Is(err, sql.ErrNoRows) {
		m.mu.Unlock()
		return Episode{}, ErrNotFound
	}
	if err != nil {
		m.mu.Unlock()
		return Episode{}, err
	}

	effectiveDur := existingDur
	if duration > 0 {
		effectiveDur = duration
	}

	finalCompleted := existingCompletedInt != 0
	if completed != nil {
		finalCompleted = *completed
	}
	if effectiveDur > 0 && positionSec >= effectiveDur*0.95 {
		finalCompleted = true
	}

	completedInt := 0
	if finalCompleted {
		completedInt = 1
	}

	shouldCleanup := finalCompleted && m.AutoCleanupCompleted && localPath != ""
	newLocalPath := localPath
	var cleanupPath string
	if shouldCleanup {
		cleanupPath = localPath
		newLocalPath = ""
	}

	now := time.Now().UTC().Format(time.RFC3339)
	if shouldCleanup {
		_, err = m.db.Exec(`
			UPDATE episodes
			SET position_sec = ?, duration = ?, completed = ?, local_path = '', downloaded_bytes = 0, updated_at = ?
			WHERE id = ?
		`, positionSec, effectiveDur, completedInt, now, id)
	} else {
		_, err = m.db.Exec(`
			UPDATE episodes
			SET position_sec = ?, duration = ?, completed = ?, updated_at = ?
			WHERE id = ?
		`, positionSec, effectiveDur, completedInt, now, id)
	}
	m.mu.Unlock()
	if err != nil {
		return Episode{}, err
	}
	if cleanupPath != "" && newLocalPath == "" {
		_ = os.Remove(cleanupPath)
	}
	return m.GetEpisode(id)
}

// DownloadEpisode downloads an episode's audio to local archive storage with SSRF protection.
func (m *Manager) DownloadEpisode(ctx context.Context, id string) (Episode, error) {
	if err := m.ready(); err != nil {
		return Episode{}, err
	}
	if m.dataDir == "" {
		return Episode{}, errors.New("podcast archive storage requires non-empty dataDir")
	}

	ep, err := m.GetEpisode(id)
	if err != nil {
		return Episode{}, err
	}
	if strings.TrimSpace(ep.AudioURL) == "" {
		return Episode{}, errors.New("episode has no audio URL")
	}
	if _, err := ValidateExternalURL(ctx, ep.AudioURL, m.AllowPrivateURLs); err != nil {
		return Episode{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep.AudioURL, nil)
	if err != nil {
		return Episode{}, err
	}
	req.Header.Set("User-Agent", podcastUserAgent)

	client := wrapClientWithSSRFCheck(m.HTTPClient(10*time.Minute), m.AllowPrivateURLs)
	resp, err := client.Do(req)
	if err != nil {
		return Episode{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Episode{}, fmt.Errorf("download audio HTTP %d", resp.StatusCode)
	}

	ext := detectAudioExt(ep.AudioURL, resp.Header.Get("Content-Type"))
	podDir := filepath.Join(m.dataDir, "podcasts", sanitizePathSegment(ep.PodcastID))
	if err := os.MkdirAll(podDir, 0o755); err != nil {
		return Episode{}, err
	}
	finalPath := filepath.Join(podDir, sanitizePathSegment(ep.ID)+ext)
	tmpPath := finalPath + ".part"

	f, err := os.Create(tmpPath)
	if err != nil {
		return Episode{}, err
	}
	written, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxAudioArchiveSize+1))
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return Episode{}, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return Episode{}, closeErr
	}
	if written > maxAudioArchiveSize {
		_ = os.Remove(tmpPath)
		return Episode{}, fmt.Errorf("audio file exceeds max archive limit (%d bytes)", maxAudioArchiveSize)
	}

	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return Episode{}, err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	m.mu.Lock()
	_, err = m.db.Exec(`UPDATE episodes SET local_path = ?, downloaded_bytes = ?, updated_at = ? WHERE id = ?`,
		finalPath, written, now, id)
	m.mu.Unlock()
	if err != nil {
		return Episode{}, err
	}
	return m.GetEpisode(id)
}

// DeleteEpisodeDownload removes the local audio archive for an episode.
func (m *Manager) DeleteEpisodeDownload(id string) (Episode, error) {
	if err := m.ready(); err != nil {
		return Episode{}, err
	}
	ep, err := m.GetEpisode(id)
	if err != nil {
		return Episode{}, err
	}
	if ep.LocalPath != "" {
		_ = os.Remove(ep.LocalPath)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	m.mu.Lock()
	_, err = m.db.Exec(`UPDATE episodes SET local_path = '', downloaded_bytes = 0, updated_at = ? WHERE id = ?`, now, id)
	m.mu.Unlock()
	if err != nil {
		return Episode{}, err
	}
	return m.GetEpisode(id)
}

func (m *Manager) enforceAutoDownload(ctx context.Context, podcastID string, count int) {
	if count <= 0 || m.dataDir == "" {
		return
	}
	_, eps, err := m.GetPodcast(podcastID)
	if err != nil || len(eps) == 0 {
		return
	}
	limit := count
	if limit > len(eps) {
		limit = len(eps)
	}
	for i := 0; i < limit; i++ {
		ep := eps[i]
		if ep.Completed || ep.Downloaded {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		_, _ = m.DownloadEpisode(ctx, ep.ID)
	}
}

// GetTranscript fetches and parses the VTT/SRT transcript for an episode.
func (m *Manager) GetTranscript(ctx context.Context, id string) ([]TranscriptCue, error) {
	if err := m.ready(); err != nil {
		return nil, err
	}
	ep, err := m.GetEpisode(id)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(ep.TranscriptURL) == "" {
		return []TranscriptCue{}, nil
	}
	if _, err := ValidateExternalURL(ctx, ep.TranscriptURL, m.AllowPrivateURLs); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep.TranscriptURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", podcastUserAgent)

	client := wrapClientWithSSRFCheck(m.HTTPClient(15*time.Second), m.AllowPrivateURLs)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("transcript HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTranscriptBytes))
	if err != nil {
		return nil, err
	}
	return ParseTranscript(string(body)), nil
}

// ImportOPML parses OPML XML and subscribes to all new feed URLs.
func (m *Manager) ImportOPML(ctx context.Context, content string) (OPMLImportResult, error) {
	if err := m.ready(); err != nil {
		return OPMLImportResult{}, err
	}
	outlines, err := ParseOPML(content)
	if err != nil {
		return OPMLImportResult{}, err
	}

	res := OPMLImportResult{Total: len(outlines)}
	existingSet := make(map[string]struct{})
	if existing, lerr := m.ListPodcasts(); lerr == nil {
		for _, p := range existing {
			existingSet[p.FeedURL] = struct{}{}
		}
	}

	for _, o := range outlines {
		if _, exists := existingSet[o.FeedURL]; exists {
			res.Existing++
			continue
		}
		if _, _, serr := m.Subscribe(ctx, o.FeedURL); serr != nil {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", o.FeedURL, serr))
		} else {
			res.Subscribed++
			existingSet[o.FeedURL] = struct{}{}
		}
	}
	return res, nil
}

// ExportOPML exports all subscribed podcasts as an OPML 2.0 XML document.
func (m *Manager) ExportOPML() (string, error) {
	podcasts, err := m.ListPodcasts()
	if err != nil {
		return "", err
	}
	return BuildOPML(podcasts)
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanEpisodeRow(rs rowScanner) (Episode, error) {
	var ep Episode
	var chaptersJSON string
	var completedInt int
	err := rs.Scan(
		&ep.ID, &ep.PodcastID, &ep.PodcastTitle, &ep.PodcastAuthor, &ep.PodcastImageURL,
		&ep.GUID, &ep.Title, &ep.Description, &ep.AudioURL, &ep.Duration, &ep.PubDate,
		&ep.ImageURL, &chaptersJSON, &ep.TranscriptURL, &ep.TranscriptType,
		&ep.PositionSec, &completedInt, &ep.LocalPath, &ep.DownloadedBytes, &ep.UpdatedAt,
	)
	if err != nil {
		return Episode{}, err
	}
	ep.Completed = completedInt != 0
	if ep.LocalPath != "" {
		if st, serr := os.Stat(ep.LocalPath); serr == nil && !st.IsDir() {
			ep.Downloaded = true
		} else {
			ep.LocalPath = ""
			ep.Downloaded = false
		}
	}
	ep.Chapters = []Chapter{}
	if strings.TrimSpace(chaptersJSON) != "" {
		var chs []Chapter
		if jerr := json.Unmarshal([]byte(chaptersJSON), &chs); jerr == nil && chs != nil {
			ep.Chapters = chs
		}
	}
	return ep, nil
}

func sanitizePathSegment(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "unknown"
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		return "unknown"
	}
	return out
}

func detectAudioExt(rawURL, contentType string) string {
	if u, err := url.Parse(rawURL); err == nil {
		ext := strings.ToLower(path.Ext(u.Path))
		switch ext {
		case ".mp3", ".m4a", ".aac", ".ogg", ".opus", ".wav", ".flac", ".mp4":
			return ext
		}
	}
	if ct := strings.TrimSpace(contentType); ct != "" {
		if mediaType, _, err := mime.ParseMediaType(ct); err == nil {
			switch strings.ToLower(mediaType) {
			case "audio/mpeg", "audio/mp3":
				return ".mp3"
			case "audio/mp4", "audio/x-m4a", "audio/m4a":
				return ".m4a"
			case "audio/aac":
				return ".aac"
			case "audio/ogg", "application/ogg":
				return ".ogg"
			case "audio/opus":
				return ".opus"
			case "audio/flac":
				return ".flac"
			case "audio/wav", "audio/x-wav":
				return ".wav"
			}
		}
	}
	return ".mp3"
}
