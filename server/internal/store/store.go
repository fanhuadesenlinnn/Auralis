package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"openmusic/server/internal/model"
)

var (
	ErrNotFound = errors.New("not found")
)

// Store defines the persistence contract implemented by both JSONStore and SQLiteStore.
type Store interface {
	Close() error

	// Sources
	ListSources() []model.Source
	GetSource(id string) (model.Source, error)
	SaveSource(src model.Source) (model.Source, error)
	DeleteSource(id string) error

	// Library
	ReplaceSourceTracks(sourceID string, tracks []model.Track) error
	ListTracks(q model.TrackQuery) []model.Track
	CountTracks(q model.TrackQuery) int
	GetTrack(id string) (model.Track, error)
	ListAlbums(query, artistID, sortBy string) []model.Album
	GetAlbum(id string) (model.Album, []model.Track, error)
	ListArtists(query string) []model.Artist
	GetArtist(id string) (model.Artist, []model.Album, []model.Track, error)
	Counts() (tracks, albums, artists, sources int)

	// Playlists
	ListPlaylists() []model.Playlist
	GetPlaylist(id string) (model.Playlist, []model.Track, error)
	CreatePlaylist(name, description string) (model.Playlist, error)
	UpdatePlaylist(id, name, description string) (model.Playlist, error)
	DeletePlaylist(id string) error
	AddTrackToPlaylist(playlistID, trackID string) (model.Playlist, error)
	RemoveTrackFromPlaylist(playlistID, trackID string) (model.Playlist, error)

	// Starring / Favorites
	StarTrack(username, trackID string) error
	UnstarTrack(username, trackID string) error
	ListStarredTracks(username string) []model.Track
	IsTrackStarred(username, trackID string) bool

	// Play History / Scrobbling
	RecordPlay(username, trackID string, playedAt time.Time) error
	ListRecentTracks(username string, limit int) []model.Track
	ListFrequentTracks(username string, limit int) []model.Track
	ListPlayHistory(username string, limit int) []model.PlayEvent

	// Users (RBAC)
	ListUsers() []model.User
	GetUser(username string) (model.User, error)
	SaveUser(u model.User) (model.User, error)
	DeleteUser(username string) error
}

type libraryFile struct {
	Tracks    []model.Track `json:"tracks"`
	UpdatedAt time.Time     `json:"updatedAt"`
}

type sourcesFile struct {
	Sources []model.Source `json:"sources"`
}

type playlistsFile struct {
	Playlists []model.Playlist `json:"playlists"`
}

type starredFile struct {
	Items []starredRecord `json:"items"`
}

type starredRecord struct {
	Username  string    `json:"username"`
	TrackID   string    `json:"trackId"`
	StarredAt time.Time `json:"starredAt"`
}

type historyFile struct {
	Events []model.PlayEvent `json:"events"`
}

type usersFile struct {
	Users []model.User `json:"users"`
}

// JSONStore is a thread-safe, atomically persisted JSON file store.
type JSONStore struct {
	mu        sync.RWMutex
	dataDir   string
	sources   map[string]model.Source
	tracks    map[string]model.Track
	playlists map[string]model.Playlist
	starred   map[string]map[string]time.Time // username -> trackID -> starredAt
	history   []model.PlayEvent
	users     map[string]model.User
}

// NewJSONStore initializes the store directory and loads persisted files.
func NewJSONStore(dataDir string) (*JSONStore, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	s := &JSONStore{
		dataDir:   dataDir,
		sources:   make(map[string]model.Source),
		tracks:    make(map[string]model.Track),
		playlists: make(map[string]model.Playlist),
		starred:   make(map[string]map[string]time.Time),
		users:     make(map[string]model.User),
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *JSONStore) Close() error { return nil }

func (s *JSONStore) load() error {
	var sf sourcesFile
	if err := readJSON(filepath.Join(s.dataDir, "sources.json"), &sf); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		for _, src := range sf.Sources {
			s.sources[src.ID] = src
		}
	}
	var lf libraryFile
	if err := readJSON(filepath.Join(s.dataDir, "library.json"), &lf); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		for _, tr := range lf.Tracks {
			s.tracks[tr.ID] = tr
		}
	}
	var pf playlistsFile
	if err := readJSON(filepath.Join(s.dataDir, "playlists.json"), &pf); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		for _, pl := range pf.Playlists {
			s.playlists[pl.ID] = pl
		}
	}
	var stf starredFile
	if err := readJSON(filepath.Join(s.dataDir, "starred.json"), &stf); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		for _, rec := range stf.Items {
			u := normalizeUser(rec.Username)
			if s.starred[u] == nil {
				s.starred[u] = make(map[string]time.Time)
			}
			s.starred[u][rec.TrackID] = rec.StarredAt
		}
	}
	var hf historyFile
	if err := readJSON(filepath.Join(s.dataDir, "history.json"), &hf); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		s.history = hf.Events
	}
	var uf usersFile
	if err := readJSON(filepath.Join(s.dataDir, "users.json"), &uf); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		for _, u := range uf.Users {
			s.users[strings.ToLower(u.Username)] = u
		}
	}
	return nil
}

