package audioquality

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func requireFFmpeg(t *testing.T) {
	t.Helper()
	if _, err := resolveFFmpeg(); err != nil {
		t.Skipf("ffmpeg unavailable: %v", err)
	}
}

// writeStereoWAV16 writes a standard 16-bit PCM stereo WAV file from float64 L/R samples in [-1, 1].
func writeStereoWAV16(t *testing.T, path string, sampleRate int, left, right []float64) {
	t.Helper()
	if len(left) != len(right) {
		t.Fatalf("left/right length mismatch: %d vs %d", len(left), len(right))
	}
	numFrames := len(left)
	numChannels := 2
	bitsPerSample := 16
	blockAlign := numChannels * (bitsPerSample / 8)
	byteRate := sampleRate * blockAlign
	dataSize := numFrames * blockAlign

	buf := make([]byte, 44+dataSize)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataSize))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16) // PCM chunk size
	binary.LittleEndian.PutUint16(buf[20:22], 1)  // PCM format
	binary.LittleEndian.PutUint16(buf[22:24], uint16(numChannels))
	binary.LittleEndian.PutUint32(buf[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(buf[28:32], uint32(byteRate))
	binary.LittleEndian.PutUint16(buf[32:34], uint16(blockAlign))
	binary.LittleEndian.PutUint16(buf[34:36], uint16(bitsPerSample))
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataSize))

	clampToInt16 := func(v float64) int16 {
		if v >= 1.0 {
			return 32767
		}
		if v <= -1.0 {
			return -32768
		}
		return int16(math.Round(v * 32767.0))
	}

	off := 44
	for i := 0; i < numFrames; i++ {
		binary.LittleEndian.PutUint16(buf[off:off+2], uint16(clampToInt16(left[i])))
		binary.LittleEndian.PutUint16(buf[off+2:off+4], uint16(clampToInt16(right[i])))
		off += 4
	}
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatalf("write wav %s: %v", path, err)
	}
}

// synthesizeBandLimitedNoise creates a deterministic broadband signal with flat energy
// from minHz to maxHz using inverse FFT of random-phase bins over a power-of-2 length.
func synthesizeBandLimitedNoise(sampleRate, numFrames int, minHz, maxHz, peakAmp float64, seed int64) []float64 {
	// Next power of 2 >= numFrames
	n := 1
	for n < numFrames {
		n <<= 1
	}
	rng := rand.New(rand.NewSource(seed))
	spec := make([]complex128, n)
	binHz := float64(sampleRate) / float64(n)
	for k := 1; k < n/2; k++ {
		freq := float64(k) * binHz
		if freq >= minHz && freq <= maxHz {
			phase := rng.Float64() * 2.0 * math.Pi
			c := complex(math.Cos(phase), math.Sin(phase))
			spec[k] = c
			spec[n-k] = complex(real(c), -imag(c))
		}
	}
	// Inverse FFT via conjugate -> forward FFT -> conjugate / n
	for i := range spec {
		spec[i] = complex(real(spec[i]), -imag(spec[i]))
	}
	fftRadix2(spec)
	out := make([]float64, numFrames)
	maxAbs := 0.0
	for i := 0; i < numFrames; i++ {
		v := real(spec[i]) / float64(n)
		out[i] = v
		if a := math.Abs(v); a > maxAbs {
			maxAbs = a
		}
	}
	if maxAbs > 0 {
		scale := peakAmp / maxAbs
		for i := range out {
			out[i] *= scale
		}
	}
	return out
}

