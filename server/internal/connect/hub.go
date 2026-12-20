package connect

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// Device represents a connected OpenMusic client (Web UI or Flutter).
type Device struct {
	DeviceID string    `json:"deviceId"`
	Name     string    `json:"name"`
	Platform string    `json:"platform"`
	Active   bool      `json:"active"`
	LastSeen time.Time `json:"lastSeen"`
}

// PlaybackState is the synchronized cross-device playback state.
type PlaybackState struct {
	ActiveDeviceID string   `json:"activeDeviceId"`
	TrackID        string   `json:"trackId,omitempty"`
	Title          string   `json:"title,omitempty"`
	Artist         string   `json:"artist,omitempty"`
	PositionMs     int64    `json:"positionMs"`
	Playing        bool     `json:"playing"`
	Volume         float64  `json:"volume"`
	Queue          []string `json:"queue,omitempty"`
	UpdatedAt      int64    `json:"updatedAt"`
}

// Envelope is the JSON message format exchanged over /api/ws/connect.
type Envelope struct {
	Type           string          `json:"type"`
	DeviceID       string          `json:"deviceId,omitempty"`
	TargetDeviceID string          `json:"targetDeviceId,omitempty"`
	Name           string          `json:"name,omitempty"`
	Platform       string          `json:"platform,omitempty"`
	State          *PlaybackState  `json:"state,omitempty"`
	Devices        []Device        `json:"devices,omitempty"`
	PositionMs     int64           `json:"positionMs,omitempty"`
	TrackID        string          `json:"trackId,omitempty"`
	Payload        json.RawMessage `json:"payload,omitempty"`
}

type clientConn struct {
	id       string
	device   Device
	conn     net.Conn
	rw       *bufio.ReadWriter
	writeMu  sync.Mutex
	closedCh chan struct{}
	once     sync.Once
}

func (c *clientConn) close() {
	c.once.Do(func() {
		close(c.closedCh)
		_ = c.conn.Close()
	})
}

func (c *clientConn) sendJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := writeWSFrame(c.rw, 0x1, data); err != nil {
		return err
	}
	return c.rw.Flush()
}

// Hub coordinates connected devices and cross-device playback commands over WebSocket.
type Hub struct {
	mu             sync.RWMutex
	clients        map[string]*clientConn
	state          PlaybackState
	AllowedOrigins string
}

// NewHub creates a new WebSocket Connect Hub.
func NewHub() *Hub {
	return &Hub{
		clients:        make(map[string]*clientConn),
		state:          PlaybackState{Volume: 0.85},
		AllowedOrigins: "*",
	}
}

// ComputeAcceptKey computes the RFC 6455 Sec-WebSocket-Accept header value.
func ComputeAcceptKey(secKey string) string {
	h := sha1.Sum([]byte(strings.TrimSpace(secKey) + wsGUID))
	return base64.StdEncoding.EncodeToString(h[:])
}

func (h *Hub) isOriginAllowed(origin string) bool {
	allowed := strings.TrimSpace(h.AllowedOrigins)
	if allowed == "" || allowed == "*" || origin == "" {
		return true
	}
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	if isTauriDesktopOrigin(origin) {
		return true
	}
	for _, candidate := range strings.Split(allowed, ",") {
		c := strings.TrimRight(strings.TrimSpace(candidate), "/")
		if c != "" && matchOriginPattern(c, origin) {
			return true
		}
	}
	return false
}

func isTauriDesktopOrigin(origin string) bool {
	low := strings.ToLower(strings.TrimRight(strings.TrimSpace(origin), "/"))
	return low == "tauri://localhost" || low == "http://tauri.localhost" || low == "https://tauri.localhost"
}

