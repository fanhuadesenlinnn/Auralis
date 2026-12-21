const MAX_SYNC_QUEUE_IDS = 100;
const HEARTBEAT_INTERVAL_MS = 25000;
const HEARTBEAT_STALE_MS = 75000;
const PROBE_WATCHDOG_MS = 5000;
const RECONNECT_BASE_MS = 1500;
const RECONNECT_MAX_MS = 30000;

function extractTrackSnapshot(track) {
  if (!track || typeof track !== 'object') return null;
  const snap = {
    id: String(track.id || ''),
    title: String(track.title || ''),
    artist: String(track.artist || ''),
    album: String(track.album || ''),
    duration: Number(track.duration) || 0,
    cover: String(track.cover || ''),
    sourceType: String(track.sourceType || ''),
  };
  if (track.sourceType === 'lx') {
    if (track.lxPlatform) snap.lxPlatform = String(track.lxPlatform);
    if (track.lxToken) snap.lxToken = String(track.lxToken);
    if (track.lxQuality) snap.lxQuality = String(track.lxQuality);
    if (track.lxQualities) snap.lxQualities = track.lxQualities;
    if (track.lxSourceId) snap.lxSourceId = String(track.lxSourceId);
  }
  return snap;
}

function normalizeQueueIds(queue, currentTrackId = '') {
  if (!Array.isArray(queue) || !queue.length) return [];
  const ids = queue
    .map((item) => (typeof item === 'string' ? item : item?.id))
    .filter((id) => typeof id === 'string' && id.length > 0);
  if (ids.length <= MAX_SYNC_QUEUE_IDS) return ids;
  const curIdx = currentTrackId ? ids.indexOf(currentTrackId) : -1;
  if (curIdx <= 0) return ids.slice(0, MAX_SYNC_QUEUE_IDS);
  const start = Math.max(0, Math.min(curIdx - 10, ids.length - MAX_SYNC_QUEUE_IDS));
  return ids.slice(start, start + MAX_SYNC_QUEUE_IDS);
}

/**
 * Auralis Connect WebSocket client (/api/ws/connect).
 * Supports multi-device discovery, full queue & LX snapshot playback state sync,
 * remote control commands, heartbeat monitoring, and exponential-backoff reconnect.
 */
