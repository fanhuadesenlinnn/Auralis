package scanner

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// AudioMeta holds unified metadata extracted from MP3 (ID3v2), FLAC, MP4/M4A, or Ogg/Opus files.
type AudioMeta struct {
	Title           string
	Artist          string
	AlbumArtist     string
	Album           string
	Genre           string
	Year            int
	Track           int
	Disc            int
	Duration        int     // seconds
	BitRate         int     // kbps
	ReplayGainTrack float64 // dB
	ReplayGainAlbum float64 // dB
	HasEmbeddedArt  bool
	ContainerExt    string // sniffed container, including the leading dot, when it differs from the filename
}

// ID3MP4Offset reports whether path starts with an ID3v2 tag followed by an
// ISO BMFF (MP4/M4A) ftyp box, and if so returns the byte offset where the
// MP4 container starts. Some collection files carry a .mp3 extension but
// actually hold an AAC-in-MP4 payload with an ID3 tag prepended.
func ID3MP4Offset(path string) (int64, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	var hdr [10]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return 0, false
	}
	if string(hdr[:3]) != "ID3" {
		return 0, false
	}
	size := (int64(hdr[6]&0x7f) << 21) | (int64(hdr[7]&0x7f) << 14) | (int64(hdr[8]&0x7f) << 7) | int64(hdr[9]&0x7f)
	if size <= 0 {
		return 0, false
	}
	off := int64(10) + size
	if hdr[5]&0x10 != 0 { // ID3v2.4 footer present
		off += 10
	}
	var box [8]byte
	if _, err := f.ReadAt(box[:], off); err != nil {
		return 0, false
	}
	if string(box[4:8]) != "ftyp" {
		return 0, false
	}
	return off, true
}

// ReadAudioMetadata inspects a local audio file and parses embedded tags & cover presence.
func ReadAudioMetadata(path string) (AudioMeta, bool) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".mp3":
		meta, ok := readID3v2Full(path)
		if off, isMP4 := ID3MP4Offset(path); isMP4 {
			if mm, ok2 := readMP4MetaAt(path, off); ok2 {
				if mm.Duration > 0 {
					meta.Duration = mm.Duration
				}
				if mm.BitRate > 0 {
					meta.BitRate = mm.BitRate
				}
				if meta.Title == "" {
					meta.Title = mm.Title
				}
				if meta.Artist == "" {
					meta.Artist = mm.Artist
				}
				if meta.AlbumArtist == "" {
					meta.AlbumArtist = mm.AlbumArtist
				}
				if meta.Album == "" {
					meta.Album = mm.Album
				}
				if meta.Genre == "" {
					meta.Genre = mm.Genre
				}
				if meta.Year == 0 {
					meta.Year = mm.Year
				}
				if meta.Track == 0 {
					meta.Track = mm.Track
				}
				return meta, true
			}
		}
		if meta.Duration == 0 || meta.BitRate == 0 {
			if dur, br, ok2 := readMP3DurationAndBitrate(path); ok2 {
				if meta.Duration == 0 && dur > 0 {
					meta.Duration = dur
				}
				if meta.BitRate == 0 && br > 0 {
					meta.BitRate = br
				}
				ok = true
			}
		}
		return meta, ok
	case ".flac":
		return readFLACMeta(path)
	case ".m4a", ".mp4", ".aac":
		return readMP4Meta(path)
	case ".ogg", ".opus":
		return readOggMeta(path)
	default:
		return AudioMeta{}, false
	}
}

// ExtractEmbeddedCover extracts embedded cover art bytes and MIME type from MP3 (APIC/PIC),
// FLAC (PICTURE), or MP4/M4A/AAC (covr) files on demand.
func ExtractEmbeddedCover(path string) ([]byte, string, bool) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".mp3":
		if img, mime, ok := extractID3Cover(path); ok {
			return img, mime, true
		}
		if off, isMP4 := ID3MP4Offset(path); isMP4 {
			return extractMP4CoverAt(path, off)
		}
		return nil, "", false
	case ".flac":
		return extractFLACCover(path)
	case ".m4a", ".mp4", ".aac":
		if img, mime, ok := extractMP4Cover(path); ok {
			return img, mime, true
		}
		return extractID3Cover(path)
	default:
		if img, mime, ok := extractID3Cover(path); ok {
			return img, mime, true
		}
		if img, mime, ok := extractFLACCover(path); ok {
			return img, mime, true
		}
		return extractMP4Cover(path)
	}
}

