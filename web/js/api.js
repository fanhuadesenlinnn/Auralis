const swrCache = new Map();
const SWR_FRESH_MS = 25000;
const SWR_STALE_MS = 180000;

function isCacheableGet(path, options) {
  const method = String(options?.method || 'GET').toUpperCase();
  if (method !== 'GET') return false;
  if (options?.signal || options?.noCache) return false;
  return (
    path === '/api/playlists' ||
    path.startsWith('/api/playlists/') ||
    path.startsWith('/api/albums') ||
    path.startsWith('/api/artists') ||
    path.startsWith('/api/tracks?') ||
    path.startsWith('/api/stats') ||
    path === '/api/podcasts'
  );
}

async function fetchJSON(path, options = {}) {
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

async function request(path, options = {}) {
  const method = String(options?.method || 'GET').toUpperCase();
  if (method !== 'GET') {
    swrCache.clear();
    return fetchJSON(path, options);
  }
  if (!isCacheableGet(path, options)) {
    return fetchJSON(path, options);
  }
  const now = Date.now();
  const hit = swrCache.get(path);
  if (hit && now - hit.ts < SWR_FRESH_MS) {
    return hit.data;
  }
  if (hit && now - hit.ts < SWR_STALE_MS) {
    if (!hit.revalidating) {
      hit.revalidating = true;
      fetchJSON(path, options)
        .then((fresh) => {
          swrCache.set(path, { data: fresh, ts: Date.now(), revalidating: false });
        })
        .catch(() => {
          hit.revalidating = false;
        });
    }
    return hit.data;
  }
  const fresh = await fetchJSON(path, options);
  if (swrCache.size > 80) {
    const oldest = swrCache.keys().next().value;
    swrCache.delete(oldest);
  }
  swrCache.set(path, { data: fresh, ts: Date.now(), revalidating: false });
  return fresh;
}

export const api = {
  health: () => request('/api/health'),
  authMe: () => request('/api/auth/me'),
  authLogin: (username, password) =>
    request('/api/auth/login', { method: 'POST', body: JSON.stringify({ username, password }) }),
  authLogout: () => request('/api/auth/logout', { method: 'POST' }),
  uploadAvatar: async (file) => {
    const fd = new FormData();
    fd.append('file', file);
    const res = await fetch('/api/auth/avatar', {
      method: 'PUT',
      credentials: 'same-origin',
      body: fd,
    });
    const text = await res.text();
    let data = null;
    try { data = text ? JSON.parse(text) : null; } catch { data = { raw: text }; }
    if (!res.ok) {
      if (res.status === 401 && typeof window !== 'undefined') {
        window.dispatchEvent(new CustomEvent('auralis-auth-required'));
      }
      const err = new Error((data && data.error) || `HTTP ${res.status}`);
      err.status = res.status;
      throw err;
    }
    swrCache.clear();
    return data;
  },
  deleteAvatar: () => request('/api/auth/avatar', { method: 'DELETE' }),
  settingsBootstrap: () => request('/api/settings/bootstrap'),
  scanLibrary: (asyncScan = false, force = false) => {
    const qs = new URLSearchParams();
    if (asyncScan) qs.set('async', '1');
    if (force) qs.set('force', '1');
    const q = qs.toString();
    return request(`/api/library/scan${q ? `?${q}` : ''}`, { method: 'POST' });
  },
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
  tracksBatch: (ids = []) =>
    request('/api/tracks/batch', { method: 'POST', body: JSON.stringify({ ids: Array.isArray(ids) ? ids : [] }) }),
  similarTracks: (id, excludeIds = []) => {
    const qs = new URLSearchParams();
    if (Array.isArray(excludeIds) && excludeIds.length) {
      qs.set('exclude', excludeIds.filter(Boolean).join(','));
    }
    const qStr = qs.toString();
    return request(`/api/tracks/${encodeURIComponent(id)}/similar${qStr ? `?${qStr}` : ''}`);
  },
  updateTrack: (id, patch = {}) =>
    request(`/api/tracks/${encodeURIComponent(id)}`, { method: 'PATCH', body: JSON.stringify(patch) }),
  enrichTrack: (id, payload = {}) =>
    request(`/api/tracks/${encodeURIComponent(id)}/enrich`, { method: 'POST', body: JSON.stringify(payload) }),
  enrichMissing: (payload = {}) =>
    request('/api/library/enrich-missing', { method: 'POST', body: JSON.stringify(payload) }),
  enrichMissingCovers: (payload = {}) =>
    request('/api/library/enrich-covers', { method: 'POST', body: JSON.stringify(payload) }),
  enrichMissingLyrics: () =>
    request('/api/library/enrich-lyrics', { method: 'POST', body: '{}' }),
  enrichAllLibrary: (payload = {}) =>
    request('/api/library/enrich-all', { method: 'POST', body: JSON.stringify(payload) }),
  cleanupGenres: () =>
    request('/api/library/cleanup-genres', { method: 'POST', body: '{}' }),
  upgradeLibraryLossless: (payload = {}) =>
    request('/api/library/upgrade-lossless', { method: 'POST', body: JSON.stringify(payload) }),
  setTrackAudioLock: (trackId, locked) =>
    request(`/api/tracks/${encodeURIComponent(trackId)}/audio-lock`, {
      method: 'PUT',
      body: JSON.stringify({ locked: Boolean(locked) }),
    }),
  analyzeTrackQuality: (trackId) =>
    request(`/api/tracks/${encodeURIComponent(trackId)}/analyze-quality`, {
      method: 'POST',
      body: '{}',
    }),
  getUpgradeBackups: (limit = 50) =>
    request(`/api/library/upgrade-backups?limit=${encodeURIComponent(limit)}`),
  restoreUpgradeBackup: (backupId, lockAudio = true) =>
    request(`/api/library/upgrade-backups/${encodeURIComponent(backupId)}/restore`, {
      method: 'POST',
      body: JSON.stringify({ lockAudio: Boolean(lockAudio) }),
    }),
  deleteUpgradeBackup: (backupId) =>
    request(`/api/library/upgrade-backups/${encodeURIComponent(backupId)}`, {
      method: 'DELETE',
    }),
  clearUpgradeBackups: () =>
    request('/api/library/upgrade-backups', {
      method: 'DELETE',
    }),
  getUpgradeSafetySettings: () =>
    request('/api/settings/upgrade-safety'),
  saveUpgradeSafetySettings: (cfg = {}) =>
    request('/api/settings/upgrade-safety', {
      method: 'PUT',
      body: JSON.stringify(cfg),
    }),
  libraryAudit: () => request('/api/library/audit'),
  repairLibraryAudit: (payload = {}) =>
    request('/api/library/audit/repair', { method: 'POST', body: JSON.stringify(payload) }),
  autoCleanDuplicates: (payload = {}) =>
    request('/api/library/duplicates/auto-clean', { method: 'POST', body: JSON.stringify(payload) }),
  identifyTrack: (id) =>
    request(`/api/tracks/${encodeURIComponent(id)}/identify`, { method: 'POST', body: '{}' }),
  replayGainTrack: (id) =>
    request(`/api/tracks/${encodeURIComponent(id)}/replaygain`, { method: 'POST', body: '{}' }),
  acoustidSettings: () => request('/api/settings/acoustid'),
  saveAcoustidSettings: (payload = {}) =>
    request('/api/settings/acoustid', { method: 'PUT', body: JSON.stringify(payload) }),
  identifyClip: async (file, filename = '') => {
    const fd = new FormData();
    if (filename) fd.append('file', file, filename);
    else fd.append('file', file);
    const res = await fetch('/api/identify', { method: 'POST', credentials: 'same-origin', body: fd });
    const text = await res.text();
    let data = null;
    try { data = text ? JSON.parse(text) : null; } catch { data = { raw: text }; }
    if (!res.ok) {
      if (res.status === 401 && typeof window !== 'undefined') {
        window.dispatchEvent(new CustomEvent('auralis-auth-required'));
      }
      const err = new Error((data && data.error) || `HTTP ${res.status}`);
      err.status = res.status;
      throw err;
    }
    return data;
  },
  maintenanceSummary: () => request('/api/library/maintenance/summary'),
  maintenanceStatus: () => request('/api/library/maintenance/status'),
  startBatchReplayGain: () =>
    request('/api/library/maintenance/replaygain', { method: 'POST', body: '{}' }),
  cleanupOrphans: () => request('/api/library/cleanup-orphans', { method: 'POST', body: '{}' }),
  clearDownloads: (scope = 'finished') =>
    request(`/api/downloads?scope=${encodeURIComponent(scope)}`, { method: 'DELETE' }),
  retryFailedDownloads: () =>
    request('/api/downloads/retry-failed', { method: 'POST', body: '{}' }),
  invalidateCache: () => { swrCache.clear(); },
  networkSettings: () => request('/api/settings/network'),
  saveNetworkSettings: (payload = {}) =>
    request('/api/settings/network', { method: 'PUT', body: JSON.stringify(payload) }),
  testNetworkProxy: (payload = {}) =>
    request('/api/settings/network/test', { method: 'POST', body: JSON.stringify(payload) }),
  extSourcesSettings: () => request('/api/settings/ext-sources'),
  saveExtSourcesSettings: (payload = {}) =>
    request('/api/settings/ext-sources', { method: 'PUT', body: JSON.stringify(payload) }),
  youtubeCookiesSettings: () => request('/api/settings/youtube-cookies'),
  saveYouTubeCookies: (cookies) =>
    request('/api/settings/youtube-cookies', { method: 'PUT', body: JSON.stringify({ cookies: String(cookies ?? '') }) }),
  deleteYouTubeCookies: () =>
    request('/api/settings/youtube-cookies', { method: 'DELETE' }),
  testYouTubeCookies: () =>
    request('/api/settings/youtube-cookies/test', { method: 'POST', body: '{}' }),
  uploadTrackCover: async (id, file, { applyToAlbum = false } = {}) => {
    const fd = new FormData();
    fd.append('file', file);
    if (applyToAlbum) {
      fd.append('applyToAlbum', '1');
    }
    const res = await fetch(`/api/tracks/${encodeURIComponent(id)}/cover`, {
      method: 'PUT',
      credentials: 'same-origin',
      body: fd,
    });
    const text = await res.text();
    let data = null;
    try { data = text ? JSON.parse(text) : null; } catch { data = { raw: text }; }
    if (!res.ok) {
      if (res.status === 401 && typeof window !== 'undefined') {
        window.dispatchEvent(new CustomEvent('auralis-auth-required'));
      }
      const err = new Error((data && data.error) || `HTTP ${res.status}`);
      err.status = res.status;
      throw err;
    }
    swrCache.clear();
    return data;
  },
  deleteTrack: (id, deleteFile = false) =>
    request(`/api/tracks/${encodeURIComponent(id)}${deleteFile ? '?deleteFile=1' : ''}`, { method: 'DELETE' }),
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
  updatePlaylistTrack: (playlistId, trackId, payload = {}) =>
    request(`/api/playlists/${encodeURIComponent(playlistId)}/tracks/${encodeURIComponent(trackId)}`, {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),
  reorderPlaylist: (id, trackIds = []) =>
    request(`/api/playlists/${encodeURIComponent(id)}/order`, {
      method: 'PUT',
      body: JSON.stringify({ trackIds: Array.isArray(trackIds) ? trackIds : [] }),
    }),
  importPlaylist: (payload = {}) =>
    request('/api/playlists/import', { method: 'POST', body: JSON.stringify(payload) }),
  backfillPlaylist: (id, payload = {}) =>
    request(`/api/playlists/${encodeURIComponent(id)}/backfill`, { method: 'POST', body: JSON.stringify(payload) }),
  rebindPlaylist: (id) =>
    request('/api/playlists/' + encodeURIComponent(id) + '/rebind', { method: 'POST' }),
  exportPlaylistUrl: (id, fmt = 'm3u8') =>
    `/api/playlists/${encodeURIComponent(id)}/export?format=${encodeURIComponent(fmt || 'm3u8')}`,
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
  scanSource: (id, asyncScan = false, force = false) => {
    const qs = new URLSearchParams();
    if (asyncScan) qs.set('async', '1');
    if (force) qs.set('force', '1');
    const q = qs.toString();
    return request(`/api/sources/${encodeURIComponent(id)}/scan${q ? `?${q}` : ''}`, { method: 'POST' });
  },
  scanStatus: () => request('/api/library/scan/status'),
  duplicates: () => request('/api/library/duplicates'),
  stats: (range = 'all') => request(`/api/stats?range=${encodeURIComponent(range || 'all')}`),
  backupUrl: () => '/api/backup/export',
  createDownload: (payload = {}) =>
    request('/api/downloads', { method: 'POST', body: JSON.stringify(payload) }),
  listDownloads: () => request('/api/downloads'),
  retryDownload: (id) =>
    request(`/api/downloads/${encodeURIComponent(id)}/retry`, { method: 'POST' }),
  cancelDownload: (id) =>
    request(`/api/downloads/${encodeURIComponent(id)}`, { method: 'DELETE' }),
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
      if (opts.script === 'zh-hans' || opts.script === 'orig') qs.set('script', opts.script);
    }
    const qStr = qs.toString();
    return request(`/api/lyrics/${encodeURIComponent(id)}${qStr ? `?${qStr}` : ''}`);
  },
  fetchLyrics: (id, opts = null) => {
    const qs = new URLSearchParams();
    if (opts && typeof opts === 'object' && (opts.script === 'zh-hans' || opts.script === 'orig')) {
      qs.set('script', opts.script);
    }
    const qStr = qs.toString();
    return request(`/api/lyrics/${encodeURIComponent(id)}/fetch${qStr ? `?${qStr}` : ''}`, {
      method: 'POST',
      ...(opts ? { body: JSON.stringify(opts) } : {}),
    });
  },
  searchLyrics: (id, q = '') => {
    const qs = new URLSearchParams();
    if (typeof q === 'string') {
      if (q.trim()) qs.set('q', q.trim());
    } else if (q && typeof q === 'object') {
      Object.entries(q).forEach(([k, v]) => {
        if (v !== undefined && v !== null && String(v).trim() !== '') {
          qs.set(k, String(v).trim());
        }
      });
    }
    const qStr = qs.toString();
    return request(`/api/lyrics/${encodeURIComponent(id)}/search${qStr ? `?${qStr}` : ''}`);
  },
  saveLyrics: (id, raw) =>
    request(`/api/lyrics/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify({ raw: String(raw ?? '') }),
    }),
  connectDevices: () => request('/api/connect/devices'),
  subsonicInfo: () => request('/api/subsonic/info'),
  coverUrl: (id, size) => {
    const base = `/api/cover/${encodeURIComponent(id || '')}`;
    const n = Number(size);
    if (Number.isFinite(n) && n > 0) {
      return `${base}?size=${Math.round(n)}`;
    }
    return base;
  },
  coverProxyUrl: (rawUrl) => `/api/cover/proxy?url=${encodeURIComponent(String(rawUrl || '').trim())}`,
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
  lxTestSource: (id, signal) =>
    request(`/api/lx/sources/${encodeURIComponent(id)}/test`, {
      method: 'POST',
      ...(signal ? { signal } : {}),
    }),
  lxToggleSource: (id, enabled) => request(`/api/lx/sources/${encodeURIComponent(id)}/toggle`, { method: 'POST', body: JSON.stringify({ enabled }) }),
  lxSearch: (q, params = {}, signal) => {
    const clean = { q: String(q ?? '') };
    if (params && typeof params === 'object') {
      Object.entries(params).forEach(([k, v]) => {
        if (v !== undefined && v !== null && v !== '') {
          clean[k] = String(v);
        }
      });
    }
    const qs = new URLSearchParams(clean).toString();
    return request(`/api/lx/search?${qs}`, signal ? { signal } : {});
  },
  lxResolve: (token, quality) => request('/api/lx/resolve', { method: 'POST', body: JSON.stringify({ token, quality }) }),
  lxSaveToLibrary: (payload) => request('/api/lx/save-to-library', { method: 'POST', body: JSON.stringify(payload) }),

  // ── Cover Decoupling ────────────────────────────────────────────────────
  trackCoverCandidates: (id, payload = {}) =>
    request('/api/tracks/' + encodeURIComponent(id) + '/cover-candidates', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  setTrackCoverUrl: (id, payload = {}) =>
    request('/api/tracks/' + encodeURIComponent(id) + '/cover-url', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  // ── URL Audio Extraction ────────────────────────────────────────────────
  extractProbe: (url) =>
    request('/api/extract/probe', { method: 'POST', body: JSON.stringify({ url }) }),
  extractDownload: (payload = {}) =>
    request('/api/extract/download', { method: 'POST', body: JSON.stringify(payload) }),

  // ── Podcasts ────────────────────────────────────────────────────────────
  podcastSearch: (q) => request('/api/podcasts/search?q=' + encodeURIComponent(q)),
  podcasts: () => request('/api/podcasts'),
  subscribePodcast: (feedUrl) =>
    request('/api/podcasts', { method: 'POST', body: JSON.stringify({ feedUrl }) }),
  refreshAllPodcasts: () => request('/api/podcasts/refresh', { method: 'POST' }),
  importPodcastOpml: (content) =>
    request('/api/podcasts/opml/import', { method: 'POST', body: JSON.stringify({ content }) }),
  exportPodcastOpmlUrl: () => '/api/podcasts/opml/export',
  podcastLatestEpisodes: (filter = 'all', limit = 60) =>
    request('/api/podcasts/episodes/latest?filter=' + encodeURIComponent(filter) + '&limit=' + limit),
  podcastDetail: (id) => request('/api/podcasts/' + encodeURIComponent(id)),
  updatePodcast: (id, payload) =>
    request('/api/podcasts/' + encodeURIComponent(id), {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),
  deletePodcast: (id) =>
    request('/api/podcasts/' + encodeURIComponent(id), { method: 'DELETE' }),
  refreshPodcast: (id) =>
    request('/api/podcasts/' + encodeURIComponent(id) + '/refresh', { method: 'POST' }),
  podcastEpisode: (id) => request('/api/podcasts/episodes/' + encodeURIComponent(id)),
  saveEpisodeProgress: (id, payload) =>
    request('/api/podcasts/episodes/' + encodeURIComponent(id) + '/progress', {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  podcastEpisodeStreamUrl: (id) => '/api/podcasts/episodes/' + encodeURIComponent(id) + '/stream',
  downloadPodcastEpisode: (id) =>
    request('/api/podcasts/episodes/' + encodeURIComponent(id) + '/download', { method: 'POST' }),
  deletePodcastEpisodeDownload: (id) =>
    request('/api/podcasts/episodes/' + encodeURIComponent(id) + '/download', { method: 'DELETE' }),
  podcastEpisodeTranscript: (id) =>
    request('/api/podcasts/episodes/' + encodeURIComponent(id) + '/transcript'),
};
