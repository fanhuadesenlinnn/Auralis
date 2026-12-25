package scanner

import (
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"openmusic/server/internal/model"
)

var audioExts = map[string]string{
	".mp3":  "audio/mpeg",
	".flac": "audio/flac",
	".m4a":  "audio/mp4",
	".wav":  "audio/wav",
	".ogg":  "audio/ogg",
	".aac":  "audio/aac",
	".opus": "audio/opus",
	".webm": "audio/webm",
}

var coverPriority = []string{
	"cover.jpg", "cover.jpeg", "cover.png", "cover.webp",
	"folder.jpg", "folder.jpeg", "folder.png", "folder.webp",
	"front.jpg", "front.jpeg", "front.png", "front.webp",
}

var lrcLineRe = regexp.MustCompile(`^((?:\[\d{1,2}:\d{2}(?:[.:]\d{1,3})?\])+)(.*)$`)
var lrcTimeRe = regexp.MustCompile(`\[(\d{1,2}):(\d{2})(?:[.:](\d{1,3}))?\]`)
var lrcOffsetRe = regexp.MustCompile(`(?i)^\[offset:\s*([+-]?\d+)\s*\]$`)

// ScanOptions configures per-source album grouping and filename parsing behavior.
type ScanOptions struct {
	AlbumMode       string // "tags" (default) | "folder"
	FilenamePattern string // "title-artist" (default) | "artist-title"
}

// ScanLocalDir recursively indexes supported audio files inside a local directory.
func ScanLocalDir(sourceID, rootDir string) ([]model.Track, error) {
	return ScanLocalDirWithOptions(sourceID, rootDir, ScanOptions{})
}

// ScanLocalDirWithOptions recursively indexes audio files using per-source options.
func ScanLocalDirWithOptions(sourceID, rootDir string, opts ScanOptions) ([]model.Track, error) {
	return ScanLocalDirIncremental(sourceID, rootDir, opts, nil, nil)
}

// ScanLocalDirIncremental recursively indexes audio files, skipping ReadAudioMetadata
// for entries whose (Location, Size, ModifiedAt) match existing[Location] and preserving AddedAt.
func ScanLocalDirIncremental(
	sourceID, rootDir string,
	opts ScanOptions,
	existing map[string]model.Track,
	onProgress func(done, total int, phase string),
) ([]model.Track, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(absRoot)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, os.ErrInvalid
	}

	if onProgress != nil {
		onProgress(0, 0, "discovering")
	}

	type candidate struct {
		path string
		fi   os.FileInfo
	}
	var candidates []candidate

	err = filepath.WalkDir(absRoot, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil // Skip unreadable entries gracefully
		}
		if d.IsDir() {
			// Skip hidden directories
			if p != absRoot && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if _, ok := audioExts[ext]; !ok {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		candidates = append(candidates, candidate{path: p, fi: fi})
		return nil
	})
	if err != nil {
		return nil, err
	}

	total := len(candidates)
	if onProgress != nil {
		onProgress(0, total, "scanning")
	}

	tracks := make([]model.Track, 0, total)
	coverCache := make(map[string]string)
	now := time.Now()

	for i, c := range candidates {
		if existing != nil {
			if prev, ok := existing[c.path]; ok && prev.Size == c.fi.Size() && prev.ModifiedAt.Equal(c.fi.ModTime()) {
				// Reuse cached metadata & preserve AddedAt; refresh sidecar paths.
				dir := filepath.Dir(c.path)
				name := filepath.Base(c.path)
				stem := strings.TrimSuffix(name, filepath.Ext(name))
				prev.CoverPath = findSidecarCover(dir, stem, coverCache)
				prev.LyricsPath = findSidecarLyrics(dir, stem)
				prev.HasCover = prev.CoverPath != "" || prev.EmbeddedCover
				prev.HasLyrics = prev.LyricsPath != ""
				prev.Genre = NormalizeGenre(prev.Genre)
				prev.SourceID = sourceID
				if prev.AddedAt.IsZero() {
					prev.AddedAt = now
				}
				tracks = append(tracks, prev)
				if onProgress != nil {
					onProgress(i+1, total, "scanning")
				}
				continue
			}
		}

		if tr, ok := scanLocalFileWithCache(sourceID, absRoot, c.path, c.fi, coverCache, now, opts); ok {
			if existing != nil {
				if prev, existed := existing[c.path]; existed && !prev.AddedAt.IsZero() {
					tr.AddedAt = prev.AddedAt
				}
			}
			tracks = append(tracks, tr)
		}
		if onProgress != nil {
			onProgress(i+1, total, "scanning")
		}
	}

	if model.NormalizeAlbumMode(opts.AlbumMode) != model.AlbumModeFolder {
		ConsolidateCompilationAlbums(tracks)
	}

	sort.Slice(tracks, func(i, j int) bool {
		if tracks[i].Album != tracks[j].Album {
			return tracks[i].Album < tracks[j].Album
		}
		if tracks[i].TrackNumber != tracks[j].TrackNumber {
			return tracks[i].TrackNumber < tracks[j].TrackNumber
		}
		return tracks[i].Title < tracks[j].Title
	})
	return tracks, nil
}

