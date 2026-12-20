package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"openmusic/server/internal/metadata"
	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
)

func (s *Server) getEnricher() *metadata.Enricher {
	if s.Enricher == nil {
		s.Enricher = metadata.NewEnricher()
	}
	return s.Enricher
}

func (s *Server) handleTrackEnrich(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensureAdmin(w, r) {
		return
	}
	tr, err := s.Store.GetTrack(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "track not found"})
		return
	}
	var body struct {
		Title     string `json:"title"`
		Artist    string `json:"artist"`
		Apply     bool   `json:"apply"`
		Overwrite bool   `json:"overwrite"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	title := strings.TrimSpace(body.Title)
	if title == "" {
		title = tr.Title
	}
	artist := strings.TrimSpace(body.Artist)
	if artist == "" {
		artist = tr.Artist
	}

	candidates, err := s.getEnricher().Lookup(r.Context(), title, artist)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "在线元数据查询失败: " + err.Error()})
		return
	}
	if candidates == nil {
		candidates = []metadata.Match{}
	}

	resp := map[string]any{
		"candidates": candidates,
		"applied":    false,
	}
	if len(candidates) > 0 {
		resp["best"] = candidates[0]
	}

	if body.Apply && len(candidates) > 0 && candidates[0].Confidence >= 0.72 {
		best := candidates[0]
		ov, hasChanges := buildEnrichOverride(tr, best, body.Overwrite)
		if hasChanges {
			updated, err := s.Store.SaveTrackOverride(ov)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					writeJSON(w, http.StatusNotFound, map[string]string{"error": "track not found"})
					return
				}
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			resp["applied"] = true
			resp["track"] = updated
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func buildEnrichOverride(tr model.Track, m metadata.Match, overwrite bool) (model.TrackOverride, bool) {
	ov := model.TrackOverride{TrackID: tr.ID}
	changed := false
	if m.Album != "" && (overwrite || strings.TrimSpace(tr.Album) == "") {
		v := m.Album
		ov.Album = &v
		changed = true
	}
	if m.AlbumArtist != "" && (overwrite || strings.TrimSpace(tr.AlbumArtist) == "") {
		v := m.AlbumArtist
		ov.AlbumArtist = &v
		changed = true
	}
	if m.Genre != "" && (overwrite || strings.TrimSpace(tr.Genre) == "") {
		v := m.Genre
		ov.Genre = &v
		changed = true
	}
	if m.Year > 0 && (overwrite || tr.Year == 0) {
		v := m.Year
		ov.Year = &v
		changed = true
	}
	if m.TrackNumber > 0 && (overwrite || tr.TrackNumber == 0) {
		v := m.TrackNumber
		ov.TrackNumber = &v
		changed = true
	}
	if m.DiscNumber > 0 && (overwrite || tr.DiscNumber == 0) {
		v := m.DiscNumber
		ov.DiscNumber = &v
		changed = true
	}
	return ov, changed
}

func (s *Server) handleEnrichMissing(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Limit  int  `json:"limit"`
		DryRun bool `json:"dryRun"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	limit := body.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}

	all := s.Store.ListTracks(model.TrackQuery{})
	var missing []model.Track
	for _, tr := range all {
		if strings.TrimSpace(tr.Album) == "" {
			missing = append(missing, tr)
		}
	}
	totalMissing := len(missing)
	if len(missing) > limit {
		missing = missing[:limit]
	}

	type enrichItem struct {
		TrackID    string  `json:"trackId"`
		Title      string  `json:"title"`
		Artist     string  `json:"artist"`
		Album      string  `json:"album,omitempty"`
		Year       int     `json:"year,omitempty"`
		Confidence float64 `json:"confidence,omitempty"`
		Updated    bool    `json:"updated"`
	}

	enricher := s.getEnricher()
	checked := 0
	matched := 0
	updated := 0
	skipped := 0
	items := make([]enrichItem, 0, len(missing))

	for i, tr := range missing {
		if r.Context().Err() != nil {
			break
		}
		if i > 0 {
			select {
			case <-r.Context().Done():
				break
			case <-time.After(150 * time.Millisecond):
			}
		}
		checked++
		cands, err := enricher.Lookup(r.Context(), tr.Title, tr.Artist)
		if err != nil || len(cands) == 0 || cands[0].Confidence < 0.72 || cands[0].Album == "" {
			skipped++
			continue
		}
		best := cands[0]
		matched++
		item := enrichItem{
			TrackID:    tr.ID,
			Title:      tr.Title,
			Artist:     tr.Artist,
			Album:      best.Album,
			Year:       best.Year,
			Confidence: best.Confidence,
		}
		if !body.DryRun {
			ov, hasChanges := buildEnrichOverride(tr, best, false)
			if hasChanges {
				if _, err := s.Store.SaveTrackOverride(ov); err == nil {
					updated++
					item.Updated = true
				}
			}
		}
		items = append(items, item)
	}

	remaining := totalMissing - checked
	if remaining < 0 {
		remaining = 0
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"totalMissing": totalMissing,
		"checked":      checked,
		"matched":      matched,
		"updated":      updated,
		"skipped":      skipped,
		"remaining":    remaining,
		"items":        items,
	})
}
