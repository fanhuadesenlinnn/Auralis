package store

import (
	"database/sql"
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
	db      *sql.DB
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
	if err := s.autoMigrateFromJSON(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate json to sqlite: %w", err)
	}
	return s, nil
}

func (s *SQLiteStore) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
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
`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}

	// Attempt to create FTS5 virtual table for fast full-text search.
	_, err := s.db.Exec(`CREATE VIRTUAL TABLE IF NOT EXISTS tracks_fts USING fts5(track_id UNINDEXED, title, artist, album, genre);`)
	s.hasFTS5 = (err == nil)
	return nil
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
			_, _ = s.AddTrackToPlaylist(created.ID, tid)
		}
	}
	for _, u := range legacy.ListUsers() {
		_, _ = s.SaveUser(u)
	}
	for u, m := range legacy.starred {
		for tid := range m {
			_ = s.StarTrack(u, tid)
		}
	}
	for _, ev := range legacy.history {
		_ = s.RecordPlay(ev.Username, ev.TrackID, ev.PlayedAt)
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
	rows, err := s.db.Query(`SELECT id, name, type, path, url, username, password, enabled, read_only, last_scan_at, track_count, created_at, updated_at FROM sources ORDER BY type ASC, name ASC`)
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
	row := s.db.QueryRow(`SELECT id, name, type, path, url, username, password, enabled, read_only, last_scan_at, track_count, created_at, updated_at FROM sources WHERE id = ?`, id)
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
		row := s.db.QueryRow(`SELECT id, name, type, path, url, username, password, enabled, read_only, last_scan_at, track_count, created_at, updated_at FROM sources WHERE id = ?`, src.ID)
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
		} else if src.CreatedAt.IsZero() {
			src.CreatedAt = now
		}
	}
	src.HasPassword = src.Password != ""
	src.UpdatedAt = now

	var lastScan sql.NullString
	if src.LastScanAt != nil {
		lastScan = sql.NullString{String: formatTime(*src.LastScanAt), Valid: true}
	}
	_, err := s.db.Exec(`
