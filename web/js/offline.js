import { api } from './api.js';
import { normalizeQualityId, toLocalStreamQuality } from './quality.js';

export const OFFLINE_CACHE_NAME = 'openmusic-offline-v1';
export const AUTO_MEDIA_CACHE_NAME = 'auralis-media-cache-v1';
export const COVER_CACHE_NAME = 'auralis-cover-cache-v1';

const META_KEY = 'openmusic_offline_tracks_v1';
const QUOTA_KEY = 'openmusic_offline_quota_mb';
const CACHE_QUALITY_KEY = 'openmusic_offline_quality';

const AUTO_MEDIA_META_KEY = 'auralis_auto_media_cache_v1';
const AUTO_MEDIA_QUOTA_KEY = 'auralis_auto_media_quota_mb';
const AUTO_MEDIA_ENABLED_KEY = 'auralis_auto_media_enabled';

const COVER_META_KEY = 'auralis_cover_cache_v1';
const COVER_QUOTA_KEY = 'auralis_cover_quota_mb';

const QUALITY_RANK = {
  'opus-128': 1,
  'mp3-192': 2,
  'mp3-320': 3,
  original: 4,
};

function estimateDownloadBytes(track, quality) {
  const localQ = toLocalStreamQuality(quality);
  if (!localQ || localQ === 'original') {
    return track.size || 0;
  }
  const dur = Number(track.duration) || 0;
  if (dur > 0) {
    const bytesPerSec = localQ === 'opus-128' ? 16 * 1024
      : localQ === 'mp3-192' ? 24 * 1024
      : localQ === 'mp3-320' ? 40 * 1024
      : 32 * 1024;
    return Math.round(dur * bytesPerSec);
  }
  return Math.min(track.size || 6 * 1024 * 1024, 8 * 1024 * 1024);
}

function isAbortError(err) {
  return Boolean(err && (err.name === 'AbortError' || err.code === 20));
}

function isQuotaError(err) {
  if (!err) return false;
  if (err.name === 'QuotaExceededError' || err.code === 22 || err.code === 1014) return true;
  const msg = String(err.message || '');
  return msg.includes('配额') || /quota/i.test(msg);
}

function canonicalPathname(urlStr) {
  try {
    const u = new URL(urlStr, typeof window !== 'undefined' ? window.location.origin : 'http://localhost');
    return u.pathname;
  } catch {
    return String(urlStr || '').split('?')[0];
  }
}

/**
 * OfflineCacheManager manages three distinct client-side storage tiers:
 * 1. Offline Downloads (`openmusic-offline-v1`): user-initiated permanent offline tracks, never auto-evicted.
 * 2. Auto Playback Cache (`auralis-media-cache-v1`): played tracks & lyrics, bounded LRU ring cache.
 * 3. Cover Image Cache (`auralis-cover-cache-v1`): viewed covers & posters, bounded LRU ring cache.
 */
export class OfflineCacheManager {
  constructor() {
    this.meta = this.loadJSON(META_KEY);
    this.autoMediaMeta = this.loadJSON(AUTO_MEDIA_META_KEY);
    this.coverMeta = this.loadJSON(COVER_META_KEY);
    this.downloading = new Set();
    this._autoCacheTimer = null;
    this._autoCacheAbort = null;
    this._autoCacheInFlightId = null;
    this._coverSaveTimer = null;
    this._coverEvictPending = false;
    this._swListenerBound = false;
    this._bindServiceWorkerMessages();
  }

  isSupported() {
    return typeof caches !== 'undefined';
  }

  loadJSON(key) {
    try {
      const parsed = JSON.parse(localStorage.getItem(key) || '{}');
      return parsed && typeof parsed === 'object' ? parsed : {};
    } catch {
      return {};
    }
  }

  _dispatchChange() {
    if (typeof window !== 'undefined') {
      window.dispatchEvent(new CustomEvent('auralis-offline-change'));
    }
  }

