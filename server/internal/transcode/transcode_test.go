package transcode

import (
	"testing"
)

func TestParseSpec(t *testing.T) {
	// Passthrough cases
	if _, ok, err := ParseSpec("", ""); err != nil || ok {
		t.Fatalf("expected passthrough for empty params, got ok=%v err=%v", ok, err)
	}
	if _, ok, err := ParseSpec("raw", "0"); err != nil || ok {
		t.Fatalf("expected passthrough for raw/0, got ok=%v err=%v", ok, err)
	}

	// Explicit opus transcode
	spec, ok, err := ParseSpec("opus", "128")
	if err != nil || !ok {
		t.Fatalf("expected opus spec, got ok=%v err=%v", ok, err)
	}
	if spec.Format != "opus" || spec.BitRateKbps != 128 || spec.ContentType != "audio/ogg" {
		t.Fatalf("unexpected opus spec: %+v", spec)
	}

	// Only maxBitRate defaults to mp3 and clamps lower bound
	spec, ok, err = ParseSpec("", "16")
	if err != nil || !ok {
		t.Fatalf("expected mp3 fallback spec, got ok=%v err=%v", ok, err)
	}
	if spec.Format != "mp3" || spec.BitRateKbps != 32 {
		t.Fatalf("expected clamped mp3 32k, got %+v", spec)
	}

	// Unsupported format
	if _, _, err := ParseSpec("wma", "192"); err == nil {
		t.Fatal("expected error for unsupported format")
	}
}
