package api

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openmusic/server/internal/metadata"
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

func TestTryAutoFetchBestCoverIncludesYouTubeMusic(t *testing.T) {
	srv, _ := newCoverTestServer(t, false)
	allowLoopbackCoverURLForTest = true
	t.Cleanup(func() { allowLoopbackCoverURLForTest = false })

	// Generate a valid 300x300 PNG (> 200x200 and > 1024 bytes)
	bigImg := image.NewRGBA(image.Rect(0, 0, 300, 300))
	for y := 0; y < 300; y++ {
		for x := 0; x < 300; x++ {
			bigImg.Set(x, y, color.RGBA{R: uint8((x * 11) % 256), G: uint8((y * 17) % 256), B: uint8((x ^ y) % 256), A: 255})
		}
	}
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, bigImg)

	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBuf.Bytes())
	}))
	defer imgSrv.Close()

	// Empty iTunes response so Tier 2c YouTube Music provides the cover
	itunesSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"resultCount": 0, "results": []}`))
	}))
	defer itunesSrv.Close()

	ytmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"contents": map[string]any{
				"items": []any{
					map[string]any{
						"musicResponsiveListItemRenderer": map[string]any{
							"playlistItemData": map[string]any{"videoId": "ytmCov12345"},
							"thumbnail": map[string]any{
								"musicThumbnailRenderer": map[string]any{
									"thumbnail": map[string]any{
										"thumbnails": []any{
											map[string]any{"url": imgSrv.URL + "/ytm-cover.png"},
										},
									},
								},
							},
							"flexColumns": []any{
								map[string]any{"musicResponsiveListItemFlexColumnRenderer": map[string]any{"text": map[string]any{"runs": []any{map[string]any{"text": "天空の城 (2009 Studio) - Sky City (2009 Studio)"}}}}},
								map[string]any{"musicResponsiveListItemFlexColumnRenderer": map[string]any{"text": map[string]any{"runs": []any{map[string]any{"text": "Song"}, map[string]any{"text": " • "}, map[string]any{"text": "Li Zhi"}, map[string]any{"text": " • "}, map[string]any{"text": "我爱南京"}, map[string]any{"text": " • "}, map[string]any{"text": "4:16"}}}}},
							},
						},
					},
				},
			},
		})
	}))
	defer ytmSrv.Close()

	origYTM := ytmAPIBase
	ytmAPIBase = ytmSrv.URL
	defer func() { ytmAPIBase = origYTM }()

	srv.Enricher = &metadata.Enricher{
		BaseURL:    itunesSrv.URL,
		HTTPClient: itunesSrv.Client(),
		Countries:  []string{"cn"},
	}
	_ = srv.saveExtSourcesConfig(extSourcesConfig{
		YTMEnabled:         true,
		MusicBrainzEnabled: false,
	})

	now := time.Now()
	tr := model.Track{
		ID:         "tr-ytm-auto",
		Title:      "天空之城",
		Artist:     "李志",
		Album:      "我爱南京",
		Duration:   256,
		AddedAt:    now,
		ModifiedAt: now,
	}
	if err := srv.Store.UpsertTrack(tr); err != nil {
		t.Fatalf("UpsertTrack: %v", err)
	}

	if !srv.tryAutoFetchBestCover(context.Background(), tr) {
		t.Fatalf("expected tryAutoFetchBestCover to fetch cover from YouTube Music")
	}
	updated, err := srv.Store.GetTrack(tr.ID)
	if err != nil {
		t.Fatalf("GetTrack: %v", err)
	}
	if !updated.HasCover || !strings.HasSuffix(updated.CoverPath, ".png") {
		t.Fatalf("expected persisted custom PNG cover from YTM, got hasCover=%v path=%q", updated.HasCover, updated.CoverPath)
	}
}
