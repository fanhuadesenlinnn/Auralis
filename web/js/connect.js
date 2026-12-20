/**
 * Auralis Connect WebSocket client (/api/ws/connect).
 * Supports multi-device discovery, playback state sync, and remote control commands.
 */
export class ConnectClient {
  constructor(callbacks = {}) {
    this.cb = callbacks;
    this.deviceId = this.getOrCreateDeviceId();
    this.deviceName = this.detectDeviceName();
    this.ws = null;
    this.devices = [];
    this.activeDeviceId = '';
    this.reconnectTimer = null;
    this.closed = false;
  }

  getOrCreateDeviceId() {
    let id = localStorage.getItem('openmusic_device_id');
    if (!id) {
      id = 'web-' + Math.random().toString(36).slice(2, 10);
      localStorage.setItem('openmusic_device_id', id);
    }
    return id;
  }

  detectDeviceName() {
    const ua = navigator.userAgent || '';
    if (/iPhone|iPad/.test(ua)) return 'Safari (iOS)';
    if (/Android/.test(ua)) return 'Chrome (Android)';
    if (/Macintosh/.test(ua)) return 'Web Player (macOS)';
    if (/Windows/.test(ua)) return 'Web Player (Windows)';
    return 'Auralis Web';
  }

  connect() {
    if (!('WebSocket' in window)) return;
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
    try {
      this.ws = new WebSocket(url);
    } catch {
      return;
    }

    this.ws.addEventListener('open', () => {
      this.cb.onConnectionChange?.(true);
    });

    this.ws.addEventListener('message', (ev) => {
      try {
        const msg = JSON.parse(ev.data);
        this.handleMessage(msg);
      } catch {
        // Ignore malformed messages
      }
    });

    this.ws.addEventListener('close', () => {
      this.cb.onConnectionChange?.(false);
      if (!this.closed) {
        clearTimeout(this.reconnectTimer);
        this.reconnectTimer = setTimeout(() => this.connect(), 5000);
      }
    });
  }

  handleMessage(msg) {
    if (msg.devices) {
      this.devices = msg.devices;
      const active = msg.devices.find((d) => d.active);
      if (active) this.activeDeviceId = active.deviceId;
      this.cb.onDevicesChange?.(this.devices, this.deviceId);
    }
    switch (msg.type) {
      case 'snapshot':
      case 'state_update':
        if (msg.state) {
          this.activeDeviceId = msg.state.activeDeviceId || this.activeDeviceId;
          this.cb.onRemoteState?.(msg.state);
        }
        break;
      case 'transfer_playback':
        if (msg.targetDeviceId) {
          this.activeDeviceId = msg.targetDeviceId;
          this.cb.onTransfer?.(msg.targetDeviceId, msg.state);
        }
        break;
      case 'command_play':
      case 'command_pause':
      case 'command_seek':
      case 'command_next':
      case 'command_prev':
        this.cb.onCommand?.(msg);
        break;
    }
  }

  send(payload) {
    if (this.ws && this.ws.readyState === WebSocket.OPEN) {
      this.ws.send(JSON.stringify(payload));
    }
  }

  publishState(state) {
    this.send({ type: 'state_update', state });
  }

  transferTo(targetDeviceId) {
    this.send({ type: 'transfer_playback', targetDeviceId });
  }

  sendCommand(type, extra = {}) {
    this.send({ type, targetDeviceId: this.activeDeviceId, ...extra });
  }

  disconnect() {
    this.closed = true;
    clearTimeout(this.reconnectTimer);
    this.reconnectTimer = null;
    this.devices = [];
    this.activeDeviceId = '';
    if (this.ws) {
      try { this.ws.close(); } catch {}
      this.ws = null;
    }
    this.cb.onConnectionChange?.(false);
    this.cb.onDevicesChange?.([], this.deviceId);
  }

  close() {
    this.disconnect();
  }
}