func (s *JSONStore) saveSourcesLocked() error {
	list := make([]model.Source, 0, len(s.sources))
	for _, src := range s.sources {
		list = append(list, src)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].CreatedAt.Before(list[j].CreatedAt)
	})
	return writeJSONAtomic(filepath.Join(s.dataDir, "sources.json"), sourcesFile{Sources: list}, 0o600)
}

func (s *JSONStore) saveLibraryLocked() error {
	list := make([]model.Track, 0, len(s.tracks))
	for _, tr := range s.tracks {
		list = append(list, tr)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].ID < list[j].ID
	})
	return writeJSONAtomic(filepath.Join(s.dataDir, "library.json"), libraryFile{
		Tracks:    list,
		UpdatedAt: time.Now(),
	}, 0o644)
}

func (s *JSONStore) savePlaylistsLocked() error {
	list := make([]model.Playlist, 0, len(s.playlists))
	for _, pl := range s.playlists {
		list = append(list, pl)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].CreatedAt.Before(list[j].CreatedAt)
	})
	return writeJSONAtomic(filepath.Join(s.dataDir, "playlists.json"), playlistsFile{Playlists: list}, 0o644)
}

func (s *JSONStore) saveStarredLocked() error {
	var items []starredRecord
	for u, m := range s.starred {
		for tid, ts := range m {
			items = append(items, starredRecord{Username: u, TrackID: tid, StarredAt: ts})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].StarredAt.After(items[j].StarredAt)
	})
	return writeJSONAtomic(filepath.Join(s.dataDir, "starred.json"), starredFile{Items: items}, 0o644)
}

func (s *JSONStore) saveHistoryLocked() error {
	return writeJSONAtomic(filepath.Join(s.dataDir, "history.json"), historyFile{Events: s.history}, 0o644)
}

func (s *JSONStore) saveUsersLocked() error {
	list := make([]model.User, 0, len(s.users))
	for _, u := range s.users {
		list = append(list, u)
	}
	sort.Slice(list, func(i, j int) bool {
		return strings.ToLower(list[i].Username) < strings.ToLower(list[j].Username)
	})
	return writeJSONAtomic(filepath.Join(s.dataDir, "users.json"), usersFile{Users: list}, 0o600)
}

func normalizeUser(username string) string {
	u := strings.ToLower(strings.TrimSpace(username))
	if u == "" {
		return "admin"
	}
	return u
}

