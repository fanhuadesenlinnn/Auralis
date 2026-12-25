package scanner

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ExtractEmbeddedLyrics extracts embedded lyrics from MP3 (ID3v2 USLT/ULT),
// FLAC (VorbisComment LYRICS/UNSYNCEDLYRICS), MP4/M4A (\xa9lyr), or Ogg/Opus files.
func ExtractEmbeddedLyrics(path string) (string, bool) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".mp3":
		if text, ok := extractID3Lyrics(path); ok {
			return text, true
		}
		if off, isMP4 := ID3MP4Offset(path); isMP4 {
			return extractMP4LyricsAt(path, off)
		}
		return "", false
	case ".flac":
		return extractFLACLyrics(path)
	case ".m4a", ".mp4", ".aac":
		if text, ok := extractMP4LyricsAt(path, 0); ok {
			return text, true
		}
		return extractID3Lyrics(path)
	case ".ogg", ".opus":
		return extractOggLyrics(path)
	default:
		if text, ok := extractID3Lyrics(path); ok {
			return text, true
		}
		if text, ok := extractFLACLyrics(path); ok {
			return text, true
		}
		if text, ok := extractOggLyrics(path); ok {
			return text, true
		}
		return extractMP4LyricsAt(path, 0)
	}
}

// ExtractEmbeddedLyricsFromBytes extracts embedded lyrics from an in-memory prefix
// buffer (e.g. WebDAV HTTP Range response).
func ExtractEmbeddedLyricsFromBytes(ext string, data []byte) (string, bool) {
	if len(data) < 10 {
		return "", false
	}
	ext = strings.ToLower(ext)
	if ext != "" && !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	switch {
	case len(data) >= 4 && string(data[:4]) == "fLaC":
		return extractFLACLyricsFromBytes(data)
	case len(data) >= 4 && string(data[:4]) == "OggS":
		return extractOggLyricsFromBytes(data)
	case len(data) >= 10 && string(data[:3]) == "ID3":
		if text, ok := extractID3LyricsFromBytes(data); ok {
			return text, true
		}
		tagSize := int(data[6]&0x7f)<<21 | int(data[7]&0x7f)<<14 | int(data[8]&0x7f)<<7 | int(data[9]&0x7f)
		off := 10 + tagSize
		if data[5]&0x10 != 0 {
			off += 10
		}
		if off+8 <= len(data) && string(data[off+4:off+8]) == "ftyp" {
			return extractMP4LyricsFromBytes(data[off:])
		}
		return "", false
	case ext == ".m4a" || ext == ".mp4" || ext == ".aac" || (len(data) >= 8 && string(data[4:8]) == "ftyp"):
		return extractMP4LyricsFromBytes(data)
	default:
		return "", false
	}
}

// --- ID3v2 USLT / ULT ---

func extractID3Lyrics(path string) (string, bool) {
	buf, ver, ok := readID3v2TagBytes(path, 4*1024*1024)
	if !ok {
		return "", false
	}
	return extractID3LyricsFromTagBuf(buf, ver)
}

func extractID3LyricsFromBytes(data []byte) (string, bool) {
	if len(data) < 10 || string(data[:3]) != "ID3" {
		return "", false
	}
	ver := data[3]
	if ver != 2 && ver != 3 && ver != 4 {
		return "", false
	}
	tagSize := int(data[6]&0x7f)<<21 | int(data[7]&0x7f)<<14 | int(data[8]&0x7f)<<7 | int(data[9]&0x7f)
	if tagSize <= 0 {
		return "", false
	}
	end := 10 + tagSize
	if end > len(data) {
		end = len(data)
	}
	frames := skipID3ExtendedHeader(data[10:end], ver, data[5])
	return extractID3LyricsFromTagBuf(frames, ver)
}

func extractID3LyricsFromTagBuf(buf []byte, ver byte) (string, bool) {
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
			if frameID == "ULT" {
				if text, ok := parseUSLTPayload(payload); ok {
					return text, true
				}
			}
		}
		return "", false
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
		if frameID == "USLT" {
			if text, ok := parseUSLTPayload(payload); ok {
				return text, true
			}
		}
	}
	return "", false
}

