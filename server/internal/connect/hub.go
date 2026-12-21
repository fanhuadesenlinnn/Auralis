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

const (
	wsGUID              = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	defaultPingInterval = 30 * time.Second
	defaultPongTimeout  = 60 * time.Second
)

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
	ActiveDeviceID string          `json:"activeDeviceId"`
	TrackID        string          `json:"trackId,omitempty"`
	Title          string          `json:"title,omitempty"`
	Artist         string          `json:"artist,omitempty"`
	Album          string          `json:"album,omitempty"`
	Cover          string          `json:"cover,omitempty"`
	Duration       int             `json:"duration,omitempty"`
	SourceType     string          `json:"sourceType,omitempty"`
	CurrentTrack   json.RawMessage `json:"currentTrack,omitempty"`
	PositionMs     int64           `json:"positionMs"`
	Playing        bool            `json:"playing"`
	Volume         float64         `json:"volume"`
	Queue          []string        `json:"queue,omitempty"`
	UpdatedAt      int64           `json:"updatedAt"`
}

func clonePlaybackState(st PlaybackState) PlaybackState {
	if len(st.Queue) > 0 {
		q := make([]string, len(st.Queue))
		copy(q, st.Queue)
		st.Queue = q
	}
	if len(st.CurrentTrack) > 0 {
		ct := make(json.RawMessage, len(st.CurrentTrack))
		copy(ct, st.CurrentTrack)
		st.CurrentTrack = ct
	}
	return st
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
	TS             int64           `json:"ts,omitempty"`
	Reason         string          `json:"reason,omitempty"`
	ByDeviceName   string          `json:"byDeviceName,omitempty"`
}

type clientConn struct {
	id       string
	user     string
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

func (c *clientConn) sendPing() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := writeWSFrame(c.rw, 0x9, nil); err != nil {
		return err
	}
	return c.rw.Flush()
}

type userRoom struct {
	clients map[string]*clientConn
	state   PlaybackState
}

// Hub coordinates connected devices and cross-device playback commands over WebSocket,
// partitioned by authenticated username.
type Hub struct {
	mu             sync.RWMutex
	rooms          map[string]*userRoom
	AllowedOrigins string
	PingInterval   time.Duration
	PongTimeout    time.Duration
}

// NewHub creates a new WebSocket Connect Hub.
func NewHub() *Hub {
	return &Hub{
		rooms:          make(map[string]*userRoom),
		AllowedOrigins: "*",
		PingInterval:   defaultPingInterval,
		PongTimeout:    defaultPongTimeout,
	}
}

func normalizeRoomUser(username string) string {
	u := strings.ToLower(strings.TrimSpace(username))
	if u == "" {
		return "default"
	}
	return u
}

func (h *Hub) getOrCreateRoomLocked(user string) *userRoom {
	u := normalizeRoomUser(user)
	r, ok := h.rooms[u]
	if !ok {
		r = &userRoom{
			clients: make(map[string]*clientConn),
			state:   PlaybackState{Volume: 0.85},
		}
		h.rooms[u] = r
	}
	return r
}

func (h *Hub) pingInterval() time.Duration {
	if h.PingInterval > 0 {
		return h.PingInterval
	}
	return defaultPingInterval
}

func (h *Hub) pongTimeout() time.Duration {
	if h.PongTimeout > 0 {
		return h.PongTimeout
	}
	return defaultPongTimeout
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

// ServeWS upgrades an HTTP connection to RFC 6455 WebSocket in the default user partition.
func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	h.ServeWSForUser(w, r, "default")
}

// ServeWSForUser upgrades an HTTP connection to RFC 6455 WebSocket and registers the client
// under the given authenticated username partition.
func (h *Hub) ServeWSForUser(w http.ResponseWriter, r *http.Request, username string) {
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
		id:   devID,
		user: normalizeRoomUser(username),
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

	// Periodic WebSocket Ping heartbeat to detect dead connections and eliminate ghost devices.
	pingEvery := h.pingInterval()
	pongWait := h.pongTimeout()
	go func() {
		ticker := time.NewTicker(pingEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if err := cc.sendPing(); err != nil {
					cc.close()
					return
				}
			case <-cc.closedCh:
				return
			}
		}
	}()

	for {
		_ = cc.conn.SetReadDeadline(time.Now().Add(pongWait))
		op, payload, err := readWSFrame(cc.rw)
		if err != nil {
			return
		}
		switch op {
		case 0x8: // Close
			return
		case 0x9: // Ping -> Pong
			cc.writeMu.Lock()
			_ = cc.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			err := writeWSFrame(cc.rw, 0xA, payload)
			if err == nil {
				err = cc.rw.Flush()
			}
			cc.writeMu.Unlock()
			if err != nil {
				return
			}
			h.touchLastSeen(cc)
		case 0xA: // Pong
			h.touchLastSeen(cc)
		case 0x1: // Text JSON message
			h.touchLastSeen(cc)
			var env Envelope
			if err := json.Unmarshal(payload, &env); err == nil {
				h.handleEnvelope(cc, env)
			}
		}
	}
}

