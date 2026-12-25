package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"openmusic/server/internal/model"
)

// SQLiteStore is a pure-Go SQLite persistence backend (CGO-free via modernc.org/sqlite)
// with FTS5 full-text search indexing for large 50,000+ track libraries.
type SQLiteStore struct {
	db      *sql.DB // serialized writer pool (MaxOpenConns=1)
	readDB  *sql.DB // WAL read-only pool (MaxOpenConns=4)
	dataDir string
	mu      sync.RWMutex
	hasFTS5 bool
}

// NewSQLiteStore opens or creates <dataDir>/openmusic.db, initializes schema & FTS5,
// and performs a one-time automatic migration from legacy JSON files if the DB is empty.
func NewSQLiteStore(dataDir string) (*SQLiteStore, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dataDir, "openmusic.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Serialize writes cleanly to avoid SQLITE_BUSY under concurrent scans/requests.
	db.SetMaxOpenConns(1)

	s := &SQLiteStore{
		db:      db,
		dataDir: dataDir,
	}
	if err := s.initSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}

	readDSN := dbPath + "?_pragma=query_only(1)&_pragma=busy_timeout(5000)"
	readDB, err := sql.Open("sqlite", readDSN)
	if err == nil {
		readDB.SetMaxOpenConns(4)
		if pingErr := readDB.Ping(); pingErr == nil {
			s.readDB = readDB
		} else {
			_ = readDB.Close()
		}
	}

	if err := s.autoMigrateFromJSON(); err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("migrate json to sqlite: %w", err)
	}
	return s, nil
}

func (s *SQLiteStore) reader() *sql.DB {
	if s.readDB != nil {
		return s.readDB
	}
	return s.db
}

