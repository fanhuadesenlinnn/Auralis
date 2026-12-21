package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"openmusic/server/internal/lyrics"
)

const outboundProxyMetaKey = "outbound_proxy"

func validateProxyURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("代理地址格式无效: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, errors.New("代理协议仅支持 http://、https://、socks5:// 或 socks5h://")
	}
	if strings.TrimSpace(u.Host) == "" {
		return nil, errors.New("代理地址缺少主机与端口，例如 http://192.168.1.2:7890")
	}
	return u, nil
}

func maskProxyURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	if _, hasPwd := u.User.Password(); hasPwd {
		clone := *u
		clone.User = url.UserPassword(u.User.Username(), "***")
		return clone.String()
	}
	return raw
}

func (s *Server) getOutboundProxyRaw() string {
	if s != nil && s.Store != nil {
		if v, ok := s.Store.GetMeta(outboundProxyMetaKey); ok {
			return strings.TrimSpace(v)
		}
	}
	return strings.TrimSpace(os.Getenv("OUTBOUND_PROXY"))
}

func buildHTTPClientWithProxy(proxyRaw string, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	u, err := validateProxyURL(proxyRaw)
	if err != nil || u == nil {
		return &http.Client{Timeout: timeout}
	}
	var base *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		base = dt.Clone()
	} else {
		base = &http.Transport{}
	}
	base.Proxy = http.ProxyURL(u)
	return &http.Client{
		Timeout:   timeout,
		Transport: base,
	}
}

// overseasHTTPClient returns an HTTP client configured with the user's outbound proxy
// (if set) for overseas services only: Spotify, Apple Music, iTunes, and LrcLib.
func (s *Server) overseasHTTPClient(timeout time.Duration) *http.Client {
	return buildHTTPClientWithProxy(s.getOutboundProxyRaw(), timeout)
}

func (s *Server) applyOutboundProxyToClients() {
	if s == nil {
		return
	}
	if s.Enricher != nil {
		s.Enricher.HTTPClient = s.overseasHTTPClient(10 * time.Second)
	}
	if lrclib, ok := s.Scraper.(*lyrics.LrcLibScraper); ok && lrclib != nil {
		lrclib.HTTPClient = s.overseasHTTPClient(8 * time.Second)
	}
}

func (s *Server) handleNetworkSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		raw := s.getOutboundProxyRaw()
		writeJSON(w, http.StatusOK, map[string]any{
			"proxyUrl":       maskProxyURL(raw),
			"configured":     raw != "",
			"hasCredentials": strings.Contains(raw, "@"),
			"scope":          []string{"spotify", "apple_music", "itunes", "lrclib"},
		})
	case http.MethodPut:
		var body struct {
			ProxyURL string `json:"proxyUrl"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
			return
		}
		clean := strings.TrimSpace(body.ProxyURL)
		// If user submitted the masked value unchanged, preserve existing secret.
		if clean != "" && clean == maskProxyURL(s.getOutboundProxyRaw()) {
			clean = s.getOutboundProxyRaw()
		}
		if _, err := validateProxyURL(clean); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := s.Store.SetMeta(outboundProxyMetaKey, clean); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		s.applyOutboundProxyToClients()
		writeJSON(w, http.StatusOK, map[string]any{
			"proxyUrl":   maskProxyURL(clean),
			"configured": clean != "",
		})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleNetworkProxyTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ProxyURL string `json:"proxyUrl"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	proxyRaw := strings.TrimSpace(body.ProxyURL)
	if proxyRaw == "" || proxyRaw == maskProxyURL(s.getOutboundProxyRaw()) {
		proxyRaw = s.getOutboundProxyRaw()
	}
	if _, err := validateProxyURL(proxyRaw); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	client := buildHTTPClientWithProxy(proxyRaw, 8*time.Second)
	target := "https://open.spotify.com/embed/playlist/37i9dQZF1DXcBWIGoYBM5M"
	req, err := http.NewRequestWithContext(r.Context(), http.MethodHead, target, nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36")
	start := time.Now()
	resp, err := client.Do(req)
	latencyMs := time.Since(start).Milliseconds()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        false,
			"latencyMs": latencyMs,
			"target":    "open.spotify.com",
			"error":     err.Error(),
		})
		return
	}
	_ = resp.Body.Close()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         resp.StatusCode >= 200 && resp.StatusCode < 400,
		"statusCode": resp.StatusCode,
		"latencyMs":  latencyMs,
		"target":     "open.spotify.com",
	})
}