export class ConnectClient {
  constructor(callbacks = {}) {
    this.cb = callbacks;
    this.deviceId = this.getOrCreateDeviceId();
    this.deviceName = this.detectDeviceName();
    this.ws = null;
    this.devices = [];
    this.remoteState = null;
    this.reconnectTimer = null;
    this.heartbeatTimer = null;
    this._probeTimer = null;
    this.reconnectAttempts = 0;
    this._lastActivityAt = 0;
    this.closed = false;

    this._onOnline = () => {
      this._probeOrReconnect();
    };
    this._onVisibilityChange = () => {
      if (typeof document !== 'undefined' && document.hidden) return;
      this._probeOrReconnect();
    };
    this._onUnload = () => {
      if (this.ws && (this.ws.readyState === WebSocket.OPEN || this.ws.readyState === WebSocket.CONNECTING)) {
        try { this.ws.close(1000, 'unload'); } catch {}
      }
    };
    if (typeof window !== 'undefined') {
      window.addEventListener('online', this._onOnline);
      window.addEventListener('pagehide', this._onUnload);
      window.addEventListener('beforeunload', this._onUnload);
    }
    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', this._onVisibilityChange);
    }
  }

  get activeDeviceId() {
    return this.remoteState?.activeDeviceId || '';
  }

  getOrCreateDeviceId() {
    let base = '';
    try {
      base = localStorage.getItem('openmusic_device_id') || '';
      if (!base) {
        base = 'web-' + Math.random().toString(36).slice(2, 10);
        localStorage.setItem('openmusic_device_id', base);
      }
    } catch {
      base = 'web-' + Math.random().toString(36).slice(2, 10);
    }
    let tabId = '';
    try {
      tabId = sessionStorage.getItem('openmusic_tab_id') || '';
      if (!tabId) {
        tabId = Math.random().toString(36).slice(2, 6);
        sessionStorage.setItem('openmusic_tab_id', tabId);
      }
    } catch {
      tabId = Math.random().toString(36).slice(2, 6);
    }
    return `${base}-${tabId}`;
  }

  detectDeviceName() {
    const ua = navigator.userAgent || '';
    if (/iPhone|iPad/.test(ua)) return 'Safari (iOS)';
    if (/Android/.test(ua)) return 'Chrome (Android)';
    if (/Macintosh/.test(ua)) return 'Web Player (macOS)';
    if (/Windows/.test(ua)) return 'Web Player (Windows)';
    return 'Auralis Web';
  }

  isConnected() {
    return Boolean(this.ws && this.ws.readyState === WebSocket.OPEN);
  }

  _startHeartbeat() {
    this._stopHeartbeat();
    this._lastActivityAt = Date.now();
    this.heartbeatTimer = setInterval(() => {
      if (!this.ws || this.ws.readyState !== WebSocket.OPEN) return;
      if (Date.now() - this._lastActivityAt > HEARTBEAT_STALE_MS) {
        try { this.ws.close(); } catch {}
        return;
      }
      this.send({ type: 'ping', ts: Date.now() });
    }, HEARTBEAT_INTERVAL_MS);
  }

  _stopHeartbeat() {
    if (this.heartbeatTimer) {
      clearInterval(this.heartbeatTimer);
      this.heartbeatTimer = null;
    }
    this._clearProbeWatchdog();
  }

  _clearProbeWatchdog() {
    if (this._probeTimer) {
      clearTimeout(this._probeTimer);
      this._probeTimer = null;
    }
  }

  _probeOrReconnect() {
    if (this.closed) return;
    if (!this.ws || this.ws.readyState === WebSocket.CLOSED || this.ws.readyState === WebSocket.CLOSING) {
      this.reconnectAttempts = 0;
      this.connect();
      return;
    }
    if (this.ws.readyState !== WebSocket.OPEN) return;
    const ws = this.ws;
    const sentAt = Date.now();
    this._clearProbeWatchdog();
    this.send({ type: 'ping', ts: sentAt });
    this._probeTimer = setTimeout(() => {
      this._probeTimer = null;
      if (this.closed || this.ws !== ws) return;
      if (this._lastActivityAt < sentAt) {
        this.reconnectAttempts = 0;
        try { ws.close(); } catch {}
      }
    }, PROBE_WATCHDOG_MS);
  }

  _scheduleReconnect() {
    if (this.closed) return;
    clearTimeout(this.reconnectTimer);
    const delay = Math.min(
      RECONNECT_MAX_MS,
      Math.round(RECONNECT_BASE_MS * Math.pow(2, Math.min(this.reconnectAttempts, 5)))
    );
    const jitter = Math.round(Math.random() * 500);
    this.reconnectAttempts += 1;
    this.reconnectTimer = setTimeout(() => this.connect(), delay + jitter);
  }

  connect() {
    if (typeof window === 'undefined' || !('WebSocket' in window)) return;
    this.closed = false;
    if (this.ws && (this.ws.readyState === WebSocket.OPEN || this.ws.readyState === WebSocket.CONNECTING)) return;
    clearTimeout(this.reconnectTimer);
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const qs = new URLSearchParams({
      deviceId: this.deviceId,
      name: this.deviceName,
      platform: 'web',
    });
    const url = `${proto}//${location.host}/api/ws/connect?${qs.toString()}`;
    let ws;
    try {
      ws = new WebSocket(url);
      this.ws = ws;
    } catch {
      this._scheduleReconnect();
      return;
    }

    ws.addEventListener('open', () => {
      if (this.ws !== ws) return;
      this.reconnectAttempts = 0;
      this._startHeartbeat();
      this.cb.onConnectionChange?.(true);
    });

    ws.addEventListener('message', (ev) => {
      if (this.ws !== ws) return;
      this._lastActivityAt = Date.now();
      this._clearProbeWatchdog();
      try {
        const msg = JSON.parse(ev.data);
        this.handleMessage(msg);
      } catch {
        // Ignore malformed messages
      }
    });

    ws.addEventListener('error', () => {
      if (this.ws !== ws) return;
      // Close event will handle cleanup & reconnect scheduling.
    });

    ws.addEventListener('close', () => {
      if (this.ws !== ws) return;
      this._stopHeartbeat();
      this.ws = null;
      this.cb.onConnectionChange?.(false);
      this._scheduleReconnect();
    });
  }

  handleMessage(msg) {
    if (!msg || typeof msg !== 'object') return;
    if (msg.devices) {
      this.devices = msg.devices;
      this.cb.onDevicesChange?.(this.devices, this.deviceId);
    }
    switch (msg.type) {
      case 'pong':
        this._lastActivityAt = Date.now();
        this._clearProbeWatchdog();
        break;
      case 'snapshot':
      case 'state_update':
        if (msg.state) {
          this.remoteState = msg.state;
          this.cb.onRemoteState?.(msg.state, {
            type: msg.type,
            isSelfActive: this.activeDeviceId === this.deviceId,
          });
        }
        break;
      case 'transfer_playback':
        if (msg.targetDeviceId) {
          if (msg.state) {
            this.remoteState = msg.state.activeDeviceId
              ? msg.state
              : { ...msg.state, activeDeviceId: msg.targetDeviceId };
          } else {
            this.remoteState = { ...(this.remoteState || {}), activeDeviceId: msg.targetDeviceId };
          }
          this.cb.onTransfer?.(msg.targetDeviceId, msg.state);
        }
        break;
      case 'command_pause':
        this.cb.onCommand?.({
          ...msg,
          reason: msg.reason || '',
          byDeviceName: msg.byDeviceName || '',
        });
        break;
      case 'command_play':
      case 'command_seek':
      case 'command_next':
      case 'command_prev':
      case 'command_volume':
        this.cb.onCommand?.(msg);
        break;
    }
  }

  send(payload) {
    if (this.ws && this.ws.readyState === WebSocket.OPEN) {
      try {
        this.ws.send(JSON.stringify(payload));
        return true;
      } catch {
        return false;
      }
    }
    return false;
  }

  publishState(state = {}) {
    if (!state || typeof state !== 'object') return false;
    const trackId = String(state.trackId || state.currentTrack?.id || state.track?.id || '');
    const queue = normalizeQueueIds(state.queue, trackId);
    const vol = Number.isFinite(Number(state.volume))
      ? Math.max(0, Math.min(1, Number(state.volume)))
      : undefined;
    const rawTrack = state.currentTrack || state.trackSnapshot || state.track || null;
    const trackSnapshot = extractTrackSnapshot(rawTrack);

    const payloadState = {
      ...state,
      trackId,
      queue,
      ...(vol !== undefined ? { volume: vol } : {}),
    };
    if (trackSnapshot) {
      payloadState.currentTrack = trackSnapshot;
      if (!payloadState.title && trackSnapshot.title) payloadState.title = trackSnapshot.title;
      if (!payloadState.artist && trackSnapshot.artist) payloadState.artist = trackSnapshot.artist;
    }
    delete payloadState.track;

    return this.send({ type: 'state_update', state: payloadState });
  }

  transferTo(targetDeviceId) {
    return this.send({ type: 'transfer_playback', targetDeviceId });
  }

  sendCommand(type, extra = {}) {
    return this.send({ type, targetDeviceId: this.activeDeviceId, ...extra });
  }

  disconnect() {
    this.closed = true;
    clearTimeout(this.reconnectTimer);
    this.reconnectTimer = null;
    this._stopHeartbeat();
    this.devices = [];
    this.remoteState = null;
    if (typeof window !== 'undefined') {
      window.removeEventListener('online', this._onOnline);
      window.removeEventListener('pagehide', this._onUnload);
      window.removeEventListener('beforeunload', this._onUnload);
    }
    if (typeof document !== 'undefined') {
      document.removeEventListener('visibilitychange', this._onVisibilityChange);
    }
    if (this.ws) {
      const ws = this.ws;
      this.ws = null;
      try { ws.close(); } catch {}
    }
    this.cb.onConnectionChange?.(false);
    this.cb.onDevicesChange?.([], this.deviceId);
  }

  close() {
    this.disconnect();
  }
}