// ExtractEmbeddedCoverFromBytes extracts embedded cover art from an in-memory prefix
// buffer (e.g. WebDAV HTTP Range response).
func ExtractEmbeddedCoverFromBytes(ext string, data []byte) ([]byte, string, bool) {
	if len(data) < 16 {
		return nil, "", false
	}
	ext = strings.ToLower(ext)
	if ext != "" && !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	switch {
	case len(data) >= 4 && string(data[:4]) == "fLaC":
		return extractFLACCoverFromBytes(data)
	case len(data) >= 10 && string(data[:3]) == "ID3":
		if img, mime, ok := extractID3CoverFromBytes(data); ok {
			return img, mime, true
		}
		tagSize := int(data[6]&0x7f)<<21 | int(data[7]&0x7f)<<14 | int(data[8]&0x7f)<<7 | int(data[9]&0x7f)
		off := 10 + tagSize
		if data[5]&0x10 != 0 {
			off += 10
		}
		if off+8 <= len(data) && string(data[off+4:off+8]) == "ftyp" {
			return extractMP4CoverFromBytes(data[off:])
		}
		return nil, "", false
	case ext == ".m4a" || ext == ".mp4" || ext == ".aac" || (len(data) >= 8 && string(data[4:8]) == "ftyp"):
		return extractMP4CoverFromBytes(data)
	default:
		return nil, "", false
	}
}

func parseGainDB(raw string) (float64, bool) {
	s := strings.TrimSpace(strings.ToLower(raw))
	s = strings.TrimSuffix(s, "db")
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func parseSlashInt(raw string) int {
	s := strings.TrimSpace(raw)
	if idx := strings.IndexByte(s, '/'); idx >= 0 {
		s = s[:idx]
	}
	v, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || v <= 0 {
		return 0
	}
	return v
}

func parseYear(raw string) int {
	s := strings.TrimSpace(raw)
	if len(s) >= 4 {
		if y, err := strconv.Atoi(s[:4]); err == nil && y >= 1900 && y <= 2100 {
			return y
		}
	}
	return 0
}

// SniffAudioExt reports the container from magic bytes. ID3-prefixed MP4 is
// recognized as .m4a, and AAC ADTS (layer bits 00) as .aac.
func SniffAudioExt(data []byte) string {
	if len(data) < 4 {
		return ""
	}
	if bytes.HasPrefix(data, []byte("fLaC")) {
		return ".flac"
	}
	if bytes.HasPrefix(data, []byte("OggS")) {
		return ".ogg"
	}
	if bytes.HasPrefix(data, []byte("ID3")) && len(data) >= 10 {
		size := int(data[6]&0x7f)<<21 | int(data[7]&0x7f)<<14 | int(data[8]&0x7f)<<7 | int(data[9]&0x7f)
		restAt := 10 + size
		rest := data
		if restAt > 0 && restAt < len(data) {
			rest = data[restAt:]
		} else {
			rest = nil
		}
		if len(rest) >= 8 && bytes.Equal(rest[4:8], []byte("ftyp")) {
			return ".m4a"
		}
		if len(rest) >= 2 && rest[0] == 0xFF && rest[1]&0xE0 == 0xE0 {
			if rest[1]&0x06 == 0 {
				return ".aac"
			}
			return ".mp3"
		}
		return ".mp3"
	}
	if len(data) >= 12 && bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WAVE")) {
		return ".wav"
	}
	if len(data) >= 8 && bytes.Equal(data[4:8], []byte("ftyp")) {
		return ".m4a"
	}
	if data[0] == 0xFF && data[1]&0xE0 == 0xE0 {
		if data[1]&0x06 == 0 {
			return ".aac"
		}
		return ".mp3"
	}
	return ""
}

// ParseAudioMetaFromBytes parses embedded metadata (ID3v2/MP3, FLAC, MP4, or Ogg/Opus header)
// from an in-memory prefix buffer (e.g. HTTP Range bytes from WebDAV).
func ParseAudioMetaFromBytes(ext string, data []byte, totalSize int64) (AudioMeta, bool) {
	if len(data) < 4 {
		return AudioMeta{}, false
	}
	ext = strings.ToLower(ext)
	if ext != "" && !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	switch ext {
	case ".mp3":
		meta, ok := parseID3v2FromBytes(data)
		if meta.Duration == 0 || meta.BitRate == 0 {
			if dur, br, ok2 := parseMP3DurationFromBytes(data, totalSize); ok2 {
				if meta.Duration == 0 && dur > 0 {
					meta.Duration = dur
				}
				if meta.BitRate == 0 && br > 0 {
					meta.BitRate = br
				}
				ok = true
			}
		}
		return meta, ok
	case ".flac":
		return parseFLACFromBytes(data, totalSize)
	case ".m4a", ".mp4", ".aac":
		return parseMP4FromBytes(data, totalSize)
	case ".ogg", ".opus":
		return parseOggFromBytes(data, totalSize)
	default:
		if len(data) >= 4 && string(data[:4]) == "fLaC" {
			return parseFLACFromBytes(data, totalSize)
		}
		if len(data) >= 4 && string(data[:4]) == "OggS" {
			return parseOggFromBytes(data, totalSize)
		}
		if len(data) >= 10 && string(data[:3]) == "ID3" {
			meta, ok := parseID3v2FromBytes(data)
			if meta.Duration == 0 || meta.BitRate == 0 {
				if dur, br, ok2 := parseMP3DurationFromBytes(data, totalSize); ok2 {
					if meta.Duration == 0 && dur > 0 {
						meta.Duration = dur
					}
					if meta.BitRate == 0 && br > 0 {
						meta.BitRate = br
					}
					ok = true
				}
			}
			return meta, ok
		}
		return AudioMeta{}, false
	}
}

