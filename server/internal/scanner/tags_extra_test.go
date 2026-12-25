package scanner

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"

	"openmusic/server/internal/model"
)

func buildMP4Atom(atomType string, payload []byte) []byte {
	size := uint32(8 + len(payload))
	buf := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(buf[0:4], size)
	copy(buf[4:8], atomType)
	copy(buf[8:], payload)
	return buf
}

func buildMP4Data(dataType uint32, payload []byte) []byte {
	inner := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(inner[0:4], dataType)
	copy(inner[8:], payload)
	return buildMP4Atom("data", inner)
}

func buildTestMP4(title, artist, albumArtist, album, lyrics string) []byte {
	var ilstPayload []byte
	if title != "" {
		ilstPayload = append(ilstPayload, buildMP4Atom("\xa9nam", buildMP4Data(1, []byte(title)))...)
	}
	if artist != "" {
		ilstPayload = append(ilstPayload, buildMP4Atom("\xa9ART", buildMP4Data(1, []byte(artist)))...)
	}
	if albumArtist != "" {
		ilstPayload = append(ilstPayload, buildMP4Atom("aART", buildMP4Data(1, []byte(albumArtist)))...)
	}
	if album != "" {
		ilstPayload = append(ilstPayload, buildMP4Atom("\xa9alb", buildMP4Data(1, []byte(album)))...)
	}
	if lyrics != "" {
		ilstPayload = append(ilstPayload, buildMP4Atom("\xa9lyr", buildMP4Data(1, []byte(lyrics)))...)
	}
	ilst := buildMP4Atom("ilst", ilstPayload)
	meta := buildMP4Atom("meta", append([]byte{0, 0, 0, 0}, ilst...))
	udta := buildMP4Atom("udta", meta)
	moov := buildMP4Atom("moov", udta)
	ftyp := buildMP4Atom("ftyp", []byte("M4A \x00\x00\x00\x00M4A "))
	return append(ftyp, moov...)
}

func buildOggPage(granule int64, serial, seq uint32, packet []byte) []byte {
	var segs []byte
	rem := len(packet)
	for rem >= 255 {
		segs = append(segs, 255)
		rem -= 255
	}
	segs = append(segs, byte(rem))

	hdr := make([]byte, 27+len(segs))
	copy(hdr[0:4], "OggS")
	hdr[4] = 0
	hdr[5] = 0
	binary.LittleEndian.PutUint64(hdr[6:14], uint64(granule))
	binary.LittleEndian.PutUint32(hdr[14:18], serial)
	binary.LittleEndian.PutUint32(hdr[18:22], seq)
	hdr[26] = byte(len(segs))
	copy(hdr[27:], segs)
	return append(hdr, packet...)
}

