// Unified audio quality model shared across Local, WebDAV, and LX online sources.

export const UNIFIED_QUALITY_OPTIONS = [
  {
    id: 'hires',
    short: 'Hi-Res',
    name: '母带 / Hi-Res',
    spec: '本地原盘直出 · 在线优先 Hi-Res / 24bit',
    hint: '发烧 / Wi-Fi',
    localParam: 'original',
    lxParam: 'hires',
    rank: 5,
  },
  {
    id: 'original',
    short: '无损',
    name: '无损品质',
    spec: 'FLAC 原盘 · 约 25–45 MB/首',
    hint: 'Wi-Fi 首选',
    localParam: 'original',
    lxParam: 'flac',
    rank: 4,
  },
  {
    id: 'mp3-320',
    short: '320k',
    name: '极高 320k',
    spec: '320 kbps · 约 9 MB/首',
    hint: '均衡推荐',
    localParam: 'mp3-320',
    lxParam: '320k',
    rank: 3,
  },
  {
    id: 'opus-128',
    short: '128k',
    name: '省流 128k',
    spec: '128 kbps · 约 3.5 MB/首',
    hint: '弱网 / 省流量',
    localParam: 'opus-128',
    lxParam: '128k',
    rank: 1,
  },
];

export const LX_QUALITY_ORDER = ['128k', '320k', 'flac', 'flac24bit', 'hires', 'atmos', 'master'];

const LX_RANK = {
  '128k': 1,
  '320k': 3,
  flac: 4,
  flac24bit: 5,
  hires: 5,
  atmos: 6,
  master: 6,
};

export function normalizeQualityId(q) {
  const s = String(q || '').toLowerCase();
  if (s === 'hires' || s === 'flac24bit' || s === 'master' || s === 'atmos') return 'hires';
  if (s === 'original' || s === 'raw' || s === 'flac' || s === 'lossless') return 'original';
  if (s === 'mp3-320' || s === '320k' || s === 'high') return 'mp3-320';
  if (s === 'mp3-192' || s === '192k') return 'mp3-320';
  if (s === 'opus-128' || s === '128k' || s === 'saver') return 'opus-128';
  return 'original';
}

export function getQualityOption(q) {
  const id = normalizeQualityId(q);
  return UNIFIED_QUALITY_OPTIONS.find((x) => x.id === id) || UNIFIED_QUALITY_OPTIONS[1];
}

export function formatUnifiedQuality(q) {
  return getQualityOption(q).name;
}

export function shortUnifiedQuality(q) {
  return getQualityOption(q).short;
}

/** Maps a unified quality ID to the Go backend /api/stream quality parameter. */
export function toLocalStreamQuality(q) {
  if (String(q || '').toLowerCase() === 'mp3-192') return 'mp3-192';
  return getQualityOption(q).localParam;
}

/** Maps a unified quality ID to the LX online source quality parameter. */
export function toLxQuality(q) {
  return getQualityOption(q).lxParam;
}

export function lxQualityLabel(q) {
  return (
    {
      '128k': '省流 128k',
      '320k': '极高 320k',
      flac: '无损 FLAC',
      flac24bit: '母带 24bit',
      hires: '母带 Hi-Res',
      atmos: '杜比全景声',
      master: '臻品母带',
    }[String(q || '').toLowerCase()] || String(q || '默认')
  );
}

export function lxQualityRank(q) {
  return LX_RANK[String(q || '').toLowerCase()] ?? 2;
}

export function isLxQualityDowngraded(requestedLxQ, actualLxQ) {
  if (!requestedLxQ || !actualLxQ) return false;
  return lxQualityRank(actualLxQ) < lxQualityRank(requestedLxQ);
}

export function pickClosestLxQuality(quals, preferredLxQ) {
  if (!Array.isArray(quals) || !quals.length) return preferredLxQ || '320k';
  if (quals.includes(preferredLxQ)) return preferredLxQ;
  const prefIdx = LX_QUALITY_ORDER.indexOf(preferredLxQ);
  if (prefIdx >= 0) {
    for (let i = prefIdx - 1; i >= 0; i--) {
      if (quals.includes(LX_QUALITY_ORDER[i])) return LX_QUALITY_ORDER[i];
    }
    for (let i = prefIdx + 1; i < LX_QUALITY_ORDER.length; i++) {
      if (quals.includes(LX_QUALITY_ORDER[i])) return LX_QUALITY_ORDER[i];
    }
  }
  return quals[0];
}

// Download downgrade confirmation policy: 'ask' (default) | 'auto'
const DOWNGRADE_POLICY_KEY = 'openmusic_download_downgrade_policy';
let sessionAutoDowngrade = false;

export function getDownloadDowngradePolicy() {
  return localStorage.getItem(DOWNGRADE_POLICY_KEY) === 'auto' ? 'auto' : 'ask';
}

export function setDownloadDowngradePolicy(policy) {
  const clean = policy === 'auto' ? 'auto' : 'ask';
  localStorage.setItem(DOWNGRADE_POLICY_KEY, clean);
  if (clean === 'ask') sessionAutoDowngrade = false;
}

export function shouldAutoAcceptDowngrade() {
  return sessionAutoDowngrade || getDownloadDowngradePolicy() === 'auto';
}

export function setSessionAutoAcceptDowngrade(flag) {
  sessionAutoDowngrade = !!flag;
}

// Download destination preference: save into writable private local library or browser download.
const DOWNLOAD_DEST_KEY = 'openmusic_download_destination';

export function getDownloadDestination() {
  const fallback = { mode: 'library', sourceId: '', subDir: '', organizeByArtistAlbum: false, saveLyrics: true };
  try {
    const raw = JSON.parse(localStorage.getItem(DOWNLOAD_DEST_KEY) || 'null');
    if (!raw || typeof raw !== 'object') return fallback;
    return {
      mode: raw.mode === 'browser' ? 'browser' : 'library',
      sourceId: typeof raw.sourceId === 'string' ? raw.sourceId : '',
      subDir: typeof raw.subDir === 'string' ? raw.subDir : '',
      organizeByArtistAlbum: Boolean(raw.organizeByArtistAlbum),
      saveLyrics: raw.saveLyrics !== false,
    };
  } catch {
    return fallback;
  }
}

export function setDownloadDestination(patch = {}) {
  const cur = getDownloadDestination();
  const next = {
    mode: patch.mode !== undefined ? (patch.mode === 'browser' ? 'browser' : 'library') : cur.mode,
    sourceId: patch.sourceId !== undefined ? String(patch.sourceId || '') : cur.sourceId,
    subDir: patch.subDir !== undefined ? String(patch.subDir || '').trim() : cur.subDir,
    organizeByArtistAlbum:
      patch.organizeByArtistAlbum !== undefined ? Boolean(patch.organizeByArtistAlbum) : cur.organizeByArtistAlbum,
    saveLyrics: patch.saveLyrics !== undefined ? Boolean(patch.saveLyrics) : cur.saveLyrics,
  };
  localStorage.setItem(DOWNLOAD_DEST_KEY, JSON.stringify(next));
  return next;
}
