package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"openmusic/server/internal/fingerprint"
	"openmusic/server/internal/model"
	"openmusic/server/internal/store"
)

func fingerprintMetaKey(trackID string) string {
	return "fp:" + trackID
}

func (s *Server) storeFingerprint(trackID string, fp []uint32) {
	if trackID == "" || len(fp) == 0 {
		return
	}
	parts := make([]string, len(fp))
	for i, n := range fp {
		parts[i] = strconv.FormatUint(uint64(n), 10)
	}
	_ = s.Store.SetMeta(fingerprintMetaKey(trackID), strings.Join(parts, ","))
}

func (s *Server) fingerprintOf(ctx context.Context, tr model.Track) ([]uint32, error) {
	if raw, ok := s.Store.GetMeta(fingerprintMetaKey(tr.ID)); ok {
		if fp := fingerprint.ParseRaw(raw); len(fp) > 0 {
			return fp, nil
		}
	}
	path, cleanup, err := s.materializeTrackSample(ctx, tr, 24<<20)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	fp, err := fingerprint.RawFromFile(ctx, path)
	if err != nil {
		return nil, err
	}
	s.storeFingerprint(tr.ID, fp)
	return fp, nil
}

func (s *Server) acoustidClient() string {
	if v := strings.TrimSpace(os.Getenv("ACOUSTID_CLIENT")); v != "" {
		return v
	}
	v, ok := s.Store.GetMeta("acoustid_client")
	if !ok {
		return ""
	}
	return strings.TrimSpace(v)
}

func (s *Server) materializeTrackSample(ctx context.Context, tr model.Track, maxBytes int64) (string, func(), error) {
	cleanup := func() {}
	if tr.SourceType == model.SourceLocal && tr.Location != "" {
		if _, err := os.Stat(tr.Location); err != nil {
			return "", cleanup, fmt.Errorf("本地文件无法读取：%w", err)
		}
		return tr.Location, cleanup, nil
	}
	if tr.SourceType != model.SourceWebDAV || s.WebDAV == nil {
		return "", cleanup, fmt.Errorf("这首歌没有可读取的音频文件（来源 %s）", tr.SourceType)
	}
	src, err := s.Store.GetSource(tr.SourceID)
	if err != nil {
		return "", cleanup, fmt.Errorf("曲库来源不存在：%w", err)
	}
	body, err := s.WebDAV.OpenStream(ctx, tr.Location, src)
	if err != nil {
		return "", cleanup, fmt.Errorf("读取 WebDAV 音频失败：%w", err)
	}
	defer body.Close()
	f, err := os.CreateTemp("", "auralis-audio-*")
	if err != nil {
		return "", cleanup, err
	}
	path := f.Name()
	cleanup = func() { _ = os.Remove(path) }
	n, copyErr := io.Copy(f, io.LimitReader(body, maxBytes))
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil || n == 0 {
		cleanup()
		return "", func() {}, ioCopyFailure("读取音频失败", copyErr, closeErr, n, maxBytes)
	}
	return path, cleanup, nil
}

