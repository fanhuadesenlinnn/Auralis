import { api } from './api.js';
import { toLocalStreamQuality } from './quality.js';

const OFFLINE_CACHE_NAME = 'openmusic-offline-v1';
const META_KEY = 'openmusic_offline_tracks_v1';
const QUOTA_KEY = 'openmusic_offline_quota_mb';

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

/**
 * OfflineCacheManager stores tracks & covers in the browser Cache Storage API
 * with quota enforcement, quality tracking, download queue, and cleanup helpers.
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

  loadMeta() {
    try {
      return JSON.parse(localStorage.getItem(META_KEY) || '{}');
    } catch {
      return {};
    }
  }

  saveMeta() {
    localStorage.setItem(META_KEY, JSON.stringify(this.meta));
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

  async cacheTrack(track, quality = 'original') {
    if (!this.isSupported()) throw new Error('当前浏览器不支持 Cache Storage 离线缓存');
    if (this.downloading.has(track.id)) return;
    const q = toLocalStreamQuality(quality || 'original');
    const quotaBytes = this.getQuotaMB() * 1024 * 1024;
    const existingSize = this.meta[track.id]?.size || 0;
    const estBytes = estimateDownloadBytes(track, q);
    if (this.totalBytes() - existingSize + estBytes > quotaBytes) {
      throw new Error(`超出离线缓存配额 (${this.getQuotaMB()} MB)，请先清理部分缓存或调大配额`);
    }

    this.downloading.add(track.id);
    try {
      const cache = await caches.open(OFFLINE_CACHE_NAME);
      const streamUrl = api.streamUrl(track.id, q);
      const coverUrl = api.coverUrl(track.id);

      const prevEntry = this.meta[track.id];
      if (prevEntry && prevEntry.streamUrl && prevEntry.streamUrl !== streamUrl) {
        await cache.delete(prevEntry.streamUrl).catch(() => {});
      }

      const audioRes = await fetch(streamUrl);
      if (!audioRes.ok) throw new Error(`下载音频失败: HTTP ${audioRes.status}`);
      const blob = await audioRes.clone().blob();
      await cache.put(streamUrl, audioRes);

      try {
        const coverRes = await fetch(coverUrl);
        if (coverRes.ok) await cache.put(coverUrl, coverRes);
      } catch {
        // Cover caching is best-effort
      }

      this.meta[track.id] = {
        id: track.id,
        title: track.title,
        artist: track.artist,
        album: track.album,
        quality: q,
        streamUrl,
        coverUrl,
        size: blob.size || estBytes || track.size || 0,
        cachedAt: Date.now(),
      };
      this.saveMeta();
      return this.meta[track.id];
    } finally {
      this.downloading.delete(track.id);
    }
  }

  async resolvePlaybackUrl(track, quality = 'original') {
    const entry = this.meta[track.id];
    if (entry && this.willUseCache(track.id, quality)) {
      try {
        const cache = await caches.open(OFFLINE_CACHE_NAME);
        const matched = await cache.match(entry.streamUrl);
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
      await cache.delete(entry.streamUrl);
      await cache.delete(entry.coverUrl);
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
