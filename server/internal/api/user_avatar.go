package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"openmusic/server/internal/model"
)

const (
	maxAvatarBytes    = 4 << 20 // 4 MiB
	avatarOutputSize  = 256
	avatarJPEGQuality = 88
	maxAvatarDim      = 10000
	maxAvatarPixels   = 40_000_000
)

// webpDecodeFunc decodes WebP bytes into an image.Image (overridable in tests).
var webpDecodeFunc = decodeWebPViaFFmpeg

type userWithAvatar struct {
	Username  string         `json:"username"`
	Role      model.UserRole `json:"role"`
	CreatedAt time.Time      `json:"createdAt"`
	UpdatedAt time.Time      `json:"updatedAt"`
	HasAvatar bool           `json:"hasAvatar"`
	AvatarURL string         `json:"avatarUrl"`
}

// sanitizeAvatarUserID validates a user identifier for avatar storage and prevents
// any path traversal. Plain ASCII [a-z0-9_-] usernames map directly; other valid
// non-traversal usernames (e.g. email/CJK/dotted) map to a deterministic hex key.
func sanitizeAvatarUserID(raw string) (string, bool) {
	id := strings.TrimSpace(raw)
	if id == "" || len(id) > 128 {
		return "", false
	}
	if id == "." || id == ".." || strings.Contains(id, "..") || strings.ContainsAny(id, "/\\\x00") {
		return "", false
	}
	for _, r := range id {
		if r < 32 || r == 127 {
			return "", false
		}
	}
	low := strings.ToLower(id)
	allSafeASCII := true
	for _, r := range low {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-') {
			allSafeASCII = false
			break
		}
	}
	if allSafeASCII {
		return low, true
	}
	sum := sha256.Sum256([]byte(low))
	return "u_" + hex.EncodeToString(sum[:16]), true
}

func (s *Server) avatarFilePath(username string) (string, bool) {
	if s == nil || strings.TrimSpace(s.Cfg.DataDir) == "" {
		return "", false
	}
	safeID, ok := sanitizeAvatarUserID(username)
	if !ok {
		return "", false
	}
	avatarsDir := filepath.Clean(filepath.Join(s.Cfg.DataDir, "avatars"))
	target := filepath.Clean(filepath.Join(avatarsDir, safeID+".jpg"))
	if !strings.HasPrefix(target, avatarsDir+string(os.PathSeparator)) {
		return "", false
	}
	return target, true
}

func (s *Server) userAvatarInfo(username string) (bool, string) {
	p, ok := s.avatarFilePath(username)
	if !ok {
		return false, ""
	}
	info, err := os.Stat(p)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return false, ""
	}
	return true, "/api/users/" + url.PathEscape(strings.TrimSpace(username)) + "/avatar"
}

func (s *Server) listUsersWithAvatar() []userWithAvatar {
	raw := s.Store.ListUsers()
	out := make([]userWithAvatar, 0, len(raw))
	for _, u := range raw {
		m := u.Masked()
		hasAvatar, avatarURL := s.userAvatarInfo(m.Username)
		out = append(out, userWithAvatar{
			Username:  m.Username,
			Role:      m.Role,
			CreatedAt: m.CreatedAt,
			UpdatedAt: m.UpdatedAt,
			HasAvatar: hasAvatar,
			AvatarURL: avatarURL,
		})
	}
	return out
}

func detectAvatarImageFormat(raw []byte) string {
	if len(raw) >= 3 && raw[0] == 0xFF && raw[1] == 0xD8 && raw[2] == 0xFF {
		return "jpeg"
	}
	if len(raw) >= 8 && bytes.Equal(raw[:8], []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}) {
		return "png"
	}
	if len(raw) >= 12 && string(raw[0:4]) == "RIFF" && string(raw[8:12]) == "WEBP" {
		return "webp"
	}
	return ""
}

func validateAvatarDimensions(w, h int) error {
	if w <= 0 || h <= 0 {
		return errors.New("图片尺寸无效")
	}
	if w > maxAvatarDim || h > maxAvatarDim || int64(w)*int64(h) > maxAvatarPixels {
		return errors.New("图片分辨率过大，请缩小后重新上传")
	}
	return nil
}

