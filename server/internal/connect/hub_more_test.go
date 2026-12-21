package connect

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// fakeConn is an in-memory net.Conn: writes append to a buffer and reads block
// until data arrives or the connection is closed.
type fakeConn struct {
	mu     sync.Mutex
	cond   *sync.Cond
	buf    []byte
	closed bool
	reader *bufio.Reader
}

func newFakeConn() *fakeConn {
	c := &fakeConn{}
	c.cond = sync.NewCond(&c.mu)
	c.reader = bufio.NewReader(c)
	return c
}

func (c *fakeConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, net.ErrClosed
	}
	c.buf = append(c.buf, p...)
	c.cond.Broadcast()
	return len(p), nil
}

func (c *fakeConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.buf) == 0 && !c.closed {
		c.cond.Wait()
	}
	if len(c.buf) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.buf)
	c.buf = c.buf[n:]
	return n, nil
}

func (c *fakeConn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.cond.Broadcast()
	c.mu.Unlock()
	return nil
}

func (c *fakeConn) LocalAddr() net.Addr              { return fakeAddr{} }
func (c *fakeConn) RemoteAddr() net.Addr             { return fakeAddr{} }
func (c *fakeConn) SetDeadline(time.Time) error      { return nil }
func (c *fakeConn) SetReadDeadline(time.Time) error  { return nil }
func (c *fakeConn) SetWriteDeadline(time.Time) error { return nil }

type fakeAddr struct{}

func (fakeAddr) Network() string { return "fake" }
func (fakeAddr) String() string  { return "fake" }

func newPipeClient(t *testing.T, id string) (*clientConn, *fakeConn) {
	t.Helper()
	server := newFakeConn()
	peer := server // loopback: frames written by the hub are read by the test peer
	rw := bufio.NewReadWriter(bufio.NewReader(server), bufio.NewWriter(server))
	cc := &clientConn{
		id:       id,
		device:   Device{DeviceID: id, Name: id, LastSeen: time.Now()},
		conn:     server,
		rw:       rw,
		closedCh: make(chan struct{}),
	}
	t.Cleanup(func() {
		cc.close()
	})
	return cc, peer
}

func readEnvelope(t *testing.T, r net.Conn) Envelope {
	t.Helper()
	fc, ok := r.(*fakeConn)
	if !ok {
		t.Fatalf("readEnvelope expects *fakeConn, got %T", r)
	}
	op, payload, err := readWSFrame(fc.reader)
	if err != nil {
		t.Fatalf("readWSFrame: %v", err)
	}
	if op != 0x1 {
		t.Fatalf("opcode = %d, want text frame", op)
	}
	var env Envelope
	if err := json.Unmarshal(payload, &env); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	return env
}

