package transcode

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestBuildFFmpegArgsWithOffset(t *testing.T) {
	spec, ok, err := ParseSpec("mp3", "192")
	if err != nil || !ok {
		t.Fatalf("ParseSpec failed: %v", err)
	}
	localArgs := buildLocalFFmpegArgs("/tmp/a.flac", spec, 42.5)
	joined := strings.Join(localArgs, " ")
	if !strings.Contains(joined, "-ss 42.500 -i /tmp/a.flac") {
		t.Fatalf("expected input seek before -i, got: %s", joined)
	}
	readerArgs := buildReaderFFmpegArgs(spec, 15)
	joinedR := strings.Join(readerArgs, " ")
	if !strings.Contains(joinedR, "-i pipe:0 -ss 15.000") {
		t.Fatalf("expected seek after -i pipe:0, got: %s", joinedR)
	}
}

func TestCacheLRUEvictionAndRangeServe(t *testing.T) {
	dir := t.TempDir()
	cache := NewCache(dir, 20)
	spec, _, _ := ParseSpec("mp3", "192")

	p1 := cache.PathFor("tr-1", spec)
	p2 := cache.PathFor("tr-2", spec)
	p3 := cache.PathFor("tr-3", spec)

	if err := os.WriteFile(p1, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p2, []byte("ABCDEFGHIJ"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p3, []byte("abcdefghij"), 0o644); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().Add(-3 * time.Minute)
	_ = os.Chtimes(p1, t0, t0)
	_ = os.Chtimes(p2, t0.Add(time.Minute), t0.Add(time.Minute))
	_ = os.Chtimes(p3, t0.Add(2*time.Minute), t0.Add(2*time.Minute))

	cache.EvictIfNeeded()
	if _, err := os.Stat(p1); !os.IsNotExist(err) {
		t.Fatalf("expected oldest entry tr-1 to be evicted")
	}
	if _, ok := cache.Lookup("tr-2", spec); !ok {
		t.Fatalf("expected tr-2 to remain cached")
	}
	if _, ok := cache.Lookup("tr-3", spec); !ok {
		t.Fatalf("expected tr-3 to remain cached")
	}

	// ServeCached should support HTTP Range (206 Partial Content).
	req := httptest.NewRequest(http.MethodGet, "/api/stream/tr-2?format=mp3&maxBitRate=192", nil)
	req.Header.Set("Range", "bytes=2-5")
	rec := httptest.NewRecorder()
	if !cache.ServeCached(rec, req, "tr-2", spec) {
		t.Fatal("expected cache hit")
	}
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "CDEF" {
		t.Fatalf("unexpected range response: code=%d body=%q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Auralis-Transcode-Cache") != "HIT" {
		t.Fatalf("expected cache HIT header, got %q", rec.Header().Get("X-Auralis-Transcode-Cache"))
	}
}

func TestStreamLocalCachedPopulatesAndHitsCache(t *testing.T) {
	dir := t.TempDir()
	fakeFFmpeg := filepath.Join(dir, "fake-ffmpeg.sh")
	script := "#!/bin/sh\nprintf 'TRANSCODED_AUDIO_PAYLOAD_12345'\n"
	if err := os.WriteFile(fakeFFmpeg, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cacheDir := filepath.Join(dir, "transcode_cache")
	cache := NewCache(cacheDir, 1024*1024)
	spec, _, _ := ParseSpec("mp3", "192")

	// First request: cache miss, runs fake ffmpeg and populates cache
	req1 := httptest.NewRequest(http.MethodGet, "/api/stream/tr-9?format=mp3&maxBitRate=192", nil)
	rec1 := httptest.NewRecorder()
	if err := StreamLocalCached(context.Background(), rec1, req1, cache, "tr-9", fakeFFmpeg, "/nonexistent", spec, 0); err != nil {
		t.Fatalf("first stream failed: %v", err)
	}
	if rec1.Code != http.StatusOK || rec1.Body.String() != "TRANSCODED_AUDIO_PAYLOAD_12345" {
		t.Fatalf("unexpected first stream: %d %q", rec1.Code, rec1.Body.String())
	}

	// Second request: cache hit with Range support (fakeFFmpeg not even needed)
	req2 := httptest.NewRequest(http.MethodGet, "/api/stream/tr-9?format=mp3&maxBitRate=192", nil)
	req2.Header.Set("Range", "bytes=0-9")
	rec2 := httptest.NewRecorder()
	if err := StreamLocalCached(context.Background(), rec2, req2, cache, "tr-9", "/bad/ffmpeg", "/nonexistent", spec, 0); err != nil {
		t.Fatalf("cached stream failed: %v", err)
	}
	if rec2.Code != http.StatusPartialContent || rec2.Body.String() != "TRANSCODED" {
		t.Fatalf("unexpected cached range stream: %d %q", rec2.Code, rec2.Body.String())
	}
}
