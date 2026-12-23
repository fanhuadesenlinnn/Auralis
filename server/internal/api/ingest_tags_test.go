package api

import (
	"strings"
	"testing"
)

func TestWithEmbeddedStreamArgsKeepsOriginalAudio(t *testing.T) {
	base := []string{"-y", "-i", "in.webm", "-vn", "-metadata", "title=嗵嗵", "-c:a", "copy", "out.webm"}
	got := withEmbeddedStreamArgs(base, copyTagOpts{Year: 2024, Genre: "Pop", CoverPath: "cover.jpg", Lyrics: "la"})
	joined := strings.Join(got, "\n")
	for _, want := range []string{"-c", "copy", "-metadata", "date=2024", "genre=Pop", "cover.jpg", "-map", "0:a:0"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %v", want, got)
		}
	}
	if strings.Contains(joined, "libmp3lame") || strings.Contains(joined, "aac") {
		t.Fatalf("re-encoded audio: %v", got)
	}
}

func TestWithEmbeddedStreamArgsNoCoverStillCopies(t *testing.T) {
	base := []string{"-y", "-i", "in.flac", "-vn", "-c:a", "copy", "out.flac"}
	got := withEmbeddedStreamArgs(base, copyTagOpts{Genre: "Folk"})
	if strings.Join(got, " ") != "-y -i in.flac -vn -metadata genre=Folk -c:a copy out.flac" {
		t.Fatalf("args = %v", got)
	}
}