func TestAnalyzeFileBroadbandPasses(t *testing.T) {
	requireFFmpeg(t)
	dir := t.TempDir()
	sr := 44100
	n := sr * 2 // 2 seconds
	sigL := synthesizeBandLimitedNoise(sr, n, 200, 21200, 0.5, 42)
	// Slightly different stereo mix with high positive correlation
	sigR := make([]float64, n)
	noiseR := synthesizeBandLimitedNoise(sr, n, 200, 21200, 0.12, 99)
	for i := range sigR {
		sigR[i] = sigL[i]*0.85 + noiseR[i]
	}

	wavPath := filepath.Join(dir, "lossless_21k.wav")
	writeStereoWAV16(t, wavPath, sr, sigL, sigR)

	rep, err := AnalyzeFile(context.Background(), wavPath)
	if err != nil {
		t.Fatalf("AnalyzeFile failed: %v", err)
	}
	if rep.SampleRate != 44100 || rep.Channels != 2 {
		t.Errorf("unexpected stream info: sr=%d ch=%d", rep.SampleRate, rep.Channels)
	}
	if rep.CutoffHz < 20000 {
		t.Errorf("CutoffHz = %d, want >= 20000", rep.CutoffHz)
	}
	if rep.SuspectFakeLossless {
		t.Errorf("broadband lossless falsely flagged as fake lossless: %+v", rep)
	}
	if rep.SevereClipping {
		t.Errorf("broadband lossless falsely flagged as clipped: %+v", rep)
	}
	if rep.PhaseInverted {
		t.Errorf("broadband lossless falsely flagged as phase inverted: %+v", rep)
	}
	if rep.Verdict != "good" {
		t.Errorf("Verdict = %q, want good (report=%+v)", rep.Verdict, rep)
	}
	if rep.IntegratedLUFS == 0 {
		t.Errorf("expected IntegratedLUFS populated via ebur128, got 0")
	}
	if !strings.Contains(rep.Summary, "高频延伸至") {
		t.Errorf("unexpected summary: %q", rep.Summary)
	}

	gate, err := EvaluateLosslessUpgrade(context.Background(), UpgradeGateOptions{
		CandidatePath: wavPath,
		CandidateExt:  ".wav",
		CheckSpectral: true,
		CheckDefects:  true,
	})
	if err != nil {
		t.Fatalf("EvaluateLosslessUpgrade failed: %v", err)
	}
	if !gate.Passed || gate.RejectCode != "" {
		t.Errorf("expected broadband file to pass gate, got %+v", gate)
	}
}

func TestAnalyzeFileFakeLosslessLowPassRejected(t *testing.T) {
	requireFFmpeg(t)
	dir := t.TempDir()
	sr := 44100
	n := sr * 2
	// Brickwall low-pass at 15.5 kHz (typical 128 kbps MP3 transcode to FLAC/WAV)
	sig := synthesizeBandLimitedNoise(sr, n, 200, 15500, 0.5, 101)
	wavPath := filepath.Join(dir, "fake_lossless_15500.wav")
	writeStereoWAV16(t, wavPath, sr, sig, sig)

	rep, err := AnalyzeFile(context.Background(), wavPath)
	if err != nil {
		t.Fatalf("AnalyzeFile failed: %v", err)
	}
	if rep.CutoffHz == 0 || rep.CutoffHz > 16500 {
		t.Errorf("CutoffHz = %d, want in (0, 16500]", rep.CutoffHz)
	}
	if !rep.SuspectFakeLossless {
		t.Errorf("expected SuspectFakeLossless=true, got report=%+v", rep)
	}
	if rep.Verdict != "reject" {
		t.Errorf("Verdict = %q, want reject", rep.Verdict)
	}

	gate, err := EvaluateLosslessUpgrade(context.Background(), UpgradeGateOptions{
		CandidatePath: wavPath,
		CandidateExt:  ".wav",
		CheckSpectral: true,
		CheckDefects:  true,
	})
	if err != nil {
		t.Fatalf("EvaluateLosslessUpgrade failed: %v", err)
	}
	if gate.Passed || gate.RejectCode != "fake_lossless" {
		t.Errorf("expected fake_lossless rejection, got %+v", gate)
	}
	if !strings.Contains(gate.RejectReason, "假无损") {
		t.Errorf("expected Chinese fake-lossless reason, got %q", gate.RejectReason)
	}
}

func TestAnalyzeFileSevereClippingRejected(t *testing.T) {
	requireFFmpeg(t)
	dir := t.TempDir()
	sr := 44100
	n := sr * 2
	base := synthesizeBandLimitedNoise(sr, n, 200, 21000, 3.0, 202)
	// Hard-clip signal at ±1.0 so many frames hit full scale (>= 0.999)
	clipped := make([]float64, n)
	for i, v := range base {
		if v > 1.0 {
			v = 1.0
		} else if v < -1.0 {
			v = -1.0
		}
		clipped[i] = v
	}
	wavPath := filepath.Join(dir, "clipped.wav")
	writeStereoWAV16(t, wavPath, sr, clipped, clipped)

	rep, err := AnalyzeFile(context.Background(), wavPath)
	if err != nil {
		t.Fatalf("AnalyzeFile failed: %v", err)
	}
	if rep.ClippingRatio < 0.005 {
		t.Errorf("ClippingRatio = %.5f, want >= 0.005", rep.ClippingRatio)
	}
	if !rep.SevereClipping {
		t.Errorf("expected SevereClipping=true, got report=%+v", rep)
	}
	if rep.Verdict != "reject" {
		t.Errorf("Verdict = %q, want reject", rep.Verdict)
	}

	gate, err := EvaluateLosslessUpgrade(context.Background(), UpgradeGateOptions{
		CandidatePath: wavPath,
		CheckSpectral: false,
		CheckDefects:  true,
	})
	if err != nil {
		t.Fatalf("EvaluateLosslessUpgrade failed: %v", err)
	}
	if gate.Passed || gate.RejectCode != "severe_clipping" {
		t.Errorf("expected severe_clipping rejection, got %+v", gate)
	}
}

