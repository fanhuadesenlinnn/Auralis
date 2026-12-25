package audioquality

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/cmplx"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"openmusic/server/internal/fingerprint"
)

// ErrToolMissing indicates an external analysis binary (ffmpeg or fpcalc) is not installed on the host.
var ErrToolMissing = errors.New("required audio analysis tool not found")

// QualityReport contains spectral, dynamic, clipping, and phase quality metrics for an audio file.
type QualityReport struct {
	SampleRate          int     `json:"sampleRate"`
	Channels            int     `json:"channels"`
	DurationSec         float64 `json:"durationSec"`
	CutoffHz            int     `json:"cutoffHz"`
	RefBandDB           float64 `json:"refBandDb"`
	Band14_16DB         float64 `json:"band14_16Db"`
	Band16_18DB         float64 `json:"band16_18Db"`
	Band18_20DB         float64 `json:"band18_20Db"`
	PeakDBFS            float64 `json:"peakDbfs"`
	ClippingRatio       float64 `json:"clippingRatio"`
	LRCorrelation       float64 `json:"lrCorrelation"`
	IntegratedLUFS      float64 `json:"integratedLufs"`
	LRA                 float64 `json:"lra"`
	TruePeakDBFS        float64 `json:"truePeakDbfs"`
	SuspectFakeLossless bool    `json:"suspectFakeLossless"`
	SevereClipping      bool    `json:"severeClipping"`
	PhaseInverted       bool    `json:"phaseInverted"`
	Verdict             string  `json:"verdict"` // "good" | "warn" | "reject"
	Summary             string  `json:"summary"` // concise Chinese summary
}

// UpgradeGateOptions configures which automated quality/fingerprint gates run before replacing a track.
type UpgradeGateOptions struct {
	CandidatePath    string
	CandidateExt     string
	OldFilePath      string // optional; when non-empty and CheckFingerprint is true, compare Chromaprint
	CheckSpectral    bool
	CheckDefects     bool
	CheckFingerprint bool
	MinSimilarity    float64 // default 0.82 when <= 0
}

// UpgradeGateResult reports whether a candidate lossless file passed automated upgrade gates.
type UpgradeGateResult struct {
	Passed         bool           `json:"passed"`
	RejectCode     string         `json:"rejectCode,omitempty"` // "fake_lossless" | "fingerprint_mismatch" | "severe_clipping" | "phase_inverted"
	RejectReason   string         `json:"rejectReason,omitempty"`
	FingerprintSim float64        `json:"fingerprintSim,omitempty"`
	FingerprintOK  bool           `json:"fingerprintOk"`
	Report         *QualityReport `json:"report,omitempty"`
}

const (
	defaultMinSimilarity = 0.82
	fftSize              = 2048
	fftHop               = 1024
	noiseFloorDB         = -120.0
	silentFrameRMSThresh = 0.0031622776601683794 // 10^(-50/20) = -50 dBFS
)

// Package-level hooks for unit testing.
var (
	analyzeFileFunc        = AnalyzeFile
	compareFingerprintFunc = CompareFingerprint
)

type probeInfo struct {
	SampleRate  int
	Channels    int
	DurationSec float64
}

