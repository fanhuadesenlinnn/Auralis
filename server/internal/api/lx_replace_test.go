package api

import (
	"testing"

	"openmusic/server/internal/scanner"
)

func TestDetectTrialClip(t *testing.T) {
	// 30s VIP preview when full song is 195s -> must reject
	if ok, _ := detectTrialClip(30, 195, 480813); !ok {
		t.Fatalf("expected 30s/195s clip to be rejected as trial")
	}
	// 60s VIP preview when full song is 240s -> must reject
	if ok, _ := detectTrialClip(60, 240, 960000); !ok {
		t.Fatalf("expected 60s/240s clip to be rejected as trial")
	}
	// 30s 128k MP3 when expected duration is unknown -> must reject
	if ok, _ := detectTrialClip(30, 0, 480813); !ok {
		t.Fatalf("expected 30s/480KB unknown-duration clip to be rejected as trial")
	}
	// Full 195s track -> must pass
	if ok, reason := detectTrialClip(195, 195, 4500000); ok {
		t.Fatalf("full track falsely rejected: %s", reason)
	}
	// Legitimate 75s intro when expected is 75s -> must pass
	if ok, reason := detectTrialClip(75, 75, 1800000); ok {
		t.Fatalf("legitimate 75s track falsely rejected: %s", reason)
	}
}

func TestVerifyDownloadedAudioCorruptDurationAndGenreSanitization(t *testing.T) {
	// Corrupt wantDur (<15s from broken OGG) must not reject valid downloaded 240s audio
	if err := verifyDownloadedAudioForAutoBackfill(
		scanner.AudioMeta{Title: "故乡", Duration: 240},
		"许巍 - 故乡",
		"故鄕",
		"许巍",
		9,
	); err != nil {
		t.Fatalf("expected corrupt 9s wantDur not to reject valid 240s download, got %v", err)
	}

	// Dirty genre "kuwo" must normalize to empty so fallback tagOpt.Genre can populate it
	if got := scanner.NormalizeGenre("kuwo"); got != "" {
		t.Fatalf("expected NormalizeGenre('kuwo') == '', got %q", got)
	}
}
