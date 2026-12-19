package scanner

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanLocalDirAndSidecars(t *testing.T) {
	tmp := t.TempDir()
	albumDir := filepath.Join(tmp, "Jay Chou", "Fantasy")
	if err := os.MkdirAll(albumDir, 0o755); err != nil {
		t.Fatal(err)
	}

	audioPath := filepath.Join(albumDir, "01 - Love Before AD.flac")
	if err := os.WriteFile(audioPath, []byte("fakeflacdata"), 0o644); err != nil {
		t.Fatal(err)
	}
	coverPath := filepath.Join(albumDir, "cover.jpg")
	if err := os.WriteFile(coverPath, []byte("fakejpg"), 0o644); err != nil {
		t.Fatal(err)
	}
	lrcPath := filepath.Join(albumDir, "01 - Love Before AD.lrc")
	if err := os.WriteFile(lrcPath, []byte("[00:01.00]Hello\n[00:05.50]World\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tracks, err := ScanLocalDir("src-local", tmp)
	if err != nil {
		t.Fatalf("ScanLocalDir failed: %v", err)
	}
	if len(tracks) != 1 {
		t.Fatalf("expected 1 track, got %d", len(tracks))
	}
	tr := tracks[0]
	if tr.Title != "Love Before AD" {
		t.Errorf("expected title 'Love Before AD', got %q", tr.Title)
	}
	if tr.Artist != "Jay Chou" {
		t.Errorf("expected artist 'Jay Chou', got %q", tr.Artist)
	}
	if tr.Album != "Fantasy" {
		t.Errorf("expected album 'Fantasy', got %q", tr.Album)
	}
	if tr.TrackNumber != 1 {
		t.Errorf("expected track number 1, got %d", tr.TrackNumber)
	}
	if !tr.HasCover {
		t.Errorf("expected HasCover=true")
	}
	if !tr.HasLyrics {
		t.Errorf("expected HasLyrics=true")
	}
}

func TestParseLRC(t *testing.T) {
	raw := "[00:10.50]Second line\n[00:02.00][00:20.00]Repeated line\n"
	res := ParseLRC(raw)
	if !res.Synced {
		t.Fatal("expected Synced=true")
	}
	if len(res.Lines) != 3 {
		t.Fatalf("expected 3 parsed lines, got %d", len(res.Lines))
	}
	if res.Lines[0].TimeMs != 2000 || res.Lines[0].Text != "Repeated line" {
		t.Errorf("unexpected first line: %+v", res.Lines[0])
	}
	if res.Lines[1].TimeMs != 10500 {
		t.Errorf("unexpected second line time: %d", res.Lines[1].TimeMs)
	}
	if res.Lines[2].TimeMs != 20000 {
		t.Errorf("unexpected third line time: %d", res.Lines[2].TimeMs)
	}
}