func (s *Server) handleIdentifyTrack(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tr, err := s.Store.GetTrack(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "找不到这首歌"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	path, cleanup, err := s.materializeTrackSample(ctx, tr, 24<<20)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	defer cleanup()
	fp, err := fingerprint.RawFromFile(ctx, path)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	s.storeFingerprint(tr.ID, fp)
	type hit struct {
		TrackID string  `json:"trackId"`
		Title   string  `json:"title"`
		Artist  string  `json:"artist"`
		Score   float64 `json:"score"`
	}
	var hits []hit
	var localMisses []string
	for _, other := range s.Store.ListTracks(model.TrackQuery{}) {
		if other.ID == tr.ID || other.Unavailable {
			continue
		}
		if raw, ok := s.Store.GetMeta(fingerprintMetaKey(other.ID)); ok {
			if otherFP := fingerprint.ParseRaw(raw); len(otherFP) > 0 {
				score := fingerprint.Similarity(fp, otherFP)
				if score >= fingerprint.SameRecording {
					hits = append(hits, hit{TrackID: other.ID, Title: other.Title, Artist: other.Artist, Score: score})
				}
				continue
			}
		}
		ck := other.CanonicalKey
		if ck == "" || ck != tr.CanonicalKey {
			continue
		}
		otherFP, fErr := s.fingerprintOf(ctx, other)
		if fErr != nil {
			if len(localMisses) < 3 {
				localMisses = append(localMisses, other.Title+"："+fErr.Error())
			}
			continue
		}
		score := fingerprint.Similarity(fp, otherFP)
		if score >= fingerprint.SameRecording {
			hits = append(hits, hit{TrackID: other.ID, Title: other.Title, Artist: other.Artist, Score: score})
		}
	}
	msg := "已算出音频指纹"
	if len(hits) > 0 {
		msg = fmt.Sprintf("库里有 %d 首同一条录音", len(hits))
	}
	if len(localMisses) > 0 {
		msg += "。同名曲目没能核对：" + strings.Join(localMisses, "；")
	}
	acoustidNote := ""
	suggestion := acoustidHit{}
	if s.acoustidClient() == "" {
		acoustidNote = "未配置 AcoustID client，不能从网上查出歌名。可在设置里保存，或设置环境变量 ACOUSTID_CLIENT"
	} else {
		found, aErr := lookupAcoustID(ctx, s.overseasHTTPClient(15*time.Second), s.acoustidClient(), path)
		suggestion = found
		if aErr != nil {
			acoustidNote = "AcoustID 查询失败：" + aErr.Error()
		} else if found.Title != "" {
			acoustidNote = "识别为 " + strings.TrimSpace(found.Artist+" - "+found.Title)
			changed := applyAcoustIDSuggestion(&tr, found)
			if len(changed) == 0 {
				acoustidNote += "。现有歌名和艺人看起来是对的，没有改写"
			} else if err := s.Store.UpsertTrack(tr); err != nil {
				acoustidNote += "；写回曲库失败：" + err.Error()
			} else {
				acoustidNote += "；已补上 " + strings.Join(changed, "、")
			}
		} else {
			acoustidNote = "AcoustID 没有匹配到这首歌，标签保持原样"
		}
	}
	if acoustidNote != "" {
		msg += "。" + acoustidNote
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"message":    msg,
		"matches":    hits,
		"suggestion": suggestion,
		"track":      tr,
	})
}

func applyAcoustIDSuggestion(tr *model.Track, found acoustidHit) []string {
	var changed []string
	weakTitle := strings.TrimSpace(tr.Title) == "" || looksLikeFilename(tr.Title)
	if weakTitle && found.Title != "" {
		tr.Title = found.Title
		changed = append(changed, "歌名")
		if found.Artist != "" {
			tr.Artist = found.Artist
			changed = append(changed, "艺人")
		}
	}
	if strings.TrimSpace(tr.Album) == "" && found.Album != "" {
		tr.Album = found.Album
		changed = append(changed, "专辑")
	}
	if tr.Year == 0 && found.Year > 0 {
		tr.Year = found.Year
		changed = append(changed, "年份")
	}
	if len(changed) > 0 {
		tr.CanonicalKey = store.CanonicalTrackKey(tr.Artist, tr.Title)
	}
	return changed
}

func looksLikeFilename(title string) bool {
	t := strings.ToLower(strings.TrimSpace(title))
	if t == "" || t == "unknown" || strings.HasPrefix(t, "track-") {
		return true
	}
	return strings.Contains(t, ".mp3") || strings.Contains(t, ".flac") || strings.Contains(t, ".m4a") || strings.Contains(t, ".webm")
}

type acoustidHit struct {
	Title  string `json:"title,omitempty"`
	Artist string `json:"artist,omitempty"`
	Album  string `json:"album,omitempty"`
	Year   int    `json:"year,omitempty"`
}

var (
	acoustidLookupURL     = "https://api.acoustid.org/v2/lookup"
	fpcalcRawFunc         = fingerprint.RawFromFile
	fpcalcCompressedFunc  = runFpcalcCompressed
	identifyTranscodeFunc = transcodeIdentifySampleToWAV
	measureReplayGainFunc = measureReplayGain
)