func skipID3ExtendedHeader(buf []byte, ver, flags byte) []byte {
	if flags&0x40 == 0 || len(buf) < 6 {
		return buf
	}
	extSize := id3FrameSize(buf[:4], ver)
	if ver == 3 {
		extSize += 4
	}
	if extSize > 0 && extSize < len(buf) {
		return buf[extSize:]
	}
	return buf
}

func parseID3v2FromBytes(data []byte) (AudioMeta, bool) {
	if len(data) < 10 || string(data[:3]) != "ID3" {
		return AudioMeta{}, false
	}
	ver := data[3]
	if ver != 2 && ver != 3 && ver != 4 {
		return AudioMeta{}, false
	}
	tagSize := int(data[6]&0x7f)<<21 | int(data[7]&0x7f)<<14 | int(data[8]&0x7f)<<7 | int(data[9]&0x7f)
	if tagSize <= 0 {
		return AudioMeta{}, false
	}
	end := 10 + tagSize
	if end > len(data) {
		end = len(data)
	}
	frames := skipID3ExtendedHeader(data[10:end], ver, data[5])
	return parseID3v2Frames(frames, ver), true
}

func parseID3v2Frames(buf []byte, ver byte) AudioMeta {
	var out AudioMeta
	if ver == 2 {
		pos := 0
		for pos+6 <= len(buf) {
			frameID := string(buf[pos : pos+3])
			if frameID[0] == 0 {
				break
			}
			frameSize := int(buf[pos+3])<<16 | int(buf[pos+4])<<8 | int(buf[pos+5])
			pos += 6
			if frameID == "PIC" && frameSize > 6 {
				out.HasEmbeddedArt = true
			}
			if frameSize <= 0 || pos+frameSize > len(buf) {
				break
			}
			pos += frameSize
		}
		return out
	}
	pos := 0
	for pos+10 <= len(buf) {
		frameID := string(buf[pos : pos+4])
		if frameID[0] == 0 {
			break
		}
		frameSize := id3FrameSizeSafe(buf, pos, ver)
		pos += 10
		if frameID == "APIC" && frameSize > 16 {
			out.HasEmbeddedArt = true
		}
		if frameSize <= 0 || pos+frameSize > len(buf) {
			break
		}
		payload := buf[pos : pos+frameSize]
		pos += frameSize

		switch frameID {
		case "TIT2":
			out.Title = decodeID3Text(payload)
		case "TPE1":
			out.Artist = decodeID3Text(payload)
		case "TPE2":
			out.AlbumArtist = decodeID3Text(payload)
		case "TALB":
			out.Album = decodeID3Text(payload)
		case "TCON":
			rawGenre := decodeID3Text(payload)
			if decoded, ok := DecodeID3v1Genre(rawGenre); ok {
				out.Genre = decoded
			} else {
				out.Genre = rawGenre
			}
		case "TYER", "TDRC":
			if y := parseYear(decodeID3Text(payload)); y > 0 {
				out.Year = y
			}
		case "TRCK":
			if tr := parseSlashInt(decodeID3Text(payload)); tr > 0 {
				out.Track = tr
			}
		case "TPOS":
			if d := parseSlashInt(decodeID3Text(payload)); d > 0 {
				out.Disc = d
			}
		case "TLEN":
			if ms, err := strconv.Atoi(decodeID3Text(payload)); err == nil && ms > 0 {
				out.Duration = ms / 1000
			}
		case "APIC":
			if _, _, ok := parseAPICPayload(payload); ok {
				out.HasEmbeddedArt = true
			}
		case "TXXX":
			k, v := decodeID3TXXX(payload)
			switch strings.ToUpper(strings.TrimSpace(k)) {
			case "REPLAYGAIN_TRACK_GAIN":
				if g, ok := parseGainDB(v); ok {
					out.ReplayGainTrack = g
				}
			case "REPLAYGAIN_ALBUM_GAIN":
				if g, ok := parseGainDB(v); ok {
					out.ReplayGainAlbum = g
				}
			}
		}
	}
	return out
}

