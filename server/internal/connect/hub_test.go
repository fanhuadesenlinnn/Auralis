package connect

import (
	"bytes"
	"testing"
	"time"
)

func TestComputeAcceptKey(t *testing.T) {
	// RFC 6455 Section 1.3 official test vector
	got := ComputeAcceptKey("dGhlIHNhbXBsZSBub25jZQ==")
	want := "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="
	if got != want {
		t.Fatalf("ComputeAcceptKey mismatch: got %q want %q", got, want)
	}
}

func TestWSFrameRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	msg := []byte(`{"type":"state_update","playing":true}`)
	if err := writeWSFrame(&buf, 0x1, msg); err != nil {
		t.Fatalf("writeWSFrame failed: %v", err)
	}
	op, payload, err := readWSFrame(&buf)
	if err != nil {
		t.Fatalf("readWSFrame failed: %v", err)
	}
	if op != 0x1 || string(payload) != string(msg) {
		t.Fatalf("round-trip mismatch: op=%d payload=%q", op, string(payload))
	}
}

func TestHubJSONPingPong(t *testing.T) {
	h := NewHub()
	a, peerA := newPipeClient(t, "dev-a")
	h.register(a)
	_ = readEnvelope(t, peerA) // devices_update

	const ts int64 = 1710000123456
	h.handleEnvelope(a, Envelope{Type: "ping", TS: ts})
	env := readEnvelope(t, peerA)
	if env.Type != "pong" || env.TS != ts {
		t.Fatalf("expected pong with ts=%d, got %+v", ts, env)
	}
}

func TestHubIdleConnectAndPausedNonOwnerDoNotHijackActiveDevice(t *testing.T) {
	h := NewHub()
	a, peerA := newPipeClient(t, "dev-a")
	b, peerB := newPipeClient(t, "dev-b")
	h.register(a)
	_ = readEnvelope(t, peerA) // devices_update
	h.register(b)
	_ = readEnvelope(t, peerA) // devices_update
	_ = readEnvelope(t, peerB) // devices_update

	// Neither idle device should be marked active on connect.
	for _, d := range h.ListDevices() {
		if d.Active {
			t.Fatalf("idle device %q should not be active on connect", d.DeviceID)
		}
	}

	// Idle/paused state_update when no active device exists must be ignored.
	h.handleEnvelope(a, Envelope{
		Type:  "state_update",
		State: &PlaybackState{TrackID: "tr-idle", Playing: false, PositionMs: 5000},
	})
	h.mu.RLock()
	room := h.rooms["default"]
	if room.state.ActiveDeviceID != "" || room.state.TrackID != "" {
		h.mu.RUnlock()
		t.Fatalf("idle paused update hijacked state: %+v", room.state)
	}
	h.mu.RUnlock()

	// dev-a starts playing -> claims ActiveDeviceID.
	h.handleEnvelope(a, Envelope{
		Type:  "state_update",
		State: &PlaybackState{TrackID: "tr-1", Playing: true, PositionMs: 1000},
	})
	env := readEnvelope(t, peerB)
	if env.Type != "state_update" || env.State == nil || env.State.ActiveDeviceID != "dev-a" {
		t.Fatalf("peerB expected state_update for dev-a, got %+v", env)
	}
	_ = readEnvelope(t, peerA) // devices_update
	_ = readEnvelope(t, peerB) // devices_update

	// Non-owner dev-b sending Playing=false must be ignored and must not overwrite dev-a's state.
	h.handleEnvelope(b, Envelope{
		Type:  "state_update",
		State: &PlaybackState{TrackID: "tr-stale", Playing: false, PositionMs: 0},
	})
	h.mu.RLock()
	if room.state.ActiveDeviceID != "dev-a" || room.state.TrackID != "tr-1" || !room.state.Playing {
		h.mu.RUnlock()
		t.Fatalf("paused non-owner overwrote active state: %+v", room.state)
	}
	h.mu.RUnlock()
}

func TestHubActiveDisconnectClearsActiveAndPlaying(t *testing.T) {
	h := NewHub()
	a, peerA := newPipeClient(t, "dev-a")
	b, peerB := newPipeClient(t, "dev-b")
	h.register(a)
	_ = readEnvelope(t, peerA)
	h.register(b)
	_ = readEnvelope(t, peerA)
	_ = readEnvelope(t, peerB)

	h.handleEnvelope(a, Envelope{
		Type:  "state_update",
		State: &PlaybackState{TrackID: "tr-1", Playing: true, PositionMs: 3000},
	})
	_ = readEnvelope(t, peerB) // state_update
	_ = readEnvelope(t, peerA) // devices_update
	_ = readEnvelope(t, peerB) // devices_update

	// Active device disconnects: must clear ActiveDeviceID & Playing=false, NOT re-elect dev-b.
	h.unregister(a)

	devEnv := readEnvelope(t, peerB)
	if devEnv.Type != "devices_update" || len(devEnv.Devices) != 1 || devEnv.Devices[0].DeviceID != "dev-b" || devEnv.Devices[0].Active {
		t.Fatalf("unexpected devices_update after active disconnect: %+v", devEnv)
	}
	stEnv := readEnvelope(t, peerB)
	if stEnv.Type != "state_update" || stEnv.State == nil || stEnv.State.ActiveDeviceID != "" || stEnv.State.Playing {
		t.Fatalf("unexpected state_update after active disconnect: %+v", stEnv)
	}
}