INSERT INTO sources (id, name, type, path, url, username, password, enabled, read_only, last_scan_at, track_count, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	name=excluded.name, type=excluded.type, path=excluded.path, url=excluded.url,
	username=excluded.username, password=excluded.password, enabled=excluded.enabled,
	read_only=excluded.read_only, last_scan_at=excluded.last_scan_at,
	track_count=excluded.track_count, updated_at=excluded.updated_at`,
		src.ID, src.Name, string(src.Type), src.Path, src.URL, src.Username, src.Password,
		boolToInt(src.Enabled), boolToInt(src.ReadOnly), lastScan, src.TrackCount,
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
	if _, err := tx.Exec(`DELETE FROM tracks WHERE source_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// --- Library ---

func (s *SQLiteStore) ReplaceSourceTracks(sourceID string, tracks []model.Track) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if s.hasFTS5 {
		_, _ = tx.Exec(`DELETE FROM tracks_fts WHERE track_id IN (SELECT id FROM tracks WHERE source_id = ?)`, sourceID)
	}
	if _, err := tx.Exec(`DELETE FROM tracks WHERE source_id = ?`, sourceID); err != nil {
		return err
	}

	stmt, err := tx.Prepare(`
INSERT OR REPLACE INTO tracks (
	id, title, artist, artist_id, album, album_id, genre, year, track_number, disc_number,
	duration, size, bit_rate, suffix, content_type, source_id, source_type, location,
	cover_path, embedded_cover, has_cover, lyrics_path, has_lyrics,
	replay_gain_track, replay_gain_album, added_at, modified_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	var ftsStmt *sql.Stmt
	if s.hasFTS5 {
		ftsStmt, _ = tx.Prepare(`INSERT INTO tracks_fts (track_id, title, artist, album, genre) VALUES (?, ?, ?, ?, ?)`)
		if ftsStmt != nil {
			defer ftsStmt.Close()
		}
	}

	for _, tr := range tracks {
		if _, err := stmt.Exec(
			tr.ID, tr.Title, tr.Artist, tr.ArtistID, tr.Album, tr.AlbumID, tr.Genre,
			tr.Year, tr.TrackNumber, tr.DiscNumber, tr.Duration, tr.Size, tr.BitRate,
			tr.Suffix, tr.ContentType, tr.SourceID, string(tr.SourceType), tr.Location,
			tr.CoverPath, boolToInt(tr.EmbeddedCover), boolToInt(tr.HasCover),
			tr.LyricsPath, boolToInt(tr.HasLyrics), tr.ReplayGainTrack, tr.ReplayGainAlbum,
			formatTime(tr.AddedAt), formatTime(tr.ModifiedAt),
		); err != nil {
			return err
		}
		if ftsStmt != nil {
			_, _ = ftsStmt.Exec(tr.ID, tr.Title, tr.Artist, tr.Album, tr.Genre)
		}
	}

	now := formatTime(time.Now())
	_, _ = tx.Exec(`UPDATE sources SET last_scan_at = ?, track_count = ?, updated_at = ? WHERE id = ?`, now, len(tracks), now, sourceID)
	return tx.Commit()
}

func (s *SQLiteStore) buildTrackWhere(q model.TrackQuery) (string, []any) {
	var conds []string
	var args []any
	if q.AlbumID != "" {
		conds = append(conds, "t.album_id = ?")
		args = append(args, q.AlbumID)
	}
	if q.ArtistID != "" {
		conds = append(conds, "t.artist_id = ?")
		args = append(args, q.ArtistID)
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

const trackSelectCols = `t.id, t.title, t.artist, t.artist_id, t.album, t.album_id, t.genre, t.year, t.track_number, t.disc_number, t.duration, t.size, t.bit_rate, t.suffix, t.content_type, t.source_id, t.source_type, t.location, t.cover_path, t.embedded_cover, t.has_cover, t.lyrics_path, t.has_lyrics, t.replay_gain_track, t.replay_gain_album, t.added_at, t.modified_at`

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

	rows, err := s.db.Query(sqlStr, args...)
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
	_ = s.db.QueryRow("SELECT COUNT(*) FROM tracks t"+where, args...).Scan(&count)
	return count
}

func (s *SQLiteStore) GetTrack(id string) (model.Track, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	row := s.db.QueryRow("SELECT "+trackSelectCols+" FROM tracks t WHERE t.id = ?", id)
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
	for _, tr := range tracks {
		if len(tokens) > 0 && !MatchesAllTokens(tokens, tr.Album, tr.Artist, tr.Genre) {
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
	for _, al := range albumMap {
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
	for _, tr := range tracks {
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
	if al.CoverID == "" {
		al.CoverID = first.ID
	}
	return al, tracks, nil
}

func (s *SQLiteStore) ListArtists(query string) []model.Artist {
	tracks := s.ListTracks(model.TrackQuery{})
	tokens := TokenizeQuery(query)
	artistMap := make(map[string]*model.Artist)
	albumSeen := make(map[string]map[string]bool)
	for _, tr := range tracks {
		if len(tokens) > 0 && !MatchesAllTokens(tokens, tr.Artist) {
			continue
		}
		ar, ok := artistMap[tr.ArtistID]
		if !ok {
			ar = &model.Artist{ID: tr.ArtistID, Name: tr.Artist, CoverID: tr.ID}
			artistMap[tr.ArtistID] = ar
			albumSeen[tr.ArtistID] = make(map[string]bool)
		}
		ar.TrackCount++
		if !albumSeen[tr.ArtistID][tr.AlbumID] {
			albumSeen[tr.ArtistID][tr.AlbumID] = true
			ar.AlbumCount++
		}
		if !ar.HasCover && tr.HasCover {
			ar.HasCover = true
			ar.CoverID = tr.ID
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
	ar := model.Artist{
		ID:         id,
		Name:       tracks[0].Artist,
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
	_ = s.db.QueryRow(`SELECT COUNT(*), COUNT(DISTINCT album_id), COUNT(DISTINCT artist_id) FROM tracks`).Scan(&tracks, &albums, &artists)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM sources`).Scan(&sources)
	return
}

