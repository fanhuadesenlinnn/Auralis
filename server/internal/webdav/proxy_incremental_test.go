package webdav

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"openmusic/server/internal/model"
)

func TestScanIncrementalAndDeleteFile(t *testing.T) {
	var rangeFetches atomic.Int64
	var deleteCalled atomic.Int64
	modTime := time.Date(2025, 3, 10, 12, 0, 0, 0, time.UTC)
	modHTTP := modTime.Format(http.TimeFormat)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "davuser" || p != "davpass" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method {
		case "PROPFIND":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusMultiStatus)
			fmt.Fprintf(w, `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:">
  <D:response>
    <D:href>/dav/</D:href>
    <D:propstat><D:prop><D:resourcetype><D:collection/></D:resourcetype></D:prop></D:propstat>
  </D:response>
  <D:response>
    <D:href>/dav/01%%20-%%20Alpha.mp3</D:href>
    <D:propstat><D:prop>
      <D:getcontentlength>1024</D:getcontentlength>
      <D:getlastmodified>%s</D:getlastmodified>
    </D:prop></D:propstat>
  </D:response>
  <D:response>
    <D:href>/dav/02%%20-%%20Beta.mp3</D:href>
    <D:propstat><D:prop>
      <D:getcontentlength>2048</D:getcontentlength>
      <D:getlastmodified>%s</D:getlastmodified>
    </D:prop></D:propstat>
  </D:response>
</D:multistatus>`, modHTTP, modHTTP)
		case http.MethodGet:
			rangeFetches.Add(1)
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("not-id3-bytes"))
		case http.MethodDelete:
			if strings.HasSuffix(r.URL.Path, "Alpha.mp3") {
				deleteCalled.Add(1)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	client := NewClient()
	src := model.Source{
		ID:       "src-dav",
		Type:     model.SourceWebDAV,
		URL:      srv.URL + "/dav/",
		Username: "davuser",
		Password: "davpass",
	}

	// First scan: fetches metadata for both files via worker pool.
	var lastDone, lastTotal int
	tracks1, err := client.ScanIncremental(context.Background(), src, nil, func(done, total int, phase string) {
		if phase == "scanning" {
			lastDone = done
			lastTotal = total
		}
	})
	if err != nil {
		t.Fatalf("first ScanIncremental: %v", err)
	}
	if len(tracks1) != 2 || lastDone != 2 || lastTotal != 2 {
		t.Fatalf("first scan len=%d progress=%d/%d", len(tracks1), lastDone, lastTotal)
	}
	if rangeFetches.Load() != 2 {
		t.Fatalf("expected 2 FetchHeadMeta calls on first scan, got %d", rangeFetches.Load())
	}

	// Second incremental scan with unchanged entries -> 0 FetchHeadMeta calls, AddedAt preserved!
	oldAdded := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	existing := make(map[string]model.Track)
	for _, tr := range tracks1 {
		tr.AddedAt = oldAdded
		existing[tr.Location] = tr
	}
	rangeFetches.Store(0)
	tracks2, err := client.ScanIncremental(context.Background(), src, existing, nil)
	if err != nil {
		t.Fatalf("second ScanIncremental: %v", err)
	}
	if len(tracks2) != 2 {
		t.Fatalf("second scan len=%d, want 2", len(tracks2))
	}
	if rangeFetches.Load() != 0 {
		t.Fatalf("expected 0 FetchHeadMeta calls for unchanged entries, got %d", rangeFetches.Load())
	}
	for _, tr := range tracks2 {
		if !tr.AddedAt.Equal(oldAdded) {
			t.Errorf("AddedAt not preserved: got %v want %v", tr.AddedAt, oldAdded)
		}
	}

	// DeleteFile test
	if err := client.DeleteFile(context.Background(), srv.URL+"/dav/01%20-%20Alpha.mp3", src); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	if deleteCalled.Load() != 1 {
		t.Fatalf("expected 1 DELETE call, got %d", deleteCalled.Load())
	}
	if err := client.DeleteFile(context.Background(), srv.URL+"/dav/missing.mp3", src); err == nil {
		t.Fatal("expected error deleting missing WebDAV file")
	}
}