func TestHubOriginAllowList(t *testing.T) {
	h := NewHub()
	if !h.isOriginAllowed("https://app.example.com") {
		t.Error("wildcard default should allow any origin")
	}
	h.AllowedOrigins = "https://app.example.com/, http://localhost:8080"
	if !h.isOriginAllowed("https://app.example.com") || !h.isOriginAllowed("http://localhost:8080") {
		t.Error("listed origins should be allowed")
	}
	if h.isOriginAllowed("https://evil.example.com") {
		t.Error("unlisted origin should be rejected")
	}

	// Handshake from a disallowed origin is refused with 403.
	req := httptest.NewRequest(http.MethodGet, "/api/ws/connect", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	rec := httptest.NewRecorder()
	h.ServeWS(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("disallowed origin status = %d, want 403", rec.Code)
	}
}

func TestHubServeWSValidation(t *testing.T) {
	h := NewHub()
	rec := httptest.NewRecorder()
	h.ServeWS(rec, httptest.NewRequest(http.MethodGet, "/api/ws/connect", nil))
	if rec.Code != http.StatusUpgradeRequired {
		t.Errorf("non-websocket request = %d, want 426", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/ws/connect", nil)
	req.Header.Set("Upgrade", "websocket")
	rec = httptest.NewRecorder()
	h.ServeWS(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("missing key = %d, want 400", rec.Code)
	}
}

func TestHubRegisterStateAndCommands(t *testing.T) {
	h := NewHub()
	a, peerA := newPipeClient(t, "dev-a")
	b, peerB := newPipeClient(t, "dev-b")
	h.register(a) // broadcasts devices_update to a
	h.register(b) // broadcasts devices_update to a and b
	_ = readEnvelope(t, peerA)
	_ = readEnvelope(t, peerA)
	_ = readEnvelope(t, peerB)

	if devs := h.ListDevices(); len(devs) != 2 {
		t.Fatalf("ListDevices = %d, want 2", len(devs))
	}

	// Register updates metadata and broadcasts device list.
	h.handleEnvelope(a, Envelope{Type: "register", Name: "Living Room", Platform: "web"})
	if env := readEnvelope(t, peerA); env.Type != "devices_update" {
		t.Errorf("peerA env = %+v", env)
	}
	if env := readEnvelope(t, peerB); env.Type != "devices_update" {
		t.Errorf("peerB env = %+v", env)
	}
	for _, d := range h.ListDevices() {
		if d.DeviceID == "dev-a" && (d.Name != "Living Room" || d.Platform != "web") {
			t.Errorf("device metadata not updated: %+v", d)
		}
	}

	// state_update broadcasts to other devices only; a missing state is ignored.
	h.handleEnvelope(a, Envelope{Type: "state_update"})
	h.handleEnvelope(a, Envelope{Type: "state_update", State: &PlaybackState{TrackID: "tr-1", Playing: true, PositionMs: 1000, Volume: 0.7}})
	env := readEnvelope(t, peerB)
	if env.Type != "state_update" || env.State == nil || env.State.TrackID != "tr-1" || env.State.ActiveDeviceID != "dev-a" {
		t.Errorf("state broadcast = %+v", env)
	}
	// Ownership changed from "" to dev-a, so devices_update is broadcast to all.
	if env := readEnvelope(t, peerA); env.Type != "devices_update" {
		t.Errorf("peerA devices_update after play = %+v", env)
	}
	if env := readEnvelope(t, peerB); env.Type != "devices_update" {
		t.Errorf("peerB devices_update after play = %+v", env)
	}

	// transfer_playback targets another device.
	h.handleEnvelope(a, Envelope{Type: "transfer_playback", TargetDeviceID: "dev-b"})
	if env := readEnvelope(t, peerA); env.Type != "transfer_playback" || env.TargetDeviceID != "dev-b" {
		t.Errorf("peerA transfer = %+v", env)
	}
	if env := readEnvelope(t, peerB); env.Type != "transfer_playback" || env.TargetDeviceID != "dev-b" {
		t.Errorf("peerB transfer = %+v", env)
	}
	_ = readEnvelope(t, peerA) // devices_update
	_ = readEnvelope(t, peerB) // devices_update

	// Remote command forwarded to the active device only.
	h.handleEnvelope(a, Envelope{Type: "command_pause"})
	if env := readEnvelope(t, peerB); env.Type != "command_pause" {
		t.Errorf("peerB command = %+v", env)
	}
	// Direct targeted command.
	h.handleEnvelope(a, Envelope{Type: "command_seek", TargetDeviceID: "dev-a", PositionMs: 42})
	if env := readEnvelope(t, peerA); env.Type != "command_seek" || env.PositionMs != 42 {
		t.Errorf("peerA seek = %+v", env)
	}

	// Unregister removes active device, clears ActiveDeviceID & Playing=false, and does NOT re-elect idle device.
	h.unregister(b)
	if env := readEnvelope(t, peerA); env.Type != "devices_update" {
		t.Errorf("peerA devices_update after unregister = %+v", env)
	}
	if env := readEnvelope(t, peerA); env.Type != "state_update" || env.State == nil || env.State.ActiveDeviceID != "" || env.State.Playing {
		t.Errorf("peerA state_update after active unregister = %+v", env)
	}
	if devs := h.ListDevices(); len(devs) != 1 || devs[0].DeviceID != "dev-a" || devs[0].Active {
		t.Errorf("devices after unregister = %+v", devs)
	}
	h.unregister(a)
	if devs := h.ListDevices(); len(devs) != 0 {
		t.Errorf("devices after all unregister = %+v", devs)
	}
}

func TestWSFrameExtendedLengths(t *testing.T) {
	for _, size := range []int{5, 126, 300, 70000} {
		payload := make([]byte, size)
		for i := range payload {
			payload[i] = byte(i % 251)
		}
		var buf writeBuf
		if err := writeWSFrame(&buf, 0x2, payload); err != nil {
			t.Fatalf("writeWSFrame(%d): %v", size, err)
		}
		op, got, err := readWSFrame(&buf)
		if err != nil {
			t.Fatalf("readWSFrame(%d): %v", size, err)
		}
		if op != 0x2 || len(got) != size {
			t.Fatalf("round-trip(%d): op=%d len=%d", size, op, len(got))
		}
	}
}

type writeBuf struct {
	data []byte
}

func (w *writeBuf) Write(p []byte) (int, error) {
	w.data = append(w.data, p...)
	return len(p), nil
}

func (w *writeBuf) Read(p []byte) (int, error) {
	if len(w.data) == 0 {
		return 0, net.ErrClosed
	}
	n := copy(p, w.data)
	w.data = w.data[n:]
	return n, nil
}

func TestHubUserPartitioningAndQueueSnapshot(t *testing.T) {
	h := NewHub()
	alice1, peerAlice1 := newPipeClient(t, "dev-a1")
	alice1.user = "alice"
	alice2, peerAlice2 := newPipeClient(t, "dev-a2")
	alice2.user = "alice"
	bob1, peerBob1 := newPipeClient(t, "dev-b1")
	bob1.user = "bob"

	h.register(alice1)
	h.register(alice2)
	h.register(bob1)
	_ = readEnvelope(t, peerAlice1)
	_ = readEnvelope(t, peerAlice1)
	_ = readEnvelope(t, peerAlice2)
	_ = readEnvelope(t, peerBob1)

	if len(h.ListDevicesForUser("alice")) != 2 {
		t.Fatalf("alice devices = %d, want 2", len(h.ListDevicesForUser("alice")))
	}
	if len(h.ListDevicesForUser("bob")) != 1 {
		t.Fatalf("bob devices = %d, want 1", len(h.ListDevicesForUser("bob")))
	}
	if len(h.ListDevicesForUser("default")) != 0 {
		t.Fatalf("default devices = %d, want 0", len(h.ListDevicesForUser("default")))
	}

	// Publish full queue + currentTrack snapshot from alice1
	snap := json.RawMessage(`{"id":"lx-1","title":"Song X","sourceType":"online"}`)
	h.handleEnvelope(alice1, Envelope{
		Type: "state_update",
		State: &PlaybackState{
			TrackID:      "lx-1",
			Title:        "Song X",
			Artist:       "Artist Y",
			Album:        "Album Z",
			Playing:      true,
			PositionMs:   12345,
			Volume:       0.8,
			Queue:        []string{"lx-1", "tr-2", "tr-3"},
			CurrentTrack: snap,
		},
	})
	env := readEnvelope(t, peerAlice2)
	if env.Type != "state_update" || env.State == nil || len(env.State.Queue) != 3 || string(env.State.CurrentTrack) != string(snap) {
		t.Fatalf("alice2 did not receive full queue/snapshot: %+v", env)
	}
	// Ownership changed from "" to dev-a1 -> devices_update broadcast.
	_ = readEnvelope(t, peerAlice1) // devices_update
	_ = readEnvelope(t, peerAlice2) // devices_update

	// Transfer playback to alice2: queue + currentTrack must survive transfer
	h.handleEnvelope(alice1, Envelope{Type: "transfer_playback", TargetDeviceID: "dev-a2"})
	trEnv1 := readEnvelope(t, peerAlice1)
	trEnv2 := readEnvelope(t, peerAlice2)
	if trEnv1.Type != "transfer_playback" || trEnv2.Type != "transfer_playback" {
		t.Fatalf("unexpected transfer envs: %+v / %+v", trEnv1, trEnv2)
	}
	if trEnv2.State == nil || len(trEnv2.State.Queue) != 3 || string(trEnv2.State.CurrentTrack) != string(snap) {
		t.Fatalf("queue/snapshot lost on transfer: %+v", trEnv2.State)
	}
	_ = readEnvelope(t, peerAlice1) // devices_update
	_ = readEnvelope(t, peerAlice2) // devices_update

	// Ghost device cleanup: close alice2's underlying conn and broadcast -> alice2 is auto-unregistered
	_ = peerAlice2.Close()
	h.handleEnvelope(alice1, Envelope{
		Type:  "state_update",
		State: &PlaybackState{TrackID: "lx-1", Playing: true},
	})
	if devs := h.ListDevicesForUser("alice"); len(devs) != 1 || devs[0].DeviceID != "dev-a1" {
		t.Fatalf("ghost device not auto-unregistered: %+v", devs)
	}
}