// --- Playlists ---

func (s *SQLiteStore) ListPlaylists() []model.Playlist {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT id, name, description, owner, created_at, updated_at FROM playlists ORDER BY updated_at DESC`)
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
	// Close the cursor before issuing nested queries: the pool is limited to a
	// single connection (MaxOpenConns(1)), so querying while rows are open deadlocks.
	_ = rows.Close()

	out := make([]model.Playlist, 0, len(playlists))
	for _, pl := range playlists {
		pl.TrackIDs = s.playlistTrackIDsLocked(pl.ID)
		pl.TrackCount = len(pl.TrackIDs)
		if len(pl.TrackIDs) > 0 {
			pl.CoverID = pl.TrackIDs[0]
		}
		out = append(out, pl)
	}
	return out
}

func (s *SQLiteStore) playlistTrackIDsLocked(playlistID string) []string {
	rows, err := s.db.Query(`SELECT pt.track_id FROM playlist_tracks pt INNER JOIN tracks t ON t.id = pt.track_id WHERE pt.playlist_id = ? ORDER BY pt.position ASC`, playlistID)
	if err != nil {
		return []string{}
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var tid string
		if rows.Scan(&tid) == nil {
			out = append(out, tid)
		}
	}
	return out
}

func (s *SQLiteStore) GetPlaylist(id string) (model.Playlist, []model.Track, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var pl model.Playlist
	var createdAt, updatedAt string
	err := s.db.QueryRow(`SELECT id, name, description, owner, created_at, updated_at FROM playlists WHERE id = ?`, id).
		Scan(&pl.ID, &pl.Name, &pl.Description, &pl.Owner, &createdAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Playlist{}, nil, ErrNotFound
	}
	if err != nil {
		return model.Playlist{}, nil, err
	}
	pl.CreatedAt = parseTime(createdAt)
	pl.UpdatedAt = parseTime(updatedAt)

	rows, err := s.db.Query(`SELECT `+trackSelectCols+` FROM playlist_tracks pt INNER JOIN tracks t ON t.id = pt.track_id WHERE pt.playlist_id = ? ORDER BY pt.position ASC`, id)
	if err != nil {
		return model.Playlist{}, nil, err
	}
	defer rows.Close()
	var tracks []model.Track
	var ids []string
	for rows.Next() {
		tr, err := scanTrack(rows)
		if err == nil {
			tracks = append(tracks, tr)
			ids = append(ids, tr.ID)
		}
	}
	pl.TrackIDs = ids
	pl.TrackCount = len(tracks)
	if len(tracks) > 0 {
		pl.CoverID = tracks[0].ID
	}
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
	ids := s.playlistTrackIDsLocked(id)
	pl := model.Playlist{
		ID:          id,
		Name:        curName,
		Description: strings.TrimSpace(description),
		TrackIDs:    ids,
		TrackCount:  len(ids),
		UpdatedAt:   now,
	}
	if len(ids) > 0 {
		pl.CoverID = ids[0]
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
	s.mu.Lock()
	defer s.mu.Unlock()
	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM playlists WHERE id = ?`, playlistID).Scan(&exists); err != nil || exists == 0 {
		return model.Playlist{}, ErrNotFound
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM tracks WHERE id = ?`, trackID).Scan(&exists); err != nil || exists == 0 {
		return model.Playlist{}, ErrNotFound
	}
	var maxPos sql.NullInt64
	_ = s.db.QueryRow(`SELECT MAX(position) FROM playlist_tracks WHERE playlist_id = ?`, playlistID).Scan(&maxPos)
	nextPos := int(maxPos.Int64) + 1
	_, err := s.db.Exec(`INSERT OR IGNORE INTO playlist_tracks (playlist_id, track_id, position) VALUES (?, ?, ?)`, playlistID, trackID, nextPos)
	if err != nil {
		return model.Playlist{}, err
	}
	now := time.Now()
	_, _ = s.db.Exec(`UPDATE playlists SET updated_at = ? WHERE id = ?`, formatTime(now), playlistID)

	var pl model.Playlist
	var createdAt, updatedAt string
	_ = s.db.QueryRow(`SELECT id, name, description, owner, created_at, updated_at FROM playlists WHERE id = ?`, playlistID).
		Scan(&pl.ID, &pl.Name, &pl.Description, &pl.Owner, &createdAt, &updatedAt)
	pl.CreatedAt = parseTime(createdAt)
	pl.UpdatedAt = parseTime(updatedAt)
	pl.TrackIDs = s.playlistTrackIDsLocked(playlistID)
	pl.TrackCount = len(pl.TrackIDs)
	if len(pl.TrackIDs) > 0 {
		pl.CoverID = pl.TrackIDs[0]
	}
	return pl, nil
}

func (s *SQLiteStore) RemoveTrackFromPlaylist(playlistID, trackID string) (model.Playlist, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM playlists WHERE id = ?`, playlistID).Scan(&exists); err != nil || exists == 0 {
		return model.Playlist{}, ErrNotFound
	}
	_, err := s.db.Exec(`DELETE FROM playlist_tracks WHERE playlist_id = ? AND track_id = ?`, playlistID, trackID)
	if err != nil {
		return model.Playlist{}, err
	}
	now := time.Now()
	_, _ = s.db.Exec(`UPDATE playlists SET updated_at = ? WHERE id = ?`, formatTime(now), playlistID)

	var pl model.Playlist
	var createdAt, updatedAt string
	_ = s.db.QueryRow(`SELECT id, name, description, owner, created_at, updated_at FROM playlists WHERE id = ?`, playlistID).
		Scan(&pl.ID, &pl.Name, &pl.Description, &pl.Owner, &createdAt, &updatedAt)
	pl.CreatedAt = parseTime(createdAt)
	pl.UpdatedAt = parseTime(updatedAt)
	pl.TrackIDs = s.playlistTrackIDsLocked(playlistID)
	pl.TrackCount = len(pl.TrackIDs)
	if len(pl.TrackIDs) > 0 {
		pl.CoverID = pl.TrackIDs[0]
	}
	return pl, nil
}