  _bindServiceWorkerMessages() {
    if (this._swListenerBound) return;
    if (typeof navigator === 'undefined' || !navigator.serviceWorker) return;
    this._swListenerBound = true;
    navigator.serviceWorker.addEventListener('message', (event) => {
      const msg = event?.data;
      if (!msg || typeof msg !== 'object') return;
      if (msg.type === 'CACHE_COVER_PUT' && msg.key) {
        this._recordCoverEntry(msg.key, Number(msg.size) || 0);
      } else if (msg.type === 'CACHE_COVER_TOUCH' && msg.key) {
        this._touchCoverEntry(msg.key);
      } else if (msg.type === 'CACHE_MEDIA_TOUCH' && msg.url) {
        this._touchAutoMediaByUrl(msg.url);
      }
    });
  }

  // ==================== Offline Downloads (Permanent) ====================

  getQuotaMB() {
    const v = Number(localStorage.getItem(QUOTA_KEY) || 1024);
    return Number.isFinite(v) && v >= 50 ? v : 1024;
  }

  setQuotaMB(mb) {
    const clean = Math.max(50, Math.min(20480, Math.round(Number(mb) || 1024)));
    localStorage.setItem(QUOTA_KEY, String(clean));
    return clean;
  }

  getCacheQuality() {
    const raw = localStorage.getItem(CACHE_QUALITY_KEY);
    if (!raw) return '320k';
    return raw;
  }

  setCacheQuality(q) {
    const raw = String(q || '').trim();
    const clean = raw === '320k' || raw === '128k' || raw === 'original' || raw === 'mp3-320' || raw === 'opus-128' || raw === 'hires'
      ? raw
      : normalizeQualityId(raw || '320k');
    localStorage.setItem(CACHE_QUALITY_KEY, clean);
    return clean;
  }

  // ==================== Auto Media Cache (LRU) ====================

  isAutoMediaEnabled() {
    const raw = localStorage.getItem(AUTO_MEDIA_ENABLED_KEY);
    if (raw === null) return true;
    return raw !== 'false' && raw !== '0';
  }

  setAutoMediaEnabled(enabled) {
    const flag = Boolean(enabled);
    localStorage.setItem(AUTO_MEDIA_ENABLED_KEY, flag ? 'true' : 'false');
    if (!flag) this.cancelAutoCache();
    this._dispatchChange();
    return flag;
  }

  getAutoMediaQuotaMB() {
    const v = Number(localStorage.getItem(AUTO_MEDIA_QUOTA_KEY) || 1024);
    return Number.isFinite(v) && v >= 64 ? v : 1024;
  }

  setAutoMediaQuotaMB(mb) {
    const clean = Math.max(64, Math.min(10240, Math.round(Number(mb) || 1024)));
    localStorage.setItem(AUTO_MEDIA_QUOTA_KEY, String(clean));
    this.evictAutoMediaIfNeeded().catch(() => {});
    this._dispatchChange();
    return clean;
  }

  saveAutoMediaMeta() {
    try {
      localStorage.setItem(AUTO_MEDIA_META_KEY, JSON.stringify(this.autoMediaMeta));
    } catch {}
    this._dispatchChange();
  }

  autoMediaTotalBytes() {
    return Object.values(this.autoMediaMeta).reduce((acc, item) => acc + (Number(item?.size) || 0), 0);
  }

  getAutoMediaStats() {
    const entries = Object.values(this.autoMediaMeta);
    const bytes = entries.reduce((acc, item) => acc + (Number(item?.size) || 0), 0);
    const quotaMB = this.getAutoMediaQuotaMB();
    return {
      enabled: this.isAutoMediaEnabled(),
      count: entries.length,
      bytes,
      quotaMB,
      quotaBytes: quotaMB * 1024 * 1024,
    };
  }

  getAutoCachedMeta(trackId) {
    return this.autoMediaMeta[trackId] || null;
  }

  willUseAutoCache(trackId, quality = 'original') {
    const entry = this.autoMediaMeta[trackId];
    if (!entry || !this.isSupported()) return false;
    if (typeof navigator !== 'undefined' && navigator.onLine === false) return true;
    const cachedRank = QUALITY_RANK[toLocalStreamQuality(entry.quality || 'original')] || 4;
    const reqRank = QUALITY_RANK[toLocalStreamQuality(quality || 'original')] || 4;
    return cachedRank >= reqRank;
  }

