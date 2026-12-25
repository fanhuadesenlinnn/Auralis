package store

import (
	"archive/zip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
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
	SyncSourceTracks(sourceID string, tracks []model.Track) error
	UpsertTrack(tr model.Track) error
	SetTrackAudioLocked(trackID string, locked bool) error
	SaveTrackOverride(ov model.TrackOverride) (model.Track, error)
	DeleteTrack(id string) error
	ListTracks(q model.TrackQuery) []model.Track
	CountTracks(q model.TrackQuery) int
	GetTrack(id string) (model.Track, error)
	ListDuplicateTracks() [][]model.Track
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
	AddTrackSnapshotToPlaylist(playlistID string, snap model.TrackSnapshot) (model.Playlist, error)
	RemoveTrackFromPlaylist(playlistID, trackID string) (model.Playlist, error)
	ReorderPlaylistTracks(playlistID string, trackIDs []string) (model.Playlist, error)
	RebindTrackReferences(oldTrackID, oldCanonicalKey string, newTrack model.Track) error
	RebindMissingPlaylistTracks(playlistID string) (int, error)
	RebindMissingPlaylistTracksForIDs(playlistID string, trackIDs map[string]bool) (int, error)
	UpdatePlaylistTrackSnapshot(playlistID, trackID, title, artist, album string) (model.Playlist, model.Track, error)
	LinkPlaylistTrackToExisting(playlistID, oldTrackID, targetTrackID string) (model.Playlist, error)

	// Starring / Favorites
	StarTrack(username, trackID string) error
	StarTrackSnapshot(username string, snap model.TrackSnapshot) error
	UnstarTrack(username, trackID string) error
	ListStarredTracks(username string) []model.Track
	IsTrackStarred(username, trackID string) bool

	// Play History / Scrobbling & Stats
	RecordPlay(username, trackID string, playedAt time.Time) error
	RecordPlaySnapshot(username string, snap model.TrackSnapshot, playedAt time.Time) error
	ListRecentTracks(username string, limit int) []model.Track
	ListFrequentTracks(username string, limit int) []model.Track
	ListPlayHistory(username string, limit int) []model.PlayEvent
	GetListeningStats(username, rangeKey string) model.ListeningStats

	// Download Jobs
	SaveDownloadJob(job model.DownloadJob) (model.DownloadJob, error)
	ListDownloadJobs(limit int) []model.DownloadJob
	ListPendingDownloadJobs() []model.DownloadJob
	CountDownloadJobsByStatus() model.DownloadJobSummary
	GetDownloadJob(id string) (model.DownloadJob, error)
	DeleteDownloadJob(id string) error
	ClearDownloadJobs(scope string) (int, error)

	// Users (RBAC)
	ListUsers() []model.User
	GetUser(username string) (model.User, error)
	SaveUser(u model.User) (model.User, error)
	DeleteUser(username string) error

	// Upgrade Safety & Rollback Backups
	SaveUpgradeBackup(b model.UpgradeBackup) error
	GetUpgradeBackup(id string) (model.UpgradeBackup, bool)
	GetLatestUpgradeBackupForTrack(trackID string) (model.UpgradeBackup, bool)
	ListUpgradeBackups(limit int) []model.UpgradeBackup
	MarkUpgradeBackupRestored(id string) error
	DeleteUpgradeBackup(id string) error
	PruneUpgradeBackups(maxAge time.Duration, maxBytes int64) (removedFiles []string, err error)
	GetUpgradeSafetyConfig() model.UpgradeSafetyConfig
	SetUpgradeSafetyConfig(cfg model.UpgradeSafetyConfig) error

	// Metadata flags & Backup
	GetMeta(key string) (string, bool)
	SetMeta(key, value string) error
	SaveArtistAlias(alias, canonical, source string) error
	LookupArtistAlias(alias string) (string, bool)
	BackupToFile(dstPath string) error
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
	Username  string              `json:"username"`
	TrackID   string              `json:"trackId"`
	StarredAt time.Time           `json:"starredAt"`
	Snapshot  model.TrackSnapshot `json:"snapshot,omitempty"`
}

type starredEntry struct {
	StarredAt time.Time
	Snapshot  model.TrackSnapshot
}

type historyFile struct {
	Events []model.PlayEvent `json:"events"`
}

type usersFile struct {
	Users []model.User `json:"users"`
}

type overridesFile struct {
	Overrides []model.TrackOverride `json:"overrides"`
}

type downloadJobsFile struct {
	Jobs []model.DownloadJob `json:"jobs"`
}

type upgradeBackupsFile struct {
	Items []model.UpgradeBackup `json:"items"`
}

const upgradeSafetyConfigMetaKey = "upgrade_safety_config"

// DefaultUpgradeSafetyConfig returns the default lossless upgrade safety gate & backup policy.
func DefaultUpgradeSafetyConfig() model.UpgradeSafetyConfig {
	return model.UpgradeSafetyConfig{
		FingerprintGate:     true,
		SpectralGate:        true,
		DefectGate:          true,
		BackupEnabled:       true,
		BackupRetentionDays: 14,
		BackupMaxMB:         2048,
	}
}

func decodeUpgradeSafetyConfig(raw string, ok bool) model.UpgradeSafetyConfig {
	cfg := DefaultUpgradeSafetyConfig()
	if !ok || strings.TrimSpace(raw) == "" {
		return cfg
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return DefaultUpgradeSafetyConfig()
	}
	if cfg.BackupRetentionDays < 0 {
		cfg.BackupRetentionDays = 0
	}
	if cfg.BackupMaxMB < 0 {
		cfg.BackupMaxMB = 0
	}
	return cfg
}

// JSONStore is a thread-safe, atomically persisted JSON file store.
type JSONStore struct {
	mu             sync.RWMutex
	dataDir        string
	sources        map[string]model.Source
	tracks         map[string]model.Track
	overrides      map[string]model.TrackOverride
	playlists      map[string]model.Playlist
	starred        map[string]map[string]starredEntry // username -> trackID -> starredEntry
	history        []model.PlayEvent
	users          map[string]model.User
	downloadJobs   map[string]model.DownloadJob
	upgradeBackups map[string]model.UpgradeBackup
	meta           map[string]string
}