// --- Starring ---

func (s *SQLiteStore) StarTrack(username, trackID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM tracks WHERE id = ?`, trackID).Scan(&exists); err != nil || exists == 0 {
		return ErrNotFound
	}
	_, err := s.db.Exec(`INSERT OR REPLACE INTO starred (username, track_id, starred_at) VALUES (?, ?, ?)`,
		normalizeUser(username), trackID, formatTime(time.Now()))
	return err
}

func (s *SQLiteStore) UnstarTrack(username, trackID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM starred WHERE username = ? AND track_id = ?`, normalizeUser(username), trackID)
	return err
}

func (s *SQLiteStore) IsTrackStarred(username, trackID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var count int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM starred WHERE username = ? AND track_id = ?`, normalizeUser(username), trackID).Scan(&count)
	return count > 0
}

func (s *SQLiteStore) ListStarredTracks(username string) []model.Track {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT `+trackSelectCols+`, st.starred_at FROM starred st INNER JOIN tracks t ON t.id = st.track_id WHERE st.username = ? ORDER BY st.starred_at DESC`, normalizeUser(username))
	if err != nil {
		return []model.Track{}
	}
	defer rows.Close()
	var out []model.Track
	for rows.Next() {
		tr, starredAt, err := scanTrackWithExtraString(rows)
		if err == nil {
			ts := parseTime(starredAt)
			tr.Starred = true
			tr.StarredAt = &ts
			out = append(out, tr)
		}
	}
	return out
}