  _touchAutoMediaByUrl(urlStr) {
    const targetPath = canonicalPathname(urlStr);
    let changed = false;
    const now = Date.now();
    for (const entry of Object.values(this.autoMediaMeta)) {
      if (!entry?.streamUrl) continue;
      if (entry.streamUrl === urlStr || canonicalPathname(entry.streamUrl) === targetPath) {
        if (now - (entry.lastAccessAt || 0) > 10000) {
          entry.lastAccessAt = now;
          changed = true;
        }
        break;
      }
    }
    if (changed) {
      try {
        localStorage.setItem(AUTO_MEDIA_META_KEY, JSON.stringify(this.autoMediaMeta));
      } catch {}
    }
  }

  touchAutoMedia(trackId) {
    const entry = this.autoMediaMeta[trackId];
    if (!entry) return;
    entry.lastAccessAt = Date.now();
    try {
      localStorage.setItem(AUTO_MEDIA_META_KEY, JSON.stringify(this.autoMediaMeta));
    } catch {}
  }

  cancelAutoCache() {
    if (this._autoCacheTimer) {
      clearTimeout(this._autoCacheTimer);
      this._autoCacheTimer = null;
    }
    if (this._autoCacheAbort) {
      try { this._autoCacheAbort.abort(); } catch {}
      this._autoCacheAbort = null;
    }
    this._autoCacheInFlightId = null;
  }

  /**
   * Schedules silent background caching of a played track after a brief delay
   * (3.5s) to avoid wasting bandwidth during rapid skipping.
   */
  scheduleAutoCacheTrack(track, quality = 'original', { delayMs = 3500 } = {}) {
    this.cancelAutoCache();
    if (!this.isAutoMediaEnabled() || !this.isSupported()) return;
    if (!track || !track.id || track.isPodcast || track.sourceType === 'lx') return;

    const q = toLocalStreamQuality(quality || 'original');
    // Already permanently downloaded at >= quality: no need to duplicate in auto cache.
    if (this.willUseCache(track.id, q)) return;

    const streamUrl = api.streamUrl(track.id, q);
    const existing = this.autoMediaMeta[track.id];
    if (existing && existing.streamUrl === streamUrl) {
      this.touchAutoMedia(track.id);
      return;
    }

    const quotaBytes = this.getAutoMediaQuotaMB() * 1024 * 1024;
    const estBytes = estimateDownloadBytes(track, q);
    if (estBytes > 0 && estBytes > quotaBytes) return;

    this._autoCacheTimer = setTimeout(() => {
      this._autoCacheTimer = null;
      this._runAutoCacheTrack(track, q, streamUrl).catch(() => {});
    }, Math.max(0, delayMs));
  }

  async _runAutoCacheTrack(track, localQ, streamUrl) {
    if (!this.isAutoMediaEnabled() || !this.isSupported()) return;
    if (this._autoCacheInFlightId === track.id) return;

    const controller = new AbortController();
    this._autoCacheAbort = controller;
    this._autoCacheInFlightId = track.id;

    try {
      const cache = await caches.open(AUTO_MEDIA_CACHE_NAME);
      const lyricsUrl = `/api/lyrics/${encodeURIComponent(track.id)}`;

      const audioRes = await fetch(streamUrl, { signal: controller.signal });
      if (!audioRes.ok || audioRes.status !== 200) return;

      const blob = await audioRes.clone().blob();
      const size = blob.size || estimateDownloadBytes(track, localQ) || 0;
      const quotaBytes = this.getAutoMediaQuotaMB() * 1024 * 1024;
      if (size <= 0 || size > quotaBytes) return;

      const prev = this.autoMediaMeta[track.id];
      if (prev && prev.streamUrl && prev.streamUrl !== streamUrl) {
        await cache.delete(prev.streamUrl).catch(() => {});
      }

      await cache.put(streamUrl, audioRes);

      // Best-effort lyrics auto-cache
      let lyricsCached = false;
      try {
        const lrcRes = await fetch(lyricsUrl, { signal: controller.signal });
        if (lrcRes.ok) {
          await cache.put(lyricsUrl, lrcRes);
          lyricsCached = true;
        }
      } catch (err) {
        if (isAbortError(err)) return;
      }

      const now = Date.now();
      this.autoMediaMeta[track.id] = {
        id: track.id,
        title: track.title || '未知曲目',
        artist: track.artist || '',
        quality: localQ,
        streamUrl,
        lyricsUrl,
        lyricsCached,
        size,
        cachedAt: now,
        lastAccessAt: now,
      };
      this.saveAutoMediaMeta();
      await this.evictAutoMediaIfNeeded(track.id);
    } catch (err) {
      if (!isAbortError(err)) {
        // Ignore transient network errors for background auto-cache
      }
    } finally {
      if (this._autoCacheAbort === controller) {
        this._autoCacheAbort = null;
      }
      if (this._autoCacheInFlightId === track.id) {
        this._autoCacheInFlightId = null;
      }
    }
  }