func parseFLACFromBytes(data []byte, totalSize int64) (AudioMeta, bool) {
	if len(data) < 8 || string(data[:4]) != "fLaC" {
		return AudioMeta{}, false
	}
	var out AudioMeta
	pos := 4
	parsedAny := false
	for pos+4 <= len(data) {
		isLast := (data[pos] & 0x80) != 0
		blockType := data[pos] & 0x7f
		blockLen := int(data[pos+1])<<16 | int(data[pos+2])<<8 | int(data[pos+3])
		pos += 4
		if blockLen < 0 || blockLen > 16*1024*1024 {
			break
		}
		if blockType == 6 { // PICTURE (mark present even if image payload truncated)
			out.HasEmbeddedArt = true
			parsedAny = true
		}
		if pos+blockLen > len(data) {
			break
		}
		block := data[pos : pos+blockLen]
		pos += blockLen
		switch blockType {
		case 0: // STREAMINFO
			if blockLen >= 34 {
				sampleRate := uint32(block[10])<<12 | uint32(block[11])<<4 | uint32(block[12]>>4)
				totalSamples := uint64(block[13]&0x0f)<<32 | uint64(binary.BigEndian.Uint32(block[14:18]))
				if sampleRate > 0 && totalSamples > 0 {
					out.Duration = int(totalSamples / uint64(sampleRate))
					if out.Duration > 0 && totalSize > 0 {
						out.BitRate = int((totalSize * 8) / int64(out.Duration) / 1000)
					}
				}
				parsedAny = true
			}
		case 4: // VORBIS_COMMENT
			parseVorbisComments(block, &out)
			parsedAny = true
		}
		if isLast {
			break
		}
	}
	return out, parsedAny
}

func parseMP4FromBytes(data []byte, totalSize int64) (AudioMeta, bool) {
	if len(data) < 16 {
		return AudioMeta{}, false
	}
	var out AudioMeta
	r := bytes.NewReader(data)
	found := parseMP4ContainerAt(r, 0, int64(len(data)), &out, nil, nil)
	if out.Duration > 0 && totalSize > 0 {
		out.BitRate = int((totalSize * 8) / int64(out.Duration) / 1000)
	}
	return out, found
}

// --- ID3v2 (MP3) ---

func readID3v2Full(path string) (AudioMeta, bool) {
	buf, ver, ok := readID3v2TagBytes(path, 2*1024*1024)
	if !ok {
		return AudioMeta{}, false
	}
	return parseID3v2Frames(buf, ver), true
}

func extractID3Cover(path string) ([]byte, string, bool) {
	buf, ver, ok := readID3v2TagBytes(path, 8*1024*1024)
	if !ok {
		return nil, "", false
	}
	return extractID3CoverFromTagBuf(buf, ver)
}

func extractID3CoverFromBytes(data []byte) ([]byte, string, bool) {
	if len(data) < 10 || string(data[:3]) != "ID3" {
		return nil, "", false
	}
	ver := data[3]
	if ver != 2 && ver != 3 && ver != 4 {
		return nil, "", false
	}
	tagSize := int(data[6]&0x7f)<<21 | int(data[7]&0x7f)<<14 | int(data[8]&0x7f)<<7 | int(data[9]&0x7f)
	if tagSize <= 0 {
		return nil, "", false
	}
	end := 10 + tagSize
	if end > len(data) {
		end = len(data)
	}
	frames := skipID3ExtendedHeader(data[10:end], ver, data[5])
	return extractID3CoverFromTagBuf(frames, ver)
}

func extractID3CoverFromTagBuf(buf []byte, ver byte) ([]byte, string, bool) {
	if ver == 2 {
		pos := 0
		for pos+6 <= len(buf) {
			frameID := string(buf[pos : pos+3])
			if frameID[0] == 0 {
				break
			}
			frameSize := int(buf[pos+3])<<16 | int(buf[pos+4])<<8 | int(buf[pos+5])
			pos += 6
			if frameSize <= 0 || pos+frameSize > len(buf) {
				break
			}
			payload := buf[pos : pos+frameSize]
			pos += frameSize
			if frameID == "PIC" {
				if img, mime, ok := parseID3v22PIC(payload); ok {
					return img, mime, true
				}
			}
		}
		return nil, "", false
	}
	pos := 0
	for pos+10 <= len(buf) {
		frameID := string(buf[pos : pos+4])
		if frameID[0] == 0 {
			break
		}
		frameSize := id3FrameSizeSafe(buf, pos, ver)
		pos += 10
		if frameSize <= 0 || pos+frameSize > len(buf) {
			break
		}
		payload := buf[pos : pos+frameSize]
		pos += frameSize
		if frameID == "APIC" {
			if img, mime, ok := parseAPICPayload(payload); ok {
				return img, mime, true
			}
		}
	}
	return nil, "", false
}

func parseID3v22PIC(payload []byte) ([]byte, string, bool) {
	if len(payload) < 8 {
		return nil, "", false
	}
	enc := payload[0]
	fmtStr := strings.ToUpper(strings.TrimSpace(string(payload[1:4])))
	mime := "image/jpeg"
	if fmtStr == "PNG" {
		mime = "image/png"
	}
	afterType := payload[5:]
	var imgData []byte
	if enc == 1 || enc == 2 {
		for i := 0; i+1 < len(afterType); i += 2 {
			if afterType[i] == 0 && afterType[i+1] == 0 {
				imgData = afterType[i+2:]
				break
			}
		}
	} else {
		if descEnd := bytes.IndexByte(afterType, 0); descEnd >= 0 && descEnd+1 < len(afterType) {
			imgData = afterType[descEnd+1:]
		}
	}
	if len(imgData) < 16 {
		return nil, "", false
	}
	return imgData, mime, true
}

