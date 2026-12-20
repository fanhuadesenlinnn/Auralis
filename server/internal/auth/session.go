package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"openmusic/server/internal/model"
)

const SessionCookieName = "auralis_session"

// SessionManager signs and verifies stateless HMAC-SHA256 browser session cookies.
type SessionManager struct {
	secret []byte
	ttl    time.Duration
}

// NewSessionManager loads or generates a persistent signing secret inside dataDir.
func NewSessionManager(dataDir, configuredSecret string, ttl time.Duration) *SessionManager {
	if ttl <= 0 {
		ttl = 30 * 24 * time.Hour
	}
	var secret []byte
	if s := strings.TrimSpace(configuredSecret); s != "" {
		secret = []byte(s)
	} else {
		secret = loadOrCreateSecret(dataDir)
	}
	return &SessionManager{
		secret: secret,
		ttl:    ttl,
	}
}

func loadOrCreateSecret(dataDir string) []byte {
	if strings.TrimSpace(dataDir) != "" {
		secretPath := filepath.Join(dataDir, "auth.secret")
		if raw, err := os.ReadFile(secretPath); err == nil {
			if clean := strings.TrimSpace(string(raw)); len(clean) >= 32 {
				return []byte(clean)
			}
		}
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err == nil {
			hexKey := hex.EncodeToString(buf)
			_ = os.MkdirAll(dataDir, 0o755)
			_ = os.WriteFile(secretPath, []byte(hexKey+"\n"), 0o600)
			return []byte(hexKey)
		}
	}
	buf := make([]byte, 32)
	_, _ = rand.Read(buf)
	return []byte(hex.EncodeToString(buf))
}

func passwordFingerprint(password string) string {
	sum := sha256.Sum256([]byte(password))
	return hex.EncodeToString(sum[:8])
}

// Sign creates a signed session token for the given user, bound to their current password fingerprint.
func (m *SessionManager) Sign(username string, role model.UserRole, password string) (string, time.Time) {
	exp := time.Now().Add(m.ttl).UTC()
	payload := base64.RawURLEncoding.EncodeToString(
		[]byte(username + "|" + string(role) + "|" + strconv.FormatInt(exp.Unix(), 10) + "|" + passwordFingerprint(password)),
	)
	sig := m.mac(payload)
	return payload + "." + sig, exp
}

// Verify validates a session token and confirms the user still exists and password has not changed.
func (m *SessionManager) Verify(token string, lookup UserLookup) (model.User, bool) {
	if m == nil || lookup == nil {
		return model.User{}, false
	}
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 2 {
		return model.User{}, false
	}
	expectedSig := m.mac(parts[0])
	if subtle.ConstantTimeCompare([]byte(parts[1]), []byte(expectedSig)) != 1 {
		return model.User{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return model.User{}, false
	}
	fields := strings.Split(string(raw), "|")
	if len(fields) != 4 {
		return model.User{}, false
	}
	expUnix, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || time.Now().Unix() > expUnix {
		return model.User{}, false
	}
	user, ok := lookup(fields[0])
	if !ok {
		return model.User{}, false
	}
	if subtle.ConstantTimeCompare([]byte(fields[3]), []byte(passwordFingerprint(user.Password))) != 1 {
		return model.User{}, false
	}
	return user, true
}

// AuthenticateRequest extracts and validates the session cookie from an HTTP request.
func (m *SessionManager) AuthenticateRequest(r *http.Request, lookup UserLookup) (model.User, bool) {
	if m == nil || r == nil {
		return model.User{}, false
	}
	c, err := r.Cookie(SessionCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return model.User{}, false
	}
	return m.Verify(c.Value, lookup)
}

// SetCookie writes the signed HttpOnly session cookie to the response.
func (m *SessionManager) SetCookie(w http.ResponseWriter, r *http.Request, token string, exp time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  exp,
		MaxAge:   int(time.Until(exp).Seconds()),
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearCookie invalidates the session cookie on the client.
func (m *SessionManager) ClearCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (m *SessionManager) mac(payload string) string {
	h := hmac.New(sha256.New, m.secret)
	_, _ = h.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func isSecureRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	raw := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
	if idx := strings.Index(raw, ","); idx >= 0 {
		raw = raw[:idx]
	}
	return strings.EqualFold(strings.TrimSpace(raw), "https")
}