  async evictAutoMediaIfNeeded(keepTrackId = null) {
    if (!this.isSupported()) return 0;
    const quotaBytes = this.getAutoMediaQuotaMB() * 1024 * 1024;
    let total = this.autoMediaTotalBytes();
    if (total <= quotaBytes) return 0;

    const entries = Object.values(this.autoMediaMeta)
      .filter((e) => e && e.id !== keepTrackId)
      .sort((a, b) => (a.lastAccessAt || a.cachedAt || 0) - (b.lastAccessAt || b.cachedAt || 0));

    let cache = null;
    try {
      cache = await caches.open(AUTO_MEDIA_CACHE_NAME);
    } catch {
      return 0;
    }

    let evicted = 0;
    for (const item of entries) {
      if (total <= quotaBytes) break;
      if (item.streamUrl) await cache.delete(item.streamUrl).catch(() => {});
      if (item.lyricsUrl) await cache.delete(item.lyricsUrl).catch(() => {});
      total -= Number(item.size) || 0;
      delete this.autoMediaMeta[item.id];
      evicted += 1;
    }
    if (evicted > 0) this.saveAutoMediaMeta();
    return evicted;
  }

  async clearAutoMediaCache() {
    this.cancelAutoCache();
    if (this.isSupported()) {
      await caches.delete(AUTO_MEDIA_CACHE_NAME).catch(() => {});
    }
    this.autoMediaMeta = {};
    this.saveAutoMediaMeta();
  }

  // ==================== Cover Image Cache (LRU) ====================

  getCoverQuotaMB() {
    const v = Number(localStorage.getItem(COVER_QUOTA_KEY) || 200);
    return Number.isFinite(v) && v >= 32 ? v : 200;
  }

  setCoverQuotaMB(mb) {
    const clean = Math.max(32, Math.min(2048, Math.round(Number(mb) || 200)));
    localStorage.setItem(COVER_QUOTA_KEY, String(clean));
    this.evictCoverCacheIfNeeded().catch(() => {});
    this._dispatchChange();
    return clean;
  }

  _scheduleSaveCoverMeta() {
    if (this._coverSaveTimer) return;
    this._coverSaveTimer = setTimeout(() => {
      this._coverSaveTimer = null;
      try {
        localStorage.setItem(COVER_META_KEY, JSON.stringify(this.coverMeta));
      } catch {}
      this._dispatchChange();
    }, 600);
  }

  _recordCoverEntry(key, size) {
    const normKey = canonicalPathname(key);
    if (!normKey) return;
    const now = Date.now();
    const prev = this.coverMeta[normKey];
    const resolvedSize = size > 0 ? size : (prev?.size || 64 * 1024);
    this.coverMeta[normKey] = {
      key: normKey,
      size: resolvedSize,
      cachedAt: prev?.cachedAt || now,
      lastAccessAt: now,
    };
    this._scheduleSaveCoverMeta();
    if (!this._coverEvictPending) {
      this._coverEvictPending = true;
      setTimeout(() => {
        this._coverEvictPending = false;
        this.evictCoverCacheIfNeeded().catch(() => {});
      }, 1500);
    }
  }

  _touchCoverEntry(key) {
    const normKey = canonicalPathname(key);
    if (!normKey) return;
    const now = Date.now();
    const entry = this.coverMeta[normKey];
    if (entry) {
      if (now - (entry.lastAccessAt || 0) > 15000) {
        entry.lastAccessAt = now;
        this._scheduleSaveCoverMeta();
      }
    } else {
      this.coverMeta[normKey] = {
        key: normKey,
        size: 64 * 1024,
        cachedAt: now,
        lastAccessAt: now,
      };
      this._scheduleSaveCoverMeta();
    }
  }