func parseUSLTPayload(payload []byte) (string, bool) {
	// Layout: 1 byte encoding + 3 bytes language + null-terminated description + lyrics text
	if len(payload) < 5 {
		return "", false
	}
	enc := payload[0]
	rest := payload[4:]
	var lyricsBytes []byte
	if enc == 1 || enc == 2 {
		for i := 0; i+1 < len(rest); i += 2 {
			if rest[i] == 0 && rest[i+1] == 0 {
				lyricsBytes = rest[i+2:]
				break
			}
		}
	} else {
		if idx := bytes.IndexByte(rest, 0); idx >= 0 && idx+1 < len(rest) {
			lyricsBytes = rest[idx+1:]
		}
	}
	if len(lyricsBytes) == 0 {
		return "", false
	}
	text := decodeID3Text(append([]byte{enc}, lyricsBytes...))
	text = strings.TrimSpace(text)
	if text == "" {
		return "", false
	}
	return text, true
}

// --- FLAC / VorbisComment Lyrics ---

func extractFLACLyrics(path string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()

	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil || string(magic[:]) != "fLaC" {
		return "", false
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
		if blockType == 4 {
			buf := make([]byte, blockLen)
			if _, err := io.ReadFull(f, buf); err == nil {
				if text, ok := parseVorbisCommentLyrics(buf); ok {
					return text, true
				}
			}
		} else {
			_, _ = f.Seek(int64(blockLen), io.SeekCurrent)
		}
		if isLast {
			break
		}
	}
	return "", false
}

func extractFLACLyricsFromBytes(data []byte) (string, bool) {
	if len(data) < 8 || string(data[:4]) != "fLaC" {
		return "", false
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
		if blockType == 4 {
			if text, ok := parseVorbisCommentLyrics(data[pos : pos+blockLen]); ok {
				return text, true
			}
		}
		pos += blockLen
		if isLast {
			break
		}
	}
	return "", false
}

func parseVorbisCommentLyrics(buf []byte) (string, bool) {
	if len(buf) < 8 {
		return "", false
	}
	vendorLen := int(binary.LittleEndian.Uint32(buf[0:4]))
	pos := 4 + vendorLen
	if pos+4 > len(buf) {
		return "", false
	}
	count := int(binary.LittleEndian.Uint32(buf[pos : pos+4]))
	pos += 4
	fallback := ""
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
		if val == "" {
			continue
		}
		if key == "LYRICS" {
			return val, true
		}
		if key == "UNSYNCEDLYRICS" && fallback == "" {
			fallback = val
		}
	}
	if fallback != "" {
		return fallback, true
	}
	return "", false
}

// --- MP4 \xa9lyr ---

func extractMP4LyricsAt(path string, start int64) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || start < 0 || start >= fi.Size() {
		return "", false
	}
	var lyr string
	findMP4LyricsAt(f, start, fi.Size(), &lyr)
	if lyr != "" {
		return lyr, true
	}
	return "", false
}

func extractMP4LyricsFromBytes(data []byte) (string, bool) {
	if len(data) < 16 {
		return "", false
	}
	var lyr string
	findMP4LyricsAt(bytes.NewReader(data), 0, int64(len(data)), &lyr)
	if lyr != "" {
		return lyr, true
	}
	return "", false
}

func findMP4LyricsAt(f io.ReaderAt, start, end int64, lyricsOut *string) {
	pos := start
	var hdr [8]byte
	for pos+8 <= end && *lyricsOut == "" {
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
			findMP4LyricsAt(f, bodyStart, bodyEnd, lyricsOut)
		case "meta":
			if bodyStart+4 < bodyEnd {
				findMP4LyricsAt(f, bodyStart+4, bodyEnd, lyricsOut)
			}
		case "ilst":
			ipos := bodyStart
			var ihdr [8]byte
			for ipos+8 <= bodyEnd {
				if _, err := f.ReadAt(ihdr[:], ipos); err != nil {
					break
				}
				isize := int64(binary.BigEndian.Uint32(ihdr[0:4]))
				itype := string(ihdr[4:8])
				if isize < 8 || ipos+isize > bodyEnd {
					break
				}
				if itype == "\xa9lyr" {
					if data, _, ok := readMP4DataAtom(f, ipos+8, ipos+isize); ok {
						if text := strings.TrimSpace(string(data)); text != "" {
							*lyricsOut = text
							return
						}
					}
				}
				ipos += isize
			}
		}
		pos += size
	}
}

// --- MP3 Duration & Bitrate (Xing / Info / VBRI / CBR MPEG frame headers) ---

