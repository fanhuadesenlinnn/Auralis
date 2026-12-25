package model

import "time"

// SourceType identifies where audio files live.
type SourceType string

const (
	SourceLocal    SourceType = "local"
	SourceWebDAV   SourceType = "webdav"
	SourceOnline   SourceType = "online"
	SourceSubsonic SourceType = "subsonic"
)

// UserRole defines RBAC permissions for multi-user access.
type UserRole string

const (
	RoleAdmin    UserRole = "admin"
	RoleListener UserRole = "listener"
)

// User represents an OpenMusic account with role-based access control.
type User struct {
	Username  string    `json:"username"`
	Password  string    `json:"password,omitempty"` // Stored internally; masked in API responses
	Role      UserRole  `json:"role"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Masked returns a safe copy of User without exposing the password.
func (u User) Masked() User {
	u.Password = ""
	return u
}

// Album grouping modes and filename parsing patterns for media sources.
const (
	AlbumModeTags       = "tags"
	AlbumModeFolder     = "folder"
	FilenameTitleArtist = "title-artist"
	FilenameArtistTitle = "artist-title"
)

// NormalizeAlbumMode returns a validated album grouping mode (default "tags").
func NormalizeAlbumMode(v string) string {
	if v == AlbumModeFolder {
		return AlbumModeFolder
	}
	return AlbumModeTags
}

// NormalizeFilenamePattern returns a validated filename parsing pattern (default "title-artist").
func NormalizeFilenamePattern(v string) string {
	if v == FilenameArtistTitle {
		return FilenameArtistTitle
	}
	return FilenameTitleArtist
}

// Source represents a local folder or WebDAV endpoint (Alist/OpenList).
type Source struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	Type            SourceType `json:"type"`
	Path            string     `json:"path,omitempty"`     // Local directory path
	URL             string     `json:"url,omitempty"`      // WebDAV base URL
	Username        string     `json:"username,omitempty"` // WebDAV username
	Password        string     `json:"password,omitempty"` // Never exposed unmasked in API responses
	HasPassword     bool       `json:"hasPassword"`
	Enabled         bool       `json:"enabled"`
	ReadOnly        bool       `json:"readOnly,omitempty"`
	AlbumMode       string     `json:"albumMode,omitempty"`       // "tags" (default) | "folder"
	FilenamePattern string     `json:"filenamePattern,omitempty"` // "title-artist" (default) | "artist-title"
	LastScanAt      *time.Time `json:"lastScanAt,omitempty"`
	TrackCount      int        `json:"trackCount"`
	CreatedAt       time.Time  `json:"createdAt"`
	UpdatedAt       time.Time  `json:"updatedAt"`
}

// Masked returns a safe copy of Source with sensitive credentials redacted.
func (s Source) Masked() Source {
	hasPwd := s.Password != "" || s.HasPassword
	s.HasPassword = hasPwd
	if hasPwd {
		s.Password = "********"
	} else {
		s.Password = ""
	}
	return s
}

// Track represents a single indexed audio file.
type Track struct {
	ID              string     `json:"id"`
	Title           string     `json:"title"`
	Artist          string     `json:"artist"`
	ArtistID        string     `json:"artistId"`
	AlbumArtist     string     `json:"albumArtist,omitempty"`
	Album           string     `json:"album"`
	AlbumID         string     `json:"albumId"`
	Genre           string     `json:"genre,omitempty"`
	Year            int        `json:"year,omitempty"`
	TrackNumber     int        `json:"trackNumber,omitempty"`
	DiscNumber      int        `json:"discNumber,omitempty"`
	Duration        int        `json:"duration,omitempty"` // seconds
	Size            int64      `json:"size"`
	BitRate         int        `json:"bitRate,omitempty"` // kbps
	Suffix          string     `json:"suffix"`
	ContentType     string     `json:"contentType"`
	SourceID        string     `json:"sourceId"`
	SourceType      SourceType `json:"sourceType"`
	Location        string     `json:"location"` // Local absolute path or WebDAV URL
	CoverPath       string     `json:"-"`        // Internal local path or WebDAV URL
	CoverURL        string     `json:"cover,omitempty"`
	EmbeddedCover   bool       `json:"embeddedCover,omitempty"`
	HasCover        bool       `json:"hasCover"`
	LyricsPath      string     `json:"-"` // Internal local path or WebDAV URL
	HasLyrics       bool       `json:"hasLyrics"`
	ReplayGainTrack float64    `json:"replayGainTrack,omitempty"` // dB
	ReplayGainAlbum float64    `json:"replayGainAlbum,omitempty"` // dB
	CanonicalKey    string     `json:"canonicalKey,omitempty"`
	AudioLocked     bool       `json:"audioLocked,omitempty"`
	Unavailable     bool       `json:"unavailable,omitempty"`
	Starred         bool       `json:"starred,omitempty"`
	StarredAt       *time.Time `json:"starredAt,omitempty"`
	PlayCount       int        `json:"playCount,omitempty"`
	LastPlayedAt    *time.Time `json:"lastPlayedAt,omitempty"`
	AddedAt         time.Time  `json:"addedAt"`
	ModifiedAt      time.Time  `json:"modifiedAt"`
}

// TrackSnapshot preserves source-agnostic track identity & metadata so user
// favorites, playlists, and play history survive source changes or removals.
type TrackSnapshot struct {
	TrackID      string `json:"trackId"`
	CanonicalKey string `json:"canonicalKey,omitempty"`
	Title        string `json:"title,omitempty"`
	Artist       string `json:"artist,omitempty"`
	Album        string `json:"album,omitempty"`
	Duration     int    `json:"duration,omitempty"`
	CoverURL     string `json:"cover,omitempty"`
	SourceType   string `json:"sourceType,omitempty"`
}

// Album aggregates tracks sharing an AlbumID.
type Album struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Artist     string    `json:"artist"`
	ArtistID   string    `json:"artistId"`
	Year       int       `json:"year,omitempty"`
	Genre      string    `json:"genre,omitempty"`
	TrackCount int       `json:"trackCount"`
	Duration   int       `json:"duration,omitempty"`
	CoverID    string    `json:"coverId,omitempty"`
	HasCover   bool      `json:"hasCover"`
	CreatedAt  time.Time `json:"createdAt"`
}

// Artist aggregates albums and tracks sharing an ArtistID.
type Artist struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	AlbumCount int    `json:"albumCount"`
	TrackCount int    `json:"trackCount"`
	CoverID    string `json:"coverId,omitempty"`
	HasCover   bool   `json:"hasCover"`
}

// Playlist stores user-curated ordered track IDs.
type Playlist struct {
	ID             string                   `json:"id"`
	Name           string                   `json:"name"`
	Description    string                   `json:"description,omitempty"`
	Owner          string                   `json:"owner,omitempty"`
	TrackIDs       []string                 `json:"trackIds"`
	TrackSnapshots map[string]TrackSnapshot `json:"trackSnapshots,omitempty"`
	TrackCount     int                      `json:"trackCount"`
	CoverID        string                   `json:"coverId,omitempty"`
	CreatedAt      time.Time                `json:"createdAt"`
	UpdatedAt      time.Time                `json:"updatedAt"`
}

// PlayEvent records a track playback/scrobble event.
type PlayEvent struct {
	ID           string    `json:"id"`
	TrackID      string    `json:"trackId"`
	CanonicalKey string    `json:"canonicalKey,omitempty"`
	Title        string    `json:"title,omitempty"`
	Artist       string    `json:"artist,omitempty"`
	Album        string    `json:"album,omitempty"`
	Duration     int       `json:"duration,omitempty"`
	CoverURL     string    `json:"cover,omitempty"`
	Username     string    `json:"username"`
	PlayedAt     time.Time `json:"playedAt"`
}

// SmartPlaylist represents a dynamically generated playlist (e.g., Most Played, Recently Played).
type SmartPlaylist struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	CoverID     string  `json:"coverId,omitempty"`
	TrackCount  int     `json:"trackCount"`
	Tracks      []Track `json:"tracks"`
}

// LyricLine represents a single timestamped LRC line.
type LyricLine struct {
	TimeMs int64  `json:"timeMs"`
	Text   string `json:"text"`
}

// LyricsResponse returns raw and parsed lyrics for a track.
type LyricsResponse struct {
	TrackID string      `json:"trackId"`
	Synced  bool        `json:"synced"`
	Source  string      `json:"source,omitempty"` // local | webdav | cache | lrclib
	Raw     string      `json:"raw"`
	Lines   []LyricLine `json:"lines"`
}

// ScanResult summarizes a library scan run.
type ScanResult struct {
	StartedAt  time.Time `json:"startedAt"`
	DurationMs int64     `json:"durationMs"`
	Tracks     int       `json:"tracks"`
	Albums     int       `json:"albums"`
	Artists    int       `json:"artists"`
	Sources    int       `json:"sources"`
	Errors     []string  `json:"errors,omitempty"`
}

// TrackQuery filters and paginates track listings.
type TrackQuery struct {
	Query    string
	AlbumID  string
	ArtistID string
	SourceID string
	Sort     string
	Limit    int
	Offset   int
}

// TrackOverride stores user-curated metadata overrides that survive rescans.
type TrackOverride struct {
	TrackID     string    `json:"trackId"`
	Title       *string   `json:"title,omitempty"`
	Artist      *string   `json:"artist,omitempty"`
	Album       *string   `json:"album,omitempty"`
	AlbumArtist *string   `json:"albumArtist,omitempty"`
	Genre       *string   `json:"genre,omitempty"`
	Year        *int      `json:"year,omitempty"`
	TrackNumber *int      `json:"trackNumber,omitempty"`
	DiscNumber  *int      `json:"discNumber,omitempty"`
	CoverPath   *string   `json:"coverPath,omitempty"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// DownloadJob represents a persistent background download/import job.
type DownloadJob struct {
	ID           string    `json:"id"`
	Token        string    `json:"token,omitempty"`
	StreamToken  string    `json:"streamToken,omitempty"`
	Title        string    `json:"title"`
	Artist       string    `json:"artist"`
	Album        string    `json:"album,omitempty"`
	Quality      string    `json:"quality,omitempty"`
	SourceID     string    `json:"sourceId,omitempty"`
	SubDir       string    `json:"subDir,omitempty"`
	Organize     bool      `json:"organize,omitempty"`
	SaveLyrics   bool      `json:"saveLyrics,omitempty"`
	Cover        string    `json:"cover,omitempty"`
	Duration     int       `json:"duration,omitempty"`
	Status       string    `json:"status"`
	Progress     int       `json:"progress"`
	BytesDone    int64     `json:"bytesDone"`
	BytesTotal   int64     `json:"bytesTotal"`
	RelativePath      string    `json:"relativePath,omitempty"`
	Error             string    `json:"error,omitempty"`
	ReplaceTrackID    string    `json:"replaceTrackId,omitempty"`
	ReplacePlaylistID string    `json:"replacePlaylistId,omitempty"`
	LosslessOnly      bool      `json:"losslessOnly,omitempty"`
	KeepCover         bool      `json:"keepCover,omitempty"`
	CreatedAt         time.Time `json:"createdAt"`
	UpdatedAt         time.Time `json:"updatedAt"`
}

// DownloadJobSummary aggregates counts across all persisted download jobs.
type DownloadJobSummary struct {
	Total    int `json:"total"`
	Queued   int `json:"queued"`
	Active   int `json:"active"`
	Done     int `json:"done"`
	Skipped  int `json:"skipped"`
	Failed   int `json:"failed"`
	Canceled int `json:"canceled"`
}

// ArtistStat aggregates play counts and listening duration for an artist.
type ArtistStat struct {
	ArtistID      string `json:"artistId,omitempty"`
	Name          string `json:"name"`
	PlayCount     int    `json:"playCount"`
	TotalDuration int    `json:"totalDuration"`
	CoverID       string `json:"coverId,omitempty"`
}

// AlbumStat aggregates play counts and listening duration for an album.
type AlbumStat struct {
	AlbumID       string `json:"albumId,omitempty"`
	Name          string `json:"name"`
	Artist        string `json:"artist,omitempty"`
	PlayCount     int    `json:"playCount"`
	TotalDuration int    `json:"totalDuration"`
	CoverID       string `json:"coverId,omitempty"`
}

// ListeningStats summarizes playback statistics over a time range.
type ListeningStats struct {
	Range              string       `json:"range"` // 7d | 30d | year | all
	TotalPlays         int          `json:"totalPlays"`
	TotalDuration      int          `json:"totalDuration"`
	UniqueTracks       int          `json:"uniqueTracks"`
	TopTracks          []Track      `json:"topTracks"`
	TopArtists         []ArtistStat `json:"topArtists"`
	TopAlbums          []AlbumStat  `json:"topAlbums"`
	HourlyDistribution [24]int      `json:"hourlyDistribution"`
}

// UpgradeBackup records a pre-upgrade audio backup so an automated lossless
// replacement can be inspected or rolled back.
type UpgradeBackup struct {
	ID             string     `json:"id"`
	TrackID        string     `json:"trackId"`
	OldTrackID     string     `json:"oldTrackId"`
	Title          string     `json:"title"`
	Artist         string     `json:"artist"`
	Album          string     `json:"album"`
	OldSuffix      string     `json:"oldSuffix"`
	OldBitRate     int        `json:"oldBitRate"`
	OldSize        int64      `json:"oldSize"`
	OldLocation    string     `json:"oldLocation"`
	OldSourceID    string     `json:"oldSourceId"`
	OldSourceType  SourceType `json:"oldSourceType"`
	NewSuffix      string     `json:"newSuffix"`
	NewBitRate     int        `json:"newBitRate"`
	NewSize        int64      `json:"newSize"`
	BackupFile     string     `json:"-"`
	FingerprintSim float64    `json:"fingerprintSim,omitempty"`
	CutoffHz       int        `json:"cutoffHz,omitempty"`
	QualityNote    string     `json:"qualityNote,omitempty"`
	Reason         string     `json:"reason,omitempty"`
	Restored       bool       `json:"restored"`
	CreatedAt      time.Time  `json:"createdAt"`
}

// UpgradeSafetyConfig controls quality/fingerprint gates and rollback backups
// for automated lossless upgrades.
type UpgradeSafetyConfig struct {
	FingerprintGate     bool `json:"fingerprintGate"`
	SpectralGate        bool `json:"spectralGate"`
	DefectGate          bool `json:"defectGate"`
	BackupEnabled       bool `json:"backupEnabled"`
	BackupRetentionDays int  `json:"backupRetentionDays"`
	BackupMaxMB         int  `json:"backupMaxMB"`
}