func readID3v2TagBytes(path string, maxBytes int) ([]byte, byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, false
	}
	defer f.Close()

	var hdr [10]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return nil, 0, false
	}
	if string(hdr[0:3]) != "ID3" {
		return nil, 0, false
	}
	ver := hdr[3]
	if ver != 2 && ver != 3 && ver != 4 {
		return nil, 0, false
	}
	tagSize := int(hdr[6]&0x7f)<<21 | int(hdr[7]&0x7f)<<14 | int(hdr[8]&0x7f)<<7 | int(hdr[9]&0x7f)
	if tagSize <= 0 {
		return nil, 0, false
	}
	if tagSize > maxBytes {
		tagSize = maxBytes
	}
	buf := make([]byte, tagSize)
	n, _ := io.ReadFull(f, buf)
	return skipID3ExtendedHeader(buf[:n], ver, hdr[5]), ver, true
}

func id3FrameSize(b []byte, ver byte) int {
	if ver == 4 {
		return int(b[0]&0x7f)<<21 | int(b[1]&0x7f)<<14 | int(b[2]&0x7f)<<7 | int(b[3]&0x7f)
	}
	return int(binary.BigEndian.Uint32(b))
}

func id3FrameSizeSafe(buf []byte, pos int, ver byte) int {
	size := id3FrameSize(buf[pos+4:pos+8], ver)
	if ver == 4 {
		// Some taggers mistakenly write big-endian sizes in ID3v2.4 frames.
		rawBE := int(binary.BigEndian.Uint32(buf[pos+4 : pos+8]))
		if rawBE != size && (size <= 0 || pos+10+size > len(buf)) && rawBE > 0 && pos+10+rawBE <= len(buf) {
			return rawBE
		}
	}
	return size
}

func decodeID3TXXX(payload []byte) (string, string) {
	if len(payload) < 2 {
		return "", ""
	}
	enc := payload[0]
	rest := payload[1:]
	if enc == 1 || enc == 2 {
		// Find double-null terminator on 2-byte boundary
		for i := 0; i+1 < len(rest); i += 2 {
			if rest[i] == 0 && rest[i+1] == 0 {
				k := decodeID3Text(append([]byte{enc}, rest[:i]...))
				v := decodeID3Text(append([]byte{enc}, rest[i+2:]...))
				return k, v
			}
		}
		return "", ""
	}
	idx := bytes.IndexByte(rest, 0)
	if idx < 0 {
		return "", ""
	}
	return strings.TrimSpace(string(rest[:idx])), strings.TrimSpace(strings.TrimRight(string(rest[idx+1:]), "\x00"))
}

func parseAPICPayload(payload []byte) ([]byte, string, bool) {
	if len(payload) < 6 {
		return nil, "", false
	}
	enc := payload[0]
	rest := payload[1:]
	mimeEnd := bytes.IndexByte(rest, 0)
	if mimeEnd < 0 || mimeEnd+2 >= len(rest) {
		return nil, "", false
	}
	mime := strings.TrimSpace(string(rest[:mimeEnd]))
	if mime == "" || mime == "-->" {
		mime = "image/jpeg"
	}
	// Skip MIME null + picture type byte
	afterType := rest[mimeEnd+2:]
	var imgData []byte
	if enc == 1 || enc == 2 {
		for i := 0; i+1 < len(afterType); i += 2 {
			if afterType[i] == 0 && afterType[i+1] == 0 {
				imgData = afterType[i+2:]
				break
			}
		}
	} else {
		descEnd := bytes.IndexByte(afterType, 0)
		if descEnd >= 0 && descEnd+1 < len(afterType) {
			imgData = afterType[descEnd+1:]
		}
	}
	if len(imgData) < 16 {
		return nil, "", false
	}
	return imgData, mime, true
}

// --- FLAC (STREAMINFO + VORBIS_COMMENT + PICTURE) ---

func readFLACMeta(path string) (AudioMeta, bool) {
	f, err := os.Open(path)
	if err != nil {
		return AudioMeta{}, false
	}
	defer f.Close()

	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil || string(magic[:]) != "fLaC" {
		return AudioMeta{}, false
	}
	var out AudioMeta
	var fiSize int64
	if fi, err := f.Stat(); err == nil {
		fiSize = fi.Size()
	}

	for {
		var hdr [4]byte
		if _, err := io.ReadFull(f, hdr[:]); err != nil {
			break
		}
		isLast := (hdr[0] & 0x80) != 0
		blockType := hdr[0] & 0x7f
		blockLen := int(hdr[1])<<16 | int(hdr[2])<<8 | int(hdr[3])
		if blockLen < 0 || blockLen > 16*1024*1024 {
			break
		}

		switch blockType {
		case 0: // STREAMINFO
			if blockLen >= 34 {
				buf := make([]byte, blockLen)
				if _, err := io.ReadFull(f, buf); err == nil {
					sampleRate := uint32(buf[10])<<12 | uint32(buf[11])<<4 | uint32(buf[12]>>4)
					totalSamples := uint64(buf[13]&0x0f)<<32 | uint64(binary.BigEndian.Uint32(buf[14:18]))
					if sampleRate > 0 && totalSamples > 0 {
						out.Duration = int(totalSamples / uint64(sampleRate))
						if out.Duration > 0 && fiSize > 0 {
							out.BitRate = int((fiSize * 8) / int64(out.Duration) / 1000)
						}
					}
				}
			} else {
				_, _ = f.Seek(int64(blockLen), io.SeekCurrent)
			}
		case 4: // VORBIS_COMMENT
			buf := make([]byte, blockLen)
			if _, err := io.ReadFull(f, buf); err == nil {
				parseVorbisComments(buf, &out)
			}
		case 6: // PICTURE
			out.HasEmbeddedArt = true
			_, _ = f.Seek(int64(blockLen), io.SeekCurrent)
		default:
			_, _ = f.Seek(int64(blockLen), io.SeekCurrent)
		}
		if isLast {
			break
		}
	}
	return out, true
}