// ScanLocalFile indexes a single local audio file inside rootDir for incremental library updates.
func ScanLocalFile(sourceID, rootDir, filePath string) (model.Track, error) {
	return ScanLocalFileWithOptions(sourceID, rootDir, filePath, ScanOptions{})
}

// ScanLocalFileWithOptions indexes a single local audio file using per-source options.
func ScanLocalFileWithOptions(sourceID, rootDir, filePath string, opts ScanOptions) (model.Track, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return model.Track{}, err
	}
	absFile, err := filepath.Abs(filePath)
	if err != nil {
		return model.Track{}, err
	}
	fi, err := os.Stat(absFile)
	if err != nil {
		return model.Track{}, err
	}
	if fi.IsDir() {
		return model.Track{}, os.ErrInvalid
	}
	tr, ok := scanLocalFileWithCache(sourceID, absRoot, absFile, fi, make(map[string]string), time.Now(), opts)
	if !ok {
		return model.Track{}, os.ErrInvalid
	}
	return tr, nil
}

func scanLocalFileWithCache(sourceID, absRoot, p string, fi os.FileInfo, coverCache map[string]string, now time.Time, opts ScanOptions) (model.Track, bool) {
	albumMode := model.NormalizeAlbumMode(opts.AlbumMode)
	filenamePattern := model.NormalizeFilenamePattern(opts.FilenamePattern)

	name := filepath.Base(p)
	ext := strings.ToLower(filepath.Ext(name))
	ct, ok := audioExts[ext]
	if !ok {
		return model.Track{}, false
	}
	if ext == ".mp3" {
		if _, isMP4 := ID3MP4Offset(p); isMP4 {
			ext = ".m4a"
			ct = audioExts[".m4a"]
		}
	}

	rel, err := filepath.Rel(absRoot, p)
	if err != nil {
		rel = name
	}

	dir := filepath.Dir(p)
	relDir, _ := filepath.Rel(absRoot, dir)
	relDirSlash := filepath.ToSlash(relDir)
	if relDirSlash == "." || relDirSlash == "" {
		relDirSlash = ""
	}
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	title, artist, trackNum := ParseFilenameWithPattern(stem, filenamePattern)
	folderAlbum, dirArtist := inferFromPath(absRoot, dir)
	album := folderAlbum
	if artist == "" && albumMode != model.AlbumModeFolder {
		artist = dirArtist
	}

	albumArtist := ""
	year := 0
	genre := ""
	discNum := 0
	duration := 0
	bitRate := 0
	rgTrack := 0.0
	rgAlbum := 0.0
	embeddedCover := false
	if meta, ok := ReadAudioMetadata(p); ok {
		if meta.Title != "" {
			title = meta.Title
		}
		if meta.Artist != "" {
			artist = meta.Artist
		}
		if meta.AlbumArtist != "" {
			albumArtist = meta.AlbumArtist
		}
		if albumMode != model.AlbumModeFolder && meta.Album != "" {
			album = meta.Album
		}
		if meta.Year > 0 {
			year = meta.Year
		}
		if meta.Genre != "" {
			genre = NormalizeGenre(meta.Genre)
		}
		if meta.Track > 0 {
			trackNum = meta.Track
		}
		if meta.Disc > 0 {
			discNum = meta.Disc
		}
		if meta.Duration > 0 {
			duration = meta.Duration
		}
		if meta.BitRate > 0 {
			bitRate = meta.BitRate
		}
		rgTrack = meta.ReplayGainTrack
		rgAlbum = meta.ReplayGainAlbum
		embeddedCover = meta.HasEmbeddedArt
	}

	if albumMode == model.AlbumModeFolder {
		album = folderAlbum // empty for root-level files
	}
	if title == "" {
		title = stem
	}
	if artist == "" {
		artist = "Unknown Artist"
	}

	coverPath := findSidecarCover(dir, stem, coverCache)
	lyricsPath := findSidecarLyrics(dir, stem)

	artistID := StableID("ar", strings.ToLower(artist))
	albumID := ""
	if album != "" {
		if albumMode == model.AlbumModeFolder && relDirSlash != "" {
			albumID = StableID("al", sourceID+"|"+relDirSlash)
		} else {
			albumGroupArtist := albumArtist
			if albumGroupArtist == "" {
				albumGroupArtist = artist
			}
			albumID = StableID("al", strings.ToLower(albumGroupArtist)+"|"+strings.ToLower(album))
		}
	}
	trackID := StableID("tr", sourceID+"|"+filepath.ToSlash(rel))

	return model.Track{
		ID:              trackID,
		Title:           title,
		Artist:          artist,
		ArtistID:        artistID,
		AlbumArtist:     albumArtist,
		Album:           album,
		AlbumID:         albumID,
		Genre:           genre,
		Year:            year,
		TrackNumber:     trackNum,
		DiscNumber:      discNum,
		Duration:        duration,
		Size:            fi.Size(),
		BitRate:         bitRate,
		Suffix:          strings.TrimPrefix(ext, "."),
		ContentType:     ct,
		SourceID:        sourceID,
		SourceType:      model.SourceLocal,
		Location:        p,
		CoverPath:       coverPath,
		EmbeddedCover:   embeddedCover,
		HasCover:        coverPath != "" || embeddedCover,
		LyricsPath:      lyricsPath,
		HasLyrics:       lyricsPath != "",
		ReplayGainTrack: rgTrack,
		ReplayGainAlbum: rgAlbum,
		AddedAt:         now,
		ModifiedAt:      fi.ModTime(),
	}, true
}

