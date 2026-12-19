package transcode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
)

// Spec describes a validated FFmpeg transcoding target.
type Spec struct {
	Format      string
	BitRateKbps int
	ContentType string
	FFmpegArgs  []string
}

var formatTable = map[string]struct {
	contentType string
	codec       string
	container   string
}{
	"mp3":  {contentType: "audio/mpeg", codec: "libmp3lame", container: "mp3"},
	"opus": {contentType: "audio/ogg", codec: "libopus", container: "ogg"},
	"ogg":  {contentType: "audio/ogg", codec: "libvorbis", container: "ogg"},
	"aac":  {contentType: "audio/aac", codec: "aac", container: "adts"},
	"flac": {contentType: "audio/flac", codec: "flac", container: "flac"},
}

// ParseSpec validates query parameters (format, maxBitRate) and returns a transcode Spec.
// Returns (Spec{}, false, nil) when no transcoding is requested (passthrough original stream).
func ParseSpec(rawFormat, rawMaxBitRate string) (Spec, bool, error) {
	f := strings.ToLower(strings.TrimSpace(rawFormat))
	brStr := strings.TrimSpace(rawMaxBitRate)

	if f == "" || f == "raw" || f == "original" {
		if brStr == "" || brStr == "0" {
			return Spec{}, false, nil
		}
		// Default to mp3 when only maxBitRate is provided
		f = "mp3"
	}

	entry, ok := formatTable[f]
	if !ok {
		return Spec{}, false, fmt.Errorf("unsupported transcode format: %s", f)
	}

	kbps := 192
	if brStr != "" {
		v, err := strconv.Atoi(brStr)
		if err != nil || v < 0 {
			return Spec{}, false, fmt.Errorf("invalid maxBitRate: %s", brStr)
		}
		if v > 0 {
			if v < 32 {
				v = 32
			}
			if v > 512 {
				v = 512
			}
			kbps = v
		}
	}

	args := []string{"-vn", "-c:a", entry.codec}
	if f != "flac" {
		args = append(args, "-b:a", fmt.Sprintf("%dk", kbps))
	}
	args = append(args, "-f", entry.container, "pipe:1")

	return Spec{
		Format:      f,
		BitRateKbps: kbps,
		ContentType: entry.contentType,
		FFmpegArgs:  args,
	}, true, nil
}

// StreamLocal transcodes a local file via ffmpeg and streams directly to w.
// Context cancellation kills ffmpeg cleanly and reaps the child process.
func StreamLocal(ctx context.Context, w http.ResponseWriter, ffmpegPath, localPath string, spec Spec) error {
	if ffmpegPath == "" {
		ffmpegPath = "ffmpeg"
	}
	args := append([]string{"-hide_banner", "-loglevel", "error", "-i", localPath}, spec.FFmpegArgs...)
	return runFFmpegToResponse(ctx, w, ffmpegPath, args, nil, spec.ContentType)
}

// StreamReader transcodes an upstream audio reader (e.g., WebDAV stream) via ffmpeg stdin
// so upstream credentials never appear in process arguments.
func StreamReader(ctx context.Context, w http.ResponseWriter, ffmpegPath string, src io.Reader, spec Spec) error {
	if src == nil {
		return errors.New("nil source reader")
	}
	if ffmpegPath == "" {
		ffmpegPath = "ffmpeg"
	}
	args := append([]string{"-hide_banner", "-loglevel", "error", "-i", "pipe:0"}, spec.FFmpegArgs...)
	return runFFmpegToResponse(ctx, w, ffmpegPath, args, src, spec.ContentType)
}

func runFFmpegToResponse(ctx context.Context, w http.ResponseWriter, ffmpegPath string, args []string, stdin io.Reader, contentType string) error {
	cmd := exec.CommandContext(ctx, ffmpegPath, args...)
	if stdin != nil {
		cmd.Stdin = stdin
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start ffmpeg: %w", err)
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)

	_, _ = io.Copy(w, stdout)
	_ = cmd.Wait()
	// Headers and 200 status are already committed; returning an error here
	// would cause callers to call http.Error(w, ..., 500) on a committed stream.
	return nil
}