  coverCacheTotalBytes() {
    return Object.values(this.coverMeta).reduce((acc, item) => acc + (Number(item?.size) || 0), 0);
  }

  getCoverCacheStats() {
    const entries = Object.values(this.coverMeta);
    const bytes = entries.reduce((acc, item) => acc + (Number(item?.size) || 0), 0);
    const quotaMB = this.getCoverQuotaMB();
    return {
      count: entries.length,
      bytes,
      quotaMB,
      quotaBytes: quotaMB * 1024 * 1024,
    };
  }

  async reconcileCoverCacheStats() {
    if (!this.isSupported()) return this.getCoverCacheStats();
    try {
      const cache = await caches.open(COVER_CACHE_NAME);
      const keys = await cache.keys();
      const liveSet = new Set();
      let changed = false;
      const now = Date.now();
      for (const req of keys) {
        const k = canonicalPathname(req.url);
        liveSet.add(k);
        if (!this.coverMeta[k]) {
          let size = 64 * 1024;
          try {
            const res = await cache.match(req);
            const cl = Number(res?.headers?.get('content-length') || 0);
            if (cl > 0) size = cl;
          } catch {}
          this.coverMeta[k] = { key: k, size, cachedAt: now, lastAccessAt: now };
          changed = true;
        }
      }
      for (const k of Object.keys(this.coverMeta)) {
        if (!liveSet.has(k)) {
          delete this.coverMeta[k];
          changed = true;
        }
      }
      if (changed) {
        try {
          localStorage.setItem(COVER_META_KEY, JSON.stringify(this.coverMeta));
        } catch {}
      }
    } catch {}
    return this.getCoverCacheStats();
  }

  async evictCoverCacheIfNeeded() {
    if (!this.isSupported()) return 0;
    const quotaBytes = this.getCoverQuotaMB() * 1024 * 1024;
    let total = this.coverCacheTotalBytes();
    if (total <= quotaBytes) return 0;

    const entries = Object.values(this.coverMeta)
      .filter(Boolean)
      .sort((a, b) => (a.lastAccessAt || a.cachedAt || 0) - (b.lastAccessAt || b.cachedAt || 0));

    let cache = null;
    try {
      cache = await caches.open(COVER_CACHE_NAME);
    } catch {
      return 0;
    }

    let evicted = 0;
    for (const item of entries) {
      if (total <= quotaBytes) break;
      await cache.delete(item.key, { ignoreSearch: true }).catch(() => {});
      total -= Number(item.size) || 0;
      delete this.coverMeta[item.key];
      evicted += 1;
    }
    if (evicted > 0) {
      try {
        localStorage.setItem(COVER_META_KEY, JSON.stringify(this.coverMeta));
      } catch {}
      this._dispatchChange();
    }
    return evicted;
  }

  async invalidateCover(trackId) {
    if (!trackId || !this.isSupported()) return;
    const coverPath = canonicalPathname(api.coverUrl(trackId));
    try {
      const coverCache = await caches.open(COVER_CACHE_NAME);
      await coverCache.delete(coverPath, { ignoreSearch: true });
    } catch {}
    if (this.coverMeta[coverPath]) {
      delete this.coverMeta[coverPath];
      try {
        localStorage.setItem(COVER_META_KEY, JSON.stringify(this.coverMeta));
      } catch {}
    }
  }

  async clearCoverCache() {
    if (this._coverSaveTimer) {
      clearTimeout(this._coverSaveTimer);
      this._coverSaveTimer = null;
    }
    if (this.isSupported()) {
      await caches.delete(COVER_CACHE_NAME).catch(() => {});
    }
    this.coverMeta = {};
    try {
      localStorage.setItem(COVER_META_KEY, '{}');
    } catch {}
    this._dispatchChange();
  }

  // ==================== Storage Estimate & Shared Helpers ====================

  async getStorageEstimate() {
    const localBytes = this.totalBytes();
    const quotaBytes = this.getQuotaMB() * 1024 * 1024;
    if (typeof navigator !== 'undefined' && navigator.storage && typeof navigator.storage.estimate === 'function') {
      try {
        const est = await navigator.storage.estimate();
        return {
          supported: true,
          usage: Number(est.usage) || 0,
          quota: Number(est.quota) || 0,
          localBytes,
          quotaBytes,
        };
      } catch {
        // Fall through to app-level estimate
      }
    }
    return {
      supported: false,
      usage: localBytes,
      quota: quotaBytes,
      localBytes,
      quotaBytes,
    };
  }