func runFpcalcCompressed(ctx context.Context, path string) (string, int, error) {
	fpcalc, err := exec.LookPath("fpcalc")
	if err != nil {
		return "", 0, fmt.Errorf("未安装 fpcalc")
	}
	cmd := exec.CommandContext(ctx, fpcalc, "-length", "90", path)
	out, err := cmd.Output()
	if err != nil {
		return "", 0, fmt.Errorf("fpcalc 失败：%w", err)
	}
	var compressed string
	var duration int
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "FINGERPRINT=") {
			compressed = strings.TrimPrefix(line, "FINGERPRINT=")
		}
		if strings.HasPrefix(line, "DURATION=") {
			duration, _ = strconv.Atoi(strings.TrimPrefix(line, "DURATION="))
		}
	}
	if compressed == "" {
		return "", 0, fmt.Errorf("fpcalc 没有返回压缩指纹")
	}
	return compressed, duration, nil
}

func lookupAcoustID(ctx context.Context, client *http.Client, clientKey, path string) (acoustidHit, error) {
	compressed, duration, err := fpcalcCompressedFunc(ctx, path)
	if err != nil {
		return acoustidHit{}, err
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	form := url.Values{}
	form.Set("client", clientKey)
	form.Set("duration", strconv.Itoa(duration))
	form.Set("fingerprint", compressed)
	form.Set("meta", "recordings releasegroups releases")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, acoustidLookupURL, strings.NewReader(form.Encode()))
	if err != nil {
		return acoustidHit{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return acoustidHit{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return acoustidHit{}, fmt.Errorf("HTTP %d：%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var parsed struct {
		Status string `json:"status"`
		Error  struct {
			Message string `json:"message"`
		} `json:"error"`
		Results []struct {
			Recordings []struct {
				Title   string `json:"title"`
				Artists []struct {
					Name string `json:"name"`
				} `json:"artists"`
				ReleaseGroups []struct {
					Title string `json:"title"`
				} `json:"releasegroups"`
				Releases []struct {
					Title string `json:"title"`
					Date  struct {
						Year int `json:"year"`
					} `json:"date"`
				} `json:"releases"`
			} `json:"recordings"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return acoustidHit{}, fmt.Errorf("解析 AcoustID 响应失败：%w", err)
	}
	if parsed.Status != "ok" {
		if parsed.Error.Message != "" {
			return acoustidHit{}, fmt.Errorf("%s", parsed.Error.Message)
		}
		return acoustidHit{}, fmt.Errorf("状态 %s", parsed.Status)
	}
	for _, res := range parsed.Results {
		for _, rec := range res.Recordings {
			if rec.Title == "" {
				continue
			}
			hit := acoustidHit{Title: rec.Title}
			if len(rec.Artists) > 0 {
				hit.Artist = rec.Artists[0].Name
			}
			if len(rec.ReleaseGroups) > 0 {
				hit.Album = rec.ReleaseGroups[0].Title
			}
			for _, rel := range rec.Releases {
				if hit.Album == "" {
					hit.Album = rel.Title
				}
				if rel.Date.Year > 0 {
					hit.Year = rel.Date.Year
					break
				}
			}
			return hit, nil
		}
	}
	return acoustidHit{}, nil
}

func (s *Server) handleReplayGain(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tr, err := s.Store.GetTrack(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "找不到这首歌"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	path, cleanup, err := s.materializeTrackSample(ctx, tr, 80<<20)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	defer cleanup()
	gain, err := measureReplayGainFunc(ctx, s.Cfg.FFmpegPath, path)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	tr.ReplayGainTrack = gain
	if err := s.Store.UpsertTrack(tr); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "响度已算出，写回曲库失败：" + err.Error()})
		return
	}
	s.invalidateMaintenanceSummaryCache()
	writeJSON(w, http.StatusOK, map[string]any{
		"trackId":         id,
		"replayGainTrack": gain,
		"message":         fmt.Sprintf("已写入响度 %.1f dB，播放时拉齐，不改音轨", gain),
	})
}

func measureReplayGain(ctx context.Context, ffmpegPath, path string) (float64, error) {
	if strings.TrimSpace(ffmpegPath) == "" {
		ffmpegPath = "ffmpeg"
	}
	cmd := exec.CommandContext(ctx, ffmpegPath, "-hide_banner", "-i", path, "-af", "loudnorm=print_format=json", "-f", "null", "-")
	out, err := cmd.CombinedOutput()
	text := string(out)
	if err != nil && !strings.Contains(text, "input_i") {
		detail := strings.TrimSpace(text)
		if len(detail) > 300 {
			detail = detail[len(detail)-300:]
		}
		if detail == "" {
			detail = err.Error()
		}
		return 0, fmt.Errorf("ffmpeg 测量响度失败：%s", detail)
	}
	idx := strings.LastIndex(text, "{")
	if idx < 0 {
		return 0, fmt.Errorf("ffmpeg 没有返回响度数据")
	}
	var parsed struct {
		InputI string `json:"input_i"`
	}
	if err := json.Unmarshal([]byte(text[idx:]), &parsed); err != nil {
		return 0, fmt.Errorf("解析响度失败：%w", err)
	}
	lufs, err := strconv.ParseFloat(strings.TrimSpace(parsed.InputI), 64)
	if err != nil {
		return 0, fmt.Errorf("响度数值无效：%s", parsed.InputI)
	}
	return -18 - lufs, nil
}

func (s *Server) handleAcoustidSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		stored, _ := s.Store.GetMeta("acoustid_client")
		writeJSON(w, http.StatusOK, map[string]any{
			"client":  stored,
			"fromEnv": strings.TrimSpace(os.Getenv("ACOUSTID_CLIENT")) != "",
		})
	case http.MethodPut:
		var body struct {
			Client string `json:"client"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求不是合法的 JSON"})
			return
		}
		if err := s.Store.SetMeta("acoustid_client", strings.TrimSpace(body.Client)); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "保存 AcoustID client 失败：" + err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func needsIdentifyWAVTranscode(filename, contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if idx := strings.IndexByte(ct, ';'); idx >= 0 {
		ct = strings.TrimSpace(ct[:idx])
	}
	switch ct {
	case "audio/webm", "video/webm", "audio/mp4", "video/mp4", "audio/x-m4a", "audio/ogg", "audio/opus":
		return true
	}
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(filename))) {
	case ".webm", ".mp4", ".m4a", ".ogg", ".opus":
		return true
	}
	return false
}

func safeIdentifyTempExt(filename string) string {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filename)))
	switch ext {
	case ".webm", ".mp4", ".m4a", ".ogg", ".opus", ".mp3", ".wav", ".flac", ".aac":
		return ext
	default:
		return ""
	}
}