type ffprobeOutput struct {
	Streams []struct {
		SampleRate string `json:"sample_rate"`
		Channels   int    `json:"channels"`
		Duration   string `json:"duration"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

var (
	reFFmpegDuration   = regexp.MustCompile(`Duration:\s*(\d+):(\d+):(\d+(?:\.\d+)?)`)
	reFFmpegSampleRate = regexp.MustCompile(`Audio:.*?(\d+)\s*Hz`)
	reFFmpegChannels   = regexp.MustCompile(`Audio:.*?\d+\s*Hz,\s*([^,\s]+)`)
	reEbuI             = regexp.MustCompile(`(?m)^\s*I:\s*([+-]?\d+(?:\.\d+)?)\s*LUFS`)
	reEbuLRA           = regexp.MustCompile(`(?m)^\s*LRA:\s*([+-]?\d+(?:\.\d+)?)\s*LU\b`)
	reEbuPeak          = regexp.MustCompile(`(?m)^\s*Peak:\s*([+-]?\d+(?:\.\d+)?)\s*dBFS`)
)

func resolveFFmpeg() (string, error) {
	candidates := []string{}
	if env := strings.TrimSpace(os.Getenv("FFMPEG_PATH")); env != "" {
		candidates = append(candidates, env)
	}
	candidates = append(candidates, "ffmpeg")
	for _, c := range candidates {
		if p, err := exec.LookPath(c); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("%w: ffmpeg 未安装", ErrToolMissing)
}

func resolveFFprobe(ffmpegBin string) (string, bool) {
	if env := strings.TrimSpace(os.Getenv("FFPROBE_PATH")); env != "" {
		if p, err := exec.LookPath(env); err == nil {
			return p, true
		}
	}
	if ffmpegBin != "" {
		sibling := filepath.Join(filepath.Dir(ffmpegBin), "ffprobe")
		if info, err := os.Stat(sibling); err == nil && !info.IsDir() {
			return sibling, true
		}
	}
	if p, err := exec.LookPath("ffprobe"); err == nil {
		return p, true
	}
	return "", false
}

func probeAudio(ctx context.Context, ffmpegBin, path string) probeInfo {
	var info probeInfo
	if ffprobeBin, ok := resolveFFprobe(ffmpegBin); ok {
		pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		cmd := exec.CommandContext(pctx, ffprobeBin,
			"-v", "error",
			"-select_streams", "a:0",
			"-show_entries", "stream=sample_rate,channels,duration:format=duration",
			"-of", "json",
			path,
		)
		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		err := cmd.Run()
		cancel()
		if err == nil {
			var parsed ffprobeOutput
			if json.Unmarshal(stdout.Bytes(), &parsed) == nil {
				if len(parsed.Streams) > 0 {
					st := parsed.Streams[0]
					if sr, err := strconv.Atoi(strings.TrimSpace(st.SampleRate)); err == nil && sr > 0 {
						info.SampleRate = sr
					}
					if st.Channels > 0 {
						info.Channels = st.Channels
					}
					if d, err := strconv.ParseFloat(strings.TrimSpace(st.Duration), 64); err == nil && d > 0 {
						info.DurationSec = d
					}
				}
				if info.DurationSec <= 0 {
					if d, err := strconv.ParseFloat(strings.TrimSpace(parsed.Format.Duration), 64); err == nil && d > 0 {
						info.DurationSec = d
					}
				}
			}
		}
	}
	if info.SampleRate > 0 && info.Channels > 0 && info.DurationSec > 0 {
		return info
	}

	// Fallback: parse `ffmpeg -hide_banner -i <path>` stderr metadata.
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	cmd := exec.CommandContext(pctx, ffmpegBin, "-hide_banner", "-i", path)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	_ = cmd.Run()
	cancel()
	text := stderr.String()
	if info.DurationSec <= 0 {
		if m := reFFmpegDuration.FindStringSubmatch(text); len(m) == 4 {
			hh, _ := strconv.ParseFloat(m[1], 64)
			mm, _ := strconv.ParseFloat(m[2], 64)
			ss, _ := strconv.ParseFloat(m[3], 64)
			info.DurationSec = hh*3600 + mm*60 + ss
		}
	}
	if info.SampleRate <= 0 {
		if m := reFFmpegSampleRate.FindStringSubmatch(text); len(m) == 2 {
			if sr, err := strconv.Atoi(m[1]); err == nil && sr > 0 {
				info.SampleRate = sr
			}
		}
	}
	if info.Channels <= 0 {
		if m := reFFmpegChannels.FindStringSubmatch(text); len(m) == 2 {
			ch := strings.ToLower(m[1])
			switch {
			case ch == "mono":
				info.Channels = 1
			case ch == "stereo":
				info.Channels = 2
			case strings.HasPrefix(ch, "5.1"):
				info.Channels = 6
			case strings.HasPrefix(ch, "7.1"):
				info.Channels = 8
			default:
				info.Channels = 2
			}
		}
	}
	return info
}

func decodeStereoFloat32(ctx context.Context, ffmpegBin, path string, startSec, durSec float64, sampleRate int) ([]float32, error) {
	dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	args := []string{"-hide_banner", "-nostats", "-loglevel", "error"}
	if startSec > 0 {
		args = append(args, "-ss", fmt.Sprintf("%.3f", startSec))
	}
	if durSec > 0 {
		args = append(args, "-t", fmt.Sprintf("%.3f", durSec))
	}
	args = append(args,
		"-i", path,
		"-vn", "-sn", "-dn",
		"-ac", "2",
		"-ar", strconv.Itoa(sampleRate),
		"-f", "f32le",
		"pipe:1",
	)
	cmd := exec.CommandContext(dctx, ffmpegBin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		return nil, fmt.Errorf("ffmpeg 解码失败: %s", detail)
	}
	raw := stdout.Bytes()
	// Stereo float32 = 8 bytes per frame.
	nFrames := len(raw) / 8
	if nFrames == 0 {
		return nil, nil
	}
	samples := make([]float32, nFrames*2)
	for i := 0; i < nFrames*2; i++ {
		bits := binary.LittleEndian.Uint32(raw[i*4 : i*4+4])
		samples[i] = math.Float32frombits(bits)
	}
	return samples, nil
}

func measureEBUR128(ctx context.Context, ffmpegBin, path string) (lufs, lra, truePeak float64, ok bool) {
	ectx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ectx, ffmpegBin,
		"-hide_banner", "-nostats",
		"-i", path,
		"-af", "ebur128=peak=true",
		"-f", "null", "-",
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return 0, 0, 0, false
	}
	return parseEBUR128Summary(stderr.String())
}

func parseEBUR128Summary(output string) (lufs, lra, truePeak float64, ok bool) {
	idx := strings.LastIndex(output, "Summary:")
	if idx < 0 {
		return 0, 0, 0, false
	}
	summary := output[idx:]
	var gotI, gotLRA, gotPeak bool
	if m := reEbuI.FindStringSubmatch(summary); len(m) == 2 {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
			lufs = round2(v)
			gotI = true
		}
	}
	if m := reEbuLRA.FindStringSubmatch(summary); len(m) == 2 {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
			lra = round2(v)
			gotLRA = true
		}
	}
	if m := reEbuPeak.FindStringSubmatch(summary); len(m) == 2 {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
			truePeak = round2(v)
			gotPeak = true
		}
	}
	return lufs, lra, truePeak, gotI || gotLRA || gotPeak
}

// AnalyzeFile inspects an audio file via ffmpeg/ffprobe and pure-Go DSP analysis
// to detect fake lossless transcodes, severe clipping, phase inversion, and loudness.
func AnalyzeFile(ctx context.Context, path string) (*QualityReport, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("audio file path is empty")
	}
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	ffmpegBin, err := resolveFFmpeg()
	if err != nil {
		return nil, err
	}

	info := probeAudio(ctx, ffmpegBin, path)
	reportSR := info.SampleRate
	if reportSR <= 0 {
		reportSR = 44100
	}
	decodeSR := info.SampleRate
	if decodeSR < 44100 {
		decodeSR = 44100
	}
	if decodeSR > 384000 {
		decodeSR = 192000
	}
	channels := info.Channels
	if channels <= 0 {
		channels = 2
	}

	startSec := 0.0
	sliceDur := 30.0
	if info.DurationSec >= 30.0 {
		startSec = info.DurationSec * 0.35
		sliceDur = 25.0
	}
	samples, err := decodeStereoFloat32(ctx, ffmpegBin, path, startSec, sliceDur, decodeSR)
	if err != nil {
		return nil, err
	}
	if len(samples)/2 < fftSize && startSec > 0 {
		// Fallback to start of track if seeking to 35% yielded empty/short PCM.
		samples, err = decodeStereoFloat32(ctx, ffmpegBin, path, 0, 25.0, decodeSR)
		if err != nil {
			return nil, err
		}
	}
	nFrames := len(samples) / 2
	if nFrames == 0 {
		return nil, errors.New("音频文件无有效 PCM 采样数据")
	}

	durationSec := info.DurationSec
	if durationSec <= 0 {
		durationSec = float64(nFrames) / float64(decodeSR)
	}

	// Time-domain stereo analysis: peak, clipping ratio, L/R correlation.
	var (
		peakAbs    float64
		clipped    int
		sumLR      float64
		sumL2      float64
		sumR2      float64
		mono       = make([]float64, nFrames)
		leftCh     = make([]float64, nFrames)
	)
	for i := 0; i < nFrames; i++ {
		l := float64(samples[i*2])
		r := float64(samples[i*2+1])
		al := math.Abs(l)
		ar := math.Abs(r)
		if al > peakAbs {
			peakAbs = al
		}
		if ar > peakAbs {
			peakAbs = ar
		}
		if al >= 0.999 || ar >= 0.999 {
			clipped++
		}
		sumLR += l * r
		sumL2 += l * l
		sumR2 += r * r
		mono[i] = 0.5 * (l + r)
		leftCh[i] = l
	}

	peakDBFS := noiseFloorDB
	if peakAbs > 1e-6 {
		peakDBFS = 20.0 * math.Log10(peakAbs)
	}
	clippingRatio := float64(clipped) / float64(nFrames)
	lrCorr := 0.0
	if denom := math.Sqrt(sumL2 * sumR2); denom > 1e-12 {
		lrCorr = sumLR / denom
		if lrCorr > 1.0 {
			lrCorr = 1.0
		} else if lrCorr < -1.0 {
			lrCorr = -1.0
		}
	}

	// Spectral analysis via averaged Hann-windowed radix-2 FFT (N=2048).
	avgPower, usedFrames, winPowSum := computeAveragedPowerSpectrum(mono)
	if usedFrames == 0 && sumL2 > 1e-12 {
		// Exact L = -R phase inversion cancels (L+R)*0.5 to zero; analyze L channel so spectrum remains informative.
		avgPower, usedFrames, winPowSum = computeAveragedPowerSpectrum(leftCh)
	}

	refBandDB := noiseFloorDB
	band10_14DB := noiseFloorDB
	band14_16DB := noiseFloorDB
	band16_18DB := noiseFloorDB
	band18_20DB := noiseFloorDB
	cutoffHz := 0

	if usedFrames > 0 {
		scale := float64(fftSize) * winPowSum
		refBandDB = bandEnergyDB(avgPower, decodeSR, 1000, 4000, scale)
		band10_14DB = bandEnergyDB(avgPower, decodeSR, 10000, 14000, scale)
		band14_16DB = bandEnergyDB(avgPower, decodeSR, 14000, 16000, scale)
		band16_18DB = bandEnergyDB(avgPower, decodeSR, 16000, 18000, scale)
		band18_20DB = bandEnergyDB(avgPower, decodeSR, 18000, 20000, scale)
		_ = bandEnergyDB(avgPower, decodeSR, 20000, 21500, scale)
		cutoffHz = estimateCutoffHz(avgPower, decodeSR, refBandDB, scale)
	}

	// Anti-false-positive fake-lossless heuristic:
	// Require SR >= 44100 AND meaningful upper-mid energy (10-14 kHz within 38 dB of ref and above noise floor)
	// so mellow solo piano/classical/vintage tracks are never falsely rejected.
	hasUpperMid := refBandDB > -85.0 && band10_14DB > -85.0 && (refBandDB-band10_14DB) <= 38.0
	lowCutoff := cutoffHz > 0 && cutoffHz <= 16500
	sharp16_18Drop := (band14_16DB-band16_18DB) >= 22.0 && (refBandDB-band16_18DB) >= 52.0
	suspectFakeLossless := reportSR >= 44100 && hasUpperMid && (lowCutoff || sharp16_18Drop)

	severeClipping := clippingRatio >= 0.005
	phaseInverted := lrCorr < -0.25

	// EBU R128 loudness (best-effort, non-fatal).
	lufs, lra, truePeak, hasEbu := measureEBUR128(ctx, ffmpegBin, path)

	report := &QualityReport{
		SampleRate:          reportSR,
		Channels:            channels,
		DurationSec:         round2(durationSec),
		CutoffHz:            cutoffHz,
		RefBandDB:           round2(refBandDB),
		Band14_16DB:         round2(band14_16DB),
		Band16_18DB:         round2(band16_18DB),
		Band18_20DB:         round2(band18_20DB),
		PeakDBFS:            round2(peakDBFS),
		ClippingRatio:       round4(clippingRatio),
		LRCorrelation:       round3(lrCorr),
		IntegratedLUFS:      lufs,
		LRA:                 lra,
		TruePeakDBFS:        truePeak,
		SuspectFakeLossless: suspectFakeLossless,
		SevereClipping:      severeClipping,
		PhaseInverted:       phaseInverted,
	}
	if !hasEbu {
		report.TruePeakDBFS = report.PeakDBFS
	}

	report.Verdict, report.Summary = buildVerdictAndSummary(report, hasEbu)
	return report, nil
}

// CompareFingerprint compares two audio files using Chromaprint (fpcalc).
// Default minSim is 0.82 when minSim <= 0.
func CompareFingerprint(ctx context.Context, oldPath, newPath string, minSim float64) (sim float64, same bool, err error) {
	if minSim <= 0 {
		minSim = defaultMinSimilarity
	}
	if _, lookErr := exec.LookPath("fpcalc"); lookErr != nil {
		return 0, false, fmt.Errorf("%w: 未安装 fpcalc，无法计算音频指纹", ErrToolMissing)
	}
	type fpRes struct {
		fp  []uint32
		err error
	}
	chOld := make(chan fpRes, 1)
	chNew := make(chan fpRes, 1)
	go func() {
		fp, e := fingerprint.RawFromFile(ctx, oldPath)
		chOld <- fpRes{fp: fp, err: e}
	}()
	go func() {
		fp, e := fingerprint.RawFromFile(ctx, newPath)
		chNew <- fpRes{fp: fp, err: e}
	}()
	rOld := <-chOld
	rNew := <-chNew
	if rOld.err != nil {
		if strings.Contains(rOld.err.Error(), "未安装 fpcalc") {
			return 0, false, fmt.Errorf("%w: %v", ErrToolMissing, rOld.err)
		}
		return 0, false, rOld.err
	}
	if rNew.err != nil {
		if strings.Contains(rNew.err.Error(), "未安装 fpcalc") {
			return 0, false, fmt.Errorf("%w: %v", ErrToolMissing, rNew.err)
		}
		return 0, false, rNew.err
	}
	sim = fingerprint.Similarity(rOld.fp, rNew.fp)
	return sim, sim >= minSim, nil
}

// EvaluateLosslessUpgrade runs the configured spectral, defect, and Chromaprint
// gates on a candidate file prior to automated lossless replacement.
func EvaluateLosslessUpgrade(ctx context.Context, opts UpgradeGateOptions) (*UpgradeGateResult, error) {
	minSim := opts.MinSimilarity
	if minSim <= 0 {
		minSim = defaultMinSimilarity
	}
	res := &UpgradeGateResult{
		Passed:        true,
		FingerprintOK: true,
	}

	if opts.CheckSpectral || opts.CheckDefects {
		report, err := analyzeFileFunc(ctx, opts.CandidatePath)
		if err != nil {
			if !errors.Is(err, ErrToolMissing) {
				return nil, err
			}
			// Graceful degradation: ffmpeg is unavailable on host, do not falsely reject.
		} else {
			res.Report = report
			if opts.CheckSpectral && report.SuspectFakeLossless {
				res.Passed = false
				res.RejectCode = "fake_lossless"
				if report.CutoffHz > 0 {
					res.RejectReason = fmt.Sprintf("疑似有损转假无损（高频在 %.1f kHz 截断），已拦截自动替换", float64(report.CutoffHz)/1000.0)
				} else {
					res.RejectReason = "疑似有损转假无损（16 kHz 以上高频骤降），已拦截自动替换"
				}
				return res, nil
			}
			if opts.CheckDefects && report.SevereClipping {
				res.Passed = false
				res.RejectCode = "severe_clipping"
				res.RejectReason = fmt.Sprintf("音频存在严重削波失真（削波率 %.2f%%），已拦截自动替换", report.ClippingRatio*100.0)
				return res, nil
			}
			if opts.CheckDefects && report.PhaseInverted {
				res.Passed = false
				res.RejectCode = "phase_inverted"
				res.RejectReason = fmt.Sprintf("音频左右声道反相（相关性 %.2f），已拦截自动替换", report.LRCorrelation)
				return res, nil
			}
		}
	}

	if opts.CheckFingerprint && strings.TrimSpace(opts.OldFilePath) != "" {
		sim, same, err := compareFingerprintFunc(ctx, opts.OldFilePath, opts.CandidatePath, minSim)
		if err != nil {
			if errors.Is(err, ErrToolMissing) {
				// Graceful degradation: fpcalc is unavailable on host, do not falsely reject.
				res.FingerprintOK = false
				return res, nil
			}
			return nil, err
		}
		res.FingerprintSim = round4(sim)
		res.FingerprintOK = same
		if !same {
			res.Passed = false
			res.RejectCode = "fingerprint_mismatch"
			res.RejectReason = fmt.Sprintf("声纹相似度仅 %.0f%%（疑似翻唱/现场/不同版本），已拦截自动替换", sim*100.0)
			return res, nil
		}
	}

	return res, nil
}

func buildVerdictAndSummary(r *QualityReport, hasEbu bool) (string, string) {
	if r.SuspectFakeLossless || r.SevereClipping || r.PhaseInverted {
		var issues []string
		if r.SuspectFakeLossless {
			if r.CutoffHz > 0 {
				issues = append(issues, fmt.Sprintf("疑似有损转假无损（高频在 %.1f kHz 截断）", float64(r.CutoffHz)/1000.0))
			} else {
				issues = append(issues, "疑似有损转假无损（16 kHz 以上高频骤降）")
			}
		}
		if r.SevereClipping {
			issues = append(issues, fmt.Sprintf("严重削波（%.2f%%）", r.ClippingRatio*100.0))
		}
		if r.PhaseInverted {
			issues = append(issues, fmt.Sprintf("左右声道反相（相关性 %.2f）", r.LRCorrelation))
		}
		return "reject", strings.Join(issues, " · ")
	}

	verdict := "good"
	if r.ClippingRatio >= 0.001 || r.LRCorrelation < 0 || (r.SampleRate > 0 && r.SampleRate < 44100) || (hasEbu && r.TruePeakDBFS > 0.5) {
		verdict = "warn"
	}

	var parts []string
	if r.CutoffHz > 0 {
		parts = append(parts, fmt.Sprintf("高频延伸至 %.1f kHz", float64(r.CutoffHz)/1000.0))
	} else {
		parts = append(parts, "中低频为主")
	}
	if hasEbu && r.LRA > 0 {
		parts = append(parts, fmt.Sprintf("动态 %.1f LU", r.LRA))
	}
	if r.ClippingRatio >= 0.001 {
		parts = append(parts, fmt.Sprintf("轻微削波 %.2f%%", r.ClippingRatio*100.0))
	} else {
		parts = append(parts, "无削波")
	}
	return verdict, strings.Join(parts, " · ")
}

type freqSlice struct {
	lowHz  int
	highHz int
	db     float64
}

func estimateCutoffHz(avgPower []float64, sampleRate int, refBandDB, scale float64) int {
	if refBandDB <= -85.0 {
		return 0
	}
	maxFreq := sampleRate/2 - 500
	if maxFreq > 22000 {
		maxFreq = 22000
	}
	if maxFreq < 12500 {
		return 0
	}
	var slices []freqSlice
	for f := 12000; f+500 <= maxFreq; f += 500 {
		db := bandEnergyDB(avgPower, sampleRate, float64(f), float64(f+500), scale)
		slices = append(slices, freqSlice{lowHz: f, highHz: f + 500, db: db})
	}
	if len(slices) == 0 {
		return 0
	}

	hasHigherAbove := func(rest []freqSlice, thresh float64) bool {
		for _, s := range rest {
			if s.db >= thresh && s.db > -90.0 {
				return true
			}
		}
		return false
	}

	cutoffHz := 0
	for i, sl := range slices {
		if sl.db <= -95.0 || sl.db < refBandDB-55.0 {
			if !hasHigherAbove(slices[i+1:], refBandDB-48.0) {
				break
			}
			continue
		}
		if i > 0 && (slices[i-1].db-sl.db) > 18.0 && sl.db < refBandDB-20.0 {
			if !hasHigherAbove(slices[i+1:], slices[i-1].db-12.0) {
				break
			}
		}
		cutoffHz = sl.highHz
	}
	return cutoffHz
}

func computeAveragedPowerSpectrum(samples []float64) (avgPower []float64, usedFrames int, winPowSum float64) {
	if len(samples) < fftSize {
		return nil, 0, 0
	}
	window := make([]float64, fftSize)
	for i := 0; i < fftSize; i++ {
		w := 0.5 * (1.0 - math.Cos(2.0*math.Pi*float64(i)/float64(fftSize-1)))
		window[i] = w
		winPowSum += w * w
	}

	half := fftSize/2 + 1
	accum := make([]float64, half)
	buf := make([]complex128, fftSize)

	for start := 0; start+fftSize <= len(samples); start += fftHop {
		frame := samples[start : start+fftSize]
		var sumSq float64
		for _, v := range frame {
			sumSq += v * v
		}
		rms := math.Sqrt(sumSq / float64(fftSize))
		if rms < silentFrameRMSThresh {
			continue
		}
		for i := 0; i < fftSize; i++ {
			buf[i] = complex(frame[i]*window[i], 0)
		}
		fftRadix2(buf)
		for k := 0; k < half; k++ {
			re := real(buf[k])
			im := imag(buf[k])
			accum[k] += re*re + im*im
		}
		usedFrames++
	}
	if usedFrames == 0 {
		return nil, 0, winPowSum
	}
	inv := 1.0 / float64(usedFrames)
	for k := 0; k < half; k++ {
		accum[k] *= inv
	}
	return accum, usedFrames, winPowSum
}

func bandEnergyDB(avgPower []float64, sampleRate int, lowHz, highHz, scale float64) float64 {
	if len(avgPower) == 0 || sampleRate <= 0 || scale <= 0 || highHz <= lowHz {
		return noiseFloorDB
	}
	nyquist := float64(sampleRate) / 2.0
	if lowHz >= nyquist {
		return noiseFloorDB
	}
	if highHz > nyquist {
		highHz = nyquist
	}
	binHz := float64(sampleRate) / float64(fftSize)
	kStart := int(math.Ceil(lowHz / binHz))
	kEnd := int(math.Floor(highHz / binHz))
	if kStart < 1 {
		kStart = 1
	}
	if kEnd >= len(avgPower) {
		kEnd = len(avgPower) - 1
	}
	if kEnd < kStart {
		kEnd = kStart
	}
	if kStart >= len(avgPower) {
		return noiseFloorDB
	}
	var sum float64
	count := 0
	for k := kStart; k <= kEnd; k++ {
		sum += avgPower[k]
		count++
	}
	if count == 0 {
		return noiseFloorDB
	}
	meanPow := (sum / float64(count)) / scale
	if meanPow <= 1e-12 {
		return noiseFloorDB
	}
	db := 10.0 * math.Log10(meanPow)
	if db < noiseFloorDB {
		return noiseFloorDB
	}
	return db
}

// fftRadix2 computes an in-place iterative Cooley-Tukey radix-2 FFT.
// len(a) must be a power of 2.
func fftRadix2(a []complex128) {
	n := len(a)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half := size >> 1
		angle := -2.0 * math.Pi / float64(size)
		wStep := cmplx.Rect(1, angle)
		for i := 0; i < n; i += size {
			w := complex(1, 0)
			for j := 0; j < half; j++ {
				u := a[i+j]
				v := a[i+j+half] * w
				a[i+j] = u + v
				a[i+j+half] = u - v
				w *= wStep
			}
		}
	}
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func round3(v float64) float64 {
	return math.Round(v*1000) / 1000
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}