  loadMeta() {
    return this.loadJSON(META_KEY);
  }

  saveMeta() {
    localStorage.setItem(META_KEY, JSON.stringify(this.meta));
    this._dispatchChange();
  }

  listCached() {
    return Object.values(this.meta).sort((a, b) => (b.cachedAt || 0) - (a.cachedAt || 0));
  }

  isCached(trackId) {
    return Boolean(this.meta[trackId]);
  }

  getCachedMeta(trackId) {
    return this.meta[trackId] || null;
  }

  willUseCache(trackId, quality = 'original') {
    const entry = this.meta[trackId];
    if (!entry || !this.isSupported()) return false;
    if (typeof navigator !== 'undefined' && navigator.onLine === false) return true;
    const cachedRank = QUALITY_RANK[toLocalStreamQuality(entry.quality || 'original')] || 4;
    const reqRank = QUALITY_RANK[toLocalStreamQuality(quality || 'original')] || 4;
    return cachedRank >= reqRank;
  }

  totalBytes() {
    return Object.values(this.meta).reduce((acc, item) => acc + (item.size || 0), 0);
  }

  toTrack(entry) {
    if (!entry) return null;
    return {
      id: entry.id,
      title: entry.title || '未知曲目',
      artist: entry.artist || '未知艺人',
      artistId: entry.artistId || '',
      album: entry.album || '单曲',
      albumId: entry.albumId || '',
      duration: Number(entry.duration) || 0,
      suffix: entry.suffix || '',
      size: Number(entry.size) || 0,
      hasLyrics: Boolean(entry.hasLyrics || entry.lyricsCached),
      sourceType: 'local',
      offlineCached: true,
    };
  }

  async getCachedLyrics(trackId) {
    if (!this.isSupported() || !trackId) return null;
    const entry = this.meta[trackId] || this.autoMediaMeta[trackId];
    const lyricsUrl = entry?.lyricsUrl || `/api/lyrics/${encodeURIComponent(trackId)}`;
    for (const bucketName of [OFFLINE_CACHE_NAME, AUTO_MEDIA_CACHE_NAME]) {
      try {
        const cache = await caches.open(bucketName);
        const matched = (await cache.match(lyricsUrl)) || (await cache.match(lyricsUrl, { ignoreSearch: true }));
        if (matched) return await matched.json();
      } catch {}
    }
    return null;
  }

