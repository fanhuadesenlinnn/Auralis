package metadata

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEnricherLookup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(itunesResponse{
			ResultCount: 2,
			Results: []itunesResult{
				{
					TrackName:        "晴天",
					ArtistName:       "周杰伦",
					CollectionName:   "叶惠美",
					PrimaryGenreName: "Mandopop",
					ReleaseDate:      "2003-07-31T07:00:00Z",
					TrackNumber:      3,
					DiscNumber:       1,
					ArtworkURL100:    "https://example.com/100x100bb.jpg",
				},
				{
					TrackName:        "晴天 (Live)",
					ArtistName:       "翻唱歌手",
					CollectionName:   "翻唱合集 - Single",
					PrimaryGenreName: "Pop",
					ReleaseDate:      "2022-01-01T00:00:00Z",
				},
			},
		})
	}))
	defer srv.Close()

	e := &Enricher{
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
		Countries:  []string{"cn"},
	}

	matches, err := e.Lookup(context.Background(), "晴天", "周杰伦")
	if err != nil {
		t.Fatalf("Lookup error: %v", err)
	}
	if len(matches) == 0 {
		t.Fatalf("expected at least 1 match")
	}
	best := matches[0]
	if best.Album != "叶惠美" || best.Year != 2003 || best.Confidence < 0.9 {
		t.Fatalf("unexpected best match: %+v", best)
	}
	if best.CoverURL != "https://example.com/600x600bb.jpg" {
		t.Fatalf("expected 600x600 cover URL, got %q", best.CoverURL)
	}
}