func matchOriginPattern(pattern, origin string) bool {
	if strings.EqualFold(pattern, origin) {
		return true
	}
	if !strings.Contains(pattern, "*.") {
		return false
	}
	origURL, err := url.Parse(origin)
	if err != nil || origURL.Hostname() == "" {
		return false
	}
	patScheme := ""
	patHost := pattern
	if idx := strings.Index(pattern, "://"); idx >= 0 {
		patScheme = strings.ToLower(pattern[:idx])
		patHost = pattern[idx+3:]
	}
	if patScheme != "" && !strings.EqualFold(patScheme, origURL.Scheme) {
		return false
	}
	patHost = strings.TrimRight(patHost, "/")
	patPort := ""
	if h, p, err := net.SplitHostPort(patHost); err == nil {
		patHost = h
		patPort = p
	}
	if patPort != "" && origURL.Port() != patPort {
		return false
	}
	if !strings.HasPrefix(patHost, "*.") {
		return false
	}
	suffix := strings.ToLower(patHost[1:]) // includes leading dot, e.g. ".heiyu.space"
	origHost := strings.ToLower(origURL.Hostname())
	return len(origHost) > len(suffix) && strings.HasSuffix(origHost, suffix)
}

// ServeWS upgrades an HTTP connection to RFC 6455 WebSocket and registers the client.
func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	if !h.isOriginAllowed(r.Header.Get("Origin")) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "websocket upgrade required", http.StatusUpgradeRequired)
		return
	}
	secKey := r.Header.Get("Sec-WebSocket-Key")
	if secKey == "" {
		http.Error(w, "missing Sec-WebSocket-Key", http.StatusBadRequest)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijacking not supported", http.StatusInternalServerError)
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}

	accept := ComputeAcceptKey(secKey)
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	if _, err := rw.WriteString(resp); err != nil {
		_ = conn.Close()
		return
	}
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return
	}

	devID := strings.TrimSpace(r.URL.Query().Get("deviceId"))
	if devID == "" {
		devID = "dev-" + base64.RawURLEncoding.EncodeToString([]byte(time.Now().Format("150405.000000")))
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		name = "Web Player"
	}
	platform := strings.TrimSpace(r.URL.Query().Get("platform"))
	if platform == "" {
		platform = "web"
	}

	cc := &clientConn{
		id: devID,
		device: Device{
			DeviceID: devID,
			Name:     name,
			Platform: platform,
			LastSeen: time.Now(),
		},
		conn:     conn,
		rw:       rw,
		closedCh: make(chan struct{}),
	}

	h.register(cc)
	defer h.unregister(cc)

	// Send initial snapshot
	h.sendSnapshot(cc)

	for {
		op, payload, err := readWSFrame(cc.rw)
		if err != nil {
			return
		}
		switch op {
		case 0x8: // Close
			return
		case 0x9: // Ping -> Pong
			cc.writeMu.Lock()
			_ = writeWSFrame(cc.rw, 0xA, payload)
			_ = cc.rw.Flush()
			cc.writeMu.Unlock()
		case 0x1: // Text JSON message
			var env Envelope
			if err := json.Unmarshal(payload, &env); err == nil {
				h.handleEnvelope(cc, env)
			}
		}
	}
}

func (h *Hub) register(cc *clientConn) {
	h.mu.Lock()
	if prev, ok := h.clients[cc.id]; ok {
		prev.close()
	}
	h.clients[cc.id] = cc
	if h.state.ActiveDeviceID == "" {
		h.state.ActiveDeviceID = cc.id
	}
	h.mu.Unlock()
	h.broadcastDevices()
}

func (h *Hub) unregister(cc *clientConn) {
	cc.close()
	h.mu.Lock()
	if cur, ok := h.clients[cc.id]; ok && cur == cc {
		delete(h.clients, cc.id)
	}
	if h.state.ActiveDeviceID == cc.id {
		h.state.ActiveDeviceID = ""
		for id := range h.clients {
			h.state.ActiveDeviceID = id
			break
		}
	}
	h.mu.Unlock()
	h.broadcastDevices()
}