  async cacheTrack(track, quality = null, { signal } = {}) {
    if (!this.isSupported()) throw new Error('当前浏览器不支持 Cache Storage 离线下载');
    if (!track || !track.id) throw new Error('无效的曲目信息');
    if (track.sourceType === 'lx') throw new Error('在线曲目请先保存到曲库后再离线下载');
    if (signal?.aborted) {
      const abortErr = new Error('已取消离线下载');
      abortErr.name = 'AbortError';
      throw abortErr;
    }
    if (this.downloading.has(track.id)) return this.meta[track.id] || null;
    const targetQuality = quality || this.getCacheQuality();
    const q = toLocalStreamQuality(targetQuality);
    const quotaBytes = this.getQuotaMB() * 1024 * 1024;
    const existingSize = this.meta[track.id]?.size || 0;
    const estBytes = estimateDownloadBytes(track, q);
    if (this.totalBytes() - existingSize + estBytes > quotaBytes) {
      const quotaErr = new Error(`超出离线下载配额 (${this.getQuotaMB()} MB)，请先清理部分离线歌曲或调大配额`);
      quotaErr.name = 'QuotaExceededError';
      throw quotaErr;
    }

    if (typeof navigator !== 'undefined' && navigator.storage && typeof navigator.storage.persist === 'function') {
      navigator.storage.persist().catch(() => {});
    }

    this.downloading.add(track.id);
    try {
      const cache = await caches.open(OFFLINE_CACHE_NAME);
      const streamUrl = api.streamUrl(track.id, q);
      const coverUrl = api.coverUrl(track.id);
      const lyricsUrl = `/api/lyrics/${encodeURIComponent(track.id)}`;

      const prevEntry = this.meta[track.id];
      if (prevEntry && prevEntry.streamUrl && prevEntry.streamUrl !== streamUrl) {
        await cache.delete(prevEntry.streamUrl).catch(() => {});
      }

      const fetchOpts = signal ? { signal } : {};

      // Zero-traffic promote: reuse exact audio from auto media cache if already cached
      let audioRes = null;
      try {
        const autoCache = await caches.open(AUTO_MEDIA_CACHE_NAME);
        const existingAuto = await autoCache.match(streamUrl);
        if (existingAuto && existingAuto.ok) {
          audioRes = existingAuto.clone();
        }
      } catch {}

      if (!audioRes) {
        audioRes = await fetch(streamUrl, fetchOpts);
        if (!audioRes.ok) throw new Error(`下载音频失败: HTTP ${audioRes.status}`);
      }

      const blob = await audioRes.clone().blob();
      if (this.totalBytes() - existingSize + (blob.size || 0) > quotaBytes) {
        const quotaErr = new Error(`超出离线下载配额 (${this.getQuotaMB()} MB)，请先清理部分离线歌曲或调大配额`);
        quotaErr.name = 'QuotaExceededError';
        throw quotaErr;
      }
      await cache.put(streamUrl, audioRes);

      // Promote cover from cover cache if present, otherwise fetch
      try {
        const coverCache = await caches.open(COVER_CACHE_NAME);
        const existingCover = await coverCache.match(canonicalPathname(coverUrl), { ignoreSearch: true });
        if (existingCover && existingCover.ok) {
          await cache.put(coverUrl, existingCover.clone());
        } else {
          const coverRes = await fetch(coverUrl, fetchOpts);
          if (coverRes.ok) await cache.put(coverUrl, coverRes);
        }
      } catch (err) {
        if (isAbortError(err)) throw err;
      }

      let lyricsCached = false;
      try {
        const autoCache = await caches.open(AUTO_MEDIA_CACHE_NAME);
        const existingLrc = await autoCache.match(lyricsUrl);
        if (existingLrc && existingLrc.ok) {
          await cache.put(lyricsUrl, existingLrc.clone());
          lyricsCached = true;
        } else {
          const lrcRes = await fetch(lyricsUrl, fetchOpts);
          if (lrcRes.ok) {
            await cache.put(lyricsUrl, lrcRes);
            lyricsCached = true;
          }
        }
      } catch (err) {
        if (isAbortError(err)) throw err;
      }

      this.meta[track.id] = {
        id: track.id,
        title: track.title,
        artist: track.artist,
        artistId: track.artistId || '',
        album: track.album,
        albumId: track.albumId || '',
        duration: Number(track.duration) || 0,
        suffix: track.suffix || '',
        hasLyrics: Boolean(track.hasLyrics || lyricsCached),
        lyricsCached,
        quality: q,
        streamUrl,
        coverUrl,
        lyricsUrl,
        size: blob.size || estBytes || track.size || 0,
        cachedAt: Date.now(),
      };
      this.saveMeta();
      return this.meta[track.id];
    } finally {
      this.downloading.delete(track.id);
    }
  }

