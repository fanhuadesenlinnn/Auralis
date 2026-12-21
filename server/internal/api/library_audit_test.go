package api

import (
	"os"
	"path/filepath"
	"testing"

	"openmusic/server/internal/model"
)

func TestDetectAudioExtFromMagic(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"flac", []byte("fLaC\x00\x00\x00\x22abcdefgh"), ".flac"},
		{"mp3-id3", []byte("ID3\x03\x00\x00\x00\x00\x00\x00abcdefgh"), ".mp3"},
		{"mp3-sync", []byte{0xFF, 0xFB, 0x90, 0x64, 0, 0, 0, 0}, ".mp3"},
		{"ogg", []byte("OggS\x00\x02\x00\x00\x00\x00\x00\x00"), ".ogg"},
		{"m4a", []byte{0, 0, 0, 0x20, 'f', 't', 'y', 'p', 'M', '4', 'A', ' '}, ".m4a"},
		{"wav", []byte("RIFF\x24\x00\x00\x00WAVEfmt "), ".wav"},
	}
	for _, tc := range cases {
		p := filepath.Join(dir, tc.name+".bin")
		if err := os.WriteFile(p, tc.data, 0o644); err != nil {
			t.Fatal(err)
		}
		if got := detectAudioExtFromMagic(p); got != tc.want {
			t.Errorf("detectAudioExtFromMagic(%s) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestClassifyTrackIssue(t *testing.T) {
	// 469KB disguised .flac with duration 0 -> suspected_trial
	kind, _ := classifyTrackIssue(model.Track{ID: "t1", Suffix: "flac", Duration: 0, Size: 469 * 1024})
	if kind != "suspected_trial" {
		t.Fatalf("expected suspected_trial for 469KB 0s flac, got %q", kind)
	}
	// 30s MP3 trial -> suspected_trial
	kind, _ = classifyTrackIssue(model.Track{ID: "t2", Suffix: "mp3", Duration: 30, Size: 480 * 1024})
	if kind != "suspected_trial" {
		t.Fatalf("expected suspected_trial for 30s mp3, got %q", kind)
	}
	// 3.5MB 0s flac -> fake_lossless
	kind, _ = classifyTrackIssue(model.Track{ID: "t3", Suffix: "flac", Duration: 0, BitRate: 0, Size: 3500 * 1024})
	if kind != "fake_lossless" {
		t.Fatalf("expected fake_lossless for unparseable 3.5MB flac, got %q", kind)
	}
	// Genuine FLAC -> clean
	kind, _ = classifyTrackIssue(model.Track{ID: "t4", Suffix: "flac", Duration: 240, BitRate: 920, Size: 27 * 1024 * 1024})
	if kind != "" {
		t.Fatalf("expected genuine flac to be clean, got %q", kind)
	}
}