func TestAnalyzeFilePhaseInvertedRejected(t *testing.T) {
	requireFFmpeg(t)
	dir := t.TempDir()
	sr := 44100
	n := sr * 2
	left := synthesizeBandLimitedNoise(sr, n, 200, 21000, 0.45, 303)
	right := make([]float64, n)
	for i := range left {
		right[i] = -left[i]
	}
	wavPath := filepath.Join(dir, "phase_inverted.wav")
	writeStereoWAV16(t, wavPath, sr, left, right)

	rep, err := AnalyzeFile(context.Background(), wavPath)
	if err != nil {
		t.Fatalf("AnalyzeFile failed: %v", err)
	}
	if rep.LRCorrelation > -0.9 {
		t.Errorf("LRCorrelation = %.3f, want <= -0.9", rep.LRCorrelation)
	}
	if !rep.PhaseInverted {
		t.Errorf("expected PhaseInverted=true, got report=%+v", rep)
	}
	if rep.Verdict != "reject" {
		t.Errorf("Verdict = %q, want reject", rep.Verdict)
	}

	gate, err := EvaluateLosslessUpgrade(context.Background(), UpgradeGateOptions{
		CandidatePath: wavPath,
		CheckSpectral: true,
		CheckDefects:  true,
	})
	if err != nil {
		t.Fatalf("EvaluateLosslessUpgrade failed: %v", err)
	}
	if gate.Passed || gate.RejectCode != "phase_inverted" {
		t.Errorf("expected phase_inverted rejection, got %+v", gate)
	}
}

func TestAnalyzeFileQuietPianoNoFalsePositive(t *testing.T) {
	requireFFmpeg(t)
	dir := t.TempDir()
	sr := 44100
	n := sr * 2
	// Pure low/mid harmonic piano-like chord (261.6 Hz, 523.2 Hz, 1046.5 Hz, 2093 Hz)
	// with essentially no 10-14 kHz energy -> must NOT be falsely flagged as fake lossless!
	sig := make([]float64, n)
	freqs := []struct{ f, a float64 }{
		{261.63, 0.20},
		{523.25, 0.14},
		{1046.50, 0.10},
		{2093.00, 0.05},
		{3135.96, 0.02},
	}
	for i := 0; i < n; i++ {
		tSec := float64(i) / float64(sr)
		var v float64
		for _, h := range freqs {
			v += h.a * math.Sin(2*math.Pi*h.f*tSec)
		}
		sig[i] = v
	}
	wavPath := filepath.Join(dir, "solo_piano.wav")
	writeStereoWAV16(t, wavPath, sr, sig, sig)

	rep, err := AnalyzeFile(context.Background(), wavPath)
	if err != nil {
		t.Fatalf("AnalyzeFile failed: %v", err)
	}
	if rep.SuspectFakeLossless {
		t.Errorf("solo piano falsely flagged as fake lossless: %+v", rep)
	}
	if rep.Verdict == "reject" {
		t.Errorf("solo piano should not be rejected: %+v", rep)
	}

	gate, err := EvaluateLosslessUpgrade(context.Background(), UpgradeGateOptions{
		CandidatePath: wavPath,
		CheckSpectral: true,
		CheckDefects:  true,
	})
	if err != nil {
		t.Fatalf("EvaluateLosslessUpgrade failed: %v", err)
	}
	if !gate.Passed {
		t.Errorf("solo piano should pass upgrade gate, got %+v", gate)
	}
}

