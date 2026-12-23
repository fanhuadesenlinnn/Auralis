package fingerprint

import (
	"bytes"
	"context"
	"fmt"
	"math/bits"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// SameRecording is the chromaprint similarity at or above which two files are
// treated as the same recording. Live and studio versions stay below this.
const SameRecording = 0.85

// Similarity is the fraction of matching fingerprint bits after a short alignment.
func Similarity(a, b []uint32) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	best := 0.0
	limit := len(b) - len(a)
	if limit > 80 {
		limit = 80
	}
	for off := 0; off <= limit; off++ {
		var diff int
		for i := range a {
			diff += bits.OnesCount32(a[i] ^ b[i+off])
		}
		score := 1 - float64(diff)/float64(32*len(a))
		if score > best {
			best = score
		}
	}
	return best
}

func ParseRaw(s string) []uint32 {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]uint32, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		n, err := strconv.ParseUint(p, 10, 32)
		if err != nil {
			return nil
		}
		out = append(out, uint32(n))
	}
	return out
}

// RawFromFile runs fpcalc on the first 90 seconds and returns the raw fingerprint.
func RawFromFile(ctx context.Context, path string) ([]uint32, error) {
	fpcalc, err := exec.LookPath("fpcalc")
	if err != nil {
		return nil, fmt.Errorf("未安装 fpcalc，无法计算音频指纹")
	}
	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, fpcalc, "-raw", "-length", "90", path)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		return nil, fmt.Errorf("fpcalc 失败：%s", detail)
	}
	var rawLine string
	for _, line := range strings.Split(stdout.String(), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "FINGERPRINT=") {
			rawLine = strings.TrimPrefix(line, "FINGERPRINT=")
		}
	}
	fp := ParseRaw(rawLine)
	if len(fp) == 0 {
		return nil, fmt.Errorf("fpcalc 没有返回指纹")
	}
	return fp, nil
}
