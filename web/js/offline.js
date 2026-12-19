import { api } from './api.js';

const OFFLINE_CACHE_NAME = 'openmusic-offline-v1';
const META_KEY = 'openmusic_offline_tracks_v1';
const QUOTA_KEY = 'openmusic_offline_quota_mb';

/**
 * OfflineCacheManager stores tracks & covers in the browser Cache Storage API
 * with quota enforcement, download queue, and cleanup helpers.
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

  totalBytes() {
    return Object.values(this.meta).reduce((acc, item) => acc + (item.size || 0), 0);
  }

  async cacheTrack(track, quality = 'original') {
    if (!this.isSupported()) throw new Error('当前浏览器不支持 Cache Storage 离线缓存');
    if (this.downloading.has(track.id)) return;
    const quotaBytes = this.getQuotaMB() * 1024 * 1024;
    if (this.totalBytes() + (track.size || 0) > quotaBytes) {
      throw new Error(`超出离线缓存配额 (${this.getQuotaMB()} MB)，请先清理部分缓存或调大配额`);
    }

    this.downloading.add(track.id);
    try {
      const cache = await caches.open(OFFLINE_CACHE_NAME);
      const streamUrl = api.streamUrl(track.id, quality);
      const coverUrl = api.coverUrl(track.id);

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
        streamUrl,
        coverUrl,
        size: blob.size || track.size || 0,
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
    if (entry && this.isSupported()) {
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
    return api.streamUrl(track.id, quality);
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
