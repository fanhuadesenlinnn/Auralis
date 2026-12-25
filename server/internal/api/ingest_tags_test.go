package api

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"openmusic/server/internal/config"
)

func TestWithEmbeddedStreamArgsKeepsOriginalAudio(t *testing.T) {
	base := []string{"-y", "-i", "in.m4a", "-vn", "-metadata", "title=嗵嗵", "-c:a", "copy", "-movflags", "+faststart", "out.m4a"}
	got := withEmbeddedStreamArgs(base, copyTagOpts{Year: 2024, Genre: "Pop", CoverPath: "cover.jpg", Lyrics: "la"})
	joined := strings.Join(got, "\n")
	for _, want := range []string{"-c", "copy", "-metadata", "date=2024", "genre=Pop", "cover.jpg", "-map", "0:a:0", "-map", "1:0", "-disposition:v:0", "attached_pic"} {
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

func TestWithEmbeddedStreamArgsAACReencodeWithCoverUsesCVCopy(t *testing.T) {
	base := []string{"-y", "-i", "in.webm", "-vn", "-metadata", "title=天空之城", "-c:a", "aac", "-b:a", "256k", "-movflags", "+faststart", "out.m4a"}
	got := withEmbeddedStreamArgs(base, copyTagOpts{Year: 2009, Genre: "Folk", CoverPath: "cover.jpg"})
	for _, pair := range [][2]string{
		{"-c:a", "aac"},
		{"-b:a", "256k"},
		{"-movflags", "+faststart"},
		{"-c:v", "copy"},
		{"-disposition:v:0", "attached_pic"},
	} {
		idx := slices.Index(got, pair[0])
		if idx < 0 || idx+1 >= len(got) || got[idx+1] != pair[1] {
			t.Fatalf("expected %s %s in %v", pair[0], pair[1], got)
		}
	}
	if slices.Contains(got, "-c") {
		t.Fatalf("must not rewrite -c:a aac into -c copy: %v", got)
	}
}

func TestWithEmbeddedStreamArgsLosslessWAVToFLACWithCover(t *testing.T) {
	base := []string{"-y", "-i", "in.wav", "-vn", "-metadata", "title=Lossless", "-c:a", "flac", "out.flac"}
	got := withEmbeddedStreamArgs(base, copyTagOpts{CoverPath: "cover.png"})
	aIdx := slices.Index(got, "-c:a")
	if aIdx < 0 || aIdx+1 >= len(got) || got[aIdx+1] != "flac" {
		t.Fatalf("expected lossless -c:a flac preserved in %v", got)
	}
	vIdx := slices.Index(got, "-c:v")
	if vIdx < 0 || vIdx+1 >= len(got) || got[vIdx+1] != "copy" {
		t.Fatalf("expected -c:v copy for cover in %v", got)
	}
	if slices.Contains(got, "aac") || slices.Contains(got, "libmp3lame") {
		t.Fatalf("lossless input must never be transcoded to lossy: %v", got)
	}
}

func TestRemuxExternalAudioFileTagsWebmToM4AAndLosslessFLAC(t *testing.T) {
	origFF := ffmpegPostRunner
	defer func() { ffmpegPostRunner = origFF }()

	srv := &Server{Cfg: config.Config{DataDir: t.TempDir()}}
	coverPath := filepath.Join(t.TempDir(), "cover.jpg")
	if err := os.WriteFile(coverPath, []byte("fakejpg"), 0o644); err != nil {
		t.Fatal(err)
	}

	var calls [][]string
	ffmpegPostRunner = func(ctx context.Context, ffmpegBin string, args []string) error {
		calls = append(calls, append([]string(nil), args...))
		outPath := args[len(args)-1]
		return os.WriteFile(outPath, []byte("remuxed-output"), 0o644)
	}

	// 1. .webm + cover -> .m4a with -c:a aac -b:a 256k and -c:v copy
	outPath, outExt, embedded, err := srv.remuxExternalAudioFileTags(context.Background(), "/tmp/in.webm", t.TempDir(), ".webm", copyTagOpts{
		Title: "Song", Artist: "Artist", CoverPath: coverPath,
	})
	if err != nil {
		t.Fatalf("remux webm err: %v", err)
	}
	if outExt != ".m4a" || !strings.HasSuffix(outPath, ".m4a") || !embedded {
		t.Fatalf("expected .m4a with embedded cover, got path=%q ext=%q embedded=%v", outPath, outExt, embedded)
	}
	if len(calls) != 1 || !slices.Contains(calls[0], "aac") || !slices.Contains(calls[0], "-c:v") {
		t.Fatalf("unexpected webm ffmpeg args: %v", calls)
	}

	// 2. .flac + cover -> .flac strictly lossless (-c copy)
	calls = nil
	outPath, outExt, embedded, err = srv.remuxExternalAudioFileTags(context.Background(), "/tmp/in.flac", t.TempDir(), ".flac", copyTagOpts{
		Title: "HiRes", Artist: "Artist", CoverPath: coverPath,
	})
	if err != nil {
		t.Fatalf("remux flac err: %v", err)
	}
	if outExt != ".flac" || !strings.HasSuffix(outPath, ".flac") || !embedded {
		t.Fatalf("expected .flac with embedded cover, got path=%q ext=%q embedded=%v", outPath, outExt, embedded)
	}
	if len(calls) != 1 || slices.Contains(calls[0], "aac") || !slices.Contains(calls[0], "-c") {
		t.Fatalf("expected lossless flac stream copy args, got %v", calls)
	}
}
