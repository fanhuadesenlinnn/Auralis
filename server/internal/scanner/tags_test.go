package scanner

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestParseFilename(t *testing.T) {
	cases := []struct {
		stem   string
		title  string
		artist string
		track  int
	}{
		{"01 - Love Before AD", "Love Before AD", "", 1},
		{"02. Artist - Title", "Title", "Artist", 2},
		{"123_No Artist", "No Artist", "", 123},
		{"Plain Title", "Plain Title", "", 0},
		{"05", "05", "", 0},
		{"", "", "", 0},
	}
	for _, tc := range cases {
		title, artist, track := ParseFilename(tc.stem)
		if title != tc.title || artist != tc.artist || track != tc.track {
			t.Errorf("ParseFilename(%q) = (%q, %q, %d), want (%q, %q, %d)",
				tc.stem, title, artist, track, tc.title, tc.artist, tc.track)
		}
	}
}

func TestStableIDDeterministic(t *testing.T) {
	a := StableID("tr", "abc")
	b := StableID("tr", "abc")
	if a != b || len(a) != 19 {
		t.Fatalf("StableID = %q / %q, want deterministic 19-char id", a, b)
	}
	if StableID("tr", "x") == StableID("tr", "y") {
		t.Fatal("different keys should produce different ids")
	}
}

func TestParseLRCEdgeCases(t *testing.T) {
	res := ParseLRC("plain unsynced lyric\nsecond line")
	if res.Synced || res.Raw == "" || len(res.Lines) != 0 {
		t.Fatalf("expected unsynced response, got %+v", res)
	}
	res = ParseLRC("[bad]line\n[00:01]one\n")
	if !res.Synced || len(res.Lines) != 1 {
		t.Fatalf("expected only valid timed line, got %+v", res)
	}
}

func buildID3v2Tag(frames []byte) []byte {
	size := len(frames)
	tag := []byte{'I', 'D', '3', 3, 0, 0,
		byte((size >> 21) & 0x7f), byte((size >> 14) & 0x7f), byte((size >> 7) & 0x7f), byte(size & 0x7f)}
	return append(tag, frames...)
}

func id3Frame(id string, payload []byte) []byte {
	hdr := make([]byte, 10)
	copy(hdr[:4], id)
	binary.BigEndian.PutUint32(hdr[4:8], uint32(len(payload)))
	return append(hdr, payload...)
}

func id3Text(s string) []byte {
	return append([]byte{0}, []byte(s)...)
}

func TestID3v2FullMetadataAndCover(t *testing.T) {
	image := make([]byte, 32)
	for i := range image {
		image[i] = byte(i + 1)
	}
	apic := []byte{0} // latin1
	apic = append(apic, []byte("image/jpeg")...)
	apic = append(apic, 0, 3) // null terminator + front cover type
	apic = append(apic, 0)    // empty description terminator
	apic = append(apic, image...)

	txxx := []byte{0}
	txxx = append(txxx, []byte("REPLAYGAIN_TRACK_GAIN")...)
	txxx = append(txxx, 0)
	txxx = append(txxx, []byte("-6.50 dB")...)

	var frames []byte
	frames = append(frames, id3Frame("TIT2", id3Text("Blue Sky"))...)
	frames = append(frames, id3Frame("TPE1", id3Text("Aria"))...)
	frames = append(frames, id3Frame("TALB", id3Text("Horizons"))...)
	frames = append(frames, id3Frame("TCON", id3Text("Electronic"))...)
	frames = append(frames, id3Frame("TYER", id3Text("2025"))...)
	frames = append(frames, id3Frame("TRCK", id3Text("3/12"))...)
	frames = append(frames, id3Frame("TPOS", id3Text("2/2"))...)
	frames = append(frames, id3Frame("TLEN", id3Text("215000"))...)
	frames = append(frames, id3Frame("TXXX", txxx)...)
	frames = append(frames, id3Frame("APIC", apic)...)

	path := filepath.Join(t.TempDir(), "sample.mp3")
	if err := os.WriteFile(path, append(buildID3v2Tag(frames), []byte("audio-data")...), 0o644); err != nil {
		t.Fatal(err)
	}

	meta, ok := ReadAudioMetadata(path)
	if !ok {
		t.Fatal("expected ID3 metadata to be parsed")
	}
	if meta.Title != "Blue Sky" || meta.Artist != "Aria" || meta.Album != "Horizons" {
		t.Errorf("meta = %+v", meta)
	}
	if meta.Year != 2025 || meta.Track != 3 || meta.Disc != 2 || meta.Duration != 215 {
		t.Errorf("year/track/disc/duration = %d/%d/%d/%d", meta.Year, meta.Track, meta.Disc, meta.Duration)
	}
	if meta.Genre != "Electronic" || meta.ReplayGainTrack != -6.5 {
		t.Errorf("genre/replaygain = %q/%v", meta.Genre, meta.ReplayGainTrack)
	}
	if !meta.HasEmbeddedArt {
		t.Error("expected HasEmbeddedArt")
	}

	data, mime, ok := ExtractEmbeddedCover(path)
	if !ok || mime != "image/jpeg" || len(data) != len(image) || data[0] != 1 {
		t.Fatalf("ExtractEmbeddedCover = ok:%v mime:%q len:%d", ok, mime, len(data))
	}
}