var mpeg1L3Bitrates = [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
var mpeg1L2Bitrates = [16]int{0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384, 0}
var mpeg1L1Bitrates = [16]int{0, 32, 64, 96, 128, 160, 192, 224, 256, 288, 320, 352, 384, 416, 448, 0}
var mpeg2L23Bitrates = [16]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}
var mpeg2L1Bitrates = [16]int{0, 32, 48, 56, 64, 80, 96, 112, 128, 144, 160, 176, 192, 224, 256, 0}

type mpegFrameInfo struct {
	versionBits     byte // 0=2.5, 2=2, 3=1
	layerBits       byte // 1=L3, 2=L2, 3=L1
	bitrateKbps     int
	sampleRate      int
	samplesPerFrame int
	frameSize       int
	channelMode     byte
}

func parseMPEGFrameHeader(b []byte) (mpegFrameInfo, bool) {
	if len(b) < 4 || b[0] != 0xFF || (b[1]&0xE0) != 0xE0 {
		return mpegFrameInfo{}, false
	}
	ver := (b[1] >> 3) & 0x03
	layer := (b[1] >> 1) & 0x03
	brIdx := (b[2] >> 4) & 0x0F
	srIdx := (b[2] >> 2) & 0x03
	pad := int((b[2] >> 1) & 0x01)
	chanMode := (b[3] >> 6) & 0x03

	if ver == 1 || layer == 0 || brIdx == 0 || brIdx == 15 || srIdx == 3 {
		return mpegFrameInfo{}, false
	}

	var sr int
	switch ver {
	case 3: // MPEG1
		sr = [3]int{44100, 48000, 32000}[srIdx]
	case 2: // MPEG2
		sr = [3]int{22050, 24000, 16000}[srIdx]
	case 0: // MPEG2.5
		sr = [3]int{11025, 12000, 8000}[srIdx]
	}

	var br int
	if ver == 3 {
		switch layer {
		case 1:
			br = mpeg1L3Bitrates[brIdx]
		case 2:
			br = mpeg1L2Bitrates[brIdx]
		case 3:
			br = mpeg1L1Bitrates[brIdx]
		}
	} else {
		switch layer {
		case 1, 2:
			br = mpeg2L23Bitrates[brIdx]
		case 3:
			br = mpeg2L1Bitrates[brIdx]
		}
	}
	if br <= 0 || sr <= 0 {
		return mpegFrameInfo{}, false
	}

	var spf int
	var frameSize int
	switch layer {
	case 3: // Layer I
		spf = 384
		frameSize = (12*br*1000/sr + pad) * 4
	case 2: // Layer II
		spf = 1152
		frameSize = 144*br*1000/sr + pad
	case 1: // Layer III
		if ver == 3 {
			spf = 1152
			frameSize = 144*br*1000/sr + pad
		} else {
			spf = 576
			frameSize = 72*br*1000/sr + pad
		}
	}
	if frameSize < 24 {
		return mpegFrameInfo{}, false
	}
	return mpegFrameInfo{
		versionBits:     ver,
		layerBits:       layer,
		bitrateKbps:     br,
		sampleRate:      sr,
		samplesPerFrame: spf,
		frameSize:       frameSize,
		channelMode:     chanMode,
	}, true
}

func readMP3DurationAndBitrate(path string) (duration int, bitRate int, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() < 4 {
		return 0, 0, false
	}
	totalSize := fi.Size()

	var audioOffset int64
	var hdr [10]byte
	if _, err := io.ReadFull(f, hdr[:]); err == nil && string(hdr[:3]) == "ID3" {
		tagSize := int64(hdr[6]&0x7f)<<21 | int64(hdr[7]&0x7f)<<14 | int64(hdr[8]&0x7f)<<7 | int64(hdr[9]&0x7f)
		audioOffset = 10 + tagSize
		if hdr[5]&0x10 != 0 {
			audioOffset += 10
		}
	}
	if audioOffset >= totalSize {
		return 0, 0, false
	}
	readLen := int64(65536)
	if totalSize-audioOffset < readLen {
		readLen = totalSize - audioOffset
	}
	buf := make([]byte, readLen)
	n, _ := f.ReadAt(buf, audioOffset)
	return parseMP3FramesBuf(buf[:n], audioOffset, totalSize)
}

