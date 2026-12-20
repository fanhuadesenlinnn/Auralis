async function request(path, options = {}) {
  const res = await fetch(path, {
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json', ...(options.headers || {}) },
    ...options,
  });
  if (res.status === 204) return null;
  const text = await res.text();
  let data = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    data = { raw: text };
  }
  if (!res.ok) {
    if (res.status === 401 && !String(path).startsWith('/api/auth/') && typeof window !== 'undefined') {
      window.dispatchEvent(new CustomEvent('auralis-auth-required'));
    }
    const err = new Error((data && data.error) || `HTTP ${res.status}`);
    err.status = res.status;
    throw err;
  }
  return data;
}

export const api = {
  health: () => request('/api/health'),
  authMe: () => request('/api/auth/me'),
  authLogin: (username, password) =>
    request('/api/auth/login', { method: 'POST', body: JSON.stringify({ username, password }) }),
  authLogout: () => request('/api/auth/logout', { method: 'POST' }),
  scanLibrary: () => request('/api/library/scan', { method: 'POST' }),
  tracks: (params = {}) => {
    const qs = new URLSearchParams(params).toString();
    return request(`/api/tracks${qs ? `?${qs}` : ''}`);
  },
  search: (params = {}, signal) => {
    const clean = {};
    Object.entries(params || {}).forEach(([k, v]) => {
      if (v !== undefined && v !== null && v !== '') clean[k] = String(v);
    });
    const qs = new URLSearchParams(clean).toString();
    return request(`/api/search${qs ? `?${qs}` : ''}`, signal ? { signal } : {});
  },
  track: (id) => request(`/api/tracks/${encodeURIComponent(id)}`),
  starred: () => request('/api/starred'),
  starTrack: (id, snapshot = null) =>
    request(`/api/tracks/${encodeURIComponent(id)}/star`, {
      method: 'POST',
      ...(snapshot ? { body: JSON.stringify(snapshot) } : {}),
    }),
  unstarTrack: (id) => request(`/api/tracks/${encodeURIComponent(id)}/star`, { method: 'DELETE' }),
  scrobble: (id, snapshot = null) =>
    request(`/api/tracks/${encodeURIComponent(id)}/scrobble`, {
      method: 'POST',
      ...(snapshot ? { body: JSON.stringify(snapshot) } : {}),
    }),
  smartPlaylists: () => request('/api/smart-playlists'),
  albums: (params = {}) => {
    const qs = new URLSearchParams(params).toString();
    return request(`/api/albums${qs ? `?${qs}` : ''}`);
  },
  album: (id) => request(`/api/albums/${encodeURIComponent(id)}`),
  artists: (params = {}) => {
    const qs = new URLSearchParams(params).toString();
    return request(`/api/artists${qs ? `?${qs}` : ''}`);
  },
  artist: (id) => request(`/api/artists/${encodeURIComponent(id)}`),
  playlists: () => request('/api/playlists'),
  playlist: (id) => request(`/api/playlists/${encodeURIComponent(id)}`),
  createPlaylist: (payload) =>
    request('/api/playlists', { method: 'POST', body: JSON.stringify(payload) }),
  updatePlaylist: (id, payload) =>
    request(`/api/playlists/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify(payload) }),
  deletePlaylist: (id) =>
    request(`/api/playlists/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  addTrackToPlaylist: (playlistId, trackId, snapshot = null) =>
    request(`/api/playlists/${encodeURIComponent(playlistId)}/tracks`, {
      method: 'POST',
      body: JSON.stringify({ trackId, ...(snapshot || {}) }),
    }),
  removeTrackFromPlaylist: (playlistId, trackId) =>
    request(`/api/playlists/${encodeURIComponent(playlistId)}/tracks/${encodeURIComponent(trackId)}`, {
      method: 'DELETE',
    }),
  sources: () => request('/api/sources'),
  downloadTargets: () => request('/api/download-targets'),
  createSource: (payload) =>
    request('/api/sources', { method: 'POST', body: JSON.stringify(payload) }),
  updateSource: (id, payload) =>
    request(`/api/sources/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify(payload) }),
  deleteSource: (id) =>
    request(`/api/sources/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  testSource: (id) =>
    request(`/api/sources/${encodeURIComponent(id)}/test`, { method: 'POST' }),
  users: () => request('/api/users'),
  createUser: (payload) =>
    request('/api/users', { method: 'POST', body: JSON.stringify(payload) }),
  deleteUser: (username) =>
    request(`/api/users/${encodeURIComponent(username)}`, { method: 'DELETE' }),
  lyrics: (id, opts = false) => {
    const qs = new URLSearchParams();
    if (typeof opts === 'boolean') {
      if (opts) qs.set('scrape', 'true');
    } else if (opts && typeof opts === 'object') {
      if (opts.scrape) qs.set('scrape', 'true');
      if (opts.title) qs.set('title', opts.title);
      if (opts.artist) qs.set('artist', opts.artist);
      if (opts.album) qs.set('album', opts.album);
      if (opts.duration) qs.set('duration', String(Math.round(opts.duration)));
    }
    const qStr = qs.toString();
    return request(`/api/lyrics/${encodeURIComponent(id)}${qStr ? `?${qStr}` : ''}`);
  },
  fetchLyrics: (id, payload = null) =>
    request(`/api/lyrics/${encodeURIComponent(id)}/fetch`, {
      method: 'POST',
      ...(payload ? { body: JSON.stringify(payload) } : {}),
    }),
  connectDevices: () => request('/api/connect/devices'),
  subsonicInfo: () => request('/api/subsonic/info'),
  coverUrl: (id) => `/api/cover/${encodeURIComponent(id || '')}`,
  streamUrl: (id, quality = 'original') => {
    const base = `/api/stream/${encodeURIComponent(id)}`;
    if (!quality || quality === 'original') return base;
    const [format, maxBitRate] = quality.split('-');
    const qs = new URLSearchParams();
    if (format) qs.set('format', format);
    if (maxBitRate) qs.set('maxBitRate', maxBitRate);
    return `${base}?${qs.toString()}`;
  },
  downloadUrl: (id, quality = 'original') => {
    const base = `/api/stream/${encodeURIComponent(id)}`;
    const qs = new URLSearchParams();
    if (quality && quality !== 'original') {
      const [format, maxBitRate] = quality.split('-');
      if (format) qs.set('format', format);
      if (maxBitRate) qs.set('maxBitRate', maxBitRate);
    }
    qs.set('download', '1');
    return `${base}?${qs.toString()}`;
  },

  // ── LX custom source (optional online source) ───────────────────────────
  lxStatus: () => request('/api/lx/status'),
  lxSetEnabled: (enabled) => request('/api/lx/toggle', { method: 'POST', body: JSON.stringify({ enabled }) }),
  lxImportSource: (url) => request('/api/lx/sources', { method: 'POST', body: JSON.stringify({ url }) }),
  lxImportSourceCode: (script) => request('/api/lx/sources', { method: 'POST', body: JSON.stringify({ script }) }),
  lxDeleteSource: (id) => request(`/api/lx/sources/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  lxReloadSource: (id) => request(`/api/lx/sources/${encodeURIComponent(id)}/reload`, { method: 'POST' }),
  lxTestSource: (id) => request(`/api/lx/sources/${encodeURIComponent(id)}/test`, { method: 'POST' }),
  lxToggleSource: (id, enabled) => request(`/api/lx/sources/${encodeURIComponent(id)}/toggle`, { method: 'POST', body: JSON.stringify({ enabled }) }),
  lxSearch: (q, params = {}, signal) => {
    const qs = new URLSearchParams({ q, ...params }).toString();
    return request(`/api/lx/search?${qs}`, signal ? { signal } : {});
  },
  lxResolve: (token, quality) => request('/api/lx/resolve', { method: 'POST', body: JSON.stringify({ token, quality }) }),
  lxSaveToLibrary: (payload) => request('/api/lx/save-to-library', { method: 'POST', body: JSON.stringify(payload) }),
};