func extractFLACCover(path string) ([]byte, string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "", false
	}
	defer f.Close()

	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil || string(magic[:]) != "fLaC" {
		return nil, "", false
	}
	for {
		var hdr [4]byte
		if _, err := io.ReadFull(f, hdr[:]); err != nil {
			break
		}
		isLast := (hdr[0] & 0x80) != 0
		blockType := hdr[0] & 0x7f
		blockLen := int(hdr[1])<<16 | int(hdr[2])<<8 | int(hdr[3])
		if blockLen < 0 || blockLen > 16*1024*1024 {
			break
		}
		if blockType == 6 && blockLen > 32 {
			buf := make([]byte, blockLen)
			if _, err := io.ReadFull(f, buf); err == nil {
				if img, mime, ok := parseFLACPictureBlock(buf); ok {
					return img, mime, true
				}
			}
		} else {
			_, _ = f.Seek(int64(blockLen), io.SeekCurrent)
		}
		if isLast {
			break
		}
	}
	return nil, "", false
}

func extractFLACCoverFromBytes(data []byte) ([]byte, string, bool) {
	if len(data) < 8 || string(data[:4]) != "fLaC" {
		return nil, "", false
	}
	pos := 4
	for pos+4 <= len(data) {
		isLast := (data[pos] & 0x80) != 0
		blockType := data[pos] & 0x7f
		blockLen := int(data[pos+1])<<16 | int(data[pos+2])<<8 | int(data[pos+3])
		pos += 4
		if blockLen < 0 || pos+blockLen > len(data) {
			break
		}
		if blockType == 6 && blockLen > 32 {
			if img, mime, ok := parseFLACPictureBlock(data[pos : pos+blockLen]); ok {
				return img, mime, true
			}
		}
		pos += blockLen
		if isLast {
			break
		}
	}
	return nil, "", false
}

func parseVorbisComments(buf []byte, out *AudioMeta) {
	if len(buf) < 8 {
		return
	}
	vendorLen := int(binary.LittleEndian.Uint32(buf[0:4]))
	pos := 4 + vendorLen
	if pos+4 > len(buf) {
		return
	}
	count := int(binary.LittleEndian.Uint32(buf[pos : pos+4]))
	pos += 4
	for i := 0; i < count && pos+4 <= len(buf); i++ {
		cLen := int(binary.LittleEndian.Uint32(buf[pos : pos+4]))
		pos += 4
		if cLen < 0 || pos+cLen > len(buf) {
			break
		}
		entry := string(buf[pos : pos+cLen])
		pos += cLen
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		key := strings.ToUpper(strings.TrimSpace(entry[:eq]))
		val := strings.TrimSpace(entry[eq+1:])
		switch key {
		case "TITLE":
			out.Title = val
		case "ARTIST":
			out.Artist = val
		case "ALBUMARTIST", "ALBUM ARTIST":
			out.AlbumArtist = val
		case "ALBUM":
			out.Album = val
		case "GENRE":
			out.Genre = val
		case "DATE", "YEAR":
			if y := parseYear(val); y > 0 {
				out.Year = y
			}
		case "TRACKNUMBER":
			if tr := parseSlashInt(val); tr > 0 {
				out.Track = tr
			}
		case "DISCNUMBER":
			if d := parseSlashInt(val); d > 0 {
				out.Disc = d
			}
		case "REPLAYGAIN_TRACK_GAIN":
			if g, ok := parseGainDB(val); ok {
				out.ReplayGainTrack = g
			}
		case "REPLAYGAIN_ALBUM_GAIN":
			if g, ok := parseGainDB(val); ok {
				out.ReplayGainAlbum = g
			}
		}
	}
}