func TestAlbumArtistAndEmbeddedLyrics(t *testing.T) {
	dir := t.TempDir()

	// 1. ID3v2 TPE2 + USLT
	uslt := []byte{3, 'e', 'n', 'g', 0} // UTF-8, eng, empty desc
	uslt = append(uslt, []byte("[00:01.00]Hello ID3 Lyrics")...)
	var frames []byte
	frames = append(frames, id3Frame("TIT2", id3Text("Song 1"))...)
	frames = append(frames, id3Frame("TPE1", id3Text("Jay Chou feat. Lara"))...)
	frames = append(frames, id3Frame("TPE2", id3Text("Jay Chou"))...)
	frames = append(frames, id3Frame("TALB", id3Text("Still Fantasy"))...)
	frames = append(frames, id3Frame("USLT", uslt)...)
	mp3Bytes := append(buildID3v2Tag(frames), make([]byte, 128)...)
	mp3Path := filepath.Join(dir, "id3.mp3")
	if err := os.WriteFile(mp3Path, mp3Bytes, 0o644); err != nil {
		t.Fatal(err)
	}
	meta, ok := ReadAudioMetadata(mp3Path)
	if !ok || meta.AlbumArtist != "Jay Chou" {
		t.Fatalf("ID3 AlbumArtist = %q (ok=%v), want Jay Chou", meta.AlbumArtist, ok)
	}
	lyr, ok := ExtractEmbeddedLyrics(mp3Path)
	if !ok || lyr != "[00:01.00]Hello ID3 Lyrics" {
		t.Fatalf("ID3 USLT = %q (ok=%v)", lyr, ok)
	}
	lyrBytes, ok := ExtractEmbeddedLyricsFromBytes(".mp3", mp3Bytes)
	if !ok || lyrBytes != "[00:01.00]Hello ID3 Lyrics" {
		t.Fatalf("ID3 USLT bytes = %q (ok=%v)", lyrBytes, ok)
	}

	// 2. FLAC ALBUMARTIST + LYRICS
	vc := buildVorbisComment("test", []string{
		"TITLE=FLAC Song",
		"ARTIST=Artist A",
		"ALBUM ARTIST=Various Stars",
		"ALBUM=Anthology",
		"LYRICS=[00:02.00]FLAC lyric line",
	})
	flacBytes := append([]byte("fLaC"), buildFLACBlock(4, true, vc)...)
	flacPath := filepath.Join(dir, "tag.flac")
	if err := os.WriteFile(flacPath, flacBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	fMeta, ok := ReadAudioMetadata(flacPath)
	if !ok || fMeta.AlbumArtist != "Various Stars" {
		t.Fatalf("FLAC AlbumArtist = %q (ok=%v)", fMeta.AlbumArtist, ok)
	}
	fLyr, ok := ExtractEmbeddedLyrics(flacPath)
	if !ok || fLyr != "[00:02.00]FLAC lyric line" {
		t.Fatalf("FLAC LYRICS = %q (ok=%v)", fLyr, ok)
	}
	fLyrB, ok := ExtractEmbeddedLyricsFromBytes(".flac", flacBytes)
	if !ok || fLyrB != "[00:02.00]FLAC lyric line" {
		t.Fatalf("FLAC LYRICS bytes = %q (ok=%v)", fLyrB, ok)
	}

	// 3. MP4 aART + \xa9lyr
	mp4Bytes := buildTestMP4("MP4 Song", "Guest", "Main Artist", "MP4 Album", "[00:03.00]MP4 lyric")
	mp4Path := filepath.Join(dir, "tag.m4a")
	if err := os.WriteFile(mp4Path, mp4Bytes, 0o644); err != nil {
		t.Fatal(err)
	}
	mMeta, ok := ReadAudioMetadata(mp4Path)
	if !ok || mMeta.AlbumArtist != "Main Artist" {
		t.Fatalf("MP4 AlbumArtist = %q (ok=%v)", mMeta.AlbumArtist, ok)
	}
	mLyr, ok := ExtractEmbeddedLyrics(mp4Path)
	if !ok || mLyr != "[00:03.00]MP4 lyric" {
		t.Fatalf("MP4 lyrics = %q (ok=%v)", mLyr, ok)
	}
	mLyrB, ok := ExtractEmbeddedLyricsFromBytes(".m4a", mp4Bytes)
	if !ok || mLyrB != "[00:03.00]MP4 lyric" {
		t.Fatalf("MP4 lyrics bytes = %q (ok=%v)", mLyrB, ok)
	}
}

func TestMP3DurationXingVBRIAndCBR(t *testing.T) {
	dir := t.TempDir()

	// MPEG1 Layer III, 128 kbps (brIdx=9), 44100 Hz (srIdx=0), stereo (chanMode=0)
	// Header bytes: 0xFF 0xFB 0x90 0x00 -> frameSize = 144*128000/44100 = 417 bytes
	frameHdr := []byte{0xFF, 0xFB, 0x90, 0x00}

	// 1. Xing header: 1000 frames @ 1152 samples / 44100 Hz = 26s
	xingFrame := make([]byte, 417)
	copy(xingFrame[0:4], frameHdr)
	// MPEG1 stereo sideInfo = 32 -> Xing at offset 36
	copy(xingFrame[36:40], "Xing")
	binary.BigEndian.PutUint32(xingFrame[40:44], 0x03)   // frames + bytes flags
	binary.BigEndian.PutUint32(xingFrame[44:48], 1000)   // 1000 frames -> 26s
	binary.BigEndian.PutUint32(xingFrame[48:52], 624000) // ~192 kbps
	xingPath := filepath.Join(dir, "xing.mp3")
	if err := os.WriteFile(xingPath, xingFrame, 0o644); err != nil {
		t.Fatal(err)
	}
	meta, ok := ReadAudioMetadata(xingPath)
	if !ok || meta.Duration != 26 || meta.BitRate != 192 {
		t.Fatalf("Xing meta = dur:%d br:%d ok:%v; want 26/192/true", meta.Duration, meta.BitRate, ok)
	}

	// 2. VBRI header: 2000 frames -> 52s
	vbriFrame := make([]byte, 417)
	copy(vbriFrame[0:4], frameHdr)
	copy(vbriFrame[36:40], "VBRI")
	binary.BigEndian.PutUint32(vbriFrame[46:50], 1040000) // 160 kbps
	binary.BigEndian.PutUint32(vbriFrame[50:54], 2000)    // 2000 frames -> 52s
	metaVBRI, ok := ParseAudioMetaFromBytes(".mp3", vbriFrame, int64(len(vbriFrame)))
	if !ok || metaVBRI.Duration != 52 || metaVBRI.BitRate != 160 {
		t.Fatalf("VBRI meta = dur:%d br:%d ok:%v; want 52/160/true", metaVBRI.Duration, metaVBRI.BitRate, ok)
	}

	// 3. CBR fallback (2 consecutive valid 128 kbps frames + totalSize = 160000 bytes -> 10s)
	cbrData := make([]byte, 417*2)
	copy(cbrData[0:4], frameHdr)
	copy(cbrData[417:421], frameHdr)
	metaCBR, ok := ParseAudioMetaFromBytes(".mp3", cbrData, 160000)
	if !ok || metaCBR.Duration != 10 || metaCBR.BitRate != 128 {
		t.Fatalf("CBR meta = dur:%d br:%d ok:%v; want 10/128/true", metaCBR.Duration, metaCBR.BitRate, ok)
	}
}

func TestOggVorbisAndOpusMetadata(t *testing.T) {
	dir := t.TempDir()

	// 1. Ogg Vorbis (44100 Hz, last granule = 44100 * 30 = 1323000 -> 30s)
	vorbisIdent := make([]byte, 30)
	copy(vorbisIdent[0:7], "\x01vorbis")
	binary.LittleEndian.PutUint32(vorbisIdent[12:16], 44100)
	vc := buildVorbisComment("vorbis-test", []string{
		"TITLE=Ogg Song",
		"ARTIST=Ogg Artist",
		"ALBUMARTIST=Ogg AlbumArtist",
		"ALBUM=Ogg Album",
		"LYRICS=Ogg embedded lyrics",
	})
	vorbisCommentPkt := append([]byte("\x03vorbis"), vc...)
	var oggBytes []byte
	oggBytes = append(oggBytes, buildOggPage(0, 1001, 0, vorbisIdent)...)
	oggBytes = append(oggBytes, buildOggPage(0, 1001, 1, vorbisCommentPkt)...)
	oggBytes = append(oggBytes, buildOggPage(44100*30, 1001, 2, []byte("audio"))...)

	oggPath := filepath.Join(dir, "sample.ogg")
	if err := os.WriteFile(oggPath, oggBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	om, ok := ReadAudioMetadata(oggPath)
	if !ok || om.Title != "Ogg Song" || om.AlbumArtist != "Ogg AlbumArtist" || om.Duration != 30 {
		t.Fatalf("Ogg Vorbis meta = %+v ok=%v", om, ok)
	}
	olyr, ok := ExtractEmbeddedLyrics(oggPath)
	if !ok || olyr != "Ogg embedded lyrics" {
		t.Fatalf("Ogg lyrics = %q ok=%v", olyr, ok)
	}

	// 2. Ogg Opus (48000 Hz, preSkip=312, last granule = 48000*45 + 312 -> 45s)
	opusHead := make([]byte, 19)
	copy(opusHead[0:8], "OpusHead")
	opusHead[8] = 1
	opusHead[9] = 2
	binary.LittleEndian.PutUint16(opusHead[10:12], 312)
	opusTags := append([]byte("OpusTags"), buildVorbisComment("opus-test", []string{
		"TITLE=Opus Song",
		"ARTIST=Opus Artist",
	})...)
	var opusBytes []byte
	opusBytes = append(opusBytes, buildOggPage(0, 2002, 0, opusHead)...)
	opusBytes = append(opusBytes, buildOggPage(0, 2002, 1, opusTags)...)
	opusBytes = append(opusBytes, buildOggPage(48000*45+312, 2002, 2, []byte("opus-audio"))...)

	opusPath := filepath.Join(dir, "sample.opus")
	if err := os.WriteFile(opusPath, opusBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	opm, ok := ReadAudioMetadata(opusPath)
	if !ok || opm.Title != "Opus Song" || opm.Artist != "Opus Artist" || opm.Duration != 45 {
		t.Fatalf("Opus meta = %+v ok=%v", opm, ok)
	}
}

func TestParseLRCOffset(t *testing.T) {
	pos := ParseLRC("[offset:+500]\n[00:01.00]First\n[00:02.50]Second")
	if !pos.Synced || len(pos.Lines) != 2 || pos.Lines[0].TimeMs != 1500 || pos.Lines[1].TimeMs != 3000 {
		t.Fatalf("positive offset = %+v", pos.Lines)
	}
	neg := ParseLRC("[offset:-1500]\n[00:01.00]Clamped\n[00:03.00]Shifted")
	if !neg.Synced || len(neg.Lines) != 2 || neg.Lines[0].TimeMs != 0 || neg.Lines[1].TimeMs != 1500 {
		t.Fatalf("negative offset = %+v", neg.Lines)
	}
}

func TestScanLocalDirIncrementalAndAlbumArtistGrouping(t *testing.T) {
	root := t.TempDir()
	// Two tracks with different Track Artists but same AlbumArtist & Album -> unified AlbumID!
	t1Bytes := buildTestMP4("Track 1", "Jay Chou", "Jay Chou", "Fantasy", "")
	t2Bytes := buildTestMP4("Track 2", "Jay Chou feat. Lara", "Jay Chou", "Fantasy", "")
	p1 := filepath.Join(root, "t1.m4a")
	p2 := filepath.Join(root, "t2.m4a")
	if err := os.WriteFile(p1, t1Bytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p2, t2Bytes, 0o644); err != nil {
		t.Fatal(err)
	}

	tracks, err := ScanLocalDirIncremental("src-1", root, ScanOptions{}, nil, nil)
	if err != nil || len(tracks) != 2 {
		t.Fatalf("initial scan: len=%d err=%v", len(tracks), err)
	}
	if tracks[0].AlbumID == "" || tracks[0].AlbumID != tracks[1].AlbumID {
		t.Fatalf("expected unified AlbumID via AlbumArtist, got %q vs %q", tracks[0].AlbumID, tracks[1].AlbumID)
	}

	// Simulate cached existing track with custom AddedAt & Title to verify incremental reuse.
	oldAdded := time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC)
	existing := make(map[string]model.Track)
	for _, tr := range tracks {
		tr.AddedAt = oldAdded
		if tr.Location == p1 {
			tr.Title = "Cached Title Marker"
		}
		existing[tr.Location] = tr
	}

	var lastDone, lastTotal int
	tracks2, err := ScanLocalDirIncremental("src-1", root, ScanOptions{}, existing, func(done, total int, phase string) {
		if phase == "scanning" {
			lastDone = done
			lastTotal = total
		}
	})
	if err != nil || len(tracks2) != 2 {
		t.Fatalf("incremental scan: len=%d err=%v", len(tracks2), err)
	}
	if lastDone != 2 || lastTotal != 2 {
		t.Errorf("progress = %d/%d, want 2/2", lastDone, lastTotal)
	}
	for _, tr := range tracks2 {
		if !tr.AddedAt.Equal(oldAdded) {
			t.Errorf("AddedAt not preserved for %s: got %v, want %v", tr.Location, tr.AddedAt, oldAdded)
		}
		if tr.Location == p1 && tr.Title != "Cached Title Marker" {
			t.Errorf("expected cached metadata reuse for unchanged file, got title %q", tr.Title)
		}
	}
}

func TestOggPartialPrefixAndTailDurationAndMP4Tail(t *testing.T) {
	// Build synthetic Ogg Vorbis head (granule=44100*8 = 8s in prefix) + tail (granule=44100*240 = 240s)
	vorbisIdent := make([]byte, 30)
	copy(vorbisIdent[0:7], "\x01vorbis")
	binary.LittleEndian.PutUint32(vorbisIdent[12:16], 44100)
	vc := buildVorbisComment("vorbis-test", []string{"TITLE=Tail Ogg", "ARTIST=Ogg Singer"})
	vorbisCommentPkt := append([]byte("\x03vorbis"), vc...)

	var head []byte
	head = append(head, buildOggPage(0, 777, 0, vorbisIdent)...)
	head = append(head, buildOggPage(0, 777, 1, vorbisCommentPkt)...)
	head = append(head, buildOggPage(44100*8, 777, 2, []byte("early-audio"))...)

	const totalSize int64 = 5 * 1024 * 1024 // 5 MiB file; head is tiny partial prefix

	// Partial prefix MUST NOT report bogus 8s duration / 5000 kbps bitrate!
	meta, ok := ParseAudioMetaFromBytes(".ogg", head, totalSize)
	if !ok || meta.Title != "Tail Ogg" {
		t.Fatalf("expected tags parsed from OGG prefix, got %+v ok=%v", meta, ok)
	}
	if meta.Duration != 0 || meta.BitRate != 0 {
		t.Fatalf("expected partial OGG prefix to omit duration/bitrate, got dur=%d br=%d", meta.Duration, meta.BitRate)
	}

	// Tail bytes with true granule position 44100*240 -> 240s
	tail := append([]byte("mid-stream-garbage"), buildOggPage(44100*240, 777, 99, []byte("end-audio"))...)
	dur, br, ok := ParseOggDurationFromTail(head, tail, totalSize)
	if !ok || dur != 240 || br < 150 || br > 200 {
		t.Fatalf("ParseOggDurationFromTail = dur:%d br:%d ok:%v, want 240/~174/true", dur, br, ok)
	}

	// Non-faststart MP4 trailing moov box (preceded by mdat bytes)
	mvhdPayload := make([]byte, 100)
	mvhdPayload[0] = 0 // version 0
	binary.BigEndian.PutUint32(mvhdPayload[12:16], 1000)   // timescale = 1000
	binary.BigEndian.PutUint32(mvhdPayload[16:20], 185000) // duration = 185s
	mvhd := buildMP4Atom("mvhd", mvhdPayload)
	ilst := buildMP4Atom("ilst", buildMP4Atom("\xa9nam", buildMP4Data(1, []byte("Trailing Moov"))))
	udta := buildMP4Atom("udta", buildMP4Atom("meta", append([]byte{0, 0, 0, 0}, ilst...)))
	moov := buildMP4Atom("moov", append(mvhd, udta...))
	mp4Tail := append([]byte("mdat-trailing-audio-payload-bytes"), moov...)

	mp4Meta, ok := ParseMP4MetaFromTail(mp4Tail, 4*1024*1024)
	if !ok || mp4Meta.Duration != 185 || mp4Meta.Title != "Trailing Moov" || mp4Meta.BitRate == 0 {
		t.Fatalf("ParseMP4MetaFromTail = %+v ok=%v, want dur=185 title='Trailing Moov'", mp4Meta, ok)
	}
}

func buildMP4FreeformAtom(mean, name, value string) []byte {
	meanBox := buildMP4Atom("mean", append([]byte{0, 0, 0, 0}, []byte(mean)...))
	nameBox := buildMP4Atom("name", append([]byte{0, 0, 0, 0}, []byte(name)...))
	dataBox := buildMP4Data(1, []byte(value))
	payload := make([]byte, 0, len(meanBox)+len(nameBox)+len(dataBox))
	payload = append(payload, meanBox...)
	payload = append(payload, nameBox...)
	payload = append(payload, dataBox...)
	return buildMP4Atom("----", payload)
}

func TestMP4FreeformReplayGainAtoms(t *testing.T) {
	var ilstPayload []byte
	ilstPayload = append(ilstPayload, buildMP4Atom("\xa9nam", buildMP4Data(1, []byte("RG Track")))...)
	ilstPayload = append(ilstPayload, buildMP4Atom("\xa9ART", buildMP4Data(1, []byte("RG Artist")))...)
	ilstPayload = append(ilstPayload, buildMP4FreeformAtom("com.apple.iTunes", "replaygain_track_gain", "-7.35 dB")...)
	ilstPayload = append(ilstPayload, buildMP4FreeformAtom("com.apple.iTunes", "REPLAYGAIN_ALBUM_GAIN", "-5.10 dB")...)

	ilst := buildMP4Atom("ilst", ilstPayload)
	meta := buildMP4Atom("meta", append([]byte{0, 0, 0, 0}, ilst...))
	udta := buildMP4Atom("udta", meta)
	moov := buildMP4Atom("moov", udta)
	ftyp := buildMP4Atom("ftyp", []byte("M4A \x00\x00\x00\x00M4A isom"))
	mp4Bytes := append(ftyp, moov...)

	dir := t.TempDir()
	path := filepath.Join(dir, "rg.m4a")
	if err := os.WriteFile(path, mp4Bytes, 0o644); err != nil {
		t.Fatal(err)
	}

	gotFile, ok := ReadAudioMetadata(path)
	if !ok || gotFile.Title != "RG Track" || gotFile.ReplayGainTrack != -7.35 || gotFile.ReplayGainAlbum != -5.10 {
		t.Fatalf("ReadAudioMetadata = %+v ok=%v, want track=-7.35 album=-5.10", gotFile, ok)
	}

	gotBytes, ok := ParseAudioMetaFromBytes(".m4a", mp4Bytes, int64(len(mp4Bytes)))
	if !ok || gotBytes.ReplayGainTrack != -7.35 || gotBytes.ReplayGainAlbum != -5.10 {
		t.Fatalf("ParseAudioMetaFromBytes = %+v ok=%v, want track=-7.35 album=-5.10", gotBytes, ok)
	}

	tailBytes := append([]byte("mdat-audio-bytes"), moov...)
	gotTail, ok := ParseMP4MetaFromTail(tailBytes, int64(len(tailBytes)))
	if !ok || gotTail.ReplayGainTrack != -7.35 || gotTail.ReplayGainAlbum != -5.10 {
		t.Fatalf("ParseMP4MetaFromTail = %+v ok=%v, want track=-7.35 album=-5.10", gotTail, ok)
	}
}
