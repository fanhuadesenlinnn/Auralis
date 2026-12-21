package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
)

// detectAudioExtFromMagic sniffs the first 16 bytes of a downloaded audio file
// to detect its true container format (prevents 30s/60s MP3 trial streams from
// masquerading as .flac files and bypassing duration/lossless checks).
func detectAudioExtFromMagic(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var buf [16]byte
	n, err := f.Read(buf[:])
	if err != nil || n < 4 {
		return ""
	}
	b := buf[:n]
	if bytes.HasPrefix(b, []byte("fLaC")) {
		return ".flac"
	}
	if bytes.HasPrefix(b, []byte("ID3")) {
		return ".mp3"
	}
	if bytes.HasPrefix(b, []byte("OggS")) {
		return ".ogg"
	}
	if n >= 12 && bytes.HasPrefix(b, []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WAVE")) {
		return ".wav"
	}
	if n >= 8 && bytes.Equal(b[4:8], []byte("ftyp")) {
		return ".m4a"
	}
	if bytes.HasPrefix(b, []byte("MAC ")) {
		return ".ape"
	}
	// Raw MPEG ADTS / MP3 frame sync (0xFF 0xE0..0xFF with non-zero layer bits)
	if b[0] == 0xFF && (b[1]&0xE0) == 0xE0 && (b[1]&0x06) != 0 {
		return ".mp3"
	}
	return ""
}

type libraryAuditIssue struct {
	Track  model.Track `json:"track"`
	Kind   string      `json:"kind"` // suspected_trial | fake_lossless | broken
	Reason string      `json:"reason"`
}

func classifyTrackIssue(tr model.Track) (string, string) {
	if tr.Unavailable {
		return "", ""
	}
	if tr.Size > 0 && tr.Size < 50*1024 {
		return "broken", fmt.Sprintf("文件体积过小（%d KB），疑似损坏或空文件", tr.Size/1024)
	}
	if tr.Duration > 0 && tr.Duration <= 65 && tr.Size > 0 && tr.Size < 2500*1024 {
		return "suspected_trial", fmt.Sprintf("时长仅 %d 秒（%d KB），疑似试听片段", tr.Duration, tr.Size/1024)
	}
	if tr.Duration == 0 && tr.Size > 0 && tr.Size < 1200*1024 {
		return "suspected_trial", fmt.Sprintf("无法解析时长且仅 %d KB，疑似 30s/60s 试听或伪装后缀", tr.Size/1024)
	}
	if store.IsLosslessTrack(tr) {
		if tr.Duration == 0 && tr.BitRate == 0 {
			return "fake_lossless", fmt.Sprintf("标称 %s 但无法解析时长/码率（%d KB），疑似后缀不符或假无损", strings.ToUpper(tr.Suffix), tr.Size/1024)
		}
		if tr.BitRate > 0 && tr.BitRate < 350 {
			return "fake_lossless", fmt.Sprintf("标称 %s 但实际码率仅 %d kbps，疑似假无损", strings.ToUpper(tr.Suffix), tr.BitRate)
		}
		if tr.Duration >= 30 && tr.Size > 0 && tr.Size/int64(tr.Duration) < 42*1024 {
			return "fake_lossless", fmt.Sprintf("标称 %s 但码流仅 %d KB/s，疑似低码率封装", strings.ToUpper(tr.Suffix), (tr.Size/int64(tr.Duration))/1024)
		}
	}
	if tr.Duration == 0 {
		return "broken", fmt.Sprintf("无法解析音频时长（%d KB），建议重新替换", tr.Size/1024)
	}
	return "", ""
}

func (s *Server) handleLibraryAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensureAdmin(w, r) {
		return
	}
	tracks := s.Store.ListTracks(model.TrackQuery{})
	issues := make([]libraryAuditIssue, 0)
	counts := map[string]int{
		"suspected_trial": 0,
		"fake_lossless":   0,
		"broken":          0,
	}
	for _, tr := range tracks {
		if kind, reason := classifyTrackIssue(tr); kind != "" {
			issues = append(issues, libraryAuditIssue{
				Track:  tr,
				Kind:   kind,
				Reason: reason,
			})
			counts[kind]++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"issues": issues,
		"total":  len(issues),
		"counts": counts,
	})
}

func (s *Server) handleLibraryAuditRepair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.ensureAdmin(w, r) {
		return
	}
	if s.LX == nil || !s.LX.Snapshot().Enabled {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未启用可用的 LX 音源，请先在设置中导入并启用 LX 音源脚本"})
		return
	}
	var body struct {
		TrackIDs []string `json:"trackIds"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	idFilter := make(map[string]bool, len(body.TrackIDs))
	for _, id := range body.TrackIDs {
		if s := strings.TrimSpace(id); s != "" {
			idFilter[s] = true
		}
	}

	activeKeys := make(map[string]bool)
	for _, j := range s.Store.ListPendingDownloadJobs() {
		if ck := store.CanonicalTrackKey(j.Artist, j.Title); ck != "" {
			activeKeys[ck] = true
		}
	}

	tracks := s.Store.ListTracks(model.TrackQuery{})
	queued, skipped := 0, 0
	now := time.Now()
	for _, tr := range tracks {
		if len(idFilter) > 0 {
			if !idFilter[tr.ID] {
				continue
			}
		} else {
			if kind, _ := classifyTrackIssue(tr); kind == "" {
				continue
			}
		}
		ck := tr.CanonicalKey
		if ck == "" {
			ck = store.CanonicalTrackKey(tr.Artist, tr.Title)
		}
		if ck != "" && activeKeys[ck] {
			skipped++
			continue
		}
		// Do not pass the broken/trial track's short duration as expected duration;
		// let auto-resolve pick the genuine full-length track!
		wantDur := tr.Duration
		if wantDur <= 65 {
			wantDur = 0
		}
		job := model.DownloadJob{
			ID:             newDownloadJobID(),
			Title:          strings.TrimSpace(tr.Title),
			Artist:         strings.TrimSpace(tr.Artist),
			Album:          strings.TrimSpace(tr.Album),
			Quality:        "flac",
			SourceID:       tr.SourceID,
			SaveLyrics:     true,
			Duration:       wantDur,
			Status:         "queued",
			Progress:       0,
			ReplaceTrackID: tr.ID,
			LosslessOnly:   false,
			KeepCover:      tr.HasCover,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		saved, err := s.Store.SaveDownloadJob(job)
		if err != nil {
			continue
		}
		if s.dlMgr != nil {
			s.dlMgr.Enqueue(saved.ID)
		}
		if ck != "" {
			activeKeys[ck] = true
		}
		queued++
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"queued":  queued,
		"skipped": skipped,
	})
}