func parseFLACPictureBlock(buf []byte) ([]byte, string, bool) {
	if len(buf) < 32 {
		return nil, "", false
	}
	pos := 4 // skip picture type
	mimeLen := int(binary.BigEndian.Uint32(buf[pos : pos+4]))
	pos += 4
	if mimeLen < 0 || pos+mimeLen+4 > len(buf) {
		return nil, "", false
	}
	mime := string(buf[pos : pos+mimeLen])
	if mime == "" {
		mime = "image/jpeg"
	}
	pos += mimeLen
	descLen := int(binary.BigEndian.Uint32(buf[pos : pos+4]))
	pos += 4 + descLen + 16 // skip description + width/height/depth/colors
	if pos+4 > len(buf) {
		return nil, "", false
	}
	imgLen := int(binary.BigEndian.Uint32(buf[pos : pos+4]))
	pos += 4
	if imgLen <= 0 || pos+imgLen > len(buf) {
		return nil, "", false
	}
	return buf[pos : pos+imgLen], mime, true
}

// --- MP4 / M4A (moov -> mvhd / udta -> meta -> ilst) ---

func readMP4Meta(path string) (AudioMeta, bool) {
	return readMP4MetaAt(path, 0)
}

func readMP4MetaAt(path string, start int64) (AudioMeta, bool) {
	f, err := os.Open(path)
	if err != nil {
		return AudioMeta{}, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return AudioMeta{}, false
	}
	if start < 0 || start >= fi.Size() {
		return AudioMeta{}, false
	}
	var out AudioMeta
	found := parseMP4Container(f, start, fi.Size(), &out, nil, nil)
	if out.Duration > 0 && fi.Size()-start > 0 {
		out.BitRate = int(((fi.Size() - start) * 8) / int64(out.Duration) / 1000)
	}
	return out, found
}

func extractMP4Cover(path string) ([]byte, string, bool) {
	return extractMP4CoverAt(path, 0)
}

func extractMP4CoverAt(path string, start int64) ([]byte, string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "", false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || start >= fi.Size() {
		return nil, "", false
	}
	var img []byte
	var mime string
	parseMP4Container(f, start, fi.Size(), nil, &img, &mime)
	if len(img) > 0 {
		return img, mime, true
	}
	return nil, "", false
}

func extractMP4CoverFromBytes(data []byte) ([]byte, string, bool) {
	if len(data) < 16 {
		return nil, "", false
	}
	var img []byte
	var mime string
	parseMP4ContainerAt(bytes.NewReader(data), 0, int64(len(data)), nil, &img, &mime)
	if len(img) > 0 {
		return img, mime, true
	}
	return nil, "", false
}

func parseMP4Container(f *os.File, start, end int64, out *AudioMeta, coverOut *[]byte, mimeOut *string) bool {
	return parseMP4ContainerAt(f, start, end, out, coverOut, mimeOut)
}

func parseMP4ContainerAt(f io.ReaderAt, start, end int64, out *AudioMeta, coverOut *[]byte, mimeOut *string) bool {
	pos := start
	found := false
	var hdr [8]byte
	for pos+8 <= end {
		if _, err := f.ReadAt(hdr[:], pos); err != nil {
			break
		}
		size := int64(binary.BigEndian.Uint32(hdr[0:4]))
		atomType := string(hdr[4:8])
		hdrLen := int64(8)
		if size == 1 && pos+16 <= end {
			var ext [8]byte
			if _, err := f.ReadAt(ext[:], pos+8); err != nil {
				break
			}
			size = int64(binary.BigEndian.Uint64(ext[:]))
			hdrLen = 16
		} else if size == 0 {
			size = end - pos
		}
		if size < hdrLen || pos+size > end {
			break
		}
		bodyStart := pos + hdrLen
		bodyEnd := pos + size

		switch atomType {
		case "moov", "udta":
			if parseMP4ContainerAt(f, bodyStart, bodyEnd, out, coverOut, mimeOut) {
				found = true
			}
		case "meta":
			// meta is a FullBox (4-byte version+flags before children)
			if bodyStart+4 < bodyEnd {
				if parseMP4ContainerAt(f, bodyStart+4, bodyEnd, out, coverOut, mimeOut) {
					found = true
				}
			}
		case "mvhd":
			if out != nil && bodyEnd-bodyStart >= 24 {
				buf := make([]byte, 32)
				n, _ := f.ReadAt(buf, bodyStart)
				if n >= 20 {
					ver := buf[0]
					if ver == 0 && n >= 20 {
						timescale := binary.BigEndian.Uint32(buf[12:16])
						dur := binary.BigEndian.Uint32(buf[16:20])
						if timescale > 0 {
							out.Duration = int(dur / timescale)
							found = true
						}
					} else if ver == 1 && n >= 32 {
						timescale := binary.BigEndian.Uint32(buf[20:24])
						dur := binary.BigEndian.Uint64(buf[24:32])
						if timescale > 0 {
							out.Duration = int(dur / uint64(timescale))
							found = true
						}
					}
				}
			}
		case "ilst":
			if parseMP4Ilst(f, bodyStart, bodyEnd, out, coverOut, mimeOut) {
				found = true
			}
		}
		pos += size
	}
	return found
}