// ParseLRC parses raw LRC text into sorted timestamped lines, applying any [offset:±ms] tag.
func ParseLRC(raw string) model.LyricsResponse {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	var offsetMs int64
	rawLines := strings.Split(raw, "\n")
	for _, line := range rawLines {
		line = strings.TrimSpace(line)
		if om := lrcOffsetRe.FindStringSubmatch(line); om != nil {
			if v, err := strconv.ParseInt(om[1], 10, 64); err == nil {
				offsetMs = v
			}
		}
	}
	var lines []model.LyricLine
	for _, line := range rawLines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		m := lrcLineRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		text := strings.TrimSpace(m[2])
		timestamps := lrcTimeRe.FindAllStringSubmatch(m[1], -1)
		for _, ts := range timestamps {
			min, _ := strconv.ParseInt(ts[1], 10, 64)
			sec, _ := strconv.ParseInt(ts[2], 10, 64)
			ms := int64(0)
			if ts[3] != "" {
				frac := ts[3]
				for len(frac) < 3 {
					frac += "0"
				}
				if len(frac) > 3 {
					frac = frac[:3]
				}
				ms, _ = strconv.ParseInt(frac, 10, 64)
			}
			totalMs := min*60*1000 + sec*1000 + ms + offsetMs
			if totalMs < 0 {
				totalMs = 0
			}
			lines = append(lines, model.LyricLine{
				TimeMs: totalMs,
				Text:   text,
			})
		}
	}
	sort.SliceStable(lines, func(i, j int) bool {
		return lines[i].TimeMs < lines[j].TimeMs
	})
	return model.LyricsResponse{
		Synced: len(lines) > 0,
		Raw:    raw,
		Lines:  lines,
	}
}

// StableID produces a deterministic short identifier for entities.
func StableID(prefix, key string) string {
	sum := sha1.Sum([]byte(prefix + ":" + key))
	return prefix + "-" + hex.EncodeToString(sum[:8])
}

