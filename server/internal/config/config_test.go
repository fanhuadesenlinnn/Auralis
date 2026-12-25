package config

import (
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	for _, k := range []string{
		"PORT", "MUSIC_DIRS", "DATA_DIR", "WEB_DIR", "STORE_DRIVER",
		"ADMIN_USER", "ADMIN_PASSWORD", "PUBLIC_URL", "SCAN_ON_START",
		"API_AUTH_ENABLED", "ALLOWED_ORIGINS", "FFMPEG_PATH",
		"LYRICS_SCRAPER_ENABLED", "LYRICS_SCRAPER_URL",
	} {
		t.Setenv(k, "")
	}
	cfg := Load()
	if cfg.Port != "8080" {
		t.Errorf("Port = %q, want 8080", cfg.Port)
	}
	if len(cfg.MusicDirs) != 1 || cfg.MusicDirs[0] != "/music" {
		t.Errorf("MusicDirs = %v, want [/music]", cfg.MusicDirs)
	}
	if cfg.DataDir != "data" || cfg.WebDir != "web" {
		t.Errorf("DataDir/WebDir = %q/%q, want clean relative paths", cfg.DataDir, cfg.WebDir)
	}
	if cfg.StoreDriver != "sqlite" {
		t.Errorf("StoreDriver = %q, want sqlite", cfg.StoreDriver)
	}
	if cfg.AdminUser != "admin" || cfg.AdminPassword != "openmusic" {
		t.Errorf("admin creds = %q/%q", cfg.AdminUser, cfg.AdminPassword)
	}
	if cfg.PublicURL != "http://localhost:8080" {
		t.Errorf("PublicURL = %q", cfg.PublicURL)
	}
	if !cfg.ScanOnStart || cfg.APIAuthEnabled {
		t.Errorf("ScanOnStart/APIAuthEnabled = %v/%v", cfg.ScanOnStart, cfg.APIAuthEnabled)
	}
	if cfg.AllowedOrigins != "*" {
		t.Errorf("AllowedOrigins = %q", cfg.AllowedOrigins)
	}
	if !cfg.LyricsScraperEnabled || cfg.LyricsScraperURL != "https://lrclib.net" {
		t.Errorf("lyrics defaults = %v/%q", cfg.LyricsScraperEnabled, cfg.LyricsScraperURL)
	}
	if cfg.Version != "1.10.0" {
		t.Errorf("Version = %q", cfg.Version)
	}
}

func TestLoadOverrides(t *testing.T) {
	t.Setenv("PORT", "9090")
	t.Setenv("MUSIC_DIRS", " /a/music , ,/b//music/ ")
	t.Setenv("DATA_DIR", "/var/lib/openmusic/")
	t.Setenv("WEB_DIR", "/srv/web/")
	t.Setenv("STORE_DRIVER", "JSON")
	t.Setenv("ADMIN_USER", "root")
	t.Setenv("ADMIN_PASSWORD", "strong-pass")
	t.Setenv("PUBLIC_URL", "https://music.example.com/")
	t.Setenv("SCAN_ON_START", "false")
	t.Setenv("API_AUTH_ENABLED", "yes")
	t.Setenv("ALLOWED_ORIGINS", "https://music.example.com")
	t.Setenv("FFMPEG_PATH", "/usr/local/bin/ffmpeg")
	t.Setenv("LYRICS_SCRAPER_ENABLED", "off")
	t.Setenv("LYRICS_SCRAPER_URL", "https://lyrics.example.com/api/")

	cfg := Load()
	if cfg.Port != "9090" {
		t.Errorf("Port = %q", cfg.Port)
	}
	if len(cfg.MusicDirs) != 2 || cfg.MusicDirs[0] != "/a/music" || cfg.MusicDirs[1] != "/b/music" {
		t.Errorf("MusicDirs = %v", cfg.MusicDirs)
	}
	if cfg.DataDir != "/var/lib/openmusic" || cfg.WebDir != "/srv/web" {
		t.Errorf("DataDir/WebDir = %q/%q", cfg.DataDir, cfg.WebDir)
	}
	if cfg.StoreDriver != "json" {
		t.Errorf("StoreDriver = %q, want json", cfg.StoreDriver)
	}
	if cfg.AdminUser != "root" || cfg.AdminPassword != "strong-pass" {
		t.Errorf("admin creds = %q/%q", cfg.AdminUser, cfg.AdminPassword)
	}
	if cfg.PublicURL != "https://music.example.com" {
		t.Errorf("PublicURL = %q", cfg.PublicURL)
	}
	if cfg.ScanOnStart || !cfg.APIAuthEnabled {
		t.Errorf("ScanOnStart/APIAuthEnabled = %v/%v", cfg.ScanOnStart, cfg.APIAuthEnabled)
	}
	if cfg.AllowedOrigins != "https://music.example.com" {
		t.Errorf("AllowedOrigins = %q", cfg.AllowedOrigins)
	}
	if cfg.FFmpegPath != "/usr/local/bin/ffmpeg" {
		t.Errorf("FFmpegPath = %q", cfg.FFmpegPath)
	}
	if cfg.LyricsScraperEnabled || cfg.LyricsScraperURL != "https://lyrics.example.com/api" {
		t.Errorf("lyrics = %v/%q", cfg.LyricsScraperEnabled, cfg.LyricsScraperURL)
	}
}

func TestStoreDriverInvalidFallsBackToSQLite(t *testing.T) {
	t.Setenv("STORE_DRIVER", "postgres")
	if got := Load().StoreDriver; got != "sqlite" {
		t.Fatalf("StoreDriver = %q, want sqlite fallback", got)
	}
}

func TestGetBoolEnv(t *testing.T) {
	cases := map[string]bool{
		"1": true, "true": true, "YES": true, "on": true,
		"0": false, "false": false, "no": false, "off": false,
	}
	for raw, want := range cases {
		t.Setenv("TEST_BOOL", raw)
		if got := getBoolEnv("TEST_BOOL", !want); got != want {
			t.Errorf("getBoolEnv(%q) = %v, want %v", raw, got, want)
		}
	}
	t.Setenv("TEST_BOOL", "maybe")
	if got := getBoolEnv("TEST_BOOL", true); !got {
		t.Errorf("invalid bool should fall back to default true")
	}
	if got := getBoolEnv("TEST_BOOL", false); got {
		t.Errorf("invalid bool should fall back to default false")
	}
}

func TestScanIntervalEnv(t *testing.T) {
	t.Setenv("SCAN_INTERVAL", "")
	if got := Load().ScanInterval; got != 0 {
		t.Fatalf("default ScanInterval = %v, want 0", got)
	}
	t.Setenv("SCAN_INTERVAL", "30m")
	if got := Load().ScanInterval; got != 30*time.Minute {
		t.Fatalf("ScanInterval(30m) = %v, want 30m", got)
	}
	t.Setenv("SCAN_INTERVAL", "45")
	if got := Load().ScanInterval; got != 45*time.Minute {
		t.Fatalf("ScanInterval(45) = %v, want 45m", got)
	}
	t.Setenv("SCAN_INTERVAL", "0")
	if got := Load().ScanInterval; got != 0 {
		t.Fatalf("ScanInterval(0) = %v, want 0", got)
	}
}