func parseMP3DurationFromBytes(data []byte, totalSize int64) (duration int, bitRate int, ok bool) {
	if len(data) < 4 {
		return 0, 0, false
	}
	if totalSize <= 0 {
		totalSize = int64(len(data))
	}
	var audioOffset int64
	if len(data) >= 10 && string(data[:3]) == "ID3" {
		tagSize := int64(data[6]&0x7f)<<21 | int64(data[7]&0x7f)<<14 | int64(data[8]&0x7f)<<7 | int64(data[9]&0x7f)
		audioOffset = 10 + tagSize
		if data[5]&0x10 != 0 {
			audioOffset += 10
		}
	}
	if audioOffset >= int64(len(data)) {
		return 0, 0, false
	}
	return parseMP3FramesBuf(data[audioOffset:], audioOffset, totalSize)
}

func parseMP3FramesBuf(buf []byte, audioOffset, totalSize int64) (duration int, bitRate int, ok bool) {
	limit := len(buf) - 4
	if limit > 32768 {
		limit = 32768
	}
	for pos := 0; pos <= limit; pos++ {
		if buf[pos] != 0xFF || (buf[pos+1]&0xE0) != 0xE0 {
			continue
		}
		info, valid := parseMPEGFrameHeader(buf[pos:])
		if !valid {
			continue
		}
		frame := buf[pos:]

		// 1. Check Xing / Info VBR/CBR header
		var sideInfo int
		if info.versionBits == 3 {
			if info.channelMode == 3 {
				sideInfo = 17
			} else {
				sideInfo = 32
			}
		} else {
			if info.channelMode == 3 {
				sideInfo = 9
			} else {
				sideInfo = 17
			}
		}
		xingOff := 4 + sideInfo
		if xingOff+8 <= len(frame) {
			tag := string(frame[xingOff : xingOff+4])
			if tag == "Xing" || tag == "Info" {
				flags := binary.BigEndian.Uint32(frame[xingOff+4 : xingOff+8])
				cursor := xingOff + 8
				var totalFrames, totalBytes uint32
				if flags&0x01 != 0 && cursor+4 <= len(frame) {
					totalFrames = binary.BigEndian.Uint32(frame[cursor : cursor+4])
					cursor += 4
				}
				if flags&0x02 != 0 && cursor+4 <= len(frame) {
					totalBytes = binary.BigEndian.Uint32(frame[cursor : cursor+4])
				}
				if totalFrames > 0 {
					dur := int(uint64(totalFrames) * uint64(info.samplesPerFrame) / uint64(info.sampleRate))
					br := info.bitrateKbps
					if dur > 0 {
						bytesForBR := int64(totalBytes)
						if bytesForBR <= 0 {
							bytesForBR = totalSize - (audioOffset + int64(pos))
						}
						if bytesForBR > 0 {
							if calc := int((bytesForBR * 8) / int64(dur) / 1000); calc > 0 {
								br = calc
							}
						}
					}
					return dur, br, true
				}
			}
		}

		// 2. Check VBRI header (always at offset 4 + 32 = 36)
		if 36+18 <= len(frame) && string(frame[36:40]) == "VBRI" {
			totalBytes := binary.BigEndian.Uint32(frame[36+10 : 36+14])
			totalFrames := binary.BigEndian.Uint32(frame[36+14 : 36+18])
			if totalFrames > 0 {
				dur := int(uint64(totalFrames) * uint64(info.samplesPerFrame) / uint64(info.sampleRate))
				br := info.bitrateKbps
				if dur > 0 {
					bytesForBR := int64(totalBytes)
					if bytesForBR <= 0 {
						bytesForBR = totalSize - (audioOffset + int64(pos))
					}
					if bytesForBR > 0 {
						if calc := int((bytesForBR * 8) / int64(dur) / 1000); calc > 0 {
							br = calc
						}
					}
				}
				return dur, br, true
			}
		}

		// 3. Validate sync against next frame when buffer is large enough to avoid false positives.
		if pos+info.frameSize+4 <= len(buf) {
			if _, nextOK := parseMPEGFrameHeader(buf[pos+info.frameSize:]); !nextOK {
				continue
			}
		}

		// 4. CBR fallback
		audioBytes := totalSize - (audioOffset + int64(pos))
		if audioBytes > 0 && info.bitrateKbps > 0 {
			dur := int((audioBytes * 8) / (int64(info.bitrateKbps) * 1000))
			return dur, info.bitrateKbps, true
		}
		return 0, info.bitrateKbps, true
	}
	return 0, 0, false
}

// --- Ogg Vorbis & Opus (VorbisComment + Granule-Position Duration) ---