// ListSources returns all sources ordered by type and name.
func (s *JSONStore) ListSources() []model.Source {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.Source, 0, len(s.sources))
	for _, src := range s.sources {
		out = append(out, src)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func (s *JSONStore) GetSource(id string) (model.Source, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	src, ok := s.sources[id]
	if !ok {
		return model.Source{}, ErrNotFound
	}
	return src, nil
}

func (s *JSONStore) SaveSource(src model.Source) (model.Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if src.ID == "" {
		src.ID = "src-" + randID(6)
		src.CreatedAt = now
	} else if existing, ok := s.sources[src.ID]; ok {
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
	src.HasPassword = src.Password != ""
	src.UpdatedAt = now
	s.sources[src.ID] = src
	if err := s.saveSourcesLocked(); err != nil {
		return model.Source{}, err
	}
	return src, nil
}

func (s *JSONStore) DeleteSource(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sources[id]; !ok {
		return ErrNotFound
	}
	delete(s.sources, id)
	for tid, tr := range s.tracks {
		if tr.SourceID == id {
			delete(s.tracks, tid)
		}
	}
	if err := s.saveSourcesLocked(); err != nil {
		return err
	}
	return s.saveLibraryLocked()
}

func (s *JSONStore) ReplaceSourceTracks(sourceID string, tracks []model.Track) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for tid, tr := range s.tracks {
		if tr.SourceID == sourceID {
			delete(s.tracks, tid)
		}
	}
	for _, tr := range tracks {
		s.tracks[tr.ID] = tr
	}
	if src, ok := s.sources[sourceID]; ok {
		now := time.Now()
		src.LastScanAt = &now
		src.TrackCount = len(tracks)
		src.UpdatedAt = now
		s.sources[sourceID] = src
		if err := s.saveSourcesLocked(); err != nil {
			return err
		}
	}
	return s.saveLibraryLocked()
}

func (s *JSONStore) ListTracks(q model.TrackQuery) []model.Track {
	s.mu.RLock()
	defer s.mu.RUnlock()
	needle := strings.ToLower(strings.TrimSpace(q.Query))
	var out []model.Track
	for _, tr := range s.tracks {
		if q.AlbumID != "" && tr.AlbumID != q.AlbumID {
			continue
		}
		if q.ArtistID != "" && tr.ArtistID != q.ArtistID {
			continue
		}
		if q.SourceID != "" && tr.SourceID != q.SourceID {
			continue
		}
		if needle != "" {
			if !strings.Contains(strings.ToLower(tr.Title), needle) &&
				!strings.Contains(strings.ToLower(tr.Artist), needle) &&
				!strings.Contains(strings.ToLower(tr.Album), needle) &&
				!strings.Contains(strings.ToLower(tr.Genre), needle) {
				continue
			}
		}
		out = append(out, tr)
	}

	sort.Slice(out, func(i, j int) bool {
		switch q.Sort {
		case "newest":
			return out[i].ModifiedAt.After(out[j].ModifiedAt)
		case "artist":
			if out[i].Artist != out[j].Artist {
				return strings.ToLower(out[i].Artist) < strings.ToLower(out[j].Artist)
			}
			return out[i].TrackNumber < out[j].TrackNumber
		case "album":
			if out[i].Album != out[j].Album {
				return strings.ToLower(out[i].Album) < strings.ToLower(out[j].Album)
			}
			return out[i].TrackNumber < out[j].TrackNumber
		case "title":
			return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title)
		default:
			if out[i].Album == out[j].Album && out[i].TrackNumber != out[j].TrackNumber {
				return out[i].TrackNumber < out[j].TrackNumber
			}
			return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title)
		}
	})

	if q.Offset > 0 {
		if q.Offset >= len(out) {
			return []model.Track{}
		}
		out = out[q.Offset:]
	}
	if q.Limit > 0 && q.Limit < len(out) {
		out = out[:q.Limit]
	}
	return out
}

func (s *JSONStore) CountTracks(q model.TrackQuery) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	needle := strings.ToLower(strings.TrimSpace(q.Query))
	count := 0
	for _, tr := range s.tracks {
		if q.AlbumID != "" && tr.AlbumID != q.AlbumID {
			continue
		}
		if q.ArtistID != "" && tr.ArtistID != q.ArtistID {
			continue
		}
		if q.SourceID != "" && tr.SourceID != q.SourceID {
			continue
		}
		if needle != "" {
			if !strings.Contains(strings.ToLower(tr.Title), needle) &&
				!strings.Contains(strings.ToLower(tr.Artist), needle) &&
				!strings.Contains(strings.ToLower(tr.Album), needle) &&
				!strings.Contains(strings.ToLower(tr.Genre), needle) {
				continue
			}
		}
		count++
	}
	return count
}

func (s *JSONStore) GetTrack(id string) (model.Track, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tr, ok := s.tracks[id]
	if !ok {
		return model.Track{}, ErrNotFound
	}
	return tr, nil
}