func decodeWebPViaFFmpeg(ctx context.Context, ffmpegPath string, raw []byte) (image.Image, error) {
	if strings.TrimSpace(ffmpegPath) == "" {
		ffmpegPath = "ffmpeg"
	}
	tmp, err := os.CreateTemp("", "auralis-avatar-*.webp")
	if err != nil {
		return nil, fmt.Errorf("创建临时文件失败：%w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return nil, fmt.Errorf("写入临时 WebP 失败：%w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("保存临时 WebP 失败：%w", err)
	}

	ffCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	stdout, stderr, err := runCmdWithPgid(ffCtx, ffmpegPath,
		"-y", "-hide_banner", "-loglevel", "error",
		"-i", tmpPath,
		"-frames:v", "1",
		"-f", "image2pipe",
		"-vcodec", "png",
		"pipe:1",
	)
	if err != nil || len(stdout) == 0 {
		detail := strings.TrimSpace(string(stderr))
		if detail != "" {
			return nil, fmt.Errorf("无法解析 WebP 图片：%s", detail)
		}
		return nil, errors.New("无法解析 WebP 图片，请改用 JPG 或 PNG 格式")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(stdout))
	if err != nil {
		return nil, errors.New("无法解析转换后的 WebP 图片")
	}
	if err := validateAvatarDimensions(cfg.Width, cfg.Height); err != nil {
		return nil, err
	}
	return png.Decode(bytes.NewReader(stdout))
}

// cropSquareAndResizeAvatar center-crops src to a square and bilinearly resizes it
// to size x size, compositing alpha over white for clean JPEG output.
func cropSquareAndResizeAvatar(src image.Image, size int) *image.RGBA {
	sb := src.Bounds()
	srcW, srcH := sb.Dx(), sb.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	if srcW <= 0 || srcH <= 0 || size <= 0 {
		return dst
	}
	side := srcW
	if srcH < side {
		side = srcH
	}
	offX := sb.Min.X + (srcW-side)/2
	offY := sb.Min.Y + (srcH-side)/2

	ratio := float64(side) / float64(size)
	for y := 0; y < size; y++ {
		sy := (float64(y)+0.5)*ratio - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(sy)
		y1 := y0 + 1
		if y1 >= side {
			y1 = side - 1
		}
		fy := sy - float64(y0)
		for x := 0; x < size; x++ {
			sx := (float64(x)+0.5)*ratio - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(sx)
			x1 := x0 + 1
			if x1 >= side {
				x1 = side - 1
			}
			fx := sx - float64(x0)

			r00, g00, b00, a00 := src.At(offX+x0, offY+y0).RGBA()
			r10, g10, b10, a10 := src.At(offX+x1, offY+y0).RGBA()
			r01, g01, b01, a01 := src.At(offX+x0, offY+y1).RGBA()
			r11, g11, b11, a11 := src.At(offX+x1, offY+y1).RGBA()

			w00 := (1 - fx) * (1 - fy)
			w10 := fx * (1 - fy)
			w01 := (1 - fx) * fy
			w11 := fx * fy

			rf := float64(r00)*w00 + float64(r10)*w10 + float64(r01)*w01 + float64(r11)*w11
			gf := float64(g00)*w00 + float64(g10)*w10 + float64(g01)*w01 + float64(g11)*w11
			bf := float64(b00)*w00 + float64(b10)*w10 + float64(b01)*w01 + float64(b11)*w11
			af := float64(a00)*w00 + float64(a10)*w10 + float64(a01)*w01 + float64(a11)*w11

			// Composite alpha-premultiplied 16-bit RGB over white so transparent PNG/WebP avatars stay crisp in JPEG.
			bg := 65535.0 - af
			if bg < 0 {
				bg = 0
			}
			r := uint8((rf + bg) / 257.0)
			g := uint8((gf + bg) / 257.0)
			b := uint8((bf + bg) / 257.0)

			dst.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	return dst
}

func (s *Server) processAvatarImage(ctx context.Context, raw []byte) ([]byte, error) {
	format := detectAvatarImageFormat(raw)
	if format == "" {
		return nil, errors.New("仅支持 JPG、PNG 或 WebP 格式的图片")
	}

	var img image.Image
	var err error
	switch format {
	case "jpeg", "png":
		cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(raw))
		if cfgErr != nil {
			return nil, errors.New("图片已损坏或格式无效")
		}
		if err := validateAvatarDimensions(cfg.Width, cfg.Height); err != nil {
			return nil, err
		}
		img, _, err = image.Decode(bytes.NewReader(raw))
		if err != nil {
			return nil, errors.New("无法解码该图片，请更换其他图片")
		}
	case "webp":
		img, err = webpDecodeFunc(ctx, s.ffmpegBinaryPath(), raw)
		if err != nil {
			return nil, err
		}
	}

	square := cropSquareAndResizeAvatar(img, avatarOutputSize)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, square, &jpeg.Options{Quality: avatarJPEGQuality}); err != nil {
		return nil, fmt.Errorf("编码头像失败：%w", err)
	}
	return out.Bytes(), nil
}

func writeAvatarFileAtomic(destPath string, data []byte) error {
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".avatar-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// PUT /api/auth/avatar & DELETE /api/auth/avatar (s.protect — any logged-in user)
func (s *Server) handleAuthAvatar(w http.ResponseWriter, r *http.Request) {
	username := s.currentUsername(r)
	destPath, ok := s.avatarFilePath(username)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "当前账户无法保存头像"})
		return
	}

	switch r.Method {
	case http.MethodPut:
		r.Body = http.MaxBytesReader(w, r.Body, maxAvatarBytes+(1<<20))
		if err := r.ParseMultipartForm(maxAvatarBytes + (512 << 10)); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "头像文件不能超过 4 MB"})
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无法读取上传的头像文件"})
			return
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()

		file, _, err := r.FormFile("file")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请选择要上传的头像图片"})
			return
		}
		defer file.Close()

		raw, err := io.ReadAll(io.LimitReader(file, maxAvatarBytes+1))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "读取上传图片失败"})
			return
		}
		if len(raw) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "上传的图片为空"})
			return
		}
		if len(raw) > maxAvatarBytes {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "头像文件不能超过 4 MB"})
			return
		}

		encoded, err := s.processAvatarImage(r.Context(), raw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := writeAvatarFileAtomic(destPath, encoded); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "保存头像失败：" + err.Error()})
			return
		}

		avatarURL := fmt.Sprintf("/api/users/%s/avatar?t=%d", url.PathEscape(strings.TrimSpace(username)), time.Now().UnixMilli())
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"hasAvatar": true,
			"avatarUrl": avatarURL,
		})

	case http.MethodDelete:
		if err := os.Remove(destPath); err != nil && !os.IsNotExist(err) {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "删除头像失败：" + err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"hasAvatar": false,
			"avatarUrl": "",
		})

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// GET /api/users/{id}/avatar (s.protect — any logged-in user)
func (s *Server) handleGetUserAvatar(w http.ResponseWriter, r *http.Request, userID string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	destPath, ok := s.avatarFilePath(userID)
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(destPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() || info.Size() == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, filepath.Base(destPath), info.ModTime(), f)
}