// --- Play History ---

func (s *SQLiteStore) RecordPlay(username, trackID string, playedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM tracks WHERE id = ?`, trackID).Scan(&exists); err != nil || exists == 0 {
		return ErrNotFound
	}
	if playedAt.IsZero() {
		playedAt = time.Now()
	}
	_, err := s.db.Exec(`INSERT INTO play_history (id, track_id, username, played_at) VALUES (?, ?, ?, ?)`,
		"ev-"+randID(6), trackID, normalizeUser(username), formatTime(playedAt))
	return err
}

func (s *SQLiteStore) ListPlayHistory(username string, limit int) []model.PlayEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT id, track_id, username, played_at FROM play_history WHERE username = ? ORDER BY played_at DESC LIMIT ?`, normalizeUser(username), limit)
	if err != nil {
		return []model.PlayEvent{}
	}
	defer rows.Close()
	var out []model.PlayEvent
	for rows.Next() {
		var ev model.PlayEvent
		var ts string
		if rows.Scan(&ev.ID, &ev.TrackID, &ev.Username, &ts) == nil {
			ev.PlayedAt = parseTime(ts)
			out = append(out, ev)
		}
	}
	return out
}

func (s *SQLiteStore) ListRecentTracks(username string, limit int) []model.Track {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 {
		limit = 25
	}
	rows, err := s.db.Query(`
SELECT `+trackSelectCols+`, MAX(h.played_at) AS last_played, COUNT(h.id) AS play_count
FROM play_history h
INNER JOIN tracks t ON t.id = h.track_id
WHERE h.username = ?
GROUP BY h.track_id
ORDER BY last_played DESC
LIMIT ?`, normalizeUser(username), limit)
	if err != nil {
		return []model.Track{}
	}
	defer rows.Close()
	var out []model.Track
	for rows.Next() {
		tr, lastStr, count, err := scanTrackWithPlayStats(rows)
		if err == nil {
			ts := parseTime(lastStr)
			tr.LastPlayedAt = &ts
			tr.PlayCount = count
			out = append(out, tr)
		}
	}
	return out
}

func (s *SQLiteStore) ListFrequentTracks(username string, limit int) []model.Track {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 {
		limit = 25
	}
	rows, err := s.db.Query(`
SELECT `+trackSelectCols+`, MAX(h.played_at) AS last_played, COUNT(h.id) AS play_count
FROM play_history h
INNER JOIN tracks t ON t.id = h.track_id
WHERE h.username = ?
GROUP BY h.track_id
ORDER BY play_count DESC, last_played DESC
LIMIT ?`, normalizeUser(username), limit)
	if err != nil {
		return []model.Track{}
	}
	defer rows.Close()
	var out []model.Track
	for rows.Next() {
		tr, lastStr, count, err := scanTrackWithPlayStats(rows)
		if err == nil {
			ts := parseTime(lastStr)
			tr.LastPlayedAt = &ts
			tr.PlayCount = count
			out = append(out, tr)
		}
	}
	return out
}

// --- Users ---