// NewJSONStore initializes the store directory and loads persisted files.
func NewJSONStore(dataDir string) (*JSONStore, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	s := &JSONStore{
		dataDir:        dataDir,
		sources:        make(map[string]model.Source),
		tracks:         make(map[string]model.Track),
		overrides:      make(map[string]model.TrackOverride),
		playlists:      make(map[string]model.Playlist),
		starred:        make(map[string]map[string]starredEntry),
		users:          make(map[string]model.User),
		downloadJobs:   make(map[string]model.DownloadJob),
		upgradeBackups: make(map[string]model.UpgradeBackup),
		meta:           make(map[string]string),
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *JSONStore) Close() error { return nil }

func (s *JSONStore) load() error {
	var mf map[string]string
	if err := readJSON(filepath.Join(s.dataDir, "meta.json"), &mf); err == nil && mf != nil {
		for k, v := range mf {
			s.meta[k] = v
		}
	}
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
			if tr.CanonicalKey == "" {
				tr.CanonicalKey = CanonicalTrackKey(tr.Artist, tr.Title)
			}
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
			if pl.TrackSnapshots == nil {
				pl.TrackSnapshots = make(map[string]model.TrackSnapshot)
			}
			for _, tid := range pl.TrackIDs {
				if _, hasSnap := pl.TrackSnapshots[tid]; !hasSnap {
					if tr, ok := s.tracks[tid]; ok {
						pl.TrackSnapshots[tid] = SnapshotFromTrack(tr)
					}
				}
			}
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
				s.starred[u] = make(map[string]starredEntry)
			}
			snap := rec.Snapshot
			if snap.TrackID == "" {
				snap.TrackID = rec.TrackID
			}
			if snap.Title == "" {
				if tr, ok := s.tracks[rec.TrackID]; ok {
					snap = SnapshotFromTrack(tr)
				}
			}
			snap = NormalizeSnapshot(snap)
			s.starred[u][rec.TrackID] = starredEntry{StarredAt: rec.StarredAt, Snapshot: snap}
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
	var of overridesFile
	if err := readJSON(filepath.Join(s.dataDir, "overrides.json"), &of); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		for _, ov := range of.Overrides {
			s.overrides[ov.TrackID] = ov
			if tr, ok := s.tracks[ov.TrackID]; ok {
				ApplyTrackOverride(&tr, ov)
				s.tracks[ov.TrackID] = tr
			}
		}
	}
	var df downloadJobsFile
	if err := readJSON(filepath.Join(s.dataDir, "download_jobs.json"), &df); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		for _, job := range df.Jobs {
			s.downloadJobs[job.ID] = job
		}
	}
	var ubf upgradeBackupsFile
	if err := readJSON(filepath.Join(s.dataDir, "upgrade_backups.json"), &ubf); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		for _, b := range ubf.Items {
			s.upgradeBackups[b.ID] = b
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
		for tid, entry := range m {
			items = append(items, starredRecord{Username: u, TrackID: tid, StarredAt: entry.StarredAt, Snapshot: entry.Snapshot})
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

func (s *JSONStore) saveOverridesLocked() error {
	list := make([]model.TrackOverride, 0, len(s.overrides))
	for _, ov := range s.overrides {
		list = append(list, ov)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].TrackID < list[j].TrackID
	})
	return writeJSONAtomic(filepath.Join(s.dataDir, "overrides.json"), overridesFile{Overrides: list}, 0o644)
}

func (s *JSONStore) saveDownloadJobsLocked() error {
	list := make([]model.DownloadJob, 0, len(s.downloadJobs))
	for _, job := range s.downloadJobs {
		list = append(list, job)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].CreatedAt.After(list[j].CreatedAt)
	})
	return writeJSONAtomic(filepath.Join(s.dataDir, "download_jobs.json"), downloadJobsFile{Jobs: list}, 0o644)
}