func (h *Hub) handleEnvelope(cc *clientConn, env Envelope) {
	switch env.Type {
	case "register":
		h.mu.Lock()
		if env.Name != "" {
			cc.device.Name = env.Name
		}
		if env.Platform != "" {
			cc.device.Platform = env.Platform
		}
		cc.device.LastSeen = time.Now()
		h.mu.Unlock()
		h.broadcastDevices()

	case "state_update":
		if env.State == nil {
			return
		}
		h.mu.Lock()
		st := *env.State
		st.ActiveDeviceID = cc.id
		st.UpdatedAt = time.Now().UnixMilli()
		h.state = st
		cc.device.LastSeen = time.Now()
		h.mu.Unlock()
		h.broadcastExcept(cc.id, Envelope{Type: "state_update", State: &st})

	case "transfer_playback":
		target := env.TargetDeviceID
		if target == "" {
			target = cc.id
		}
		h.mu.Lock()
		h.state.ActiveDeviceID = target
		h.state.UpdatedAt = time.Now().UnixMilli()
		st := h.state
		h.mu.Unlock()
		h.broadcastAll(Envelope{Type: "transfer_playback", TargetDeviceID: target, State: &st})
		h.broadcastDevices()

	case "command_play", "command_pause", "command_seek", "command_next", "command_prev":
		h.mu.RLock()
		targetID := env.TargetDeviceID
		if targetID == "" {
			targetID = h.state.ActiveDeviceID
		}
		target := h.clients[targetID]
		h.mu.RUnlock()
		if target != nil {
			_ = target.sendJSON(env)
		}
	}
}

func (h *Hub) sendSnapshot(cc *clientConn) {
	h.mu.RLock()
	st := h.state
	devs := h.listDevicesLocked()
	h.mu.RUnlock()
	_ = cc.sendJSON(Envelope{Type: "snapshot", DeviceID: cc.id, State: &st, Devices: devs})
}

func (h *Hub) broadcastDevices() {
	h.mu.RLock()
	devs := h.listDevicesLocked()
	h.mu.RUnlock()
	h.broadcastAll(Envelope{Type: "devices_update", Devices: devs})
}

func (h *Hub) listDevicesLocked() []Device {
	out := make([]Device, 0, len(h.clients))
	for _, c := range h.clients {
		d := c.device
		d.Active = (c.id == h.state.ActiveDeviceID)
		out = append(out, d)
	}
	return out
}

// ListDevices returns all currently connected devices.
func (h *Hub) ListDevices() []Device {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.listDevicesLocked()
}

func (h *Hub) broadcastAll(env Envelope) {
	h.mu.RLock()
	list := make([]*clientConn, 0, len(h.clients))
	for _, c := range h.clients {
		list = append(list, c)
	}
	h.mu.RUnlock()
	for _, c := range list {
		_ = c.sendJSON(env)
	}
}

func (h *Hub) broadcastExcept(skipID string, env Envelope) {
	h.mu.RLock()
	list := make([]*clientConn, 0, len(h.clients))
	for id, c := range h.clients {
		if id != skipID {
			list = append(list, c)
		}
	}
	h.mu.RUnlock()
	for _, c := range list {
		_ = c.sendJSON(env)
	}
}

// --- Minimal RFC 6455 Framing ---

func readWSFrame(r io.Reader) (byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	op := hdr[0] & 0x0f
	masked := (hdr[1] & 0x80) != 0
	length := uint64(hdr[1] & 0x7f)

	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	if length > 1024*1024 {
		return 0, nil, errors.New("frame too large")
	}

	var maskKey [4]byte
	if masked {
		if _, err := io.ReadFull(r, maskKey[:]); err != nil {
			return 0, nil, err
		}
	}
	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
	}
	if masked {
		for i := range payload {
			payload[i] ^= maskKey[i%4]
		}
	}
	return op, payload, nil
}

func writeWSFrame(w io.Writer, op byte, payload []byte) error {
	var hdr []byte
	hdr = append(hdr, 0x80|(op&0x0f))
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n <= 65535:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	default:
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		hdr = append(hdr, 127)
		hdr = append(hdr, ext[:]...)
	}
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	if n > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}
