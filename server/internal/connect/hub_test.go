package connect

import (
	"bytes"
	"testing"
)

func TestComputeAcceptKey(t *testing.T) {
	// RFC 6455 Section 1.3 official test vector
	got := ComputeAcceptKey("dGhlIHNhbXBsZSBub25jZQ==")
	want := "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="
	if got != want {
		t.Fatalf("ComputeAcceptKey mismatch: got %q want %q", got, want)
	}
}

func TestWSFrameRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	msg := []byte(`{"type":"state_update","playing":true}`)
	if err := writeWSFrame(&buf, 0x1, msg); err != nil {
		t.Fatalf("writeWSFrame failed: %v", err)
	}
	op, payload, err := readWSFrame(&buf)
	if err != nil {
		t.Fatalf("readWSFrame failed: %v", err)
	}
	if op != 0x1 || string(payload) != string(msg) {
		t.Fatalf("round-trip mismatch: op=%d payload=%q", op, string(payload))
	}
}