func transcodeIdentifySampleToWAV(ctx context.Context, ffmpegPath, srcPath string) (string, error) {
	if strings.TrimSpace(ffmpegPath) == "" {
		ffmpegPath = "ffmpeg"
	}
	outFile, err := os.CreateTemp("", "auralis-identify-*.wav")
	if err != nil {
		return "", fmt.Errorf("创建临时 WAV 文件失败：%w", err)
	}
	wavPath := outFile.Name()
	_ = outFile.Close()

	ffCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, stderr, err := runCmdWithPgid(ffCtx, ffmpegPath,
		"-y", "-hide_banner", "-loglevel", "error",
		"-i", srcPath,
		"-t", "30",
		"-vn",
		"-ac", "1",
		"-ar", "22050",
		"-f", "wav",
		wavPath,
	)
	if err != nil {
		_ = os.Remove(wavPath)
		detail := strings.TrimSpace(string(stderr))
		if len(detail) > 240 {
			detail = detail[len(detail)-240:]
		}
		if detail != "" {
			return "", fmt.Errorf("ffmpeg 转码失败：%s", detail)
		}
		return "", fmt.Errorf("ffmpeg 转码失败：%w", err)
	}
	info, statErr := os.Stat(wavPath)
	if statErr != nil || info.Size() <= 44 {
		_ = os.Remove(wavPath)
		return "", fmt.Errorf("ffmpeg 转码输出为空")
	}
	return wavPath, nil
}

