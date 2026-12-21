package api

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"testing"
	"time"

	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
)

func TestScoreCoverCandidatePrefersOriginalAlbumOverCompilation(t *testing.T) {
	orig := scoreCoverCandidate("晴天", "周杰伦", "叶惠美", 269, "晴天", "周杰伦", "叶惠美", 269, 0.9)
	comp := scoreCoverCandidate("晴天", "周杰伦", "叶惠美", 269, "晴天", "周杰伦", "周杰伦精选合集", 269, 0.9)
	wrongArtist := scoreCoverCandidate("晴天", "周杰伦", "叶惠美", 269, "晴天", "陌生翻唱", "翻唱精选", 269, 0.9)

	if orig <= comp {
		t.Fatalf("expected original album cover (%v) > compilation cover (%v)", orig, comp)
	}
	if orig < 0.85 {
		t.Fatalf("expected original album cover score >= 0.85, got %v", orig)
	}
	if wrongArtist != 0 {
		t.Fatalf("expected wrong artist cover to be rejected (0), got %v", wrongArtist)
	}
}

func TestValidateCoverImageBytes(t *testing.T) {
	// Tiny 32x32 PNG should be rejected
	smallImg := image.NewRGBA(image.Rect(0, 0, 32, 32))
	var smallBuf bytes.Buffer
	_ = png.Encode(&smallBuf, smallImg)
	if validateCoverImageBytes(smallBuf.Bytes()) {
		t.Fatalf("expected 32x32 image to be rejected")
	}

	// Valid 300x300 PNG with noise (>4KB) should pass
	bigImg := image.NewRGBA(image.Rect(0, 0, 300, 300))
	for y := 0; y < 300; y++ {
		for x := 0; x < 300; x++ {
			bigImg.Set(x, y, color.RGBA{R: uint8((x * 7) % 256), G: uint8((y * 13) % 256), B: uint8((x ^ y) % 256), A: 255})
		}
	}
	var bigBuf bytes.Buffer
	_ = png.Encode(&bigBuf, bigImg)
	if !validateCoverImageBytes(bigBuf.Bytes()) {
		t.Fatalf("expected 300x300 PNG (%d bytes) to pass", bigBuf.Len())
	}
}

func TestSQLiteClearDownloadJobsPreservesActive(t *testing.T) {
	st, err := store.NewSQLiteStore(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer st.Close()

	now := time.Now()
	statuses := []string{"queued", "searching", "downloading", "done", "skipped", "canceled", "failed"}
	for i, s := range statuses {
		_, err := st.SaveDownloadJob(model.DownloadJob{
			ID:        "dl-" + s,
			Title:     "Song",
			Artist:    "Artist",
			Status:    s,
			CreatedAt: now.Add(time.Duration(i) * time.Second),
			UpdatedAt: now,
		})
		if err != nil {
			t.Fatalf("SaveDownloadJob(%s): %v", s, err)
		}
	}

	deleted, err := st.ClearDownloadJobs("finished")
	if err != nil {
		t.Fatalf("ClearDownloadJobs: %v", err)
	}
	if deleted != 3 { // done + skipped + canceled
		t.Fatalf("deleted = %d, want 3", deleted)
	}
	sum := st.CountDownloadJobsByStatus()
	if sum.Queued != 1 || sum.Active != 2 || sum.Failed != 1 || sum.Done != 0 || sum.Skipped != 0 || sum.Canceled != 0 {
		t.Fatalf("unexpected remaining summary: %+v", sum)
	}
}