func (s *JSONStore) ListAlbums(query, artistID, sortBy string) []model.Album {
	s.mu.RLock()
	defer s.mu.RUnlock()
	albums := s.aggregateAlbumsLocked(query, artistID)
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

func (s *JSONStore) GetAlbum(id string) (model.Album, []model.Track, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var tracks []model.Track
	for _, tr := range s.tracks {
		if tr.AlbumID == id {
			tracks = append(tracks, tr)
		}
	}
	if len(tracks) == 0 {
		return model.Album{}, nil, ErrNotFound
	}
	sort.Slice(tracks, func(i, j int) bool {
		if tracks[i].DiscNumber != tracks[j].DiscNumber {
			return tracks[i].DiscNumber < tracks[j].DiscNumber
		}
		if tracks[i].TrackNumber != tracks[j].TrackNumber {
			return tracks[i].TrackNumber < tracks[j].TrackNumber
		}
		return tracks[i].Title < tracks[j].Title
	})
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

func (s *JSONStore) ListArtists(query string) []model.Artist {
	s.mu.RLock()
	defer s.mu.RUnlock()
	needle := strings.ToLower(strings.TrimSpace(query))
	artistMap := make(map[string]*model.Artist)
	albumSeen := make(map[string]map[string]bool)

	for _, tr := range s.tracks {
		if needle != "" && !strings.Contains(strings.ToLower(tr.Artist), needle) {
			continue
		}
		ar, ok := artistMap[tr.ArtistID]
		if !ok {
			ar = &model.Artist{
				ID:      tr.ArtistID,
				Name:    tr.Artist,
				CoverID: tr.ID,
			}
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

func (s *JSONStore) GetArtist(id string) (model.Artist, []model.Album, []model.Track, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var tracks []model.Track
	for _, tr := range s.tracks {
		if tr.ArtistID == id {
			tracks = append(tracks, tr)
		}
	}
	if len(tracks) == 0 {
		return model.Artist{}, nil, nil, ErrNotFound
	}
	albums := s.aggregateAlbumsLocked("", id)
	sort.Slice(albums, func(i, j int) bool {
		return strings.ToLower(albums[i].Name) < strings.ToLower(albums[j].Name)
	})
	sort.Slice(tracks, func(i, j int) bool {
		return strings.ToLower(tracks[i].Title) < strings.ToLower(tracks[j].Title)
	})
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

func (s *JSONStore) Counts() (tracks, albums, artists, sources int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	alSet := make(map[string]bool)
	arSet := make(map[string]bool)
	for _, tr := range s.tracks {
		alSet[tr.AlbumID] = true
		arSet[tr.ArtistID] = true
	}
	return len(s.tracks), len(alSet), len(arSet), len(s.sources)
}

func (s *JSONStore) ListPlaylists() []model.Playlist {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.Playlist, 0, len(s.playlists))
	for _, pl := range s.playlists {
		validCount := 0
		coverID := ""
		for _, tid := range pl.TrackIDs {
			if _, exists := s.tracks[tid]; exists {
				if coverID == "" {
					coverID = tid
				}
				validCount++
			}
		}
		pl.TrackCount = validCount
		pl.CoverID = coverID
		out = append(out, pl)
	}
	sort.Slice(out, func(i, j int) bool {
		return plTimeAfter(out[i], out[j])
	})
	return out
}

func plTimeAfter(a, b model.Playlist) bool {
	return a.UpdatedAt.After(b.UpdatedAt)
}

func (s *JSONStore) GetPlaylist(id string) (model.Playlist, []model.Track, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	pl, ok := s.playlists[id]
	if !ok {
		return model.Playlist{}, nil, ErrNotFound
	}
	tracks := make([]model.Track, 0, len(pl.TrackIDs))
	for _, tid := range pl.TrackIDs {
		if tr, exists := s.tracks[tid]; exists {
			tracks = append(tracks, tr)
		}
	}
	pl.TrackCount = len(tracks)
	if len(tracks) > 0 {
		pl.CoverID = tracks[0].ID
	}
	return pl, tracks, nil
}

func (s *JSONStore) CreatePlaylist(name, description string) (model.Playlist, error) {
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
	s.playlists[pl.ID] = pl
	if err := s.savePlaylistsLocked(); err != nil {
		return model.Playlist{}, err
	}
	return pl, nil
}

func (s *JSONStore) UpdatePlaylist(id, name, description string) (model.Playlist, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pl, ok := s.playlists[id]
	if !ok {
		return model.Playlist{}, ErrNotFound
	}
	if strings.TrimSpace(name) != "" {
		pl.Name = strings.TrimSpace(name)
	}
	pl.Description = strings.TrimSpace(description)
	pl.TrackCount = len(pl.TrackIDs)
	pl.UpdatedAt = time.Now()
	s.playlists[id] = pl
	if err := s.savePlaylistsLocked(); err != nil {
		return model.Playlist{}, err
	}
	return pl, nil
}

func (s *JSONStore) DeletePlaylist(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.playlists[id]; !ok {
		return ErrNotFound
	}
	delete(s.playlists, id)
	return s.savePlaylistsLocked()
}

func (s *JSONStore) AddTrackToPlaylist(playlistID, trackID string) (model.Playlist, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pl, ok := s.playlists[playlistID]
	if !ok {
		return model.Playlist{}, ErrNotFound
	}
	if _, exists := s.tracks[trackID]; !exists {
		return model.Playlist{}, ErrNotFound
	}
	for _, existing := range pl.TrackIDs {
		if existing == trackID {
			pl.TrackCount = len(pl.TrackIDs)
			return pl, nil
		}
	}
	pl.TrackIDs = append(pl.TrackIDs, trackID)
	pl.TrackCount = len(pl.TrackIDs)
	if pl.CoverID == "" {
		pl.CoverID = trackID
	}
	pl.UpdatedAt = time.Now()
	s.playlists[playlistID] = pl
	if err := s.savePlaylistsLocked(); err != nil {
		return model.Playlist{}, err
	}
	return pl, nil
}

func (s *JSONStore) RemoveTrackFromPlaylist(playlistID, trackID string) (model.Playlist, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pl, ok := s.playlists[playlistID]
	if !ok {
		return model.Playlist{}, ErrNotFound
	}
	filtered := make([]string, 0, len(pl.TrackIDs))
	for _, existing := range pl.TrackIDs {
		if existing != trackID {
			filtered = append(filtered, existing)
		}
	}
	pl.TrackIDs = filtered
	pl.TrackCount = len(filtered)
	if len(filtered) > 0 {
		pl.CoverID = filtered[0]
	} else {
		pl.CoverID = ""
	}
	pl.UpdatedAt = time.Now()
	s.playlists[playlistID] = pl
	if err := s.savePlaylistsLocked(); err != nil {
		return model.Playlist{}, err
	}
	return pl, nil
}

// --- Starring / Favorites ---

func (s *JSONStore) StarTrack(username, trackID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.tracks[trackID]; !exists {
		return ErrNotFound
	}
	u := normalizeUser(username)
	if s.starred[u] == nil {
		s.starred[u] = make(map[string]time.Time)
	}
	s.starred[u][trackID] = time.Now()
	return s.saveStarredLocked()
}

func (s *JSONStore) UnstarTrack(username, trackID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := normalizeUser(username)
	if m := s.starred[u]; m != nil {
		delete(m, trackID)
	}
	return s.saveStarredLocked()
}

func (s *JSONStore) IsTrackStarred(username, trackID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u := normalizeUser(username)
	if m := s.starred[u]; m != nil {
		_, ok := m[trackID]
		return ok
	}
	return false
}

func (s *JSONStore) ListStarredTracks(username string) []model.Track {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u := normalizeUser(username)
	m := s.starred[u]
	if len(m) == 0 {
		return []model.Track{}
	}
	type pair struct {
		tr model.Track
		ts time.Time
	}
	var pairs []pair
	for tid, ts := range m {
		if tr, ok := s.tracks[tid]; ok {
			t := ts
			tr.Starred = true
			tr.StarredAt = &t
			pairs = append(pairs, pair{tr: tr, ts: ts})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		return pairs[i].ts.After(pairs[j].ts)
	})
	out := make([]model.Track, len(pairs))
	for i, p := range pairs {
		out[i] = p.tr
	}
	return out
}

// --- Play History / Scrobbling ---

func (s *JSONStore) RecordPlay(username, trackID string, playedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.tracks[trackID]; !exists {
		return ErrNotFound
	}
	if playedAt.IsZero() {
		playedAt = time.Now()
	}
	ev := model.PlayEvent{
		ID:       "ev-" + randID(6),
		TrackID:  trackID,
		Username: normalizeUser(username),
		PlayedAt: playedAt,
	}
	s.history = append(s.history, ev)
	// Keep at most 10,000 recent events in JSON mode
	if len(s.history) > 10000 {
		s.history = s.history[len(s.history)-10000:]
	}
	return s.saveHistoryLocked()
}

func (s *JSONStore) ListPlayHistory(username string, limit int) []model.PlayEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 {
		limit = 50
	}
	u := normalizeUser(username)
	var out []model.PlayEvent
	for i := len(s.history) - 1; i >= 0 && len(out) < limit; i-- {
		if s.history[i].Username == u {
			out = append(out, s.history[i])
		}
	}
	return out
}

func (s *JSONStore) ListRecentTracks(username string, limit int) []model.Track {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 {
		limit = 25
	}
	u := normalizeUser(username)
	seen := make(map[string]bool)
	counts := make(map[string]int)
	for _, ev := range s.history {
		if ev.Username == u {
			counts[ev.TrackID]++
		}
	}
	var out []model.Track
	for i := len(s.history) - 1; i >= 0 && len(out) < limit; i-- {
		ev := s.history[i]
		if ev.Username != u || seen[ev.TrackID] {
			continue
		}
		if tr, ok := s.tracks[ev.TrackID]; ok {
			seen[ev.TrackID] = true
			t := ev.PlayedAt
			tr.LastPlayedAt = &t
			tr.PlayCount = counts[ev.TrackID]
			out = append(out, tr)
		}
	}
	return out
}

func (s *JSONStore) ListFrequentTracks(username string, limit int) []model.Track {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 {
		limit = 25
	}
	u := normalizeUser(username)
	type stat struct {
		count int
		last  time.Time
	}
	stats := make(map[string]*stat)
	for _, ev := range s.history {
		if ev.Username != u {
			continue
		}
		st, ok := stats[ev.TrackID]
		if !ok {
			st = &stat{}
			stats[ev.TrackID] = st
		}
		st.count++
		if ev.PlayedAt.After(st.last) {
			st.last = ev.PlayedAt
		}
	}
	var out []model.Track
	for tid, st := range stats {
		if tr, ok := s.tracks[tid]; ok {
			t := st.last
			tr.PlayCount = st.count
			tr.LastPlayedAt = &t
			out = append(out, tr)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PlayCount != out[j].PlayCount {
			return out[i].PlayCount > out[j].PlayCount
		}
		return out[i].LastPlayedAt.After(*out[j].LastPlayedAt)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// --- Users (RBAC) ---

func (s *JSONStore) ListUsers() []model.User {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.User, 0, len(s.users))
	for _, u := range s.users {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Username) < strings.ToLower(out[j].Username)
	})
	return out
}

func (s *JSONStore) GetUser(username string) (model.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.users[strings.ToLower(strings.TrimSpace(username))]
	if !ok {
		return model.User{}, ErrNotFound
	}
	return u, nil
}

func (s *JSONStore) SaveUser(u model.User) (model.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := strings.ToLower(strings.TrimSpace(u.Username))
	if key == "" {
		return model.User{}, errors.New("username required")
	}
	now := time.Now()
	if existing, ok := s.users[key]; ok {
		if u.CreatedAt.IsZero() {
			u.CreatedAt = existing.CreatedAt
		}
		if u.Password == "" {
			u.Password = existing.Password
		}
	} else if u.CreatedAt.IsZero() {
		u.CreatedAt = now
	}
	if u.Role != model.RoleAdmin && u.Role != model.RoleListener {
		u.Role = model.RoleListener
	}
	u.Username = strings.TrimSpace(u.Username)
	u.UpdatedAt = now
	s.users[key] = u
	if err := s.saveUsersLocked(); err != nil {
		return model.User{}, err
	}
	return u, nil
}

func (s *JSONStore) DeleteUser(username string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := strings.ToLower(strings.TrimSpace(username))
	if _, ok := s.users[key]; !ok {
		return ErrNotFound
	}
	delete(s.users, key)
	return s.saveUsersLocked()
}

func (s *JSONStore) aggregateAlbumsLocked(query, artistID string) []model.Album {
	needle := strings.ToLower(strings.TrimSpace(query))
	albumMap := make(map[string]*model.Album)
	for _, tr := range s.tracks {
		if artistID != "" && tr.ArtistID != artistID {
			continue
		}
		if needle != "" &&
			!strings.Contains(strings.ToLower(tr.Album), needle) &&
			!strings.Contains(strings.ToLower(tr.Artist), needle) {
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
	out := make([]model.Album, 0, len(albumMap))
	for _, al := range albumMap {
		out = append(out, *al)
	}
	return out
}

func readJSON(path string, dst any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

func writeJSONAtomic(path string, v any, perm os.FileMode) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func randID(numBytes int) string {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format("150405000")))
	}
	return hex.EncodeToString(b)
}