func parseMP4Ilst(f io.ReaderAt, start, end int64, out *AudioMeta, coverOut *[]byte, mimeOut *string) bool {
	pos := start
	found := false
	var hdr [8]byte
	for pos+8 <= end {
		if _, err := f.ReadAt(hdr[:], pos); err != nil {
			break
		}
		size := int64(binary.BigEndian.Uint32(hdr[0:4]))
		atomType := string(hdr[4:8])
		if size < 8 || pos+size > end {
			break
		}
		if atomType == "----" {
			if _, name, val, ok := readMP4FreeformAtom(f, pos+8, pos+size); ok && out != nil {
				switch strings.ToLower(strings.TrimSpace(name)) {
				case "replaygain_track_gain":
					if g, gok := parseGainDB(val); gok {
						out.ReplayGainTrack = g
						found = true
					}
				case "replaygain_album_gain":
					if g, gok := parseGainDB(val); gok {
						out.ReplayGainAlbum = g
						found = true
					}
				}
			}
			pos += size
			continue
		}
		data, dataType, ok := readMP4DataAtom(f, pos+8, pos+size)
		if ok {
			found = true
			switch atomType {
			case "\xa9nam":
				if out != nil {
					out.Title = strings.TrimSpace(string(data))
				}
			case "\xa9ART":
				if out != nil {
					out.Artist = strings.TrimSpace(string(data))
				}
			case "aART":
				if out != nil {
					out.AlbumArtist = strings.TrimSpace(string(data))
				}
			case "\xa9alb":
				if out != nil {
					out.Album = strings.TrimSpace(string(data))
				}
			case "\xa9gen":
				if out != nil {
					out.Genre = strings.TrimSpace(string(data))
				}
			case "\xa9day":
				if out != nil {
					if y := parseYear(string(data)); y > 0 {
						out.Year = y
					}
				}
			case "trkn":
				if out != nil && len(data) >= 4 {
					out.Track = int(binary.BigEndian.Uint16(data[2:4]))
				}
			case "disk":
				if out != nil && len(data) >= 4 {
					out.Disc = int(binary.BigEndian.Uint16(data[2:4]))
				}
			case "covr":
				if out != nil && len(data) > 16 {
					out.HasEmbeddedArt = true
				}
				if coverOut != nil && len(data) > 16 {
					*coverOut = data
					if mimeOut != nil {
						if dataType == 14 {
							*mimeOut = "image/png"
						} else {
							*mimeOut = "image/jpeg"
						}
					}
				}
			}
		}
		pos += size
	}
	return found
}

func readMP4DataAtom(f io.ReaderAt, start, end int64) ([]byte, uint32, bool) {
	pos := start
	var hdr [8]byte
	for pos+8 <= end {
		if _, err := f.ReadAt(hdr[:], pos); err != nil {
			break
		}
		size := int64(binary.BigEndian.Uint32(hdr[0:4]))
		atomType := string(hdr[4:8])
		if size < 8 || pos+size > end {
			break
		}
		if atomType == "data" && size > 16 && size <= 16*1024*1024 {
			var typeBuf [4]byte
			if _, err := f.ReadAt(typeBuf[:], pos+8); err != nil {
				return nil, 0, false
			}
			dataType := binary.BigEndian.Uint32(typeBuf[:]) & 0x00ffffff
			payload := make([]byte, size-16)
			if _, err := f.ReadAt(payload, pos+16); err != nil {
				return nil, 0, false
			}
			return payload, dataType, true
		}
		pos += size
	}
	return nil, 0, false
}

// readMP4FreeformAtom parses an iTunes/MP4 freeform "----" atom containing
// "mean", "name", and "data" child boxes (e.g. ReplayGain tags).
func readMP4FreeformAtom(f io.ReaderAt, start, end int64) (mean, name, value string, ok bool) {
	pos := start
	var hdr [8]byte
	var hasName, hasData bool
	for pos+8 <= end {
		if _, err := f.ReadAt(hdr[:], pos); err != nil {
			break
		}
		size := int64(binary.BigEndian.Uint32(hdr[0:4]))
		atomType := string(hdr[4:8])
		if size < 8 || pos+size > end {
			break
		}
		switch atomType {
		case "mean":
			if size > 12 && size <= 64*1024 {
				buf := make([]byte, size-12)
				if _, err := f.ReadAt(buf, pos+12); err == nil {
					mean = strings.TrimSpace(string(buf))
				}
			}
		case "name":
			if size > 12 && size <= 64*1024 {
				buf := make([]byte, size-12)
				if _, err := f.ReadAt(buf, pos+12); err == nil {
					name = strings.TrimSpace(string(buf))
					hasName = name != ""
				}
			}
		case "data":
			if size > 16 && size <= 64*1024 {
				buf := make([]byte, size-16)
				if _, err := f.ReadAt(buf, pos+16); err == nil {
					value = strings.TrimSpace(string(buf))
					hasData = value != ""
				}
			}
		}
		pos += size
	}
	return mean, name, value, hasName && hasData
}