func (s *SQLiteStore) ListUsers() []model.User {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT username, password, role, created_at, updated_at FROM users ORDER BY LOWER(username) ASC`)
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
	err := s.db.QueryRow(`SELECT username, password, role, created_at, updated_at FROM users WHERE LOWER(username) = LOWER(?)`, strings.TrimSpace(username)).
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
		&enabled, &readOnly, &lastScan, &src.TrackCount, &createdAt, &updatedAt,
	)
	if err != nil {
		return model.Source{}, err
	}
	src.Type = model.SourceType(srcType)
	src.Enabled = enabled != 0
	src.ReadOnly = readOnly != 0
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
	var embeddedCover, hasCover, hasLyrics int
	err := r.Scan(
		&tr.ID, &tr.Title, &tr.Artist, &tr.ArtistID, &tr.Album, &tr.AlbumID, &tr.Genre,
		&tr.Year, &tr.TrackNumber, &tr.DiscNumber, &tr.Duration, &tr.Size, &tr.BitRate,
		&tr.Suffix, &tr.ContentType, &tr.SourceID, &srcType, &tr.Location,
		&tr.CoverPath, &embeddedCover, &hasCover, &tr.LyricsPath, &hasLyrics,
		&tr.ReplayGainTrack, &tr.ReplayGainAlbum, &addedAt, &modifiedAt,
	)
	if err != nil {
		return model.Track{}, err
	}
	tr.SourceType = model.SourceType(srcType)
	tr.EmbeddedCover = embeddedCover != 0
	tr.HasCover = hasCover != 0
	tr.HasLyrics = hasLyrics != 0
	tr.AddedAt = parseTime(addedAt)
	tr.ModifiedAt = parseTime(modifiedAt)
	return tr, nil
}

func scanTrackRow(r *sql.Row) (model.Track, error) {
	return scanTrack(r)
}

func scanTrackWithExtraString(r rowScanner) (model.Track, string, error) {
	var tr model.Track
	var srcType, addedAt, modifiedAt, extra string
	var embeddedCover, hasCover, hasLyrics int
	err := r.Scan(
		&tr.ID, &tr.Title, &tr.Artist, &tr.ArtistID, &tr.Album, &tr.AlbumID, &tr.Genre,
		&tr.Year, &tr.TrackNumber, &tr.DiscNumber, &tr.Duration, &tr.Size, &tr.BitRate,
		&tr.Suffix, &tr.ContentType, &tr.SourceID, &srcType, &tr.Location,
		&tr.CoverPath, &embeddedCover, &hasCover, &tr.LyricsPath, &hasLyrics,
		&tr.ReplayGainTrack, &tr.ReplayGainAlbum, &addedAt, &modifiedAt, &extra,
	)
	if err != nil {
		return model.Track{}, "", err
	}
	tr.SourceType = model.SourceType(srcType)
	tr.EmbeddedCover = embeddedCover != 0
	tr.HasCover = hasCover != 0
	tr.HasLyrics = hasLyrics != 0
	tr.AddedAt = parseTime(addedAt)
	tr.ModifiedAt = parseTime(modifiedAt)
	return tr, extra, nil
}

func scanTrackWithPlayStats(r rowScanner) (model.Track, string, int, error) {
	var tr model.Track
	var srcType, addedAt, modifiedAt, lastPlayed string
	var embeddedCover, hasCover, hasLyrics, playCount int
	err := r.Scan(
		&tr.ID, &tr.Title, &tr.Artist, &tr.ArtistID, &tr.Album, &tr.AlbumID, &tr.Genre,
		&tr.Year, &tr.TrackNumber, &tr.DiscNumber, &tr.Duration, &tr.Size, &tr.BitRate,
		&tr.Suffix, &tr.ContentType, &tr.SourceID, &srcType, &tr.Location,
		&tr.CoverPath, &embeddedCover, &hasCover, &tr.LyricsPath, &hasLyrics,
		&tr.ReplayGainTrack, &tr.ReplayGainAlbum, &addedAt, &modifiedAt, &lastPlayed, &playCount,
	)
	if err != nil {
		return model.Track{}, "", 0, err
	}
	tr.SourceType = model.SourceType(srcType)
	tr.EmbeddedCover = embeddedCover != 0
	tr.HasCover = hasCover != 0
	tr.HasLyrics = hasLyrics != 0
	tr.AddedAt = parseTime(addedAt)
	tr.ModifiedAt = parseTime(modifiedAt)
	return tr, lastPlayed, playCount, nil
}