func (h *Hub) touchLastSeen(cc *clientConn) {
	h.mu.Lock()
	cc.device.LastSeen = time.Now()
	h.mu.Unlock()
}

func (h *Hub) register(cc *clientConn) {
	u := normalizeRoomUser(cc.user)
	cc.user = u
	h.mu.Lock()
	room := h.getOrCreateRoomLocked(u)
	if prev, ok := room.clients[cc.id]; ok {
		prev.close()
	}
	room.clients[cc.id] = cc
	h.mu.Unlock()
	h.broadcastDevices(u)
}

func (h *Hub) unregister(cc *clientConn) {
	cc.close()
	u := normalizeRoomUser(cc.user)
	removed := false
	activeCleared := false
	var clearedState PlaybackState
	h.mu.Lock()
	if room, ok := h.rooms[u]; ok {
		if cur, exists := room.clients[cc.id]; exists && cur == cc {
			delete(room.clients, cc.id)
			removed = true
			if room.state.ActiveDeviceID == cc.id {
				room.state.ActiveDeviceID = ""
				room.state.Playing = false
				room.state.UpdatedAt = time.Now().UnixMilli()
				clearedState = clonePlaybackState(room.state)
				activeCleared = true
			}
		}
	}
	h.mu.Unlock()
	if removed {
		h.broadcastDevices(u)
		if activeCleared {
			h.broadcastAll(u, Envelope{Type: "state_update", State: &clearedState})
		}
	}
}

func (h *Hub) handleEnvelope(cc *clientConn, env Envelope) {
	u := normalizeRoomUser(cc.user)
	switch env.Type {
	case "ping":
		if err := cc.sendJSON(Envelope{Type: "pong", TS: env.TS}); err != nil {
			h.unregister(cc)
		}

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
		h.broadcastDevices(u)

	case "state_update":
		if env.State == nil {
			return
		}
		h.mu.Lock()
		room := h.getOrCreateRoomLocked(u)
		if !env.State.Playing && room.state.ActiveDeviceID != cc.id {
			h.mu.Unlock()
			return
		}
		prevActive := room.state.ActiveDeviceID
		var prevClient *clientConn
		var byName string
		if env.State.Playing && prevActive != "" && prevActive != cc.id {
			prevClient = room.clients[prevActive]
			byName = cc.device.Name
		}
		st := clonePlaybackState(*env.State)
		// Preserve previous queue/currentTrack if the incoming update omitted them for the same track
		if len(st.Queue) == 0 && len(room.state.Queue) > 0 && st.TrackID != "" && st.TrackID == room.state.TrackID {
			st.Queue = append([]string(nil), room.state.Queue...)
		}
		if len(st.CurrentTrack) == 0 && len(room.state.CurrentTrack) > 0 && st.TrackID != "" && st.TrackID == room.state.TrackID {
			st.CurrentTrack = append(json.RawMessage(nil), room.state.CurrentTrack...)
		}
		st.ActiveDeviceID = cc.id
		st.UpdatedAt = time.Now().UnixMilli()
		room.state = st
		cc.device.LastSeen = time.Now()
		ownerChanged := prevActive != cc.id
		broadcastState := clonePlaybackState(st)
		h.mu.Unlock()

		if prevClient != nil {
			if err := prevClient.sendJSON(Envelope{
				Type:           "command_pause",
				TargetDeviceID: prevActive,
				Reason:         "superseded",
				ByDeviceName:   byName,
			}); err != nil {
				h.unregister(prevClient)
			}
		}
		h.broadcastExcept(u, cc.id, Envelope{Type: "state_update", State: &broadcastState})
		if ownerChanged {
			h.broadcastDevices(u)
		}

	case "transfer_playback":
		target := env.TargetDeviceID
		if target == "" {
			target = cc.id
		}
		nowMs := time.Now().UnixMilli()
		h.mu.Lock()
		room := h.getOrCreateRoomLocked(u)
		if _, exists := room.clients[target]; !exists {
			h.mu.Unlock()
			return
		}
		hasFreshState := env.State != nil && env.State.TrackID != ""
		if env.State != nil {
			incoming := clonePlaybackState(*env.State)
			if incoming.TrackID != "" {
				room.state.TrackID = incoming.TrackID
				room.state.Title = incoming.Title
				room.state.Artist = incoming.Artist
				room.state.Album = incoming.Album
				room.state.Cover = incoming.Cover
				room.state.Duration = incoming.Duration
				room.state.SourceType = incoming.SourceType
				room.state.PositionMs = incoming.PositionMs
				room.state.Playing = incoming.Playing
				if incoming.Volume > 0 {
					room.state.Volume = incoming.Volume
				}
			}
			if len(incoming.Queue) > 0 {
				room.state.Queue = incoming.Queue
			}
			if len(incoming.CurrentTrack) > 0 {
				room.state.CurrentTrack = incoming.CurrentTrack
			}
		}
		if !hasFreshState && room.state.Playing && room.state.UpdatedAt > 0 {
			elapsed := nowMs - room.state.UpdatedAt
			if elapsed > 0 {
				room.state.PositionMs += elapsed
				if room.state.Duration > 0 {
					maxMs := int64(room.state.Duration) * 1000
					if room.state.PositionMs > maxMs {
						room.state.PositionMs = maxMs
					}
				}
			}
		}
		room.state.ActiveDeviceID = target
		room.state.UpdatedAt = nowMs
		st := clonePlaybackState(room.state)
		h.mu.Unlock()
		h.broadcastAll(u, Envelope{Type: "transfer_playback", TargetDeviceID: target, State: &st})
		h.broadcastDevices(u)

	case "command_play", "command_pause", "command_seek", "command_next", "command_prev":
		h.mu.RLock()
		room := h.rooms[u]
		var target *clientConn
		if room != nil {
			targetID := env.TargetDeviceID
			if targetID == "" {
				targetID = room.state.ActiveDeviceID
			}
			target = room.clients[targetID]
		}
		h.mu.RUnlock()
		if target != nil {
			if err := target.sendJSON(env); err != nil {
				h.unregister(target)
			}
		}
	}
}