func (s *JSONStore) saveUpgradeBackupsLocked() error {
	list := make([]model.UpgradeBackup, 0, len(s.upgradeBackups))
	for _, b := range s.upgradeBackups {
		list = append(list, b)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].CreatedAt.After(list[j].CreatedAt)
	})
	return writeJSONAtomic(filepath.Join(s.dataDir, "upgrade_backups.json"), upgradeBackupsFile{Items: list}, 0o644)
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
	lockedByID := make(map[string]bool)
	lockedByLoc := make(map[string]bool)
	for tid, tr := range s.tracks {
		if tr.SourceID == sourceID {
			if tr.AudioLocked {
				lockedByID[tid] = true
				if tr.Location != "" {
					lockedByLoc[tr.Location] = true
				}
			}
			delete(s.tracks, tid)
		}
	}
	for _, tr := range tracks {
		if lockedByID[tr.ID] || (tr.Location != "" && lockedByLoc[tr.Location]) {
			tr.AudioLocked = true
		}
		if ov, hasOv := s.overrides[tr.ID]; hasOv {
			ApplyTrackOverride(&tr, ov)
		}
		if tr.CanonicalKey == "" {
			tr.CanonicalKey = CanonicalTrackKey(tr.Artist, tr.Title)
		}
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

func (s *JSONStore) SyncSourceTracks(sourceID string, tracks []model.Track) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	existingAddedAt := make(map[string]time.Time)
	lockedByID := make(map[string]bool)
	lockedByLoc := make(map[string]bool)
	for tid, tr := range s.tracks {
		if tr.SourceID == sourceID {
			existingAddedAt[tid] = tr.AddedAt
			if tr.AudioLocked {
				lockedByID[tid] = true
				if tr.Location != "" {
					lockedByLoc[tr.Location] = true
				}
			}
		}
	}
	incomingIDs := make(map[string]bool, len(tracks))
	for _, tr := range tracks {
		incomingIDs[tr.ID] = true
		if prevAdded, ok := existingAddedAt[tr.ID]; ok && !prevAdded.IsZero() {
			tr.AddedAt = prevAdded
		}
		if lockedByID[tr.ID] || (tr.Location != "" && lockedByLoc[tr.Location]) {
			tr.AudioLocked = true
		}
		if ov, hasOv := s.overrides[tr.ID]; hasOv {
			ApplyTrackOverride(&tr, ov)
		}
		if tr.CanonicalKey == "" {
			tr.CanonicalKey = CanonicalTrackKey(tr.Artist, tr.Title)
		}
		s.tracks[tr.ID] = tr
	}
	for tid := range existingAddedAt {
		if !incomingIDs[tid] {
			delete(s.tracks, tid)
		}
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

func (s *JSONStore) UpsertTrack(tr model.Track) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if prev, ok := s.tracks[tr.ID]; ok {
		if !prev.AddedAt.IsZero() && tr.AddedAt.IsZero() {
			tr.AddedAt = prev.AddedAt
		}
		if prev.AudioLocked {
			tr.AudioLocked = true
		}
	} else if !tr.AudioLocked && tr.Location != "" {
		for _, existing := range s.tracks {
			if existing.SourceID == tr.SourceID && existing.Location == tr.Location && existing.AudioLocked {
				tr.AudioLocked = true
				break
			}
		}
	}
	if ov, hasOv := s.overrides[tr.ID]; hasOv {
		ApplyTrackOverride(&tr, ov)
	}
	if tr.CanonicalKey == "" {
		tr.CanonicalKey = CanonicalTrackKey(tr.Artist, tr.Title)
	}
	s.tracks[tr.ID] = tr
	if src, ok := s.sources[tr.SourceID]; ok {
		count := 0
		for _, item := range s.tracks {
			if item.SourceID == tr.SourceID {
				count++
			}
		}
		now := time.Now()
		src.TrackCount = count
		src.UpdatedAt = now
		s.sources[tr.SourceID] = src
		if err := s.saveSourcesLocked(); err != nil {
			return err
		}
	}
	return s.saveLibraryLocked()
}

func (s *JSONStore) SetTrackAudioLocked(trackID string, locked bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tr, ok := s.tracks[trackID]
	if !ok {
		return ErrNotFound
	}
	tr.AudioLocked = locked
	s.tracks[trackID] = tr
	return s.saveLibraryLocked()
}

func (s *JSONStore) SaveTrackOverride(ov model.TrackOverride) (model.Track, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tr, ok := s.tracks[ov.TrackID]
	if !ok {
		return model.Track{}, ErrNotFound
	}
	ov.UpdatedAt = time.Now()
	merged := MergeTrackOverride(s.overrides[ov.TrackID], ov)
	s.overrides[ov.TrackID] = merged
	ApplyTrackOverride(&tr, merged)
	s.tracks[ov.TrackID] = tr
	if err := s.saveOverridesLocked(); err != nil {
		return model.Track{}, err
	}
	if err := s.saveLibraryLocked(); err != nil {
		return model.Track{}, err
	}
	return tr, nil
}

func (s *JSONStore) DeleteTrack(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tr, ok := s.tracks[id]
	if !ok {
		return ErrNotFound
	}
	delete(s.tracks, id)
	if _, hasOv := s.overrides[id]; hasOv {
		delete(s.overrides, id)
		_ = s.saveOverridesLocked()
	}
	if src, ok := s.sources[tr.SourceID]; ok {
		count := 0
		for _, item := range s.tracks {
			if item.SourceID == tr.SourceID {
				count++
			}
		}
		src.TrackCount = count
		src.UpdatedAt = time.Now()
		s.sources[tr.SourceID] = src
		_ = s.saveSourcesLocked()
	}
	return s.saveLibraryLocked()
}

func (s *JSONStore) ListDuplicateTracks() [][]model.Track {
	s.mu.RLock()
	defer s.mu.RUnlock()
	all := make([]model.Track, 0, len(s.tracks))
	for _, tr := range s.tracks {
		all = append(all, tr)
	}
	return buildDuplicateGroups(all)
}

func (s *JSONStore) resolveSnapshotLocked(trackID string, snap model.TrackSnapshot) (model.Track, bool) {
	if tr, ok := s.tracks[trackID]; ok {
		return tr, true
	}
	key := snap.CanonicalKey
	if key == "" {
		key = CanonicalTrackKey(snap.Artist, snap.Title)
	}
	if key != "" {
		var cands []model.Track
		for _, tr := range s.tracks {
			k := tr.CanonicalKey
			if k == "" {
				k = CanonicalTrackKey(tr.Artist, tr.Title)
			}
			if k == key {
				cands = append(cands, tr)
			}
		}
		if best, ok := PickBestTrack(cands, snap.Duration); ok {
			return best, true
		}
	}
	if snap.Title != "" {
		if snap.TrackID == "" {
			snap.TrackID = trackID
		}
		return SyntheticTrackFromSnapshot(snap), true
	}
	return model.Track{}, false
}

func (s *JSONStore) ListTracks(q model.TrackQuery) []model.Track {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tokens := TokenizeQuery(q.Query)
	var out []model.Track
	for _, tr := range s.tracks {
		if q.AlbumID != "" && tr.AlbumID != q.AlbumID {
			continue
		}
		if q.ArtistID != "" && !trackHasArtistID(tr, q.ArtistID) {
			continue
		}
		if q.SourceID != "" && tr.SourceID != q.SourceID {
			continue
		}
		if len(tokens) > 0 && !TrackMatchesTokens(tr, tokens) {
			continue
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
	tokens := TokenizeQuery(q.Query)
	count := 0
	for _, tr := range s.tracks {
		if q.AlbumID != "" && tr.AlbumID != q.AlbumID {
			continue
		}
		if q.ArtistID != "" && !trackHasArtistID(tr, q.ArtistID) {
			continue
		}
		if q.SourceID != "" && tr.SourceID != q.SourceID {
			continue
		}
		if len(tokens) > 0 && !TrackMatchesTokens(tr, tokens) {
			continue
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

func (s *JSONStore) ListArtists(query string) []model.Artist {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tokens := TokenizeQuery(query)
	artistMap := make(map[string]*model.Artist)
	albumSeen := make(map[string]map[string]bool)

	for _, tr := range s.tracks {
		for _, ref := range splitTrackArtists(tr) {
			if len(tokens) > 0 && !MatchesAllTokens(tokens, ref.Name) {
				continue
			}
			ar, ok := artistMap[ref.ID]
			if !ok {
				ar = &model.Artist{
					ID:      ref.ID,
					Name:    ref.Name,
					CoverID: tr.ID,
				}
				artistMap[ref.ID] = ar
				albumSeen[ref.ID] = make(map[string]bool)
			}
			ar.TrackCount++
			if tr.AlbumID != "" && tr.Album != "" && !albumSeen[ref.ID][tr.AlbumID] {
				albumSeen[ref.ID][tr.AlbumID] = true
				ar.AlbumCount++
			}
			if !ar.HasCover && tr.HasCover {
				ar.HasCover = true
				ar.CoverID = tr.ID
			}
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
	artistName := ""
	for _, tr := range s.tracks {
		if trackHasArtistID(tr, id) {
			tracks = append(tracks, tr)
			if artistName == "" {
				for _, ref := range splitTrackArtists(tr) {
					if ref.ID == id {
						artistName = ref.Name
						break
					}
				}
			}
		}
	}
	if len(tracks) == 0 {
		return model.Artist{}, nil, nil, ErrNotFound
	}
	if artistName == "" {
		artistName = tracks[0].Artist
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

func (s *JSONStore) Counts() (tracks, albums, artists, sources int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	alSet := make(map[string]bool)
	arSet := make(map[string]bool)
	for _, tr := range s.tracks {
		if tr.AlbumID != "" && tr.Album != "" {
			alSet[tr.AlbumID] = true
		}
		for _, ref := range splitTrackArtists(tr) {
			arSet[ref.ID] = true
		}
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
			snap := pl.TrackSnapshots[tid]
			if tr, exists := s.resolveSnapshotLocked(tid, snap); exists {
				if coverID == "" && !tr.Unavailable {
					coverID = tr.ID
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
	resolvedIDs := make([]string, 0, len(pl.TrackIDs))
	for _, tid := range pl.TrackIDs {
		snap := pl.TrackSnapshots[tid]
		if tr, exists := s.resolveSnapshotLocked(tid, snap); exists {
			tracks = append(tracks, tr)
			resolvedIDs = append(resolvedIDs, tr.ID)
		}
	}
	pl.TrackIDs = resolvedIDs
	pl.TrackCount = len(tracks)
	pl.CoverID = ""
	for _, tr := range tracks {
		if !tr.Unavailable {
			pl.CoverID = tr.ID
			break
		}
	}
	return pl, tracks, nil
}

func (s *JSONStore) CreatePlaylist(name, description string) (model.Playlist, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	pl := model.Playlist{
		ID:             "pl-" + randID(6),
		Name:           strings.TrimSpace(name),
		Description:    strings.TrimSpace(description),
		TrackIDs:       []string{},
		TrackSnapshots: map[string]model.TrackSnapshot{},
		CreatedAt:      now,
		UpdatedAt:      now,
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
	s.mu.RLock()
	tr, exists := s.tracks[trackID]
	s.mu.RUnlock()
	if !exists {
		return model.Playlist{}, ErrNotFound
	}
	return s.AddTrackSnapshotToPlaylist(playlistID, SnapshotFromTrack(tr))
}

func (s *JSONStore) AddTrackSnapshotToPlaylist(playlistID string, snap model.TrackSnapshot) (model.Playlist, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pl, ok := s.playlists[playlistID]
	if !ok {
		return model.Playlist{}, ErrNotFound
	}
	if tr, exists := s.tracks[snap.TrackID]; exists {
		snap = SnapshotFromTrack(tr)
	} else {
		snap = NormalizeSnapshot(snap)
	}
	if snap.TrackID == "" {
		return model.Playlist{}, ErrNotFound
	}
	if pl.TrackSnapshots == nil {
		pl.TrackSnapshots = make(map[string]model.TrackSnapshot)
	}
	for _, existing := range pl.TrackIDs {
		if existing == snap.TrackID {
			pl.TrackSnapshots[existing] = snap
			pl.TrackCount = len(pl.TrackIDs)
			s.playlists[playlistID] = pl
			_ = s.savePlaylistsLocked()
			return pl, nil
		}
		if snap.CanonicalKey != "" {
			if exSnap, ok := pl.TrackSnapshots[existing]; ok && exSnap.CanonicalKey == snap.CanonicalKey {
				pl.TrackCount = len(pl.TrackIDs)
				return pl, nil
			}
		}
	}
	pl.TrackIDs = append(pl.TrackIDs, snap.TrackID)
	pl.TrackSnapshots[snap.TrackID] = snap
	pl.TrackCount = len(pl.TrackIDs)
	if pl.CoverID == "" {
		if tr, ok := s.resolveSnapshotLocked(snap.TrackID, snap); ok && !tr.Unavailable {
			pl.CoverID = tr.ID
		}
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
	targetKey := ""
	if tr, exists := s.tracks[trackID]; exists {
		targetKey = tr.CanonicalKey
		if targetKey == "" {
			targetKey = CanonicalTrackKey(tr.Artist, tr.Title)
		}
	}
	filtered := make([]string, 0, len(pl.TrackIDs))
	for _, existing := range pl.TrackIDs {
		if existing == trackID {
			delete(pl.TrackSnapshots, existing)
			continue
		}
		if targetKey != "" {
			if snap, has := pl.TrackSnapshots[existing]; has && snap.CanonicalKey == targetKey {
				delete(pl.TrackSnapshots, existing)
				continue
			}
		}
		filtered = append(filtered, existing)
	}
	pl.TrackIDs = filtered
	pl.TrackCount = len(filtered)
	pl.CoverID = ""
	for _, tid := range filtered {
		if tr, ok := s.resolveSnapshotLocked(tid, pl.TrackSnapshots[tid]); ok && !tr.Unavailable {
			pl.CoverID = tr.ID
			break
		}
	}
	pl.UpdatedAt = time.Now()
	s.playlists[playlistID] = pl
	if err := s.savePlaylistsLocked(); err != nil {
		return model.Playlist{}, err
	}
	return pl, nil
}

func (s *JSONStore) ReorderPlaylistTracks(playlistID string, trackIDs []string) (model.Playlist, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pl, ok := s.playlists[playlistID]
	if !ok {
		return model.Playlist{}, ErrNotFound
	}
	// Map both stored track IDs and resolved active track IDs to their original stored ID.
	resolvedToStored := make(map[string]string, len(pl.TrackIDs))
	storedSet := make(map[string]bool, len(pl.TrackIDs))
	for _, tid := range pl.TrackIDs {
		storedSet[tid] = true
		resolvedToStored[tid] = tid
		if tr, exists := s.resolveSnapshotLocked(tid, pl.TrackSnapshots[tid]); exists {
			resolvedToStored[tr.ID] = tid
		}
	}
	reordered := make([]string, 0, len(pl.TrackIDs))
	used := make(map[string]bool, len(pl.TrackIDs))
	for _, reqID := range trackIDs {
		if storedID, exists := resolvedToStored[reqID]; exists && !used[storedID] {
			reordered = append(reordered, storedID)
			used[storedID] = true
		}
	}
	for _, tid := range pl.TrackIDs {
		if !used[tid] {
			reordered = append(reordered, tid)
			used[tid] = true
		}
	}
	pl.TrackIDs = reordered
	pl.TrackCount = len(reordered)
	pl.CoverID = ""
	for _, tid := range reordered {
		if tr, exists := s.resolveSnapshotLocked(tid, pl.TrackSnapshots[tid]); exists && !tr.Unavailable {
			pl.CoverID = tr.ID
			break
		}
	}
	pl.UpdatedAt = time.Now()
	s.playlists[playlistID] = pl
	if err := s.savePlaylistsLocked(); err != nil {
		return model.Playlist{}, err
	}
	return pl, nil
}

func (s *JSONStore) RebindTrackReferences(oldTrackID, oldCanonicalKey string, newTrack model.Track) error {
	oldTrackID = strings.TrimSpace(oldTrackID)
	oldCanonicalKey = strings.TrimSpace(oldCanonicalKey)
	snap := SnapshotFromTrack(newTrack)
	if snap.TrackID == "" || (oldTrackID == "" && oldCanonicalKey == "") {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	matchesOld := func(tid string, existingSnap model.TrackSnapshot) bool {
		if oldTrackID != "" && tid == oldTrackID {
			return true
		}
		if oldCanonicalKey != "" && existingSnap.CanonicalKey == oldCanonicalKey {
			if _, exists := s.tracks[tid]; !exists {
				return true
			}
		}
		return false
	}

	playlistsDirty := false
	for pid, pl := range s.playlists {
		matchedAny := false
		for _, tid := range pl.TrackIDs {
			if matchesOld(tid, pl.TrackSnapshots[tid]) {
				matchedAny = true
				break
			}
		}
		if !matchedAny {
			continue
		}
		if pl.TrackSnapshots == nil {
			pl.TrackSnapshots = make(map[string]model.TrackSnapshot)
		}
		newIDs := make([]string, 0, len(pl.TrackIDs))
		seenNew := false
		for _, tid := range pl.TrackIDs {
			if matchesOld(tid, pl.TrackSnapshots[tid]) {
				if tid != snap.TrackID {
					delete(pl.TrackSnapshots, tid)
				}
				if !seenNew {
					newIDs = append(newIDs, snap.TrackID)
					pl.TrackSnapshots[snap.TrackID] = snap
					seenNew = true
				}
				continue
			}
			if tid == snap.TrackID {
				if !seenNew {
					newIDs = append(newIDs, tid)
					pl.TrackSnapshots[snap.TrackID] = snap
					seenNew = true
				}
				continue
			}
			newIDs = append(newIDs, tid)
		}
		pl.TrackIDs = newIDs
		pl.TrackCount = len(newIDs)
		pl.CoverID = ""
		for _, tid := range newIDs {
			if tr, ok := s.resolveSnapshotLocked(tid, pl.TrackSnapshots[tid]); ok && !tr.Unavailable {
				pl.CoverID = tr.ID
				break
			}
		}
		pl.UpdatedAt = time.Now()
		s.playlists[pid] = pl
		playlistsDirty = true
	}

	starredDirty := false
	for _, m := range s.starred {
		var matchedIDs []string
		for tid, entry := range m {
			if matchesOld(tid, entry.Snapshot) {
				matchedIDs = append(matchedIDs, tid)
			}
		}
		if len(matchedIDs) == 0 {
			continue
		}
		for _, tid := range matchedIDs {
			entry := m[tid]
			delete(m, tid)
			if existing, ok := m[snap.TrackID]; ok {
				existing.Snapshot = snap
				m[snap.TrackID] = existing
			} else {
				m[snap.TrackID] = starredEntry{StarredAt: entry.StarredAt, Snapshot: snap}
			}
		}
		starredDirty = true
	}

	historyDirty := false
	for i := range s.history {
		ev := &s.history[i]
		match := (oldTrackID != "" && ev.TrackID == oldTrackID)
		if !match && oldCanonicalKey != "" && ev.CanonicalKey == oldCanonicalKey {
			if _, exists := s.tracks[ev.TrackID]; !exists {
				match = true
			}
		}
		if match {
			ev.TrackID = snap.TrackID
			ev.CanonicalKey = snap.CanonicalKey
			ev.Title = snap.Title
			ev.Artist = snap.Artist
			ev.Album = snap.Album
			ev.Duration = snap.Duration
			historyDirty = true
		}
	}

	if playlistsDirty {
		if err := s.savePlaylistsLocked(); err != nil {
			return err
		}
	}
	if starredDirty {
		if err := s.saveStarredLocked(); err != nil {
			return err
		}
	}
	if historyDirty {
		if err := s.saveHistoryLocked(); err != nil {
			return err
		}
	}
	return nil
}

func (s *JSONStore) UpdatePlaylistTrackSnapshot(playlistID, trackID, title, artist, album string) (model.Playlist, model.Track, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pl, ok := s.playlists[playlistID]
	if !ok {
		return model.Playlist{}, model.Track{}, ErrNotFound
	}
	found := false
	for _, tid := range pl.TrackIDs {
		if tid == trackID {
			found = true
			break
		}
	}
	if !found {
		return model.Playlist{}, model.Track{}, ErrNotFound
	}
	if pl.TrackSnapshots == nil {
		pl.TrackSnapshots = make(map[string]model.TrackSnapshot)
	}
	snap := pl.TrackSnapshots[trackID]
	if snap.TrackID == "" {
		snap.TrackID = trackID
	}
	if t := strings.TrimSpace(title); t != "" {
		snap.Title = t
	}
	snap.Artist = strings.TrimSpace(artist)
	snap.Album = strings.TrimSpace(album)
	snap.CanonicalKey = CanonicalTrackKey(snap.Artist, snap.Title)
	pl.TrackSnapshots[trackID] = snap

	resolved, _ := s.resolveSnapshotLocked(trackID, snap)
	if pl.CoverID == "" && !resolved.Unavailable && resolved.ID != "" {
		pl.CoverID = resolved.ID
	}
	pl.UpdatedAt = time.Now()
	s.playlists[playlistID] = pl
	if err := s.savePlaylistsLocked(); err != nil {
		return model.Playlist{}, model.Track{}, err
	}
	return pl, resolved, nil
}

func (s *JSONStore) LinkPlaylistTrackToExisting(playlistID, oldTrackID, targetTrackID string) (model.Playlist, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	targetTrack, ok := s.tracks[targetTrackID]
	if !ok {
		return model.Playlist{}, ErrNotFound
	}
	pl, ok := s.playlists[playlistID]
	if !ok {
		return model.Playlist{}, ErrNotFound
	}
	found := false
	for _, tid := range pl.TrackIDs {
		if tid == oldTrackID {
			found = true
			break
		}
	}
	if !found {
		return model.Playlist{}, ErrNotFound
	}
	snap := SnapshotFromTrack(targetTrack)
	if pl.TrackSnapshots == nil {
		pl.TrackSnapshots = make(map[string]model.TrackSnapshot)
	}
	if oldTrackID != snap.TrackID {
		delete(pl.TrackSnapshots, oldTrackID)
	}
	newIDs := make([]string, 0, len(pl.TrackIDs))
	seenNew := false
	for _, tid := range pl.TrackIDs {
		if tid == oldTrackID || tid == snap.TrackID {
			if !seenNew {
				newIDs = append(newIDs, snap.TrackID)
				pl.TrackSnapshots[snap.TrackID] = snap
				seenNew = true
			}
			continue
		}
		newIDs = append(newIDs, tid)
	}
	pl.TrackIDs = newIDs
	pl.TrackCount = len(newIDs)
	pl.CoverID = ""
	for _, tid := range newIDs {
		if tr, exists := s.resolveSnapshotLocked(tid, pl.TrackSnapshots[tid]); exists && !tr.Unavailable {
			pl.CoverID = tr.ID
			break
		}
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
	s.mu.RLock()
	tr, exists := s.tracks[trackID]
	s.mu.RUnlock()
	if !exists {
		return ErrNotFound
	}
	return s.StarTrackSnapshot(username, SnapshotFromTrack(tr))
}

func (s *JSONStore) StarTrackSnapshot(username string, snap model.TrackSnapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if tr, exists := s.tracks[snap.TrackID]; exists {
		snap = SnapshotFromTrack(tr)
	} else {
		snap = NormalizeSnapshot(snap)
	}
	if snap.TrackID == "" {
		return ErrNotFound
	}
	u := normalizeUser(username)
	if s.starred[u] == nil {
		s.starred[u] = make(map[string]starredEntry)
	}
	if snap.CanonicalKey != "" {
		for tid, entry := range s.starred[u] {
			if tid != snap.TrackID && entry.Snapshot.CanonicalKey == snap.CanonicalKey {
				delete(s.starred[u], tid)
			}
		}
	}
	s.starred[u][snap.TrackID] = starredEntry{StarredAt: time.Now(), Snapshot: snap}
	return s.saveStarredLocked()
}

func (s *JSONStore) UnstarTrack(username, trackID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := normalizeUser(username)
	if m := s.starred[u]; m != nil {
		delete(m, trackID)
		if tr, exists := s.tracks[trackID]; exists {
			key := tr.CanonicalKey
			if key == "" {
				key = CanonicalTrackKey(tr.Artist, tr.Title)
			}
			if key != "" {
				for tid, entry := range m {
					if entry.Snapshot.CanonicalKey == key {
						delete(m, tid)
					}
				}
			}
		}
	}
	return s.saveStarredLocked()
}

func (s *JSONStore) IsTrackStarred(username, trackID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u := normalizeUser(username)
	m := s.starred[u]
	if len(m) == 0 {
		return false
	}
	if _, ok := m[trackID]; ok {
		return true
	}
	if tr, exists := s.tracks[trackID]; exists {
		key := tr.CanonicalKey
		if key == "" {
			key = CanonicalTrackKey(tr.Artist, tr.Title)
		}
		if key != "" {
			for _, entry := range m {
				if entry.Snapshot.CanonicalKey == key {
					return true
				}
			}
		}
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
	seen := make(map[string]bool)
	for tid, entry := range m {
		if tr, ok := s.resolveSnapshotLocked(tid, entry.Snapshot); ok {
			if seen[tr.ID] {
				continue
			}
			seen[tr.ID] = true
			t := entry.StarredAt
			tr.Starred = true
			tr.StarredAt = &t
			pairs = append(pairs, pair{tr: tr, ts: entry.StarredAt})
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
	s.mu.RLock()
	tr, exists := s.tracks[trackID]
	s.mu.RUnlock()
	if !exists {
		return ErrNotFound
	}
	return s.RecordPlaySnapshot(username, SnapshotFromTrack(tr), playedAt)
}

func (s *JSONStore) RecordPlaySnapshot(username string, snap model.TrackSnapshot, playedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if tr, exists := s.tracks[snap.TrackID]; exists {
		snap = SnapshotFromTrack(tr)
	} else {
		snap = NormalizeSnapshot(snap)
	}
	if snap.TrackID == "" {
		return ErrNotFound
	}
	if playedAt.IsZero() {
		playedAt = time.Now()
	}
	ev := model.PlayEvent{
		ID:           "ev-" + randID(6),
		TrackID:      snap.TrackID,
		CanonicalKey: snap.CanonicalKey,
		Title:        snap.Title,
		Artist:       snap.Artist,
		Album:        snap.Album,
		Duration:     snap.Duration,
		CoverURL:     snap.CoverURL,
		Username:     normalizeUser(username),
		PlayedAt:     playedAt,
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
			key := ev.CanonicalKey
			if key == "" {
				key = ev.TrackID
			}
			counts[key]++
		}
	}
	var out []model.Track
	for i := len(s.history) - 1; i >= 0 && len(out) < limit; i-- {
		ev := s.history[i]
		if ev.Username != u {
			continue
		}
		snap := model.TrackSnapshot{
			TrackID:      ev.TrackID,
			CanonicalKey: ev.CanonicalKey,
			Title:        ev.Title,
			Artist:       ev.Artist,
			Album:        ev.Album,
			Duration:     ev.Duration,
			CoverURL:     ev.CoverURL,
		}
		tr, ok := s.resolveSnapshotLocked(ev.TrackID, snap)
		if !ok || seen[tr.ID] {
			continue
		}
		seen[tr.ID] = true
		t := ev.PlayedAt
		tr.LastPlayedAt = &t
		key := ev.CanonicalKey
		if key == "" {
			key = ev.TrackID
		}
		tr.PlayCount = counts[key]
		out = append(out, tr)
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
		ev    model.PlayEvent
	}
	stats := make(map[string]*stat)
	for _, ev := range s.history {
		if ev.Username != u {
			continue
		}
		key := ev.CanonicalKey
		if key == "" {
			key = ev.TrackID
		}
		st, ok := stats[key]
		if !ok {
			st = &stat{ev: ev}
			stats[key] = st
		}
		st.count++
		if ev.PlayedAt.After(st.last) {
			st.last = ev.PlayedAt
			st.ev = ev
		}
	}
	var out []model.Track
	seen := make(map[string]bool)
	for _, st := range stats {
		snap := model.TrackSnapshot{
			TrackID:      st.ev.TrackID,
			CanonicalKey: st.ev.CanonicalKey,
			Title:        st.ev.Title,
			Artist:       st.ev.Artist,
			Album:        st.ev.Album,
			Duration:     st.ev.Duration,
			CoverURL:     st.ev.CoverURL,
		}
		if tr, ok := s.resolveSnapshotLocked(st.ev.TrackID, snap); ok && !seen[tr.ID] {
			seen[tr.ID] = true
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

func (s *JSONStore) GetListeningStats(username, rangeKey string) model.ListeningStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u := normalizeUser(username)
	var events []model.PlayEvent
	for _, ev := range s.history {
		if ev.Username == u {
			events = append(events, ev)
		}
	}
	return buildListeningStats(rangeKey, events, func(snap model.TrackSnapshot) (model.Track, bool) {
		return s.resolveSnapshotLocked(snap.TrackID, snap)
	})
}

// --- Download Jobs ---

func (s *JSONStore) SaveDownloadJob(job model.DownloadJob) (model.DownloadJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if job.ID == "" {
		job.ID = "dl-" + randID(6)
		job.CreatedAt = now
	} else if existing, ok := s.downloadJobs[job.ID]; ok {
		if job.CreatedAt.IsZero() {
			job.CreatedAt = existing.CreatedAt
		}
	} else if job.CreatedAt.IsZero() {
		job.CreatedAt = now
	}
	if job.Status == "" {
		job.Status = "queued"
	}
	job.UpdatedAt = now
	s.downloadJobs[job.ID] = job
	if err := s.saveDownloadJobsLocked(); err != nil {
		return model.DownloadJob{}, err
	}
	return job, nil
}

func (s *JSONStore) ListDownloadJobs(limit int) []model.DownloadJob {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 {
		limit = 100
	}
	out := make([]model.DownloadJob, 0, len(s.downloadJobs))
	for _, job := range s.downloadJobs {
		out = append(out, job)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (s *JSONStore) ListPendingDownloadJobs() []model.DownloadJob {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.DownloadJob, 0)
	for _, job := range s.downloadJobs {
		switch job.Status {
		case "queued", "searching", "downloading", "uploading":
			out = append(out, job)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (s *JSONStore) CountDownloadJobsByStatus() model.DownloadJobSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var sum model.DownloadJobSummary
	for _, job := range s.downloadJobs {
		sum.Total++
		switch job.Status {
		case "queued":
			sum.Queued++
		case "searching", "downloading", "uploading":
			sum.Active++
		case "done":
			sum.Done++
		case "skipped":
			sum.Skipped++
		case "failed":
			sum.Failed++
		case "canceled":
			sum.Canceled++
		}
	}
	return sum
}

// builtinArtistAliases seeds common bilingual (Latin/English <-> Chinese) artist pairs
// so playlist rebinding and search resolution work immediately without prior learning.
var builtinArtistAliases = map[string]string{
	"jay chou":                 "周杰伦",
	"tanya chua":               "蔡健雅",
	"eason chan":               "陈奕迅",
	"stefanie sun":             "孙燕姿",
	"mayday":                   "五月天",
	"jj lin":                   "林俊杰",
	"g e m":                    "邓紫棋",
	"gem":                      "邓紫棋",
	"xu wei":                   "许巍",
	"li zhi":                   "李志",
	"faye wong":                "王菲",
	"leslie cheung":            "张国荣",
	"jacky cheung":             "张学友",
	"david tao":                "陶喆",
	"wang leehom":              "王力宏",
	"leehom wang":              "王力宏",
	"sodagreen":                "苏打绿",
	"fish leong":               "梁静茹",
	"a mei":                    "张惠妹",
	"amei":                     "张惠妹",
	"jolin tsai":               "蔡依林",
	"hebe tien":                "田馥甄",
	"yoga lin":                 "林宥嘉",
	"ronghao li":               "李荣浩",
	"li ronghao":               "李荣浩",
	"joker xue":                "薛之谦",
	"hua chenyu":               "华晨宇",
	"zhou shen":                "周深",
	"mao buyi":                 "毛不易",
	"pu shu":                   "朴树",
	"zhao lei":                 "赵雷",
	"song dongye":              "宋冬野",
	"omnipotent youth society": "万能青年旅店",
}

var reRebindArtistSplit = regexp.MustCompile(`(?i)\s*(?:[/,，、&;；]|\b(?:feat\.?|ft\.?|featuring)\b)\s*`)

func lookupBuiltinArtistAlias(alias string) (string, bool) {
	aKey := NormalizeSearchText(alias)
	if aKey == "" {
		return "", false
	}
	if canon, ok := builtinArtistAliases[aKey]; ok {
		return canon, true
	}
	return "", false
}

func splitRebindArtistSet(raw string, aliases map[string]string) map[string]bool {
	parts := reRebindArtistSplit.Split(strings.TrimSpace(raw), -1)
	set := make(map[string]bool, len(parts)*2)
	addPart := func(p string) {
		norm := NormalizeSearchText(p)
		if norm == "" || norm == "unknown artist" {
			return
		}
		set[norm] = true
		if aliases != nil {
			if mapped, ok := aliases[norm]; ok {
				if mn := NormalizeSearchText(mapped); mn != "" {
					set[mn] = true
				}
			}
		}
		if mapped, ok := builtinArtistAliases[norm]; ok {
			if mn := NormalizeSearchText(mapped); mn != "" {
				set[mn] = true
			}
		}
	}
	for _, p := range parts {
		addPart(p)
	}
	return set
}

func artistSubsetMatch(wantArtist, candArtist string, aliases map[string]string) bool {
	wantSet := splitRebindArtistSet(wantArtist, aliases)
	candSet := splitRebindArtistSet(candArtist, aliases)
	if len(wantSet) == 0 || len(candSet) == 0 {
		return false
	}
	// Check whether every artist in the smaller set appears in the larger set,
	// OR for multi-artist strings whether a full artist name (>=2 runes) overlaps.
	smaller, larger := wantSet, candSet
	if len(smaller) > len(larger) {
		smaller, larger = candSet, wantSet
	}
	allIn := true
	hasLongMatch := false
	for a := range smaller {
		if larger[a] {
			if len([]rune(a)) >= 2 {
				hasLongMatch = true
			}
		} else {
			allIn = false
		}
	}
	return allIn && hasLongMatch
}

func isGenericRebindAlbum(normAlbum string) bool {
	switch normAlbum {
	case "", "singles", "single", "unknown", "unknown album", "已移除音源", "未知专辑":
		return true
	}
	return false
}

type rebindTrackIndex struct {
	byCanon map[string][]model.Track
	byTitle map[string][]model.Track
	aliases map[string]string // normalized alias -> normalized canonical
}

func newRebindTrackIndex(tracks []model.Track, dbAliases map[string]string) *rebindTrackIndex {
	idx := &rebindTrackIndex{
		byCanon: make(map[string][]model.Track, len(tracks)),
		byTitle: make(map[string][]model.Track, len(tracks)),
		aliases: make(map[string]string, len(builtinArtistAliases)+len(dbAliases)),
	}
	for k, v := range builtinArtistAliases {
		idx.aliases[k] = v
	}
	for k, v := range dbAliases {
		if nk := NormalizeSearchText(k); nk != "" && strings.TrimSpace(v) != "" {
			idx.aliases[nk] = strings.TrimSpace(v)
		}
	}
	for _, tr := range tracks {
		ck := CanonicalTrackKey(tr.Artist, tr.Title)
		if ck != "" {
			idx.byCanon[ck] = append(idx.byCanon[ck], tr)
		}
		// Also index under aliased artist canonical key (e.g. local track tagged "Jay Chou" -> "周杰伦")
		if na := NormalizeSearchText(tr.Artist); na != "" {
			if aliased, ok := idx.aliases[na]; ok {
				if ack := CanonicalTrackKey(aliased, tr.Title); ack != "" && ack != ck {
					idx.byCanon[ack] = append(idx.byCanon[ack], tr)
				}
			}
		}
		if nt := NormalizeSearchText(tr.Title); nt != "" {
			idx.byTitle[nt] = append(idx.byTitle[nt], tr)
		}
	}
	return idx
}

func (idx *rebindTrackIndex) matchMissing(title, artist, album, canonKey string, duration int) (model.Track, bool) {
	// Tier 0: Exact canonical_key match (includes T->S folding)
	ck := CanonicalTrackKey(artist, title)
	if ck == "" {
		ck = canonKey
	}
	if ck != "" {
		if cands := idx.byCanon[ck]; len(cands) > 0 {
			if best, ok := PickBestTrack(cands, duration); ok {
				return best, true
			}
		}
	}

	// Tier (a): artist_aliases + built-in bilingual artist alias match
	if na := NormalizeSearchText(artist); na != "" {
		if aliased, ok := idx.aliases[na]; ok {
			if ack := CanonicalTrackKey(aliased, title); ack != "" {
				if cands := idx.byCanon[ack]; len(cands) > 0 {
					if best, ok := PickBestTrack(cands, duration); ok {
						return best, true
					}
				}
			}
		}
	}

	nt := NormalizeSearchText(title)
	if nt == "" {
		return model.Track{}, false
	}
	sameTitle := idx.byTitle[nt]
	if len(sameTitle) == 0 {
		return model.Track{}, false
	}

	// Tier (b): Normalized title + multi-artist subset match + duration diff <= 5s (when both > 0)
	var subsetCands []model.Track
	for _, tr := range sameTitle {
		if !artistSubsetMatch(artist, tr.Artist, idx.aliases) {
			continue
		}
		if duration > 0 && tr.Duration > 0 && absInt(duration-tr.Duration) > 5 {
			continue
		}
		subsetCands = append(subsetCands, tr)
	}
	if len(subsetCands) > 0 {
		if best, ok := PickBestTrack(subsetCands, duration); ok {
			return best, true
		}
	}

	// Tier (c): Exact normalized title + normalized album match + duration diff <= 3s (when both > 0)
	normAlbum := NormalizeSearchText(album)
	if !isGenericRebindAlbum(normAlbum) {
		var albumCands []model.Track
		for _, tr := range sameTitle {
			if NormalizeSearchText(tr.Album) != normAlbum {
				continue
			}
			if duration > 0 && tr.Duration > 0 && absInt(duration-tr.Duration) > 3 {
				continue
			}
			albumCands = append(albumCands, tr)
		}
		if len(albumCands) > 0 {
			if best, ok := PickBestTrack(albumCands, duration); ok {
				return best, true
			}
		}
	}

	return model.Track{}, false
}

func (s *JSONStore) SaveArtistAlias(alias, canonical, source string) error {
	aKey := NormalizeSearchText(alias)
	canon := strings.TrimSpace(canonical)
	if aKey == "" || canon == "" || NormalizeSearchText(canon) == aKey {
		return nil
	}
	return s.SetMeta("artist_alias:"+aKey, canon)
}

func (s *JSONStore) LookupArtistAlias(alias string) (string, bool) {
	aKey := NormalizeSearchText(alias)
	if aKey == "" {
		return "", false
	}
	if v, ok := s.GetMeta("artist_alias:" + aKey); ok && strings.TrimSpace(v) != "" {
		return v, true
	}
	return lookupBuiltinArtistAlias(alias)
}

func (s *JSONStore) RebindMissingPlaylistTracks(playlistID string) (int, error) {
	return s.RebindMissingPlaylistTracksForIDs(playlistID, nil)
}

func (s *JSONStore) RebindMissingPlaylistTracksForIDs(playlistID string, trackIDs map[string]bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	playlistID = strings.TrimSpace(playlistID)
	if playlistID != "" {
		if _, ok := s.playlists[playlistID]; !ok {
			return 0, ErrNotFound
		}
	}

	allTracks := make([]model.Track, 0, len(s.tracks))
	for _, tr := range s.tracks {
		allTracks = append(allTracks, tr)
	}
	if len(allTracks) == 0 {
		return 0, nil
	}
	dbAliases := make(map[string]string)
	for k, v := range s.meta {
		if strings.HasPrefix(k, "artist_alias:") && strings.TrimSpace(v) != "" {
			dbAliases[strings.TrimPrefix(k, "artist_alias:")] = strings.TrimSpace(v)
		}
	}
	idx := newRebindTrackIndex(allTracks, dbAliases)

	rebound := 0
	now := time.Now()
	for pid, pl := range s.playlists {
		if playlistID != "" && pid != playlistID {
			continue
		}
		if pl.TrackSnapshots == nil {
			pl.TrackSnapshots = make(map[string]model.TrackSnapshot)
		}
		changed := false
		seen := make(map[string]bool, len(pl.TrackIDs))
		newIDs := make([]string, 0, len(pl.TrackIDs))
		for _, tid := range pl.TrackIDs {
			if _, exists := s.tracks[tid]; exists {
				if !seen[tid] {
					seen[tid] = true
					newIDs = append(newIDs, tid)
				}
				continue
			}
			if len(trackIDs) > 0 && !trackIDs[tid] {
				if !seen[tid] {
					seen[tid] = true
					newIDs = append(newIDs, tid)
				}
				continue
			}
			snap, hasSnap := pl.TrackSnapshots[tid]
			if !hasSnap {
				if !seen[tid] {
					seen[tid] = true
					newIDs = append(newIDs, tid)
				}
				continue
			}
			best, ok := idx.matchMissing(snap.Title, snap.Artist, snap.Album, snap.CanonicalKey, snap.Duration)
			if !ok {
				if !seen[tid] {
					seen[tid] = true
					newIDs = append(newIDs, tid)
				}
				continue
			}
			delete(pl.TrackSnapshots, tid)
			if !seen[best.ID] {
				seen[best.ID] = true
				newIDs = append(newIDs, best.ID)
			}
			pl.TrackSnapshots[best.ID] = SnapshotFromTrack(best)
			rebound++
			changed = true
		}
		if changed {
			pl.TrackIDs = newIDs
			pl.TrackCount = len(newIDs)
			pl.UpdatedAt = now
			s.playlists[pid] = pl
		}
	}
	if rebound > 0 {
		if err := s.savePlaylistsLocked(); err != nil {
			return 0, err
		}
	}
	return rebound, nil
}

func (s *JSONStore) GetDownloadJob(id string) (model.DownloadJob, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	job, ok := s.downloadJobs[id]
	if !ok {
		return model.DownloadJob{}, ErrNotFound
	}
	return job, nil
}

func (s *JSONStore) DeleteDownloadJob(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.downloadJobs[id]; !ok {
		return ErrNotFound
	}
	delete(s.downloadJobs, id)
	return s.saveDownloadJobsLocked()
}

func (s *JSONStore) ClearDownloadJobs(scope string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	match := func(st string) bool {
		switch strings.ToLower(strings.TrimSpace(scope)) {
		case "done":
			return st == "done"
		case "failed":
			return st == "failed" || st == "canceled"
		case "all_inactive":
			return st == "done" || st == "skipped" || st == "failed" || st == "canceled"
		default: // "finished"
			return st == "done" || st == "skipped" || st == "canceled"
		}
	}
	deleted := 0
	for id, job := range s.downloadJobs {
		if match(job.Status) {
			delete(s.downloadJobs, id)
			deleted++
		}
	}
	if deleted > 0 {
		if err := s.saveDownloadJobsLocked(); err != nil {
			return 0, err
		}
	}
	return deleted, nil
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

// --- Upgrade Safety & Rollback Backups ---

func (s *JSONStore) SaveUpgradeBackup(b model.UpgradeBackup) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.upgradeBackups == nil {
		s.upgradeBackups = make(map[string]model.UpgradeBackup)
	}
	if b.ID == "" {
		b.ID = "ub-" + randID(6)
	}
	if b.CreatedAt.IsZero() {
		b.CreatedAt = time.Now()
	}
	s.upgradeBackups[b.ID] = b
	return s.saveUpgradeBackupsLocked()
}

func (s *JSONStore) GetUpgradeBackup(id string) (model.UpgradeBackup, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.upgradeBackups[id]
	return b, ok
}

func (s *JSONStore) GetLatestUpgradeBackupForTrack(trackID string) (model.UpgradeBackup, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var best model.UpgradeBackup
	found := false
	for _, b := range s.upgradeBackups {
		if b.TrackID != trackID {
			continue
		}
		if !found || b.CreatedAt.After(best.CreatedAt) || (b.CreatedAt.Equal(best.CreatedAt) && b.ID > best.ID) {
			best = b
			found = true
		}
	}
	return best, found
}

func (s *JSONStore) ListUpgradeBackups(limit int) []model.UpgradeBackup {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.UpgradeBackup, 0, len(s.upgradeBackups))
	for _, b := range s.upgradeBackups {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (s *JSONStore) MarkUpgradeBackupRestored(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.upgradeBackups[id]
	if !ok {
		return ErrNotFound
	}
	b.Restored = true
	s.upgradeBackups[id] = b
	return s.saveUpgradeBackupsLocked()
}

func (s *JSONStore) DeleteUpgradeBackup(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.upgradeBackups[id]; !ok {
		return ErrNotFound
	}
	delete(s.upgradeBackups, id)
	return s.saveUpgradeBackupsLocked()
}

func (s *JSONStore) PruneUpgradeBackups(maxAge time.Duration, maxBytes int64) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.upgradeBackups) == 0 {
		return nil, nil
	}

	now := time.Now()
	var removedIDs []string
	var removedFiles []string
	seenFiles := make(map[string]bool)
	recordRemoved := func(b model.UpgradeBackup) {
		removedIDs = append(removedIDs, b.ID)
		if b.BackupFile != "" && !seenFiles[b.BackupFile] {
			seenFiles[b.BackupFile] = true
			removedFiles = append(removedFiles, b.BackupFile)
		}
	}

	var remaining []model.UpgradeBackup
	if maxAge > 0 {
		cutoff := now.Add(-maxAge)
		for _, b := range s.upgradeBackups {
			if b.CreatedAt.Before(cutoff) {
				recordRemoved(b)
			} else {
				remaining = append(remaining, b)
			}
		}
	} else {
		remaining = make([]model.UpgradeBackup, 0, len(s.upgradeBackups))
		for _, b := range s.upgradeBackups {
			remaining = append(remaining, b)
		}
	}

	if maxBytes > 0 && len(remaining) > 0 {
		// Sort oldest first so we evict oldest backups until total size fits within maxBytes.
		sort.Slice(remaining, func(i, j int) bool {
			if !remaining[i].CreatedAt.Equal(remaining[j].CreatedAt) {
				return remaining[i].CreatedAt.Before(remaining[j].CreatedAt)
			}
			return remaining[i].ID < remaining[j].ID
		})
		var totalBytes int64
		for _, b := range remaining {
			if b.OldSize > 0 {
				totalBytes += b.OldSize
			}
		}
		for _, b := range remaining {
			if totalBytes <= maxBytes {
				break
			}
			recordRemoved(b)
			if b.OldSize > 0 {
				totalBytes -= b.OldSize
			}
		}
	}

	if len(removedIDs) == 0 {
		return nil, nil
	}
	for _, id := range removedIDs {
		delete(s.upgradeBackups, id)
	}
	if err := s.saveUpgradeBackupsLocked(); err != nil {
		return nil, err
	}
	return removedFiles, nil
}

func (s *JSONStore) GetUpgradeSafetyConfig() model.UpgradeSafetyConfig {
	raw, ok := s.GetMeta(upgradeSafetyConfigMetaKey)
	return decodeUpgradeSafetyConfig(raw, ok)
}

func (s *JSONStore) SetUpgradeSafetyConfig(cfg model.UpgradeSafetyConfig) error {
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

func (s *JSONStore) GetMeta(key string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.meta[key]
	return v, ok
}

func (s *JSONStore) SetMeta(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.meta == nil {
		s.meta = make(map[string]string)
	}
	s.meta[key] = value
	return writeJSONAtomic(filepath.Join(s.dataDir, "meta.json"), s.meta, 0o600)
}

func (s *JSONStore) BackupToFile(dstPath string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	tmp := dstPath + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	entries, err := os.ReadDir(s.dataDir)
	if err != nil {
		_ = zw.Close()
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		srcFile, err := os.Open(filepath.Join(s.dataDir, e.Name()))
		if err != nil {
			continue
		}
		w, err := zw.Create(e.Name())
		if err == nil {
			_, _ = io.Copy(w, srcFile)
		}
		_ = srcFile.Close()
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dstPath)
}

func (s *JSONStore) aggregateAlbumsLocked(query, artistID string) []model.Album {
	tokens := TokenizeQuery(query)
	albumMap := make(map[string]*model.Album)
	albumArtists := make(map[string]map[string]bool)
	albumAlbumArtists := make(map[string]map[string]string)
	for _, tr := range s.tracks {
		if tr.AlbumID == "" || tr.Album == "" {
			continue
		}
		if artistID != "" && !trackHasArtistID(tr, artistID) {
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
	out := make([]model.Album, 0, len(albumMap))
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