func (s *Server) handleIdentifyUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseMultipartForm(26 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "上传的音频无法读取：" + err.Error()})
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请选择一段音频文件"})
		return
	}
	defer file.Close()
	filename := ""
	uploadCT := ""
	if hdr != nil {
		filename = hdr.Filename
		uploadCT = hdr.Header.Get("Content-Type")
	}
	tmpPattern := "auralis-identify-*" + safeIdentifyTempExt(filename)
	tmp, err := os.CreateTemp("", tmpPattern)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "创建临时文件失败：" + err.Error()})
		return
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	n, copyErr := io.Copy(tmp, io.LimitReader(file, 25<<20))
	closeErr := tmp.Close()
	if copyErr != nil || closeErr != nil || n == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": ioCopyFailure("保存上传音频失败", copyErr, closeErr, n, 25<<20).Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()

	samplePath := tmpPath
	var fp []uint32
	if needsIdentifyWAVTranscode(filename, uploadCT) {
		if wavPath, tErr := identifyTranscodeFunc(ctx, s.ffmpegBinaryPath(), tmpPath); tErr == nil {
			defer os.Remove(wavPath)
			samplePath = wavPath
			fp, err = fpcalcRawFunc(ctx, samplePath)
		} else {
			fp, err = fpcalcRawFunc(ctx, tmpPath)
			if err != nil {
				err = fmt.Errorf("音频转码失败（%v），且直接计算指纹失败：%w", tErr, err)
			}
		}
	} else {
		fp, err = fpcalcRawFunc(ctx, tmpPath)
		if err != nil {
			if wavPath, tErr := identifyTranscodeFunc(ctx, s.ffmpegBinaryPath(), tmpPath); tErr == nil {
				defer os.Remove(wavPath)
				samplePath = wavPath
				fp, err = fpcalcRawFunc(ctx, samplePath)
			} else {
				err = fmt.Errorf("%w（ffmpeg 转码兜底失败：%v）", err, tErr)
			}
		}
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	type hit struct {
		TrackID string  `json:"trackId"`
		Title   string  `json:"title"`
		Artist  string  `json:"artist"`
		Score   float64 `json:"score"`
	}
	var hits []hit
	for _, tr := range s.Store.ListTracks(model.TrackQuery{}) {
		if tr.Unavailable {
			continue
		}
		raw, ok := s.Store.GetMeta(fingerprintMetaKey(tr.ID))
		if !ok {
			continue
		}
		other := fingerprint.ParseRaw(raw)
		if len(other) == 0 {
			continue
		}
		score := fingerprint.Similarity(fp, other)
		if score >= fingerprint.SameRecording {
			hits = append(hits, hit{TrackID: tr.ID, Title: tr.Title, Artist: tr.Artist, Score: score})
		}
	}
	if len(hits) > 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"message": fmt.Sprintf("曲库里有 %d 首同一条录音", len(hits)),
			"matches": hits,
		})
		return
	}
	if s.acoustidClient() == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "曲库里还没有这首录音的指纹。未配置 AcoustID client，不能从网上查出歌名。可在设置里保存，或设置环境变量 ACOUSTID_CLIENT",
		})
		return
	}
	found, aErr := lookupAcoustID(ctx, s.overseasHTTPClient(15*time.Second), s.acoustidClient(), samplePath)
	if aErr != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "AcoustID 查询失败：" + aErr.Error()})
		return
	}
	if found.Title == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"message": "AcoustID 没有匹配到这段录音，曲库标签没有改动",
		})
		return
	}
	q := strings.TrimSpace(found.Artist + " " + found.Title)
	var library []model.Track
	if q != "" {
		library = s.Store.ListTracks(model.TrackQuery{Query: q, Limit: 8})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"message":    "识别为 " + strings.TrimSpace(found.Artist+" - "+found.Title) + "。曲库里没有同一条录音的指纹",
		"suggestion": found,
		"library":    library,
	})
}