func buildFLACBlock(blockType byte, last bool, payload []byte) []byte {
	hdr := []byte{blockType & 0x7f, byte(len(payload) >> 16), byte(len(payload) >> 8), byte(len(payload))}
	if last {
		hdr[0] |= 0x80
	}
	return append(hdr, payload...)
}

func buildVorbisComment(vendor string, comments []string) []byte {
	var buf []byte
	le := func(n uint32) {
		b := make([]byte, 4)
		binary.LittleEndian.PutUint32(b, n)
		buf = append(buf, b...)
	}
	le(uint32(len(vendor)))
	buf = append(buf, []byte(vendor)...)
	le(uint32(len(comments)))
	for _, c := range comments {
		le(uint32(len(c)))
		buf = append(buf, []byte(c)...)
	}
	return buf
}

func TestFLACMetadataAndCover(t *testing.T) {
	image := make([]byte, 24)
	for i := range image {
		image[i] = 0xAB
	}
	streamInfo := make([]byte, 34)
	streamInfo[10], streamInfo[11], streamInfo[12] = 0x0A, 0xC4, 0x40 // sample rate 44100
	binary.BigEndian.PutUint32(streamInfo[14:18], 441000)             // 10 seconds

	vc := buildVorbisComment("openmusic-test", []string{
		"TITLE=FLAC Song",
		"ARTIST=FLAC Artist",
		"ALBUM=FLAC Album",
		"TRACKNUMBER=4/9",
		"DATE=2024-05-01",
		"GENRE=Ambient",
		"REPLAYGAIN_TRACK_GAIN=-3.20 dB",
		"REPLAYGAIN_ALBUM_GAIN=-2.10 dB",
	})

	var pic []byte
	be := func(n uint32) {
		b := make([]byte, 4)
		binary.BigEndian.PutUint32(b, n)
		pic = append(pic, b...)
	}
	be(3)
	be(uint32(len("image/png")))
	pic = append(pic, []byte("image/png")...)
	be(0) // description len
	be(100)
	be(100)
	be(24)
	be(0)
	be(uint32(len(image)))
	pic = append(pic, image...)

	var flac []byte
	flac = append(flac, []byte("fLaC")...)
	flac = append(flac, buildFLACBlock(0, false, streamInfo)...)
	flac = append(flac, buildFLACBlock(4, false, vc)...)
	flac = append(flac, buildFLACBlock(6, true, pic)...)
	flac = append(flac, []byte("fLaC-audio-frames")...)

	path := filepath.Join(t.TempDir(), "sample.flac")
	if err := os.WriteFile(path, flac, 0o644); err != nil {
		t.Fatal(err)
	}

	meta, ok := ReadAudioMetadata(path)
	if !ok {
		t.Fatal("expected FLAC metadata to be parsed")
	}
	if meta.Title != "FLAC Song" || meta.Artist != "FLAC Artist" || meta.Album != "FLAC Album" {
		t.Errorf("meta = %+v", meta)
	}
	if meta.Track != 4 || meta.Year != 2024 || meta.Genre != "Ambient" || meta.Duration != 10 {
		t.Errorf("track/year/genre/duration = %d/%d/%q/%d", meta.Track, meta.Year, meta.Genre, meta.Duration)
	}
	if meta.ReplayGainTrack != -3.2 || meta.ReplayGainAlbum != -2.1 {
		t.Errorf("replaygain = %v/%v", meta.ReplayGainTrack, meta.ReplayGainAlbum)
	}
	if !meta.HasEmbeddedArt {
		t.Error("expected HasEmbeddedArt")
	}

	data, mime, ok := ExtractEmbeddedCover(path)
	if !ok || mime != "image/png" || len(data) != len(image) {
		t.Fatalf("ExtractEmbeddedCover = ok:%v mime:%q len:%d", ok, mime, len(data))
	}
}