func TestEvaluateLosslessUpgradeFingerprintAndGracefulDegradation(t *testing.T) {
	origAnalyze := analyzeFileFunc
	origCompare := compareFingerprintFunc
	t.Cleanup(func() {
		analyzeFileFunc = origAnalyze
		compareFingerprintFunc = origCompare
	})

	goodReport := &QualityReport{
		SampleRate:    44100,
		Channels:      2,
		CutoffHz:      20500,
		LRCorrelation: 0.85,
		Verdict:       "good",
		Summary:       "高频延伸至 20.5 kHz · 动态 8.5 LU · 无削波",
	}

	t.Run("fingerprint mismatch rejected", func(t *testing.T) {
		analyzeFileFunc = func(ctx context.Context, path string) (*QualityReport, error) {
			return goodReport, nil
		}
		compareFingerprintFunc = func(ctx context.Context, oldPath, newPath string, minSim float64) (float64, bool, error) {
			if minSim != defaultMinSimilarity {
				t.Errorf("minSim = %.2f, want %.2f", minSim, defaultMinSimilarity)
			}
			return 0.52, false, nil
		}
		res, err := EvaluateLosslessUpgrade(context.Background(), UpgradeGateOptions{
			CandidatePath:    "/tmp/new.flac",
			OldFilePath:      "/tmp/old.mp3",
			CheckSpectral:    true,
			CheckDefects:     true,
			CheckFingerprint: true,
		})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if res.Passed || res.RejectCode != "fingerprint_mismatch" || res.FingerprintOK {
			t.Errorf("expected fingerprint_mismatch reject, got %+v", res)
		}
		if !strings.Contains(res.RejectReason, "52%") {
			t.Errorf("expected similarity percentage in reason, got %q", res.RejectReason)
		}
	})

	t.Run("fingerprint match passes", func(t *testing.T) {
		analyzeFileFunc = func(ctx context.Context, path string) (*QualityReport, error) {
			return goodReport, nil
		}
		compareFingerprintFunc = func(ctx context.Context, oldPath, newPath string, minSim float64) (float64, bool, error) {
			return 0.93, true, nil
		}
		res, err := EvaluateLosslessUpgrade(context.Background(), UpgradeGateOptions{
			CandidatePath:    "/tmp/new.flac",
			OldFilePath:      "/tmp/old.mp3",
			CheckSpectral:    true,
			CheckDefects:     true,
			CheckFingerprint: true,
		})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !res.Passed || !res.FingerprintOK || res.FingerprintSim != 0.93 {
			t.Errorf("expected pass with sim=0.93, got %+v", res)
		}
	})

	t.Run("missing fpcalc degrades gracefully without false reject", func(t *testing.T) {
		analyzeFileFunc = func(ctx context.Context, path string) (*QualityReport, error) {
			return goodReport, nil
		}
		compareFingerprintFunc = func(ctx context.Context, oldPath, newPath string, minSim float64) (float64, bool, error) {
			return 0, false, fmt.Errorf("%w: 未安装 fpcalc", ErrToolMissing)
		}
		res, err := EvaluateLosslessUpgrade(context.Background(), UpgradeGateOptions{
			CandidatePath:    "/tmp/new.flac",
			OldFilePath:      "/tmp/old.mp3",
			CheckSpectral:    true,
			CheckDefects:     true,
			CheckFingerprint: true,
		})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !res.Passed || res.RejectCode != "" || res.FingerprintOK {
			t.Errorf("expected graceful pass with FingerprintOK=false, got %+v", res)
		}
	})

	t.Run("missing ffmpeg degrades gracefully without false reject", func(t *testing.T) {
		analyzeFileFunc = func(ctx context.Context, path string) (*QualityReport, error) {
			return nil, fmt.Errorf("%w: ffmpeg 未安装", ErrToolMissing)
		}
		res, err := EvaluateLosslessUpgrade(context.Background(), UpgradeGateOptions{
			CandidatePath: "/tmp/new.flac",
			CheckSpectral: true,
			CheckDefects:  true,
		})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !res.Passed || res.RejectCode != "" || res.Report != nil {
			t.Errorf("expected graceful pass when ffmpeg missing, got %+v", res)
		}
	})
}

func TestCompareFingerprintWhenFpcalcMissing(t *testing.T) {
	if _, err := exec.LookPath("fpcalc"); err == nil {
		t.Skip("fpcalc is installed on this machine; skipping missing-tool check")
	}
	_, same, err := CompareFingerprint(context.Background(), "/nonexistent/a.mp3", "/nonexistent/b.flac", 0)
	if err == nil {
		t.Fatal("expected error when fpcalc is missing")
	}
	if same {
		t.Error("expected same=false")
	}
}

func TestParseEBUR128Summary(t *testing.T) {
	sample := `
[Parsed_ebur128_0 @ 0x123] t: 1.99 I: -18.0 LUFS LRA: 2.0 LU TPK: -5.0 dBFS
[Parsed_ebur128_0 @ 0x123] Summary:

  Integrated loudness:
    I:         -14.2 LUFS
    Threshold: -24.3 LUFS

  Loudness range:
    LRA:         9.3 LU
    Threshold: -34.4 LUFS
    LRA low:   -18.9 LUFS
    LRA high:   -9.6 LUFS

  True peak:
    Peak:       -0.8 dBFS
`
	lufs, lra, tp, ok := parseEBUR128Summary(sample)
	if !ok {
		t.Fatal("expected parseEBUR128Summary ok=true")
	}
	if lufs != -14.2 || lra != 9.3 || tp != -0.8 {
		t.Errorf("got (%v, %v, %v), want (-14.2, 9.3, -0.8)", lufs, lra, tp)
	}
}