func inferFromPath(root, dir string) (album, artist string) {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." || rel == "" {
		return "", ""
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) == 1 {
		return parts[0], ""
	}
	return parts[len(parts)-1], parts[len(parts)-2]
}

// ParseFilename extracts track number, artist, and title from a filename stem
// using the legacy "artist - title" ordering.
func ParseFilename(stem string) (title, artist string, trackNum int) {
	return ParseFilenameWithPattern(stem, model.FilenameArtistTitle)
}

// ParseFilenameWithPattern extracts track number, title, and artist using the
// specified pattern ("title-artist" or "artist-title").
func ParseFilenameWithPattern(stem, pattern string) (title, artist string, trackNum int) {
	s := strings.TrimSpace(stem)
	// Strip leading track numbers like "01. ", "01 - ", "01_"
	if len(s) >= 2 && s[0] >= '0' && s[0] <= '9' {
		i := 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i > 0 && i <= 3 && i < len(s) {
			sep := s[i]
			if sep == '.' || sep == '-' || sep == '_' || sep == ' ' {
				n, err := strconv.Atoi(s[:i])
				if err == nil {
					trackNum = n
					s = strings.TrimLeft(s[i:], ".-_ ")
				}
			}
		}
	}
	if parts := strings.SplitN(s, " - ", 2); len(parts) == 2 {
		left := strings.TrimSpace(parts[0])
		right := strings.TrimSpace(parts[1])
		if model.NormalizeFilenamePattern(pattern) == model.FilenameArtistTitle {
			artist = left
			title = right
		} else {
			title = left
			artist = right
		}
	} else {
		title = strings.TrimSpace(s)
	}
	if title == "" {
		title = stem
	}
	return title, artist, trackNum
}

func findSidecarCover(dir, stem string, cache map[string]string) string {
	// Track-specific cover first
	for _, ext := range []string{".jpg", ".jpeg", ".png", ".webp"} {
		candidate := filepath.Join(dir, stem+ext)
		if fi, err := os.Stat(candidate); err == nil && !fi.IsDir() {
			return candidate
		}
	}
	if cached, ok := cache[dir]; ok {
		return cached
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		cache[dir] = ""
		return ""
	}
	byLower := make(map[string]string, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			byLower[strings.ToLower(e.Name())] = filepath.Join(dir, e.Name())
		}
	}
	for _, name := range coverPriority {
		if p, ok := byLower[name]; ok {
			cache[dir] = p
			return p
		}
	}
	cache[dir] = ""
	return ""
}

func findSidecarLyrics(dir, stem string) string {
	for _, name := range []string{stem + ".lrc", stem + ".LRC"} {
		candidate := filepath.Join(dir, name)
		if fi, err := os.Stat(candidate); err == nil && !fi.IsDir() {
			return candidate
		}
	}
	return ""
}

func decodeID3Text(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	enc := b[0]
	data := b[1:]
	var s string
	switch enc {
	case 0: // ISO-8859-1 / ASCII
		s = string(data)
	case 1: // UTF-16 with BOM
		s = decodeUTF16(data)
	case 2: // UTF-16BE without BOM
		s = decodeUTF16WithOrder(data, binary.BigEndian)
	case 3: // UTF-8
		s = string(data)
	default:
		s = string(data)
	}
	return strings.TrimSpace(strings.TrimRight(s, "\x00"))
}

func decodeUTF16(data []byte) string {
	if len(data) < 2 {
		return ""
	}
	var order binary.ByteOrder = binary.LittleEndian
	if data[0] == 0xFE && data[1] == 0xFF {
		order = binary.BigEndian
		data = data[2:]
	} else if data[0] == 0xFF && data[1] == 0xFE {
		order = binary.LittleEndian
		data = data[2:]
	}
	return decodeUTF16WithOrder(data, order)
}

func decodeUTF16WithOrder(data []byte, order binary.ByteOrder) string {
	if len(data) < 2 {
		return ""
	}
	u16 := make([]uint16, 0, len(data)/2)
	for i := 0; i+1 < len(data); i += 2 {
		v := order.Uint16(data[i : i+2])
		if v == 0 {
			break
		}
		u16 = append(u16, v)
	}
	return string(utf16.Decode(u16))
}