func TestReadAudioMetadataUnsupportedAndHelpers(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string][]byte{
		"empty.mp3":  nil,
		"short.flac": []byte("fLa"),
		"junk.m4a":   []byte("not an mp4"),
		"random.ogg": []byte("OggS"),
	} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, content, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, ok := ReadAudioMetadata(p); ok {
			t.Errorf("ReadAudioMetadata(%s) should not report metadata", name)
		}
		if _, _, ok := ExtractEmbeddedCover(p); ok {
			t.Errorf("ExtractEmbeddedCover(%s) should not report cover", name)
		}
	}
	if _, ok := ReadAudioMetadata(filepath.Join(dir, "missing.mp3")); ok {
		t.Error("missing file should not report metadata")
	}

	if g, ok := parseGainDB("-6.5 dB"); !ok || g != -6.5 {
		t.Errorf("parseGainDB = %v %v", g, ok)
	}
	if _, ok := parseGainDB("nope"); ok {
		t.Error("parseGainDB should reject invalid input")
	}
	if n := parseSlashInt("3/12"); n != 3 {
		t.Errorf("parseSlashInt = %d, want 3", n)
	}
	if n := parseSlashInt("bad"); n != 0 {
		t.Errorf("parseSlashInt invalid = %d, want 0", n)
	}
	if y := parseYear("2024-05-01"); y != 2024 {
		t.Errorf("parseYear = %d, want 2024", y)
	}
	if y := parseYear("abc"); y != 0 {
		t.Errorf("parseYear invalid = %d, want 0", y)
	}
}

