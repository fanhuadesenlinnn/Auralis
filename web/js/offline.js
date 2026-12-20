import { api } from './api.js';
import { normalizeQualityId, toLocalStreamQuality } from './quality.js';

const OFFLINE_CACHE_NAME = 'openmusic-offline-v1';
const META_KEY = 'openmusic_offline_tracks_v1';
const QUOTA_KEY = 'openmusic_offline_quota_mb';
const CACHE_QUALITY_KEY = 'openmusic_offline_quality';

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

/**
 * OfflineCacheManager stores tracks & covers in the browser Cache Storage API
 * with quota enforcement, quality tracking, bulk caching, and cleanup helpers.
 */
export class OfflineCacheManager {
  constructor() {
    this.meta = this.loadMeta();
    this.downloading = new Set();
  }

  isSupported() {
    return typeof caches !== 'undefined';
  }

  getQuotaMB() {
    const v = Number(localStorage.getItem(QUOTA_KEY) || 500);
    return Number.isFinite(v) && v >= 50 ? v : 500;
  }

  setQuotaMB(mb) {
    const clean = Math.max(50, Math.min(10240, Math.round(Number(mb) || 500)));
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
    try {
      return JSON.parse(localStorage.getItem(META_KEY) || '{}');
    } catch {
      return {};
    }
  }

  saveMeta() {
    localStorage.setItem(META_KEY, JSON.stringify(this.meta));
    if (typeof window !== 'undefined') {
      window.dispatchEvent(new CustomEvent('auralis-offline-change'));
    }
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
    const entry = this.meta[trackId];
    const lyricsUrl = entry?.lyricsUrl || `/api/lyrics/${encodeURIComponent(trackId)}`;
    try {
      const cache = await caches.open(OFFLINE_CACHE_NAME);
      const matched = (await cache.match(lyricsUrl)) || (await cache.match(lyricsUrl, { ignoreSearch: true }));
      if (!matched) return null;
      return await matched.json();
    } catch {
      return null;
    }
  }

  async cacheTrack(track, quality = null, { signal } = {}) {
    if (!this.isSupported()) throw new Error('当前浏览器不支持 Cache Storage 离线缓存');
    if (!track || !track.id) throw new Error('无效的曲目信息');
    if (track.sourceType === 'lx') throw new Error('在线 LX 曲目请先保存到曲库后再离线缓存');
    if (signal?.aborted) {
      const abortErr = new Error('已取消离线缓存');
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
      const quotaErr = new Error(`超出离线缓存配额 (${this.getQuotaMB()} MB)，请先清理部分缓存或调大配额`);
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
      const audioRes = await fetch(streamUrl, fetchOpts);
      if (!audioRes.ok) throw new Error(`下载音频失败: HTTP ${audioRes.status}`);
      const blob = await audioRes.clone().blob();
      if (this.totalBytes() - existingSize + (blob.size || 0) > quotaBytes) {
        const quotaErr = new Error(`超出离线缓存配额 (${this.getQuotaMB()} MB)，请先清理部分缓存或调大配额`);
        quotaErr.name = 'QuotaExceededError';
        throw quotaErr;
      }
      await cache.put(streamUrl, audioRes);

      try {
        const coverRes = await fetch(coverUrl, fetchOpts);
        if (coverRes.ok) await cache.put(coverUrl, coverRes);
      } catch (err) {
        if (isAbortError(err)) throw err;
        // Cover caching is best-effort
      }

      let lyricsCached = false;
      try {
        const lrcRes = await fetch(lyricsUrl, fetchOpts);
        if (lrcRes.ok) {
          await cache.put(lyricsUrl, lrcRes);
          lyricsCached = true;
        }
      } catch (err) {
        if (isAbortError(err)) throw err;
        // Lyrics caching is best-effort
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
          error: '在线 LX 曲目不支持直接离线缓存',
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
        const message = err?.message || '离线缓存失败';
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
    const entry = this.meta[track.id];
    if (entry && this.willUseCache(track.id, quality)) {
      // Prefer direct /api/stream/... URL when the Service Worker is controlling the page
      // so the SW can serve HTTP 206 Range responses directly from Cache Storage without
      // loading entire FLAC files into JS RAM via blob().
      if (typeof navigator !== 'undefined' && navigator.serviceWorker && navigator.serviceWorker.controller) {
        return entry.streamUrl || api.streamUrl(track.id, toLocalStreamQuality(entry.quality || quality));
      }
      try {
        const cache = await caches.open(OFFLINE_CACHE_NAME);
        const matched = (await cache.match(entry.streamUrl)) || (await cache.match(entry.streamUrl, { ignoreSearch: true }));
        if (matched) {
          const blob = await matched.blob();
          return URL.createObjectURL(blob);
        }
      } catch {
        // Fallback to network
      }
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
