package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config holds runtime settings loaded from environment variables.
type Config struct {
	Port                 string
	MusicDirs            []string
	DataDir              string
	WebDir               string
	StoreDriver          string // "json" or "sqlite"
	AdminUser            string
	AdminPassword        string
	PublicURL            string
	ScanOnStart          bool
	APIAuthEnabled       bool
	AuthSecret           string
	SessionTTLHours      int
	AllowedOrigins       string
	FFmpegPath           string
	LyricsScraperEnabled bool
	LyricsScraperURL     string
	Version              string
}

// Load reads configuration from the environment with sensible defaults.
func Load() Config {
	musicRaw := getEnv("MUSIC_DIRS", "/music")
	var dirs []string
	for _, d := range strings.Split(musicRaw, ",") {
		trimmed := strings.TrimSpace(d)
		if trimmed != "" {
			dirs = append(dirs, filepath.Clean(trimmed))
		}
	}

	driver := strings.ToLower(getEnv("STORE_DRIVER", "sqlite"))
	if driver != "json" && driver != "sqlite" {
		driver = "sqlite"
	}

	ttlHours := 720
	if raw := strings.TrimSpace(os.Getenv("SESSION_TTL_HOURS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			ttlHours = n
		}
	}

	return Config{
		Port:                 getEnv("PORT", "8080"),
		MusicDirs:            dirs,
		DataDir:              filepath.Clean(getEnv("DATA_DIR", "./data")),
		WebDir:               filepath.Clean(getEnv("WEB_DIR", "./web")),
		StoreDriver:          driver,
		AdminUser:            getEnv("ADMIN_USER", "admin"),
		AdminPassword:        getEnv("ADMIN_PASSWORD", "openmusic"),
		PublicURL:            strings.TrimRight(getEnv("PUBLIC_URL", "http://localhost:8080"), "/"),
		ScanOnStart:          getBoolEnv("SCAN_ON_START", true),
		APIAuthEnabled:       getBoolEnv("API_AUTH_ENABLED", false),
		AuthSecret:           strings.TrimSpace(os.Getenv("AUTH_SECRET")),
		SessionTTLHours:      ttlHours,
		AllowedOrigins:       getEnv("ALLOWED_ORIGINS", "*"),
		FFmpegPath:           getEnv("FFMPEG_PATH", "ffmpeg"),
		LyricsScraperEnabled: getBoolEnv("LYRICS_SCRAPER_ENABLED", true),
		LyricsScraperURL:     strings.TrimRight(getEnv("LYRICS_SCRAPER_URL", "https://lrclib.net"), "/"),
		Version:              "1.0.0",
	}
}

func getEnv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func getBoolEnv(key string, fallback bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}