func (s *SQLiteStore) Close() error {
	var firstErr error
	if s.readDB != nil {
		if err := s.readDB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if s.db != nil {
		if err := s.db.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *SQLiteStore) initSchema() error {
	pragmas := []string{
		`PRAGMA journal_mode = WAL;`,
		`PRAGMA synchronous = NORMAL;`,
		`PRAGMA foreign_keys = ON;`,
		`PRAGMA busy_timeout = 5000;`,
	}
	for _, p := range pragmas {
		if _, err := s.db.Exec(p); err != nil {
			return err
		}
	}

	schema := `
CREATE TABLE IF NOT EXISTS sources (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	type TEXT NOT NULL,
	path TEXT NOT NULL DEFAULT '',
	url TEXT NOT NULL DEFAULT '',
	username TEXT NOT NULL DEFAULT '',
	password TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	read_only INTEGER NOT NULL DEFAULT 0,
	album_mode TEXT NOT NULL DEFAULT 'tags',
	filename_pattern TEXT NOT NULL DEFAULT 'title-artist',
	last_scan_at TEXT,
	track_count INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS tracks (
	id TEXT PRIMARY KEY,
	title TEXT NOT NULL,
	artist TEXT NOT NULL,
	artist_id TEXT NOT NULL,
	album_artist TEXT NOT NULL DEFAULT '',
	album TEXT NOT NULL,
	album_id TEXT NOT NULL,
	genre TEXT NOT NULL DEFAULT '',
	year INTEGER NOT NULL DEFAULT 0,
	track_number INTEGER NOT NULL DEFAULT 0,
	disc_number INTEGER NOT NULL DEFAULT 0,
	duration INTEGER NOT NULL DEFAULT 0,
	size INTEGER NOT NULL DEFAULT 0,
	bit_rate INTEGER NOT NULL DEFAULT 0,
	suffix TEXT NOT NULL DEFAULT '',
	content_type TEXT NOT NULL DEFAULT '',
	source_id TEXT NOT NULL,
	source_type TEXT NOT NULL,
	location TEXT NOT NULL,
	cover_path TEXT NOT NULL DEFAULT '',
	embedded_cover INTEGER NOT NULL DEFAULT 0,
	has_cover INTEGER NOT NULL DEFAULT 0,
	lyrics_path TEXT NOT NULL DEFAULT '',
	has_lyrics INTEGER NOT NULL DEFAULT 0,
	replay_gain_track REAL NOT NULL DEFAULT 0,
	replay_gain_album REAL NOT NULL DEFAULT 0,
	audio_locked INTEGER NOT NULL DEFAULT 0,
	added_at TEXT NOT NULL,
	modified_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_tracks_source ON tracks(source_id);
CREATE INDEX IF NOT EXISTS idx_tracks_album ON tracks(album_id);
CREATE INDEX IF NOT EXISTS idx_tracks_artist ON tracks(artist_id);
CREATE INDEX IF NOT EXISTS idx_tracks_title ON tracks(title);

CREATE TABLE IF NOT EXISTS playlists (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	owner TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS playlist_tracks (
	playlist_id TEXT NOT NULL,
	track_id TEXT NOT NULL,
	position INTEGER NOT NULL,
	PRIMARY KEY (playlist_id, track_id),
	FOREIGN KEY (playlist_id) REFERENCES playlists(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_playlist_tracks_pos ON playlist_tracks(playlist_id, position);

CREATE TABLE IF NOT EXISTS starred (
	username TEXT NOT NULL,
	track_id TEXT NOT NULL,
	starred_at TEXT NOT NULL,
	PRIMARY KEY (username, track_id)
);

CREATE TABLE IF NOT EXISTS play_history (
	id TEXT PRIMARY KEY,
	track_id TEXT NOT NULL,
	username TEXT NOT NULL,
	played_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_play_history_user_time ON play_history(username, played_at DESC);
CREATE INDEX IF NOT EXISTS idx_play_history_user_track ON play_history(username, track_id);

CREATE TABLE IF NOT EXISTS users (
	username TEXT PRIMARY KEY,
	password TEXT NOT NULL,
	role TEXT NOT NULL DEFAULT 'listener',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS meta (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS track_overrides (
	track_id TEXT PRIMARY KEY,
	title TEXT,
	artist TEXT,
	album TEXT,
	album_artist TEXT,
	genre TEXT,
	year INTEGER,
	track_number INTEGER,
	disc_number INTEGER,
	cover_path TEXT,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS track_artists (
	track_id TEXT NOT NULL,
	artist_id TEXT NOT NULL,
	name TEXT NOT NULL,
	PRIMARY KEY (track_id, artist_id)
);
CREATE INDEX IF NOT EXISTS idx_track_artists_artist ON track_artists(artist_id);

CREATE TABLE IF NOT EXISTS download_jobs (
	id TEXT PRIMARY KEY,
	token TEXT NOT NULL DEFAULT '',
	stream_token TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	artist TEXT NOT NULL DEFAULT '',
	album TEXT NOT NULL DEFAULT '',
	quality TEXT NOT NULL DEFAULT '',
	source_id TEXT NOT NULL DEFAULT '',
	sub_dir TEXT NOT NULL DEFAULT '',
	organize INTEGER NOT NULL DEFAULT 0,
	save_lyrics INTEGER NOT NULL DEFAULT 0,
	cover TEXT NOT NULL DEFAULT '',
	duration INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'queued',
	progress INTEGER NOT NULL DEFAULT 0,
	bytes_done INTEGER NOT NULL DEFAULT 0,
	bytes_total INTEGER NOT NULL DEFAULT 0,
	relative_path TEXT NOT NULL DEFAULT '',
	error TEXT NOT NULL DEFAULT '',
	replace_track_id TEXT NOT NULL DEFAULT '',
	replace_playlist_id TEXT NOT NULL DEFAULT '',
	lossless_only INTEGER NOT NULL DEFAULT 0,
	keep_cover INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_download_jobs_created ON download_jobs(created_at DESC);

CREATE TABLE IF NOT EXISTS artist_aliases (
	alias_key TEXT PRIMARY KEY,
	canonical_artist TEXT NOT NULL,
	source TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS upgrade_backups (
	id TEXT PRIMARY KEY,
	track_id TEXT NOT NULL,
	old_track_id TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	artist TEXT NOT NULL DEFAULT '',
	album TEXT NOT NULL DEFAULT '',
	old_suffix TEXT NOT NULL DEFAULT '',
	old_bit_rate INTEGER NOT NULL DEFAULT 0,
	old_size INTEGER NOT NULL DEFAULT 0,
	old_location TEXT NOT NULL DEFAULT '',
	old_source_id TEXT NOT NULL DEFAULT '',
	old_source_type TEXT NOT NULL DEFAULT '',
	new_suffix TEXT NOT NULL DEFAULT '',
	new_bit_rate INTEGER NOT NULL DEFAULT 0,
	new_size INTEGER NOT NULL DEFAULT 0,
	backup_file TEXT NOT NULL DEFAULT '',
	fingerprint_sim REAL NOT NULL DEFAULT 0,
	cutoff_hz INTEGER NOT NULL DEFAULT 0,
	quality_note TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT '',
	restored INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_upgrade_backups_track ON upgrade_backups(track_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_upgrade_backups_created ON upgrade_backups(created_at DESC);
`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}

	// Attempt to create FTS5 virtual table for fast full-text search.
	_, err := s.db.Exec(`CREATE VIRTUAL TABLE IF NOT EXISTS tracks_fts USING fts5(track_id UNINDEXED, title, artist, album, genre);`)
	s.hasFTS5 = (err == nil)

	// Safe additive migrations for source-agnostic user library snapshots.
	migrations := []string{
		`ALTER TABLE sources ADD COLUMN album_mode TEXT NOT NULL DEFAULT 'tags'`,
		`ALTER TABLE sources ADD COLUMN filename_pattern TEXT NOT NULL DEFAULT 'title-artist'`,
		`ALTER TABLE tracks ADD COLUMN album_artist TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE tracks ADD COLUMN canonical_key TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX IF NOT EXISTS idx_tracks_canonical ON tracks(canonical_key)`,
		`ALTER TABLE playlist_tracks ADD COLUMN canonical_key TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE playlist_tracks ADD COLUMN title TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE playlist_tracks ADD COLUMN artist TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE playlist_tracks ADD COLUMN album TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE playlist_tracks ADD COLUMN duration INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE playlist_tracks ADD COLUMN cover_url TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE starred ADD COLUMN canonical_key TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE starred ADD COLUMN title TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE starred ADD COLUMN artist TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE starred ADD COLUMN album TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE starred ADD COLUMN duration INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE starred ADD COLUMN cover_url TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE play_history ADD COLUMN canonical_key TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE play_history ADD COLUMN title TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE play_history ADD COLUMN artist TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE play_history ADD COLUMN album TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE play_history ADD COLUMN duration INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE play_history ADD COLUMN cover_url TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE download_jobs ADD COLUMN replace_track_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE download_jobs ADD COLUMN replace_playlist_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE download_jobs ADD COLUMN lossless_only INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE download_jobs ADD COLUMN keep_cover INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE tracks ADD COLUMN audio_locked INTEGER NOT NULL DEFAULT 0`,
	}
	for _, stmt := range migrations {
		_, _ = s.db.Exec(stmt)
	}
	s.backfillCanonicalKeys()
	s.refreshCanonicalKeysT2S()
	s.backfillTrackArtists()
	return nil
}

func (s *SQLiteStore) backfillTrackArtists() {
	rows, err := s.db.Query(`SELECT id, artist, artist_id FROM tracks WHERE id NOT IN (SELECT DISTINCT track_id FROM track_artists)`)
	if err != nil {
		return
	}
	var items []model.Track
	for rows.Next() {
		var tr model.Track
		if rows.Scan(&tr.ID, &tr.Artist, &tr.ArtistID) == nil {
			items = append(items, tr)
		}
	}
	_ = rows.Close()
	if len(items) == 0 {
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	stmt, err := tx.Prepare(`INSERT OR REPLACE INTO track_artists (track_id, artist_id, name) VALUES (?, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		return
	}
	for _, tr := range items {
		for _, ref := range splitTrackArtists(tr) {
			_, _ = stmt.Exec(tr.ID, ref.ID, ref.Name)
		}
	}
	_ = stmt.Close()
	_ = tx.Commit()
}

func (s *SQLiteStore) backfillCanonicalKeys() {
	rows, err := s.db.Query(`SELECT id, artist, title FROM tracks WHERE canonical_key = ''`)
	if err == nil {
		type pair struct{ id, key string }
		var updates []pair
		for rows.Next() {
			var id, artist, title string
			if rows.Scan(&id, &artist, &title) == nil {
				if k := CanonicalTrackKey(artist, title); k != "" {
					updates = append(updates, pair{id: id, key: k})
				}
			}
		}
		_ = rows.Close()
		for _, u := range updates {
			_, _ = s.db.Exec(`UPDATE tracks SET canonical_key = ? WHERE id = ?`, u.key, u.id)
		}
	}
	_, _ = s.db.Exec(`UPDATE playlist_tracks SET
		canonical_key = COALESCE((SELECT t.canonical_key FROM tracks t WHERE t.id = playlist_tracks.track_id), canonical_key),
		title = COALESCE((SELECT t.title FROM tracks t WHERE t.id = playlist_tracks.track_id), title),
		artist = COALESCE((SELECT t.artist FROM tracks t WHERE t.id = playlist_tracks.track_id), artist),
		album = COALESCE((SELECT t.album FROM tracks t WHERE t.id = playlist_tracks.track_id), album),
		duration = COALESCE((SELECT t.duration FROM tracks t WHERE t.id = playlist_tracks.track_id), duration)
		WHERE canonical_key = '' AND title = ''`)
	_, _ = s.db.Exec(`UPDATE starred SET
		canonical_key = COALESCE((SELECT t.canonical_key FROM tracks t WHERE t.id = starred.track_id), canonical_key),
		title = COALESCE((SELECT t.title FROM tracks t WHERE t.id = starred.track_id), title),
		artist = COALESCE((SELECT t.artist FROM tracks t WHERE t.id = starred.track_id), artist),
		album = COALESCE((SELECT t.album FROM tracks t WHERE t.id = starred.track_id), album),
		duration = COALESCE((SELECT t.duration FROM tracks t WHERE t.id = starred.track_id), duration)
		WHERE canonical_key = '' AND title = ''`)
	_, _ = s.db.Exec(`UPDATE play_history SET
		canonical_key = COALESCE((SELECT t.canonical_key FROM tracks t WHERE t.id = play_history.track_id), canonical_key),
		title = COALESCE((SELECT t.title FROM tracks t WHERE t.id = play_history.track_id), title),
		artist = COALESCE((SELECT t.artist FROM tracks t WHERE t.id = play_history.track_id), artist),
		album = COALESCE((SELECT t.album FROM tracks t WHERE t.id = play_history.track_id), album),
		duration = COALESCE((SELECT t.duration FROM tracks t WHERE t.id = play_history.track_id), duration)
		WHERE canonical_key = '' AND title = ''`)
}

// refreshCanonicalKeysT2S runs once after Traditional->Simplified folding is added
// so existing tracks and playlist snapshots recompute canonical_key and auto-rebind
// any Traditional/Simplified matches.
func (s *SQLiteStore) refreshCanonicalKeysT2S() {
	const flagKey = "canonical_key_t2s_v3"
	var flagVal string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, flagKey).Scan(&flagVal); err == nil && flagVal == "1" {
		return
	}
	// 1. Recompute tracks.canonical_key
	if rows, err := s.db.Query(`SELECT id, artist, title, canonical_key FROM tracks`); err == nil {
		type upd struct{ id, key string }
		var list []upd
		for rows.Next() {
			var id, artist, title, cur string
			if rows.Scan(&id, &artist, &title, &cur) == nil {
				nk := CanonicalTrackKey(artist, title)
				if nk != "" && nk != cur {
					list = append(list, upd{id: id, key: nk})
				}
			}
		}
		_ = rows.Close()
		if len(list) > 0 {
			if tx, err := s.db.Begin(); err == nil {
				for _, u := range list {
					_, _ = tx.Exec(`UPDATE tracks SET canonical_key = ? WHERE id = ?`, u.key, u.id)
				}
				_ = tx.Commit()
			}
		}
	}
	// 2. Recompute playlist_tracks.canonical_key
	if rows, err := s.db.Query(`SELECT playlist_id, track_id, artist, title, canonical_key FROM playlist_tracks`); err == nil {
		type upd struct{ pid, tid, key string }
		var list []upd
		for rows.Next() {
			var pid, tid, artist, title, cur string
			if rows.Scan(&pid, &tid, &artist, &title, &cur) == nil {
				nk := CanonicalTrackKey(artist, title)
				if nk != "" && nk != cur {
					list = append(list, upd{pid: pid, tid: tid, key: nk})
				}
			}
		}
		_ = rows.Close()
		if len(list) > 0 {
			if tx, err := s.db.Begin(); err == nil {
				for _, u := range list {
					_, _ = tx.Exec(`UPDATE playlist_tracks SET canonical_key = ? WHERE playlist_id = ? AND track_id = ?`, u.key, u.pid, u.tid)
				}
				_ = tx.Commit()
			}
		}
	}
	// 3. Recompute starred.canonical_key
	if rows, err := s.db.Query(`SELECT username, track_id, artist, title, canonical_key FROM starred`); err == nil {
		type upd struct{ user, tid, key string }
		var list []upd
		for rows.Next() {
			var user, tid, artist, title, cur string
			if rows.Scan(&user, &tid, &artist, &title, &cur) == nil {
				nk := CanonicalTrackKey(artist, title)
				if nk != "" && nk != cur {
					list = append(list, upd{user: user, tid: tid, key: nk})
				}
			}
		}
		_ = rows.Close()
		if len(list) > 0 {
			if tx, err := s.db.Begin(); err == nil {
				for _, u := range list {
					_, _ = tx.Exec(`UPDATE starred SET canonical_key = ? WHERE username = ? AND track_id = ?`, u.key, u.user, u.tid)
				}
				_ = tx.Commit()
			}
		}
	}
	_, _ = s.rebindMissingPlaylistTracksLocked("", nil)
	_, _ = s.db.Exec(`INSERT INTO meta (key, value) VALUES (?, '1') ON CONFLICT(key) DO UPDATE SET value = '1'`, flagKey)
}

// autoMigrateFromJSON imports legacy JSONStore data once if SQLite has 0 sources and 0 tracks
// and legacy JSON files exist in dataDir.
func (s *SQLiteStore) autoMigrateFromJSON() error {
	tracks, _, _, sources := s.Counts()
	if tracks > 0 || sources > 0 {
		return nil
	}
	hasLegacy := false
	for _, name := range []string{"sources.json", "library.json", "playlists.json", "starred.json", "history.json", "users.json"} {
		if _, err := os.Stat(filepath.Join(s.dataDir, name)); err == nil {
			hasLegacy = true
			break
		}
	}
	if !hasLegacy {
		return nil
	}

	legacy, err := NewJSONStore(s.dataDir)
	if err != nil {
		return err
	}
	for _, src := range legacy.ListSources() {
		if _, err := s.SaveSource(src); err != nil {
			return err
		}
	}
	// Group legacy tracks by sourceID and replace
	bySource := make(map[string][]model.Track)
	for _, tr := range legacy.ListTracks(model.TrackQuery{}) {
		bySource[tr.SourceID] = append(bySource[tr.SourceID], tr)
	}
	for srcID, list := range bySource {
		if err := s.ReplaceSourceTracks(srcID, list); err != nil {
			return err
		}
	}
	for _, pl := range legacy.ListPlaylists() {
		created, err := s.CreatePlaylist(pl.Name, pl.Description)
		if err != nil {
			return err
		}
		for _, tid := range pl.TrackIDs {
			if snap, ok := pl.TrackSnapshots[tid]; ok && snap.Title != "" {
				_, _ = s.AddTrackSnapshotToPlaylist(created.ID, snap)
			} else {
				_, _ = s.AddTrackToPlaylist(created.ID, tid)
			}
		}
	}
	for _, u := range legacy.ListUsers() {
		_, _ = s.SaveUser(u)
	}
	for u, m := range legacy.starred {
		for tid, entry := range m {
			if entry.Snapshot.Title != "" {
				_ = s.StarTrackSnapshot(u, entry.Snapshot)
			} else {
				_ = s.StarTrack(u, tid)
			}
		}
	}
	for _, ev := range legacy.history {
		if ev.Title != "" {
			_ = s.RecordPlaySnapshot(ev.Username, model.TrackSnapshot{
				TrackID: ev.TrackID, CanonicalKey: ev.CanonicalKey, Title: ev.Title,
				Artist: ev.Artist, Album: ev.Album, Duration: ev.Duration, CoverURL: ev.CoverURL,
			}, ev.PlayedAt)
		} else {
			_ = s.RecordPlay(ev.Username, ev.TrackID, ev.PlayedAt)
		}
	}
	return nil
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		t = time.Now()
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(v string) time.Time {
	if v == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return t
	}
	t, _ := time.Parse(time.RFC3339, v)
	return t
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// --- Sources ---

func (s *SQLiteStore) ListSources() []model.Source {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.reader().Query(`SELECT id, name, type, path, url, username, password, enabled, read_only, album_mode, filename_pattern, last_scan_at, track_count, created_at, updated_at FROM sources ORDER BY type ASC, name ASC`)
	if err != nil {
		return []model.Source{}
	}
	defer rows.Close()
	var out []model.Source
	for rows.Next() {
		src, err := scanSource(rows)
		if err == nil {
			out = append(out, src)
		}
	}
	return out
}

func (s *SQLiteStore) GetSource(id string) (model.Source, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	row := s.reader().QueryRow(`SELECT id, name, type, path, url, username, password, enabled, read_only, album_mode, filename_pattern, last_scan_at, track_count, created_at, updated_at FROM sources WHERE id = ?`, id)
	src, err := scanSourceRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Source{}, ErrNotFound
	}
	return src, err
}

func (s *SQLiteStore) SaveSource(src model.Source) (model.Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if src.ID == "" {
		src.ID = "src-" + randID(6)
		src.CreatedAt = now
	} else {
		row := s.db.QueryRow(`SELECT id, name, type, path, url, username, password, enabled, read_only, album_mode, filename_pattern, last_scan_at, track_count, created_at, updated_at FROM sources WHERE id = ?`, src.ID)
		if existing, err := scanSourceRow(row); err == nil {
			if src.CreatedAt.IsZero() {
				src.CreatedAt = existing.CreatedAt
			}
			if src.Password == "" || src.Password == "********" {
				src.Password = existing.Password
			}
			if src.LastScanAt == nil {
				src.LastScanAt = existing.LastScanAt
			}
			if src.TrackCount == 0 && existing.TrackCount > 0 {
				src.TrackCount = existing.TrackCount
			}
			if src.AlbumMode == "" {
				src.AlbumMode = existing.AlbumMode
			}
			if src.FilenamePattern == "" {
				src.FilenamePattern = existing.FilenamePattern
			}
		} else if src.CreatedAt.IsZero() {
			src.CreatedAt = now
		}
	}
	src.AlbumMode = model.NormalizeAlbumMode(src.AlbumMode)
	src.FilenamePattern = model.NormalizeFilenamePattern(src.FilenamePattern)
	src.HasPassword = src.Password != ""
	src.UpdatedAt = now

	var lastScan sql.NullString
	if src.LastScanAt != nil {
		lastScan = sql.NullString{String: formatTime(*src.LastScanAt), Valid: true}
	}
	_, err := s.db.Exec(`
INSERT INTO sources (id, name, type, path, url, username, password, enabled, read_only, album_mode, filename_pattern, last_scan_at, track_count, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	name=excluded.name, type=excluded.type, path=excluded.path, url=excluded.url,
	username=excluded.username, password=excluded.password, enabled=excluded.enabled,
	read_only=excluded.read_only, album_mode=excluded.album_mode,
	filename_pattern=excluded.filename_pattern, last_scan_at=excluded.last_scan_at,
	track_count=excluded.track_count, updated_at=excluded.updated_at`,
		src.ID, src.Name, string(src.Type), src.Path, src.URL, src.Username, src.Password,
		boolToInt(src.Enabled), boolToInt(src.ReadOnly), src.AlbumMode, src.FilenamePattern, lastScan, src.TrackCount,
		formatTime(src.CreatedAt), formatTime(src.UpdatedAt),
	)
	if err != nil {
		return model.Source{}, err
	}
	return src, nil
}

func (s *SQLiteStore) DeleteSource(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.Exec(`DELETE FROM sources WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	if s.hasFTS5 {
		_, _ = tx.Exec(`DELETE FROM tracks_fts WHERE track_id IN (SELECT id FROM tracks WHERE source_id = ?)`, id)
	}
	_, _ = tx.Exec(`DELETE FROM track_artists WHERE track_id IN (SELECT id FROM tracks WHERE source_id = ?)`, id)
	if _, err := tx.Exec(`DELETE FROM tracks WHERE source_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// --- Library ---

func loadOverridesTx(tx *sql.Tx) map[string]model.TrackOverride {
	out := make(map[string]model.TrackOverride)
	rows, err := tx.Query(`SELECT track_id, title, artist, album, album_artist, genre, year, track_number, disc_number, cover_path, updated_at FROM track_overrides`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		if ov, err := scanTrackOverride(rows); err == nil {
			out[ov.TrackID] = ov
		}
	}
	return out
}

func loadOverrideTx(tx *sql.Tx, trackID string) (model.TrackOverride, bool) {
	row := tx.QueryRow(`SELECT track_id, title, artist, album, album_artist, genre, year, track_number, disc_number, cover_path, updated_at FROM track_overrides WHERE track_id = ?`, trackID)
	ov, err := scanTrackOverride(row)
	if err != nil {
		return model.TrackOverride{}, false
	}
	return ov, true
}

func scanTrackOverride(r rowScanner) (model.TrackOverride, error) {
	var ov model.TrackOverride
	var title, artist, album, albumArtist, genre, coverPath sql.NullString
	var year, trackNum, discNum sql.NullInt64
	var updatedAt string
	err := r.Scan(&ov.TrackID, &title, &artist, &album, &albumArtist, &genre, &year, &trackNum, &discNum, &coverPath, &updatedAt)
	if err != nil {
		return model.TrackOverride{}, err
	}
	if title.Valid {
		v := title.String
		ov.Title = &v
	}
	if artist.Valid {
		v := artist.String
		ov.Artist = &v
	}
	if album.Valid {
		v := album.String
		ov.Album = &v
	}
	if albumArtist.Valid {
		v := albumArtist.String
		ov.AlbumArtist = &v
	}
	if genre.Valid {
		v := genre.String
		ov.Genre = &v
	}
	if year.Valid {
		v := int(year.Int64)
		ov.Year = &v
	}
	if trackNum.Valid {
		v := int(trackNum.Int64)
		ov.TrackNumber = &v
	}
	if discNum.Valid {
		v := int(discNum.Int64)
		ov.DiscNumber = &v
	}
	if coverPath.Valid {
		v := coverPath.String
		ov.CoverPath = &v
	}
	ov.UpdatedAt = parseTime(updatedAt)
	return ov, nil
}

func nullStringPtr(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullIntPtr(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func (s *SQLiteStore) ReplaceSourceTracks(sourceID string, tracks []model.Track) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	overrides := loadOverridesTx(tx)

	lockedByID := make(map[string]bool)
	lockedByLoc := make(map[string]bool)
	if lockRows, err := tx.Query(`SELECT id, location FROM tracks WHERE source_id = ? AND audio_locked = 1`, sourceID); err == nil {
		for lockRows.Next() {
			var id, loc string
			if lockRows.Scan(&id, &loc) == nil {
				lockedByID[id] = true
				if loc != "" {
					lockedByLoc[loc] = true
				}
			}
		}
		_ = lockRows.Close()
	}

	if s.hasFTS5 {
		_, _ = tx.Exec(`DELETE FROM tracks_fts WHERE track_id IN (SELECT id FROM tracks WHERE source_id = ?)`, sourceID)
	}
	_, _ = tx.Exec(`DELETE FROM track_artists WHERE track_id IN (SELECT id FROM tracks WHERE source_id = ?)`, sourceID)
	if _, err := tx.Exec(`DELETE FROM tracks WHERE source_id = ?`, sourceID); err != nil {
		return err
	}

	stmt, err := tx.Prepare(`
INSERT OR REPLACE INTO tracks (
	id, title, artist, artist_id, album_artist, album, album_id, genre, year, track_number, disc_number,
	duration, size, bit_rate, suffix, content_type, source_id, source_type, location,
	cover_path, embedded_cover, has_cover, lyrics_path, has_lyrics,
	replay_gain_track, replay_gain_album, canonical_key, audio_locked, added_at, modified_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	arStmt, err := tx.Prepare(`INSERT OR REPLACE INTO track_artists (track_id, artist_id, name) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer arStmt.Close()

	var ftsStmt *sql.Stmt
	if s.hasFTS5 {
		ftsStmt, _ = tx.Prepare(`INSERT INTO tracks_fts (track_id, title, artist, album, genre) VALUES (?, ?, ?, ?, ?)`)
		if ftsStmt != nil {
			defer ftsStmt.Close()
		}
	}

	for _, tr := range tracks {
		if lockedByID[tr.ID] || (tr.Location != "" && lockedByLoc[tr.Location]) {
			tr.AudioLocked = true
		}
		if ov, hasOv := overrides[tr.ID]; hasOv {
			ApplyTrackOverride(&tr, ov)
		}
		if tr.CanonicalKey == "" {
			tr.CanonicalKey = CanonicalTrackKey(tr.Artist, tr.Title)
		}
		if _, err := stmt.Exec(
			tr.ID, tr.Title, tr.Artist, tr.ArtistID, tr.AlbumArtist, tr.Album, tr.AlbumID, tr.Genre,
			tr.Year, tr.TrackNumber, tr.DiscNumber, tr.Duration, tr.Size, tr.BitRate,
			tr.Suffix, tr.ContentType, tr.SourceID, string(tr.SourceType), tr.Location,
			tr.CoverPath, boolToInt(tr.EmbeddedCover), boolToInt(tr.HasCover),
			tr.LyricsPath, boolToInt(tr.HasLyrics), tr.ReplayGainTrack, tr.ReplayGainAlbum,
			tr.CanonicalKey, boolToInt(tr.AudioLocked), formatTime(tr.AddedAt), formatTime(tr.ModifiedAt),
		); err != nil {
			return err
		}
		for _, ref := range splitTrackArtists(tr) {
			_, _ = arStmt.Exec(tr.ID, ref.ID, ref.Name)
		}
		if ftsStmt != nil {
			_, _ = ftsStmt.Exec(tr.ID, tr.Title, tr.Artist, tr.Album, tr.Genre)
		}
	}

	now := formatTime(time.Now())
	_, _ = tx.Exec(`UPDATE sources SET last_scan_at = ?, track_count = ?, updated_at = ? WHERE id = ?`, now, len(tracks), now, sourceID)
	return tx.Commit()
}

func (s *SQLiteStore) SyncSourceTracks(sourceID string, tracks []model.Track) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Load existing track IDs, added_at timestamps & audio_locked flags for this source.
	existingAddedAt := make(map[string]time.Time)
	lockedByID := make(map[string]bool)
	lockedByLoc := make(map[string]bool)
	rows, err := tx.Query(`SELECT id, location, added_at, audio_locked FROM tracks WHERE source_id = ?`, sourceID)
	if err == nil {
		for rows.Next() {
			var id, loc, addedStr string
			var lockedInt int
			if rows.Scan(&id, &loc, &addedStr, &lockedInt) == nil {
				existingAddedAt[id] = parseTime(addedStr)
				if lockedInt != 0 {
					lockedByID[id] = true
					if loc != "" {
						lockedByLoc[loc] = true
					}
				}
			}
		}
		_ = rows.Close()
	}

	overrides := loadOverridesTx(tx)

	incomingIDs := make(map[string]bool, len(tracks))
	for _, tr := range tracks {
		incomingIDs[tr.ID] = true
	}

	// Delete stale tracks no longer present in incoming slice.
	for oldID := range existingAddedAt {
		if !incomingIDs[oldID] {
			if s.hasFTS5 {
				_, _ = tx.Exec(`DELETE FROM tracks_fts WHERE track_id = ?`, oldID)
			}
			_, _ = tx.Exec(`DELETE FROM track_artists WHERE track_id = ?`, oldID)
			_, _ = tx.Exec(`DELETE FROM tracks WHERE id = ?`, oldID)
		}
	}

	upsertStmt, err := tx.Prepare(`
INSERT OR REPLACE INTO tracks (
	id, title, artist, artist_id, album_artist, album, album_id, genre, year, track_number, disc_number,
	duration, size, bit_rate, suffix, content_type, source_id, source_type, location,
	cover_path, embedded_cover, has_cover, lyrics_path, has_lyrics,
	replay_gain_track, replay_gain_album, canonical_key, audio_locked, added_at, modified_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer upsertStmt.Close()

	delArStmt, err := tx.Prepare(`DELETE FROM track_artists WHERE track_id = ?`)
	if err != nil {
		return err
	}
	defer delArStmt.Close()

	insArStmt, err := tx.Prepare(`INSERT OR REPLACE INTO track_artists (track_id, artist_id, name) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer insArStmt.Close()

	var delFtsStmt, insFtsStmt *sql.Stmt
	if s.hasFTS5 {
		delFtsStmt, _ = tx.Prepare(`DELETE FROM tracks_fts WHERE track_id = ?`)
		if delFtsStmt != nil {
			defer delFtsStmt.Close()
		}
		insFtsStmt, _ = tx.Prepare(`INSERT INTO tracks_fts (track_id, title, artist, album, genre) VALUES (?, ?, ?, ?, ?)`)
		if insFtsStmt != nil {
			defer insFtsStmt.Close()
		}
	}

	for _, tr := range tracks {
		if prevAdded, existed := existingAddedAt[tr.ID]; existed && !prevAdded.IsZero() {
			tr.AddedAt = prevAdded
		}
		if lockedByID[tr.ID] || (tr.Location != "" && lockedByLoc[tr.Location]) {
			tr.AudioLocked = true
		}
		if ov, hasOv := overrides[tr.ID]; hasOv {
			ApplyTrackOverride(&tr, ov)
		}
		if tr.CanonicalKey == "" {
			tr.CanonicalKey = CanonicalTrackKey(tr.Artist, tr.Title)
		}
		if _, err := upsertStmt.Exec(
			tr.ID, tr.Title, tr.Artist, tr.ArtistID, tr.AlbumArtist, tr.Album, tr.AlbumID, tr.Genre,
			tr.Year, tr.TrackNumber, tr.DiscNumber, tr.Duration, tr.Size, tr.BitRate,
			tr.Suffix, tr.ContentType, tr.SourceID, string(tr.SourceType), tr.Location,
			tr.CoverPath, boolToInt(tr.EmbeddedCover), boolToInt(tr.HasCover),
			tr.LyricsPath, boolToInt(tr.HasLyrics), tr.ReplayGainTrack, tr.ReplayGainAlbum,
			tr.CanonicalKey, boolToInt(tr.AudioLocked), formatTime(tr.AddedAt), formatTime(tr.ModifiedAt),
		); err != nil {
			return err
		}
		_, _ = delArStmt.Exec(tr.ID)
		for _, ref := range splitTrackArtists(tr) {
			_, _ = insArStmt.Exec(tr.ID, ref.ID, ref.Name)
		}
		if delFtsStmt != nil && insFtsStmt != nil {
			_, _ = delFtsStmt.Exec(tr.ID)
			_, _ = insFtsStmt.Exec(tr.ID, tr.Title, tr.Artist, tr.Album, tr.Genre)
		}
	}

	now := formatTime(time.Now())
	_, _ = tx.Exec(`UPDATE sources SET last_scan_at = ?, track_count = ?, updated_at = ? WHERE id = ?`, now, len(tracks), now, sourceID)
	return tx.Commit()
}

func (s *SQLiteStore) UpsertTrack(tr model.Track) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var prevAdded string
	var prevLocked int
	if err := tx.QueryRow(`SELECT added_at, audio_locked FROM tracks WHERE id = ?`, tr.ID).Scan(&prevAdded, &prevLocked); err == nil {
		if tr.AddedAt.IsZero() {
			if t := parseTime(prevAdded); !t.IsZero() {
				tr.AddedAt = t
			}
		}
		if prevLocked != 0 {
			tr.AudioLocked = true
		}
	} else if !tr.AudioLocked && tr.Location != "" {
		var locLocked int
		if err := tx.QueryRow(`SELECT audio_locked FROM tracks WHERE source_id = ? AND location = ? LIMIT 1`, tr.SourceID, tr.Location).Scan(&locLocked); err == nil && locLocked != 0 {
			tr.AudioLocked = true
		}
	}
	if ov, hasOv := loadOverrideTx(tx, tr.ID); hasOv {
		ApplyTrackOverride(&tr, ov)
	}
	if tr.CanonicalKey == "" {
		tr.CanonicalKey = CanonicalTrackKey(tr.Artist, tr.Title)
	}

	if _, err := tx.Exec(`
INSERT OR REPLACE INTO tracks (
	id, title, artist, artist_id, album_artist, album, album_id, genre, year, track_number, disc_number,
	duration, size, bit_rate, suffix, content_type, source_id, source_type, location,
	cover_path, embedded_cover, has_cover, lyrics_path, has_lyrics,
	replay_gain_track, replay_gain_album, canonical_key, audio_locked, added_at, modified_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		tr.ID, tr.Title, tr.Artist, tr.ArtistID, tr.AlbumArtist, tr.Album, tr.AlbumID, tr.Genre,
		tr.Year, tr.TrackNumber, tr.DiscNumber, tr.Duration, tr.Size, tr.BitRate,
		tr.Suffix, tr.ContentType, tr.SourceID, string(tr.SourceType), tr.Location,
		tr.CoverPath, boolToInt(tr.EmbeddedCover), boolToInt(tr.HasCover),
		tr.LyricsPath, boolToInt(tr.HasLyrics), tr.ReplayGainTrack, tr.ReplayGainAlbum,
		tr.CanonicalKey, boolToInt(tr.AudioLocked), formatTime(tr.AddedAt), formatTime(tr.ModifiedAt),
	); err != nil {
		return err
	}
	_, _ = tx.Exec(`DELETE FROM track_artists WHERE track_id = ?`, tr.ID)
	for _, ref := range splitTrackArtists(tr) {
		_, _ = tx.Exec(`INSERT OR REPLACE INTO track_artists (track_id, artist_id, name) VALUES (?, ?, ?)`, tr.ID, ref.ID, ref.Name)
	}
	if s.hasFTS5 {
		_, _ = tx.Exec(`DELETE FROM tracks_fts WHERE track_id = ?`, tr.ID)
		_, _ = tx.Exec(`INSERT INTO tracks_fts (track_id, title, artist, album, genre) VALUES (?, ?, ?, ?, ?)`,
			tr.ID, tr.Title, tr.Artist, tr.Album, tr.Genre)
	}
	var count int
	_ = tx.QueryRow(`SELECT COUNT(*) FROM tracks WHERE source_id = ?`, tr.SourceID).Scan(&count)
	now := formatTime(time.Now())
	_, _ = tx.Exec(`UPDATE sources SET track_count = ?, updated_at = ? WHERE id = ?`, count, now, tr.SourceID)
	return tx.Commit()
}

func (s *SQLiteStore) SetTrackAudioLocked(trackID string, locked bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE tracks SET audio_locked = ? WHERE id = ?`, boolToInt(locked), trackID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) SaveTrackOverride(ov model.TrackOverride) (model.Track, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return model.Track{}, err
	}
	defer func() { _ = tx.Rollback() }()

	row := tx.QueryRow("SELECT "+trackSelectCols+" FROM tracks t WHERE t.id = ?", ov.TrackID)
	tr, err := scanTrackRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Track{}, ErrNotFound
	}
	if err != nil {
		return model.Track{}, err
	}

	existingOv, _ := loadOverrideTx(tx, ov.TrackID)
	ov.UpdatedAt = time.Now()
	merged := MergeTrackOverride(existingOv, ov)

	if _, err := tx.Exec(`
INSERT OR REPLACE INTO track_overrides (
	track_id, title, artist, album, album_artist, genre, year, track_number, disc_number, cover_path, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		merged.TrackID, nullStringPtr(merged.Title), nullStringPtr(merged.Artist),
		nullStringPtr(merged.Album), nullStringPtr(merged.AlbumArtist), nullStringPtr(merged.Genre),
		nullIntPtr(merged.Year), nullIntPtr(merged.TrackNumber), nullIntPtr(merged.DiscNumber),
		nullStringPtr(merged.CoverPath), formatTime(merged.UpdatedAt),
	); err != nil {
		return model.Track{}, err
	}

	ApplyTrackOverride(&tr, merged)
	if _, err := tx.Exec(`
UPDATE tracks SET
	title = ?, artist = ?, artist_id = ?, album_artist = ?, album = ?, album_id = ?,
	genre = ?, year = ?, track_number = ?, disc_number = ?,
	cover_path = ?, has_cover = ?, canonical_key = ?
WHERE id = ?`,
		tr.Title, tr.Artist, tr.ArtistID, tr.AlbumArtist, tr.Album, tr.AlbumID,
		tr.Genre, tr.Year, tr.TrackNumber, tr.DiscNumber,
		tr.CoverPath, boolToInt(tr.HasCover), tr.CanonicalKey, tr.ID,
	); err != nil {
		return model.Track{}, err
	}
	_, _ = tx.Exec(`DELETE FROM track_artists WHERE track_id = ?`, tr.ID)
	for _, ref := range splitTrackArtists(tr) {
		_, _ = tx.Exec(`INSERT OR REPLACE INTO track_artists (track_id, artist_id, name) VALUES (?, ?, ?)`, tr.ID, ref.ID, ref.Name)
	}
	if s.hasFTS5 {
		_, _ = tx.Exec(`DELETE FROM tracks_fts WHERE track_id = ?`, tr.ID)
		_, _ = tx.Exec(`INSERT INTO tracks_fts (track_id, title, artist, album, genre) VALUES (?, ?, ?, ?, ?)`,
			tr.ID, tr.Title, tr.Artist, tr.Album, tr.Genre)
	}
	if err := tx.Commit(); err != nil {
		return model.Track{}, err
	}
	return tr, nil
}

func (s *SQLiteStore) DeleteTrack(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var sourceID string
	err = tx.QueryRow(`SELECT source_id FROM tracks WHERE id = ?`, id).Scan(&sourceID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if s.hasFTS5 {
		_, _ = tx.Exec(`DELETE FROM tracks_fts WHERE track_id = ?`, id)
	}
	_, _ = tx.Exec(`DELETE FROM track_artists WHERE track_id = ?`, id)
	_, _ = tx.Exec(`DELETE FROM track_overrides WHERE track_id = ?`, id)
	if _, err := tx.Exec(`DELETE FROM tracks WHERE id = ?`, id); err != nil {
		return err
	}
	var count int
	_ = tx.QueryRow(`SELECT COUNT(*) FROM tracks WHERE source_id = ?`, sourceID).Scan(&count)
	_, _ = tx.Exec(`UPDATE sources SET track_count = ?, updated_at = ? WHERE id = ?`, count, formatTime(time.Now()), sourceID)
	return tx.Commit()
}

func (s *SQLiteStore) ListDuplicateTracks() [][]model.Track {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.reader().Query("SELECT " + trackSelectCols + ` FROM tracks t WHERE t.canonical_key != '' AND t.canonical_key IN (SELECT canonical_key FROM tracks WHERE canonical_key != '' GROUP BY canonical_key HAVING COUNT(*) > 1)`)
	if err != nil {
		return [][]model.Track{}
	}
	defer rows.Close()
	var tracks []model.Track
	for rows.Next() {
		if tr, err := scanTrack(rows); err == nil {
			tracks = append(tracks, tr)
		}
	}
	return buildDuplicateGroups(tracks)
}

func (s *SQLiteStore) resolveSnapshotLocked(snap model.TrackSnapshot) (model.Track, bool) {
	return s.resolveSnapshotWith(s.db, snap)
}

func (s *SQLiteStore) resolveSnapshotWith(qdb *sql.DB, snap model.TrackSnapshot) (model.Track, bool) {
	if snap.TrackID != "" {
		row := qdb.QueryRow("SELECT "+trackSelectCols+" FROM tracks t WHERE t.id = ?", snap.TrackID)
		if tr, err := scanTrackRow(row); err == nil {
			return tr, true
		}
	}
	key := snap.CanonicalKey
	if key == "" {
		key = CanonicalTrackKey(snap.Artist, snap.Title)
	}
	if key != "" {
		rows, err := qdb.Query("SELECT "+trackSelectCols+" FROM tracks t WHERE t.canonical_key = ?", key)
		if err == nil {
			var cands []model.Track
			for rows.Next() {
				if tr, scanErr := scanTrack(rows); scanErr == nil {
					cands = append(cands, tr)
				}
			}
			_ = rows.Close()
			if best, ok := PickBestTrack(cands, snap.Duration); ok {
				return best, true
			}
		}
	}
	if snap.Title != "" {
		return SyntheticTrackFromSnapshot(snap), true
	}
	return model.Track{}, false
}

func (s *SQLiteStore) buildTrackWhere(q model.TrackQuery) (string, []any) {
	var conds []string
	var args []any
	if q.AlbumID != "" {
		conds = append(conds, "t.album_id = ?")
		args = append(args, q.AlbumID)
	}
	if q.ArtistID != "" {
		conds = append(conds, "(t.artist_id = ? OR EXISTS (SELECT 1 FROM track_artists ta WHERE ta.track_id = t.id AND ta.artist_id = ?))")
		args = append(args, q.ArtistID, q.ArtistID)
	}
	if q.SourceID != "" {
		conds = append(conds, "t.source_id = ?")
		args = append(args, q.SourceID)
	}
	tokens := TokenizeQuery(q.Query)
	if len(tokens) > 0 {
		var tokConds []string
		var tokArgs []any
		for _, tok := range tokens {
			like := "%" + tok + "%"
			tokConds = append(tokConds, `(LOWER(t.title) LIKE ? OR LOWER(t.artist) LIKE ? OR LOWER(t.album) LIKE ? OR LOWER(t.genre) LIKE ? OR CAST(t.year AS TEXT) LIKE ?)`)
			tokArgs = append(tokArgs, like, like, like, like, like)
		}
		andExpr := "(" + strings.Join(tokConds, " AND ") + ")"
		needle := strings.TrimSpace(q.Query)
		if s.hasFTS5 && isSafeFTSQuery(needle) {
			ftsExpr := buildFTSPrefixQuery(needle)
			conds = append(conds, `(t.id IN (SELECT track_id FROM tracks_fts WHERE tracks_fts MATCH ?) OR `+andExpr+`)`)
			args = append(args, ftsExpr)
			args = append(args, tokArgs...)
		} else {
			conds = append(conds, andExpr)
			args = append(args, tokArgs...)
		}
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

func isSafeFTSQuery(q string) bool {
	for _, r := range q {
		if r == '"' || r == '*' || r == '(' || r == ')' || r == ':' {
			return false
		}
	}
	return len(strings.Fields(q)) > 0
}

func buildFTSPrefixQuery(q string) string {
	fields := strings.Fields(q)
	parts := make([]string, 0, len(fields))
	for _, f := range fields {
		clean := strings.ReplaceAll(f, `"`, "")
		if clean != "" {
			parts = append(parts, `"`+clean+`"*`)
		}
	}
	return strings.Join(parts, " ")
}

const trackSelectCols = `t.id, t.title, t.artist, t.artist_id, t.album_artist, t.album, t.album_id, t.genre, t.year, t.track_number, t.disc_number, t.duration, t.size, t.bit_rate, t.suffix, t.content_type, t.source_id, t.source_type, t.location, t.cover_path, t.embedded_cover, t.has_cover, t.lyrics_path, t.has_lyrics, t.replay_gain_track, t.replay_gain_album, t.canonical_key, t.audio_locked, t.added_at, t.modified_at`

func (s *SQLiteStore) ListTracks(q model.TrackQuery) []model.Track {
	s.mu.RLock()
	defer s.mu.RUnlock()
	where, args := s.buildTrackWhere(q)

	orderBy := " ORDER BY LOWER(t.title) ASC"
	switch q.Sort {
	case "newest":
		orderBy = " ORDER BY t.modified_at DESC"
	case "artist":
		orderBy = " ORDER BY LOWER(t.artist) ASC, t.track_number ASC"
	case "album":
		orderBy = " ORDER BY LOWER(t.album) ASC, t.disc_number ASC, t.track_number ASC"
	}

	sqlStr := "SELECT " + trackSelectCols + " FROM tracks t" + where + orderBy
	if q.Limit > 0 {
		sqlStr += fmt.Sprintf(" LIMIT %d", q.Limit)
		if q.Offset > 0 {
			sqlStr += fmt.Sprintf(" OFFSET %d", q.Offset)
		}
	} else if q.Offset > 0 {
		sqlStr += fmt.Sprintf(" LIMIT -1 OFFSET %d", q.Offset)
	}

	rows, err := s.reader().Query(sqlStr, args...)
	if err != nil {
		return []model.Track{}
	}
	defer rows.Close()
	var out []model.Track
	for rows.Next() {
		tr, err := scanTrack(rows)
		if err == nil {
			out = append(out, tr)
		}
	}
	return out
}

func (s *SQLiteStore) CountTracks(q model.TrackQuery) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	where, args := s.buildTrackWhere(q)
	var count int
	_ = s.reader().QueryRow("SELECT COUNT(*) FROM tracks t"+where, args...).Scan(&count)
	return count
}

func (s *SQLiteStore) GetTrack(id string) (model.Track, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	row := s.reader().QueryRow("SELECT "+trackSelectCols+" FROM tracks t WHERE t.id = ?", id)
	tr, err := scanTrackRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Track{}, ErrNotFound
	}
	return tr, err
}

func (s *SQLiteStore) ListAlbums(query, artistID, sortBy string) []model.Album {
	tracks := s.ListTracks(model.TrackQuery{ArtistID: artistID})
	tokens := TokenizeQuery(query)
	albumMap := make(map[string]*model.Album)
	albumArtists := make(map[string]map[string]bool)
	albumAlbumArtists := make(map[string]map[string]string)
	for _, tr := range tracks {
		if tr.AlbumID == "" || tr.Album == "" {
			continue
		}
		if len(tokens) > 0 && !MatchesAllTokens(tokens, tr.Album, tr.Artist, tr.AlbumArtist, tr.Genre) {
			continue
		}
		al, ok := albumMap[tr.AlbumID]
		if !ok {
			al = &model.Album{
				ID:        tr.AlbumID,
				Name:      tr.Album,
				Artist:    tr.Artist,
				ArtistID:  tr.ArtistID,
				Year:      tr.Year,
				Genre:     tr.Genre,
				CoverID:   tr.ID,
				CreatedAt: tr.ModifiedAt,
			}
			albumMap[tr.AlbumID] = al
			albumArtists[tr.AlbumID] = make(map[string]bool)
			albumAlbumArtists[tr.AlbumID] = make(map[string]string)
		}
		if key := strings.ToLower(strings.TrimSpace(tr.Artist)); key != "" {
			albumArtists[tr.AlbumID][key] = true
		}
		if aa := strings.TrimSpace(tr.AlbumArtist); aa != "" {
			albumAlbumArtists[tr.AlbumID][strings.ToLower(aa)] = aa
		}
		al.TrackCount++
		al.Duration += tr.Duration
		if al.Year == 0 && tr.Year > 0 {
			al.Year = tr.Year
		}
		if tr.ModifiedAt.After(al.CreatedAt) {
			al.CreatedAt = tr.ModifiedAt
		}
		if !al.HasCover && tr.HasCover {
			al.HasCover = true
			al.CoverID = tr.ID
		}
	}
	albums := make([]model.Album, 0, len(albumMap))
	for id, al := range albumMap {
		if len(albumAlbumArtists[id]) == 1 {
			for k, name := range albumAlbumArtists[id] {
				al.Artist = name
				al.ArtistID = stableStoreID("ar", k)
			}
		} else if len(albumArtists[id]) > 1 {
			al.Artist = "Various Artists"
			al.ArtistID = ""
		}
		albums = append(albums, *al)
	}
	sort.Slice(albums, func(i, j int) bool {
		switch sortBy {
		case "newest", "recent":
			return albums[i].CreatedAt.After(albums[j].CreatedAt)
		case "artist", "alphabeticalByArtist":
			if albums[i].Artist != albums[j].Artist {
				return strings.ToLower(albums[i].Artist) < strings.ToLower(albums[j].Artist)
			}
			return strings.ToLower(albums[i].Name) < strings.ToLower(albums[j].Name)
		case "year", "byYear":
			if albums[i].Year != albums[j].Year {
				return albums[i].Year > albums[j].Year
			}
			return strings.ToLower(albums[i].Name) < strings.ToLower(albums[j].Name)
		default:
			return strings.ToLower(albums[i].Name) < strings.ToLower(albums[j].Name)
		}
	})
	return albums
}

func (s *SQLiteStore) GetAlbum(id string) (model.Album, []model.Track, error) {
	tracks := s.ListTracks(model.TrackQuery{AlbumID: id, Sort: "album"})
	if len(tracks) == 0 {
		return model.Album{}, nil, ErrNotFound
	}
	first := tracks[0]
	al := model.Album{
		ID:         first.AlbumID,
		Name:       first.Album,
		Artist:     first.Artist,
		ArtistID:   first.ArtistID,
		Year:       first.Year,
		Genre:      first.Genre,
		TrackCount: len(tracks),
		CreatedAt:  first.ModifiedAt,
	}
	artistSet := make(map[string]bool)
	albumArtistSet := make(map[string]string)
	for _, tr := range tracks {
		if key := strings.ToLower(strings.TrimSpace(tr.Artist)); key != "" {
			artistSet[key] = true
		}
		if aa := strings.TrimSpace(tr.AlbumArtist); aa != "" {
			albumArtistSet[strings.ToLower(aa)] = aa
		}
		al.Duration += tr.Duration
		if al.Year == 0 && tr.Year > 0 {
			al.Year = tr.Year
		}
		if tr.ModifiedAt.After(al.CreatedAt) {
			al.CreatedAt = tr.ModifiedAt
		}
		if !al.HasCover && tr.HasCover {
			al.HasCover = true
			al.CoverID = tr.ID
		}
	}
	if len(albumArtistSet) == 1 {
		for k, name := range albumArtistSet {
			al.Artist = name
			al.ArtistID = stableStoreID("ar", k)
		}
	} else if len(artistSet) > 1 {
		al.Artist = "Various Artists"
		al.ArtistID = ""
	}
	if al.CoverID == "" {
		al.CoverID = first.ID
	}
	return al, tracks, nil
}

func (s *SQLiteStore) ListArtists(query string) []model.Artist {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.reader().Query(`
SELECT ta.artist_id, ta.name, t.id, t.album_id, t.album, t.has_cover
FROM track_artists ta
JOIN tracks t ON t.id = ta.track_id`)
	if err != nil {
		return []model.Artist{}
	}
	defer rows.Close()

	tokens := TokenizeQuery(query)
	artistMap := make(map[string]*model.Artist)
	albumSeen := make(map[string]map[string]bool)
	for rows.Next() {
		var arID, arName, trID, alID, alName string
		var hasCoverInt int
		if rows.Scan(&arID, &arName, &trID, &alID, &alName, &hasCoverInt) != nil {
			continue
		}
		if len(tokens) > 0 && !MatchesAllTokens(tokens, arName) {
			continue
		}
		ar, ok := artistMap[arID]
		if !ok {
			ar = &model.Artist{ID: arID, Name: arName, CoverID: trID}
			artistMap[arID] = ar
			albumSeen[arID] = make(map[string]bool)
		}
		ar.TrackCount++
		if alID != "" && alName != "" && !albumSeen[arID][alID] {
			albumSeen[arID][alID] = true
			ar.AlbumCount++
		}
		if !ar.HasCover && hasCoverInt != 0 {
			ar.HasCover = true
			ar.CoverID = trID
		}
	}
	out := make([]model.Artist, 0, len(artistMap))
	for _, ar := range artistMap {
		out = append(out, *ar)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

func (s *SQLiteStore) GetArtist(id string) (model.Artist, []model.Album, []model.Track, error) {
	tracks := s.ListTracks(model.TrackQuery{ArtistID: id})
	if len(tracks) == 0 {
		return model.Artist{}, nil, nil, ErrNotFound
	}
	albums := s.ListAlbums("", id, "name")
	artistName := ""
	s.mu.RLock()
	_ = s.reader().QueryRow(`SELECT name FROM track_artists WHERE artist_id = ? LIMIT 1`, id).Scan(&artistName)
	s.mu.RUnlock()
	if artistName == "" {
		artistName = tracks[0].Artist
	}
	ar := model.Artist{
		ID:         id,
		Name:       artistName,
		AlbumCount: len(albums),
		TrackCount: len(tracks),
		CoverID:    tracks[0].ID,
	}
	for _, tr := range tracks {
		if tr.HasCover {
			ar.HasCover = true
			ar.CoverID = tr.ID
			break
		}
	}
	return ar, albums, tracks, nil
}

func (s *SQLiteStore) Counts() (tracks, albums, artists, sources int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_ = s.reader().QueryRow(`SELECT COUNT(*), COUNT(DISTINCT CASE WHEN album_id != '' AND album != '' THEN album_id END) FROM tracks`).Scan(&tracks, &albums)
	_ = s.reader().QueryRow(`SELECT COUNT(DISTINCT artist_id) FROM track_artists`).Scan(&artists)
	if artists == 0 && tracks > 0 {
		_ = s.reader().QueryRow(`SELECT COUNT(DISTINCT artist_id) FROM tracks`).Scan(&artists)
	}
	_ = s.reader().QueryRow(`SELECT COUNT(*) FROM sources`).Scan(&sources)
	return
}

// --- Playlists ---

func (s *SQLiteStore) ListPlaylists() []model.Playlist {
	s.mu.RLock()
	defer s.mu.RUnlock()
	qdb := s.reader()
	rows, err := qdb.Query(`SELECT id, name, description, owner, created_at, updated_at FROM playlists ORDER BY updated_at DESC`)
	if err != nil {
		return []model.Playlist{}
	}
	defer rows.Close()
	var playlists []model.Playlist
	for rows.Next() {
		var pl model.Playlist
		var createdAt, updatedAt string
		if err := rows.Scan(&pl.ID, &pl.Name, &pl.Description, &pl.Owner, &createdAt, &updatedAt); err != nil {
			continue
		}
		pl.CreatedAt = parseTime(createdAt)
		pl.UpdatedAt = parseTime(updatedAt)
		playlists = append(playlists, pl)
	}
	_ = rows.Close()

	out := make([]model.Playlist, 0, len(playlists))
	for _, pl := range playlists {
		tracks := s.playlistTracksWith(qdb, pl.ID)
		ids := make([]string, 0, len(tracks))
		pl.CoverID = ""
		for _, tr := range tracks {
			ids = append(ids, tr.ID)
			if pl.CoverID == "" && !tr.Unavailable {
				pl.CoverID = tr.ID
			}
		}
		pl.TrackIDs = ids
		pl.TrackCount = len(tracks)
		out = append(out, pl)
	}
	return out
}

func (s *SQLiteStore) playlistTracksLocked(playlistID string) []model.Track {
	return s.playlistTracksWith(s.db, playlistID)
}

func (s *SQLiteStore) playlistTracksWith(qdb *sql.DB, playlistID string) []model.Track {
	rows, err := qdb.Query(`SELECT track_id, canonical_key, title, artist, album, duration, cover_url FROM playlist_tracks WHERE playlist_id = ? ORDER BY position ASC`, playlistID)
	if err != nil {
		return []model.Track{}
	}
	var snaps []model.TrackSnapshot
	for rows.Next() {
		var snap model.TrackSnapshot
		if rows.Scan(&snap.TrackID, &snap.CanonicalKey, &snap.Title, &snap.Artist, &snap.Album, &snap.Duration, &snap.CoverURL) == nil {
			snaps = append(snaps, snap)
		}
	}
	_ = rows.Close()

	out := make([]model.Track, 0, len(snaps))
	for _, snap := range snaps {
		if tr, ok := s.resolveSnapshotWith(qdb, snap); ok {
			out = append(out, tr)
		}
	}
	return out
}

func (s *SQLiteStore) playlistTrackIDsLocked(playlistID string) []string {
	tracks := s.playlistTracksLocked(playlistID)
	out := make([]string, 0, len(tracks))
	for _, tr := range tracks {
		out = append(out, tr.ID)
	}
	return out
}

func (s *SQLiteStore) GetPlaylist(id string) (model.Playlist, []model.Track, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	qdb := s.reader()
	var pl model.Playlist
	var createdAt, updatedAt string
	err := qdb.QueryRow(`SELECT id, name, description, owner, created_at, updated_at FROM playlists WHERE id = ?`, id).
		Scan(&pl.ID, &pl.Name, &pl.Description, &pl.Owner, &createdAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Playlist{}, nil, ErrNotFound
	}
	if err != nil {
		return model.Playlist{}, nil, err
	}
	pl.CreatedAt = parseTime(createdAt)
	pl.UpdatedAt = parseTime(updatedAt)

	tracks := s.playlistTracksWith(qdb, id)
	ids := make([]string, 0, len(tracks))
	pl.CoverID = ""
	for _, tr := range tracks {
		ids = append(ids, tr.ID)
		if pl.CoverID == "" && !tr.Unavailable {
			pl.CoverID = tr.ID
		}
	}
	pl.TrackIDs = ids
	pl.TrackCount = len(tracks)
	return pl, tracks, nil
}

func (s *SQLiteStore) CreatePlaylist(name, description string) (model.Playlist, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	pl := model.Playlist{
		ID:          "pl-" + randID(6),
		Name:        strings.TrimSpace(name),
		Description: strings.TrimSpace(description),
		TrackIDs:    []string{},
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	_, err := s.db.Exec(`INSERT INTO playlists (id, name, description, owner, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		pl.ID, pl.Name, pl.Description, pl.Owner, formatTime(pl.CreatedAt), formatTime(pl.UpdatedAt))
	if err != nil {
		return model.Playlist{}, err
	}
	return pl, nil
}

func (s *SQLiteStore) UpdatePlaylist(id, name, description string) (model.Playlist, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	var curName string
	err := s.db.QueryRow(`SELECT name FROM playlists WHERE id = ?`, id).Scan(&curName)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Playlist{}, ErrNotFound
	}
	if err != nil {
		return model.Playlist{}, err
	}
	if strings.TrimSpace(name) != "" {
		curName = strings.TrimSpace(name)
	}
	_, err = s.db.Exec(`UPDATE playlists SET name = ?, description = ?, updated_at = ? WHERE id = ?`,
		curName, strings.TrimSpace(description), formatTime(now), id)
	if err != nil {
		return model.Playlist{}, err
	}
	tracks := s.playlistTracksLocked(id)
	ids := make([]string, 0, len(tracks))
	coverID := ""
	for _, tr := range tracks {
		ids = append(ids, tr.ID)
		if coverID == "" && !tr.Unavailable {
			coverID = tr.ID
		}
	}
	pl := model.Playlist{
		ID:          id,
		Name:        curName,
		Description: strings.TrimSpace(description),
		TrackIDs:    ids,
		TrackCount:  len(ids),
		CoverID:     coverID,
		UpdatedAt:   now,
	}
	return pl, nil
}

func (s *SQLiteStore) DeletePlaylist(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM playlists WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) AddTrackToPlaylist(playlistID, trackID string) (model.Playlist, error) {
	tr, err := s.GetTrack(trackID)
	if err != nil {
		return model.Playlist{}, ErrNotFound
	}
	return s.AddTrackSnapshotToPlaylist(playlistID, SnapshotFromTrack(tr))
}

func (s *SQLiteStore) AddTrackSnapshotToPlaylist(playlistID string, snap model.TrackSnapshot) (model.Playlist, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM playlists WHERE id = ?`, playlistID).Scan(&exists); err != nil || exists == 0 {
		return model.Playlist{}, ErrNotFound
	}
	if snap.TrackID != "" {
		row := s.db.QueryRow("SELECT "+trackSelectCols+" FROM tracks t WHERE t.id = ?", snap.TrackID)
		if tr, err := scanTrackRow(row); err == nil {
			snap = SnapshotFromTrack(tr)
		} else {
			snap = NormalizeSnapshot(snap)
		}
	} else {
		snap = NormalizeSnapshot(snap)
	}
	if snap.TrackID == "" {
		return model.Playlist{}, ErrNotFound
	}
	if snap.CanonicalKey != "" {
		var dup int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM playlist_tracks WHERE playlist_id = ? AND canonical_key = ?`, playlistID, snap.CanonicalKey).Scan(&dup)
		if dup == 0 {
			var maxPos sql.NullInt64
			_ = s.db.QueryRow(`SELECT MAX(position) FROM playlist_tracks WHERE playlist_id = ?`, playlistID).Scan(&maxPos)
			nextPos := int(maxPos.Int64) + 1
			if _, err := s.db.Exec(`INSERT OR IGNORE INTO playlist_tracks (playlist_id, track_id, position, canonical_key, title, artist, album, duration, cover_url) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				playlistID, snap.TrackID, nextPos, snap.CanonicalKey, snap.Title, snap.Artist, snap.Album, snap.Duration, snap.CoverURL); err != nil {
				return model.Playlist{}, err
			}
		}
	} else {
		var maxPos sql.NullInt64
		_ = s.db.QueryRow(`SELECT MAX(position) FROM playlist_tracks WHERE playlist_id = ?`, playlistID).Scan(&maxPos)
		nextPos := int(maxPos.Int64) + 1
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO playlist_tracks (playlist_id, track_id, position, canonical_key, title, artist, album, duration, cover_url) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			playlistID, snap.TrackID, nextPos, snap.CanonicalKey, snap.Title, snap.Artist, snap.Album, snap.Duration, snap.CoverURL); err != nil {
			return model.Playlist{}, err
		}
	}
	now := time.Now()
	_, _ = s.db.Exec(`UPDATE playlists SET updated_at = ? WHERE id = ?`, formatTime(now), playlistID)

	var pl model.Playlist
	var createdAt, updatedAt string
	_ = s.db.QueryRow(`SELECT id, name, description, owner, created_at, updated_at FROM playlists WHERE id = ?`, playlistID).
		Scan(&pl.ID, &pl.Name, &pl.Description, &pl.Owner, &createdAt, &updatedAt)
	pl.CreatedAt = parseTime(createdAt)
	pl.UpdatedAt = parseTime(updatedAt)
	tracks := s.playlistTracksLocked(playlistID)
	ids := make([]string, 0, len(tracks))
	pl.CoverID = ""
	for _, tr := range tracks {
		ids = append(ids, tr.ID)
		if pl.CoverID == "" && !tr.Unavailable {
			pl.CoverID = tr.ID
		}
	}
	pl.TrackIDs = ids
	pl.TrackCount = len(ids)
	return pl, nil
}

func (s *SQLiteStore) RemoveTrackFromPlaylist(playlistID, trackID string) (model.Playlist, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM playlists WHERE id = ?`, playlistID).Scan(&exists); err != nil || exists == 0 {
		return model.Playlist{}, ErrNotFound
	}
	var key string
	_ = s.db.QueryRow(`SELECT canonical_key FROM tracks WHERE id = ?`, trackID).Scan(&key)
	if key != "" {
		_, _ = s.db.Exec(`DELETE FROM playlist_tracks WHERE playlist_id = ? AND (track_id = ? OR canonical_key = ?)`, playlistID, trackID, key)
	} else {
		_, _ = s.db.Exec(`DELETE FROM playlist_tracks WHERE playlist_id = ? AND track_id = ?`, playlistID, trackID)
	}
	now := time.Now()
	_, _ = s.db.Exec(`UPDATE playlists SET updated_at = ? WHERE id = ?`, formatTime(now), playlistID)

	var pl model.Playlist
	var createdAt, updatedAt string
	_ = s.db.QueryRow(`SELECT id, name, description, owner, created_at, updated_at FROM playlists WHERE id = ?`, playlistID).
		Scan(&pl.ID, &pl.Name, &pl.Description, &pl.Owner, &createdAt, &updatedAt)
	pl.CreatedAt = parseTime(createdAt)
	pl.UpdatedAt = parseTime(updatedAt)
	tracks := s.playlistTracksLocked(playlistID)
	ids := make([]string, 0, len(tracks))
	pl.CoverID = ""
	for _, tr := range tracks {
		ids = append(ids, tr.ID)
		if pl.CoverID == "" && !tr.Unavailable {
			pl.CoverID = tr.ID
		}
	}
	pl.TrackIDs = ids
	pl.TrackCount = len(ids)
	return pl, nil
}

func (s *SQLiteStore) ReorderPlaylistTracks(playlistID string, trackIDs []string) (model.Playlist, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM playlists WHERE id = ?`, playlistID).Scan(&exists); err != nil || exists == 0 {
		return model.Playlist{}, ErrNotFound
	}

	rows, err := s.db.Query(`SELECT track_id, canonical_key, title, artist, album, duration, cover_url FROM playlist_tracks WHERE playlist_id = ? ORDER BY position ASC`, playlistID)
	if err != nil {
		return model.Playlist{}, err
	}
	var existing []model.TrackSnapshot
	for rows.Next() {
		var snap model.TrackSnapshot
		if rows.Scan(&snap.TrackID, &snap.CanonicalKey, &snap.Title, &snap.Artist, &snap.Album, &snap.Duration, &snap.CoverURL) == nil {
			existing = append(existing, snap)
		}
	}
	_ = rows.Close()

	resolvedToStored := make(map[string]string, len(existing))
	for _, snap := range existing {
		resolvedToStored[snap.TrackID] = snap.TrackID
		if tr, ok := s.resolveSnapshotLocked(snap); ok {
			resolvedToStored[tr.ID] = snap.TrackID
		}
	}

	orderedStored := make([]string, 0, len(existing))
	used := make(map[string]bool, len(existing))
	for _, reqID := range trackIDs {
		if storedID, ok := resolvedToStored[reqID]; ok && !used[storedID] {
			orderedStored = append(orderedStored, storedID)
			used[storedID] = true
		}
	}
	for _, snap := range existing {
		if !used[snap.TrackID] {
			orderedStored = append(orderedStored, snap.TrackID)
			used[snap.TrackID] = true
		}
	}

	tx, err := s.db.Begin()
	if err != nil {
		return model.Playlist{}, err
	}
	defer func() { _ = tx.Rollback() }()

	for idx, storedID := range orderedStored {
		if _, err := tx.Exec(`UPDATE playlist_tracks SET position = ? WHERE playlist_id = ? AND track_id = ?`, idx+1, playlistID, storedID); err != nil {
			return model.Playlist{}, err
		}
	}
	now := time.Now()
	if _, err := tx.Exec(`UPDATE playlists SET updated_at = ? WHERE id = ?`, formatTime(now), playlistID); err != nil {
		return model.Playlist{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.Playlist{}, err
	}

	var pl model.Playlist
	var createdAt, updatedAt string
	_ = s.db.QueryRow(`SELECT id, name, description, owner, created_at, updated_at FROM playlists WHERE id = ?`, playlistID).
		Scan(&pl.ID, &pl.Name, &pl.Description, &pl.Owner, &createdAt, &updatedAt)
	pl.CreatedAt = parseTime(createdAt)
	pl.UpdatedAt = parseTime(updatedAt)
	tracks := s.playlistTracksLocked(playlistID)
	ids := make([]string, 0, len(tracks))
	pl.CoverID = ""
	for _, tr := range tracks {
		ids = append(ids, tr.ID)
		if pl.CoverID == "" && !tr.Unavailable {
			pl.CoverID = tr.ID
		}
	}
	pl.TrackIDs = ids
	pl.TrackCount = len(ids)
	return pl, nil
}

func (s *SQLiteStore) loadPlaylistLocked(playlistID string) (model.Playlist, error) {
	var pl model.Playlist
	var createdAt, updatedAt string
	err := s.db.QueryRow(`SELECT id, name, description, owner, created_at, updated_at FROM playlists WHERE id = ?`, playlistID).
		Scan(&pl.ID, &pl.Name, &pl.Description, &pl.Owner, &createdAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Playlist{}, ErrNotFound
	}
	if err != nil {
		return model.Playlist{}, err
	}
	pl.CreatedAt = parseTime(createdAt)
	pl.UpdatedAt = parseTime(updatedAt)
	tracks := s.playlistTracksLocked(playlistID)
	ids := make([]string, 0, len(tracks))
	pl.CoverID = ""
	for _, tr := range tracks {
		ids = append(ids, tr.ID)
		if pl.CoverID == "" && !tr.Unavailable {
			pl.CoverID = tr.ID
		}
	}
	pl.TrackIDs = ids
	pl.TrackCount = len(ids)
	return pl, nil
}

func (s *SQLiteStore) RebindTrackReferences(oldTrackID, oldCanonicalKey string, newTrack model.Track) error {
	oldTrackID = strings.TrimSpace(oldTrackID)
	oldCanonicalKey = strings.TrimSpace(oldCanonicalKey)
	snap := SnapshotFromTrack(newTrack)
	if snap.TrackID == "" || (oldTrackID == "" && oldCanonicalKey == "") {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	type plRow struct {
		playlistID string
		trackID    string
	}
	var plRows []plRow
	var rows *sql.Rows
	if oldTrackID != "" && oldCanonicalKey != "" {
		rows, err = tx.Query(`SELECT playlist_id, track_id FROM playlist_tracks WHERE track_id = ? OR (canonical_key = ? AND track_id NOT IN (SELECT id FROM tracks))`, oldTrackID, oldCanonicalKey)
	} else if oldTrackID != "" {
		rows, err = tx.Query(`SELECT playlist_id, track_id FROM playlist_tracks WHERE track_id = ?`, oldTrackID)
	} else {
		rows, err = tx.Query(`SELECT playlist_id, track_id FROM playlist_tracks WHERE canonical_key = ? AND track_id NOT IN (SELECT id FROM tracks)`, oldCanonicalKey)
	}
	if err != nil {
		return err
	}
	for rows.Next() {
		var r plRow
		if rows.Scan(&r.playlistID, &r.trackID) == nil {
			plRows = append(plRows, r)
		}
	}
	_ = rows.Close()

	touchedPlaylists := make(map[string]bool)
	for _, r := range plRows {
		touchedPlaylists[r.playlistID] = true
		if r.trackID == snap.TrackID {
			if _, err := tx.Exec(`UPDATE playlist_tracks SET canonical_key = ?, title = ?, artist = ?, album = ?, duration = ? WHERE playlist_id = ? AND track_id = ?`,
				snap.CanonicalKey, snap.Title, snap.Artist, snap.Album, snap.Duration, r.playlistID, r.trackID); err != nil {
				return err
			}
			continue
		}
		var dup int
		_ = tx.QueryRow(`SELECT COUNT(*) FROM playlist_tracks WHERE playlist_id = ? AND track_id = ?`, r.playlistID, snap.TrackID).Scan(&dup)
		if dup > 0 {
			if _, err := tx.Exec(`DELETE FROM playlist_tracks WHERE playlist_id = ? AND track_id = ?`, r.playlistID, r.trackID); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE playlist_tracks SET canonical_key = ?, title = ?, artist = ?, album = ?, duration = ? WHERE playlist_id = ? AND track_id = ?`,
				snap.CanonicalKey, snap.Title, snap.Artist, snap.Album, snap.Duration, r.playlistID, snap.TrackID); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec(`UPDATE playlist_tracks SET track_id = ?, canonical_key = ?, title = ?, artist = ?, album = ?, duration = ? WHERE playlist_id = ? AND track_id = ?`,
				snap.TrackID, snap.CanonicalKey, snap.Title, snap.Artist, snap.Album, snap.Duration, r.playlistID, r.trackID); err != nil {
				return err
			}
		}
	}

	nowStr := formatTime(time.Now())
	for pid := range touchedPlaylists {
		if _, err := tx.Exec(`UPDATE playlists SET updated_at = ? WHERE id = ?`, nowStr, pid); err != nil {
			return err
		}
	}

	if oldTrackID != "" {
		type starRow struct {
			username string
			trackID  string
		}
		var starRows []starRow
		sRows, sErr := tx.Query(`SELECT username, track_id FROM starred WHERE track_id = ?`, oldTrackID)
		if sErr != nil {
			return sErr
		}
		for sRows.Next() {
			var sr starRow
			if sRows.Scan(&sr.username, &sr.trackID) == nil {
				starRows = append(starRows, sr)
			}
		}
		_ = sRows.Close()

		for _, sr := range starRows {
			if sr.trackID == snap.TrackID {
				if _, err := tx.Exec(`UPDATE starred SET canonical_key = ?, title = ?, artist = ?, album = ?, duration = ? WHERE username = ? AND track_id = ?`,
					snap.CanonicalKey, snap.Title, snap.Artist, snap.Album, snap.Duration, sr.username, sr.trackID); err != nil {
					return err
				}
				continue
			}
			var dup int
			_ = tx.QueryRow(`SELECT COUNT(*) FROM starred WHERE username = ? AND track_id = ?`, sr.username, snap.TrackID).Scan(&dup)
			if dup > 0 {
				if _, err := tx.Exec(`DELETE FROM starred WHERE username = ? AND track_id = ?`, sr.username, sr.trackID); err != nil {
					return err
				}
				if _, err := tx.Exec(`UPDATE starred SET canonical_key = ?, title = ?, artist = ?, album = ?, duration = ? WHERE username = ? AND track_id = ?`,
					snap.CanonicalKey, snap.Title, snap.Artist, snap.Album, snap.Duration, sr.username, snap.TrackID); err != nil {
					return err
				}
			} else {
				if _, err := tx.Exec(`UPDATE starred SET track_id = ?, canonical_key = ?, title = ?, artist = ?, album = ?, duration = ? WHERE username = ? AND track_id = ?`,
					snap.TrackID, snap.CanonicalKey, snap.Title, snap.Artist, snap.Album, snap.Duration, sr.username, sr.trackID); err != nil {
					return err
				}
			}
		}
	}

	// Rebind play_history rows so listening history never orphans on replace/dedup.
	if oldTrackID != "" {
		if _, err := tx.Exec(`UPDATE play_history SET track_id = ?, canonical_key = ?, title = ?, artist = ?, album = ?, duration = ? WHERE track_id = ?`,
			snap.TrackID, snap.CanonicalKey, snap.Title, snap.Artist, snap.Album, snap.Duration, oldTrackID); err != nil {
			return err
		}
	}
	if oldCanonicalKey != "" {
		if _, err := tx.Exec(`UPDATE play_history SET track_id = ?, canonical_key = ?, title = ?, artist = ?, album = ?, duration = ? WHERE canonical_key = ? AND track_id NOT IN (SELECT id FROM tracks)`,
			snap.TrackID, snap.CanonicalKey, snap.Title, snap.Artist, snap.Album, snap.Duration, oldCanonicalKey); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// RebindMissingPlaylistTracks scans missing playlist slots (where track_id is not
// in tracks) and binds any slot matching an existing track via canonical_key,
// bilingual artist aliases, multi-artist subset, or title+album+duration.
// When playlistID is empty, all playlists are checked.
func (s *SQLiteStore) RebindMissingPlaylistTracks(playlistID string) (int, error) {
	return s.RebindMissingPlaylistTracksForIDs(playlistID, nil)
}

// RebindMissingPlaylistTracksForIDs behaves like RebindMissingPlaylistTracks, optionally
// restricting rebinding to missing track IDs present in trackIDs (when non-empty).
func (s *SQLiteStore) RebindMissingPlaylistTracksForIDs(playlistID string, trackIDs map[string]bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rebindMissingPlaylistTracksLocked(strings.TrimSpace(playlistID), trackIDs)
}

func (s *SQLiteStore) rebindMissingPlaylistTracksLocked(playlistID string, trackIDs map[string]bool) (int, error) {
	var rows *sql.Rows
	var err error
	if playlistID != "" {
		rows, err = s.db.Query(`SELECT playlist_id, track_id, canonical_key, title, artist, album, duration FROM playlist_tracks WHERE playlist_id = ? AND track_id NOT IN (SELECT id FROM tracks)`, playlistID)
	} else {
		rows, err = s.db.Query(`SELECT playlist_id, track_id, canonical_key, title, artist, album, duration FROM playlist_tracks WHERE track_id NOT IN (SELECT id FROM tracks)`)
	}
	if err != nil {
		return 0, err
	}
	type missRow struct {
		playlistID string
		trackID    string
		canonKey   string
		title      string
		artist     string
		album      string
		duration   int
	}
	var missing []missRow
	for rows.Next() {
		var m missRow
		if rows.Scan(&m.playlistID, &m.trackID, &m.canonKey, &m.title, &m.artist, &m.album, &m.duration) == nil {
			if len(trackIDs) > 0 && !trackIDs[m.trackID] {
				continue
			}
			missing = append(missing, m)
		}
	}
	_ = rows.Close()
	if len(missing) == 0 {
		return 0, nil
	}

	// Build active tracks & alias index
	tRows, err := s.db.Query("SELECT " + trackSelectCols + " FROM tracks t")
	if err != nil {
		return 0, err
	}
	var allTracks []model.Track
	for tRows.Next() {
		if tr, scanErr := scanTrack(tRows); scanErr == nil {
			allTracks = append(allTracks, tr)
		}
	}
	_ = tRows.Close()
	if len(allTracks) == 0 {
		return 0, nil
	}

	dbAliases := make(map[string]string)
	if aRows, aErr := s.db.Query(`SELECT alias_key, canonical_artist FROM artist_aliases`); aErr == nil {
		for aRows.Next() {
			var k, v string
			if aRows.Scan(&k, &v) == nil && strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				dbAliases[k] = v
			}
		}
		_ = aRows.Close()
	}
	idx := newRebindTrackIndex(allTracks, dbAliases)

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	rebound := 0
	touched := make(map[string]bool)
	for _, m := range missing {
		best, ok := idx.matchMissing(m.title, m.artist, m.album, m.canonKey, m.duration)
		if !ok {
			continue
		}
		snap := SnapshotFromTrack(best)
		var dup int
		_ = tx.QueryRow(`SELECT COUNT(*) FROM playlist_tracks WHERE playlist_id = ? AND track_id = ?`, m.playlistID, snap.TrackID).Scan(&dup)
		if dup > 0 {
			if _, err := tx.Exec(`DELETE FROM playlist_tracks WHERE playlist_id = ? AND track_id = ?`, m.playlistID, m.trackID); err != nil {
				return 0, err
			}
		} else {
			if _, err := tx.Exec(`UPDATE playlist_tracks SET track_id = ?, canonical_key = ?, title = ?, artist = ?, album = ?, duration = ? WHERE playlist_id = ? AND track_id = ?`,
				snap.TrackID, snap.CanonicalKey, snap.Title, snap.Artist, snap.Album, snap.Duration, m.playlistID, m.trackID); err != nil {
				return 0, err
			}
		}
		rebound++
		touched[m.playlistID] = true
	}
	if rebound > 0 {
		nowStr := formatTime(time.Now())
		for pid := range touched {
			_, _ = tx.Exec(`UPDATE playlists SET updated_at = ? WHERE id = ?`, nowStr, pid)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return rebound, nil
}

func (s *SQLiteStore) UpdatePlaylistTrackSnapshot(playlistID, trackID, title, artist, album string) (model.Playlist, model.Track, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var snap model.TrackSnapshot
	err := s.db.QueryRow(`SELECT track_id, canonical_key, title, artist, album, duration, cover_url FROM playlist_tracks WHERE playlist_id = ? AND track_id = ?`, playlistID, trackID).
		Scan(&snap.TrackID, &snap.CanonicalKey, &snap.Title, &snap.Artist, &snap.Album, &snap.Duration, &snap.CoverURL)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Playlist{}, model.Track{}, ErrNotFound
	}
	if err != nil {
		return model.Playlist{}, model.Track{}, err
	}
	if t := strings.TrimSpace(title); t != "" {
		snap.Title = t
	}
	snap.Artist = strings.TrimSpace(artist)
	snap.Album = strings.TrimSpace(album)
	snap.CanonicalKey = CanonicalTrackKey(snap.Artist, snap.Title)

	if _, err := s.db.Exec(`UPDATE playlist_tracks SET title = ?, artist = ?, album = ?, canonical_key = ? WHERE playlist_id = ? AND track_id = ?`,
		snap.Title, snap.Artist, snap.Album, snap.CanonicalKey, playlistID, trackID); err != nil {
		return model.Playlist{}, model.Track{}, err
	}
	_, _ = s.db.Exec(`UPDATE playlists SET updated_at = ? WHERE id = ?`, formatTime(time.Now()), playlistID)

	resolved, _ := s.resolveSnapshotLocked(snap)
	pl, err := s.loadPlaylistLocked(playlistID)
	if err != nil {
		return model.Playlist{}, model.Track{}, err
	}
	return pl, resolved, nil
}

func (s *SQLiteStore) LinkPlaylistTrackToExisting(playlistID, oldTrackID, targetTrackID string) (model.Playlist, error) {
	targetTrack, err := s.GetTrack(targetTrackID)
	if err != nil {
		return model.Playlist{}, ErrNotFound
	}
	snap := SnapshotFromTrack(targetTrack)

	s.mu.Lock()
	defer s.mu.Unlock()

	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM playlist_tracks WHERE playlist_id = ? AND track_id = ?`, playlistID, oldTrackID).Scan(&exists); err != nil || exists == 0 {
		return model.Playlist{}, ErrNotFound
	}

	tx, err := s.db.Begin()
	if err != nil {
		return model.Playlist{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if oldTrackID == snap.TrackID {
		if _, err := tx.Exec(`UPDATE playlist_tracks SET canonical_key = ?, title = ?, artist = ?, album = ?, duration = ?, cover_url = ? WHERE playlist_id = ? AND track_id = ?`,
			snap.CanonicalKey, snap.Title, snap.Artist, snap.Album, snap.Duration, snap.CoverURL, playlistID, oldTrackID); err != nil {
			return model.Playlist{}, err
		}
	} else {
		var dup int
		_ = tx.QueryRow(`SELECT COUNT(*) FROM playlist_tracks WHERE playlist_id = ? AND track_id = ?`, playlistID, snap.TrackID).Scan(&dup)
		if dup > 0 {
			if _, err := tx.Exec(`DELETE FROM playlist_tracks WHERE playlist_id = ? AND track_id = ?`, playlistID, oldTrackID); err != nil {
				return model.Playlist{}, err
			}
			if _, err := tx.Exec(`UPDATE playlist_tracks SET canonical_key = ?, title = ?, artist = ?, album = ?, duration = ?, cover_url = ? WHERE playlist_id = ? AND track_id = ?`,
				snap.CanonicalKey, snap.Title, snap.Artist, snap.Album, snap.Duration, snap.CoverURL, playlistID, snap.TrackID); err != nil {
				return model.Playlist{}, err
			}
		} else {
			if _, err := tx.Exec(`UPDATE playlist_tracks SET track_id = ?, canonical_key = ?, title = ?, artist = ?, album = ?, duration = ?, cover_url = ? WHERE playlist_id = ? AND track_id = ?`,
				snap.TrackID, snap.CanonicalKey, snap.Title, snap.Artist, snap.Album, snap.Duration, snap.CoverURL, playlistID, oldTrackID); err != nil {
				return model.Playlist{}, err
			}
		}
	}
	if _, err := tx.Exec(`UPDATE playlists SET updated_at = ? WHERE id = ?`, formatTime(time.Now()), playlistID); err != nil {
		return model.Playlist{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.Playlist{}, err
	}
	return s.loadPlaylistLocked(playlistID)
}

// --- Starring ---

func (s *SQLiteStore) StarTrack(username, trackID string) error {
	tr, err := s.GetTrack(trackID)
	if err != nil {
		return ErrNotFound
	}
	return s.StarTrackSnapshot(username, SnapshotFromTrack(tr))
}

func (s *SQLiteStore) StarTrackSnapshot(username string, snap model.TrackSnapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if snap.TrackID != "" {
		row := s.db.QueryRow("SELECT "+trackSelectCols+" FROM tracks t WHERE t.id = ?", snap.TrackID)
		if tr, err := scanTrackRow(row); err == nil {
			snap = SnapshotFromTrack(tr)
		} else {
			snap = NormalizeSnapshot(snap)
		}
	} else {
		snap = NormalizeSnapshot(snap)
	}
	if snap.TrackID == "" {
		return ErrNotFound
	}
	u := normalizeUser(username)
	if snap.CanonicalKey != "" {
		_, _ = s.db.Exec(`DELETE FROM starred WHERE username = ? AND canonical_key = ? AND track_id <> ?`, u, snap.CanonicalKey, snap.TrackID)
	}
	_, err := s.db.Exec(`INSERT OR REPLACE INTO starred (username, track_id, starred_at, canonical_key, title, artist, album, duration, cover_url) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u, snap.TrackID, formatTime(time.Now()), snap.CanonicalKey, snap.Title, snap.Artist, snap.Album, snap.Duration, snap.CoverURL)
	return err
}

func (s *SQLiteStore) UnstarTrack(username, trackID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := normalizeUser(username)
	var key string
	_ = s.db.QueryRow(`SELECT canonical_key FROM tracks WHERE id = ?`, trackID).Scan(&key)
	if key != "" {
		_, err := s.db.Exec(`DELETE FROM starred WHERE username = ? AND (track_id = ? OR canonical_key = ?)`, u, trackID, key)
		return err
	}
	_, err := s.db.Exec(`DELETE FROM starred WHERE username = ? AND track_id = ?`, u, trackID)
	return err
}

func (s *SQLiteStore) IsTrackStarred(username, trackID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	qdb := s.reader()
	u := normalizeUser(username)
	var count int
	_ = qdb.QueryRow(`SELECT COUNT(*) FROM starred WHERE username = ? AND track_id = ?`, u, trackID).Scan(&count)
	if count > 0 {
		return true
	}
	var key string
	_ = qdb.QueryRow(`SELECT canonical_key FROM tracks WHERE id = ?`, trackID).Scan(&key)
	if key != "" {
		_ = qdb.QueryRow(`SELECT COUNT(*) FROM starred WHERE username = ? AND canonical_key = ?`, u, key).Scan(&count)
		return count > 0
	}
	return false
}

func (s *SQLiteStore) ListStarredTracks(username string) []model.Track {
	s.mu.RLock()
	defer s.mu.RUnlock()
	qdb := s.reader()
	rows, err := qdb.Query(`SELECT track_id, starred_at, canonical_key, title, artist, album, duration, cover_url FROM starred WHERE username = ? ORDER BY starred_at DESC`, normalizeUser(username))
	if err != nil {
		return []model.Track{}
	}
	type rowItem struct {
		snap      model.TrackSnapshot
		starredAt string
	}
	var items []rowItem
	for rows.Next() {
		var it rowItem
		if rows.Scan(&it.snap.TrackID, &it.starredAt, &it.snap.CanonicalKey, &it.snap.Title, &it.snap.Artist, &it.snap.Album, &it.snap.Duration, &it.snap.CoverURL) == nil {
			items = append(items, it)
		}
	}
	_ = rows.Close()

	var out []model.Track
	seen := make(map[string]bool)
	for _, it := range items {
		if tr, ok := s.resolveSnapshotWith(qdb, it.snap); ok {
			if seen[tr.ID] {
				continue
			}
			seen[tr.ID] = true
			ts := parseTime(it.starredAt)
			tr.Starred = true
			tr.StarredAt = &ts
			out = append(out, tr)
		}
	}
	return out
}

// --- Play History ---

func (s *SQLiteStore) RecordPlay(username, trackID string, playedAt time.Time) error {
	tr, err := s.GetTrack(trackID)
	if err != nil {
		return ErrNotFound
	}
	return s.RecordPlaySnapshot(username, SnapshotFromTrack(tr), playedAt)
}

func (s *SQLiteStore) RecordPlaySnapshot(username string, snap model.TrackSnapshot, playedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if snap.TrackID != "" {
		row := s.db.QueryRow("SELECT "+trackSelectCols+" FROM tracks t WHERE t.id = ?", snap.TrackID)
		if tr, err := scanTrackRow(row); err == nil {
			snap = SnapshotFromTrack(tr)
		} else {
			snap = NormalizeSnapshot(snap)
		}
	} else {
		snap = NormalizeSnapshot(snap)
	}
	if snap.TrackID == "" {
		return ErrNotFound
	}
	if playedAt.IsZero() {
		playedAt = time.Now()
	}
	_, err := s.db.Exec(`INSERT INTO play_history (id, track_id, username, played_at, canonical_key, title, artist, album, duration, cover_url) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"ev-"+randID(6), snap.TrackID, normalizeUser(username), formatTime(playedAt), snap.CanonicalKey, snap.Title, snap.Artist, snap.Album, snap.Duration, snap.CoverURL)
	return err
}

func (s *SQLiteStore) ListPlayHistory(username string, limit int) []model.PlayEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.reader().Query(`SELECT id, track_id, username, played_at, canonical_key, title, artist, album, duration, cover_url FROM play_history WHERE username = ? ORDER BY played_at DESC LIMIT ?`, normalizeUser(username), limit)
	if err != nil {
		return []model.PlayEvent{}
	}
	defer rows.Close()
	var out []model.PlayEvent
	for rows.Next() {
		var ev model.PlayEvent
		var ts string
		if rows.Scan(&ev.ID, &ev.TrackID, &ev.Username, &ts, &ev.CanonicalKey, &ev.Title, &ev.Artist, &ev.Album, &ev.Duration, &ev.CoverURL) == nil {
			ev.PlayedAt = parseTime(ts)
			out = append(out, ev)
		}
	}
	return out
}

func (s *SQLiteStore) ListRecentTracks(username string, limit int) []model.Track {
	s.mu.RLock()
	defer s.mu.RUnlock()
	qdb := s.reader()
	if limit <= 0 {
		limit = 25
	}
	rows, err := qdb.Query(`
SELECT track_id, canonical_key, title, artist, album, duration, cover_url, MAX(played_at) AS last_played, COUNT(id) AS play_count
FROM play_history
WHERE username = ?
GROUP BY CASE WHEN canonical_key <> '' THEN canonical_key ELSE track_id END
ORDER BY last_played DESC
LIMIT ?`, normalizeUser(username), limit)
	if err != nil {
		return []model.Track{}
	}
	type histRow struct {
		snap  model.TrackSnapshot
		last  string
		count int
	}
	var items []histRow
	for rows.Next() {
		var it histRow
		if rows.Scan(&it.snap.TrackID, &it.snap.CanonicalKey, &it.snap.Title, &it.snap.Artist, &it.snap.Album, &it.snap.Duration, &it.snap.CoverURL, &it.last, &it.count) == nil {
			items = append(items, it)
		}
	}
	_ = rows.Close()

	var out []model.Track
	seen := make(map[string]bool)
	for _, it := range items {
		if tr, ok := s.resolveSnapshotWith(qdb, it.snap); ok && !seen[tr.ID] {
			seen[tr.ID] = true
			ts := parseTime(it.last)
			tr.LastPlayedAt = &ts
			tr.PlayCount = it.count
			out = append(out, tr)
		}
	}
	return out
}

func (s *SQLiteStore) ListFrequentTracks(username string, limit int) []model.Track {
	s.mu.RLock()
	defer s.mu.RUnlock()
	qdb := s.reader()
	if limit <= 0 {
		limit = 25
	}
	rows, err := qdb.Query(`
SELECT track_id, canonical_key, title, artist, album, duration, cover_url, MAX(played_at) AS last_played, COUNT(id) AS play_count
FROM play_history
WHERE username = ?
GROUP BY CASE WHEN canonical_key <> '' THEN canonical_key ELSE track_id END
ORDER BY play_count DESC, last_played DESC
LIMIT ?`, normalizeUser(username), limit)
	if err != nil {
		return []model.Track{}
	}
	type histRow struct {
		snap  model.TrackSnapshot
		last  string
		count int
	}
	var items []histRow
	for rows.Next() {
		var it histRow
		if rows.Scan(&it.snap.TrackID, &it.snap.CanonicalKey, &it.snap.Title, &it.snap.Artist, &it.snap.Album, &it.snap.Duration, &it.snap.CoverURL, &it.last, &it.count) == nil {
			items = append(items, it)
		}
	}
	_ = rows.Close()

	var out []model.Track
	seen := make(map[string]bool)
	for _, it := range items {
		if tr, ok := s.resolveSnapshotWith(qdb, it.snap); ok && !seen[tr.ID] {
			seen[tr.ID] = true
			ts := parseTime(it.last)
			tr.LastPlayedAt = &ts
			tr.PlayCount = it.count
			out = append(out, tr)
		}
	}
	return out
}

func (s *SQLiteStore) GetListeningStats(username, rangeKey string) model.ListeningStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	qdb := s.reader()
	_, cutoff := normalizeStatsRange(rangeKey)
	var rows *sql.Rows
	var err error
	if cutoff.IsZero() {
		rows, err = qdb.Query(`SELECT id, track_id, username, played_at, canonical_key, title, artist, album, duration, cover_url FROM play_history WHERE username = ?`, normalizeUser(username))
	} else {
		rows, err = qdb.Query(`SELECT id, track_id, username, played_at, canonical_key, title, artist, album, duration, cover_url FROM play_history WHERE username = ? AND played_at >= ?`, normalizeUser(username), formatTime(cutoff))
	}
	var events []model.PlayEvent
	if err == nil {
		for rows.Next() {
			var ev model.PlayEvent
			var ts string
			if rows.Scan(&ev.ID, &ev.TrackID, &ev.Username, &ts, &ev.CanonicalKey, &ev.Title, &ev.Artist, &ev.Album, &ev.Duration, &ev.CoverURL) == nil {
				ev.PlayedAt = parseTime(ts)
				events = append(events, ev)
			}
		}
		_ = rows.Close()
	}
	return buildListeningStats(rangeKey, events, func(snap model.TrackSnapshot) (model.Track, bool) {
		return s.resolveSnapshotWith(qdb, snap)
	})
}

// --- Download Jobs ---

func (s *SQLiteStore) SaveDownloadJob(job model.DownloadJob) (model.DownloadJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if job.ID == "" {
		job.ID = "dl-" + randID(6)
		job.CreatedAt = now
	} else {
		var existingCreated string
		if err := s.db.QueryRow(`SELECT created_at FROM download_jobs WHERE id = ?`, job.ID).Scan(&existingCreated); err == nil {
			if job.CreatedAt.IsZero() {
				job.CreatedAt = parseTime(existingCreated)
			}
		} else if job.CreatedAt.IsZero() {
			job.CreatedAt = now
		}
	}
	if job.Status == "" {
		job.Status = "queued"
	}
	job.UpdatedAt = now
	_, err := s.db.Exec(`
INSERT INTO download_jobs (
	id, token, stream_token, title, artist, album, quality, source_id, sub_dir,
	organize, save_lyrics, cover, duration, status, progress, bytes_done, bytes_total,
	relative_path, error, replace_track_id, replace_playlist_id, lossless_only, keep_cover,
	created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	token=excluded.token, stream_token=excluded.stream_token, title=excluded.title,
	artist=excluded.artist, album=excluded.album, quality=excluded.quality,
	source_id=excluded.source_id, sub_dir=excluded.sub_dir, organize=excluded.organize,
	save_lyrics=excluded.save_lyrics, cover=excluded.cover, duration=excluded.duration,
	status=excluded.status, progress=excluded.progress, bytes_done=excluded.bytes_done,
	bytes_total=excluded.bytes_total, relative_path=excluded.relative_path,
	error=excluded.error, replace_track_id=excluded.replace_track_id,
	replace_playlist_id=excluded.replace_playlist_id,
	lossless_only=excluded.lossless_only, keep_cover=excluded.keep_cover,
	updated_at=excluded.updated_at`,
		job.ID, job.Token, job.StreamToken, job.Title, job.Artist, job.Album, job.Quality,
		job.SourceID, job.SubDir, boolToInt(job.Organize), boolToInt(job.SaveLyrics),
		job.Cover, job.Duration, job.Status, job.Progress, job.BytesDone, job.BytesTotal,
		job.RelativePath, job.Error, job.ReplaceTrackID, job.ReplacePlaylistID,
		boolToInt(job.LosslessOnly), boolToInt(job.KeepCover),
		formatTime(job.CreatedAt), formatTime(job.UpdatedAt),
	)
	if err != nil {
		return model.DownloadJob{}, err
	}
	return job, nil
}

func (s *SQLiteStore) ListDownloadJobs(limit int) []model.DownloadJob {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.reader().Query(`
SELECT id, token, stream_token, title, artist, album, quality, source_id, sub_dir,
	organize, save_lyrics, cover, duration, status, progress, bytes_done, bytes_total,
	relative_path, error, replace_track_id, replace_playlist_id, lossless_only, keep_cover,
	created_at, updated_at
FROM download_jobs ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return []model.DownloadJob{}
	}
	defer rows.Close()
	out := make([]model.DownloadJob, 0)
	for rows.Next() {
		if job, err := scanDownloadJob(rows); err == nil {
			out = append(out, job)
		}
	}
	return out
}

func (s *SQLiteStore) ListPendingDownloadJobs() []model.DownloadJob {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.reader().Query(`
SELECT id, token, stream_token, title, artist, album, quality, source_id, sub_dir,
	organize, save_lyrics, cover, duration, status, progress, bytes_done, bytes_total,
	relative_path, error, replace_track_id, replace_playlist_id, lossless_only, keep_cover,
	created_at, updated_at
FROM download_jobs
WHERE status IN ('queued', 'searching', 'downloading', 'uploading')
ORDER BY created_at ASC`)
	if err != nil {
		return []model.DownloadJob{}
	}
	defer rows.Close()
	out := make([]model.DownloadJob, 0)
	for rows.Next() {
		if job, err := scanDownloadJob(rows); err == nil {
			out = append(out, job)
		}
	}
	return out
}

func (s *SQLiteStore) CountDownloadJobsByStatus() model.DownloadJobSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var sum model.DownloadJobSummary
	rows, err := s.reader().Query(`SELECT status, COUNT(*) FROM download_jobs GROUP BY status`)
	if err != nil {
		return sum
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var cnt int
		if rows.Scan(&status, &cnt) == nil {
			sum.Total += cnt
			switch status {
			case "queued":
				sum.Queued += cnt
			case "searching", "downloading", "uploading":
				sum.Active += cnt
			case "done":
				sum.Done += cnt
			case "skipped":
				sum.Skipped += cnt
			case "failed":
				sum.Failed += cnt
			case "canceled":
				sum.Canceled += cnt
			}
		}
	}
	return sum
}

func (s *SQLiteStore) GetDownloadJob(id string) (model.DownloadJob, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	row := s.reader().QueryRow(`
SELECT id, token, stream_token, title, artist, album, quality, source_id, sub_dir,
	organize, save_lyrics, cover, duration, status, progress, bytes_done, bytes_total,
	relative_path, error, replace_track_id, replace_playlist_id, lossless_only, keep_cover,
	created_at, updated_at
FROM download_jobs WHERE id = ?`, id)
	job, err := scanDownloadJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return model.DownloadJob{}, ErrNotFound
	}
	return job, err
}

func (s *SQLiteStore) DeleteDownloadJob(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM download_jobs WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) ClearDownloadJobs(scope string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var query string
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "done":
		query = `DELETE FROM download_jobs WHERE status = 'done'`
	case "failed":
		query = `DELETE FROM download_jobs WHERE status IN ('failed', 'canceled')`
	case "all_inactive":
		query = `DELETE FROM download_jobs WHERE status IN ('done', 'skipped', 'failed', 'canceled')`
	default: // "finished"
		query = `DELETE FROM download_jobs WHERE status IN ('done', 'skipped', 'canceled')`
	}
	res, err := s.db.Exec(query)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func scanDownloadJob(r rowScanner) (model.DownloadJob, error) {
	var job model.DownloadJob
	var organize, saveLyrics, losslessOnly, keepCover int
	var createdAt, updatedAt string
	err := r.Scan(
		&job.ID, &job.Token, &job.StreamToken, &job.Title, &job.Artist, &job.Album,
		&job.Quality, &job.SourceID, &job.SubDir, &organize, &saveLyrics, &job.Cover,
		&job.Duration, &job.Status, &job.Progress, &job.BytesDone, &job.BytesTotal,
		&job.RelativePath, &job.Error, &job.ReplaceTrackID, &job.ReplacePlaylistID,
		&losslessOnly, &keepCover, &createdAt, &updatedAt,
	)
	if err != nil {
		return model.DownloadJob{}, err
	}
	job.Organize = organize != 0
	job.SaveLyrics = saveLyrics != 0
	job.LosslessOnly = losslessOnly != 0
	job.KeepCover = keepCover != 0
	job.CreatedAt = parseTime(createdAt)
	job.UpdatedAt = parseTime(updatedAt)
	return job, nil
}

func (s *SQLiteStore) SaveArtistAlias(alias, canonical, source string) error {
	aKey := NormalizeSearchText(alias)
	canon := strings.TrimSpace(canonical)
	if aKey == "" || canon == "" || NormalizeSearchText(canon) == aKey {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
INSERT INTO artist_aliases (alias_key, canonical_artist, source, created_at)
VALUES (?, ?, ?, ?)
ON CONFLICT(alias_key) DO UPDATE SET
	canonical_artist = excluded.canonical_artist,
	source = excluded.source`,
		aKey, canon, strings.TrimSpace(source), formatTime(time.Now()),
	)
	return err
}

func (s *SQLiteStore) LookupArtistAlias(alias string) (string, bool) {
	aKey := NormalizeSearchText(alias)
	if aKey == "" {
		return "", false
	}
	s.mu.RLock()
	var canon string
	err := s.reader().QueryRow(`SELECT canonical_artist FROM artist_aliases WHERE alias_key = ?`, aKey).Scan(&canon)
	s.mu.RUnlock()
	if err == nil && strings.TrimSpace(canon) != "" {
		return canon, true
	}
	return lookupBuiltinArtistAlias(alias)
}

// --- Users ---

func (s *SQLiteStore) ListUsers() []model.User {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.reader().Query(`SELECT username, password, role, created_at, updated_at FROM users ORDER BY LOWER(username) ASC`)
	if err != nil {
		return []model.User{}
	}
	defer rows.Close()
	var out []model.User
	for rows.Next() {
		var u model.User
		var role, createdAt, updatedAt string
		if rows.Scan(&u.Username, &u.Password, &role, &createdAt, &updatedAt) == nil {
			u.Role = model.UserRole(role)
			u.CreatedAt = parseTime(createdAt)
			u.UpdatedAt = parseTime(updatedAt)
			out = append(out, u)
		}
	}
	return out
}

func (s *SQLiteStore) GetUser(username string) (model.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var u model.User
	var role, createdAt, updatedAt string
	err := s.reader().QueryRow(`SELECT username, password, role, created_at, updated_at FROM users WHERE LOWER(username) = LOWER(?)`, strings.TrimSpace(username)).
		Scan(&u.Username, &u.Password, &role, &createdAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return model.User{}, ErrNotFound
	}
	if err != nil {
		return model.User{}, err
	}
	u.Role = model.UserRole(role)
	u.CreatedAt = parseTime(createdAt)
	u.UpdatedAt = parseTime(updatedAt)
	return u, nil
}

func (s *SQLiteStore) SaveUser(u model.User) (model.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	uname := strings.TrimSpace(u.Username)
	if uname == "" {
		return model.User{}, errors.New("username required")
	}
	now := time.Now()
	var existingPwd, existingCreated string
	err := s.db.QueryRow(`SELECT password, created_at FROM users WHERE LOWER(username) = LOWER(?)`, uname).Scan(&existingPwd, &existingCreated)
	exists := err == nil
	if exists {
		if u.Password == "" {
			u.Password = existingPwd
		}
		if u.CreatedAt.IsZero() {
			u.CreatedAt = parseTime(existingCreated)
		}
	} else if u.CreatedAt.IsZero() {
		u.CreatedAt = now
	}
	if u.Role != model.RoleAdmin && u.Role != model.RoleListener {
		u.Role = model.RoleListener
	}
	u.Username = uname
	u.UpdatedAt = now
	if exists {
		// Usernames are matched case-insensitively everywhere else, so update
		// the existing row in place instead of inserting a case-variant duplicate.
		if _, err := s.db.Exec(`UPDATE users SET username = ?, password = ?, role = ?, updated_at = ? WHERE LOWER(username) = LOWER(?)`,
			u.Username, u.Password, string(u.Role), formatTime(u.UpdatedAt), uname); err != nil {
			return model.User{}, err
		}
		return u, nil
	}
	if _, err := s.db.Exec(`INSERT INTO users (username, password, role, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		u.Username, u.Password, string(u.Role), formatTime(u.CreatedAt), formatTime(u.UpdatedAt)); err != nil {
		return model.User{}, err
	}
	return u, nil
}

func (s *SQLiteStore) DeleteUser(username string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM users WHERE LOWER(username) = LOWER(?)`, strings.TrimSpace(username))
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Upgrade Safety & Rollback Backups ---

const upgradeBackupSelectCols = `id, track_id, old_track_id, title, artist, album, old_suffix, old_bit_rate, old_size, old_location, old_source_id, old_source_type, new_suffix, new_bit_rate, new_size, backup_file, fingerprint_sim, cutoff_hz, quality_note, reason, restored, created_at`

func scanUpgradeBackup(r rowScanner) (model.UpgradeBackup, error) {
	var b model.UpgradeBackup
	var oldSrcType, createdAt string
	var restored int
	err := r.Scan(
		&b.ID, &b.TrackID, &b.OldTrackID, &b.Title, &b.Artist, &b.Album,
		&b.OldSuffix, &b.OldBitRate, &b.OldSize, &b.OldLocation, &b.OldSourceID, &oldSrcType,
		&b.NewSuffix, &b.NewBitRate, &b.NewSize, &b.BackupFile,
		&b.FingerprintSim, &b.CutoffHz, &b.QualityNote, &b.Reason, &restored, &createdAt,
	)
	if err != nil {
		return model.UpgradeBackup{}, err
	}
	b.OldSourceType = model.SourceType(oldSrcType)
	b.Restored = restored != 0
	b.CreatedAt = parseTime(createdAt)
	return b, nil
}

func (s *SQLiteStore) SaveUpgradeBackup(b model.UpgradeBackup) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b.ID == "" {
		b.ID = "ub-" + randID(6)
	}
	if b.CreatedAt.IsZero() {
		b.CreatedAt = time.Now()
	}
	_, err := s.db.Exec(`
INSERT INTO upgrade_backups (
	id, track_id, old_track_id, title, artist, album,
	old_suffix, old_bit_rate, old_size, old_location, old_source_id, old_source_type,
	new_suffix, new_bit_rate, new_size, backup_file,
	fingerprint_sim, cutoff_hz, quality_note, reason, restored, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	track_id=excluded.track_id, old_track_id=excluded.old_track_id,
	title=excluded.title, artist=excluded.artist, album=excluded.album,
	old_suffix=excluded.old_suffix, old_bit_rate=excluded.old_bit_rate, old_size=excluded.old_size,
	old_location=excluded.old_location, old_source_id=excluded.old_source_id, old_source_type=excluded.old_source_type,
	new_suffix=excluded.new_suffix, new_bit_rate=excluded.new_bit_rate, new_size=excluded.new_size,
	backup_file=excluded.backup_file, fingerprint_sim=excluded.fingerprint_sim,
	cutoff_hz=excluded.cutoff_hz, quality_note=excluded.quality_note, reason=excluded.reason,
	restored=excluded.restored, created_at=excluded.created_at`,
		b.ID, b.TrackID, b.OldTrackID, b.Title, b.Artist, b.Album,
		b.OldSuffix, b.OldBitRate, b.OldSize, b.OldLocation, b.OldSourceID, string(b.OldSourceType),
		b.NewSuffix, b.NewBitRate, b.NewSize, b.BackupFile,
		b.FingerprintSim, b.CutoffHz, b.QualityNote, b.Reason, boolToInt(b.Restored), formatTime(b.CreatedAt),
	)
	return err
}

func (s *SQLiteStore) GetUpgradeBackup(id string) (model.UpgradeBackup, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	row := s.reader().QueryRow(`SELECT `+upgradeBackupSelectCols+` FROM upgrade_backups WHERE id = ?`, id)
	b, err := scanUpgradeBackup(row)
	if err != nil {
		return model.UpgradeBackup{}, false
	}
	return b, true
}

func (s *SQLiteStore) GetLatestUpgradeBackupForTrack(trackID string) (model.UpgradeBackup, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	row := s.reader().QueryRow(`SELECT `+upgradeBackupSelectCols+` FROM upgrade_backups WHERE track_id = ? ORDER BY created_at DESC, id DESC LIMIT 1`, trackID)
	b, err := scanUpgradeBackup(row)
	if err != nil {
		return model.UpgradeBackup{}, false
	}
	return b, true
}

func (s *SQLiteStore) ListUpgradeBackups(limit int) []model.UpgradeBackup {
	s.mu.RLock()
	defer s.mu.RUnlock()
	query := `SELECT ` + upgradeBackupSelectCols + ` FROM upgrade_backups ORDER BY created_at DESC, id DESC`
	var rows *sql.Rows
	var err error
	if limit > 0 {
		rows, err = s.reader().Query(query+` LIMIT ?`, limit)
	} else {
		rows, err = s.reader().Query(query)
	}
	if err != nil {
		return []model.UpgradeBackup{}
	}
	defer rows.Close()
	out := make([]model.UpgradeBackup, 0)
	for rows.Next() {
		if b, err := scanUpgradeBackup(rows); err == nil {
			out = append(out, b)
		}
	}
	return out
}

func (s *SQLiteStore) MarkUpgradeBackupRestored(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE upgrade_backups SET restored = 1 WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) DeleteUpgradeBackup(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM upgrade_backups WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) PruneUpgradeBackups(maxAge time.Duration, maxBytes int64) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.Query(`SELECT id, old_size, backup_file, created_at FROM upgrade_backups ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	type item struct {
		id         string
		oldSize    int64
		backupFile string
		createdAt  time.Time
	}
	var all []item
	for rows.Next() {
		var it item
		var ts string
		if rows.Scan(&it.id, &it.oldSize, &it.backupFile, &ts) == nil {
			it.createdAt = parseTime(ts)
			all = append(all, it)
		}
	}
	_ = rows.Close()
	if len(all) == 0 {
		return nil, nil
	}

	var removedIDs []string
	var removedFiles []string
	seenFiles := make(map[string]bool)
	recordRemoved := func(it item) {
		removedIDs = append(removedIDs, it.id)
		if it.backupFile != "" && !seenFiles[it.backupFile] {
			seenFiles[it.backupFile] = true
			removedFiles = append(removedFiles, it.backupFile)
		}
	}

	var remaining []item
	if maxAge > 0 {
		cutoff := time.Now().Add(-maxAge)
		for _, it := range all {
			if it.createdAt.Before(cutoff) {
				recordRemoved(it)
			} else {
				remaining = append(remaining, it)
			}
		}
	} else {
		remaining = all
	}

	if maxBytes > 0 && len(remaining) > 0 {
		var totalBytes int64
		for _, it := range remaining {
			if it.oldSize > 0 {
				totalBytes += it.oldSize
			}
		}
		for _, it := range remaining {
			if totalBytes <= maxBytes {
				break
			}
			recordRemoved(it)
			if it.oldSize > 0 {
				totalBytes -= it.oldSize
			}
		}
	}

	if len(removedIDs) == 0 {
		return nil, nil
	}
	for _, id := range removedIDs {
		if _, err := tx.Exec(`DELETE FROM upgrade_backups WHERE id = ?`, id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return removedFiles, nil
}

func (s *SQLiteStore) GetUpgradeSafetyConfig() model.UpgradeSafetyConfig {
	raw, ok := s.GetMeta(upgradeSafetyConfigMetaKey)
	return decodeUpgradeSafetyConfig(raw, ok)
}

func (s *SQLiteStore) SetUpgradeSafetyConfig(cfg model.UpgradeSafetyConfig) error {
	if cfg.BackupRetentionDays < 0 {
		cfg.BackupRetentionDays = 0
	}
	if cfg.BackupMaxMB < 0 {
		cfg.BackupMaxMB = 0
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.SetMeta(upgradeSafetyConfigMetaKey, string(b))
}

func (s *SQLiteStore) GetMeta(key string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var val string
	err := s.reader().QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&val)
	if err != nil {
		return "", false
	}
	return val, true
}

func (s *SQLiteStore) SetMeta(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

func (s *SQLiteStore) BackupToFile(dstPath string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	_ = os.Remove(dstPath)
	_, err := s.db.Exec(`VACUUM INTO ?`, dstPath)
	return err
}

// --- Row Scan Helpers ---

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSource(r rowScanner) (model.Source, error) {
	var src model.Source
	var srcType, createdAt, updatedAt string
	var enabled, readOnly int
	var lastScan sql.NullString
	err := r.Scan(
		&src.ID, &src.Name, &srcType, &src.Path, &src.URL, &src.Username, &src.Password,
		&enabled, &readOnly, &src.AlbumMode, &src.FilenamePattern, &lastScan, &src.TrackCount, &createdAt, &updatedAt,
	)
	if err != nil {
		return model.Source{}, err
	}
	src.Type = model.SourceType(srcType)
	src.Enabled = enabled != 0
	src.ReadOnly = readOnly != 0
	src.AlbumMode = model.NormalizeAlbumMode(src.AlbumMode)
	src.FilenamePattern = model.NormalizeFilenamePattern(src.FilenamePattern)
	src.HasPassword = src.Password != ""
	if lastScan.Valid && lastScan.String != "" {
		t := parseTime(lastScan.String)
		src.LastScanAt = &t
	}
	src.CreatedAt = parseTime(createdAt)
	src.UpdatedAt = parseTime(updatedAt)
	return src, nil
}

func scanSourceRow(r *sql.Row) (model.Source, error) {
	return scanSource(r)
}

func scanTrack(r rowScanner) (model.Track, error) {
	var tr model.Track
	var srcType, addedAt, modifiedAt string
	var embeddedCover, hasCover, hasLyrics, audioLocked int
	err := r.Scan(
		&tr.ID, &tr.Title, &tr.Artist, &tr.ArtistID, &tr.AlbumArtist, &tr.Album, &tr.AlbumID, &tr.Genre,
		&tr.Year, &tr.TrackNumber, &tr.DiscNumber, &tr.Duration, &tr.Size, &tr.BitRate,
		&tr.Suffix, &tr.ContentType, &tr.SourceID, &srcType, &tr.Location,
		&tr.CoverPath, &embeddedCover, &hasCover, &tr.LyricsPath, &hasLyrics,
		&tr.ReplayGainTrack, &tr.ReplayGainAlbum, &tr.CanonicalKey, &audioLocked, &addedAt, &modifiedAt,
	)
	if err != nil {
		return model.Track{}, err
	}
	tr.SourceType = model.SourceType(srcType)
	tr.EmbeddedCover = embeddedCover != 0
	tr.HasCover = hasCover != 0
	tr.HasLyrics = hasLyrics != 0
	tr.AudioLocked = audioLocked != 0
	tr.AddedAt = parseTime(addedAt)
	tr.ModifiedAt = parseTime(modifiedAt)
	return tr, nil
}

func scanTrackRow(r *sql.Row) (model.Track, error) {
	return scanTrack(r)
}