type oggHeaderInfo struct {
	isVorbis   bool
	isOpus     bool
	sampleRate uint32
	preSkip    uint16
	serial     uint32
	commentBuf []byte
}

func parseOggHeaders(data []byte) (oggHeaderInfo, bool) {
	var info oggHeaderInfo
	var curPacket []byte
	packetCount := 0
	pos := 0
	for pos+27 <= len(data) && packetCount < 2 {
		if string(data[pos:pos+4]) != "OggS" {
			next := bytes.Index(data[pos+1:], []byte("OggS"))
			if next < 0 {
				break
			}
			pos += 1 + next
			continue
		}
		serial := binary.LittleEndian.Uint32(data[pos+14 : pos+18])
		numSegs := int(data[pos+26])
		segStart := pos + 27
		payloadStart := segStart + numSegs
		if payloadStart > len(data) {
			break
		}
		segs := data[segStart:payloadStart]
		bodyPos := payloadStart
		for _, segLen := range segs {
			sLen := int(segLen)
			if bodyPos+sLen > len(data) {
				bodyPos = len(data)
				break
			}
			curPacket = append(curPacket, data[bodyPos:bodyPos+sLen]...)
			bodyPos += sLen
			if segLen < 255 {
				// Packet complete
				if packetCount == 0 {
					if len(curPacket) >= 16 && string(curPacket[:7]) == "\x01vorbis" {
						info.isVorbis = true
						info.sampleRate = binary.LittleEndian.Uint32(curPacket[12:16])
						info.serial = serial
					} else if len(curPacket) >= 12 && string(curPacket[:8]) == "OpusHead" {
						info.isOpus = true
						info.sampleRate = 48000
						info.preSkip = binary.LittleEndian.Uint16(curPacket[10:12])
						info.serial = serial
					} else {
						return oggHeaderInfo{}, false
					}
				} else if packetCount == 1 {
					if info.isVorbis && len(curPacket) > 7 && string(curPacket[:7]) == "\x03vorbis" {
						info.commentBuf = append([]byte(nil), curPacket[7:]...)
					} else if info.isOpus && len(curPacket) > 8 && string(curPacket[:8]) == "OpusTags" {
						info.commentBuf = append([]byte(nil), curPacket[8:]...)
					}
				}
				packetCount++
				curPacket = curPacket[:0]
				if packetCount >= 2 {
					break
				}
			}
		}
		pos = bodyPos
	}
	if !info.isVorbis && !info.isOpus {
		return oggHeaderInfo{}, false
	}
	return info, true
}

func findLastOggGranule(buf []byte, serial uint32) int64 {
	var best int64
	for i := len(buf) - 27; i >= 0; i-- {
		if buf[i] != 'O' || buf[i+1] != 'g' || buf[i+2] != 'g' || buf[i+3] != 'S' {
			continue
		}
		if buf[i+4] != 0 {
			continue
		}
		if serial != 0 {
			pageSerial := binary.LittleEndian.Uint32(buf[i+14 : i+18])
			if pageSerial != serial {
				continue
			}
		}
		granule := int64(binary.LittleEndian.Uint64(buf[i+6 : i+14]))
		if granule > best {
			best = granule
			break
		}
	}
	return best
}

func computeOggDuration(info oggHeaderInfo, lastGranule int64) int {
	if lastGranule <= 0 {
		return 0
	}
	if info.isOpus {
		if lastGranule <= int64(info.preSkip) {
			return 0
		}
		return int((lastGranule - int64(info.preSkip)) / 48000)
	}
	if info.isVorbis && info.sampleRate > 0 {
		return int(lastGranule / int64(info.sampleRate))
	}
	return 0
}