func TestHubMutualExclusionSupersededPause(t *testing.T) {
	h := NewHub()
	a, peerA := newPipeClient(t, "dev-a")
	a.device.Name = "MacBook"
	b, peerB := newPipeClient(t, "dev-b")
	b.device.Name = "iPhone"
	h.register(a)
	_ = readEnvelope(t, peerA)
	h.register(b)
	_ = readEnvelope(t, peerA)
	_ = readEnvelope(t, peerB)

	// dev-a starts playing.
	h.handleEnvelope(a, Envelope{
		Type:  "state_update",
		State: &PlaybackState{TrackID: "tr-1", Playing: true, PositionMs: 2000},
	})
	_ = readEnvelope(t, peerB) // state_update
	_ = readEnvelope(t, peerA) // devices_update
	_ = readEnvelope(t, peerB) // devices_update

	// dev-b starts playing -> dev-a receives superseded command_pause, state_update, and devices_update.
	h.handleEnvelope(b, Envelope{
		Type:  "state_update",
		State: &PlaybackState{TrackID: "tr-2", Playing: true, PositionMs: 0},
	})

	pauseEnv := readEnvelope(t, peerA)
	if pauseEnv.Type != "command_pause" || pauseEnv.Reason != "superseded" || pauseEnv.ByDeviceName != "iPhone" {
		t.Fatalf("expected superseded command_pause on dev-a, got %+v", pauseEnv)
	}
	stEnv := readEnvelope(t, peerA)
	if stEnv.Type != "state_update" || stEnv.State == nil || stEnv.State.ActiveDeviceID != "dev-b" || stEnv.State.TrackID != "tr-2" {
		t.Fatalf("expected state_update for dev-b on peerA, got %+v", stEnv)
	}
	devEnvA := readEnvelope(t, peerA)
	devEnvB := readEnvelope(t, peerB)
	if devEnvA.Type != "devices_update" || devEnvB.Type != "devices_update" {
		t.Fatalf("expected devices_update on both peers, got %+v / %+v", devEnvA, devEnvB)
	}
	for _, d := range devEnvB.Devices {
		wantActive := d.DeviceID == "dev-b"
		if d.Active != wantActive {
			t.Fatalf("device %s active=%v, want %v", d.DeviceID, d.Active, wantActive)
		}
	}
}

func TestHubTransferPlaybackValidationAndExtrapolation(t *testing.T) {
	h := NewHub()
	a, peerA := newPipeClient(t, "dev-a")
	b, peerB := newPipeClient(t, "dev-b")
	h.register(a)
	_ = readEnvelope(t, peerA)
	h.register(b)
	_ = readEnvelope(t, peerA)
	_ = readEnvelope(t, peerB)

	// Set active playing state with UpdatedAt 5 seconds in the past, duration 100s, position 10000ms.
	h.mu.Lock()
	room := h.getOrCreateRoomLocked("default")
	room.state = PlaybackState{
		ActiveDeviceID: "dev-a",
		TrackID:        "tr-1",
		Duration:       100,
		PositionMs:     10000,
		Playing:        true,
		UpdatedAt:      time.Now().Add(-5 * time.Second).UnixMilli(),
	}
	h.mu.Unlock()

	// Transfer to unknown target must be ignored.
	h.handleEnvelope(a, Envelope{Type: "transfer_playback", TargetDeviceID: "non-existent"})
	h.mu.RLock()
	if room.state.ActiveDeviceID != "dev-a" {
		h.mu.RUnlock()
		t.Fatalf("transfer to unknown device changed ActiveDeviceID to %q", room.state.ActiveDeviceID)
	}
	h.mu.RUnlock()

	// Transfer to dev-b extrapolates position by ~5000ms (should be >= 14500 and <= 16500).
	h.handleEnvelope(a, Envelope{Type: "transfer_playback", TargetDeviceID: "dev-b"})
	trA := readEnvelope(t, peerA)
	trB := readEnvelope(t, peerB)
	_ = readEnvelope(t, peerA) // devices_update
	_ = readEnvelope(t, peerB) // devices_update
	if trA.Type != "transfer_playback" || trB.Type != "transfer_playback" || trB.State == nil {
		t.Fatalf("unexpected transfer envelopes: %+v / %+v", trA, trB)
	}
	if trB.State.ActiveDeviceID != "dev-b" {
		t.Fatalf("ActiveDeviceID = %q, want dev-b", trB.State.ActiveDeviceID)
	}
	if trB.State.PositionMs < 14500 || trB.State.PositionMs > 16500 {
		t.Fatalf("extrapolated PositionMs = %d, want ~15000", trB.State.PositionMs)
	}

	// Verify clamping to Duration*1000 when elapsed exceeds track duration.
	h.mu.Lock()
	room.state.PositionMs = 95000
	room.state.Duration = 100
	room.state.Playing = true
	room.state.UpdatedAt = time.Now().Add(-30 * time.Second).UnixMilli()
	h.mu.Unlock()

	h.handleEnvelope(b, Envelope{Type: "transfer_playback", TargetDeviceID: "dev-a"})
	trA2 := readEnvelope(t, peerA)
	_ = readEnvelope(t, peerB)
	_ = readEnvelope(t, peerA) // devices_update
	_ = readEnvelope(t, peerB) // devices_update
	if trA2.State == nil || trA2.State.PositionMs != 100000 {
		t.Fatalf("clamped PositionMs = %+v, want 100000", trA2.State)
	}
}
