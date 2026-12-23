package fingerprint

import "testing"

func TestSimilarityIdentical(t *testing.T) {
	a := []uint32{1, 2, 3, 4, 5, 6, 7, 8}
	if got := Similarity(a, append([]uint32{}, a...)); got < 0.99 {
		t.Fatalf("identical similarity = %v", got)
	}
}

func TestSimilarityDifferent(t *testing.T) {
	a := []uint32{0, 0, 0, 0, 0, 0, 0, 0}
	b := []uint32{0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff}
	if got := Similarity(a, b); got > 0.1 {
		t.Fatalf("different similarity = %v", got)
	}
}

func TestParseRaw(t *testing.T) {
	got := ParseRaw("1, 2, 3")
	if len(got) != 3 || got[2] != 3 {
		t.Fatalf("parse = %v", got)
	}
}