  /**
   * Bulk-caches an array of tracks (e.g. an Album or Playlist) with cancellation
   * and per-track progress/error/quota reporting.
   */
  async cacheTracks(tracks = [], { quality = null, onProgress, signal } = {}) {
    const list = Array.isArray(tracks) ? tracks.filter((t) => t && t.id) : [];
    const targetQuality = quality || this.getCacheQuality();
    const targetLocalQ = toLocalStreamQuality(targetQuality);
    const result = {
      total: list.length,
      completed: 0,
      cached: 0,
      skipped: 0,
      failed: 0,
      errors: [],
      aborted: false,
      quotaExceeded: false,
    };

    for (let i = 0; i < list.length; i += 1) {
      const track = list[i];
      if (signal?.aborted) {
        result.aborted = true;
        break;
      }
      if (track.sourceType === 'lx') {
        result.skipped += 1;
        result.completed += 1;
        onProgress?.({
          index: i,
          total: result.total,
          completed: result.completed,
          cached: result.cached,
          skipped: result.skipped,
          failed: result.failed,
          track,
          status: 'skipped',
          error: '在线曲目不支持直接离线下载',
        });
        continue;
      }
      const existing = this.meta[track.id];
      if (existing && toLocalStreamQuality(existing.quality || 'original') === targetLocalQ) {
        result.skipped += 1;
        result.completed += 1;
        onProgress?.({
          index: i,
          total: result.total,
          completed: result.completed,
          cached: result.cached,
          skipped: result.skipped,
          failed: result.failed,
          track,
          status: 'skipped',
          error: null,
        });
        continue;
      }

      onProgress?.({
        index: i,
        total: result.total,
        completed: result.completed,
        cached: result.cached,
        skipped: result.skipped,
        failed: result.failed,
        track,
        status: 'downloading',
        error: null,
      });

      try {
        await this.cacheTrack(track, targetQuality, { signal });
        result.cached += 1;
        result.completed += 1;
        onProgress?.({
          index: i,
          total: result.total,
          completed: result.completed,
          cached: result.cached,
          skipped: result.skipped,
          failed: result.failed,
          track,
          status: 'cached',
          error: null,
        });
      } catch (err) {
        if (isAbortError(err) || signal?.aborted) {
          result.aborted = true;
          break;
        }
        const message = err?.message || '离线下载失败';
        const quotaHit = isQuotaError(err);
        result.failed += 1;
        result.completed += 1;
        result.errors.push({
          trackId: track.id,
          title: track.title || track.id,
          message,
          quotaExceeded: quotaHit,
        });
        onProgress?.({
          index: i,
          total: result.total,
          completed: result.completed,
          cached: result.cached,
          skipped: result.skipped,
          failed: result.failed,
          track,
          status: 'error',
          error: message,
          quotaExceeded: quotaHit,
        });
        if (quotaHit) {
          result.quotaExceeded = true;
          break;
        }
      }
    }

    return result;
  }

  async resolvePlaybackUrl(track, quality = 'original') {
    const hasSW = typeof navigator !== 'undefined' && navigator.serviceWorker && navigator.serviceWorker.controller;

    // 1. Prefer permanent Offline Download bucket
    const entry = this.meta[track.id];
    if (entry && this.willUseCache(track.id, quality)) {
      if (hasSW) {
        return entry.streamUrl || api.streamUrl(track.id, toLocalStreamQuality(entry.quality || quality));
      }
      try {
        const cache = await caches.open(OFFLINE_CACHE_NAME);
        const matched = (await cache.match(entry.streamUrl)) || (await cache.match(entry.streamUrl, { ignoreSearch: true }));
        if (matched) {
          const blob = await matched.blob();
          return URL.createObjectURL(blob);
        }
      } catch {}
    }

    // 2. Fallback to Auto Media LRU Cache bucket
    const autoEntry = this.autoMediaMeta[track.id];
    if (autoEntry && this.willUseAutoCache(track.id, quality)) {
      this.touchAutoMedia(track.id);
      if (hasSW) {
        return autoEntry.streamUrl || api.streamUrl(track.id, toLocalStreamQuality(autoEntry.quality || quality));
      }
      try {
        const cache = await caches.open(AUTO_MEDIA_CACHE_NAME);
        const matched = (await cache.match(autoEntry.streamUrl)) || (await cache.match(autoEntry.streamUrl, { ignoreSearch: true }));
        if (matched) {
          const blob = await matched.blob();
          return URL.createObjectURL(blob);
        }
      } catch {}
    }

    return api.streamUrl(track.id, toLocalStreamQuality(quality));
  }

  async removeTrack(trackId) {
    const entry = this.meta[trackId];
    if (entry && this.isSupported()) {
      const cache = await caches.open(OFFLINE_CACHE_NAME);
      if (entry.streamUrl) await cache.delete(entry.streamUrl).catch(() => {});
      if (entry.coverUrl) await cache.delete(entry.coverUrl).catch(() => {});
      if (entry.lyricsUrl) await cache.delete(entry.lyricsUrl).catch(() => {});
    }
    delete this.meta[trackId];
    this.saveMeta();
  }

  async clearAll() {
    if (this.isSupported()) {
      await caches.delete(OFFLINE_CACHE_NAME);
    }
    this.meta = {};
    this.saveMeta();
  }
}
