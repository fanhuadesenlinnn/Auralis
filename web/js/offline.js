import { api } from './api.js?v=30';
import { toLocalStreamQuality } from './quality.js?v=30';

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

      let lyricsCached = false;
      try {
        const lrcRes = await fetch(lyricsUrl);
        if (lrcRes.ok) {
          await cache.put(lyricsUrl, lrcRes);
          lyricsCached = true;
        }
      } catch {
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

  async resolvePlaybackUrl(track, quality = 'original') {
    const entry = this.meta[track.id];
    if (entry && this.willUseCache(track.id, quality)) {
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