func readOggMeta(path string) (AudioMeta, bool) {
	f, err := os.Open(path)
	if err != nil {
		return AudioMeta{}, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() < 27 {
		return AudioMeta{}, false
	}
	totalSize := fi.Size()

	headLen := int64(131072)
	if totalSize < headLen {
		headLen = totalSize
	}
	head := make([]byte, headLen)
	n, _ := f.ReadAt(head, 0)
	info, ok := parseOggHeaders(head[:n])
	if !ok {
		return AudioMeta{}, false
	}

	var out AudioMeta
	if len(info.commentBuf) > 0 {
		parseVorbisComments(info.commentBuf, &out)
	}

	// Read tail up to 64 KiB to find last granule position for duration
	tailLen := int64(65536)
	tailStart := totalSize - tailLen
	if tailStart < 0 {
		tailStart = 0
		tailLen = totalSize
	}
	tail := make([]byte, tailLen)
	tn, _ := f.ReadAt(tail, tailStart)
	lastGranule := findLastOggGranule(tail[:tn], info.serial)
	if dur := computeOggDuration(info, lastGranule); dur > 0 {
		out.Duration = dur
		if totalSize > 0 {
			out.BitRate = int((totalSize * 8) / int64(dur) / 1000)
		}
	}
	return out, true
}

func parseOggFromBytes(data []byte, totalSize int64) (AudioMeta, bool) {
	if len(data) < 27 {
		return AudioMeta{}, false
	}
	info, ok := parseOggHeaders(data)
	if !ok {
		return AudioMeta{}, false
	}
	var out AudioMeta
	if len(info.commentBuf) > 0 {
		parseVorbisComments(info.commentBuf, &out)
	}
	// Do NOT compute duration from a partial prefix buffer — granule positions
	// inside the first 256 KiB only reflect the start of the stream and yield
	// bogus short durations & huge bitrates. Only compute when the full file is
	// present; callers with partial buffers should invoke ParseOggDurationFromTail.
	if totalSize <= 0 || int64(len(data)) >= totalSize {
		lastGranule := findLastOggGranule(data, info.serial)
		if dur := computeOggDuration(info, lastGranule); dur > 0 {
			out.Duration = dur
			sz := totalSize
			if sz <= 0 {
				sz = int64(len(data))
			}
			if sz > 0 {
				out.BitRate = int((sz * 8) / int64(dur) / 1000)
			}
		}
	}
	return out, true
}

// ParseOggDurationFromTail computes true Ogg Vorbis / Opus duration and average
// bitrate using header bytes from the start of the file and tail bytes from the
// end of the file (e.g. an HTTP Range request for the final 64 KiB on WebDAV).
func ParseOggDurationFromTail(headBytes, tailBytes []byte, totalSize int64) (duration int, bitRate int, ok bool) {
	if len(headBytes) < 27 || len(tailBytes) < 27 {
		return 0, 0, false
	}
	info, valid := parseOggHeaders(headBytes)
	if !valid {
		return 0, 0, false
	}
	lastGranule := findLastOggGranule(tailBytes, info.serial)
	dur := computeOggDuration(info, lastGranule)
	if dur <= 0 {
		return 0, 0, false
	}
	br := 0
	if totalSize > 0 {
		br = int((totalSize * 8) / int64(dur) / 1000)
	}
	return dur, br, true
}

// ParseMP4MetaFromTail scans a tail byte slice (e.g. final 256 KiB of a
// non-faststart M4A/MP4 file) for a trailing "moov" box and extracts duration,
// bitrate, and embedded metadata tags.
func ParseMP4MetaFromTail(tailBytes []byte, totalSize int64) (AudioMeta, bool) {
	if len(tailBytes) < 16 {
		return AudioMeta{}, false
	}
	searchFrom := 4
	for searchFrom < len(tailBytes) {
		rel := bytes.Index(tailBytes[searchFrom:], []byte("moov"))
		if rel < 0 {
			break
		}
		pos := searchFrom + rel - 4
		size := int64(binary.BigEndian.Uint32(tailBytes[pos : pos+4]))
		boxEnd := int64(pos) + size
		if size == 0 {
			boxEnd = int64(len(tailBytes))
		}
		if size >= 8 && boxEnd <= int64(len(tailBytes)) {
			var out AudioMeta
			if parseMP4ContainerAt(bytes.NewReader(tailBytes), int64(pos), boxEnd, &out, nil, nil) {
				if out.Duration > 0 && totalSize > 0 {
					out.BitRate = int((totalSize * 8) / int64(out.Duration) / 1000)
				}
				return out, true
			}
		}
		searchFrom = pos + 8
	}
	return AudioMeta{}, false
}

func extractOggLyrics(path string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	buf := make([]byte, 262144)
	n, _ := io.ReadFull(f, buf)
	if n < 27 {
		return "", false
	}
	return extractOggLyricsFromBytes(buf[:n])
}

func extractOggLyricsFromBytes(data []byte) (string, bool) {
	info, ok := parseOggHeaders(data)
	if !ok || len(info.commentBuf) == 0 {
		return "", false
	}
	return parseVorbisCommentLyrics(info.commentBuf)
}