func (h *Hub) sendSnapshot(cc *clientConn) {
	u := normalizeRoomUser(cc.user)
	h.mu.RLock()
	room := h.rooms[u]
	var st PlaybackState
	var devs []Device
	if room != nil {
		st = clonePlaybackState(room.state)
		devs = h.listDevicesLocked(room)
	}
	h.mu.RUnlock()
	if err := cc.sendJSON(Envelope{Type: "snapshot", DeviceID: cc.id, State: &st, Devices: devs}); err != nil {
		h.unregister(cc)
	}
}

func (h *Hub) broadcastDevices(user string) {
	u := normalizeRoomUser(user)
	h.mu.RLock()
	room := h.rooms[u]
	var devs []Device
	if room != nil {
		devs = h.listDevicesLocked(room)
	} else {
		devs = []Device{}
	}
	h.mu.RUnlock()
	h.broadcastAll(u, Envelope{Type: "devices_update", Devices: devs})
}

func (h *Hub) listDevicesLocked(room *userRoom) []Device {
	if room == nil {
		return []Device{}
	}
	out := make([]Device, 0, len(room.clients))
	for _, c := range room.clients {
		d := c.device
		d.Active = (c.id == room.state.ActiveDeviceID)
		out = append(out, d)
	}
	return out
}

// ListDevices returns all currently connected devices in the default user partition.
func (h *Hub) ListDevices() []Device {
	return h.ListDevicesForUser("default")
}

// ListDevicesForUser returns all currently connected devices for a specific user partition.
func (h *Hub) ListDevicesForUser(username string) []Device {
	u := normalizeRoomUser(username)
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.listDevicesLocked(h.rooms[u])
}

func (h *Hub) broadcastAll(user string, env Envelope) {
	u := normalizeRoomUser(user)
	h.mu.RLock()
	room := h.rooms[u]
	var list []*clientConn
	if room != nil {
		list = make([]*clientConn, 0, len(room.clients))
		for _, c := range room.clients {
			list = append(list, c)
		}
	}
	h.mu.RUnlock()
	var dead []*clientConn
	for _, c := range list {
		if err := c.sendJSON(env); err != nil {
			dead = append(dead, c)
		}
	}
	for _, c := range dead {
		h.unregister(c)
	}
}

func (h *Hub) broadcastExcept(user, skipID string, env Envelope) {
	u := normalizeRoomUser(user)
	h.mu.RLock()
	room := h.rooms[u]
	var list []*clientConn
	if room != nil {
		list = make([]*clientConn, 0, len(room.clients))
		for id, c := range room.clients {
			if id != skipID {
				list = append(list, c)
			}
		}
	}
	h.mu.RUnlock()
	var dead []*clientConn
	for _, c := range list {
		if err := c.sendJSON(env); err != nil {
			dead = append(dead, c)
		}
	}
	for _, c := range dead {
		h.unregister(c)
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