func TestScanLocalDirInferFromRoot(t *testing.T) {
	root := t.TempDir()
	// File directly in root: no album/artist inferred from path.
	if err := os.WriteFile(filepath.Join(root, "Loose Track.mp3"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Single folder level: album only.
	if err := os.MkdirAll(filepath.Join(root, "Album Only"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Album Only", "track.flac"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	tracks, err := ScanLocalDir("src-x", root)
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) != 2 {
		t.Fatalf("tracks = %d, want 2", len(tracks))
	}
	for _, tr := range tracks {
		if tr.Title == "Loose Track" {
			if tr.Album != "" || tr.AlbumID != "" || tr.Artist != "Unknown Artist" {
				t.Errorf("root track inferred album/albumID/artist = %q/%q/%q", tr.Album, tr.AlbumID, tr.Artist)
			}
		}
		if tr.Title == "track" {
			if tr.Album != "Album Only" || tr.Artist != "Unknown Artist" {
				t.Errorf("single-dir track inferred album/artist = %q/%q", tr.Album, tr.Artist)
			}
		}
	}
	if _, err := ScanLocalDir("src-x", filepath.Join(root, "does-not-exist")); err == nil {
		t.Error("missing root dir should error")
	}
}

func TestID3MP4OffsetDetectsID3PrefixedMP4(t *testing.T) {
	dir := t.TempDir()
	// ID3v2.3 header declares a 12-byte tag body; an MP4 ftyp box follows it.
	id3 := []byte{'I', 'D', '3', 3, 0, 0, 0, 0, 0, 12}
	body := make([]byte, 12)
	ftyp := []byte{0, 0, 0, 16, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0, 0, 0, 0}
	mp3Named := filepath.Join(dir, "disguised.mp3")
	if err := os.WriteFile(mp3Named, append(append(id3, body...), ftyp...), 0o644); err != nil {
		t.Fatal(err)
	}
	off, ok := ID3MP4Offset(mp3Named)
	if !ok || off != 22 {
		t.Fatalf("ID3MP4Offset = %d, %v; want 22, true", off, ok)
	}
	plain := filepath.Join(dir, "plain.mp3")
	if err := os.WriteFile(plain, []byte("not an id3 file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := ID3MP4Offset(plain); ok {
		t.Fatal("plain file should not be detected as ID3-prefixed MP4")
	}
}

func TestParseFilenameWithPattern(t *testing.T) {
	title, artist, tr := ParseFilenameWithPattern("逝去日子 - BEYOND", "title-artist")
	if title != "逝去日子" || artist != "BEYOND" || tr != 0 {
		t.Fatalf("title-artist got (%q, %q, %d)", title, artist, tr)
	}
	title, artist, tr = ParseFilenameWithPattern("03. Artist Name - Song Title", "artist-title")
	if title != "Song Title" || artist != "Artist Name" || tr != 3 {
		t.Fatalf("artist-title got (%q, %q, %d)", title, artist, tr)
	}
}

func TestScanLocalDirFolderModeAndMetaBytes(t *testing.T) {
	root := t.TempDir()
	compDir := filepath.Join(root, "华语经典")
	if err := os.MkdirAll(compDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Root loose track: should have empty album and albumID.
	if err := os.WriteFile(filepath.Join(root, "好日子 - 宋祖英.flac"), []byte("notflac"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Build two FLAC files in the same folder with different embedded artists/albums.
	flacA := makeTestFLAC(t, "逝去日子", "BEYOND", "原专辑A")
	flacB := makeTestFLAC(t, "伤心太平洋", "任贤齐", "原专辑B")
	if err := os.WriteFile(filepath.Join(compDir, "逝去日子 - BEYOND.flac"), flacA, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(compDir, "伤心太平洋 - 任贤齐.flac"), flacB, 0o644); err != nil {
		t.Fatal(err)
	}
	// ParseAudioMetaFromBytes directly on FLAC bytes.
	meta, ok := ParseAudioMetaFromBytes(".flac", flacA, int64(len(flacA)))
	if !ok || meta.Title != "逝去日子" || meta.Artist != "BEYOND" || meta.Album != "原专辑A" {
		t.Fatalf("ParseAudioMetaFromBytes FLAC = %+v, ok=%v", meta, ok)
	}

	tracks, err := ScanLocalDirWithOptions("src-comp", root, ScanOptions{
		AlbumMode:       "folder",
		FilenamePattern: "title-artist",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) != 3 {
		t.Fatalf("len(tracks) = %d, want 3", len(tracks))
	}
	var rootTrack, trA, trB bool
	var albumIDA, albumIDB string
	for _, tr := range tracks {
		switch tr.Title {
		case "好日子":
			rootTrack = true
			if tr.Artist != "宋祖英" || tr.Album != "" || tr.AlbumID != "" {
				t.Errorf("root track = %+v", tr)
			}
		case "逝去日子":
			trA = true
			albumIDA = tr.AlbumID
			if tr.Album != "华语经典" || tr.Artist != "BEYOND" {
				t.Errorf("folder track A = %+v", tr)
			}
		case "伤心太平洋":
			trB = true
			albumIDB = tr.AlbumID
			if tr.Album != "华语经典" || tr.Artist != "任贤齐" {
				t.Errorf("folder track B = %+v", tr)
			}
		}
	}
	if !rootTrack || !trA || !trB {
		t.Fatalf("missing tracks: root=%v a=%v b=%v", rootTrack, trA, trB)
	}
	if albumIDA == "" || albumIDA != albumIDB {
		t.Fatalf("expected same folder albumID, got %q vs %q", albumIDA, albumIDB)
	}
}

func makeTestFLAC(t *testing.T, title, artist, album string) []byte {
	t.Helper()
	var buf []byte
	buf = append(buf, "fLaC"...)
	// STREAMINFO (block type 0, len 34)
	si := make([]byte, 34)
	// sampleRate 44100 (0xAC44), totalSamples 441000 (10s)
	si[10] = 0x0A
	si[11] = 0xC4
	si[12] = 0x40
	binary.BigEndian.PutUint32(si[14:18], 441000)
	buf = append(buf, 0x00, 0x00, 0x00, byte(len(si)))
	buf = append(buf, si...)
	// VORBIS_COMMENT (block type 4, isLast=true)
	var vc []byte
	vc = binary.LittleEndian.AppendUint32(vc, 4)
	vc = append(vc, "test"...)
	comments := []string{"TITLE=" + title, "ARTIST=" + artist, "ALBUM=" + album}
	vc = binary.LittleEndian.AppendUint32(vc, uint32(len(comments)))
	for _, c := range comments {
		vc = binary.LittleEndian.AppendUint32(vc, uint32(len(c)))
		vc = append(vc, c...)
	}
	buf = append(buf, 0x84, byte(len(vc)>>16), byte(len(vc)>>8), byte(len(vc)))
	buf = append(buf, vc...)
	return buf
}
