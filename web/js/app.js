import { api } from './api.js';
import { applyAmbientColor, applyAmbientColors, extractCoverColor, extractCoverPalette } from './color.js';
import { ConnectClient } from './connect.js';
import { buildLyricsModel, computeEntryProgress, findActiveLyricIndex, formatTime, parsePlainLyrics } from './lrc.js';
import { OfflineCacheManager } from './offline.js';
import { EQ_BANDS, EQ_PRESETS, Player } from './player.js';
import { bindLxSettingsEvents, buildLxSettingsHtml, lxHitToTrack, mountLxSearch } from './lx.js';
import { openCoverPickerModal } from './cover_picker.js';
import { episodeToTrack, renderPodcastsHome, renderPodcastShowDetail, renderPodcastInfoPanel } from './podcasts.js';
import {
  formatUnifiedQuality,
  getDownloadDestination,
  getDownloadDowngradePolicy,
  isLxQualityDowngraded,
  lxQualityLabel,
  normalizeQualityId,
  setDownloadDestination,
  setDownloadDowngradePolicy,
  setSessionAutoAcceptDowngrade,
  shortUnifiedQuality,
  shouldAutoAcceptDowngrade,
  toLocalStreamQuality,
  toLxQuality,
  UNIFIED_QUALITY_OPTIONS,
} from './quality.js';

const offline = new OfflineCacheManager();

const COVER_FALLBACK_URI =
  'data:image/svg+xml;charset=utf-8,' +
  encodeURIComponent(
    '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 200 200">' +
      '<defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="1">' +
      '<stop offset="0%" stop-color="#2a2a32"/><stop offset="100%" stop-color="#18181d"/>' +
      '</linearGradient></defs>' +
      '<rect width="200" height="200" fill="url(#g)"/>' +
      '<path fill="#ffffff" fill-opacity="0.28" d="M124 48v68.2a22 22 0 1 0 12 19.8V74h22V48h-34z"/>' +
      '</svg>'
  );

const SVG_ICONS = {
  play: 'M8 5v14l11-7z',
  playNext: 'M4 6h12v2H4V6zm0 5h12v2H4v-2zm0 5h8v2H4v-2zm11 0v-4l5 3-5 3z',
  queue: 'M3 13h2v-2H3v2zm0 4h2v-2H3v2zm0-8h2V7H3v2zm4 4h14v-2H7v2zm0 4h14v-2H7v2zM7 7v2h14V7H7z',
  heart: 'M16.5 3c-1.74 0-3.41.81-4.5 2.09C10.91 3.81 9.24 3 7.5 3 4.42 3 2 5.42 2 8.5c0 3.78 3.4 6.86 8.55 11.54L12 21.35l1.45-1.32C18.6 15.36 22 12.28 22 8.5 22 5.42 19.58 3 16.5 3zm-4.4 15.55-.1.1-.1-.1C7.14 14.24 4 11.39 4 8.5 4 6.5 5.5 5 7.5 5c1.54 0 3.04.99 3.57 2.36h1.87C13.46 5.99 14.96 5 16.5 5c2 0 3.5 1.5 3.5 3.5 0 2.89-3.14 5.74-7.9 10.05z',
  heartFill: 'M12 21.35l-1.45-1.32C5.4 15.36 2 12.28 2 8.5 2 5.42 4.42 3 7.5 3c1.74 0 3.41.81 4.5 2.09C13.09 3.81 14.76 3 16.5 3 19.58 3 22 5.42 22 8.5c0 3.78-3.4 6.86-8.55 11.54L12 21.35z',
  more: 'M6 10a2 2 0 1 0 0 4 2 2 0 0 0 0-4zm6 0a2 2 0 1 0 0 4 2 2 0 0 0 0-4zm6 0a2 2 0 1 0 0 4 2 2 0 0 0 0-4z',
  download: 'M19 9h-4V3H9v6H5l7 7 7-7zM5 18v2h14v-2H5z',
  cache: 'M19.35 10.04A7.49 7.49 0 0 0 12 4C9.11 4 6.6 5.64 5.35 8.04A5.994 5.994 0 0 0 0 14c0 3.31 2.69 6 6 6h13c2.76 0 5-2.24 5-5 0-2.64-2.05-4.78-4.65-4.96zM17 13l-5 5-5-5h3V9h4v4h3z',
  check: 'M9 16.17 4.83 12l-1.42 1.41L9 19 21 7l-1.41-1.41z',
  close: 'M19 6.41 17.59 5 12 10.59 6.41 5 5 6.41 10.59 12 5 17.59 6.41 19 12 13.41 17.59 19 19 17.59 13.41 12z',
  search: 'M15.5 14h-.79l-.28-.27A6.47 6.47 0 0 0 16 9.5 6.5 6.5 0 1 0 9.5 16c1.61 0 3.09-.59 4.23-1.57l.27.28v.79l5 4.99L20.49 19l-4.99-5zm-6 0C7.01 14 5 11.99 5 9.5S7.01 5 9.5 5 14 7.01 14 9.5 11.99 14 9.5 14z',
  album: 'M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20zm0 14.5a4.5 4.5 0 1 1 0-9 4.5 4.5 0 0 1 0 9zm0-5.5a1 1 0 1 0 0 2 1 1 0 0 0 0-2z',
  artist: 'M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8zm0 2c-3.33 0-10 1.67-10 5v2h20v-2c0-3.33-6.67-5-10-5z',
  plus: 'M19 13h-6v6h-2v-6H5v-2h6V5h2v6h6v2z',
  minus: 'M19 13H5v-2h14v2z',
  shuffle: 'M10.59 9.17 5.41 4 4 5.41l5.17 5.17 1.42-1.41zM14.5 4l2.04 2.04L4 18.59 5.41 20 17.96 7.46 20 9.5V4h-5.5zm.33 9.41-1.41 1.41 3.13 3.13L14.5 20H20v-5.5l-2.04 2.04-3.13-3.13z',
  music: 'M12 3v10.55A4 4 0 1 0 14 17V7h4V3h-6z',
  alert: 'M12 2C6.48 2 2 6.48 2 12s4.48 10 10 10 10-4.48 10-10S17.52 2 12 2zm1 15h-2v-2h2v2zm0-4h-2V7h2v6z',
  clock: 'M11.99 2C6.47 2 2 6.48 2 12s4.47 10 9.99 10C17.52 22 22 17.52 22 12S17.52 2 11.99 2zM12 20c-4.42 0-8-3.58-8-8s3.58-8 8-8 8 3.58 8 8-3.58 8-8 8zm.5-13H11v6l5.25 3.15.75-1.23-4.5-2.67z',
  sparkles: 'M12 2l2.4 7.2L22 12l-7.6 2.8L12 22l-2.4-7.2L2 12l7.6-2.8z',
  edit: 'M3 17.25V21h3.75L17.81 9.94l-3.75-3.75L3 17.25zM20.71 7.04a1 1 0 0 0 0-1.41l-2.34-2.34a1 1 0 0 0-1.41 0l-1.83 1.83 3.75 3.75 1.83-1.83z',
  trash: 'M6 19c0 1.1.9 2 2 2h8c1.1 0 2-.9 2-2V7H6v12zM19 4h-3.5l-1-1h-5l-1 1H5v2h14V4z',
  radio: 'M3.24 6.15C2.51 6.43 2 7.17 2 8v12a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2V8c0-1.1-.9-2-2-2H8.3l8.26-3.34L15.88 1 3.24 6.15zM7 20a3 3 0 1 1 0-6 3 3 0 0 1 0 6zm13-8h-2v-2h-2v2H4V8h16v4z',
  chart: 'M5 9.2h3V19H5V9.2zM10.6 5h2.8v14h-2.8V5zm5.6 8H19v6h-2.8v-6z',
  upload: 'M9 16h6v-6h4l-7-7-7 7h4v6zm-4 2h14v2H5v-2z',
  backup: 'M19 12v7H5v-7H3v7c0 1.1.9 2 2 2h14c1.1 0 2-.9 2-2v-7h-2zm-6 .67l2.59-2.58L17 11.5l-5 5-5-5 1.41-1.41L11 12.67V3h2v9.67z',
  lock: 'M18 8h-1V6c0-2.76-2.24-5-5-5S7 3.24 7 6v2H6c-1.1 0-2 .9-2 2v10c0 1.1.9 2 2 2h12c1.1 0 2-.9 2-2V10c0-1.1-.9-2-2-2zm-6 9c-1.1 0-2-.9-2-2s.9-2 2-2 2 .9 2 2-.9 2-2 2zm3.1-9H8.9V6c0-1.71 1.39-3.1 3.1-3.1s3.1 1.39 3.1 3.1v2z',
  unlock: 'M12 17c1.1 0 2-.9 2-2s-.9-2-2-2-2 .9-2 2 .9 2 2 2zm6-9h-1V6c0-2.76-2.24-5-5-5-2.28 0-4.27 1.54-4.84 3.75-.14.54.18 1.08.72 1.22.53.14 1.08-.18 1.22-.72C9.44 3.93 10.63 3 12 3c1.65 0 3 1.35 3 3v2H6c-1.1 0-2 .9-2 2v10c0 1.1.9 2 2 2h12c1.1 0 2-.9 2-2V10c0-1.1-.9-2-2-2zm0 12H6V10h12v10z',
  waveform: 'M3 12h2v4H3v-4zm4-4h2v12H7V8zm4-4h2v16h-2V4zm4 6h2v8h-2v-8zm4 2h2v4h-2v-4z',
  undo: 'M12.5 8c-2.65 0-5.05.99-6.9 2.6L2 7v9h9l-3.62-3.62c1.39-1.16 3.16-1.88 5.12-1.88 3.54 0 6.55 2.31 7.6 5.5l2.37-.78C21.08 11.03 17.15 8 12.5 8z',
};

function icon(name, size = 15) {
  const d = SVG_ICONS[name] || SVG_ICONS.music;
  return `<svg class="svg-icon" viewBox="0 0 24 24" width="${size}" height="${size}" aria-hidden="true"><path d="${d}"/></svg>`;
}

function shuffleArray(items) {
  const arr = [...(items || [])];
  for (let i = arr.length - 1; i > 0; i--) {
    const j = Math.floor(Math.random() * (i + 1));
    [arr[i], arr[j]] = [arr[j], arr[i]];
  }
  return arr;
}

function isAdminUser() {
  return !state.auth?.enabled || state.auth?.user?.role === 'admin';
}

function isPodcastsEnabled() {
  return false;
}

function syncPodcastsVisibility() {
  const show = isPodcastsEnabled();
  document.querySelectorAll('[data-view="podcasts"]').forEach((el) => {
    el.classList.toggle('hidden', !show);
  });
}

function setPodcastsEnabled(enabled) {
  const flag = Boolean(enabled);
  localStorage.setItem('auralis_podcasts_enabled', flag ? '1' : '0');
  syncPodcastsVisibility();
  if (!flag && (state.view === 'podcasts' || state.view === 'podcast')) {
    navigate('home');
  }
  return flag;
}

function loadSearchHistory() {
  try {
    const arr = JSON.parse(localStorage.getItem('openmusic_search_history') || '[]');
    return Array.isArray(arr) ? arr.slice(0, 8) : [];
  } catch {
    return [];
  }
}

function saveSearchHistory(query) {
  const q = String(query || '').trim();
  if (!q) return;
  const next = [q, ...state.searchHistory.filter((item) => item !== q)].slice(0, 8);
  state.searchHistory = next;
  localStorage.setItem('openmusic_search_history', JSON.stringify(next));
}

function clearSearchHistory() {
  state.searchHistory = [];
  localStorage.removeItem('openmusic_search_history');
}

function removeSearchHistoryItem(query) {
  const next = state.searchHistory.filter((item) => item !== query);
  state.searchHistory = next;
  localStorage.setItem('openmusic_search_history', JSON.stringify(next));
}

function highlightQuery(text, query) {
  const raw = String(text ?? '');
  const tokens = String(query || '')
    .trim()
    .split(/\s+/)
    .filter((t) => t.length >= 1)
    .slice(0, 6);
  if (!tokens.length) return escapeHtml(raw);
  const escaped = [...tokens]
    .sort((a, b) => b.length - a.length)
    .map((t) => t.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
  const re = new RegExp(`(${escaped.join('|')})`, 'gi');
  return raw
    .split(re)
    .map((part, idx) => (idx % 2 === 1 ? `<mark class="search-hl">${escapeHtml(part)}</mark>` : escapeHtml(part)))
    .join('');
}

function playSingleSearchTrack(track) {
  if (!track) return;
  if (Array.isArray(player.queue) && player.queue.length > 1 && player.currentTrack()) {
    player.playNext(track);
    player.next();
    showToast(`正在插播「${track.title}」，原有队列已保留`, 'success');
  } else {
    player.playQueue([track], 0);
  }
}

const state = {
  view: 'home',
  homeFilter: 'all', // all | smart | albums | tracks | starred
  search: '',
  searchHistory: loadSearchHistory(),
  searchTab: 'all',
  searchCache: null,
  searchAbort: null,
  searchFacet: { genre: '', lossless: false },
  searchComposing: false,
  history: [], // { view, params, scrollTop }
  historyIdx: -1,
  sidebarCollapsed: false,
  sidebarFilter: '',
  selectedTrackIds: new Set(),
  lastSelectedIdx: -1,
  currentTrackList: [],
  stickyPlayAction: null,
  stageOpen: false,
  stagePane: 'lyrics',
  stageMobileTab: 'cover',
  _stagePushedHistory: false,
  _ignoringStagePop: false,
  currentViewTitle: '现在就听',
  navSeq: 0,
  cmdSeq: 0,
  lyricsSeq: 0,
  ambientSeq: 0,
  _lastAmbientCoverUrl: '',
  dynamicSeq: 0,
  dynamicSourceRgb: null,
  dynamicExtracted: null,
  dynamicPalette: null,
  lastFocusedEl: null,
  cmdOpen: false,
  cmdItems: [],
  cmdActiveIdx: 0,
  playlists: [],
  smartPlaylists: [],
  starredIds: new Set(),
  starredCanonicalKeys: new Set(),
  connectDevices: [],
  connectOnline: false,
  lyrics: { synced: false, raw: '', lines: [], source: '' },
  lyricsModel: { entries: [], hasTranslations: false, hasKaraoke: false },
  activeLyricIdx: -1,
  lyricsFontScale: localStorage.getItem('openmusic_lyrics_size') || 'md',
  lyricsShowTranslation: localStorage.getItem('openmusic_lyrics_trans') !== '0',
  lyricsConvertSimp: localStorage.getItem('openmusic-lyrics-simp') !== '0',
  lyricsFocusMode: localStorage.getItem('openmusic_lyrics_focus') === '1',
  lyricsOffsets: (() => {
    try {
      const parsed = JSON.parse(localStorage.getItem('openmusic_lyrics_offsets') || '{}');
      return parsed && typeof parsed === 'object' ? parsed : {};
    } catch {
      return {};
    }
  })(),
  stageManualScrollUntil: 0,
  drawerManualScrollUntil: 0,
  lyricsRafId: 0,
  drawerTab: 'now',
  drawerPinnedByUser: localStorage.getItem('openmusic-now-playing-view') !== '0',
  nowArtistCache: new Map(),
  nowArtistSeq: 0,
  isSeeking: false,
  homeHeroIdx: 0,
  settingsTab: null,
  tracksCache: [],
  tracksTotal: 0,
  queueHistoryOpen: false,
  statsRange: '30d',
  remoteState: null,
  remoteBannerDismissedKey: '',
  downloadJobs: [],
  downloadSummary: null,
  downloadPollTimer: null,
  dlQueueFilter: 'all',
  dlQueueExpanded: false,
  localLibraryIndex: null,
  localLibraryIndexPromise: null,
  maintScopeSelection: null,
  scanPollTimer: null,
  bulkCacheAbort: null,
  avatarCacheBust: 0,
  upgradeBackupsByTrack: new Map(),
  upgradeBackupsData: null,
  ugBackupsCollapsed: false,
  _refreshSettingsBackups: null,
};

const $ = (id) => document.getElementById(id);

const els = {
  appShell: $('appShell'),
  sidebar: $('sidebar'),
  sidebarCollapseBtn: $('sidebarCollapseBtn'),
  sidebarFilterToggleBtn: $('sidebarFilterToggleBtn'),
  sidebarLibFilterWrap: $('sidebarLibFilterWrap'),
  sidebarLibFilter: $('sidebarLibFilter'),
  topbar: $('topbar'),
  stickyPlayBtn: $('stickyPlayBtn'),
  scanStatusPill: $('scanStatusPill'),
  scanStatusText: $('scanStatusText'),
  downloadQueueBtn: $('downloadQueueBtn'),
  downloadQueueBadge: $('downloadQueueBadge'),
  downloadQueuePopover: $('downloadQueuePopover'),
  remoteControlBanner: $('remoteControlBanner'),
  userMenuBtn: $('userMenuBtn'),
  userAvatarImg: $('userAvatarImg'),
  userAvatarFallback: $('userAvatarFallback'),
  userMenuPopover: $('userMenuPopover'),
  menuSettingsBtn: $('menuSettingsBtn'),
  menuAccentCurrentName: $('menuAccentCurrentName'),
  menuThemeCurrentName: $('menuThemeCurrentName'),
  menuShortcutsBtn: $('menuShortcutsBtn'),
  menuOnboardingBtn: $('menuOnboardingBtn'),
  menuUserInfo: $('menuUserInfo'),
  menuLogoutSep: $('menuLogoutSep'),
  menuLogoutBtn: $('menuLogoutBtn'),
  authGate: $('authGate'),
  authLoginForm: $('authLoginForm'),
  authUsername: $('authUsername'),
  authPassword: $('authPassword'),
  authError: $('authError'),
  authSubmitBtn: $('authSubmitBtn'),
  nowPlayingViewBtn: $('nowPlayingViewBtn'),
  offlineNavItem: $('offlineNavItem'),
  offlineNavBadge: $('offlineNavBadge'),
  offlineBanner: $('offlineBanner'),
  offlineBannerText: $('offlineBannerText'),
  offlineBannerLibBtn: $('offlineBannerLibBtn'),
  offlineBannerRetryBtn: $('offlineBannerRetryBtn'),
  mainScroll: $('mainScroll'),
  navBackBtn: $('navBackBtn'),
  navForwardBtn: $('navForwardBtn'),
  contextSheetBackdrop: $('contextSheetBackdrop'),
  contextMenu: $('contextMenu'),
  batchActionBar: $('batchActionBar'),
  batchCountLabel: $('batchCountLabel'),
  batchPlayNextBtn: $('batchPlayNextBtn'),
  batchAddQueueBtn: $('batchAddQueueBtn'),
  batchAddPlBtn: $('batchAddPlBtn'),
  batchCacheBtn: $('batchCacheBtn'),
  batchClearBtn: $('batchClearBtn'),
  cmdPaletteBackdrop: $('cmdPaletteBackdrop'),
  cmdPaletteInput: $('cmdPaletteInput'),
  cmdPaletteList: $('cmdPaletteList'),
  stageOverlay: $('stageOverlay'),
  stageBgLayerA: $('stageBgLayerA'),
  stageBgLayerB: $('stageBgLayerB'),
  stageDragHandle: $('stageDragHandle'),
  stageCloseBtn: $('stageCloseBtn'),
  stageCover: $('stageCover'),
  stageTitle: $('stageTitle'),
  stageSub: $('stageSub'),
  stageStarBtn: $('stageStarBtn'),
  stageCurrentTime: $('stageCurrentTime'),
  stageSeekBar: $('stageSeekBar'),
  stageDurationTime: $('stageDurationTime'),
  stageQualityPill: $('stageQualityPill'),
  stageShuffleBtn: $('stageShuffleBtn'),
  stagePrevBtn: $('stagePrevBtn'),
  stagePlayBtn: $('stagePlayBtn'),
  stagePlayIcon: $('stagePlayIcon'),
  stageNextBtn: $('stageNextBtn'),
  stageRepeatBtn: $('stageRepeatBtn'),
  stageMuteBtn: $('stageMuteBtn'),
  stageVolumeBar: $('stageVolumeBar'),
  stageLyricsTabBtn: $('stageLyricsTabBtn'),
  stageQueueTabBtn: $('stageQueueTabBtn'),
  stageSpeedBtn: $('stageSpeedBtn'),
  stageSleepBtn: $('stageSleepBtn'),
  stageConnectBtn: $('stageConnectBtn'),
  stageLyricsWrap: $('stageLyricsWrap'),
  stageLyricsToolbar: $('stageLyricsToolbar'),
  stageOffsetMinusBtn: $('stageOffsetMinusBtn'),
  stageOffsetResetBtn: $('stageOffsetResetBtn'),
  stageOffsetPlusBtn: $('stageOffsetPlusBtn'),
  stageFontSizeBtn: $('stageFontSizeBtn'),
  stageSimpToggleBtn: $('stageSimpToggleBtn'),
  stageTransToggleBtn: $('stageTransToggleBtn'),
  stageFocusToggleBtn: $('stageFocusToggleBtn'),
  stageEditLyricsBtn: $('stageEditLyricsBtn'),
  stageRefetchLyricsBtn: $('stageRefetchLyricsBtn'),
  stageReturnNowBtn: $('stageReturnNowBtn'),
  stageLyrics: $('stageLyrics'),
  stageQueue: $('stageQueue'),
  viewTitle: $('viewTitle'),
  topbarCompactTitle: $('topbarCompactTitle'),
  pageLargeHeader: $('pageLargeHeader'),
  viewContainer: $('viewContainer'),
  sidebarPlaylists: $('sidebarPlaylists'),
  globalSearch: $('globalSearch'),
  mobileSearchInput: $('mobileSearchInput'),
  sidebarImportPlBtn: $('sidebarImportPlBtn'),
  newPlaylistBtn: $('newPlaylistBtn'),
  toast: $('toast'),
  sideDrawer: $('sideDrawer'),
  closeDrawerBtn: $('closeDrawerBtn'),
  drawerNow: $('drawerNow'),
  drawerLyrics: $('drawerLyrics'),
  drawerQueue: $('drawerQueue'),
  playerBar: $('playerBar'),
  playerIdleShuffleBtn: $('playerIdleShuffleBtn'),
  playerCoverWrap: $('playerCoverWrap'),
  playerCover: $('playerCover'),
  playerTitle: $('playerTitle'),
  playerQualityChip: $('playerQualityChip'),
  playerArtist: $('playerArtist'),
  playerStarBtn: $('playerStarBtn'),
  shuffleBtn: $('shuffleBtn'),
  prevBtn: $('prevBtn'),
  skipBack15Btn: $('skipBack15Btn'),
  playPauseBtn: $('playPauseBtn'),
  playIcon: $('playIcon'),
  skipFwd30Btn: $('skipFwd30Btn'),
  nextBtn: $('nextBtn'),
  repeatBtn: $('repeatBtn'),
  currentTime: $('currentTime'),
  durationTime: $('durationTime'),
  seekBarWrap: $('seekBarWrap'),
  seekBar: $('seekBar'),
  seekTooltip: $('seekTooltip'),
  volumeWrap: $('volumeWrap'),
  volumeBar: $('volumeBar'),
  muteBtn: $('muteBtn'),
  qualityBadgeBtn: $('qualityBadgeBtn'),
  qualityPopover: $('qualityPopover'),
  audioEqBtn: $('audioEqBtn'),
  audioEqBadge: $('audioEqBadge'),
  audioEqPopover: $('audioEqPopover'),
  sleepTimerBtn: $('sleepTimerBtn'),
  sleepTimerBadge: $('sleepTimerBadge'),
  sleepPopover: $('sleepPopover'),
  lyricsToggleBtn: $('lyricsToggleBtn'),
  queueToggleBtn: $('queueToggleBtn'),
  connectToggleBtn: $('connectToggleBtn'),
  connectPopover: $('connectPopover'),
  connectPopoverList: $('connectPopoverList'),
  connectStatusDot: $('connectStatusDot'),
  modalBackdrop: $('modalBackdrop'),
  modalCard: $('modalCard'),
};

let lastPublishAt = 0;
let lastSessionSaveAt = 0;
let suppressConnectPublish = false;
let _lastPodProgressSaveAt = 0;
let _activePodcastTrack = null;
let _lastPodPosSec = 0;
let _lastPodDurSec = 0;
let _podcastLyricsCtrl = null;
let _podcastNowCtrl = null;

function syncPodcastControls(track = player.currentTrack()) {
  const isPod = Boolean(track?.isPodcast);
  els.skipBack15Btn?.classList.toggle('hidden', !isPod);
  els.skipFwd30Btn?.classList.toggle('hidden', !isPod);
}

function savePodcastProgress(track, positionSec, durationSec, { force = false, completed = false } = {}) {
  if (!track || !track.isPodcast || !track.episodeId) return;
  const now = Date.now();
  if (!force && !completed && now - _lastPodProgressSaveAt < 10000) return;
  const pos = Math.max(0, Math.round(Number(positionSec) || 0));
  const dur = Math.max(0, Math.round(Number(durationSec) || Number(track.duration) || 0));
  if (!completed && pos <= 0 && !force) return;
  _lastPodProgressSaveAt = now;
  const isDone = Boolean(completed || (dur > 0 && pos >= dur * 0.95));
  api.saveEpisodeProgress(track.episodeId, {
    positionSec: isDone && dur > 0 ? dur : pos,
    duration: dur,
    completed: isDone,
  }).catch(() => {});
}

function playPodcastEpisode(ep, show = null) {
  if (!ep || !ep.id) return;
  const tr = episodeToTrack(ep, show);
  const startPositionSec = ep.completed ? 0 : (Number(ep.positionSec) || 0);
  player.playQueue([tr], 0, { startPositionSec });
}

function podcastHelpers() {
  return {
    setViewHtml,
    setViewTitle,
    isAdmin: isAdminUser(),
    openModal,
    closeModal,
    toast: showToast,
    onPlayEpisode: (ep, show) => playPodcastEpisode(ep, show),
    onOpenShow: (podcastId) => navigate('podcast', { id: podcastId }),
    onBackToPodcasts: () => navigate('podcasts'),
    formatTime,
  };
}

function withCoverBust(url, bust = Date.now()) {
  if (!url || url.startsWith('data:')) return url;
  try {
    const u = new URL(url, window.location.origin);
    u.searchParams.set('t', String(bust));
    return `${u.pathname}${u.search}`;
  } catch {
    return `${url}${url.includes('?') ? '&' : '?'}t=${bust}`;
  }
}

function refreshTrackCoverInUI(trackId, res = null) {
  if (!trackId) return;
  offline.invalidateCover(trackId).catch(() => {});
  const bust = Date.now();
  const basePath = api.coverUrl(trackId);
  const bustAllAlbum = Number(res?.updatedCount) > 1;
  document.querySelectorAll('img').forEach((img) => {
    const src = img.getAttribute('src') || '';
    if (src === basePath || src.startsWith(`${basePath}?`)) {
      delete img.dataset.fallbackApplied;
      img.src = withCoverBust(src, bust);
    } else if (bustAllAlbum && src.startsWith('/api/cover/')) {
      delete img.dataset.fallbackApplied;
      img.src = withCoverBust(src, bust);
    }
  });
  const cur = player.currentTrack();
  if (cur && (cur.id === trackId || bustAllAlbum)) {
    const curCoverMini = withCoverBust(api.coverUrl(cur.id, 128), bust);
    const curCoverStage = withCoverBust(api.coverUrl(cur.id, 800), bust);
    if (els.playerCover && !cur.isPodcast) {
      delete els.playerCover.dataset.fallbackApplied;
      els.playerCover.src = curCoverMini;
    }
    if (els.stageCover && !cur.isPodcast) {
      delete els.stageCover.dataset.fallbackApplied;
      els.stageCover.src = curCoverStage;
    }
    renderNowPlaying();
    if (state.stageOpen) renderStage();
    if (getAccent() === 'dynamic') {
      syncDynamicAccentFromTrack(cur, curCoverMini);
    }
  }
  state.searchCache = null;
}

function pauseLocalSilently() {
  if (player.audio.paused) return;
  suppressConnectPublish = true;
  let cleared = false;
  const clearGuard = () => {
    if (cleared) return;
    cleared = true;
    suppressConnectPublish = false;
  };
  player.audio.addEventListener('pause', () => setTimeout(clearGuard, 0), { once: true });
  setTimeout(clearGuard, 400);
  player.audio.pause();
}

function savePlaybackSession(force = false) {
  const now = Date.now();
  if (!force && now - lastSessionSaveAt < 1000) return;
  const cur = player.currentTrack();
  if (!cur) return;
  lastSessionSaveAt = now;
  try {
    // Keep the full queue and a lightweight current-track snapshot so refreshing preserves
    // exact progress for local, WebDAV, offline, and LX online tracks alike.
    const queueIds = player.queue.map((t) => t.id);
    const rawPos = Number.isFinite(player.audio.currentTime) ? player.audio.currentTime : 0;
    const effectivePos = player._pendingRestorePos > 0 && rawPos < 0.5 ? player._pendingRestorePos : rawPos;
    const curPos = Math.round(effectivePos * 10) / 10;
    const curDur = Number.isFinite(player.audio.duration) && player.audio.duration > 0
      ? Math.round(player.audio.duration)
      : Math.round(Number(cur.duration) || 0);
    const snapshot = {
      trackId: cur.id,
      queueIds,
      currentIndex: Math.max(0, Math.min(player.currentIndex, queueIds.length - 1)),
      positionSec: curPos,
      duration: curDur,
      currentTrack: {
        id: cur.id,
        title: cur.title || '',
        artist: cur.artist || '',
        artistId: cur.artistId || '',
        album: cur.album || '',
        albumId: cur.albumId || '',
        duration: curDur,
        cover: cur.cover || '',
        suffix: cur.suffix || '',
        bitRate: cur.bitRate || 0,
        sourceType: cur.sourceType || '',
        lxToken: cur.lxToken || '',
        lxStreamUrl: cur.lxStreamUrl || '',
        lxQuality: cur.lxQuality || '',
        lxSource: cur.lxSource || '',
        lxSourceName: cur.lxSourceName || '',
      },
      shuffle: player.shuffle,
      repeat: player.repeat,
      volume: player.volume,
    };
    localStorage.setItem('openmusic_playback_state', JSON.stringify(snapshot));
  } catch {
    // ignore storage quota errors
  }
}

async function restorePlaybackSession() {
  try {
    const raw = localStorage.getItem('openmusic_playback_state');
    if (!raw) return;
    const saved = JSON.parse(raw);
    if (typeof saved.volume === 'number' && Number.isFinite(saved.volume)) {
      player.setVolume(saved.volume);
      els.volumeBar.value = String(player.volume);
      updateRangeFill(els.volumeBar, player.volume);
    }
    if (saved.shuffle) {
      player.shuffle = true;
      els.shuffleBtn.classList.add('active');
    }
    if (saved.repeat && ['off', 'all', 'one'].includes(saved.repeat)) {
      player.repeat = saved.repeat;
      els.repeatBtn.classList.toggle('active', saved.repeat !== 'off');
      els.repeatBtn.title = `循环模式：${saved.repeat}`;
    }
    if (!saved.trackId) return;
    const ids =
      Array.isArray(saved.queueIds) && saved.queueIds.length
        ? saved.queueIds.filter((id) => typeof id === 'string' && id)
        : [saved.trackId];
    // Hydrate only the queued track IDs in a single fast batch request.
    let tracks = [];
    const localIds = ids.filter((id) => !String(id).startsWith('lx:'));
    if (localIds.length) {
      try {
        const batchRes = await api.tracksBatch(localIds);
        if (Array.isArray(batchRes?.tracks) && batchRes.tracks.length) {
          const byId = new Map(batchRes.tracks.map((t) => [t.id, t]));
          tracks = ids.map((id) => byId.get(id)).filter((t) => t && t.id && !t.unavailable);
        }
      } catch {}
    }
    if (!tracks.length && !String(saved.trackId).startsWith('lx:')) {
      const fetched = await Promise.all(ids.slice(0, 40).map((id) => api.track(id).catch(() => null)));
      tracks = fetched.filter((t) => t && t.id && !t.unavailable);
    }
    let idx = tracks.findIndex((t) => t.id === saved.trackId);
    if (idx < 0 && !String(saved.trackId).startsWith('lx:')) {
      // Current track may have been removed from the library or missing from queue list.
      try {
        const track = await api.track(saved.trackId);
        if (track?.id) {
          tracks.unshift(track);
          idx = 0;
        }
      } catch {
        // ignore missing track
      }
    }
    if (idx < 0 && saved.currentTrack && saved.currentTrack.id === saved.trackId) {
      tracks.unshift(saved.currentTrack);
      idx = 0;
    }
    if (!tracks.length) return;
    if (idx < 0) idx = Math.max(0, Math.min(Number(saved.currentIndex) || 0, tracks.length - 1));
    const posSec = Math.max(0, Number(saved.positionSec) || 0);
    const durSec = Math.max(0, Number(saved.duration) || Number(tracks[idx]?.duration) || 0);
    if (posSec > 0 && durSec > 0) {
      const ratio = Math.min(1, posSec / durSec);
      const val = Math.round(ratio * 1000);
      els.currentTime.textContent = formatTime(posSec);
      els.durationTime.textContent = formatTime(durSec);
      els.seekBar.value = val;
      updateRangeFill(els.seekBar, ratio);
      if (els.stageCurrentTime) els.stageCurrentTime.textContent = formatTime(posSec);
      if (els.stageDurationTime) els.stageDurationTime.textContent = formatTime(durSec);
      if (els.stageSeekBar) {
        els.stageSeekBar.value = val;
        updateRangeFill(els.stageSeekBar, ratio);
      }
    }
    await player.restoreSession(tracks, idx, posSec);
  } catch {
    // ignore stale session
  }
}

function updateRangeFill(inputEl, ratio) {
  if (!inputEl) return;
  const pct = Math.max(0, Math.min(100, (Number(ratio) || 0) * 100));
  inputEl.style.setProperty('--progress', `${pct.toFixed(2)}%`);
}

function updateSeekBuffer(inputEl, ratio, isBuffering = false) {
  if (!inputEl) return;
  const pct = Math.max(0, Math.min(100, (Number(ratio) || 0) * 100));
  inputEl.style.setProperty('--buffered', `${pct.toFixed(2)}%`);
  inputEl.classList.toggle('is-buffering', Boolean(isBuffering));
}

function getTimeGreeting() {
  const h = new Date().getHours();
  if (h < 6) return '夜深了，听点音乐';
  if (h < 12) return '早上好';
  if (h < 18) return '下午好';
  return '晚上好';
}

function applyDefaultAmbient() {
  state.ambientSeq += 1;
  state._lastAmbientCoverUrl = '';
  if (getAccent() === 'dynamic' && state.dynamicPalette?.rgb) {
    applyAmbientColors(
      state.dynamicPalette.rgb,
      state.dynamicPalette.secondaryRgb || state.dynamicPalette.rgb
    );
    return;
  }
  const style = document.documentElement.style;
  style.removeProperty('--ambient-rgb');
  style.removeProperty('--ambient-rgb-2');
}

async function applyAmbientFromCover(coverUrl, { force = false } = {}) {
  const normalizedUrl = String(coverUrl || '').trim();
  if (!normalizedUrl || normalizedUrl.endsWith('.svg') || normalizedUrl.startsWith('data:')) {
    applyDefaultAmbient();
    return;
  }
  if (!force && state._lastAmbientCoverUrl === normalizedUrl) {
    return;
  }
  const seq = ++state.ambientSeq;
  const pal = await extractCoverPalette(normalizedUrl);
  if (state.ambientSeq !== seq) return;
  if (!pal || pal.isFallback) {
    applyDefaultAmbient();
    return;
  }
  state._lastAmbientCoverUrl = normalizedUrl;
  applyAmbientColors(pal.primary, pal.secondary || pal.primary);
}

function renderPlayerSubLinks(track) {
  const artistHtml = track.artistId
    ? `<button class="meta-link" data-jump-artist="${escapeHtml(track.artistId)}" type="button">${escapeHtml(track.artist)}</button>`
    : escapeHtml(track.artist);
  const albumPart = track.album
    ? (track.albumId
        ? `<button class="meta-link" data-jump-album="${escapeHtml(track.albumId)}" type="button">${escapeHtml(track.album)}</button>`
        : escapeHtml(track.album))
    : '';
  els.playerArtist.innerHTML = albumPart ? `${artistHtml} · ${albumPart}` : artistHtml;
  els.playerArtist.querySelector('[data-jump-artist]')?.addEventListener('click', (e) => {
    navigate('artist', { id: e.currentTarget.dataset.jumpArtist });
  });
  els.playerArtist.querySelector('[data-jump-album]')?.addEventListener('click', (e) => {
    navigate('album', { id: e.currentTarget.dataset.jumpAlbum });
  });
}

const player = new Player($('audioEl'), {
  resolveUrl: (track, quality) => {
    if (track && track.isPodcast && track.streamUrl) return track.streamUrl;
    if (track && track.sourceType === 'lx' && track.lxStreamUrl) return track.lxStreamUrl;
    return offline.resolvePlaybackUrl(track, quality);
  },
  refreshTrackUrl: async (track, quality) => {
    if (!track || track.sourceType !== 'lx' || !track.lxToken) return '';
    try {
      const targetQ = toLxQuality(quality || player.quality);
      const r = await api.lxResolve(track.lxToken, targetQ);
      if (r && r.streamUrl) {
        track.lxStreamUrl = r.streamUrl;
        if (r.quality) track.lxQuality = r.quality;
        return r.streamUrl;
      }
    } catch {}
    return '';
  },
  onBufferingChange: (isBuffering) => {
    els.playPauseBtn?.classList.toggle('is-buffering', Boolean(isBuffering));
    els.stagePlayBtn?.classList.toggle('is-buffering', Boolean(isBuffering));
  },
  onQueueExhausted: async (cur) => {
    if (!cur || !cur.id || cur.sourceType === 'lx' || cur.isPodcast) return [];
    try {
      const recentIds = player.queue.slice(-30).map((t) => t.id).filter(Boolean);
      const res = await api.similarTracks(cur.id, recentIds);
      const existing = new Set(player.queue.map((t) => t.id));
      const nextTracks = (res?.tracks || []).filter((t) => t && t.id && !t.unavailable && !existing.has(t.id));
      if (nextTracks.length) {
        showToast(`已自动续播 ${nextTracks.length} 首相似歌曲`, 'info');
      }
      return nextTracks;
    } catch {
      return [];
    }
  },
  onEQChange: () => syncAudioEqUI(),
  onPlaybackRateChange: () => syncAudioEqUI(),
  onTrackChange: (track) => {
    if (_activePodcastTrack && _activePodcastTrack.episodeId !== track?.episodeId) {
      savePodcastProgress(_activePodcastTrack, _lastPodPosSec, _lastPodDurSec, { force: true });
    }
    _activePodcastTrack = track?.isPodcast ? track : null;
    _lastPodPosSec = 0;
    _lastPodDurSec = Number(track?.duration) || 0;
    _lastPodProgressSaveAt = 0;
    syncPodcastControls(track);
    syncPlayerIdleState();
    els.playerTitle.textContent = track.title;
    renderPlayerSubLinks(track);
    const coverMini = track.cover || api.coverUrl(track.id, 128);
    delete els.playerCover.dataset.fallbackApplied;
    els.playerCover.src = coverMini;
    syncPlayerStarBtn();
    syncQualityBadge();
    syncAudioEqUI();
    syncDocumentTitle();
    state.stageManualScrollUntil = 0;
    state.drawerManualScrollUntil = 0;
    syncLyricsControlsUI(track);
    loadLyrics(track.id, true, track);
    offline.scheduleAutoCacheTrack(track, player.quality);
    renderNowPlaying();
    if (state.stageOpen) renderStage();
    highlightPlayingRows();
    publishConnectState(true);
    savePlaybackSession(true);
    if (getAccent() === 'dynamic') {
      syncDynamicAccentFromTrack(track, coverMini);
    }
    if (state.view === 'home' || state.stageOpen) {
      applyAmbientFromCover(coverMini);
    }
  },
  onTrackEnded: (track) => {
    if (track?.isPodcast) {
      const dur = Number(player.audio.duration) || _lastPodDurSec || Number(track.duration) || 0;
      savePodcastProgress(track, dur, dur, { force: true, completed: true });
      _activePodcastTrack = null;
    }
  },
  onQualityChange: () => {
    const cur = player.currentTrack();
    if (cur) offline.scheduleAutoCacheTrack(cur, player.quality);
    syncQualityBadge();
    renderNowPlaying();
    if (els.qualityPopover && !els.qualityPopover.classList.contains('hidden')) {
      renderQualityPopover();
    }
  },
  onStateChange: (playing) => {
    if (playing) suppressConnectPublish = false;
    else {
      const cur = player.currentTrack();
      if (cur?.isPodcast) {
        savePodcastProgress(cur, player.audio.currentTime || _lastPodPosSec, player.audio.duration || _lastPodDurSec, { force: true });
      }
    }
    document.documentElement.classList.toggle('is-playing', Boolean(playing));
    const iconSvg = playing
      ? '<path fill="currentColor" d="M6 19h4V5H6v14zm8-14v14h4V5h-4z"/>'
      : '<path fill="currentColor" d="M8 5v14l11-7z"/>';
    els.playIcon.innerHTML = iconSvg;
    if (els.stagePlayIcon) els.stagePlayIcon.innerHTML = iconSvg;
    syncDocumentTitle();
    ensureLyricsRaf();
    publishConnectState(true);
    savePlaybackSession(true);
  },
  onTimeUpdate: (cur, dur) => {
    const curText = formatTime(cur);
    const durText = formatTime(dur);
    els.currentTime.textContent = curText;
    els.durationTime.textContent = durText;
    if (els.stageCurrentTime) els.stageCurrentTime.textContent = curText;
    if (els.stageDurationTime) els.stageDurationTime.textContent = durText;
    if (!state.isSeeking && Number.isFinite(dur) && dur > 0) {
      const ratio = cur / dur;
      const val = Math.round(ratio * 1000);
      els.seekBar.value = val;
      updateRangeFill(els.seekBar, ratio);
      if (els.stageSeekBar) {
        els.stageSeekBar.value = val;
        updateRangeFill(els.stageSeekBar, ratio);
      }
    }
    syncLyricsHighlight(cur * 1000);
    const activeTr = player.currentTrack();
    if (activeTr?.isPodcast) {
      _lastPodPosSec = cur;
      if (Number.isFinite(dur) && dur > 0) _lastPodDurSec = dur;
      savePodcastProgress(activeTr, cur, dur, { force: false });
      _podcastLyricsCtrl?.updateTime?.(cur);
      _podcastNowCtrl?.updateTime?.(cur);
    }
    publishConnectState(false);
    savePlaybackSession(false);
  },
  onBufferUpdate: (ratio, isBuffering) => {
    updateSeekBuffer(els.seekBar, ratio, isBuffering);
    updateSeekBuffer(els.stageSeekBar, ratio, isBuffering);
  },
  onQueueChange: (queue, idx) => {
    renderQueue(queue, idx);
    renderNowPlaying();
    if (state.stageOpen) renderStageQueue();
    savePlaybackSession(true);
  },
  onSleepTimerChange: () => syncSleepTimerUI(),
  onSleepTimerFired: () => showToast('睡眠定时已到达，已自动暂停播放', 'info'),
  onError: (msg) => showToast(msg, 'error'),
  onRestoreError: () => {
    try { localStorage.removeItem('openmusic_playback_state'); } catch {}
    // Deliberately silent: a stale last-session on page refresh must not spam a toast.
  },
});

const connect = new ConnectClient({
  onConnectionChange: (online) => {
    state.connectOnline = online;
    if (!online) state.remoteState = null;
    renderConnectPopover();
    renderRemoteControlBanner();
    if (state.view === 'settings') renderConnectPanel();
  },
  onDevicesChange: (devices) => {
    state.connectDevices = devices || [];
    if (state.remoteState?.activeDeviceId && !state.connectDevices.some((d) => d.deviceId === state.remoteState.activeDeviceId)) {
      state.remoteState = null;
    }
    renderConnectPopover();
    renderRemoteControlBanner();
    if (state.view === 'settings') renderConnectPanel();
  },
  onRemoteState: (remoteState) => {
    state.remoteState = remoteState || null;
    const activeId = remoteState?.activeDeviceId || '';
    const isOtherOnline = Boolean(
      activeId &&
      activeId !== connect.deviceId &&
      (state.connectDevices || []).some((d) => d.deviceId === activeId)
    );
    if (isOtherOnline && remoteState?.playing === true && !player.audio.paused) {
      const dev = (state.connectDevices || []).find((d) => d.deviceId === activeId);
      const name = dev?.name || '其他设备';
      pauseLocalSilently();
      showToast(`已在 ${name} 开始播放，本机已暂停`, 'info');
    }
    renderConnectPopover();
    renderRemoteControlBanner();
    if (state.view === 'settings') renderConnectPanel();
  },
  onTransfer: async (targetDeviceId, remoteState) => {
    if (remoteState) state.remoteState = remoteState;
    if (targetDeviceId === connect.deviceId && remoteState?.trackId) {
      try {
        let tracks = [];
        if (Array.isArray(remoteState.queue) && remoteState.queue.length) {
          const localIds = remoteState.queue.filter((id) => !String(id).startsWith('lx:'));
          if (localIds.length) {
            const batch = await api.tracksBatch(localIds).catch(() => null);
            if (batch?.tracks?.length) tracks = batch.tracks;
          }
        }
        let startIdx = tracks.findIndex((t) => t.id === remoteState.trackId);
        if (startIdx < 0) {
          if (remoteState.currentTrack && remoteState.currentTrack.id === remoteState.trackId) {
            tracks.unshift(remoteState.currentTrack);
            startIdx = 0;
          } else {
            const track = await api.track(remoteState.trackId);
            if (track?.id) {
              tracks.unshift(track);
              startIdx = 0;
            }
          }
        }
        if (tracks.length && startIdx >= 0) {
          const targetSec = typeof remoteState.positionMs === 'number'
            ? remoteState.positionMs / 1000
            : (remoteState.positionSec || 0);
          player.playQueue(tracks, startIdx, { startPositionSec: targetSec > 0.5 ? targetSec : 0 });
          showToast('已接管多端播放', 'success');
        }
      } catch {
        // ignore transfer error
      }
    } else if (targetDeviceId !== connect.deviceId && !player.audio.paused) {
      pauseLocalSilently();
      showToast('播放已切换至其他设备');
    }
    renderConnectPopover();
    renderRemoteControlBanner();
    if (state.view === 'settings') renderConnectPanel();
  },
  onCommand: (msg) => {
    if (msg.targetDeviceId && msg.targetDeviceId !== connect.deviceId) return;
    if (msg.type === 'command_play') player.audio.play().catch(() => {});
    if (msg.type === 'command_pause') {
      if (msg.reason === 'superseded') {
        if (!player.audio.paused) {
          const name = msg.byDeviceName || '其他设备';
          pauseLocalSilently();
          showToast(`已在 ${name} 开始播放，本机已暂停`, 'info');
        }
      } else {
        player.audio.pause();
      }
    }
    if (msg.type === 'command_next') player.next();
    if (msg.type === 'command_prev') player.prev();
    if (msg.type === 'command_volume' && typeof msg.volume === 'number' && Number.isFinite(msg.volume)) {
      player.setVolume(msg.volume);
      syncVolumeUI();
    }
    if (msg.type === 'command_seek') {
      const sec = typeof msg.positionMs === 'number' ? msg.positionMs / 1000 : msg.positionSec;
      if (typeof sec === 'number' && Number.isFinite(sec)) {
        player.seekSeconds(sec);
      }
    }
  },
});

function renderRemoteControlBanner() {
  const el = els.remoteControlBanner;
  if (!el) return;
  const rs = state.remoteState;
  const activeId = rs?.activeDeviceId || '';
  const activeDev = activeId ? (state.connectDevices || []).find((d) => d.deviceId === activeId) : null;
  const isPlaying = Boolean(rs?.playing);
  const bannerKey = activeId + '|' + (rs?.trackId || '') + '|' + (rs?.title || '');
  const isOtherActive = Boolean(
    state.connectOnline &&
    rs &&
    activeId &&
    activeId !== connect.deviceId &&
    activeDev &&
    rs.trackId &&
    state.remoteBannerDismissedKey !== bannerKey
  );
  if (!isOtherActive) {
    el.classList.add('hidden');
    el.innerHTML = '';
    el.dataset.bannerSig = '';
    document.body.classList.remove('has-remote-banner');
    return;
  }
  const devName = activeDev.name || '其他设备';
  const trackLabel = rs.title
    ? `${rs.title}${rs.artist ? ` - ${rs.artist}` : ''}`
    : '未知曲目';
  const bannerSig = bannerKey + '|' + (isPlaying ? '1' : '0') + '|' + devName;
  if (el.dataset.bannerSig === bannerSig && !el.classList.contains('hidden')) return;
  el.dataset.bannerSig = bannerSig;
  const statusHtml = `♪ ${escapeHtml(trackLabel)} · <strong>${escapeHtml(devName)}</strong>${isPlaying ? '' : '（已暂停）'}`;
  const controlsHtml = isPlaying
    ? `
      <button type="button" class="remote-ctrl-btn" id="remotePrevBtn" title="远程上一首">上一首</button>
      <button type="button" class="remote-ctrl-btn" id="remoteTogglePlayBtn" title="暂停远程设备">暂停</button>
      <button type="button" class="remote-ctrl-btn" id="remoteNextBtn" title="远程下一首">下一首</button>
      <button type="button" class="remote-takeover-btn" id="remoteTakeoverBtn">在此设备播放</button>
      <button type="button" class="remote-ctrl-btn" id="remoteDismissBtn" title="收起提示" aria-label="收起远程控制提示">✕</button>
    `
    : `
      <button type="button" class="remote-ctrl-btn" id="remoteTogglePlayBtn" title="继续播放远程设备">继续播放</button>
      <button type="button" class="remote-takeover-btn" id="remoteTakeoverBtn">在此设备播放</button>
      <button type="button" class="remote-ctrl-btn" id="remoteDismissBtn" title="收起提示" aria-label="收起远程控制提示">✕</button>
    `;
  el.innerHTML = `
    <div class="remote-banner-info" id="remoteBannerInfo" title="点击打开设备列表">
      <span class="remote-banner-dot ${isPlaying ? 'is-playing' : ''}" aria-hidden="true"></span>
      <span class="remote-banner-text">${statusHtml}</span>
    </div>
    <div class="remote-banner-actions">${controlsHtml}</div>
  `;
  el.classList.remove('hidden');
  document.body.classList.add('has-remote-banner');
  $('remoteBannerInfo')?.addEventListener('click', (e) => {
    e.stopPropagation();
    closeAllPopovers('connect');
    const willOpen = els.connectPopover?.classList.contains('hidden');
    els.connectPopover?.classList.toggle('hidden', !willOpen);
    els.connectToggleBtn?.setAttribute('aria-expanded', String(Boolean(willOpen)));
    renderConnectPopover();
  });
  $('remotePrevBtn')?.addEventListener('click', () => {
    connect.sendCommand('command_prev');
  });
  $('remoteNextBtn')?.addEventListener('click', () => {
    connect.sendCommand('command_next');
  });
  $('remoteTogglePlayBtn')?.addEventListener('click', () => {
    connect.sendCommand(isPlaying ? 'command_pause' : 'command_play');
  });
  $('remoteTakeoverBtn')?.addEventListener('click', () => {
    connect.transferTo(connect.deviceId);
  });
  $('remoteDismissBtn')?.addEventListener('click', () => {
    state.remoteBannerDismissedKey = bannerKey;
    renderRemoteControlBanner();
  });
}

function publishConnectState(force) {
  if (suppressConnectPublish) return;
  if (player._restoringSession) return;
  const isPlaying = !player.audio.paused;
  if (!isPlaying && state.remoteState?.activeDeviceId !== connect.deviceId) return;
  const now = Date.now();
  if (!force && now - lastPublishAt < 4000) return;
  const cur = player.currentTrack();
  if (!cur) return;
  lastPublishAt = now;
  connect.publishState({
    activeDeviceId: connect.deviceId,
    trackId: cur.id,
    title: cur.title,
    artist: cur.artist,
    currentTrack: cur,
    queue: player.queue,
    volume: player.volume,
    positionMs: Number.isFinite(player.audio.currentTime) ? Math.round(player.audio.currentTime * 1000) : 0,
    playing: isPlaying,
  });
}

function showToast(msg, type = 'info', opts = {}) {
  els.toast.innerHTML = '';
  const textSpan = document.createElement('span');
  textSpan.className = 'toast-msg';
  textSpan.textContent = msg;
  els.toast.appendChild(textSpan);
  if (opts && opts.actionLabel && typeof opts.onAction === 'function') {
    const actionBtn = document.createElement('button');
    actionBtn.type = 'button';
    actionBtn.className = 'toast-action-btn';
    actionBtn.textContent = opts.actionLabel;
    actionBtn.addEventListener('click', (e) => {
      e.stopPropagation();
      els.toast.classList.add('hidden');
      clearTimeout(showToast._timer);
      opts.onAction();
    });
    els.toast.appendChild(actionBtn);
  }
  els.toast.classList.remove('hidden', 'toast-error', 'toast-success');
  if (type === 'error') els.toast.classList.add('toast-error');
  if (type === 'success') els.toast.classList.add('toast-success');
  clearTimeout(showToast._timer);
  const duration = opts?.duration || (opts?.actionLabel ? 5500 : type === 'error' ? 5500 : 3200);
  showToast._timer = setTimeout(() => els.toast.classList.add('hidden'), duration);
}

function showQueueUndoToast(message = '已替换播放队列') {
  if (!player.canUndoQueueChange()) return;
  showToast(message, 'info', {
    actionLabel: '撤销',
    duration: 6000,
    onAction: () => {
      if (player.undoQueueChange()) {
        showToast('已撤销并恢复原播放队列', 'success');
      }
    },
  });
}

function escapeHtml(s) {
  return String(s ?? '')
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;');
}

function formatMB(bytes) {
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

function formatTotalDuration(totalSec) {
  const sec = Math.max(0, Math.round(Number(totalSec) || 0));
  if (!sec) return '';
  const hrs = Math.floor(sec / 3600);
  const mins = Math.floor((sec % 3600) / 60);
  if (hrs > 0) return `${hrs} 小时 ${mins} 分钟`;
  return `${Math.max(1, mins)} 分钟`;
}

function volumeSpeakerSvg(muted, volume) {
  if (muted || volume <= 0.001) {
    return '<svg viewBox="0 0 24 24"><path fill="currentColor" d="M16.5 12c0-1.77-1.02-3.29-2.5-4.03v2.21l2.45 2.45c.03-.2.05-.41.05-.63zm2.5 0c0 .94-.2 1.82-.54 2.64l1.51 1.51A8.796 8.796 0 0 0 21 12c0-4.28-2.99-7.86-7-8.77v2.06c2.89.86 5 3.54 5 6.71zM4.27 3 3 4.27 7.73 9H3v6h4l5 5v-6.73l4.25 4.25c-.67.52-1.42.93-2.25 1.18v2.06a8.99 8.99 0 0 0 3.69-1.81L19.73 21 21 19.73l-9-9L4.27 3zM12 4 9.91 6.09 12 8.18V4z"/></svg>';
  }
  if (volume < 0.5) {
    return '<svg viewBox="0 0 24 24"><path fill="currentColor" d="M18.5 12c0-1.77-1.02-3.29-2.5-4.03v8.05c1.48-.73 2.5-2.25 2.5-4.02zM5 9v6h4l5 5V4L9 9H5z"/></svg>';
  }
  return '<svg viewBox="0 0 24 24"><path fill="currentColor" d="M3 9v6h4l5 5V4L7 9H3zm13.5 3c0-1.77-1.02-3.29-2.5-4.03v8.05c1.48-.73 2.5-2.25 2.5-4.02zM14 3.23v2.06c2.89.86 5 3.54 5 6.71s-2.11 5.85-5 6.71v2.06c4.01-.91 7-4.49 7-8.77s-2.99-7.86-7-8.77z"/></svg>';
}

function syncVolumeUI() {
  const muted = Boolean(player.muted || player.audio.muted);
  const vol = player.volume;
  const svg = volumeSpeakerSvg(muted, vol);
  if (els.muteBtn) {
    els.muteBtn.innerHTML = svg;
    els.muteBtn.classList.toggle('active', muted);
    els.muteBtn.title = muted ? '取消静音 (M)' : `静音 (M) · ${Math.round(vol * 100)}%`;
  }
  if (els.volumeBar) {
    els.volumeBar.value = String(vol);
    updateRangeFill(els.volumeBar, muted ? 0 : vol);
  }
  if (els.stageMuteBtn) {
    els.stageMuteBtn.innerHTML = svg;
    els.stageMuteBtn.classList.toggle('active', muted);
  }
  if (els.stageVolumeBar) {
    els.stageVolumeBar.value = String(vol);
    updateRangeFill(els.stageVolumeBar, muted ? 0 : vol);
  }
}

function syncRepeatButtons() {
  const mode = player.repeat;
  const title = mode === 'one' ? '单曲循环 (R)' : mode === 'all' ? '列表循环 (R)' : '循环模式：关闭 (R)';
  [els.repeatBtn, els.stageRepeatBtn].forEach((btn) => {
    if (!btn) return;
    btn.classList.toggle('active', mode !== 'off');
    btn.classList.toggle('repeat-one', mode === 'one');
    btn.title = title;
  });
}

function closeSleepPopover() {
  els.sleepPopover?.classList.add('hidden');
  els.sleepTimerBtn?.classList.remove('popover-open');
  els.sleepTimerBtn?.setAttribute('aria-expanded', 'false');
}

function syncSleepTimerUI() {
  const st = player.getSleepTimerState();
  if (els.sleepTimerBtn) {
    els.sleepTimerBtn.classList.toggle('active', st.active);
    els.sleepTimerBtn.title = st.active ? `睡眠定时：${st.label}` : '睡眠定时';
  }
  if (els.sleepTimerBadge) {
    els.sleepTimerBadge.textContent = st.active ? st.label : '';
    els.sleepTimerBadge.classList.toggle('hidden', !st.active);
  }
  if (els.sleepPopover && !els.sleepPopover.classList.contains('hidden')) {
    renderSleepPopover();
  }
}

function renderSleepPopover() {
  if (!els.sleepPopover) return;
  const st = player.getSleepTimerState();
  const presets = [15, 30, 45, 60];
  els.sleepPopover.innerHTML = `
    <div class="sleep-pop-head">
      <span>睡眠定时</span>
      ${st.active ? `<span class="badge badge-accent">${escapeHtml(st.label)}</span>` : `<span class="sleep-pop-hint">到时自动暂停</span>`}
    </div>
    <div class="sleep-pop-grid">
      ${presets.map((m) => `<button type="button" class="sleep-opt-btn ${st.mode === 'duration' && st.remainingMin === m ? 'active' : ''}" data-sleep-min="${m}">${m} 分钟</button>`).join('')}
    </div>
    <div class="sleep-custom-row">
      <input id="sleepCustomMinInput" type="number" min="1" max="480" placeholder="自定义分钟" aria-label="自定义睡眠定时分钟数" />
      <button type="button" class="btn btn-secondary btn-sm" id="sleepCustomSetBtn">设定</button>
    </div>
    ${st.active && st.mode === 'duration' ? `<button type="button" class="sleep-action-row" data-sleep-extend="10"><span>延长 +10 分钟</span><span>+10m</span></button>` : ''}
    <button type="button" class="sleep-action-row ${st.mode === 'track' ? 'active' : ''}" data-sleep-track="1">
      <span>本曲播完后停止</span>
      <span>${st.mode === 'track' ? icon('check', 14) : icon('music', 14)}</span>
    </button>
    ${st.active ? `<button type="button" class="sleep-action-row danger" data-sleep-cancel="1"><span>关闭睡眠定时</span><span>${icon('close', 14)}</span></button>` : ''}
  `;
  els.sleepPopover.querySelectorAll('[data-sleep-min]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const mins = Number(btn.dataset.sleepMin);
      player.setSleepTimer(mins);
      showToast(`已设置 ${mins} 分钟后自动暂停`, 'success');
      closeSleepPopover();
    });
  });
  const applyCustomSleep = () => {
    const raw = Number($('sleepCustomMinInput')?.value);
    if (!Number.isFinite(raw) || raw < 1 || raw > 480) {
      showToast('请输入 1–480 之间的分钟数', 'error');
      return;
    }
    const mins = Math.round(raw);
    player.setSleepTimer(mins);
    showToast(`已设置 ${mins} 分钟后自动暂停`, 'success');
    closeSleepPopover();
  };
  $('sleepCustomSetBtn')?.addEventListener('click', applyCustomSleep);
  $('sleepCustomMinInput')?.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      applyCustomSleep();
    }
  });
  els.sleepPopover.querySelector('[data-sleep-extend]')?.addEventListener('click', () => {
    const next = player.extendSleepTimer(10);
    showToast(`睡眠定时已延长至 ${next.label}`, 'success');
    renderSleepPopover();
  });
  els.sleepPopover.querySelector('[data-sleep-track]')?.addEventListener('click', () => {
    player.setSleepAfterTrack();
    showToast('将在本曲播完后自动暂停', 'success');
    closeSleepPopover();
  });
  els.sleepPopover.querySelector('[data-sleep-cancel]')?.addEventListener('click', () => {
    player.cancelSleepTimer();
    showToast('已关闭睡眠定时');
    closeSleepPopover();
  });
}

const EQ_PRESET_LABELS = {
  off: '原声直通',
  pop: '流行',
  rock: '摇滚',
  vocal: '人声',
  bass: '重低音',
  acoustic: '原声乐器',
  classical: '古典',
  jazz: '爵士',
  electronic: '电子',
  lateNight: '深夜',
};
const EQ_BAND_LABELS = ['32', '64', '125', '250', '500', '1k', '2k', '4k', '8k', '16k'];

function closeAudioEqPopover() {
  els.audioEqPopover?.classList.add('hidden');
  els.audioEqBtn?.classList.remove('popover-open');
  els.audioEqBtn?.setAttribute('aria-expanded', 'false');
}

function syncAudioEqUI() {
  const rate = player.getPlaybackRate();
  const isMobile = Boolean(player.isMobile);
  const bypassed = typeof player.isEQBypassed === 'function' ? player.isEQBypassed() : !player.eqEnabled;
  const eqActive = !isMobile && !bypassed;
  const rateActive = Math.abs(rate - 1) >= 0.01;
  const presetLabel = eqActive ? (EQ_PRESET_LABELS[player.eqPreset] || '自定义') : '原声直通';
  if (els.audioEqBtn) {
    els.audioEqBtn.classList.toggle('active', rateActive || eqActive);
    els.audioEqBtn.title = isMobile
      ? `播放倍速 ${rate}x`
      : `倍速 ${rate}x · 均衡器 ${presetLabel}`;
  }
  if (els.audioEqBadge) {
    if (rateActive) {
      els.audioEqBadge.textContent = `${rate}x`;
      els.audioEqBadge.classList.remove('hidden');
    } else if (eqActive) {
      els.audioEqBadge.textContent = 'EQ';
      els.audioEqBadge.classList.remove('hidden');
    } else {
      els.audioEqBadge.textContent = '';
      els.audioEqBadge.classList.add('hidden');
    }
  }
}

function renderAudioEqPopover() {
  if (!els.audioEqPopover) return;
  const rate = player.getPlaybackRate();
  const isMobile = Boolean(player.isMobile);
  const eqEnabled = Boolean(player.eqEnabled);
  const eqPreset = player.eqPreset || 'off';
  const eqGains = Array.isArray(player.eqGains) ? player.eqGains : EQ_BANDS.map(() => 0);
  const isPod = Boolean(player.currentTrack()?.isPodcast);
  const speeds = [0.75, 1, 1.25, 1.5, 2];
  els.audioEqPopover.innerHTML = `
    <div class="sleep-pop-head">
      <span>${isMobile ? '播放倍速' : '倍速与 10 段均衡器'}</span>
      <span class="badge ${Math.abs(rate - 1) >= 0.01 ? 'badge-accent' : ''}">${rate.toFixed(rate % 1 === 0 ? 1 : 2).replace(/0$/, '')}x</span>
    </div>
    <div class="eq-section">
      <div class="eq-section-label">${isPod ? '播客倍速（独立记忆）' : '播放倍速'}</div>
      <div class="speed-pill-row">
        ${speeds.map((s) => `<button type="button" class="sleep-opt-btn ${Math.abs(rate - s) < 0.01 ? 'active' : ''}" data-play-rate="${s}">${s}x</button>`).join('')}
      </div>
    </div>
    ${!isMobile ? `
      <div class="eq-section">
        <div class="eq-head-row">
          <span class="eq-section-label">10 段均衡器</span>
          <div style="display:flex;align-items:center;gap:8px">
            ${eqEnabled ? '<button type="button" class="link-btn" id="eqResetFlatBtn" style="font-size:12px">归零</button>' : ''}
            <label class="eq-toggle-switch ${eqEnabled ? 'active' : ''}" for="eqEnabledToggle" title="关闭时原声直通，完全旁路 WebAudio 滤波器与限幅器">
              <input type="checkbox" id="eqEnabledToggle" ${eqEnabled ? 'checked' : ''} />
              <span>${eqEnabled ? '开启均衡器' : '原声直通'}</span>
            </label>
          </div>
        </div>
        <div class="eq-preset-row">
          ${Object.keys(EQ_PRESETS).map((key) => {
            const isActive = eqEnabled ? eqPreset === key : key === 'off';
            return `<button type="button" class="eq-preset-pill ${isActive ? 'active' : ''}" data-eq-preset="${key}">${EQ_PRESET_LABELS[key] || key}</button>`;
          }).join('')}
        </div>
        <div class="eq-bands-10 ${eqEnabled ? '' : 'is-bypassed'}">
          ${EQ_BANDS.map((freq, i) => {
            const val = Number(eqGains[i]) || 0;
            const sign = val > 0 ? `+${val}` : `${val}`;
            const label = EQ_BAND_LABELS[i] || (freq >= 1000 ? `${freq / 1000}k` : String(freq));
            return `
              <div class="eq-band-col">
                <span class="eq-band-val" data-eq-val="${i}">${sign}</span>
                <input type="range" class="eq-band-slider" min="-12" max="12" step="0.5" value="${val}" data-eq-band="${i}" aria-label="${label}Hz 增益" />
                <span class="eq-band-freq">${label}</span>
              </div>`;
          }).join('')}
        </div>
      </div>
    ` : `<div class="eq-mobile-note">为保障手机锁屏和后台连续播放稳定，移动端默认保持原声直通；如需调节音效，建议使用系统设置或耳机自带均衡器。</div>`}
  `;
  els.audioEqPopover.querySelectorAll('[data-play-rate]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const r = player.setPlaybackRate(Number(btn.dataset.playRate));
      showToast(`${isPod ? '播客' : '播放'}倍速已设为 ${r}x`);
      renderAudioEqPopover();
    });
  });
  $('eqEnabledToggle')?.addEventListener('change', (e) => {
    const enabled = Boolean(e.target.checked);
    player.setEQEnabled(enabled);
    showToast(enabled ? '已开启 10 段均衡器' : '已切换为原声直通');
    renderAudioEqPopover();
  });
  $('eqResetFlatBtn')?.addEventListener('click', () => {
    player.setEQPreset('off');
    renderAudioEqPopover();
  });
  els.audioEqPopover.querySelectorAll('[data-eq-preset]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const preset = btn.dataset.eqPreset;
      if (preset === 'off') {
        player.setEQPreset('off');
        if (player.eqEnabled) player.setEQEnabled(false);
      } else {
        if (!player.eqEnabled) player.setEQEnabled(true);
        player.setEQPreset(preset);
      }
      renderAudioEqPopover();
    });
  });
  els.audioEqPopover.querySelectorAll('[data-eq-band]').forEach((slider) => {
    slider.addEventListener('input', () => {
      const idx = Number(slider.dataset.eqBand);
      const val = Number(slider.value);
      if (!player.eqEnabled) {
        player.setEQEnabled(true);
        const toggle = $('eqEnabledToggle');
        if (toggle) toggle.checked = true;
        const switchLabel = toggle?.closest('.eq-toggle-switch');
        if (switchLabel) {
          switchLabel.classList.add('active');
          const span = switchLabel.querySelector('span');
          if (span) span.textContent = '开启均衡器';
        }
        els.audioEqPopover.querySelector('.eq-bands-10')?.classList.remove('is-bypassed');
      }
      player.setEQBand(idx, val);
      const lbl = els.audioEqPopover.querySelector(`[data-eq-val="${idx}"]`);
      if (lbl) lbl.textContent = `${val > 0 ? `+${val}` : val}`;
      const preset = player.eqPreset;
      els.audioEqPopover.querySelectorAll('[data-eq-preset]').forEach((p) => {
        p.classList.toggle('active', p.dataset.eqPreset === preset);
      });
    });
  });
}

const THEME_MODE_LABELS = { system: '跟随系统', dark: '深色', light: '浅色' };
const ACCENT_ORDER = ['crimson', 'emerald', 'indigo', 'amber', 'dynamic'];
const ACCENT_PRESETS = {
  crimson: {
    id: 'crimson',
    label: '绯红',
    desc: '经典冷萃红',
    swatchClass: 'swatch-crimson',
    dark: { accent: '#e0233a', gradStart: '#ff4d67', gradEnd: '#d6002b', rgb: [224, 35, 58] },
    light: { accent: '#d60017', gradStart: '#ff4d67', gradEnd: '#d6002b', rgb: [214, 0, 23] },
  },
  emerald: {
    id: 'emerald',
    label: '松石绿',
    desc: '低眩光青翠',
    swatchClass: 'swatch-emerald',
    dark: { accent: '#10b981', gradStart: '#2dd4bf', gradEnd: '#059669', rgb: [16, 185, 129] },
    light: { accent: '#0d8a60', gradStart: '#14b8a6', gradEnd: '#059669', rgb: [13, 138, 96] },
  },
  indigo: {
    id: 'indigo',
    label: '靛蓝',
    desc: '录音室静谧蓝',
    swatchClass: 'swatch-indigo',
    dark: { accent: '#6366f1', gradStart: '#818cf8', gradEnd: '#4f46e5', rgb: [99, 102, 241] },
    light: { accent: '#4f46e5', gradStart: '#6366f1', gradEnd: '#4338ca', rgb: [79, 70, 229] },
  },
  amber: {
    id: 'amber',
    label: '琥珀金',
    desc: '黑胶暖金调',
    swatchClass: 'swatch-amber',
    dark: { accent: '#d97706', gradStart: '#fbbf24', gradEnd: '#d97706', rgb: [217, 119, 6] },
    light: { accent: '#b45309', gradStart: '#f59e0b', gradEnd: '#b45309', rgb: [180, 83, 9] },
  },
  dynamic: {
    id: 'dynamic',
    label: '跟随封面',
    desc: '随播放专辑取色',
    swatchClass: 'swatch-dynamic',
    dark: { accent: '#e0233a', gradStart: '#ff4d67', gradEnd: '#d6002b', rgb: [224, 35, 58] },
    light: { accent: '#d60017', gradStart: '#ff4d67', gradEnd: '#d6002b', rgb: [214, 0, 23] },
  },
};

const DYNAMIC_ACCENT_PROPS = [
  '--accent',
  '--accent-hover',
  '--accent-soft',
  '--accent-glow',
  '--accent-text',
  '--brand-grad-start',
  '--brand-grad-end',
  '--ambient-rgb',
  '--ambient-rgb-2',
  '--poster-canvas',
  '--poster-bg',
  '--poster-panel',
  '--poster-elevated',
  '--poster-card',
  '--poster-border',
];

const BRAND_NOTE_SVG_PATH =
  'M352 132v188.5c0 30.1-24.4 54.5-54.5 54.5S243 350.6 243 320.5s24.4-54.5 54.5-54.5c8.9 0 17.3 2.1 24.7 5.9V188l-116 25.5v132c0 30.1-24.4 54.5-54.5 54.5S97.2 375.6 97.2 345.5 121.6 291 151.7 291c8.9 0 17.3 2.1 24.7 5.9V174.3c0-13.9 9.7-25.9 23.3-28.9l126-27.7c14.9-3.3 26.3 8 26.3 14.3z';

let _themeMediaBound = false;
let _themeTransitionTimer = null;
let _faviconTimer = null;
let _lastFaviconKey = '';

function clampNumber(v, min, max) {
  return Math.min(max, Math.max(min, v));
}

function rgbToHsl(r, g, b) {
  const rn = r / 255;
  const gn = g / 255;
  const bn = b / 255;
  const max = Math.max(rn, gn, bn);
  const min = Math.min(rn, gn, bn);
  const d = max - min;
  const l = (max + min) / 2;
  if (d === 0) return { h: 0, s: 0, l: l * 100 };
  const s = l > 0.5 ? d / (2 - max - min) : d / (max + min);
  let h = 0;
  if (max === rn) h = ((gn - bn) / d + (gn < bn ? 6 : 0)) * 60;
  else if (max === gn) h = ((bn - rn) / d + 2) * 60;
  else h = ((rn - gn) / d + 4) * 60;
  return { h, s: s * 100, l: l * 100 };
}

function hslToRgb(h, s, l) {
  const hn = (((h % 360) + 360) % 360) / 360;
  const sn = clampNumber(s, 0, 100) / 100;
  const ln = clampNumber(l, 0, 100) / 100;
  if (sn === 0) {
    const gray = Math.round(ln * 255);
    return [gray, gray, gray];
  }
  const hue2rgb = (p, q, t) => {
    let tn = t;
    if (tn < 0) tn += 1;
    if (tn > 1) tn -= 1;
    if (tn < 1 / 6) return p + (q - p) * 6 * tn;
    if (tn < 1 / 2) return q;
    if (tn < 2 / 3) return p + (q - p) * (2 / 3 - tn) * 6;
    return p;
  };
  const q = ln < 0.5 ? ln * (1 + sn) : ln + sn - ln * sn;
  const p = 2 * ln - q;
  return [
    Math.round(hue2rgb(p, q, hn + 1 / 3) * 255),
    Math.round(hue2rgb(p, q, hn) * 255),
    Math.round(hue2rgb(p, q, hn - 1 / 3) * 255),
  ];
}

function rgbToHex(r, g, b) {
  return (
    '#' +
    [r, g, b]
      .map((n) => clampNumber(Math.round(n), 0, 255).toString(16).padStart(2, '0'))
      .join('')
  );
}

function isColorFallbackRGB(rgb) {
  if (!Array.isArray(rgb) || rgb.length !== 3) return true;
  return (
    (rgb[0] === 250 && rgb[1] === 36 && rgb[2] === 60) ||
    (rgb[0] === 29 && rgb[1] === 185 && rgb[2] === 84)
  );
}

function normalizeAccent(raw) {
  return Object.prototype.hasOwnProperty.call(ACCENT_PRESETS, raw) ? raw : 'crimson';
}

function getAccent() {
  const raw = document.documentElement.getAttribute('data-accent') || localStorage.getItem('openmusic-accent') || 'crimson';
  return normalizeAccent(raw);
}

function getThemeMode() {
  const raw = document.documentElement.getAttribute('data-theme-mode') || localStorage.getItem('openmusic-theme') || 'system';
  return raw === 'dark' || raw === 'light' || raw === 'system' ? raw : 'system';
}

function resolveTheme(mode) {
  if (mode === 'dark' || mode === 'light') return mode;
  return window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
}

function getAccentDefaultRGB() {
  const accent = getAccent();
  const resolved = resolveTheme(getThemeMode());
  if (accent === 'dynamic' && state.dynamicPalette?.rgb) {
    return state.dynamicPalette.rgb;
  }
  const preset = ACCENT_PRESETS[accent] || ACCENT_PRESETS.crimson;
  return (preset[resolved] || preset.dark).rgb;
}

function getActiveBrandColors() {
  const accent = getAccent();
  const resolved = resolveTheme(getThemeMode());
  if (accent === 'dynamic' && state.dynamicPalette) {
    return {
      accent: state.dynamicPalette.accent,
      gradStart: state.dynamicPalette.gradStart,
      gradEnd: state.dynamicPalette.gradEnd,
    };
  }
  const preset = ACCENT_PRESETS[accent] || ACCENT_PRESETS.crimson;
  const spec = preset[resolved] || preset.dark;
  return {
    accent: spec.accent,
    gradStart: spec.gradStart,
    gradEnd: spec.gradEnd,
  };
}

function buildBrandSvgDataUri(gradStart, gradEnd) {
  const svg =
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512">` +
    `<defs><linearGradient id="bg" x1="0" y1="0" x2="1" y2="1">` +
    `<stop offset="0%" stop-color="${gradStart}"/>` +
    `<stop offset="100%" stop-color="${gradEnd}"/>` +
    `</linearGradient></defs>` +
    `<rect width="512" height="512" rx="112" fill="url(#bg)"/>` +
    `<path d="${BRAND_NOTE_SVG_PATH}" transform="translate(31, 0)" fill="#ffffff"/>` +
    `</svg>`;
  return `data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`;
}

function updateDynamicFavicon({ immediate = false } = {}) {
  const applyNow = () => {
    _faviconTimer = null;
    const { accent, gradStart, gradEnd } = getActiveBrandColors();
    const key = `${accent}|${gradStart}|${gradEnd}`;
    if (key === _lastFaviconKey) return;
    _lastFaviconKey = key;

    const uri = buildBrandSvgDataUri(gradStart, gradEnd);
    let iconLink = document.getElementById('dynamicFavicon') || document.querySelector('link[rel="icon"][type="image/svg+xml"]');
    if (!iconLink) {
      iconLink = document.createElement('link');
      iconLink.id = 'dynamicFavicon';
      iconLink.rel = 'icon';
      iconLink.type = 'image/svg+xml';
      document.head.appendChild(iconLink);
    }
    iconLink.setAttribute('href', uri);

    const metaTheme = document.querySelector('meta[name="theme-color"]');
    if (metaTheme) {
      metaTheme.setAttribute('content', accent);
    }

    if (!player.currentTrack()) {
      if (els.playerCover) els.playerCover.src = uri;
      if (els.stageCover) els.stageCover.src = uri;
    }
  };

  if (_faviconTimer) {
    clearTimeout(_faviconTimer);
    _faviconTimer = null;
  }
  if (immediate) applyNow();
  else _faviconTimer = setTimeout(applyNow, 80);
}

function clearDynamicAccentProps() {
  const root = document.documentElement;
  const style = root.style;
  for (const prop of DYNAMIC_ACCENT_PROPS) {
    style.removeProperty(prop);
  }
  root.removeAttribute('data-poster-tinted');
  state.dynamicPalette = null;
}

function mixRgb(baseRgb, tintRgb, weight) {
  const w = clampNumber(weight, 0, 1);
  return [
    Math.round(baseRgb[0] * (1 - w) + tintRgb[0] * w),
    Math.round(baseRgb[1] * (1 - w) + tintRgb[1] * w),
    Math.round(baseRgb[2] * (1 - w) + tintRgb[2] * w),
  ];
}

function buildPosterSurfaceVars(tintRgb, resolvedTheme, isMonochrome = false) {
  const isLight = resolvedTheme === 'light';
  if (isMonochrome) {
    if (isLight) {
      return {
        canvas: '#f3f3f5',
        bg: '#f7f7f9',
        panel: '#ffffff',
        elevated: '#ebecef',
        card: '#ffffff',
        border: 'rgba(30, 32, 40, 0.10)',
      };
    }
    return {
      canvas: '#0b0b0d',
      bg: '#101013',
      panel: '#16161a',
      elevated: '#202026',
      card: '#1b1b20',
      border: 'rgba(255, 255, 255, 0.11)',
    };
  }
  const t = Array.isArray(tintRgb) && tintRgb.length === 3 ? tintRgb : [128, 128, 140];
  if (isLight) {
    const borderRgb = mixRgb([28, 30, 38], t, 0.22);
    return {
      canvas: rgbToHex(...mixRgb([244, 245, 248], t, 0.03)),
      bg: rgbToHex(...mixRgb([248, 249, 251], t, 0.035)),
      panel: rgbToHex(...mixRgb([255, 255, 255], t, 0.025)),
      elevated: rgbToHex(...mixRgb([240, 242, 246], t, 0.05)),
      card: rgbToHex(...mixRgb([255, 255, 255], t, 0.035)),
      border: `rgba(${borderRgb[0]}, ${borderRgb[1]}, ${borderRgb[2]}, 0.11)`,
    };
  }
  const borderRgb = mixRgb([255, 255, 255], t, 0.26);
  return {
    canvas: rgbToHex(...mixRgb([10, 10, 13], t, 0.05)),
    bg: rgbToHex(...mixRgb([14, 14, 18], t, 0.06)),
    panel: rgbToHex(...mixRgb([20, 20, 26], t, 0.07)),
    elevated: rgbToHex(...mixRgb([28, 28, 36], t, 0.08)),
    card: rgbToHex(...mixRgb([24, 24, 31], t, 0.065)),
    border: `rgba(${borderRgb[0]}, ${borderRgb[1]}, ${borderRgb[2]}, 0.13)`,
  };
}

function buildDynamicMonochromePalette(resolvedTheme) {
  const isLight = resolvedTheme === 'light';
  const surfaces = buildPosterSurfaceVars([128, 130, 138], resolvedTheme, true);
  if (isLight) {
    return {
      rgb: [88, 90, 100],
      secondaryRgb: [130, 134, 146],
      accent: '#3f414a',
      hover: '#2b2d34',
      soft: 'rgba(63, 65, 74, 0.10)',
      glow: 'rgba(63, 65, 74, 0.18)',
      text: '#272930',
      gradStart: '#5c5f6b',
      gradEnd: '#2c2e36',
      surfaces,
      mode: 'mono',
    };
  }
  return {
    rgb: [152, 155, 166],
    secondaryRgb: [108, 110, 120],
    accent: '#646670',
    hover: '#767884',
    soft: 'rgba(212, 214, 224, 0.14)',
    glow: 'rgba(212, 214, 224, 0.24)',
    text: '#e4e4ec',
    gradStart: '#7d808c',
    gradEnd: '#3f414a',
    surfaces,
    mode: 'mono',
  };
}

function relativeLuminance(r, g, b) {
  const [rn, gn, bn] = [r, g, b].map((v) => {
    const c = v / 255;
    return c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4);
  });
  return 0.2126 * rn + 0.7152 * gn + 0.0722 * bn;
}

function buildDynamicAccentPalette(extracted, resolvedTheme) {
  if (!extracted) return null;
  // Support legacy [r, g, b] call shape just in case
  if (Array.isArray(extracted)) {
    extracted = { primary: extracted, secondary: extracted, tint: extracted, isMonochrome: false, isFallback: isColorFallbackRGB(extracted) };
  }
  if (extracted.isFallback) return null;
  if (extracted.isMonochrome) {
    return buildDynamicMonochromePalette(resolvedTheme);
  }
  const rgb = extracted.primary;
  if (!Array.isArray(rgb) || rgb.length !== 3) return null;
  const { h, s, l } = rgbToHsl(rgb[0], rgb[1], rgb[2]);
  if (!Number.isFinite(h)) return null;
  if (s < 10) return buildDynamicMonochromePalette(resolvedTheme);

  const secondaryRgb = Array.isArray(extracted.secondary) && extracted.secondary.length === 3 ? extracted.secondary : rgb;
  const tintRgb = Array.isArray(extracted.tint) && extracted.tint.length === 3 ? extracted.tint : rgb;
  const surfaces = buildPosterSurfaceVars(tintRgb, resolvedTheme, false);
  const isLight = resolvedTheme === 'light';

  if (isLight) {
    const accentS = clampNumber(s, 48, 74);
    let accentL = clampNumber(l, 34, 44);
    let accentRgb = hslToRgb(h, accentS, accentL);
    // Ensure WCAG AA (>= 4.5:1) contrast against white button text & light surface
    while (accentL > 22 && (1.05 / (relativeLuminance(...accentRgb) + 0.05)) < 4.5) {
      accentL -= 2;
      accentRgb = hslToRgb(h, accentS, accentL);
    }
    const hoverRgb = hslToRgb(h, accentS, Math.max(18, accentL - 6));
    const gradStartRgb = hslToRgb((h + 10) % 360, clampNumber(accentS + 4, 50, 78), clampNumber(accentL + 14, 44, 58));
    const gradEndRgb = hslToRgb((h + 352) % 360, clampNumber(accentS + 4, 48, 76), clampNumber(accentL - 4, 24, 42));
    const accentHex = rgbToHex(...accentRgb);
    return {
      rgb: accentRgb,
      secondaryRgb,
      accent: accentHex,
      hover: rgbToHex(...hoverRgb),
      soft: `rgba(${accentRgb[0]}, ${accentRgb[1]}, ${accentRgb[2]}, 0.12)`,
      glow: `rgba(${accentRgb[0]}, ${accentRgb[1]}, ${accentRgb[2]}, 0.22)`,
      text: accentHex,
      gradStart: rgbToHex(...gradStartRgb),
      gradEnd: rgbToHex(...gradEndRgb),
      surfaces,
      mode: '1',
    };
  }

  const accentS = clampNumber(s, 42, 72);
  let accentL = clampNumber(l, 44, 54);
  let accentRgb = hslToRgb(h, accentS, accentL);
  // Ensure crisp white button ink contrast (>= 3.6:1 even for bright yellow/green hues)
  while (accentL > 28 && (1.05 / (relativeLuminance(...accentRgb) + 0.05)) < 3.6) {
    accentL -= 2;
    accentRgb = hslToRgb(h, accentS, accentL);
  }
  const hoverRgb = hslToRgb(h, accentS, Math.max(24, accentL - 6));
  const textRgb = hslToRgb(h, clampNumber(accentS + 6, 48, 78), 68);
  const gradStartRgb = hslToRgb((h + 10) % 360, clampNumber(accentS + 8, 50, 80), clampNumber(accentL + 12, 48, 66));
  const gradEndRgb = hslToRgb((h + 352) % 360, clampNumber(accentS + 4, 46, 76), clampNumber(accentL - 6, 28, 48));
  return {
    rgb: accentRgb,
    secondaryRgb,
    accent: rgbToHex(...accentRgb),
    hover: rgbToHex(...hoverRgb),
    soft: `rgba(${accentRgb[0]}, ${accentRgb[1]}, ${accentRgb[2]}, 0.16)`,
    glow: `rgba(${accentRgb[0]}, ${accentRgb[1]}, ${accentRgb[2]}, 0.34)`,
    text: rgbToHex(...textRgb),
    gradStart: rgbToHex(...gradStartRgb),
    gradEnd: rgbToHex(...gradEndRgb),
    surfaces,
    mode: '1',
  };
}

function applyDynamicAccentFromPalette(extracted) {
  if (getAccent() !== 'dynamic') return;
  const resolved = resolveTheme(getThemeMode());
  const palette = buildDynamicAccentPalette(extracted, resolved);
  if (!palette) {
    clearDynamicAccentProps();
    updateDynamicFavicon();
    return;
  }
  const root = document.documentElement;
  const style = root.style;
  style.setProperty('--accent', palette.accent);
  style.setProperty('--accent-hover', palette.hover);
  style.setProperty('--accent-soft', palette.soft);
  style.setProperty('--accent-glow', palette.glow);
  style.setProperty('--accent-text', palette.text);
  style.setProperty('--brand-grad-start', palette.gradStart);
  style.setProperty('--brand-grad-end', palette.gradEnd);
  if (palette.surfaces) {
    style.setProperty('--poster-canvas', palette.surfaces.canvas);
    style.setProperty('--poster-bg', palette.surfaces.bg);
    style.setProperty('--poster-panel', palette.surfaces.panel);
    style.setProperty('--poster-elevated', palette.surfaces.elevated);
    style.setProperty('--poster-card', palette.surfaces.card);
    style.setProperty('--poster-border', palette.surfaces.border);
  }
  root.setAttribute('data-poster-tinted', palette.mode || '1');
  state.dynamicPalette = palette;
  updateDynamicFavicon();
  if (!['album', 'artist', 'playlist', 'smart', 'smart-playlist'].includes(state.view)) {
    applyAmbientColors(palette.rgb, palette.secondaryRgb || palette.rgb);
  }
}

async function syncDynamicAccentFromTrack(track, overrideCoverUrl = null) {
  const seq = ++state.dynamicSeq;
  if (getAccent() !== 'dynamic') return;
  if (!track) {
    state.dynamicSourceRgb = null;
    state.dynamicExtracted = null;
    clearDynamicAccentProps();
    updateDynamicFavicon();
    return;
  }
  const coverUrl = overrideCoverUrl || track.cover || api.coverUrl(track.id, 128);
  if (!coverUrl || coverUrl.endsWith('.svg') || coverUrl.startsWith('data:')) {
    state.dynamicSourceRgb = null;
    state.dynamicExtracted = null;
    clearDynamicAccentProps();
    updateDynamicFavicon();
    return;
  }
  const extracted = await extractCoverPalette(coverUrl);
  if (state.dynamicSeq !== seq || getAccent() !== 'dynamic') return;
  if (!extracted || extracted.isFallback) {
    state.dynamicSourceRgb = null;
    state.dynamicExtracted = null;
    clearDynamicAccentProps();
    updateDynamicFavicon();
    return;
  }
  state.dynamicSourceRgb = extracted.primary;
  state.dynamicExtracted = extracted;
  applyDynamicAccentFromPalette(extracted);
}

function initTheme() {
  const saved = localStorage.getItem('openmusic-theme') || 'system';
  applyTheme(saved, { animate: false });
  if (!_themeMediaBound && window.matchMedia) {
    _themeMediaBound = true;
    const mq = window.matchMedia('(prefers-color-scheme: dark)');
    const onSystemThemeChange = () => {
      if (getThemeMode() === 'system') applyTheme('system', { animate: true });
    };
    if (typeof mq.addEventListener === 'function') mq.addEventListener('change', onSystemThemeChange);
    else if (typeof mq.addListener === 'function') mq.addListener(onSystemThemeChange);
  }
}

function applyTheme(mode, { animate = false } = {}) {
  const normalized = mode === 'dark' || mode === 'light' || mode === 'system' ? mode : 'system';
  const resolved = resolveTheme(normalized);
  const root = document.documentElement;
  if (animate) {
    root.classList.add('theme-transitioning');
    if (_themeTransitionTimer) clearTimeout(_themeTransitionTimer);
    _themeTransitionTimer = setTimeout(() => root.classList.remove('theme-transitioning'), 280);
  }
  root.setAttribute('data-theme-mode', normalized);
  root.setAttribute('data-theme', resolved);
  root.style.colorScheme = resolved;
  localStorage.setItem('openmusic-theme', normalized);
  if (els.menuThemeCurrentName) {
    const suffix = normalized === 'system' ? `（${resolved === 'dark' ? '深色' : '浅色'}）` : '';
    els.menuThemeCurrentName.textContent = `${THEME_MODE_LABELS[normalized]}${suffix}`;
  }
  document.querySelectorAll('[data-theme-mode]').forEach((btn) => {
    const active = btn.dataset.themeMode === normalized;
    btn.classList.toggle('active', active);
    if (btn.getAttribute('role') === 'radio') btn.setAttribute('aria-checked', String(active));
  });
  if (getAccent() === 'dynamic') {
    if ((state.dynamicExtracted || state.dynamicSourceRgb) && player.currentTrack()) {
      applyDynamicAccentFromPalette(state.dynamicExtracted || state.dynamicSourceRgb);
    } else {
      clearDynamicAccentProps();
      applyDefaultAmbient();
      updateDynamicFavicon();
    }
  } else {
    if (!['album', 'artist', 'playlist', 'smart-playlist'].includes(state.view) && !state.stageOpen) {
      applyDefaultAmbient();
    }
    updateDynamicFavicon();
  }
}

function toggleTheme() {
  const order = ['system', 'dark', 'light'];
  const cur = getThemeMode();
  const next = order[(order.indexOf(cur) + 1) % order.length];
  applyTheme(next, { animate: true });
  const resolved = resolveTheme(next);
  const extra = next === 'system' ? `（当前${resolved === 'dark' ? '深色' : '浅色'}）` : '';
  showToast(`外观已切换为：${THEME_MODE_LABELS[next]}${extra}`, 'success');
}

function initAccent() {
  const saved = localStorage.getItem('openmusic-accent') || 'crimson';
  applyAccent(saved, { immediateFavicon: true });
}

function applyAccent(accent, { toast = false, immediateFavicon = false } = {}) {
  const normalized = normalizeAccent(accent);
  const preset = ACCENT_PRESETS[normalized] || ACCENT_PRESETS.crimson;
  state.dynamicSeq += 1;

  if (normalized !== 'dynamic') {
    state.dynamicSourceRgb = null;
    state.dynamicExtracted = null;
    clearDynamicAccentProps();
  }

  document.documentElement.setAttribute('data-accent', normalized);
  localStorage.setItem('openmusic-accent', normalized);

  if (els.menuAccentCurrentName) {
    els.menuAccentCurrentName.textContent = preset.label;
  }
  const settingAccentSelect = $('settingAccentSelect');
  if (settingAccentSelect && settingAccentSelect.value !== normalized) {
    settingAccentSelect.value = normalized;
  }
  const settingAccentDot = $('settingAccentDot');
  if (settingAccentDot) {
    settingAccentDot.className = `accent-swatch-sm ${preset.swatchClass}`;
  }
  document.querySelectorAll('[data-accent-pick]').forEach((btn) => {
    const active = btn.dataset.accentPick === normalized;
    btn.classList.toggle('active', active);
    if (btn.getAttribute('role') === 'radio') btn.setAttribute('aria-checked', String(active));
  });

  const cur = player.currentTrack();
  state._lastAmbientCoverUrl = '';
  if (normalized === 'dynamic') {
    if (cur) {
      syncDynamicAccentFromTrack(cur);
    } else {
      state.dynamicSourceRgb = null;
      state.dynamicExtracted = null;
      clearDynamicAccentProps();
      updateDynamicFavicon({ immediate: immediateFavicon });
      applyDefaultAmbient();
    }
  } else {
    updateDynamicFavicon({ immediate: true });
    if ((state.view === 'home' || state.stageOpen) && cur) {
      applyAmbientFromCover(cur.cover || api.coverUrl(cur.id, 128), { force: true });
    } else {
      applyDefaultAmbient();
    }
  }

  if (toast) {
    const msg = normalized === 'dynamic'
      ? (cur ? '主题色已切换为：跟随封面' : '已开启跟随封面（播放曲目后自动取色）')
      : `主题色已切换为：${preset.label}`;
    showToast(msg, 'success');
  }
}

function toggleAccent() {
  const cur = getAccent();
  const idx = ACCENT_ORDER.indexOf(cur);
  const next = ACCENT_ORDER[(idx + 1) % ACCENT_ORDER.length];
  applyAccent(next, { toast: true });
}

function closeUserMenu() {
  els.userMenuPopover?.classList.add('hidden');
  els.userMenuBtn?.setAttribute('aria-expanded', 'false');
}

function openDrawer(tab) {
  state.drawerTab = tab;
  state.drawerPinnedByUser = true;
  localStorage.setItem('openmusic-now-playing-view', '1');
  els.sideDrawer.classList.remove('hidden');
  els.nowPlayingViewBtn?.classList.toggle('active', tab === 'now');
  els.nowPlayingViewBtn?.setAttribute('aria-pressed', String(tab === 'now'));
  document.querySelectorAll('.drawer-tab').forEach((btn) => {
    btn.classList.toggle('active', btn.dataset.drawer === tab);
  });
  els.drawerNow.classList.toggle('hidden', tab !== 'now');
  els.drawerLyrics.classList.toggle('hidden', tab !== 'lyrics');
  els.drawerQueue.classList.toggle('hidden', tab !== 'queue');
  els.lyricsToggleBtn?.classList.toggle('active', tab === 'lyrics');
  els.queueToggleBtn?.classList.toggle('active', tab === 'queue');
  if (tab === 'now') renderNowPlaying();
  if (tab === 'lyrics') {
    state.drawerManualScrollUntil = 0;
    syncLyricsHighlight((player.audio.currentTime || 0) * 1000, { forceScroll: true });
  }
  ensureLyricsRaf();
}

function closeDrawer() {
  els.sideDrawer.classList.add('hidden');
  state.drawerPinnedByUser = false;
  localStorage.setItem('openmusic-now-playing-view', '0');
  els.nowPlayingViewBtn?.classList.remove('active');
  els.nowPlayingViewBtn?.setAttribute('aria-pressed', 'false');
  els.lyricsToggleBtn?.classList.remove('active');
  els.queueToggleBtn?.classList.remove('active');
  ensureLyricsRaf();
}

function syncDocumentTitle() {
  const cur = player.currentTrack();
  if (cur && cur.title) {
    const prefix = player.audio && !player.audio.paused ? '▶' : '⏸';
    const artistPart = cur.artist ? ` - ${cur.artist}` : '';
    document.title = `${prefix} ${cur.title}${artistPart} · Auralis`;
    return;
  }
  if (state.view === 'home') {
    document.title = '现在就听 · Auralis';
    return;
  }
  const pageTitle = String(state.currentViewTitle || '').trim();
  document.title = pageTitle && pageTitle !== 'Auralis' ? `${pageTitle} · Auralis` : 'Auralis';
}

function syncPlayerIdleState() {
  const hasTrack = Boolean(player.currentTrack());
  els.playerBar?.classList.toggle('is-idle', !hasTrack);
  document.body.classList.toggle('player-idle', !hasTrack);
  if (!hasTrack) {
    const { gradStart, gradEnd } = getActiveBrandColors();
    const uri = buildBrandSvgDataUri(gradStart, gradEnd);
    if (els.playerCover) els.playerCover.src = uri;
    if (els.stageCover) els.stageCover.src = uri;
  }
  syncDocumentTitle();
}

function syncPlayerStarBtn() {
  const cur = player.currentTrack();
  if (!cur) {
    els.playerStarBtn.innerHTML = icon('heart', 17);
    els.playerStarBtn.classList.remove('active');
    if (els.stageStarBtn) {
      els.stageStarBtn.innerHTML = icon('heart', 18);
      els.stageStarBtn.classList.remove('active');
    }
    return;
  }
  const starred = state.starredIds.has(cur.id);
  els.playerStarBtn.innerHTML = icon(starred ? 'heartFill' : 'heart', 17);
  els.playerStarBtn.classList.toggle('active', starred);
  if (els.stageStarBtn) {
    els.stageStarBtn.innerHTML = icon(starred ? 'heartFill' : 'heart', 18);
    els.stageStarBtn.classList.toggle('active', starred);
  }
}

function canonicalTrackKey(artist, title) {
  const nt = String(title || '').trim().toLowerCase().replace(/\s+/g, ' ');
  if (!nt) return '';
  let na = String(artist || '').trim().toLowerCase().replace(/\s+/g, ' ');
  if (na === 'unknown artist' || na === '未知艺人') na = '';
  return `${na}|${nt}`;
}

function isTrackStarredByIdOrMeta(trackId, trackObj = null) {
  if (trackId && state.starredIds.has(trackId)) return true;
  if (trackObj) {
    const ck = trackObj.canonicalKey || canonicalTrackKey(trackObj.artist || trackObj.singer, trackObj.title || trackObj.name);
    if (ck && state.starredCanonicalKeys.has(ck)) return true;
  }
  return false;
}

function playPlayableTracks(tracks, { shuffle = false } = {}) {
  const playable = (tracks || []).filter((t) => !t.unavailable);
  if (!playable.length) {
    showToast('当前列表曲目音源均已离线，可点击「重寻」匹配可用音源', 'info');
    return false;
  }
  const hadQueue = player.queue.length > 0;
  const list = shuffle ? shuffleArray(playable) : playable;
  player.playQueue(list, 0);
  if (hadQueue && player.canUndoQueueChange()) {
    showQueueUndoToast(`已替换为 ${list.length} 首新队列`);
  }
  return true;
}

function buildTrackSnapshot(track) {
  if (!track) return null;
  return {
    title: track.title || '',
    artist: track.artist || '',
    album: track.album || '',
    duration: Math.round(track.duration || 0),
    cover: track.cover || '',
    sourceType: track.sourceType || '',
  };
}

async function toggleStarTrack(trackId, trackObj = null) {
  if (!trackId) return false;
  const resolvedTrack =
    trackObj ||
    state.currentTrackList?.find((t) => t.id === trackId) ||
    (player.currentTrack()?.id === trackId ? player.currentTrack() : null);
  const ck = resolvedTrack ? (resolvedTrack.canonicalKey || canonicalTrackKey(resolvedTrack.artist, resolvedTrack.title)) : '';
  const starred = isTrackStarredByIdOrMeta(trackId, resolvedTrack);
  if (starred) {
    await api.unstarTrack(trackId);
    state.starredIds.delete(trackId);
    if (ck) state.starredCanonicalKeys.delete(ck);
    showToast('已取消收藏');
  } else {
    await api.starTrack(trackId, buildTrackSnapshot(resolvedTrack));
    state.starredIds.add(trackId);
    if (ck) state.starredCanonicalKeys.add(ck);
    showToast('已加入收藏', 'success');
  }
  syncPlayerStarBtn();
  renderNowPlaying();
  document.querySelectorAll(`[data-star-id="${CSS.escape(trackId)}"]`).forEach((btn) => {
    const nowStarred = !starred;
    btn.innerHTML = icon(nowStarred ? 'heartFill' : 'heart', 15);
    btn.classList.toggle('active', nowStarred);
    btn.title = nowStarred ? '取消收藏' : '收藏歌曲';
  });
  return !starred;
}

function nowArtistAboutHtml(data, cur) {
  const ar = data.artist || {};
  const albums = data.albums || [];
  const arName = ar.name || cur.artist || '未知艺人';
  const cover = api.coverUrl(ar.coverId || cur.id, 400);
  const albumTags = albums.slice(0, 3).map((a) => `<button class="now-about-tag" data-about-album="${escapeHtml(a.id)}" type="button">${escapeHtml(a.name)}</button>`).join('');
  return `
    <div class="now-about-head"><span>关于艺人</span><button class="now-about-link" data-about-artist="${escapeHtml(ar.id || cur.artistId || '')}" type="button">查看艺人</button></div>
    <div class="now-about-row">
      <img class="now-about-avatar" src="${cover}" alt="" />
      <div><strong>${escapeHtml(arName)}</strong><span>${Number(ar.albumCount ?? albums.length) || 0} 张专辑 · ${Number(ar.trackCount ?? 0) || 0} 首曲目</span></div>
    </div>
    ${albumTags ? `<div class="now-about-tags">${albumTags}</div>` : ''}
    <p class="now-about-copy">${escapeHtml(cur.genre ? `${cur.genre} 艺人` : '来自你的资料库')} · 在 Auralis 中继续探索更多作品。</p>`;
}

function bindNowArtistAbout(root) {
  root.querySelectorAll('[data-about-artist]').forEach((el) => el.addEventListener('click', () => navigate('artist', { id: el.dataset.aboutArtist })));
  root.querySelectorAll('[data-about-album]').forEach((el) => el.addEventListener('click', () => navigate('album', { id: el.dataset.aboutAlbum })));
}

function loadNowArtistAbout(cur) {
  if (!cur.artistId) return;
  const cached = state.nowArtistCache.get(cur.artistId);
  if (cached) return;
  const seq = state.nowArtistSeq + 1;
  state.nowArtistSeq = seq;
  api.artist(cur.artistId).then((data) => {
    if (state.nowArtistSeq !== seq) return;
    state.nowArtistCache.set(cur.artistId, data);
    const now = player.currentTrack();
    const box = $('nowArtistAbout');
    if (!now || now.artistId !== cur.artistId || !box) return;
    box.innerHTML = nowArtistAboutHtml(data, cur);
    bindNowArtistAbout(box);
  }).catch(() => {
    const box = $('nowArtistAbout');
    if (box) box.innerHTML = `<div class="now-about-head"><span>关于艺人</span></div><p class="now-about-copy">${escapeHtml(cur.artist || '')}</p>`;
  });
}

const REPLACE_QUALITY_KEY = 'openmusic_replace_quality';

function getReplaceQuality() {
  try {
    const saved = localStorage.getItem(REPLACE_QUALITY_KEY);
    if (saved) return normalizeQualityId(saved);
  } catch {}
  return player.downloadQuality;
}

function setReplaceQuality(q) {
  const norm = normalizeQualityId(q || player.downloadQuality);
  try { localStorage.setItem(REPLACE_QUALITY_KEY, norm); } catch {}
  return norm;
}

function describeTrackQuality(track) {
  if (!track) {
    const pref = normalizeQualityId(player.quality);
    const localQ = toLocalStreamQuality(pref);
    const tier = pref === 'hires' ? 'hires' : pref === 'original' ? 'lossless' : pref === 'mp3-320' ? 'high' : 'standard';
    return {
      tier,
      shortLabel: shortUnifiedQuality(pref),
      fullLabel: `全局音质偏好 · ${formatUnifiedQuality(pref)}`,
      format: '',
      bitrate: '',
      size: '',
      sourceLabel: '全局偏好',
      modeLabel: localQ === 'original' ? '原盘直出' : 'FFmpeg 转码',
    };
  }
  const size = track.size ? formatMB(track.size) : '';
  if (track.sourceType === 'lx') {
    const lxQ = String(track.lxQuality || toLxQuality(player.quality) || '').toLowerCase();
    const tier = ['hires', 'flac24bit', 'master', 'atmos'].includes(lxQ)
      ? 'hires'
      : lxQ === 'flac'
        ? 'lossless'
        : lxQ === '320k'
          ? 'high'
          : 'standard';
    const format = track.suffix
      ? String(track.suffix).toUpperCase()
      : (tier === 'hires' || tier === 'lossless' ? 'FLAC' : 'MP3');
    const bitrate = track.bitRate
      ? `${track.bitRate} kbps`
      : (lxQ === '320k' ? '320 kbps' : lxQ === '128k' ? '128 kbps' : '');
    const qLabel = lxQualityLabel(lxQ);
    const shortLabel = tier === 'hires'
      ? 'Hi-Res'
      : tier === 'lossless'
        ? '无损'
        : lxQ === '320k'
          ? '320k'
          : lxQ === '128k'
            ? '128k'
            : (qLabel.replace(/^(省流|标准|极高|无损|母带)\s*/, '') || 'LX');
    return {
      tier,
      shortLabel,
      fullLabel: `LX 在线 · ${qLabel}${bitrate ? ` · ${bitrate}` : ''}`,
      format,
      bitrate,
      size,
      sourceLabel: track.sourceName ? `LX · ${track.sourceName}` : 'LX 在线音源',
      modeLabel: '在线直连',
    };
  }
  const srcSuffix = String(track.suffix || 'AUDIO').toUpperCase();
  const sourceLabel = track.sourceType === 'webdav' ? 'WebDAV 曲库' : track.sourceType === 'subsonic' ? '远程曲库' : '本地曲库';
  const bitRateNum = Number(track.bitRate) || 0;
  const lossless = isLosslessSuffix(track.suffix);
  const isHiRes = lossless && (bitRateNum >= 1500 || Number(track.sampleRate) > 48000 || Number(track.bitDepth) >= 24);

  if (offline.willUseCache(track.id, player.quality)) {
    const cached = offline.getCachedMeta(track.id);
    const cq = normalizeQualityId(cached?.quality || 'original');
    if (toLocalStreamQuality(cq) === 'original') {
      const tier = isHiRes ? 'hires' : lossless ? 'lossless' : bitRateNum >= 256 ? 'high' : 'standard';
      const bitrate = bitRateNum ? `${bitRateNum} kbps` : '';
      return {
        tier,
        shortLabel: isHiRes ? '离线 Hi-Res' : lossless ? '离线无损' : `离线 ${srcSuffix}`,
        fullLabel: `离线下载 · ${srcSuffix}${bitrate ? ` · ${bitrate}` : ''}`,
        format: srcSuffix,
        bitrate,
        size,
        sourceLabel,
        modeLabel: '离线下载',
      };
    }
    const outFmt = cq === 'opus-128' ? 'OPUS' : 'MP3';
    const outBr = cq === 'opus-128' ? '128 kbps' : '320 kbps';
    return {
      tier: cq === 'mp3-320' ? 'high' : 'standard',
      shortLabel: `离线 ${shortUnifiedQuality(cq)}`,
      fullLabel: `离线下载 · ${outFmt} ${outBr}`,
      format: outFmt,
      bitrate: outBr,
      size,
      sourceLabel,
      modeLabel: '离线下载',
    };
  }

  if (offline.willUseAutoCache(track.id, player.quality)) {
    const cached = offline.getAutoCachedMeta(track.id);
    const cq = normalizeQualityId(cached?.quality || 'original');
    if (toLocalStreamQuality(cq) === 'original') {
      const tier = isHiRes ? 'hires' : lossless ? 'lossless' : bitRateNum >= 256 ? 'high' : 'standard';
      const bitrate = bitRateNum ? `${bitRateNum} kbps` : '';
      return {
        tier,
        shortLabel: isHiRes ? '缓存 Hi-Res' : lossless ? '缓存无损' : `缓存 ${srcSuffix}`,
        fullLabel: `本地缓存 · ${srcSuffix}${bitrate ? ` · ${bitrate}` : ''}`,
        format: srcSuffix,
        bitrate,
        size,
        sourceLabel,
        modeLabel: '本地缓存',
      };
    }
    const outFmt = cq === 'opus-128' ? 'OPUS' : 'MP3';
    const outBr = cq === 'opus-128' ? '128 kbps' : '320 kbps';
    return {
      tier: cq === 'mp3-320' ? 'high' : 'standard',
      shortLabel: `缓存 ${shortUnifiedQuality(cq)}`,
      fullLabel: `本地缓存 · ${outFmt} ${outBr}`,
      format: outFmt,
      bitrate: outBr,
      size,
      sourceLabel,
      modeLabel: '本地缓存',
    };
  }

  const localQ = toLocalStreamQuality(player.quality);
  if (localQ !== 'original') {
    const outFmt = localQ === 'opus-128' ? 'OPUS' : 'MP3';
    const outBr = localQ === 'opus-128' ? '128 kbps' : localQ === 'mp3-192' ? '192 kbps' : '320 kbps';
    return {
      tier: localQ === 'mp3-320' ? 'high' : 'standard',
      shortLabel: shortUnifiedQuality(player.quality),
      fullLabel: `FFmpeg 转码 · ${outFmt} ${outBr}（源 ${srcSuffix}）`,
      format: `${outFmt} (源 ${srcSuffix})`,
      bitrate: outBr,
      size,
      sourceLabel,
      modeLabel: 'FFmpeg 转码',
    };
  }

  const tier = isHiRes ? 'hires' : lossless ? 'lossless' : bitRateNum >= 256 ? 'high' : 'standard';
  const bitrate = bitRateNum ? `${bitRateNum} kbps` : '';
  const shortLabel = isHiRes
    ? 'Hi-Res'
    : lossless
      ? '无损'
      : (bitRateNum ? `${srcSuffix} ${bitRateNum}k` : srcSuffix);
  const fullLabel = isHiRes
    ? `Hi-Res 原盘直出 · ${srcSuffix}${bitrate ? ` · ${bitrate}` : ''}`
    : lossless
      ? `无损原盘直出 · ${srcSuffix}${bitrate ? ` · ${bitrate}` : ''}`
      : `原盘直出 · ${srcSuffix}${bitrate ? ` · ${bitrate}` : ''}`;
  return {
    tier,
    shortLabel,
    fullLabel,
    format: srcSuffix,
    bitrate,
    size,
    sourceLabel,
    modeLabel: '原盘直出',
  };
}

function describeActiveQuality(track) {
  const q = describeTrackQuality(track);
  const mode = (q.modeLabel === '离线下载' || q.modeLabel === '本地缓存')
    ? 'offline'
    : q.modeLabel === '在线直连'
      ? 'lx'
      : q.modeLabel === 'FFmpeg 转码'
        ? 'transcode'
        : (q.tier === 'hires' || q.tier === 'lossless')
          ? 'lossless'
          : 'original';
  return {
    pill: q.shortLabel,
    detail: q.fullLabel,
    mode,
    tier: q.tier,
    spec: q,
  };
}

function applyQualityTierClasses(el, tier, isOffline = false) {
  if (!el) return;
  el.classList.toggle('is-hires', tier === 'hires');
  el.classList.toggle('is-lossless', tier === 'lossless');
  el.classList.toggle('is-high', tier === 'high');
  el.classList.toggle('is-standard', tier === 'standard');
  el.classList.toggle('is-offline', Boolean(isOffline));
}

function syncQualityBadge() {
  const cur = player.currentTrack();
  const info = describeActiveQuality(cur);
  const q = info.spec;
  const isOfflineMode = info.mode === 'offline';
  if (els.qualityBadgeBtn) {
    els.qualityBadgeBtn.textContent = info.pill;
    els.qualityBadgeBtn.title = `${info.detail}（点击调整全局音质偏好）`;
    els.qualityBadgeBtn.classList.toggle('is-lossless', info.mode === 'lossless' || q.tier === 'hires');
    els.qualityBadgeBtn.classList.toggle('is-offline', isOfflineMode);
  }
  if (els.playerQualityChip) {
    if (cur) {
      els.playerQualityChip.textContent = q.shortLabel;
      els.playerQualityChip.title = `${q.fullLabel}（点击切换音质）`;
      applyQualityTierClasses(els.playerQualityChip, q.tier, isOfflineMode);
      els.playerQualityChip.classList.remove('hidden');
    } else {
      els.playerQualityChip.classList.add('hidden');
    }
  }
  if (els.stageQualityPill) {
    if (cur) {
      const stageParts = [q.shortLabel];
      if (q.format && !q.shortLabel.toUpperCase().includes(q.format.split(' ')[0])) {
        stageParts.push(q.format.split(' ')[0]);
      }
      if (q.bitrate && !q.shortLabel.includes(q.bitrate.replace(/\s*kbps/i, 'k'))) {
        stageParts.push(q.bitrate);
      }
      els.stageQualityPill.textContent = stageParts.join(' · ');
      els.stageQualityPill.title = `${q.fullLabel}（点击切换音质偏好）`;
      applyQualityTierClasses(els.stageQualityPill, q.tier);
      els.stageQualityPill.classList.remove('hidden');
    } else {
      els.stageQualityPill.classList.add('hidden');
    }
  }
  const lxBtn = $('lxUnifiedQualityBtn');
  if (lxBtn) {
    const dlQ = state.replaceTarget?.track ? getReplaceQuality() : player.downloadQuality;
    lxBtn.textContent = `播放 ${shortUnifiedQuality(player.quality)} · 下载 ${shortUnifiedQuality(dlQ)} ▾`;
  }
}

function closeQualityPopover() {
  els.qualityPopover?.classList.add('hidden');
  els.qualityBadgeBtn?.classList.remove('active');
  els.qualityBadgeBtn?.setAttribute('aria-expanded', 'false');
}

function confirmDownloadDowngradeModal({ title, requestedLabel, actualLabel, actionLabel = '下载' }) {
  const act = actionLabel || '下载';
  return new Promise((resolve) => {
    let settled = false;
    const finish = (ok) => {
      if (settled) return;
      settled = true;
      const remember = $('downgradeRememberChk')?.checked;
      if (ok && remember) setSessionAutoAcceptDowngrade(true);
      closeModal();
      resolve(ok);
    };
    openModal(`
      <div class="downgrade-confirm">
        <h3>未获取到预期高音质</h3>
        <p class="panel-desc" style="margin:8px 0 12px">「<strong>${escapeHtml(title)}</strong>」当前音源暂无 <strong>${escapeHtml(requestedLabel)}</strong>，最高仅获取到 <strong>${escapeHtml(actualLabel)}</strong>。是否改为${escapeHtml(act)} <strong>${escapeHtml(actualLabel)}</strong>？</p>
        <label class="downgrade-remember"><input type="checkbox" id="downgradeRememberChk" /> <span>本次会话不再提示（自动接受降级下载）</span></label>
        <div class="modal-actions" style="margin-top:16px">
          <button type="button" class="btn btn-secondary" id="downgradeCancelBtn">取消</button>
          <button type="button" class="btn btn-primary" id="downgradeOkBtn">${escapeHtml(act)} ${escapeHtml(actualLabel)}</button>
        </div>
      </div>
    `);
    $('downgradeCancelBtn')?.addEventListener('click', () => finish(false));
    $('downgradeOkBtn')?.addEventListener('click', () => finish(true));
    const onBackdrop = (e) => {
      if (e.target === els.modalBackdrop) {
        els.modalBackdrop.removeEventListener('click', onBackdrop);
        finish(false);
      }
    };
    els.modalBackdrop.addEventListener('click', onBackdrop);
  });
}

function renderQualityPopover() {
  if (!els.qualityPopover) return;
  const cur = player.currentTrack();
  const info = describeActiveQuality(cur);
  els.qualityPopover.innerHTML = `
    <div class="quality-popover-head">
      <div>
        <div class="quality-popover-title">全局音质偏好</div>
        <div class="quality-popover-sub">${escapeHtml(info.detail)}</div>
      </div>
      <span class="badge ${info.mode === 'lossless' ? 'badge-accent' : ''}">${escapeHtml(info.pill)}</span>
    </div>
    <div class="quality-popover-sec">
      <div class="quality-popover-label">播放音质（所有音源统一${cur && cur.sourceType !== 'lx' ? ' · 切换即刻生效' : ''}）</div>
      <div class="quality-popover-opts">
        ${UNIFIED_QUALITY_OPTIONS.map((opt) => `
          <button class="quality-pop-item ${player.quality === opt.id ? 'active' : ''}" data-pop-stream-q="${opt.id}" type="button">
            <div>
              <div class="quality-pop-name">${escapeHtml(opt.name)}</div>
              <div class="quality-pop-spec">${escapeHtml(opt.spec)} · ${escapeHtml(opt.hint)}</div>
            </div>
            <span class="quality-pop-check">${player.quality === opt.id ? '✓' : ''}</span>
          </button>`).join('')}
      </div>
    </div>
    <div class="quality-popover-sec">
      <div class="quality-popover-label">在线下载偏好音质（本地曲库直接导出原文件）</div>
      <div class="quality-pill-row">
        ${UNIFIED_QUALITY_OPTIONS.map((opt) => `
          <button class="quality-mini-pill ${player.downloadQuality === opt.id ? 'active' : ''}" data-pop-dl-q="${opt.id}" type="button">${escapeHtml(opt.short)}</button>`).join('')}
      </div>
    </div>
    <div class="quality-popover-foot">
      <button class="btn btn-ghost btn-sm" id="qualityPopoverSettingsBtn" type="button">更多播放与缓存设置 →</button>
    </div>
  `;
  els.qualityPopover.querySelectorAll('[data-pop-stream-q]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const q = btn.dataset.popStreamQ;
      player.setQuality(q, { reloadCurrent: true });
      showToast(`全局播放音质已切换为 ${formatUnifiedQuality(q)}`, 'success');
      renderQualityPopover();
    });
  });
  els.qualityPopover.querySelectorAll('[data-pop-dl-q]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const q = btn.dataset.popDlQ;
      player.setDownloadQuality(q);
      showToast(`在线下载偏好音质已设为 ${formatUnifiedQuality(q)}`, 'success');
      renderQualityPopover();
    });
  });
  $('qualityPopoverSettingsBtn')?.addEventListener('click', () => {
    closeQualityPopover();
    navigate('settings');
  });
}

function extractStreamToken(streamUrl) {
  if (!streamUrl) return '';
  try {
    const u = new URL(streamUrl, window.location.origin);
    return u.searchParams.get('token') || '';
  } catch {
    return '';
  }
}

function closeDownloadQueuePopover() {
  els.downloadQueuePopover?.classList.add('hidden');
  els.downloadQueueBtn?.setAttribute('aria-expanded', 'false');
}

/** Close every popover (optionally keeping one open) and report whether any was open. */
function closeAllPopovers(except) {
  let closed = false;
  const isOpen = (el) => Boolean(el && !el.classList.contains('hidden'));
  if (except !== 'quality' && isOpen(els.qualityPopover)) { closeQualityPopover(); closed = true; }
  if (except !== 'sleep' && isOpen(els.sleepPopover)) { closeSleepPopover(); closed = true; }
  if (except !== 'audioEq' && isOpen(els.audioEqPopover)) { closeAudioEqPopover(); closed = true; }
  if (except !== 'downloadQueue' && isOpen(els.downloadQueuePopover)) { closeDownloadQueuePopover(); closed = true; }
  if (except !== 'connect' && isOpen(els.connectPopover)) { els.connectPopover.classList.add('hidden'); closed = true; }
  if (except !== 'userMenu' && isOpen(els.userMenuPopover)) { closeUserMenu(); closed = true; }
  return closed;
}

function stopDownloadPolling() {
  if (state.downloadPollTimer) {
    clearInterval(state.downloadPollTimer);
    state.downloadPollTimer = null;
  }
}

function isDownloadJobRunning(status) {
  return status === 'queued' || status === 'searching' || status === 'downloading' || status === 'processing' || status === 'uploading';
}

function getActiveDownloadCount(jobs = state.downloadJobs || [], summary = state.downloadSummary) {
  if (summary && typeof summary === 'object' && Number.isFinite(Number(summary.queued)) && Number.isFinite(Number(summary.active))) {
    return Number(summary.queued) + Number(summary.active);
  }
  return jobs.filter((j) => isDownloadJobRunning(j.status)).length;
}

function syncDownloadQueueBadge() {
  const jobs = state.downloadJobs || [];
  const summary = state.downloadSummary;
  const activeCount = getActiveDownloadCount(jobs, summary);
  const totalCount = summary && Number.isFinite(Number(summary.total)) ? Number(summary.total) : jobs.length;
  const showBtn = isAdminUser() && (totalCount > 0 || jobs.length > 0 || activeCount > 0);
  if (els.downloadQueueBtn) {
    els.downloadQueueBtn.classList.toggle('hidden', !showBtn);
    els.downloadQueueBtn.classList.toggle('active', activeCount > 0);
  }
  if (els.downloadQueueBadge) {
    els.downloadQueueBadge.textContent = String(activeCount);
    els.downloadQueueBadge.classList.toggle('hidden', activeCount <= 0);
  }
}

function renderDownloadQueuePopover() {
  const pop = els.downloadQueuePopover;
  if (!pop) return;
  const jobs = state.downloadJobs || [];
  const summary = state.downloadSummary;
  const activeCount = getActiveDownloadCount(jobs, summary);
  const statusLabel = (s) => ({
    queued: '排队中',
    searching: '寻源中',
    downloading: '下载中',
    processing: '处理中',
    uploading: '写入中',
    done: '已完成',
    skipped: '已跳过',
    failed: '失败',
    canceled: '已取消',
  }[s] || s);
  const runningJobs = jobs.filter((j) => isDownloadJobRunning(j.status));
  const failedJobs = jobs.filter((j) => j.status === 'failed' || j.status === 'canceled');
  const doneJobs = jobs.filter((j) => j.status === 'done' || j.status === 'skipped');
  const doneCount = summary
    ? (Number(summary.done) || 0)
    : jobs.filter((j) => j.status === 'done').length;
  const skippedCount = summary
    ? (Number(summary.skipped) || 0)
    : jobs.filter((j) => j.status === 'skipped').length;
  const finishedCount = summary
    ? (Number(summary.done) || 0) + (Number(summary.skipped) || 0) + (Number(summary.canceled) || 0)
    : jobs.filter((j) => j.status === 'done' || j.status === 'skipped' || j.status === 'canceled').length;
  const failedCount = summary
    ? (Number(summary.failed) || 0)
    : jobs.filter((j) => j.status === 'failed').length;
  const curFilter = ['all', 'active', 'failed', 'done'].includes(state.dlQueueFilter) ? state.dlQueueFilter : 'all';
  const filteredJobs = curFilter === 'active'
    ? runningJobs
    : curFilter === 'failed'
      ? failedJobs
      : curFilter === 'done'
        ? doneJobs
        : jobs;
  const INITIAL_VISIBLE = 50;
  const hasOverflow = !state.dlQueueExpanded && filteredJobs.length > INITIAL_VISIBLE;
  const visibleJobs = hasOverflow ? filteredJobs.slice(0, INITIAL_VISIBLE) : filteredJobs;
  const canClearFinished = isAdminUser() && finishedCount > 0;
  const canManageFailed = isAdminUser() && failedCount > 0;
  const showToolbar = (summary && Number(summary.total) > 0) || jobs.length > 0;
  const toolbarHtml = showToolbar
    ? `<div class="dl-pop-toolbar">
        <span class="dl-pop-summary">进行中 ${activeCount} · 完成 ${doneCount}${skippedCount > 0 ? ` · 跳过 ${skippedCount}` : ''} · 失败 ${failedCount}</span>
        ${(canManageFailed || canClearFinished) ? `<div class="dl-pop-toolbar-actions">
          ${canManageFailed ? `<button type="button" class="dl-pop-text-btn" id="dlRetryFailedBtn" title="重新尝试全部失败任务">重试失败</button><button type="button" class="dl-pop-text-btn is-danger" id="dlClearFailedBtn" title="清理全部失败记录">清理失败</button>` : ''}
          ${canClearFinished ? `<button type="button" class="dl-pop-text-btn" id="dlClearFinishedBtn" title="清理已完成、已跳过和已取消的历史记录（不影响排队或下载中的任务）">清理已完成</button>` : ''}
        </div>` : ''}
      </div>
      <div class="dl-filter-tabs" role="tablist" aria-label="下载队列筛选">
        <button type="button" role="tab" aria-selected="${curFilter === 'all'}" class="dl-filter-tab ${curFilter === 'all' ? 'active' : ''}" data-dl-filter="all">全部 (${jobs.length})</button>
        <button type="button" role="tab" aria-selected="${curFilter === 'active'}" class="dl-filter-tab ${curFilter === 'active' ? 'active' : ''}" data-dl-filter="active">进行中 (${runningJobs.length})</button>
        <button type="button" role="tab" aria-selected="${curFilter === 'failed'}" class="dl-filter-tab ${curFilter === 'failed' ? 'active' : ''}" data-dl-filter="failed">失败 (${failedJobs.length})</button>
        <button type="button" role="tab" aria-selected="${curFilter === 'done'}" class="dl-filter-tab ${curFilter === 'done' ? 'active' : ''}" data-dl-filter="done">已完成 (${doneJobs.length})</button>
      </div>`
    : '';
  const refreshSvg = '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 12a9 9 0 1 1-2.64-6.36"/><polyline points="21 3 21 9 15 9"/></svg>';

  pop.innerHTML = `
    <div class="dl-pop-head">
      <span class="dl-pop-title">下载队列${activeCount ? `<span class="dl-pop-badge">${activeCount}</span>` : ''}</span>
      <div class="dl-pop-head-actions">
        <button type="button" class="dl-pop-pill-btn" id="dlUrlExtractBtn" title="从 B站 / YouTube / SoundCloud 等链接提取音频">+ 链接提取</button>
        <button type="button" class="dl-pop-icon-btn" id="dlRefreshJobsBtn" title="刷新" aria-label="刷新下载队列">${refreshSvg}</button>
      </div>
    </div>
    ${toolbarHtml}
    <div class="dl-pop-list">
      ${visibleJobs.length ? visibleJobs.map((job) => {
        const pct = Math.max(0, Math.min(100, Number(job.progress) || (job.status === 'done' ? 100 : 0)));
        const isRunning = isDownloadJobRunning(job.status);
        const isFailed = job.status === 'failed' || job.status === 'canceled';
        const isSkipped = job.status === 'skipped';
        const skipReason = isSkipped ? (job.error || job.reason || job.qualityNote || job.message || '') : '';
        const doneNote = job.status === 'done' ? (job.qualityNote || job.message || '') : '';
        const errText = !isSkipped ? (job.error || '') : '';
        return `
          <div class="dl-job-item is-${escapeHtml(job.status || 'queued')}">
            <div class="dl-job-top">
              <div class="dl-job-meta">
                <div class="dl-job-title">${escapeHtml(job.title || '未知歌曲')}</div>
                <div class="dl-job-sub">${escapeHtml(job.artist || '')}${job.quality ? ` · ${escapeHtml(lxQualityLabel(job.quality))}` : ''} · ${escapeHtml(statusLabel(job.status))}${job.bytesTotal > 0 && isRunning ? ` (${pct}%)` : ''}</div>
                ${skipReason ? `<div class="dl-job-note is-warn">${escapeHtml(skipReason)}</div>` : ''}
                ${errText ? `<div class="dl-job-err">${escapeHtml(errText)}</div>` : ''}
                ${doneNote ? `<div class="dl-job-note is-ok">${escapeHtml(doneNote)}</div>` : ''}
              </div>
              <div class="dl-job-actions">
                ${isFailed ? `<button type="button" class="btn btn-secondary btn-sm dl-item-search-btn" data-dl-manual-search="${escapeHtml(job.id)}" title="手动搜索音源并替换">手动搜源</button><button type="button" class="btn btn-secondary btn-sm" data-dl-retry="${escapeHtml(job.id)}">重试</button>` : ''}
                <button type="button" class="icon-btn" data-dl-cancel="${escapeHtml(job.id)}" title="${isRunning ? '取消下载' : '清除记录'}">✕</button>
              </div>
            </div>
            ${isRunning ? `<div class="dl-job-bar"><div class="dl-job-bar-fill" style="width:${pct}%"></div></div>` : ''}
          </div>`;
      }).join('') : `<div class="dl-pop-empty">${jobs.length ? '当前筛选下暂无任务' : '暂无后台下载任务，可点右上角「+ 链接提取」添加外部音频'}</div>`}
      ${hasOverflow ? `<button type="button" class="btn btn-ghost btn-sm" id="dlExpandAllBtn" style="width:100%;margin-top:6px">展开全部 (${filteredJobs.length} 条)</button>` : (state.dlQueueExpanded && filteredJobs.length > INITIAL_VISIBLE ? `<button type="button" class="btn btn-ghost btn-sm" id="dlCollapseListBtn" style="width:100%;margin-top:6px">收起列表</button>` : '')}
    </div>
  `;
  pop.querySelectorAll('[data-dl-filter]').forEach((tabBtn) => {
    tabBtn.addEventListener('click', (e) => {
      e.stopPropagation();
      state.dlQueueFilter = tabBtn.dataset.dlFilter || 'all';
      state.dlQueueExpanded = false;
      renderDownloadQueuePopover();
    });
  });
  $('dlExpandAllBtn')?.addEventListener('click', (e) => {
    e.stopPropagation();
    state.dlQueueExpanded = true;
    renderDownloadQueuePopover();
  });
  $('dlCollapseListBtn')?.addEventListener('click', (e) => {
    e.stopPropagation();
    state.dlQueueExpanded = false;
    renderDownloadQueuePopover();
  });
  $('dlUrlExtractBtn')?.addEventListener('click', (e) => {
    e.stopPropagation();
    closeDownloadQueuePopover();
    openUrlExtractModal();
  });
  $('dlRefreshJobsBtn')?.addEventListener('click', (e) => {
    e.stopPropagation();
    refreshDownloadJobs();
  });
  $('dlClearFinishedBtn')?.addEventListener('click', async (e) => {
    e.stopPropagation();
    const btn = $('dlClearFinishedBtn');
    if (btn) { btn.disabled = true; btn.textContent = '清理中…'; }
    try {
      const res = await api.clearDownloads('finished');
      showToast(res?.deleted > 0 ? `已清理 ${res.deleted} 条已完成记录` : '没有可清理的已完成记录', 'success');
      await refreshDownloadJobs();
    } catch (err) {
      showToast(`清理失败: ${err.message}`, 'error');
      if (btn) { btn.disabled = false; btn.textContent = '清理已完成'; }
    }
  });
  $('dlClearFailedBtn')?.addEventListener('click', async (e) => {
    e.stopPropagation();
    const btn = $('dlClearFailedBtn');
    if (btn) { btn.disabled = true; btn.textContent = '清理中…'; }
    try {
      const res = await api.clearDownloads('failed');
      showToast(res?.deleted > 0 ? `已清理 ${res.deleted} 条失败记录` : '没有可清理的失败记录', 'success');
      await refreshDownloadJobs();
    } catch (err) {
      showToast(`清理失败: ${err.message}`, 'error');
      if (btn) { btn.disabled = false; btn.textContent = '清理失败'; }
    }
  });
  $('dlRetryFailedBtn')?.addEventListener('click', async (e) => {
    e.stopPropagation();
    const btn = $('dlRetryFailedBtn');
    if (btn) { btn.disabled = true; btn.textContent = '重排中…'; }
    try {
      const res = await api.retryFailedDownloads();
      showToast(res?.retried > 0 ? `已重新排队 ${res.retried} 条失败任务` : '没有可重试的失败任务', 'success');
      await refreshDownloadJobs();
    } catch (err) {
      showToast(`重试失败: ${err.message}`, 'error');
      if (btn) { btn.disabled = false; btn.textContent = '重试失败'; }
    }
  });
  pop.querySelectorAll('[data-dl-manual-search]').forEach((btn) => {
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      const job = jobs.find((j) => j.id === btn.dataset.dlManualSearch);
      if (!job) return;
      closeDownloadQueuePopover();
      const targetId = job.replaceTrackId || job.trackId || '';
      if (targetId && isAdminUser()) {
        enterReplaceTrackSourceMode(
          {
            id: targetId,
            title: job.title || '',
            artist: job.artist || '',
            album: job.album || '',
            sourceId: job.sourceId || '',
            unavailable: true,
          },
          { playlistId: job.playlistId || '' }
        );
      } else {
        const q = `${job.title || ''} ${job.artist || ''}`.trim();
        state.searchTab = 'online';
        state.searchCache = null;
        navigate('search', { q });
      }
    });
  });
  pop.querySelectorAll('[data-dl-retry]').forEach((btn) => {
    btn.addEventListener('click', async (e) => {
      e.stopPropagation();
      try {
        await api.retryDownload(btn.dataset.dlRetry);
        showToast('已重新加入下载队列', 'info');
        startDownloadPolling();
      } catch (err) {
        showToast(`重试失败: ${err.message}`, 'error');
      }
    });
  });
  pop.querySelectorAll('[data-dl-cancel]').forEach((btn) => {
    btn.addEventListener('click', async (e) => {
      e.stopPropagation();
      try {
        await api.cancelDownload(btn.dataset.dlCancel);
        await refreshDownloadJobs();
      } catch (err) {
        showToast(`操作失败: ${err.message}`, 'error');
      }
    });
  });
}

async function refreshDownloadJobs() {
  if (!isAdminUser()) return;
  try {
    const prevActive = getActiveDownloadCount(state.downloadJobs || [], state.downloadSummary);
    const res = await api.listDownloads();
    state.downloadJobs = Array.isArray(res?.jobs) ? res.jobs : [];
    state.downloadSummary = res?.summary && typeof res.summary === 'object' ? res.summary : null;
    const curActive = getActiveDownloadCount(state.downloadJobs, state.downloadSummary);
    syncDownloadQueueBadge();
    if (els.downloadQueuePopover && !els.downloadQueuePopover.classList.contains('hidden')) {
      renderDownloadQueuePopover();
    }
    if (prevActive > 0 && curActive === 0) {
      state.searchCache = null;
      state.localLibraryIndex = null;
      refreshUpgradeBackupsCache().then(() => {
        if (state.view === 'settings' && typeof state._refreshSettingsBackups === 'function') {
          state._refreshSettingsBackups();
        }
      }).catch(() => {});
      const doneCnt = state.downloadSummary
        ? (Number(state.downloadSummary.done) || 0)
        : state.downloadJobs.filter((j) => j.status === 'done').length;
      const skippedCnt = state.downloadSummary
        ? (Number(state.downloadSummary.skipped) || 0)
        : state.downloadJobs.filter((j) => j.status === 'skipped').length;
      const failCnt = state.downloadSummary
        ? (Number(state.downloadSummary.failed) || 0)
        : state.downloadJobs.filter((j) => j.status === 'failed').length;
      if (failCnt > 0 || skippedCnt > 0) {
        const parts = [`完成 ${doneCnt} 首`];
        if (skippedCnt > 0) parts.push(`跳过/拦截 ${skippedCnt} 首`);
        if (failCnt > 0) parts.push(`失败 ${failCnt} 首`);
        showToast(`后台下载已结束：${parts.join('，')}`, doneCnt > 0 ? 'info' : 'error');
      } else {
        showToast(`后台下载已完成（共 ${doneCnt} 首）`, 'success');
      }
    }
    if (curActive === 0) {
      stopDownloadPolling();
    }
  } catch {
    stopDownloadPolling();
  }
}

function startDownloadPolling() {
  refreshDownloadJobs();
  if (state.downloadPollTimer) return;
  state.downloadPollTimer = setInterval(() => {
    refreshDownloadJobs();
  }, 1500);
}

async function enqueueLxBatchDownloads(hits = [], quality = '') {
  if (!Array.isArray(hits) || !hits.length) return;
  const dest = getDownloadDestination();
  if (!isAdminUser() || dest.mode !== 'library') {
    showToast('批量后台下载仅在管理员「保存到本地媒体库」模式下可用', 'info');
    return;
  }
  try {
    const targetsRes = await api.downloadTargets();
    const writableTargets = (targetsRes.targets || []).filter((t) => t.writable);
    const chosen = writableTargets.find((t) => t.id === dest.sourceId) || writableTargets[0];
    if (!chosen) {
      showToast('未检测到可写曲库目录或 WebDAV，请在设置中配置', 'error');
      return;
    }
    const items = hits.map((hit) => {
      const tr = lxHitToTrack(hit);
      return {
        token: hit.token || '',
        quality: quality || toLxQuality(player.downloadQuality),
        sourceId: chosen.id,
        subDir: dest.subDir || '',
        organizeByArtistAlbum: dest.organizeByArtistAlbum !== false,
        saveLyrics: dest.saveLyrics !== false,
        title: tr.title || hit.name || '',
        artist: tr.artist || hit.singer || '',
        album: tr.album || hit.albumName || '',
        duration: Math.round(tr.duration || 0),
        cover: tr.cover || hit.cover || '',
      };
    });
    const res = await api.createDownload({ items });
    const count = res?.jobs?.length || items.length;
    showToast(`已将 ${count} 首歌曲加入后台下载队列`, 'success');
    startDownloadPolling();
  } catch (err) {
    showToast(`批量加入下载队列失败: ${err.message}`, 'error');
  }
}

async function downloadLxTrack({ track, streamUrl = '', actualQ = '', token = '' }) {
  if (!track) return false;
  const dest = getDownloadDestination();
  if (dest.mode === 'library' && isAdminUser()) {
    try {
      const targetsRes = await api.downloadTargets();
      const targets = targetsRes.targets || [];
      const writableTargets = targets.filter((t) => t.writable);
      const chosen = writableTargets.find((t) => t.id === dest.sourceId) || writableTargets[0];
      if (chosen) {
        await api.createDownload({
          token: token || track.lxToken || '',
          streamToken: extractStreamToken(streamUrl),
          quality: actualQ || toLxQuality(player.downloadQuality),
          sourceId: chosen.id,
          subDir: dest.subDir || '',
          organizeByArtistAlbum: dest.organizeByArtistAlbum !== false,
          saveLyrics: dest.saveLyrics !== false,
          title: track.title || '',
          artist: track.artist || '',
          album: track.album || '',
          duration: Math.round(track.duration || 0),
          cover: track.cover || '',
        });
        state.searchCache = null;
        showToast(`已加入后台下载队列：「${track.title}」→ ${chosen.name}`, 'success');
        startDownloadPolling();
        return true;
      }
      showToast('未检测到可写曲库目录或 WebDAV，已改用浏览器下载（可在设置中配置）', 'info');
    } catch (err) {
      const msg = String(err?.message || '');
      if (msg.includes('LX 源') || msg.includes('上游') || msg.includes('非音频') || msg.includes('网页') || msg.includes('拒绝访问') || msg.includes('已失效') || msg.includes('不可用') || msg.includes('HTTP 502')) {
        showToast(msg.includes('LX 源') ? msg : `LX 源接口下载失败：${msg}`, 'error');
        return false;
      }
      showToast(`加入后台下载失败（${msg}），已改用浏览器下载`, 'error');
    }
  }
  if (!streamUrl) {
    showToast('在线音源链接尚未解析，请在搜索结果页点击下载', 'info');
    return false;
  }
  const a = document.createElement('a');
  a.href = streamUrl + (streamUrl.includes('?') ? '&' : '?') + 'download=1';
  a.download = '';
  a.addEventListener('click', (ev) => ev.stopPropagation(), { once: true });
  document.body.appendChild(a);
  a.click();
  a.remove();
  showToast(`已开始浏览器下载「${track.title}」（${lxQualityLabel(actualQ)}）`, 'success');
  return true;
}

async function triggerTrackDownload(track) {
  if (!track) return;
  if (track.unavailable) {
    showToast('该曲目当前音源已离线，请先点击「重寻」匹配可用音源', 'info');
    return;
  }
  if (track.sourceType === 'lx') {
    const wantedLxQ = toLxQuality(player.downloadQuality);
    let streamUrl = track.lxStreamUrl || '';
    let actualQ = track.lxQuality || wantedLxQ;
    if (track.lxToken) {
      try {
        const r = await api.lxResolve(track.lxToken, wantedLxQ);
        if (r && r.streamUrl) {
          streamUrl = r.streamUrl;
          actualQ = r.quality || wantedLxQ;
        }
      } catch (err) {
        if (!streamUrl) {
          const msg = String(err?.message || '无法获取下载地址');
          showToast(msg.includes('LX 源') ? msg : `LX 源接口反馈下载解析失败：${msg}`, 'error');
          return;
        }
      }
    }
    if (!streamUrl && !track.lxToken) {
      showToast('在线音源链接尚未解析，请在搜索结果页点击下载', 'info');
      return;
    }
    if (isLxQualityDowngraded(wantedLxQ, actualQ) && !shouldAutoAcceptDowngrade()) {
      const ok = await confirmDownloadDowngradeModal({
        title: track.title || '该歌曲',
        requestedLabel: lxQualityLabel(wantedLxQ),
        actualLabel: lxQualityLabel(actualQ),
      });
      if (!ok) return;
    } else if (isLxQualityDowngraded(wantedLxQ, actualQ)) {
      showToast(`当前音源无 ${lxQualityLabel(wantedLxQ)}，已自动降级下载 ${lxQualityLabel(actualQ)}`, 'info');
    }
    await downloadLxTrack({ track, streamUrl, actualQ, token: track.lxToken || '' });
    return;
  }
  // Local / WebDAV tracks always export the original file directly without unnecessary transcoding
  const a = document.createElement('a');
  a.href = api.downloadUrl(track.id, 'original');
  a.download = '';
  a.addEventListener('click', (ev) => ev.stopPropagation(), { once: true });
  document.body.appendChild(a);
  a.click();
  a.remove();
  const suffix = String(track.suffix || '原文件').toUpperCase();
  showToast(`已开始下载原文件「${track.title}」（${suffix}）`, 'success');
}

function renderNowPlaying() {
  _podcastNowCtrl = null;
  const cur = player.currentTrack();
  if (!cur) {
    els.drawerNow.innerHTML = `
      <div class="now-empty">
        <div class="now-empty-art" aria-hidden="true">${icon('music', 34)}</div>
        <h3>开始聆听</h3>
        <p>选择一首歌曲，这里会显示正在播放、关于艺人和下一首预告。</p>
        <button class="btn btn-primary btn-sm" id="nowEmptyPlayBtn" type="button">播放全部歌曲</button>
      </div>`;
    $('nowEmptyPlayBtn')?.addEventListener('click', () => {
      const list = state.tracksCache && state.tracksCache.length ? state.tracksCache : [];
      if (list.length) player.playQueue(list, 0); else navigate('tracks');
    });
    return;
  }
  if (cur.isPodcast) {
    const panel = renderPodcastInfoPanel(cur, {
      onSeek: (sec) => player.seekSeconds(sec),
      formatTime,
    });
    els.drawerNow.innerHTML = `
      <div class="now-cover-wrap" id="nowCoverOpenShow" title="查看播客节目">
        <img class="now-cover" src="${escapeHtml(cur.cover || COVER_FALLBACK_URI)}" alt="" />
      </div>
      <div class="now-header-row">
        <div style="min-width:0">
          <h3 class="now-title">${escapeHtml(cur.title)}</h3>
          <p class="now-sub">${cur.podcastId ? `<button class="meta-link" id="nowJumpPodcastBtn" type="button">${escapeHtml(cur.album || cur.artist || '播客')}</button>` : escapeHtml(cur.album || cur.artist || '播客')}</p>
        </div>
      </div>
      <div id="nowPodcastInfoHost">${panel.html}</div>
    `;
    if (cur.podcastId) {
      $('nowCoverOpenShow')?.addEventListener('click', () => navigate('podcast', { id: cur.podcastId }));
      $('nowJumpPodcastBtn')?.addEventListener('click', () => navigate('podcast', { id: cur.podcastId }));
    }
    _podcastNowCtrl = panel.bind($('nowPodcastInfoHost'));
    _podcastNowCtrl?.updateTime?.(player.audio.currentTime || 0);
    return;
  }
  const isStarred = state.starredIds.has(cur.id);
  const nextIdx = player.peekNextIndex();
  const nextTrack = nextIdx >= 0 ? player.queue[nextIdx] : null;
  const artistHtml = cur.artistId
    ? `<button class="meta-link" data-jump-artist="${escapeHtml(cur.artistId)}" type="button">${escapeHtml(cur.artist)}</button>`
    : escapeHtml(cur.artist);
  const albumHtml = cur.album
    ? (cur.albumId
        ? `<button class="meta-link" data-jump-album="${escapeHtml(cur.albumId)}" type="button">${escapeHtml(cur.album)}</button>`
        : escapeHtml(cur.album))
    : '';
  const qInfo = describeActiveQuality(cur);
  const qSpec = qInfo.spec;
  const isCached = offline.isCached(cur.id);
  const dlTitle = cur.sourceType === 'lx'
    ? `下载在线音频（偏好 ${shortUnifiedQuality(player.downloadQuality)}）`
    : '下载原文件';
  const cachedAbout = cur.artistId ? state.nowArtistCache.get(cur.artistId) : null;
  const specRows = [
    qSpec.format ? `<div class="now-audio-spec-item"><span class="now-audio-spec-label">格式</span><strong class="now-audio-spec-val">${escapeHtml(qSpec.format)}</strong></div>` : '',
    qSpec.bitrate ? `<div class="now-audio-spec-item"><span class="now-audio-spec-label">码率</span><strong class="now-audio-spec-val">${escapeHtml(qSpec.bitrate)}</strong></div>` : '',
    qSpec.size ? `<div class="now-audio-spec-item"><span class="now-audio-spec-label">体积</span><strong class="now-audio-spec-val">${escapeHtml(qSpec.size)}</strong></div>` : '',
    `<div class="now-audio-spec-item"><span class="now-audio-spec-label">传输</span><strong class="now-audio-spec-val">${escapeHtml(qSpec.modeLabel)}</strong></div>`,
    `<div class="now-audio-spec-item"><span class="now-audio-spec-label">来源</span><strong class="now-audio-spec-val">${escapeHtml(qSpec.sourceLabel)}</strong></div>`,
  ].filter(Boolean).join('');
  const nowChipClass = [
    'player-quality-chip',
    qSpec.tier === 'hires' ? 'is-hires' : qSpec.tier === 'lossless' ? 'is-lossless' : qSpec.tier === 'high' ? 'is-high' : 'is-standard',
    qInfo.mode === 'offline' ? 'is-offline' : '',
  ].filter(Boolean).join(' ');
  const audioSpecsHtml = `
    <section class="now-audio-specs" aria-label="音频规格">
      <div class="now-audio-specs-head">
        <span>音频规格</span>
        <button class="${nowChipClass}" id="nowQualityBtn" type="button" title="点击调整全局音质偏好">${escapeHtml(qSpec.shortLabel)} ▾</button>
      </div>
      <div class="now-audio-specs-grid">${specRows}</div>
    </section>`;
  const sourceSummaryHtml = `
    <section class="now-about-card" id="nowArtistAbout">
      <div class="now-about-head"><span>曲目信息</span><span class="badge">${escapeHtml(cur.sourceType === 'lx' ? (cur.sourceName || '在线音源') : '本地曲库')}</span></div>
      <div class="now-about-source-card">
        <div class="now-about-source-row"><span>艺人</span><strong>${escapeHtml(cur.artist || '未知艺人')}</strong></div>
        <div class="now-about-source-row"><span>专辑</span><strong>${escapeHtml(cur.album || '未知专辑')}</strong></div>
        <div class="now-about-source-row"><span>音质</span><strong>${escapeHtml(qSpec.fullLabel)}</strong></div>
      </div>
    </section>`;
  const aboutCardHtml = !cur.artistId
    ? sourceSummaryHtml
    : cachedAbout
      ? `<section class="now-about-card" id="nowArtistAbout">${nowArtistAboutHtml(cachedAbout, cur)}</section>`
      : `<section class="now-about-card" id="nowArtistAbout"><div class="now-about-head"><span>关于艺人</span></div><div class="now-about-loading"><i></i><i></i><i></i></div></section>`;
  els.drawerNow.innerHTML = `
    <div class="now-cover-wrap" id="nowCoverOpenStage" title="点击进入沉浸式全屏舞台 (F)">
      <img class="now-cover" src="${cur.cover || api.coverUrl(cur.id, 400)}" alt="" />
      <span class="now-cover-hint">全屏舞台</span>
    </div>
    <div class="now-header-row">
      <div style="min-width:0">
        <h3 class="now-title">${escapeHtml(cur.title)}</h3>
        <p class="now-sub">${albumHtml ? `${artistHtml} · ${albumHtml}` : artistHtml}</p>
      </div>
      <div style="display:flex;gap:4px;flex-shrink:0">
        <button class="icon-btn" id="nowDownloadBtn" title="${escapeHtml(dlTitle)}" type="button">${icon('download', 16)}</button>
        <button class="icon-btn ${isStarred ? 'active' : ''}" id="nowStarBtn" title="${isStarred ? '取消收藏' : '收藏'}">${icon(isStarred ? 'heartFill' : 'heart', 16)}</button>
      </div>
    </div>
    ${audioSpecsHtml}
    <div class="now-quick-actions">
      <button class="now-action-pill" id="nowStageBtn" type="button">全屏舞台</button>
      <button class="now-action-pill" id="nowAddPlBtn" type="button">加入歌单</button>
      ${cur.sourceType !== 'lx' ? `<button class="now-action-pill" id="nowIdentifyBtn" type="button">识别并补全</button>` : ''}
      ${cur.sourceType !== 'lx' ? `<button class="now-action-pill ${isCached ? 'active' : ''}" id="nowCacheBtn" type="button">${isCached ? '已离线缓存' : '离线缓存'}</button>` : ''}
    </div>
    ${aboutCardHtml}
    ${nextTrack
      ? `<div class="next-up-card">
          <div class="next-up-label">下一首播放</div>
          <div class="queue-item" id="nowNextUpItem" style="padding:4px 0">
            <img class="queue-thumb" src="${nextTrack.cover || api.coverUrl(nextTrack.id, 128)}" alt="" />
            <div class="queue-meta">
              <div class="queue-title">${escapeHtml(nextTrack.title)}</div>
              <div class="queue-sub">${escapeHtml(nextTrack.artist)}</div>
            </div>
          </div>
        </div>` : ''}
  `;
  els.drawerNow.querySelector('[data-jump-artist]')?.addEventListener('click', (e) => navigate('artist', { id: e.currentTarget.dataset.jumpArtist }));
  els.drawerNow.querySelector('[data-jump-album]')?.addEventListener('click', (e) => navigate('album', { id: e.currentTarget.dataset.jumpAlbum }));
  $('nowCoverOpenStage')?.addEventListener('click', () => openStage());
  $('nowStageBtn')?.addEventListener('click', () => openStage());
  $('nowAddPlBtn')?.addEventListener('click', () => openAddToPlaylistModal(cur.id, cur));
  $('nowIdentifyBtn')?.addEventListener('click', () => identifyAndComplete(cur));
  $('nowCacheBtn')?.addEventListener('click', async () => {
    try {
      if (offline.isCached(cur.id)) {
        await offline.removeTrack(cur.id);
        showToast('已移除离线缓存');
      } else {
        showToast('正在离线缓存当前歌曲…');
        await offline.cacheTrack(cur, player.quality);
        showToast('已完成离线缓存', 'success');
      }
      syncOfflineUI();
      renderNowPlaying();
    } catch (err) {
      showToast(`缓存操作失败: ${err.message}`, 'error');
    }
  });
  $('nowDownloadBtn')?.addEventListener('click', () => triggerTrackDownload(cur));
  $('nowStarBtn')?.addEventListener('click', () => toggleStarTrack(cur.id, cur).catch((err) => showToast(`操作失败: ${err.message}`, 'error')));
  $('nowQualityBtn')?.addEventListener('click', (e) => {
    e.stopPropagation();
    closeAllPopovers('quality');
    const wasHidden = els.qualityPopover?.classList.contains('hidden');
    els.qualityPopover?.classList.toggle('hidden', !wasHidden);
    els.qualityBadgeBtn?.classList.toggle('active', !!wasHidden);
    els.qualityBadgeBtn?.setAttribute('aria-expanded', String(Boolean(wasHidden)));
    if (wasHidden) renderQualityPopover();
  });
  $('nowNextUpItem')?.addEventListener('click', () => player.next());
  bindNowArtistAbout(els.drawerNow);
  loadNowArtistAbout(cur);
}

function buildConnectDeviceCardsHTML() {
  const rs = state.remoteState;
  const isRemotePlaying = Boolean(rs?.playing);
  const activeId = rs?.activeDeviceId || '';
  const localCur = player.currentTrack();
  const localPlaying = Boolean(localCur && !player.audio.paused);

  return state.connectDevices
    .map((dev) => {
      const isSelf = dev.deviceId === connect.deviceId;
      const isActive = activeId ? dev.deviceId === activeId : Boolean(dev.active);
      const isActivePlaying = isActive && (isSelf ? localPlaying : isRemotePlaying);

      let coverSrc = COVER_FALLBACK_URI;
      let trackLine = '';
      if (isActive && !isSelf && rs?.trackId) {
        coverSrc = rs.currentTrack?.cover || api.coverUrl(rs.trackId, 128);
        const tTitle = rs.title || rs.currentTrack?.title || '未知曲目';
        const tArtist = rs.artist || rs.currentTrack?.artist || '';
        trackLine = `♪ ${tTitle}${tArtist ? ` - ${tArtist}` : ''}`;
      } else if (isSelf && localCur) {
        coverSrc = localCur.cover || (localCur.id ? api.coverUrl(localCur.id, 128) : COVER_FALLBACK_URI);
        trackLine = `♪ ${localCur.title}${localCur.artist ? ` - ${localCur.artist}` : ''}`;
      } else {
        trackLine = `${isSelf ? '当前设备' : (dev.platform || '其他设备')} · ${isActive ? (isActivePlaying ? '正在播放' : '已暂停') : '待命'}`;
      }

      const badgeText = isActive
        ? (isActivePlaying ? '正在播放' : '已暂停')
        : (isSelf ? '当前设备' : '待命');

      let actionsHtml = '';
      if (isActive && !isSelf) {
        actionsHtml = `
          <button type="button" class="remote-ctrl-btn" data-connect-cmd="command_prev" title="远程上一首" aria-label="上一首">⏮</button>
          <button type="button" class="remote-ctrl-btn" data-connect-cmd="${isRemotePlaying ? 'command_pause' : 'command_play'}" title="${isRemotePlaying ? '暂停远程设备' : '继续播放'}" aria-label="${isRemotePlaying ? '暂停' : '播放'}">${isRemotePlaying ? '⏸' : '▶'}</button>
          <button type="button" class="remote-ctrl-btn" data-connect-cmd="command_next" title="远程下一首" aria-label="下一首">⏭</button>
          <button type="button" class="remote-takeover-btn" data-connect-transfer="${escapeHtml(connect.deviceId)}" title="接管到本机播放">接管</button>
        `;
      } else if (!isSelf) {
        actionsHtml = `<button type="button" class="btn btn-secondary btn-sm" data-connect-transfer="${escapeHtml(dev.deviceId)}">投送</button>`;
      } else if (!isActive && activeId && activeId !== connect.deviceId) {
        actionsHtml = `<button type="button" class="remote-takeover-btn" data-connect-transfer="${escapeHtml(connect.deviceId)}">接管至本机</button>`;
      }

      return `
      <div class="connect-device-card ${isActive ? 'active' : ''}">
        <img class="connect-device-cover" src="${escapeHtml(coverSrc)}" alt="" loading="lazy" />
        <div class="connect-device-body">
          <div class="connect-device-top">
            <span class="connect-device-name">${escapeHtml(dev.name || '未知设备')}</span>
            <span class="badge ${isActivePlaying ? 'badge-accent' : ''}">${badgeText}</span>
          </div>
          <div class="connect-device-track" title="${escapeHtml(trackLine)}">${escapeHtml(trackLine)}</div>
        </div>
        ${actionsHtml ? `<div class="connect-device-actions">${actionsHtml}</div>` : ''}
      </div>`;
    })
    .join('');
}

function bindConnectDeviceCardEvents(containerEl, { closePopover = false } = {}) {
  if (!containerEl) return;
  containerEl.querySelectorAll('.connect-device-cover').forEach((img) => {
    img.addEventListener('error', () => {
      if (img.src !== COVER_FALLBACK_URI) img.src = COVER_FALLBACK_URI;
    }, { once: true });
  });
  containerEl.querySelectorAll('[data-connect-cmd]').forEach((btn) => {
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      connect.sendCommand(btn.dataset.connectCmd);
    });
  });
  containerEl.querySelectorAll('[data-connect-transfer]').forEach((btn) => {
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      connect.transferTo(btn.dataset.connectTransfer);
      if (closePopover && els.connectPopover) {
        els.connectPopover.classList.add('hidden');
        els.connectToggleBtn?.setAttribute('aria-expanded', 'false');
      }
      showToast('已发送播放接管指令', 'success');
    });
  });
}

function renderConnectPopover() {
  if (!els.connectPopoverList) return;
  els.connectToggleBtn?.setAttribute('aria-expanded', String(!els.connectPopover.classList.contains('hidden')));
  els.connectStatusDot.textContent = state.connectOnline ? '在线' : '重连中';
  const hasOthers = state.connectDevices.some((d) => d.deviceId !== connect.deviceId);
  els.connectToggleBtn.classList.toggle('active', hasOthers || !els.connectPopover.classList.contains('hidden'));

  if (!state.connectDevices.length) {
    els.connectPopoverList.innerHTML = `<div class="source-meta" style="padding:8px 4px">${state.connectOnline ? '当前仅此设备在线，在其他设备打开 Auralis 即可无缝切换播放。' : '正在发现附近设备…'}</div>`;
    return;
  }

  els.connectPopoverList.innerHTML = buildConnectDeviceCardsHTML();
  bindConnectDeviceCardEvents(els.connectPopoverList, { closePopover: true });
}

function getLyricsOffsetMs(trackId) {
  if (!trackId) return 0;
  const val = Number(state.lyricsOffsets[trackId]);
  return Number.isFinite(val) ? val : 0;
}

function setLyricsOffsetMs(trackId, offsetMs) {
  if (!trackId) return;
  const clamped = Math.max(-15000, Math.min(15000, Math.round(offsetMs)));
  delete state.lyricsOffsets[trackId];
  if (clamped !== 0) {
    state.lyricsOffsets[trackId] = clamped;
  }
  const keys = Object.keys(state.lyricsOffsets);
  if (keys.length > 200) {
    for (const k of keys.slice(0, keys.length - 200)) delete state.lyricsOffsets[k];
  }
  try {
    localStorage.setItem('openmusic_lyrics_offsets', JSON.stringify(state.lyricsOffsets));
  } catch {}
  syncLyricsControlsUI();
  syncLyricsHighlight((player.audio.currentTime || 0) * 1000, { forceScroll: true });
}

function formatOffsetLabel(ms) {
  if (!ms) return '0.0s';
  const sec = (ms / 1000).toFixed(1);
  return ms > 0 ? `+${sec}s` : `${sec}s`;
}

function cycleLyricsFontScale() {
  const order = ['sm', 'md', 'lg'];
  const idx = order.indexOf(state.lyricsFontScale);
  state.lyricsFontScale = order[(idx + 1) % order.length];
  try { localStorage.setItem('openmusic_lyrics_size', state.lyricsFontScale); } catch {}
  syncLyricsControlsUI();
}

function toggleLyricsTranslation() {
  state.lyricsShowTranslation = !state.lyricsShowTranslation;
  try { localStorage.setItem('openmusic_lyrics_trans', state.lyricsShowTranslation ? '1' : '0'); } catch {}
  syncLyricsControlsUI();
}

async function toggleLyricsScript() {
  state.lyricsConvertSimp = !state.lyricsConvertSimp;
  try { localStorage.setItem('openmusic-lyrics-simp', state.lyricsConvertSimp ? '1' : '0'); } catch {}
  syncLyricsControlsUI();
  const cur = player.currentTrack();
  if (cur && !cur.isPodcast) {
    await loadLyrics(cur.id, false, cur, { force: false });
  }
  showToast(state.lyricsConvertSimp ? '歌词已切换为简体显示' : '歌词已切换为原文显示', 'info');
}

function toggleLyricsFocusMode() {
  state.lyricsFocusMode = !state.lyricsFocusMode;
  try { localStorage.setItem('openmusic_lyrics_focus', state.lyricsFocusMode ? '1' : '0'); } catch {}
  syncLyricsControlsUI();
}

function syncLyricsControlsUI(trackOverride = null) {
  const cur = trackOverride || player.currentTrack();
  const offsetMs = getLyricsOffsetMs(cur?.id);
  const sizeLabels = { sm: '小', md: '中', lg: '大' };
  const sizeClass = `lyrics-size-${state.lyricsFontScale || 'md'}`;
  const simpLabel = state.lyricsConvertSimp ? '简' : '原';
  const simpTitle = state.lyricsConvertSimp ? '当前：简体（点击切回原文）' : '当前：原文（点击转为简体）';

  if (els.stageOverlay) {
    els.stageOverlay.classList.toggle('focus-mode', Boolean(state.lyricsFocusMode));
  }
  if (els.stageLyrics) {
    els.stageLyrics.classList.remove('lyrics-size-sm', 'lyrics-size-md', 'lyrics-size-lg');
    els.stageLyrics.classList.add(sizeClass);
    els.stageLyrics.classList.toggle('hide-translations', !state.lyricsShowTranslation);
  }
  if (els.drawerLyrics) {
    els.drawerLyrics.classList.remove('lyrics-size-sm', 'lyrics-size-md', 'lyrics-size-lg');
    els.drawerLyrics.classList.add(sizeClass);
    els.drawerLyrics.classList.toggle('hide-translations', !state.lyricsShowTranslation);
  }
  if (els.stageOffsetResetBtn) {
    els.stageOffsetResetBtn.textContent = formatOffsetLabel(offsetMs);
    els.stageOffsetResetBtn.classList.toggle('active', offsetMs !== 0);
  }
  if (els.stageFontSizeBtn) {
    els.stageFontSizeBtn.textContent = `字号 ${sizeLabels[state.lyricsFontScale] || '中'}`;
  }
  if (els.stageSimpToggleBtn) {
    els.stageSimpToggleBtn.textContent = simpLabel;
    els.stageSimpToggleBtn.title = simpTitle;
    els.stageSimpToggleBtn.classList.toggle('active', Boolean(state.lyricsConvertSimp));
  }
  if (els.stageTransToggleBtn) {
    els.stageTransToggleBtn.classList.toggle('hidden', !state.lyricsModel.hasTranslations);
    els.stageTransToggleBtn.classList.toggle('active', Boolean(state.lyricsShowTranslation));
  }
  if (els.stageFocusToggleBtn) {
    els.stageFocusToggleBtn.classList.toggle('active', Boolean(state.lyricsFocusMode));
  }
  const drawerSimpBtn = $('drawerSimpToggleBtn');
  if (drawerSimpBtn) {
    drawerSimpBtn.textContent = simpLabel;
    drawerSimpBtn.title = simpTitle;
    drawerSimpBtn.classList.toggle('active', Boolean(state.lyricsConvertSimp));
  }
  const drawerTransBtn = $('drawerTransToggleBtn');
  if (drawerTransBtn) {
    drawerTransBtn.classList.toggle('hidden', !state.lyricsModel.hasTranslations);
    drawerTransBtn.classList.toggle('active', Boolean(state.lyricsShowTranslation));
  }
  const drawerSizeBtn = $('drawerFontSizeBtn');
  if (drawerSizeBtn) {
    drawerSizeBtn.textContent = `A${state.lyricsFontScale === 'lg' ? '+' : state.lyricsFontScale === 'sm' ? '−' : ''}`;
  }
  const drawerOffsetBtn = $('drawerOffsetResetBtn');
  if (drawerOffsetBtn) {
    drawerOffsetBtn.textContent = formatOffsetLabel(offsetMs);
    drawerOffsetBtn.classList.toggle('active', offsetMs !== 0);
  }
}

function openLyricsEditorModal(track = player.currentTrack()) {
  if (!track || !track.id) return;
  const currentRaw = state.lyrics?.raw || '';
  openModal(`
    <h3 style="margin:0 0 6px">搜索 / 编辑歌词</h3>
    <p class="panel-desc" style="margin:0 0 12px">调整歌名/艺人重新匹配 LrcLib 候选歌词，或直接粘贴自定义 LRC 文本保存。</p>
    <div class="lrc-search-row">
      <input id="lrcSearchTitle" value="${escapeHtml(track.title || '')}" placeholder="歌名" />
      <input id="lrcSearchArtist" value="${escapeHtml(track.artist || '')}" placeholder="艺人" />
      <button type="button" class="btn btn-secondary btn-sm" id="lrcSearchRunBtn">搜索候选</button>
    </div>
    <div id="lrcCandidatesHost" class="lrc-candidates-host"></div>
    <div class="field" style="margin-top:12px">
      <label>LRC 歌词内容（支持 [mm:ss.xx] 时间轴）</label>
      <textarea id="lrcRawTextarea" class="lrc-editor-textarea" rows="8" placeholder="[00:00.00] 粘贴或从上方候选载入歌词…">${escapeHtml(currentRaw)}</textarea>
    </div>
    <div class="modal-actions">
      <button type="button" class="btn btn-secondary" id="modalCancelBtn">取消</button>
      <button type="button" class="btn btn-primary" id="lrcSaveBtn">保存歌词</button>
    </div>
  `);
  $('modalCancelBtn')?.addEventListener('click', closeModal);
  const candHost = $('lrcCandidatesHost');
  const rawEl = $('lrcRawTextarea');

  const runSearch = async () => {
    const btn = $('lrcSearchRunBtn');
    const title = ($('lrcSearchTitle')?.value || '').trim();
    const artist = ($('lrcSearchArtist')?.value || '').trim();
    if (!title && !artist) return showToast('请输入歌名或艺人', 'error');
    if (btn) { btn.disabled = true; btn.textContent = '搜索中…'; }
    if (candHost) candHost.innerHTML = '<div class="source-meta" style="padding:8px 2px">正在查询 LrcLib 候选歌词…</div>';
    try {
      const res = await api.searchLyrics(track.id, { title, artist });
      const list = Array.isArray(res?.candidates) ? res.candidates : [];
      if (!list.length) {
        if (candHost) candHost.innerHTML = '<div class="source-meta" style="padding:8px 2px">未找到候选歌词，可尝试精简关键词或直接粘贴 LRC。</div>';
        return;
      }
      if (candHost) {
        candHost.innerHTML = list.slice(0, 8).map((c, idx) => `
          <div class="lrc-cand-item">
            <div class="lrc-cand-meta">
              <div class="lrc-cand-title">
                <strong>${escapeHtml(c.title || title)}</strong>
                <span class="badge ${c.synced ? 'badge-accent' : 'badge-muted'}">${c.synced ? '同步' : '纯文本'}</span>
                ${c.duration ? `<span class="source-meta">${formatTime(c.duration)}</span>` : ''}
              </div>
              <div class="source-meta">${escapeHtml(c.artist || '')}${c.album ? ` · ${escapeHtml(c.album)}` : ''}</div>
              ${c.preview ? `<div class="lrc-cand-preview">${escapeHtml(c.preview)}</div>` : ''}
            </div>
            <button type="button" class="btn btn-secondary btn-sm" data-pick-lrc="${idx}">采用</button>
          </div>
        `).join('');
        candHost.querySelectorAll('[data-pick-lrc]').forEach((pickBtn) => {
          pickBtn.addEventListener('click', () => {
            const chosen = list[Number(pickBtn.dataset.pickLrc)];
            if (chosen && rawEl) {
              rawEl.value = chosen.raw || '';
              showToast('已载入候选歌词，点击「保存歌词」生效', 'info');
            }
          });
        });
      }
    } catch (err) {
      if (candHost) candHost.innerHTML = `<div class="source-meta" style="padding:8px 2px;color:var(--accent)">搜索失败：${escapeHtml(err.message)}</div>`;
    } finally {
      if (btn) { btn.disabled = false; btn.textContent = '搜索候选'; }
    }
  };
  $('lrcSearchRunBtn')?.addEventListener('click', runSearch);
  $('lrcSearchTitle')?.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); runSearch(); } });
  $('lrcSearchArtist')?.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); runSearch(); } });
  $('lrcSaveBtn')?.addEventListener('click', async () => {
    const raw = rawEl?.value ?? '';
    const saveBtn = $('lrcSaveBtn');
    if (saveBtn) { saveBtn.disabled = true; saveBtn.textContent = '保存中…'; }
    try {
      const saved = await api.saveLyrics(track.id, raw);
      closeModal();
      setLyricsOffsetMs(track.id, 0);
      if (player.currentTrack()?.id === track.id) {
        state.lyrics = saved || { synced: false, raw, lines: [], source: 'custom' };
        state.lyricsModel = state.lyrics.synced && state.lyrics.lines?.length
          ? buildLyricsModel(state.lyrics.lines, track.duration || player.audio.duration || 0)
          : { entries: [], hasTranslations: false, hasKaraoke: false };
        state.activeLyricIdx = -1;
        renderLyrics();
        if (state.stageOpen) renderStageLyrics();
        syncLyricsControlsUI();
        syncLyricsHighlight((player.audio.currentTime || 0) * 1000, { forceScroll: true });
        ensureLyricsRaf();
      }
      showToast('歌词已保存', 'success');
    } catch (err) {
      showToast(`保存歌词失败: ${err.message}`, 'error');
      if (saveBtn) { saveBtn.disabled = false; saveBtn.textContent = '保存歌词'; }
    }
  });
}

function buildLyricMetaPayload(track, extra = {}) {
  if (!track) return extra;
  return {
    title: track.title || '',
    artist: track.artist || '',
    album: track.album || '',
    duration: Math.round(track.duration || 0),
    ...extra,
  };
}

async function loadLyrics(trackId, scrape = false, trackObj = null, { force = false } = {}) {
  const seq = ++state.lyricsSeq;
  state.activeLyricIdx = -1;
  const tr = trackObj || player.currentTrack();
  if (tr?.isPodcast) {
    state.lyrics = { synced: false, raw: '', lines: [], source: '' };
    state.lyricsModel = { entries: [], hasTranslations: false, hasKaraoke: false };
    renderLyrics();
    if (state.stageOpen) renderStageLyrics();
    return;
  }
  const isLx = tr?.sourceType === 'lx';
  const script = state.lyricsConvertSimp ? 'zh-hans' : 'orig';
  try {
    let res;
    if (scrape || force) {
      res = await api.fetchLyrics(trackId, buildLyricMetaPayload(tr, { force, script }));
    } else if (isLx) {
      res = await api.lyrics(trackId, buildLyricMetaPayload(tr, { scrape: false, script }));
    } else {
      res = await api.lyrics(trackId, { script });
    }
    if (state.lyricsSeq !== seq) return;
    state.lyrics = res || { synced: false, raw: '', lines: [], source: '' };
  } catch {
    const cachedLrc = !isLx ? await offline.getCachedLyrics(trackId).catch(() => null) : null;
    if (state.lyricsSeq !== seq) return;
    state.lyrics = cachedLrc || { synced: false, raw: '', lines: [], source: '' };
  }
  state.lyricsModel = state.lyrics.synced && state.lyrics.lines?.length
    ? buildLyricsModel(state.lyrics.lines, tr?.duration || player.audio.duration || 0)
    : { entries: [], hasTranslations: false, hasKaraoke: false };
  renderLyrics();
  if (state.stageOpen) renderStageLyrics();
  syncLyricsControlsUI();
  syncLyricsHighlight((player.audio.currentTime || 0) * 1000, { forceScroll: true });
  ensureLyricsRaf();
}

function buildLyricEntriesHtml(entries, variant = 'stage') {
  const lineCls = variant === 'stage' ? 'stage-lyric-line' : 'lyrics-line';
  const idxAttr = variant === 'stage' ? 'data-stage-idx' : 'data-idx';
  return entries
    .map((entry, idx) => {
      if (entry.kind === 'interlude') {
        return `<div class="${lineCls} is-interlude" ${idxAttr}="${idx}" data-ms="${entry.timeMs}" data-dist="far" aria-label="间奏">
          <span class="lyric-interlude-dots" aria-hidden="true"><i></i><i></i><i></i></span>
        </div>`;
      }
      const primaryHtml = entry.words && entry.words.length
        ? `<span class="lyric-primary has-karaoke">${entry.words
            .map((w) => `<span class="lyric-word" data-w-start="${w.timeMs}" data-w-end="${w.endMs}">${escapeHtml(w.text)}</span>`)
            .join('')}</span>`
        : `<span class="lyric-primary"><span class="lyric-text">${escapeHtml(entry.text || '♪')}</span></span>`;
      const transHtml = entry.translation
        ? `<span class="lyric-trans">${escapeHtml(entry.translation)}</span>`
        : '';
      const tsHtml = `<span class="lyric-ts" aria-hidden="true">${formatTime(entry.timeMs / 1000)}</span>`;
      return `<div class="${lineCls}" ${idxAttr}="${idx}" data-ms="${entry.timeMs}" data-dist="far">
        <div class="lyric-body">${primaryHtml}${transHtml}</div>
        ${tsHtml}
      </div>`;
    })
    .join('');
}

function buildPlainLyricsHtml(raw, variant = 'stage') {
  const stanzas = parsePlainLyrics(raw);
  const cls = variant === 'stage' ? 'lyrics-plain is-stage' : 'lyrics-plain is-drawer';
  if (!stanzas.length) {
    return `<div class="${cls}"><p class="lyrics-plain-stanza">${escapeHtml(raw)}</p></div>`;
  }
  return `<div class="${cls}">
    <div class="lyrics-plain-badge">纯文本歌词 · 暂不支持逐句滚动</div>
    ${stanzas
      .map((lines) => `<p class="lyrics-plain-stanza">${lines.map((l) => escapeHtml(l)).join('<br />')}</p>`)
      .join('')}
  </div>`;
}

function bindManualScrollGuard(scrollEl, target) {
  if (!scrollEl) return;
  const markManual = () => {
    const until = Date.now() + 5000;
    if (target === 'stage') {
      state.stageManualScrollUntil = until;
      els.stageReturnNowBtn?.classList.remove('hidden');
    } else {
      state.drawerManualScrollUntil = until;
      $('drawerReturnNowBtn')?.classList.remove('hidden');
    }
  };
  scrollEl.addEventListener('wheel', markManual, { passive: true });
  scrollEl.addEventListener('touchstart', markManual, { passive: true });
  scrollEl.addEventListener('touchmove', markManual, { passive: true });
  scrollEl.addEventListener('scroll', () => {
    if (Date.now() < (scrollEl._autoScrollUntil || 0)) return;
    markManual();
  }, { passive: true });
  scrollEl.addEventListener('pointerdown', (e) => {
    if (!e.target.closest('.stage-lyric-line, .lyrics-line')) markManual();
  }, { passive: true });
}

function renderLyrics() {
  _podcastLyricsCtrl = null;
  const { synced, raw, source } = state.lyrics;
  const entries = state.lyricsModel.entries || [];
  const cur = player.currentTrack();

  if (cur?.isPodcast) {
    const panel = renderPodcastInfoPanel(cur, {
      onSeek: (sec) => player.seekSeconds(sec),
      formatTime,
    });
    els.drawerLyrics.innerHTML = `<div class="drawer-lyrics-wrap">${panel.html}</div>`;
    _podcastLyricsCtrl = panel.bind(els.drawerLyrics);
    _podcastLyricsCtrl?.updateTime?.(player.audio.currentTime || 0);
    return;
  }

  const sourceHint = source === 'local' ? '本地 LRC' : source === 'webdav' ? 'WebDAV LRC' : source === 'embedded' ? '内嵌歌词' : source === 'custom' ? '自定义' : source === 'netease' ? '网易云歌词' : source === 'lrclib' || source === 'cache' ? '在线匹配' : '';
  const curOffsetMs = getLyricsOffsetMs(cur?.id);
  const headHtml = cur ? `
    <div class="drawer-lyrics-bar">
      <div class="drawer-lyrics-row-top">
        <span class="drawer-lyrics-src">${escapeHtml(sourceHint || (synced ? '同步歌词' : raw ? '纯文本' : '歌词'))}</span>
        <div class="drawer-lyrics-actions">
          <button class="drawer-tool-btn" id="drawerFontSizeBtn" type="button" title="切换歌词字号">A</button>
          <button class="drawer-tool-btn ${state.lyricsConvertSimp ? 'active' : ''}" id="drawerSimpToggleBtn" type="button" title="${state.lyricsConvertSimp ? '当前：简体（点击切回原文）' : '当前：原文（点击转为简体）'}">${state.lyricsConvertSimp ? '简' : '原'}</button>
          <button class="drawer-tool-btn ${state.lyricsModel.hasTranslations ? '' : 'hidden'} ${state.lyricsShowTranslation ? 'active' : ''}" id="drawerTransToggleBtn" type="button" title="显示 / 隐藏翻译">译</button>
          <button class="drawer-tool-btn" id="drawerEditLyricsBtn" type="button" title="搜索或手动编辑歌词">编辑</button>
          <button class="drawer-tool-btn" id="drawerRefetchBtn" type="button" title="重新搜索在线歌词">重搜</button>
          <button class="drawer-tool-btn" id="drawerOpenStageBtn" type="button" title="沉浸全屏歌词舞台 (F)">全屏</button>
        </div>
      </div>
      ${synced ? `
      <div class="drawer-lyrics-row-offset">
        <span class="drawer-offset-label" title="仅对当前歌曲生效">时间轴</span>
        <div class="drawer-offset-group" title="歌词时间轴微调（仅对当前歌曲生效）">
          <button class="drawer-tool-btn" id="drawerOffsetMinusBtn" type="button" title="歌词提前 0.5 秒（仅对当前歌曲生效）">−0.5s</button>
          <button class="drawer-tool-btn ${curOffsetMs !== 0 ? 'active' : ''}" id="drawerOffsetResetBtn" type="button" title="点击重置偏移（仅对当前歌曲生效）">${formatOffsetLabel(curOffsetMs)}</button>
          <button class="drawer-tool-btn" id="drawerOffsetPlusBtn" type="button" title="歌词延后 0.5 秒（仅对当前歌曲生效）">+0.5s</button>
        </div>
      </div>` : ''}
    </div>` : '';

  let bodyHtml = '';
  if (synced && entries.length) {
    bodyHtml = `
      <div class="drawer-lyrics-scroll" id="drawerLyricsScroll">
        ${buildLyricEntriesHtml(entries, 'drawer')}
      </div>
      <button id="drawerReturnNowBtn" class="lyrics-return-btn is-drawer hidden" type="button">回到当前句</button>`;
  } else if (raw && raw.trim()) {
    bodyHtml = `<div class="drawer-lyrics-scroll is-plain" id="drawerLyricsScroll">${buildPlainLyricsHtml(raw, 'drawer')}</div>`;
  } else {
    bodyHtml = `
      <div class="lyrics-empty-card">
        <div class="lyrics-empty-icon" aria-hidden="true">♪</div>
        <p class="lyrics-empty-title">暂无歌词</p>
        <p class="lyrics-empty-sub">${cur ? `尝试为「${escapeHtml(cur.title)}」在线匹配或手动搜索歌词` : '播放一首歌曲以查看同步歌词'}</p>
        ${cur ? `<div style="display:flex;gap:8px;justify-content:center;flex-wrap:wrap"><button class="btn btn-primary btn-sm" id="scrapeLyricsBtn" type="button">自动匹配歌词</button><button class="btn btn-secondary btn-sm" id="emptyEditLyricsBtn" type="button">搜索 / 编辑</button></div>` : ''}
      </div>`;
  }

  els.drawerLyrics.innerHTML = `<div class="drawer-lyrics-wrap">${headHtml}${bodyHtml}</div>`;
  syncLyricsControlsUI();

  $('drawerOffsetMinusBtn')?.addEventListener('click', () => {
    if (!cur) return;
    setLyricsOffsetMs(cur.id, getLyricsOffsetMs(cur.id) - 500);
  });
  $('drawerOffsetPlusBtn')?.addEventListener('click', () => {
    if (!cur) return;
    setLyricsOffsetMs(cur.id, getLyricsOffsetMs(cur.id) + 500);
  });
  $('drawerOffsetResetBtn')?.addEventListener('click', () => {
    if (!cur) return;
    setLyricsOffsetMs(cur.id, 0);
  });
  $('drawerEditLyricsBtn')?.addEventListener('click', () => openLyricsEditorModal(cur));
  $('emptyEditLyricsBtn')?.addEventListener('click', () => openLyricsEditorModal(cur));
  $('drawerFontSizeBtn')?.addEventListener('click', cycleLyricsFontScale);
  $('drawerSimpToggleBtn')?.addEventListener('click', toggleLyricsScript);
  $('drawerTransToggleBtn')?.addEventListener('click', toggleLyricsTranslation);
  $('drawerOpenStageBtn')?.addEventListener('click', openStage);
  $('drawerRefetchBtn')?.addEventListener('click', async () => {
    if (!cur) return;
    const btn = $('drawerRefetchBtn');
    const prevRaw = state.lyrics?.raw || '';
    if (btn) { btn.disabled = true; btn.textContent = '…'; }
    try {
      await loadLyrics(cur.id, true, cur, { force: true });
      const nextRaw = state.lyrics?.raw || '';
      if (nextRaw && nextRaw !== prevRaw) {
        setLyricsOffsetMs(cur.id, 0);
      }
      showToast(state.lyricsModel.entries.length || state.lyrics.raw ? '已重新匹配歌词' : '未找到更匹配的歌词', state.lyricsModel.entries.length || state.lyrics.raw ? 'success' : 'info');
    } catch (err) {
      showToast(`歌词搜索失败: ${err.message}`, 'error');
    } finally {
      if (btn && btn.isConnected) { btn.disabled = false; btn.textContent = '重搜'; }
    }
  });

  const scrollEl = $('drawerLyricsScroll');
  if (synced && entries.length && scrollEl) {
    bindManualScrollGuard(scrollEl, 'drawer');
    scrollEl.querySelectorAll('.lyrics-line').forEach((el) => {
      el.addEventListener('click', () => {
        const offsetMs = getLyricsOffsetMs(cur?.id);
        const targetMs = Math.max(0, Number(el.dataset.ms) - offsetMs);
        state.drawerManualScrollUntil = 0;
        $('drawerReturnNowBtn')?.classList.add('hidden');
        player.seekSeconds(targetMs / 1000);
      });
    });
    $('drawerReturnNowBtn')?.addEventListener('click', () => {
      state.drawerManualScrollUntil = 0;
      $('drawerReturnNowBtn')?.classList.add('hidden');
      syncLyricsHighlight((player.audio.currentTime || 0) * 1000, { forceScroll: true });
    });
  }

  $('scrapeLyricsBtn')?.addEventListener('click', async () => {
    const btn = $('scrapeLyricsBtn');
    if (!btn || !cur) return;
    btn.disabled = true;
    btn.textContent = '正在匹配歌词…';
    try {
      await loadLyrics(cur.id, true, cur, { force: true });
      if (state.lyricsModel.entries.length || state.lyrics.raw) {
        showToast('已匹配在线歌词', 'success');
      } else {
        showToast('未找到匹配的歌词');
      }
    } catch (err) {
      showToast(`歌词搜索失败: ${err.message}`, 'error');
    }
  });
}

function applyLyricsDepthAndScroll(container, lineSelector, activeIdx, { allowScroll = true, instant = false } = {}) {
  if (!container) return;
  const items = container.querySelectorAll(lineSelector);
  items.forEach((el, i) => {
    const diff = activeIdx < 0 ? 4 : i - activeIdx;
    const abs = Math.abs(diff);
    el.classList.toggle('active', i === activeIdx);
    el.classList.toggle('is-past', activeIdx >= 0 && diff < 0);
    el.dataset.dist = abs === 0 ? '0' : abs === 1 ? '1' : abs === 2 ? '2' : abs === 3 ? '3' : 'far';
    if (i !== activeIdx) {
      el.style.removeProperty('--line-progress');
    }
  });
  if (allowScroll && activeIdx >= 0 && items[activeIdx]) {
    const target = items[activeIdx];
    const isStageFocus = container === els.stageLyrics && Boolean(state.lyricsFocusMode);
    const anchor = isStageFocus ? 0.46 : 0.42;
    const cRect = container.getBoundingClientRect();
    const tRect = target.getBoundingClientRect();
    const delta = (tRect.top - cRect.top) - (container.clientHeight * anchor) + (tRect.height * 0.5);
    container._autoScrollUntil = Date.now() + (instant ? 150 : 750);
    container.scrollTo({
      top: Math.max(0, container.scrollTop + delta),
      behavior: instant ? 'auto' : 'smooth',
    });
  }
}

function updateActiveLineProgress(container, lineSelector, entry, activeIdx, effectiveMs) {
  if (!container || activeIdx < 0 || !entry) return;
  const el = container.querySelectorAll(lineSelector)[activeIdx];
  if (!el) return;
  const progress = computeEntryProgress(entry, effectiveMs);
  el.style.setProperty('--line-progress', `${(progress * 100).toFixed(2)}%`);

  if (entry.kind === 'interlude') {
    const dots = el.querySelectorAll('.lyric-interlude-dots i');
    dots.forEach((dot, i) => {
      const segStart = i / 3;
      const segEnd = (i + 1) / 3;
      const local = Math.max(0, Math.min(1, (progress - segStart) / (segEnd - segStart)));
      dot.style.setProperty('--dot-p', local.toFixed(3));
    });
    return;
  }

  if (entry.words && entry.words.length) {
    const wordEls = el.querySelectorAll('.lyric-word');
    wordEls.forEach((wEl) => {
      const ws = Number(wEl.dataset.wStart) || 0;
      const we = Math.max(ws + 80, Number(wEl.dataset.wEnd) || ws + 300);
      const wp = Math.max(0, Math.min(1, (effectiveMs - ws) / (we - ws)));
      wEl.style.setProperty('--word-p', `${(wp * 100).toFixed(1)}%`);
    });
  }
}

function syncLyricsHighlight(currentMs, { forceScroll = false } = {}) {
  const entries = state.lyricsModel.entries || [];
  if (!state.lyrics.synced || !entries.length) return;
  const cur = player.currentTrack();
  const effectiveMs = currentMs + getLyricsOffsetMs(cur?.id);
  const idx = findActiveLyricIndex(entries, effectiveMs);
  const changed = idx !== state.activeLyricIdx;
  if (changed) state.activeLyricIdx = idx;

  const now = Date.now();
  const drawerScroll = $('drawerLyricsScroll');
  const drawerVisible = !els.sideDrawer.classList.contains('hidden') && state.drawerTab === 'lyrics';
  if (drawerVisible && drawerScroll) {
    if (now > state.drawerManualScrollUntil) {
      $('drawerReturnNowBtn')?.classList.add('hidden');
    }
    if (changed || forceScroll) {
      const allowScroll = forceScroll || now > state.drawerManualScrollUntil;
      applyLyricsDepthAndScroll(drawerScroll, '.lyrics-line', idx, { allowScroll });
    }
    if (idx >= 0) {
      updateActiveLineProgress(drawerScroll, '.lyrics-line', entries[idx], idx, effectiveMs);
    }
  }

  if (state.stageOpen && state.stagePane === 'lyrics' && els.stageLyrics) {
    if (now > state.stageManualScrollUntil) {
      els.stageReturnNowBtn?.classList.add('hidden');
    }
    if (changed || forceScroll) {
      const allowScroll = forceScroll || now > state.stageManualScrollUntil;
      applyLyricsDepthAndScroll(els.stageLyrics, '.stage-lyric-line', idx, { allowScroll });
    }
    if (idx >= 0) {
      updateActiveLineProgress(els.stageLyrics, '.stage-lyric-line', entries[idx], idx, effectiveMs);
    }
  }
}

function shouldRunLyricsRaf() {
  if (player.audio.paused) return false;
  if (!state.lyrics.synced || !(state.lyricsModel.entries || []).length) return false;
  const stageLyricsVisible = state.stageOpen && state.stagePane === 'lyrics';
  const drawerLyricsVisible = !els.sideDrawer.classList.contains('hidden') && state.drawerTab === 'lyrics';
  return stageLyricsVisible || drawerLyricsVisible;
}

function ensureLyricsRaf() {
  if (!shouldRunLyricsRaf()) {
    if (state.lyricsRafId) {
      cancelAnimationFrame(state.lyricsRafId);
      state.lyricsRafId = 0;
    }
    return;
  }
  if (state.lyricsRafId) return;
  const tick = () => {
    if (!shouldRunLyricsRaf()) {
      state.lyricsRafId = 0;
      return;
    }
    syncLyricsHighlight((player.audio.currentTime || 0) * 1000);
    state.lyricsRafId = requestAnimationFrame(tick);
  };
  state.lyricsRafId = requestAnimationFrame(tick);
}

async function startSimilarRadio(seedTrack) {
  if (!seedTrack || !seedTrack.id) return;
  if (seedTrack.sourceType === 'lx') {
    showToast('相似电台目前支持本地及 WebDAV 曲库歌曲', 'info');
    return;
  }
  try {
    const res = await api.similarTracks(seedTrack.id, [seedTrack.id]);
    const sim = (res?.tracks || []).filter((t) => t && t.id && !t.unavailable);
    const list = [seedTrack, ...sim];
    const hadQueue = player.queue.length > 0;
    player.playQueue(list, 0);
    if (hadQueue && player.canUndoQueueChange()) {
      showQueueUndoToast(`已开启「${seedTrack.title}」相似电台（${list.length} 首）`);
    } else {
      showToast(`已开启「${seedTrack.title}」相似电台（${list.length} 首）`, 'success');
    }
  } catch (err) {
    showToast(`获取相似歌曲失败: ${err.message}`, 'error');
  }
}

function renderQueue(queue, currentIndex) {
  if (!queue.length) {
    els.drawerQueue.innerHTML = `<div class="empty-state" style="padding:28px 16px"><p style="margin:0">待播清单为空</p></div>`;
    return;
  }
  const cur = queue[currentIndex];
  const played = currentIndex > 0 ? queue.slice(0, currentIndex) : [];
  const upcoming = queue.slice(currentIndex + 1);
  const remSec = upcoming.reduce((sum, t) => sum + (Number(t.duration) || 0), 0);
  const remLabel = formatTotalDuration(remSec);

  els.drawerQueue.innerHTML = `
    ${
      played.length
        ? `<div class="queue-history-block">
             <button type="button" class="queue-history-toggle" id="queueHistoryToggleBtn" aria-expanded="${state.queueHistoryOpen}">
               <span>刚播过 (${played.length})</span>
               <span class="queue-history-chevron">${state.queueHistoryOpen ? '▾' : '▸'}</span>
             </button>
             <div class="queue-history-list ${state.queueHistoryOpen ? '' : 'hidden'}" id="queueHistoryList">
               ${played.slice(-20).map((tr, i) => {
                 const absIdx = played.length > 20 ? played.length - 20 + i : i;
                 return `
                   <div class="queue-item is-history" data-idx="${absIdx}">
                     <img class="queue-thumb" src="${tr.cover || api.coverUrl(tr.id, 128)}" alt="" loading="lazy" />
                     <div class="queue-meta">
                       <div class="queue-title">${escapeHtml(tr.title)}</div>
                       <div class="queue-sub">${escapeHtml(tr.artist)}${tr.album ? ` · ${escapeHtml(tr.album)}` : ''}</div>
                     </div>
                   </div>`;
               }).join('')}
             </div>
           </div>`
        : ''
    }
    ${
      cur
        ? `<div class="queue-section-head">
             <span>正在播放</span>
             <button class="link-btn" id="saveQueueAsPlBtn" type="button" style="font-size:12px" title="将当前队列保存为新歌单">存为歌单</button>
           </div>
           <div class="queue-item active" data-idx="${currentIndex}">
             <img class="queue-thumb" src="${cur.cover || api.coverUrl(cur.id, 128)}" alt="" loading="lazy" />
             <div class="queue-meta">
               <div class="queue-title">${escapeHtml(cur.title)}</div>
               <div class="queue-sub">${escapeHtml(cur.artist)}${cur.album ? ` · ${escapeHtml(cur.album)}` : ''}</div>
             </div>
             <span class="eq-bars" style="display:inline-flex;flex-shrink:0" aria-hidden="true"><span></span><span></span><span></span></span>
           </div>`
        : ''
    }
    <div class="queue-section-head">
      <span>接下来播放 (${upcoming.length}${remLabel ? ` · ${remLabel}` : ''})</span>
      ${upcoming.length ? `<button class="link-btn" id="clearUpcomingBtn" type="button" style="font-size:12px">清空待播</button>` : ''}
    </div>
    ${
      upcoming.length
        ? upcoming
            .map((tr, offset) => {
              const absIdx = currentIndex + 1 + offset;
              return `
              <div class="queue-item" draggable="true" data-idx="${absIdx}">
                <span class="queue-drag-handle" title="拖动调整顺序" aria-hidden="true">⋮⋮</span>
                <img class="queue-thumb" src="${tr.cover || api.coverUrl(tr.id, 128)}" alt="" loading="lazy" />
                <div class="queue-meta">
                  <div class="queue-title">${escapeHtml(tr.title)}</div>
                  <div class="queue-sub">${escapeHtml(tr.artist)}${tr.album ? ` · ${escapeHtml(tr.album)}` : ''}</div>
                </div>
                <button class="queue-remove-btn" data-remove-q="${absIdx}" title="移出队列" type="button">✕</button>
              </div>`;
            })
            .join('')
        : `<div class="source-meta" style="padding:8px 4px">暂无待播曲目，右键任意歌曲可选择「下一首播放」或「加入待播队列」。</div>`
    }
    <div class="queue-autocontinue-row">
      <div class="queue-autocontinue-info">
        <strong>自动续播相似歌曲</strong>
        <span>队列播完后自动续接风格相近的曲库歌曲</span>
      </div>
      <label class="src-toggle" title="队列播完后自动续播相似歌曲">
        <input type="checkbox" id="queueAutoContinueToggle" ${player.autoContinue ? 'checked' : ''} />
        <span class="src-toggle-track"></span>
      </label>
    </div>
  `;

  $('queueHistoryToggleBtn')?.addEventListener('click', () => {
    state.queueHistoryOpen = !state.queueHistoryOpen;
    $('queueHistoryList')?.classList.toggle('hidden', !state.queueHistoryOpen);
    const btn = $('queueHistoryToggleBtn');
    if (btn) {
      btn.setAttribute('aria-expanded', String(state.queueHistoryOpen));
      const chev = btn.querySelector('.queue-history-chevron');
      if (chev) chev.textContent = state.queueHistoryOpen ? '▾' : '▸';
    }
  });
  $('queueAutoContinueToggle')?.addEventListener('change', (e) => {
    player.setAutoContinue(e.target.checked);
    showToast(e.target.checked ? '已开启自动续播相似歌曲' : '已关闭自动续播');
  });

  $('saveQueueAsPlBtn')?.addEventListener('click', () => {
    openModal(`
      <h3 style="margin:0 0 12px">将当前队列存为歌单</h3>
      <p class="panel-desc" style="margin-top:0">将当前队列中的 ${queue.length} 首曲目保存为一个新歌单。</p>
      <div class="field" style="margin-bottom:16px">
        <label>歌单名称</label>
        <input id="queuePlName" placeholder="例如：今日待播精选" value="待播精选 ${new Date().toLocaleDateString('zh-CN')}" />
      </div>
      <div class="modal-actions" style="flex-wrap:wrap">
        <button class="btn btn-secondary" id="cancelQueuePlBtn" type="button">取消</button>
        <button class="btn btn-primary" id="confirmQueuePlBtn" type="button">保存歌单</button>
      </div>
    `);
    $('cancelQueuePlBtn')?.addEventListener('click', closeModal);
    $('confirmQueuePlBtn')?.addEventListener('click', async () => {
      const name = ($('queuePlName')?.value || '').trim();
      if (!name) return showToast('请输入歌单名称', 'error');
      try {
        const pl = await api.createPlaylist({ name, description: `由当前待播队列保存 (${queue.length} 首)` });
        for (const tr of queue) {
          await api.addTrackToPlaylist(pl.id, tr.id, buildTrackSnapshot(tr));
        }
        closeModal();
        await refreshSidebarPlaylists();
        showToast(`已保存歌单「${name}」`, 'success');
      } catch (err) {
        showToast(`保存失败: ${err.message}`, 'error');
      }
    });
  });

  $('clearUpcomingBtn')?.addEventListener('click', () => {
    player.clearUpcoming();
    showQueueUndoToast('已清空待播队列');
  });

  let dragFromIdx = -1;
  els.drawerQueue.querySelectorAll('.queue-item').forEach((el) => {
    const idx = Number(el.dataset.idx);
    el.addEventListener('click', (e) => {
      if (e.target.closest('[data-remove-q]')) return;
      player.playQueue(queue, idx);
    });
    if (el.draggable) {
      el.addEventListener('dragstart', (e) => {
        dragFromIdx = idx;
        el.classList.add('dragging');
        e.dataTransfer.effectAllowed = 'move';
      });
      el.addEventListener('dragend', () => {
        el.classList.remove('dragging');
        els.drawerQueue.querySelectorAll('.drag-over').forEach((n) => n.classList.remove('drag-over'));
      });
      el.addEventListener('dragover', (e) => {
        e.preventDefault();
        el.classList.add('drag-over');
      });
      el.addEventListener('dragleave', () => {
        el.classList.remove('drag-over');
      });
      el.addEventListener('drop', (e) => {
        e.preventDefault();
        el.classList.remove('drag-over');
        if (dragFromIdx >= 0 && dragFromIdx !== idx) {
          player.moveInQueue(dragFromIdx, idx);
        }
        dragFromIdx = -1;
      });
    }
  });

  els.drawerQueue.querySelectorAll('[data-remove-q]').forEach((btn) => {
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      player.removeFromQueue(Number(btn.dataset.removeQ));
    });
  });
}

function highlightPlayingRows() {
  const cur = player.currentTrack();
  document.querySelectorAll('.track-row').forEach((row) => {
    row.classList.toggle('playing', Boolean(cur && row.dataset.trackId === cur.id));
  });
}

async function refreshStarredIds() {
  try {
    const res = await api.starred();
    const list = res.tracks || [];
    state.starredIds = new Set(list.map((t) => t.id));
    state.starredCanonicalKeys = new Set(list.map((t) => t.canonicalKey || canonicalTrackKey(t.artist, t.title)).filter(Boolean));
    syncPlayerStarBtn();
  } catch {
    // ignore
  }
}

function applySidebarCollapse(collapsed) {
  state.sidebarCollapsed = Boolean(collapsed);
  els.appShell?.classList.toggle('sidebar-collapsed', state.sidebarCollapsed);
  localStorage.setItem('openmusic-sidebar-collapsed', state.sidebarCollapsed ? '1' : '0');
}

function setStickyPlayContext(actionFn) {
  state.stickyPlayAction = typeof actionFn === 'function' ? actionFn : null;
  const top = els.mainScroll ? els.mainScroll.scrollTop : 0;
  els.stickyPlayBtn?.classList.toggle('hidden', !state.stickyPlayAction || top <= 180);
}

function getSelectedTracks() {
  if (!state.selectedTrackIds.size) return [];
  return state.currentTrackList.filter((t) => state.selectedTrackIds.has(t.id));
}

function syncBatchBar(rootEl = els.viewContainer) {
  const count = state.selectedTrackIds.size;
  if (els.batchCountLabel) els.batchCountLabel.textContent = `已选 ${count} 首`;
  els.batchActionBar?.classList.toggle('hidden', count < 2);
  rootEl.querySelectorAll('.track-row').forEach((row) => {
    row.classList.toggle('selected', state.selectedTrackIds.has(row.dataset.trackId));
  });
}

function clearSelection() {
  state.selectedTrackIds.clear();
  state.lastSelectedIdx = -1;
  syncBatchBar();
}

async function openBatchAddToPlaylistModal(trackIds) {
  await refreshSidebarPlaylists();
  if (!state.playlists.length) {
    showToast('请先创建一个播放列表');
    openNewPlaylistModal();
    return;
  }
  openModal(`
    <h3 style="margin:0 0 14px">将 ${trackIds.length} 首歌曲添加到播放列表</h3>
    <div style="display:flex;flex-direction:column;gap:8px">
      ${state.playlists
        .map(
          (pl) => `<button class="btn btn-secondary" style="text-align:left" data-batch-pl="${escapeHtml(pl.id)}">${escapeHtml(pl.name)} (${pl.trackCount})</button>`
        )
        .join('')}
    </div>
    <div class="modal-actions">
      <button type="button" class="btn btn-secondary" id="modalCancelBtn">关闭</button>
    </div>
  `);
  $('modalCancelBtn')?.addEventListener('click', closeModal);
  els.modalCard.querySelectorAll('[data-batch-pl]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const plId = btn.dataset.batchPl;
      let added = 0;
      for (const tid of trackIds) {
        const tr = state.currentTrackList?.find((t) => t.id === tid) || null;
        try {
          await api.addTrackToPlaylist(plId, tid, buildTrackSnapshot(tr));
          added++;
        } catch {
          // continue
        }
      }
      closeModal();
      clearSelection();
      showToast(`已将 ${added} 首歌曲加入播放列表`, 'success');
      refreshSidebarPlaylists();
    });
  });
}

function captureFocus() {
  const el = document.activeElement;
  if (el && el !== document.body && typeof el.focus === 'function') {
    state.lastFocusedEl = el;
  }
}

function restoreFocus() {
  const el = state.lastFocusedEl;
  state.lastFocusedEl = null;
  if (el && el.isConnected && typeof el.focus === 'function') {
    el.focus({ preventScroll: true });
  }
}

function setStageMobileTab(tab) {
  const next = tab === 'lyrics' || tab === 'queue' ? tab : 'cover';
  state.stageMobileTab = next;
  els.stageOverlay?.setAttribute('data-mobile-tab', next);
  els.stageOverlay?.querySelectorAll('[data-stage-mobile-tab]').forEach((btn) => {
    const active = btn.dataset.stageMobileTab === next;
    btn.classList.toggle('active', active);
    btn.setAttribute('aria-selected', String(active));
  });
  if (next === 'lyrics') {
    setStagePane('lyrics');
  } else if (next === 'queue') {
    setStagePane('queue');
  }
  ensureLyricsRaf();
}

function openStage() {
  if (!player.currentTrack()) {
    showToast('请先选择一首歌曲播放');
    return;
  }
  closeAllPopovers();
  closeContextMenu();
  captureFocus();
  const wasOpen = state.stageOpen;
  state.stageOpen = true;
  state.stageManualScrollUntil = 0;
  els.stageReturnNowBtn?.classList.add('hidden');
  els.stageOverlay?.classList.remove('hidden');
  setStageMobileTab(state.stageMobileTab || 'cover');
  if (!wasOpen) {
    try {
      window.history.pushState({ ...(window.history.state || {}), auralisStage: true }, '', window.location.hash || '#home');
      state._stagePushedHistory = true;
    } catch {
      state._stagePushedHistory = false;
    }
  }
  renderStage();
  ensureLyricsRaf();
  els.stageCloseBtn?.focus({ preventScroll: true });
}

function closeStage({ fromPopState = false, skipHistoryBack = false } = {}) {
  if (!state.stageOpen) return;
  state.stageOpen = false;
  closeAllPopovers();
  if (els.stageOverlay) {
    els.stageOverlay.style.transform = '';
    els.stageOverlay.style.transition = '';
    els.stageOverlay.classList.add('hidden');
  }
  if (!fromPopState && !skipHistoryBack && state._stagePushedHistory) {
    state._stagePushedHistory = false;
    state._ignoringStagePop = true;
    try {
      window.history.back();
    } catch {
      state._ignoringStagePop = false;
    }
  } else {
    state._stagePushedHistory = false;
  }
  ensureLyricsRaf();
  restoreFocus();
}

function syncStageControls() {
  els.stageShuffleBtn?.classList.toggle('active', Boolean(player.shuffle));
  syncRepeatButtons();
  syncVolumeUI();
}

function setStagePane(pane) {
  state.stagePane = pane === 'queue' ? 'queue' : 'lyrics';
  els.stageLyricsTabBtn?.classList.toggle('active', state.stagePane === 'lyrics');
  els.stageQueueTabBtn?.classList.toggle('active', state.stagePane === 'queue');
  els.stageLyricsWrap?.classList.toggle('hidden', state.stagePane !== 'lyrics');
  els.stageQueue?.classList.toggle('hidden', state.stagePane !== 'queue');
  if (state.stagePane === 'queue') {
    renderStageQueue();
  } else {
    state.stageManualScrollUntil = 0;
    els.stageReturnNowBtn?.classList.add('hidden');
    syncLyricsHighlight((player.audio.currentTime || 0) * 1000, { forceScroll: true });
  }
  ensureLyricsRaf();
}

function renderStageQueue() {
  if (!els.stageQueue) return;
  const queue = player.queue || [];
  const curIdx = player.currentIndex;
  if (!queue.length) {
    els.stageQueue.innerHTML = `<div style="color:rgba(255,255,255,0.55);font-size:15px;padding:18px">待播队列为空</div>`;
    return;
  }
  const upcomingCount = Math.max(0, queue.length - curIdx - 1);
  els.stageQueue.innerHTML = `
    <div class="stage-queue-head">
      <span>共 ${queue.length} 首 · 待播 ${upcomingCount} 首</span>
      ${upcomingCount ? `<button class="stage-q-clear-btn" id="stageClearUpcomingBtn" type="button">清空待播</button>` : ''}
    </div>
    ${queue
      .map((tr, idx) => `
        <div class="stage-queue-item ${idx === curIdx ? 'active' : ''}" data-stage-q="${idx}">
          <img class="queue-thumb" src="${tr.cover || api.coverUrl(tr.id, 128)}" alt="" loading="lazy" />
          <div class="queue-meta">
            <div class="queue-title" style="color:#fff">${escapeHtml(tr.title)}</div>
            <div class="queue-sub" style="color:rgba(255,255,255,0.68)">${escapeHtml(tr.artist)}${tr.album ? ` · ${escapeHtml(tr.album)}` : ''}</div>
          </div>
          ${idx === curIdx
            ? `<span class="badge badge-accent">播放中</span>`
            : `<span class="track-duration-cell" style="color:rgba(255,255,255,0.55)">${tr.duration ? formatTime(tr.duration) : ''}</span>
               <button class="stage-q-remove-btn" data-stage-rm="${idx}" title="移出队列" type="button">✕</button>`}
        </div>`)
      .join('')}
  `;
  $('stageClearUpcomingBtn')?.addEventListener('click', () => {
    player.clearUpcoming();
    showToast('已清空待播队列');
  });
  els.stageQueue.querySelectorAll('[data-stage-q]').forEach((el) => {
    el.addEventListener('click', (e) => {
      if (e.target.closest('[data-stage-rm]')) return;
      player.playQueue(queue, Number(el.dataset.stageQ));
    });
  });
  els.stageQueue.querySelectorAll('[data-stage-rm]').forEach((btn) => {
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      player.removeFromQueue(Number(btn.dataset.stageRm));
    });
  });
}

function renderStage() {
  if (!els.stageOverlay) return;
  const cur = player.currentTrack();
  if (!cur) return;
  const cover = cur.cover || api.coverUrl(cur.id, 800);
  els.stageCover.src = cover;
  const bgUrl = `url("${cover.replace(/"/g, '%22')}")`;
  if (els.stageBgLayerA) els.stageBgLayerA.style.backgroundImage = bgUrl;
  if (els.stageBgLayerB) els.stageBgLayerB.style.backgroundImage = bgUrl;
  els.stageTitle.textContent = cur.title;
  const artistHtml = cur.artistId
    ? `<button class="meta-link" data-stage-artist="${escapeHtml(cur.artistId)}" type="button">${escapeHtml(cur.artist)}</button>`
    : escapeHtml(cur.artist);
  const albumHtml = cur.album
    ? (cur.albumId
        ? `<button class="meta-link" data-stage-album="${escapeHtml(cur.albumId)}" type="button">${escapeHtml(cur.album)}</button>`
        : escapeHtml(cur.album))
    : '';
  els.stageSub.innerHTML = albumHtml ? `${artistHtml} · ${albumHtml}` : artistHtml;
  els.stageSub.querySelector('[data-stage-artist]')?.addEventListener('click', (e) => {
    const id = e.currentTarget.dataset.stageArtist;
    closeStage({ skipHistoryBack: true });
    navigate('artist', { id });
  });
  els.stageSub.querySelector('[data-stage-album]')?.addEventListener('click', (e) => {
    const id = e.currentTarget.dataset.stageAlbum;
    closeStage({ skipHistoryBack: true });
    navigate('album', { id });
  });
  const starred = state.starredIds.has(cur.id);
  els.stageStarBtn.textContent = starred ? '♥' : '♡';
  els.stageStarBtn.classList.toggle('active', starred);
  const playing = !player.audio.paused;
  els.stagePlayIcon.innerHTML = playing
    ? '<path fill="currentColor" d="M6 19h4V5H6v14zm8-14v14h4V5h-4z"/>'
    : '<path fill="currentColor" d="M8 5v14l11-7z"/>';
  const curSec = Number.isFinite(player.audio.currentTime) ? player.audio.currentTime : 0;
  const durSec = Number.isFinite(player.audio.duration) ? player.audio.duration : 0;
  if (els.stageCurrentTime) els.stageCurrentTime.textContent = formatTime(curSec);
  if (els.stageDurationTime) els.stageDurationTime.textContent = formatTime(durSec);
  if (els.stageSeekBar) {
    const ratio = durSec > 0 ? curSec / durSec : 0;
    els.stageSeekBar.value = String(Math.round(ratio * 1000));
    updateRangeFill(els.stageSeekBar, ratio);
  }
  syncStageControls();
  syncQualityBadge();
  syncLyricsControlsUI();
  applyAmbientFromCover(cover);
  renderStageLyrics();
  renderStageQueue();
  setStagePane(state.stagePane);
}

function renderStageLyrics() {
  if (!els.stageLyrics) return;
  const cur = player.currentTrack();
  const { synced, raw } = state.lyrics;
  const entries = state.lyricsModel.entries || [];
  els.stageReturnNowBtn?.classList.add('hidden');
  if (synced && entries.length) {
    els.stageLyrics.classList.remove('is-plain');
    els.stageLyrics.innerHTML = buildLyricEntriesHtml(entries, 'stage');
    els.stageLyrics.querySelectorAll('.stage-lyric-line').forEach((el) => {
      el.addEventListener('click', () => {
        const offsetMs = getLyricsOffsetMs(cur?.id);
        const targetMs = Math.max(0, Number(el.dataset.ms) - offsetMs);
        state.stageManualScrollUntil = 0;
        els.stageReturnNowBtn?.classList.add('hidden');
        player.seekSeconds(targetMs / 1000);
      });
    });
    syncLyricsHighlight((player.audio.currentTime || 0) * 1000, { forceScroll: true });
    return;
  }
  if (raw && raw.trim()) {
    els.stageLyrics.classList.add('is-plain');
    els.stageLyrics.innerHTML = buildPlainLyricsHtml(raw, 'stage');
    return;
  }
  els.stageLyrics.classList.add('is-plain');
  els.stageLyrics.innerHTML = `<div class="lyrics-empty-card is-stage">
    <div class="lyrics-empty-icon" aria-hidden="true">♪</div>
    <p class="lyrics-empty-title">暂无同步歌词</p>
    <p class="lyrics-empty-sub">${cur ? `可尝试为「${escapeHtml(cur.title)}」在线搜索匹配歌词` : '选择一首歌曲开始聆听'}</p>
    ${cur ? `<button class="btn btn-primary btn-sm" id="stageScrapeLyricsBtn" type="button">搜索在线歌词</button>` : ''}
  </div>`;
  $('stageScrapeLyricsBtn')?.addEventListener('click', async () => {
    const btn = $('stageScrapeLyricsBtn');
    if (!btn || !cur) return;
    btn.disabled = true;
    btn.textContent = '正在匹配歌词…';
    try {
      await loadLyrics(cur.id, true, cur, { force: true });
      if (state.lyricsModel.entries.length || state.lyrics.raw) {
        showToast('已匹配在线歌词', 'success');
      } else {
        showToast('未找到匹配的歌词');
      }
    } catch (err) {
      showToast(`歌词搜索失败: ${err.message}`, 'error');
    }
  });
}

function openCmdPalette() {
  closeAllPopovers();
  closeContextMenu();
  captureFocus();
  state.cmdOpen = true;
  els.cmdPaletteBackdrop?.classList.remove('hidden');
  if (els.cmdPaletteInput) {
    els.cmdPaletteInput.value = '';
    els.cmdPaletteInput.focus();
  }
  renderCmdPalette('');
}

function closeCmdPalette() {
  state.cmdOpen = false;
  els.cmdPaletteBackdrop?.classList.add('hidden');
  restoreFocus();
}

function highlightCmdItem() {
  els.cmdPaletteList?.querySelectorAll('.cmd-item').forEach((el, idx) => {
    const active = idx === state.cmdActiveIdx;
    el.classList.toggle('active', active);
    if (active) el.scrollIntoView({ block: 'nearest' });
  });
}

async function execCmdItem(item, { shiftKey = false } = {}) {
  closeCmdPalette();
  if (!item) return;
  if (item.kind === 'track') {
    if (shiftKey) {
      player.playNext(item.data);
      showToast(`已将「${item.data.title}」插队到下一首`, 'success');
    } else {
      playSingleSearchTrack(item.data);
    }
  } else if (item.kind === 'artist') {
    navigate('artist', { id: item.data.id });
  } else if (item.kind === 'album') {
    navigate('album', { id: item.data.id });
  } else if (item.kind === 'playlist') {
    navigate('playlist', { id: item.data.id });
  } else if (item.kind === 'action') {
    item.run();
  }
}

async function renderCmdPalette(rawQuery) {
  if (!els.cmdPaletteList) return;
  const myCmdSeq = ++state.cmdSeq;
  const q = String(rawQuery || '').trim();
  const primaryActions = [
    { kind: 'action', title: player.audio.paused ? '继续播放' : '暂停播放', sub: '快捷播放 · Space', run: () => player.togglePlay() },
    { kind: 'action', title: '下一首', sub: '快捷播放 · Shift + →', run: () => player.next() },
    { kind: 'action', title: player.shuffle ? '关闭随机播放' : '开启随机播放', sub: '快捷播放 · S', run: () => { const on = player.toggleShuffle(); els.shuffleBtn.classList.toggle('active', on); syncStageControls(); showToast(on ? '已开启随机播放' : '已关闭随机播放'); } },
    { kind: 'action', title: '睡眠定时 30 分钟', sub: '30 分钟后自动暂停播放', run: () => { player.setSleepTimer(30); showToast('已设置 30 分钟后自动暂停', 'success'); } },
    { kind: 'action', title: '沉浸式全屏歌词舞台', sub: '快捷键 F', run: () => openStage() },
    { kind: 'action', title: '新建播放列表', sub: '创建自定义歌单', run: () => openNewPlaylistModal() },
    { kind: 'action', title: '从链接提取音频', sub: '粘贴 B站 / YouTube / SoundCloud 等链接提取入库', run: () => openUrlExtractModal() },
  ];
  const navActions = [
    { kind: 'action', title: '前往首页（现在就听）', sub: '页面跳转 · home', run: () => navigate('home') },
    { kind: 'action', title: '前往专辑', sub: '页面跳转 · albums', run: () => navigate('albums') },
    { kind: 'action', title: '前往艺人', sub: '页面跳转 · artists', run: () => navigate('artists') },
    { kind: 'action', title: '前往歌曲', sub: '页面跳转 · tracks', run: () => navigate('tracks') },
    { kind: 'action', title: '前往歌单', sub: '页面跳转 · playlists', run: () => navigate('playlists') },
    { kind: 'action', title: '前往听歌统计', sub: '页面跳转 · stats', run: () => navigate('stats') },
    { kind: 'action', title: '前往离线曲库', sub: '页面跳转 · offline', run: () => navigate('offline') },
    { kind: 'action', title: '前往搜索与浏览', sub: '快捷键 /', run: () => navigate('search', { q: '' }) },
    { kind: 'action', title: '前往设置', sub: '媒体目录、外观、音质与设备管理 · ⌘,', run: () => navigate('settings') },
  ];
  const quickActions = [
    ...primaryActions,
    ...navActions,
    ...(isAdminUser() ? [{ kind: 'action', title: '扫描更新曲库', sub: '增量扫描索引新增音乐文件', run: () => triggerScan() }] : []),
    { kind: 'action', title: '切换主题强调色', sub: '绯红 / 松石绿 / 靛蓝 / 琥珀金 / 跟随封面', run: () => toggleAccent() },
    { kind: 'action', title: '切换外观模式', sub: '跟随系统 / 深色 / 浅色', run: () => toggleTheme() },
  ];

  const items = [];
  if (!q) {
    for (const pl of state.playlists.slice(0, 5)) {
      items.push({ kind: 'playlist', title: pl.name, sub: `播放列表 · ${pl.trackCount} 首`, cover: pl.coverId ? api.coverUrl(pl.coverId, 128) : COVER_FALLBACK_URI, data: pl });
    }
    primaryActions.forEach((a) => items.push(a));
  } else {
    const res = await api.search({ q, limit: 8 }).catch(() => ({ artists: [], tracks: [], albums: [], playlists: [] }));
    if (state.cmdSeq !== myCmdSeq || !state.cmdOpen) return;
    for (const ar of (res.artists || []).slice(0, 3)) {
      items.push({ kind: 'artist', title: ar.name, sub: `艺人 · ${ar.albumCount} 张专辑 · ${ar.trackCount} 首`, cover: api.coverUrl(ar.coverId || ar.id, 128), round: true, data: ar });
    }
    for (const tr of (res.tracks || []).slice(0, 6)) {
      items.push({ kind: 'track', title: tr.title, sub: `歌曲 · ${tr.artist}${tr.album ? ` · ${tr.album}` : ''}`, cover: api.coverUrl(tr.id, 128), data: tr });
    }
    for (const al of (res.albums || []).slice(0, 4)) {
      items.push({ kind: 'album', title: al.name, sub: `专辑 · ${al.artist}`, cover: api.coverUrl(al.coverId || al.id, 128), data: al });
    }
    for (const pl of (res.playlists || []).slice(0, 3)) {
      items.push({ kind: 'playlist', title: pl.name, sub: `播放列表 · ${pl.trackCount} 首`, cover: pl.coverId ? api.coverUrl(pl.coverId, 128) : COVER_FALLBACK_URI, data: pl });
    }
    const lower = q.toLowerCase();
    for (const a of quickActions) {
      if (a.title.toLowerCase().includes(lower) || a.sub.toLowerCase().includes(lower)) {
        items.push(a);
      }
    }
    items.push({ kind: 'action', title: `在搜索页查看「${q}」全部结果`, sub: '包含歌词匹配与在线音源', run: () => { saveSearchHistory(q); state.search = q; if (els.globalSearch) els.globalSearch.value = q; navigate('search', { q }); } });
  }

  state.cmdItems = items;
  state.cmdActiveIdx = 0;

  if (!items.length) {
    els.cmdPaletteList.innerHTML = `<div class="source-meta" style="padding:18px;text-align:center">未找到匹配「${escapeHtml(q)}」的结果</div>`;
    return;
  }

  const sectionLabels = { artist: '艺人', track: '歌曲', album: '专辑', playlist: '播放列表', action: '快捷命令' };
  let lastKind = '';
  els.cmdPaletteList.innerHTML = items
    .map((it, idx) => {
      const heading = it.kind !== lastKind
        ? `<div class="cmd-section-label">${sectionLabels[it.kind] || '其他'}</div>`
        : '';
      lastKind = it.kind;
      return `${heading}
      <button class="cmd-item ${idx === 0 ? 'active' : ''}" data-cmd-idx="${idx}" type="button">
        ${it.cover ? `<img class="cmd-item-thumb" ${it.round ? 'style="border-radius:50%"' : ''} src="${it.cover}" alt="" />` : `<span class="cmd-item-thumb" style="display:inline-flex;align-items:center;justify-content:center;font-size:15px">⌘</span>`}
        <div class="cmd-item-meta">
          <div class="cmd-item-title">${q ? highlightQuery(it.title, q) : escapeHtml(it.title)}</div>
          <div class="cmd-item-sub">${escapeHtml(it.sub)}</div>
        </div>
        ${it.kind === 'track' ? `<span class="badge">播放</span>` : it.kind === 'artist' ? `<span class="badge">艺人</span>` : it.kind === 'album' ? `<span class="badge">专辑</span>` : ''}
      </button>`;
    })
    .join('');

  els.cmdPaletteList.querySelectorAll('[data-cmd-idx]').forEach((btn) => {
    btn.addEventListener('click', (e) => {
      const idx = Number(btn.dataset.cmdIdx);
      execCmdItem(state.cmdItems[idx], { shiftKey: e.shiftKey });
    });
    btn.addEventListener('mouseenter', () => {
      state.cmdActiveIdx = Number(btn.dataset.cmdIdx);
      highlightCmdItem();
    });
  });
}

function openEditPlaylistModal(playlist) {
  if (!playlist || !playlist.id) return;
  openModal(`
    <h3 style="margin:0 0 14px">编辑播放列表</h3>
    <div class="field" style="margin-bottom:12px">
      <label>歌单名称</label>
      <input id="editPlName" value="${escapeHtml(playlist.name || '')}" placeholder="输入歌单名称" />
    </div>
    <div class="field" style="margin-bottom:18px">
      <label>简介（可选）</label>
      <input id="editPlDesc" value="${escapeHtml(playlist.description || '')}" placeholder="写一句关于这张歌单的描述…" />
    </div>
    <div class="modal-actions" style="flex-wrap:wrap">
      <button class="btn btn-secondary" id="cancelEditPlBtn" type="button">取消</button>
      <button class="btn btn-primary" id="confirmEditPlBtn" type="button">保存修改</button>
    </div>
  `);
  $('cancelEditPlBtn')?.addEventListener('click', closeModal);
  $('confirmEditPlBtn')?.addEventListener('click', async () => {
    const name = ($('editPlName')?.value || '').trim();
    const description = ($('editPlDesc')?.value || '').trim();
    if (!name) return showToast('歌单名称不能为空', 'error');
    try {
      await api.updatePlaylist(playlist.id, { name, description });
      closeModal();
      await refreshSidebarPlaylists();
      showToast('已更新歌单信息', 'success');
      if (state.view === 'playlist' && state.params?.id === playlist.id) {
        renderPlaylistDetail(playlist.id, { preserveScroll: true });
      }
    } catch (err) {
      showToast(`更新失败: ${err.message}`, 'error');
    }
  });
}

function renderSidebarPlaylistsDOM() {
  const kw = state.sidebarFilter || '';
  const list = kw
    ? state.playlists.filter((pl) => pl.name.toLowerCase().includes(kw))
    : state.playlists;
  const activePlId = state.view === 'playlist' ? state.params?.id : '';
  const likedActive = state.view === 'smart-playlist' && state.params?.id === 'smart-starred';
  const likedPinHtml = !kw
    ? `<div class="pl-nav-item pl-liked-pin ${likedActive ? 'active' : ''}" id="sidebarLikedSongs" role="button" tabindex="0" title="我喜欢的歌曲 (${state.starredIds.size} 首)">
         <span class="pl-liked-badge" aria-hidden="true">♥</span>
         <div class="pl-nav-meta">
           <div class="pl-nav-name">我的收藏</div>
           <div class="pl-nav-count">智能歌单 · ${state.starredIds.size} 首</div>
         </div>
       </div>`
    : '';

  els.sidebarPlaylists.innerHTML = likedPinHtml + list
    .map(
      (pl) => `
      <div class="pl-nav-item ${activePlId === pl.id ? 'active' : ''}" data-playlist-id="${escapeHtml(pl.id)}" role="button" tabindex="0" title="${escapeHtml(pl.name)} (${pl.trackCount} 首)">
        <div class="pl-nav-thumb-wrap">
          <img class="pl-nav-thumb" src="${pl.coverId ? api.coverUrl(pl.coverId, 128) : COVER_FALLBACK_URI}" alt="" loading="lazy" />
          <button class="pl-nav-quick-play" data-pl-quick-play="${escapeHtml(pl.id)}" title="立即播放" type="button">▶</button>
        </div>
        <div class="pl-nav-meta">
          <div class="pl-nav-name">${escapeHtml(pl.name)}</div>
          <div class="pl-nav-count">歌单 · ${pl.trackCount} 首</div>
        </div>
      </div>`
    )
    .join('');

  $('sidebarLikedSongs')?.addEventListener('click', () => navigate('smart-playlist', { id: 'smart-starred' }));
  $('sidebarLikedSongs')?.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); navigate('smart-playlist', { id: 'smart-starred' }); }
  });

  els.sidebarPlaylists.querySelectorAll('[data-playlist-id]').forEach((btn) => {
    const plId = btn.dataset.playlistId;
    const plObj = state.playlists.find((p) => p.id === plId);
    btn.addEventListener('click', (e) => {
      if (e.target.closest('[data-pl-quick-play]')) return;
      navigate('playlist', { id: plId });
    });
    btn.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); navigate('playlist', { id: plId }); }
    });
    btn.querySelector('[data-pl-quick-play]')?.addEventListener('click', async (e) => {
      e.stopPropagation();
      try {
        const res = await api.playlist(plId);
        playPlayableTracks(res.tracks || []);
      } catch (err) {
        showToast(`播放失败: ${err.message}`, 'error');
      }
    });
    btn.addEventListener('contextmenu', (e) => {
      e.preventDefault();
      if (!plObj || !els.contextMenu) return;
      const menu = els.contextMenu;
      menu.innerHTML = `
        <button class="context-menu-item" id="sbCtxPlay" type="button">立即播放</button>
        <button class="context-menu-item" id="sbCtxEdit" type="button">编辑名称与简介</button>
        <div class="context-menu-sep"></div>
        <button class="context-menu-item danger" id="sbCtxDelete" type="button">删除歌单</button>
      `;
      menu.classList.remove('hidden');
      const menuRect = menu.getBoundingClientRect();
      menu.style.left = `${Math.max(8, Math.min(e.clientX, window.innerWidth - menuRect.width - 8))}px`;
      menu.style.top = `${Math.max(8, Math.min(e.clientY, window.innerHeight - menuRect.height - 8))}px`;
      $('sbCtxPlay')?.addEventListener('click', async () => {
        closeContextMenu();
        const res = await api.playlist(plId).catch(() => null);
        if (res) playPlayableTracks(res.tracks || []);
      });
      $('sbCtxEdit')?.addEventListener('click', () => {
        closeContextMenu();
        openEditPlaylistModal(plObj);
      });
      $('sbCtxDelete')?.addEventListener('click', () => {
        closeContextMenu();
        openConfirmModal({
          title: '删除播放列表',
          message: `确定要删除播放列表「${plObj.name}」吗？该操作不会删除本地音频文件。`,
          confirmText: '确认删除',
          danger: true,
          onConfirm: async () => {
            await api.deletePlaylist(plObj.id);
            showToast('已删除播放列表', 'success');
            await refreshSidebarPlaylists();
            if (state.view === 'playlist' && state.params?.id === plObj.id) navigate('playlists');
          },
        });
      });
    });
    btn.addEventListener('dragover', (e) => {
      if (e.dataTransfer.types.includes('application/x-openmusic-tracks')) {
        e.preventDefault();
        e.dataTransfer.dropEffect = 'copy';
        btn.classList.add('drop-target');
      }
    });
    btn.addEventListener('dragleave', () => btn.classList.remove('drop-target'));
    btn.addEventListener('drop', async (e) => {
      e.preventDefault();
      btn.classList.remove('drop-target');
      const raw = e.dataTransfer.getData('application/x-openmusic-tracks');
      if (!raw) return;
      try {
        const ids = JSON.parse(raw);
        if (!Array.isArray(ids) || !ids.length) return;
        let added = 0;
        for (const tid of ids) {
          const tr = state.currentTrackList?.find((t) => t.id === tid) || null;
          await api.addTrackToPlaylist(plId, tid, buildTrackSnapshot(tr));
          added++;
        }
        showToast(`已拖入 ${added} 首歌曲到歌单`, 'success');
        await refreshSidebarPlaylists();
      } catch (err) {
        showToast(`添加失败: ${err.message}`, 'error');
      }
    });
  });
}

async function refreshSidebarPlaylists() {
  try {
    const res = await api.playlists();
    state.playlists = res.playlists || [];
    renderSidebarPlaylistsDOM();
  } catch (err) {
    console.warn('playlists load failed', err);
  }
}

function syncHistoryButtons() {
  if (els.navBackBtn) els.navBackBtn.disabled = state.historyIdx <= 0;
  if (els.navForwardBtn) els.navForwardBtn.disabled = state.historyIdx >= state.history.length - 1;
}

function goBack() {
  if (state.historyIdx <= 0) return;
  if (state.history[state.historyIdx] && els.mainScroll) {
    state.history[state.historyIdx].scrollTop = els.mainScroll.scrollTop;
  }
  // Delegate to browser history so hash/popstate stay in sync with app history.
  window.history.back();
}

function goForward() {
  if (state.historyIdx >= state.history.length - 1) return;
  if (state.history[state.historyIdx] && els.mainScroll) {
    state.history[state.historyIdx].scrollTop = els.mainScroll.scrollTop;
  }
  window.history.forward();
}

function syncHistoryFromPopState(route) {
  const match = (entry) =>
    entry &&
    entry.view === route.view &&
    JSON.stringify(entry.params || {}) === JSON.stringify(route.params || {});
  let targetIdx = -1;
  if (match(state.history[state.historyIdx - 1])) targetIdx = state.historyIdx - 1;
  else if (match(state.history[state.historyIdx + 1])) targetIdx = state.historyIdx + 1;
  else targetIdx = state.history.findIndex(match);

  if (targetIdx >= 0) {
    state.historyIdx = targetIdx;
    return state.history[targetIdx].scrollTop || 0;
  }
  // Unknown entry (e.g., hash edited manually): append as a new history entry.
  state.history = state.history.slice(0, state.historyIdx + 1);
  state.history.push({ view: route.view, params: { ...route.params }, scrollTop: 0 });
  if (state.history.length > 40) state.history.shift();
  state.historyIdx = state.history.length - 1;
  return 0;
}

function renderSkeleton(kind = 'grid') {
  if (!els.viewContainer) return;
  if (kind === 'detail') {
    els.viewContainer.innerHTML = `
      <div class="skeleton-hero">
        <div class="skeleton-hero-cover skeleton-shimmer"></div>
        <div class="skeleton-hero-lines">
          <div class="skeleton-line skeleton-shimmer" style="width:48%;height:28px"></div>
          <div class="skeleton-line skeleton-shimmer" style="width:30%"></div>
          <div class="skeleton-line skeleton-shimmer" style="width:22%;height:36px;border-radius:999px"></div>
        </div>
      </div>
      <div class="skeleton-rows">
        ${Array.from({ length: 6 }, () => '<div class="skeleton-row skeleton-shimmer"></div>').join('')}
      </div>`;
    return;
  }
  if (kind === 'table') {
    els.viewContainer.innerHTML = `<div class="skeleton-rows">
      ${Array.from({ length: 8 }, () => '<div class="skeleton-row skeleton-shimmer"></div>').join('')}
    </div>`;
    return;
  }
  if (kind === 'settings') {
    els.viewContainer.innerHTML = `
      <div class="settings-tabs" style="margin-bottom:14px">
        ${Array.from({ length: 4 }, () => '<span class="skeleton-line skeleton-shimmer" style="width:78px;height:30px;border-radius:999px;display:inline-block"></span>').join('')}
      </div>
      <div class="skeleton-rows" style="gap:12px">
        <div class="skeleton-row skeleton-shimmer" style="height:128px;border-radius:14px"></div>
        <div class="skeleton-row skeleton-shimmer" style="height:168px;border-radius:14px"></div>
      </div>`;
    return;
  }
  els.viewContainer.innerHTML = `<div class="skeleton-grid">
    ${Array.from({ length: 8 }, () => '<div class="skeleton-card"></div>').join('')}
  </div>`;
}

function encodeRouteHash(view, params = {}) {
  const v = encodeURIComponent(view || 'home');
  if (params?.id) return `#${v}/${encodeURIComponent(params.id)}`;
  if (params?.q) return `#${v}?q=${encodeURIComponent(params.q)}`;
  return `#${v}`;
}

function safeDecodeURIComponent(value) {
  try {
    return decodeURIComponent(value);
  } catch {
    return value;
  }
}

function parseRouteHash() {
  const raw = (window.location.hash || '').replace(/^#/, '').trim();
  if (!raw) return { view: 'home', params: {} };
  const [pathPart, queryPart] = raw.split('?');
  const segments = pathPart.split('/').filter(Boolean);
  let view = safeDecodeURIComponent(segments[0] || 'home');
  // Canonicalize legacy alias used by the smart-playlist renderer.
  if (view === 'smart') view = 'smart-playlist';
  const validViews = new Set([
    'home', 'albums', 'album', 'artists', 'artist', 'tracks', 'stats', 'offline',
    'playlists', 'playlist', 'smart-playlist', 'podcasts', 'podcast', 'search', 'settings',
  ]);
  if (!validViews.has(view)) return { view: 'home', params: {} };
  const params = {};
  if (segments[1]) params.id = safeDecodeURIComponent(segments[1]);
  if (queryPart) {
    const sp = new URLSearchParams(queryPart);
    const q = sp.get('q');
    if (q) params.q = q;
  }
  return { view, params };
}

let skeletonTimer = null;

function cancelPendingSkeleton() {
  if (skeletonTimer) {
    clearTimeout(skeletonTimer);
    skeletonTimer = null;
  }
}

function setViewHtml(html, { preserveScroll = false } = {}) {
  cancelPendingSkeleton();
  const prevScroll = preserveScroll && els.mainScroll ? els.mainScroll.scrollTop : 0;
  els.viewContainer.classList.toggle('no-rise', Boolean(preserveScroll));
  els.viewContainer.innerHTML = html;
  if (preserveScroll && els.mainScroll) {
    els.mainScroll.scrollTop = prevScroll;
    requestAnimationFrame(() => {
      if (els.mainScroll) els.mainScroll.scrollTop = prevScroll;
    });
  }
}

async function navigate(view, params = {}, opts = {}) {
  cancelPendingSkeleton();
  if (view !== 'search') state.replaceTarget = null;
  els.viewContainer?.classList.remove('no-rise');
  closeContextMenu();
  closeAllPopovers();
  clearSelection();
  setStickyPlayContext(null);
  const myNavSeq = ++state.navSeq;
  if (!opts.fromHistory) {
    if (state.historyIdx >= 0 && state.history[state.historyIdx] && els.mainScroll) {
      state.history[state.historyIdx].scrollTop = els.mainScroll.scrollTop;
    }
    const prev = state.history[state.historyIdx];
    const sameAsCurrent = prev && prev.view === view && JSON.stringify(prev.params || {}) === JSON.stringify(params || {});
    if (opts.replaceState && state.historyIdx >= 0 && state.history[state.historyIdx]) {
      state.history[state.historyIdx] = { view, params: { ...params }, scrollTop: 0 };
    } else if (!sameAsCurrent) {
      state.history = state.history.slice(0, state.historyIdx + 1);
      state.history.push({ view, params: { ...params }, scrollTop: 0 });
      if (state.history.length > 40) {
        state.history.shift();
      }
      state.historyIdx = state.history.length - 1;
    }
  }
  if (!opts.fromHash) {
    const nextHash = encodeRouteHash(view, params);
    if (window.location.hash !== nextHash) {
      if (opts.replaceState) {
        window.history.replaceState({ view, params }, '', nextHash);
      } else {
        window.history.pushState({ view, params }, '', nextHash);
      }
    }
  }
  syncHistoryButtons();

  if (!isPodcastsEnabled() && (view === 'podcasts' || view === 'podcast')) {
    view = 'home';
    params = {};
  }
  state.view = view;
  state.params = params || {};
  const isDetailView = ['album', 'artist', 'playlist', 'smart-playlist', 'podcast'].includes(view);
  if (isDetailView) {
    document.body.dataset.detailView = '1';
  } else {
    delete document.body.dataset.detailView;
  }
  if (view !== 'tracks' && tracksScrollObserver) {
    tracksScrollObserver.disconnect();
    tracksScrollObserver = null;
  }
  const librarySubViews = new Set(['library', 'albums', 'album', 'artists', 'artist', 'tracks', 'playlists', 'playlist', 'smart-playlist', 'offline']);
  document.querySelectorAll('.nav-item[data-view], .mobile-nav-item[data-view], .nav-label-btn[data-view]').forEach((btn) => {
    const isMobileLib = btn.classList.contains('mobile-nav-item') && btn.dataset.view === 'library' && librarySubViews.has(view);
    const isMatch = isMobileLib || btn.dataset.view === view || (view === 'podcast' && btn.dataset.view === 'podcasts');
    btn.classList.toggle('active', isMatch);
  });
  renderSidebarPlaylistsDOM();

  if (!opts.silent) {
    const skKind = view === 'settings'
      ? 'settings'
      : ['album', 'artist', 'playlist', 'smart-playlist', 'podcast'].includes(view)
        ? 'detail'
        : ['tracks', 'search'].includes(view)
          ? 'table'
          : 'grid';
    skeletonTimer = setTimeout(() => {
      skeletonTimer = null;
      if (state.navSeq === myNavSeq) renderSkeleton(skKind);
    }, 150);
  }

  try {
    if (view === 'home') await renderHome();
    else if (view === 'library') await renderLibraryHub();
    else if (view === 'albums') await renderAlbums();
    else if (view === 'album') await renderAlbumDetail(params.id);
    else if (view === 'artists') await renderArtists();
    else if (view === 'artist') await renderArtistDetail(params.id);
    else if (view === 'tracks') await renderTracks();
    else if (view === 'stats') await renderStats();
    else if (view === 'offline') await renderOfflineLibrary();
    else if (view === 'playlists') await renderPlaylistsView();
    else if (view === 'playlist') await renderPlaylistDetail(params.id);
    else if (view === 'smart-playlist') await renderSmartPlaylistDetail(params.id);
    else if (view === 'podcasts') await renderPodcastsHome(podcastHelpers());
    else if (view === 'podcast') await renderPodcastShowDetail(params.id, podcastHelpers());
    else if (view === 'settings') await renderSettings();
    else if (view === 'search') await renderSearch(params.q !== undefined ? params.q : state.search, opts);
    if (view !== 'offline' && state.isOffline && navigator.onLine !== false) {
      setOfflineMode(false, { silent: true });
    }
  } catch (err) {
    cancelPendingSkeleton();
    if (state.navSeq !== myNavSeq) return;
    const msg = String(err?.message || '');
    const isNetErr = navigator.onLine === false || err?.name === 'TypeError' || /Failed to fetch|NetworkError|Load failed|HTTP 50[234]/i.test(msg);
    if (isNetErr) {
      setOfflineMode(true);
      await renderOfflineLibrary({ autoFallback: true });
    } else {
      setViewHtml(`
        <div class="empty-state">
          <h3>加载页面失败</h3>
          <p>${escapeHtml(msg || '请检查服务端状态后重试')}</p>
          <button class="btn btn-primary btn-sm" id="retryViewBtn" type="button">重试</button>
        </div>`);
      $('retryViewBtn')?.addEventListener('click', () => navigate(view, params, { replaceState: true }));
    }
  } finally {
    if (state.navSeq === myNavSeq) cancelPendingSkeleton();
  }

  if (state.navSeq !== myNavSeq) return;
  if (els.mainScroll) {
    els.mainScroll.scrollTop = opts.fromHistory ? (opts.scrollTop || 0) : 0;
    updateStickyTopbar(els.mainScroll.scrollTop);
  }
}

function syncOfflineUI() {
  const cached = offline.listCached();
  const count = cached.length;
  if (els.offlineNavItem) {
    els.offlineNavItem.classList.remove('hidden');
  }
  if (els.offlineNavBadge) {
    els.offlineNavBadge.textContent = String(count);
    els.offlineNavBadge.classList.toggle('hidden', count === 0);
  }
  if (els.offlineBanner) {
    els.offlineBanner.classList.toggle('hidden', !state.isOffline);
    if (els.offlineBannerText) {
      els.offlineBannerText.textContent = count > 0
        ? `无法连接服务端 · 当前处于离线模式，可播放 ${count} 首已缓存歌曲`
        : '无法连接服务端 · 当前处于离线模式（暂无本地缓存歌曲）';
    }
    if (els.offlineBannerLibBtn) {
      els.offlineBannerLibBtn.classList.toggle('hidden', state.view === 'offline');
    }
  }
}

function setOfflineMode(flag, { silent = false } = {}) {
  const next = Boolean(flag);
  const changed = state.isOffline !== next;
  state.isOffline = next;
  syncOfflineUI();
  if (!next && state.view === 'offline') {
    navigate('home', {}, { replaceState: true });
  }
  if (!changed || silent) return;
  if (next) {
    const count = offline.listCached().length;
    showToast(count > 0 ? `已切换至离线模式，可播放 ${count} 首本地缓存歌曲` : '无法连接服务端，当前处于离线模式', 'info');
  } else {
    showToast('已恢复与服务端的连接', 'success');
    connect.connect();
    Promise.all([refreshSidebarPlaylists(), refreshStarredIds()]).catch(() => {});
  }
}

function setViewTitle(text, opts = {}) {
  state.currentViewTitle = text || '';
  if (els.viewTitle) els.viewTitle.textContent = text;
  if (els.topbarCompactTitle) els.topbarCompactTitle.textContent = text;
  if (els.pageLargeHeader) els.pageLargeHeader.classList.toggle('hidden', Boolean(opts.hideLarge));
  updateStickyTopbar(els.mainScroll?.scrollTop || 0);
  syncDocumentTitle();
}

function updateStickyTopbar(scrollTop = 0) {
  const hideLarge = Boolean(els.pageLargeHeader?.classList.contains('hidden'));
  const threshold = hideLarge ? 120 : 40;
  els.topbar?.classList.toggle('scrolled', scrollTop > threshold);
  if (els.viewContainer && els.topbar) {
    const topbarH = els.topbar.getBoundingClientRect().height || 58;
    const mainRectTop = els.mainScroll ? els.mainScroll.getBoundingClientRect().top : 0;
    const stickyLine = mainRectTop + topbarH + 2;
    els.viewContainer.querySelectorAll('.track-table-wrap').forEach((wrap) => {
      const rect = wrap.getBoundingClientRect();
      const pinned = rect.top <= stickyLine && rect.bottom > stickyLine + 40;
      wrap.classList.toggle('is-scrolled', pinned);
    });
  }
}

async function renderOfflineLibrary(opts = {}) {
  setViewTitle('离线曲库');
  applyDefaultAmbient();
  const cached = offline.listCached();
  const tracks = cached.map((item) => offline.toTrack(item)).filter(Boolean);
  const quotaBytes = Math.max(1, offline.getQuotaMB() * 1024 * 1024);
  const usedBytes = offline.totalBytes();
  const cachePct = Math.min(100, Math.round((usedBytes / quotaBytes) * 100));
  const cacheMeterClass = cachePct >= 90 ? 'danger' : cachePct >= 75 ? 'warn' : '';

  setViewHtml(`
    <div class="offline-hero-card">
      <div class="offline-hero-meta">
        <h2>离线曲库</h2>
        <p>本机已缓存 ${tracks.length} 首歌曲（${formatMB(usedBytes)} / ${offline.getQuotaMB()} MB，${cachePct}%），断网或无法连接服务端时可直接播放音频与离线歌词。</p>
        <div class="quota-meter-wrap" style="max-width:min(360px, 100%);margin:4px 0 0" aria-label="离线缓存占用">
          <div class="quota-meter-bar ${cacheMeterClass}" style="width:${cachePct}%"></div>
        </div>
      </div>
      <div class="offline-hero-actions">
        <button class="btn btn-primary btn-sm" id="offlinePlayAllBtn" type="button" ${tracks.length ? '' : 'disabled'}>${icon('play', 14)} 播放全部</button>
        <button class="btn btn-secondary btn-sm" id="offlineShuffleBtn" type="button" ${tracks.length ? '' : 'disabled'}>${icon('shuffle', 14)} 随机播放</button>
        ${tracks.length ? '<button class="btn btn-danger btn-sm" id="offlineClearAllBtn" type="button">清空缓存</button>' : ''}
      </div>
    </div>
    ${tracks.length ? '<div id="offlineTrackListHost"></div>' : `
      <div class="empty-state">
        <h3>暂无离线缓存歌曲</h3>
        <p>联网时在任意歌曲的右键菜单或操作栏点击「离线缓存」，歌曲、封面与歌词就会保存到本机浏览器，断网也能随时听。</p>
        ${state.isOffline ? '<button class="btn btn-secondary btn-sm" id="offlineRetryOnlineBtn" type="button">尝试重新连接服务端</button>' : '<button class="btn btn-primary btn-sm" id="offlineBrowseTracksBtn" type="button">去歌曲库挑选</button>'}
      </div>`}
  `, { preserveScroll: Boolean(opts.preserveScroll) });

  syncOfflineUI();

  $('offlinePlayAllBtn')?.addEventListener('click', () => {
    if (tracks.length) player.playQueue(tracks, 0);
  });
  $('offlineShuffleBtn')?.addEventListener('click', () => {
    if (!tracks.length) return;
    if (!player.shuffle) {
      player.toggleShuffle();
      els.shuffleBtn?.classList.toggle('active', player.shuffle);
    }
    player.playQueue(tracks, Math.floor(Math.random() * tracks.length));
  });
  $('offlineClearAllBtn')?.addEventListener('click', () => {
    openConfirmModal({
      title: '清空离线曲库',
      message: '确定要清空本机浏览器中已缓存的所有离线歌曲、封面与歌词吗？',
      confirmText: '确认清空',
      danger: true,
      onConfirm: async () => {
        await offline.clearAll();
        showToast('已清空离线曲库', 'success');
        syncQualityBadge();
        renderNowPlaying();
        renderOfflineLibrary({ preserveScroll: true });
      },
    });
  });
  $('offlineBrowseTracksBtn')?.addEventListener('click', () => navigate('tracks'));
  $('offlineRetryOnlineBtn')?.addEventListener('click', () => tryReconnectServer());

  if (tracks.length) {
    mountFilterableTrackList('offlineTrackListHost', tracks, {
      emptyText: '没有匹配的离线歌曲',
    });
  }
}

async function tryReconnectServer() {
  try {
    await api.health();
    const authInfo = await api.authMe();
    state.auth = {
      enabled: Boolean(authInfo?.authEnabled),
      authenticated: Boolean(authInfo?.authenticated),
      user: authInfo?.user || null,
    };
    syncAuthUI();
    setOfflineMode(false);
    if (state.auth.enabled && !state.auth.authenticated) {
      clearSessionUI();
      showAuthGate('已恢复连接，请先登录');
      return;
    }
    await loadAuthenticatedApp();
  } catch {
    setOfflineMode(true, { silent: true });
    showToast('服务端仍无法连接，请稍后再试', 'info');
  }
}

async function renderHome() {
  const seq = state.navSeq;
  setViewTitle(getTimeGreeting());
  const [albumsRes, tracksRes, smartRes, starredRes] = await Promise.all([
    api.albums({ sort: 'newest' }),
    api.tracks({ sort: 'newest', limit: 12 }),
    api.smartPlaylists().catch(() => ({ playlists: [] })),
    api.starred().catch(() => ({ tracks: [] })),
  ]);
  if (state.navSeq !== seq) return;
  const albums = (albumsRes.albums || []).slice(0, 8);
  const tracks = tracksRes.tracks || [];
  const starredTracks = starredRes.tracks || [];
  state.smartPlaylists = smartRes.playlists || [];

  // Build 2x3 Quick-Access Grid items (Smart Playlists + Recent Albums)
  const quickItems = [];
  for (const sp of state.smartPlaylists) {
    const cover = sp.tracks?.[0] ? api.coverUrl(sp.tracks[0].id, 128) : COVER_FALLBACK_URI;
    quickItems.push({
      kind: 'smart',
      id: sp.id,
      title: sp.name,
      sub: `${(sp.tracks || []).length} 首曲目`,
      cover,
      tracks: sp.tracks || [],
    });
  }
  for (const al of albums) {
    if (quickItems.length >= 6) break;
    quickItems.push({
      kind: 'album',
      id: al.id,
      title: al.name,
      sub: al.artist,
      cover: api.coverUrl(al.coverId || al.id, 128),
    });
  }

  const cur = player.currentTrack();
  if (cur) {
    applyAmbientFromCover(cur.cover || api.coverUrl(cur.id, 128));
  } else if (quickItems[0]) {
    applyAmbientFromCover(quickItems[0].cover);
  } else {
    applyDefaultAmbient();
  }

  const heroPool = albums.slice(0, 5);
  let currentHeroIdx = heroPool.length ? ((state.homeHeroIdx % heroPool.length) + heroPool.length) % heroPool.length : 0;
  const formatHeroMeta = (al) => `${al.artist}${al.year ? ` · ${al.year}` : ''}${al.trackCount ? ` · ${al.trackCount} 首曲目` : ''}`;
  const heroAlbum = heroPool[currentHeroIdx] || null;
  const heroCover = heroAlbum ? api.coverUrl(heroAlbum.coverId || heroAlbum.id, 800) : '';
  heroPool.forEach((al) => { const img = new Image(); img.src = api.coverUrl(al.coverId || al.id, 800); });

  const f = state.homeFilter;
  const buildHomeFeedHtml = (filter) => {
    const showQuick = filter === 'all' || filter === 'smart';
    const showAlbums = filter === 'all' || filter === 'albums';
    const showTracks = filter === 'all' || filter === 'tracks';
    const showStarred = filter === 'starred';
    if (tracks.length === 0) {
      return `<div class="empty-state">
        <h3>曲库还是空的</h3>
        <p>把音频文件放入 <code>./music</code> 目录，或在「媒体库与设置」中添加本地文件夹或 WebDAV 目录后点击扫描。</p>
        <div style="display:flex;gap:10px;justify-content:center;flex-wrap:wrap">
          <button class="btn btn-primary" id="emptyScanBtn">立即扫描曲库</button>
          <button class="btn btn-secondary" id="emptySettingsBtn">管理媒体目录</button>
        </div>
      </div>`;
    }
    return `
      ${showQuick && quickItems.length ? `<div class="quick-grid">
        ${quickItems.map((item, idx) => `
          <div class="quick-card" data-quick-idx="${idx}">
            <img class="quick-thumb" src="${item.cover}" alt="" loading="lazy" />
            <div class="quick-meta">
              <div class="quick-title">${escapeHtml(item.title)}</div>
              <div class="quick-sub">${escapeHtml(item.sub)}</div>
            </div>
            <button class="quick-play-btn" data-quick-play="${idx}" title="立即播放" type="button">
              <svg viewBox="0 0 24 24" width="18" height="18"><path fill="currentColor" d="M8 5v14l11-7z"/></svg>
            </button>
          </div>`).join('')}
      </div>` : ''}
      ${showStarred ? `<div class="section-block">
        <div class="section-header">
          <h2 class="section-title">我的收藏</h2>
          ${starredTracks.length ? `<button class="btn btn-primary btn-sm" id="playStarredHomeBtn">播放全部</button>` : ''}
        </div>
        ${starredTracks.length ? buildTrackTableHTML(starredTracks) : `<div class="empty-state"><p style="margin:0">还没有收藏歌曲，点击任意歌曲行的「♡」即可加入。</p></div>`}
      </div>` : ''}
      ${showAlbums ? `<div class="section-block">
        <div class="section-header">
          <h2 class="section-title">最近添加专辑</h2>
          <button class="link-btn" id="seeAllAlbumsBtn">查看全部</button>
        </div>
        ${buildAlbumGridHTML(albums)}
      </div>` : ''}
      ${showTracks ? `<div class="section-block">
        <div class="section-header">
          <h2 class="section-title">最新曲目</h2>
          <button class="link-btn" id="seeAllTracksBtn">查看全部</button>
        </div>
        ${buildTrackTableHTML(tracks)}
      </div>` : ''}
    `;
  };

  els.viewContainer.innerHTML = `
    ${
      heroAlbum
        ? `<section class="home-hero ${f === 'starred' ? 'hidden' : ''}" id="homeHero" tabindex="0" aria-label="精选专辑推荐">
            <div class="home-hero-bg-layer is-active" id="homeHeroBg0" style="background-image:url('${heroCover}')"></div>
            <div class="home-hero-bg-layer" id="homeHeroBg1" style="background-image:url('${heroCover}')"></div>
            <div class="home-hero-veil"></div>
            <div class="home-hero-copy">
              <div class="home-hero-copy-inner" id="homeHeroCopyInner">
                <div class="home-hero-kicker"><span class="home-hero-dot"></span>精选专辑 · FOR YOU</div>
                <h1 id="homeHeroTitle">${escapeHtml(heroAlbum.name)}</h1>
                <p id="homeHeroMeta">${escapeHtml(formatHeroMeta(heroAlbum))}</p>
              </div>
              <div class="home-hero-actions">
                <button class="btn btn-primary" id="homeHeroPlay" type="button">立即播放</button>
                <button class="btn btn-secondary" id="homeHeroOpen" type="button">查看专辑</button>
                ${heroPool.length > 1 ? `
                  <div class="home-hero-nav">
                    <button class="icon-btn" id="homeHeroPrev" type="button" title="上一张精选" aria-label="上一张精选">‹</button>
                    <span class="home-hero-dots">${heroPool.map((al, i) => `<i class="${i === currentHeroIdx ? 'active' : ''}" data-hero-dot="${i}" title="${escapeHtml(al.name)}"></i>`).join('')}</span>
                    <button class="icon-btn" id="homeHeroNext" type="button" title="下一张精选" aria-label="下一张精选">›</button>
                  </div>` : ''}
              </div>
            </div>
            <div class="home-hero-art" id="homeHeroArt"><img id="homeHeroArtImg" src="${heroCover}" alt="${escapeHtml(heroAlbum.name)}" /></div>
          </section>`
        : ''
    }
    <div class="filter-pills">
      <button class="filter-pill ${f === 'all' ? 'active' : ''}" data-home-filter="all">全部</button>
      <button class="filter-pill ${f === 'smart' ? 'active' : ''}" data-home-filter="smart">智能推荐</button>
      <button class="filter-pill ${f === 'albums' ? 'active' : ''}" data-home-filter="albums">最近专辑</button>
      <button class="filter-pill ${f === 'tracks' ? 'active' : ''}" data-home-filter="tracks">最新曲目</button>
      <button class="filter-pill ${f === 'starred' ? 'active' : ''}" data-home-filter="starred">我的收藏 (${starredTracks.length})</button>
    </div>
    <div id="homeFeed">${buildHomeFeedHtml(f)}</div>
  `;

  if (heroAlbum) {
    let activeBgSlot = 0;
    const switchHero = (targetIdx, dir = 1) => {
      if (!heroPool.length) return;
      const nextIdx = ((targetIdx % heroPool.length) + heroPool.length) % heroPool.length;
      if (nextIdx === currentHeroIdx) return;
      currentHeroIdx = nextIdx;
      state.homeHeroIdx = nextIdx;
      const nextAlbum = heroPool[nextIdx];
      const nextCover = api.coverUrl(nextAlbum.coverId || nextAlbum.id, 800);

      const nextSlot = activeBgSlot === 0 ? 1 : 0;
      const incomingBg = $(`homeHeroBg${nextSlot}`);
      const outgoingBg = $(`homeHeroBg${activeBgSlot}`);
      if (incomingBg && outgoingBg) {
        incomingBg.style.backgroundImage = `url('${nextCover}')`;
        incomingBg.classList.add('is-active');
        outgoingBg.classList.remove('is-active');
        activeBgSlot = nextSlot;
      }

      const copyInner = $('homeHeroCopyInner');
      const titleEl = $('homeHeroTitle');
      const metaEl = $('homeHeroMeta');
      const artWrap = $('homeHeroArt');
      const artImg = $('homeHeroArtImg');
      if (titleEl) titleEl.textContent = nextAlbum.name;
      if (metaEl) metaEl.textContent = formatHeroMeta(nextAlbum);
      if (artImg) {
        artImg.src = nextCover;
        artImg.alt = nextAlbum.name;
      }
      if (copyInner) {
        copyInner.classList.remove('hero-slide-next', 'hero-slide-prev');
        void copyInner.offsetWidth;
        copyInner.classList.add(dir >= 0 ? 'hero-slide-next' : 'hero-slide-prev');
      }
      if (artWrap) {
        artWrap.classList.remove('hero-art-swap');
        void artWrap.offsetWidth;
        artWrap.classList.add('hero-art-swap');
      }
      els.viewContainer.querySelectorAll('[data-hero-dot]').forEach((dot) => {
        dot.classList.toggle('active', Number(dot.dataset.heroDot) === nextIdx);
      });
      if (!player.currentTrack()) applyAmbientFromCover(nextCover);
    };

    $('homeHeroPlay')?.addEventListener('click', async () => {
      const activeAlbum = heroPool[currentHeroIdx];
      if (!activeAlbum) return;
      try {
        const res = await api.album(activeAlbum.id);
        if (res.tracks?.length) player.playQueue(res.tracks, 0);
        else showToast('该专辑暂无可播放曲目');
      } catch (err) { showToast(`播放失败: ${err.message}`, 'error'); }
    });
    $('homeHeroOpen')?.addEventListener('click', () => {
      const activeAlbum = heroPool[currentHeroIdx];
      if (activeAlbum) navigate('album', { id: activeAlbum.id });
    });
    $('homeHeroPrev')?.addEventListener('click', () => switchHero(currentHeroIdx - 1, -1));
    $('homeHeroNext')?.addEventListener('click', () => switchHero(currentHeroIdx + 1, 1));
    els.viewContainer.querySelectorAll('[data-hero-dot]').forEach((dot) => {
      dot.addEventListener('click', () => {
        const idx = Number(dot.dataset.heroDot);
        switchHero(idx, idx >= currentHeroIdx ? 1 : -1);
      });
    });
    const heroEl = $('homeHero');
    if (heroEl) {
      heroEl.addEventListener('pointermove', (e) => {
        const r = heroEl.getBoundingClientRect();
        heroEl.style.setProperty('--mx', `${((e.clientX - r.left) / Math.max(1, r.width) * 100).toFixed(1)}%`);
        heroEl.style.setProperty('--my', `${((e.clientY - r.top) / Math.max(1, r.height) * 100).toFixed(1)}%`);
      });
      heroEl.addEventListener('keydown', (e) => {
        if (e.key === 'ArrowLeft') { e.preventDefault(); switchHero(currentHeroIdx - 1, -1); }
        else if (e.key === 'ArrowRight') { e.preventDefault(); switchHero(currentHeroIdx + 1, 1); }
      });
    }
  }

  const bindHomeFeedEvents = () => {
    const feed = $('homeFeed');
    if (!feed) return;
    feed.querySelectorAll('[data-quick-idx]').forEach((card) => {
      const item = quickItems[Number(card.dataset.quickIdx)];
      if (!item) return;
      card.addEventListener('mouseenter', () => {
        if (!player.currentTrack()) applyAmbientFromCover(item.cover);
      });
      card.addEventListener('click', (e) => {
        if (e.target.closest('[data-quick-play]')) return;
        if (item.kind === 'smart') navigate('smart-playlist', { id: item.id });
        else navigate('album', { id: item.id });
      });
    });
    feed.querySelectorAll('[data-quick-play]').forEach((btn) => {
      btn.addEventListener('click', async (e) => {
        e.stopPropagation();
        const item = quickItems[Number(btn.dataset.quickPlay)];
        if (!item) return;
        if (item.kind === 'smart') {
          if (item.tracks?.length) player.playQueue(item.tracks, 0);
          else showToast('该推荐歌单暂无曲目');
        } else {
          const res = await api.album(item.id);
          if (res.tracks?.length) player.playQueue(res.tracks, 0);
        }
      });
    });
    $('emptyScanBtn')?.addEventListener('click', triggerScan);
    $('emptySettingsBtn')?.addEventListener('click', () => navigate('settings'));
    $('seeAllAlbumsBtn')?.addEventListener('click', () => navigate('albums'));
    $('seeAllTracksBtn')?.addEventListener('click', () => navigate('tracks'));
    $('playStarredHomeBtn')?.addEventListener('click', () => playPlayableTracks(starredTracks));
    bindAlbumCards(albums);
    bindTrackRows(state.homeFilter === 'starred' ? starredTracks : tracks);
  };

  els.viewContainer.querySelectorAll('[data-home-filter]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const nextFilter = btn.dataset.homeFilter;
      if (state.homeFilter === nextFilter) return;
      state.homeFilter = nextFilter;
      clearSelection();
      els.viewContainer.querySelectorAll('[data-home-filter]').forEach((b) => b.classList.toggle('active', b.dataset.homeFilter === nextFilter));
      const heroEl = $('homeHero');
      if (heroEl) heroEl.classList.toggle('hidden', nextFilter === 'starred');
      const feed = $('homeFeed');
      if (feed) {
        feed.innerHTML = buildHomeFeedHtml(nextFilter);
        bindHomeFeedEvents();
      }
    });
  });

  bindHomeFeedEvents();
}

function mountFilterableTrackList(hostId, sourceTracks, opts = {}) {
  const host = $(hostId);
  if (!host) return;
  if (!sourceTracks.length) {
    host.innerHTML = `<div class="empty-state"><p style="margin:0">${escapeHtml(opts.emptyText || '暂无曲目')}</p></div>`;
    host._updateTracks = null;
    return;
  }
  let currentTracks = sourceTracks;
  const hasLossless = currentTracks.some((t) => isLosslessSuffix(t.suffix));
  let losslessOnly = false;
  host.innerHTML = `
    <div class="list-toolbar">
      <div class="list-filter-box">
        <svg viewBox="0 0 24 24" width="15" height="15" style="color:var(--text-tertiary)"><path fill="currentColor" d="M15.5 14h-.79l-.28-.27A6.47 6.47 0 0 0 16 9.5 6.5 6.5 0 1 0 9.5 16c1.61 0 3.09-.59 4.23-1.57l.27.28v.79l5 4.99L20.49 19l-4.99-5zm-6 0C7.01 14 5 11.99 5 9.5S7.01 5 9.5 5 14 7.01 14 9.5 11.99 14 9.5 14z"/></svg>
        <input type="search" data-list-filter placeholder="在当前列表内筛选歌名 / 艺人 / 专辑…" />
      </div>
      <div class="list-toolbar-right">
        ${hasLossless ? `<button type="button" class="list-pill-toggle" data-list-lossless title="只看无损格式曲目">仅无损</button>` : ''}
        <select class="list-sort-select" data-list-sort aria-label="排序方式">
          <option value="default">默认顺序</option>
          <option value="title">按歌名 A-Z</option>
          <option value="artist">按艺人 A-Z</option>
          <option value="album">按专辑 A-Z</option>
          <option value="duration-desc">时长由长到短</option>
          <option value="duration-asc">时长由短到长</option>
          <option value="suffix">按格式分组</option>
        </select>
        <span class="list-summary-pill" data-list-summary></span>
      </div>
    </div>
    <div data-list-table></div>
  `;
  const filterInput = host.querySelector('[data-list-filter]');
  const sortSelect = host.querySelector('[data-list-sort]');
  const losslessBtn = host.querySelector('[data-list-lossless]');
  const summaryEl = host.querySelector('[data-list-summary]');
  const tableHost = host.querySelector('[data-list-table]');

  const renderFiltered = () => {
    const kw = filterInput.value.trim().toLowerCase();
    const sortKey = sortSelect.value;
    let list = currentTracks.slice();
    if (losslessOnly) { list = list.filter((t) => isLosslessSuffix(t.suffix)); }
    if (kw) {
      list = list.filter(
        (t) =>
          (t.title || '').toLowerCase().includes(kw) ||
          (t.artist || '').toLowerCase().includes(kw) ||
          (t.album || '').toLowerCase().includes(kw)
      );
    }
    if (sortKey === 'duration-desc') {
      list.sort((a, b) => (Number(b.duration) || 0) - (Number(a.duration) || 0));
    } else if (sortKey === 'duration-asc') {
      list.sort((a, b) => (Number(a.duration) || 0) - (Number(b.duration) || 0));
    } else if (sortKey !== 'default') {
      list.sort((a, b) => String(a[sortKey] || '').localeCompare(String(b[sortKey] || ''), 'zh-Hans-CN'));
    }
    const totalSec = list.reduce((acc, t) => acc + (Number(t.duration) || 0), 0);
    const durLabel = formatTotalDuration(totalSec);
    if (summaryEl) summaryEl.textContent = `${list.length} 首${durLabel ? ` · ${durLabel}` : ''}`;
    if (typeof opts.onFilterChange === 'function') {
      opts.onFilterChange({ filteredTracks: list, keyword: kw, losslessOnly });
    }
    if (!list.length) {
      tableHost.innerHTML = `<div class="empty-state"><p style="margin:0">没有匹配当前筛选条件的曲目</p></div>`;
      return;
    }
    const useDiscGroup = Boolean(opts.groupByDisc && sortKey === 'default' && !kw && !losslessOnly);
    tableHost.innerHTML = buildTrackTableHTML(list, { ...opts, groupByDisc: useDiscGroup });
    bindTrackRows(list, opts, tableHost);
    if (opts.draggableReorder && typeof opts.onReorder === 'function' && sortKey === 'default' && !kw && !losslessOnly && list.length > 1) {
      let dragIdx = -1;
      const rows = Array.from(tableHost.querySelectorAll('.track-row'));
      rows.forEach((row, idx) => {
        row.draggable = true;
        row.classList.add('is-reorderable');
        row.addEventListener('dragstart', (e) => {
          dragIdx = idx;
          row.classList.add('dragging');
          e.dataTransfer.effectAllowed = 'move';
        });
        row.addEventListener('dragend', () => {
          row.classList.remove('dragging');
          rows.forEach((r) => r.classList.remove('drag-over'));
        });
        row.addEventListener('dragover', (e) => {
          e.preventDefault();
          if (dragIdx >= 0 && dragIdx !== idx) row.classList.add('drag-over');
        });
        row.addEventListener('dragleave', () => row.classList.remove('drag-over'));
        row.addEventListener('drop', (e) => {
          e.preventDefault();
          row.classList.remove('drag-over');
          if (dragIdx >= 0 && dragIdx !== idx) {
            const moved = currentTracks.splice(dragIdx, 1)[0];
            currentTracks.splice(idx, 0, moved);
            renderFiltered();
            opts.onReorder(currentTracks.map((t) => t.id));
          }
          dragIdx = -1;
        });
      });
    }
  };

  filterInput.addEventListener('input', renderFiltered);
  sortSelect.addEventListener('change', renderFiltered);
  losslessBtn?.addEventListener('click', () => {
    losslessOnly = !losslessOnly;
    losslessBtn.classList.toggle('active', losslessOnly);
    renderFiltered();
  });
  host._updateTracks = (nextTracks) => {
    currentTracks = nextTracks;
    renderFiltered();
  };
  renderFiltered();
}

async function renderSmartPlaylistDetail(id) {
  const seq = state.navSeq;
  if (!state.smartPlaylists.length) {
    const res = await api.smartPlaylists().catch(() => ({ playlists: [] }));
    if (state.navSeq !== seq) return;
    state.smartPlaylists = res.playlists || [];
  }
  const sp = state.smartPlaylists.find((p) => p.id === id);
  if (!sp) return navigate('home');
  const tracks = sp.tracks || [];
  const cover = tracks[0] ? api.coverUrl(tracks[0].id, 800) : COVER_FALLBACK_URI;
  applyAmbientFromCover(cover);
  setViewTitle(sp.name);
  els.viewContainer.innerHTML = `
    <div class="detail-hero">
      <img src="${cover}" alt="" class="detail-cover" />
      <div class="detail-meta">
        <h2>${escapeHtml(sp.name)}</h2>
        <p>${escapeHtml(sp.description)} · ${tracks.length} 首曲目</p>
        <div class="detail-actions">
          <button class="btn btn-primary" id="playSmartPlBtn">播放全部</button>
          <button class="btn btn-secondary" id="backHomeBtn">返回首页</button>
        </div>
      </div>
    </div>
    <div id="smartTrackHost"></div>
  `;
  $('playSmartPlBtn')?.addEventListener('click', () => playPlayableTracks(tracks));
  if (tracks.length) setStickyPlayContext(() => playPlayableTracks(tracks));
  $('backHomeBtn')?.addEventListener('click', () => navigate('home'));
  mountFilterableTrackList('smartTrackHost', tracks, { emptyText: '暂无符合条件的曲目，多听几首歌后会自动生成。' });
}

async function renderLibraryHub() {
  const seq = state.navSeq;
  setViewTitle('资料库');
  applyDefaultAmbient();
  const plRes = await api.playlists().catch(() => ({ playlists: [] }));
  if (state.navSeq !== seq) return;
  const playlists = plRes.playlists || [];
  const cachedCount = offline.listCached().length;
  setViewHtml(`
    <div style="display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:10px;margin-bottom:20px">
      <button type="button" class="panel-card" data-lib-go="playlists" style="text-align:left;cursor:pointer;padding:14px 16px;margin:0">
        <div style="font-weight:700;font-size:15px">播放列表</div>
        <div class="source-meta" style="margin-top:4px">${playlists.length} 个歌单</div>
      </button>
      <button type="button" class="panel-card" data-lib-go="tracks" style="text-align:left;cursor:pointer;padding:14px 16px;margin:0">
        <div style="font-weight:700;font-size:15px">全部歌曲</div>
        <div class="source-meta" style="margin-top:4px">浏览曲库歌曲</div>
      </button>
      <button type="button" class="panel-card" data-lib-go="artists" style="text-align:left;cursor:pointer;padding:14px 16px;margin:0">
        <div style="font-weight:700;font-size:15px">艺人</div>
        <div class="source-meta" style="margin-top:4px">按歌手听歌</div>
      </button>
      <button type="button" class="panel-card" data-lib-go="albums" style="text-align:left;cursor:pointer;padding:14px 16px;margin:0">
        <div style="font-weight:700;font-size:15px">专辑</div>
        <div class="source-meta" style="margin-top:4px">按专辑浏览</div>
      </button>
      <button type="button" class="panel-card" data-lib-go="offline" style="text-align:left;cursor:pointer;padding:14px 16px;margin:0">
        <div style="font-weight:700;font-size:15px">离线曲库</div>
        <div class="source-meta" style="margin-top:4px">${cachedCount > 0 ? `${cachedCount} 首已缓存` : '暂无离线缓存'}</div>
      </button>
      <button type="button" class="panel-card" data-lib-go="stats" style="text-align:left;cursor:pointer;padding:14px 16px;margin:0">
        <div style="font-weight:700;font-size:15px">听歌统计</div>
        <div class="source-meta" style="margin-top:4px">收听趋势与排行</div>
      </button>
    </div>
    <div class="section-block">
      <div class="section-head" style="display:flex;align-items:center;justify-content:space-between;margin-bottom:12px">
        <h2 class="section-title" style="margin:0">你的播放列表</h2>
        <button type="button" class="link-btn" id="libHubImportPlBtn">导入外部歌单</button>
      </div>
      ${playlists.length ? `<div class="album-grid">${playlists.map((pl) => `
        <div class="album-card" data-lib-pl="${escapeHtml(pl.id)}">
          <div class="album-cover-wrap"><img src="${pl.coverId ? api.coverUrl(pl.coverId, 400) : COVER_FALLBACK_URI}" alt="" loading="lazy" /></div>
          <div class="album-title">${escapeHtml(pl.name)}</div>
          <div class="album-sub">${pl.trackCount || 0} 首曲目</div>
        </div>`).join('')}</div>` : '<div class="empty-state"><p style="margin:0">还没有播放列表</p></div>'}
    </div>
  `);
  els.viewContainer.querySelectorAll('[data-lib-go]').forEach((btn) => {
    btn.addEventListener('click', () => navigate(btn.dataset.libGo));
  });
  els.viewContainer.querySelectorAll('[data-lib-pl]').forEach((card) => {
    card.addEventListener('click', () => navigate('playlist', { id: card.dataset.libPl }));
  });
  $('libHubImportPlBtn')?.addEventListener('click', openImportPlaylistModal);
}

async function renderAlbums() {
  const seq = state.navSeq;
  setViewTitle('专辑');
  applyDefaultAmbient();
  const res = await api.albums({ sort: 'name' });
  if (state.navSeq !== seq) return;
  const albums = res.albums || [];
  if (!albums.length) {
    els.viewContainer.innerHTML = `<div class="empty-state"><h3>暂无专辑</h3><p>扫描曲库后会在这里按专辑展示封面网格。</p></div>`;
    return;
  }
  els.viewContainer.innerHTML = `
    <div class="list-toolbar">
      <div class="list-filter-box">
        <svg viewBox="0 0 24 24" width="15" height="15" style="color:var(--text-tertiary)"><path fill="currentColor" d="M15.5 14h-.79l-.28-.27A6.47 6.47 0 0 0 16 9.5 6.5 6.5 0 1 0 9.5 16c1.61 0 3.09-.59 4.23-1.57l.27.28v.79l5 4.99L20.49 19l-4.99-5zm-6 0C7.01 14 5 11.99 5 9.5S7.01 5 9.5 5 14 7.01 14 9.5 11.99 14 9.5 14z"/></svg>
        <input type="search" id="albumsFilterInput" placeholder="筛选专辑名称或艺人…" />
      </div>
      <div class="list-toolbar-right">
        <select class="list-sort-select" id="albumsSortSelect" aria-label="专辑排序">
          <option value="tracks-desc">曲目最多</option>
          <option value="year-desc">发行年份</option>
          <option value="name">名称 A-Z</option>
          <option value="artist">艺人 A-Z</option>
        </select>
        <span class="list-summary-pill" id="albumsCountPill">${albums.length} 张专辑</span>
      </div>
    </div>
    <div id="albumsGridHost"></div>
  `;
  const host = $('albumsGridHost');
  const filterEl = $('albumsFilterInput');
  const sortEl = $('albumsSortSelect');
  const countPill = $('albumsCountPill');
  const draw = () => {
    const kw = filterEl.value.trim().toLowerCase();
    const sortKey = sortEl.value;
    let list = albums.slice();
    if (kw) list = list.filter((a) => (a.name || '').toLowerCase().includes(kw) || (a.artist || '').toLowerCase().includes(kw));
    if (sortKey === 'year-desc') list.sort((a, b) => (b.year || 0) - (a.year || 0));
    else if (sortKey === 'tracks-desc') list.sort((a, b) => (b.trackCount || 0) - (a.trackCount || 0));
    else if (sortKey === 'artist') list.sort((a, b) => (a.artist || '').localeCompare(b.artist || '', 'zh-Hans-CN'));
    else list.sort((a, b) => (a.name || '').localeCompare(b.name || '', 'zh-Hans-CN'));
    if (countPill) countPill.textContent = `${list.length} 张专辑`;
    host.innerHTML = list.length
      ? buildAlbumGridHTML(list)
      : `<div class="empty-state"><p style="margin:0">没有匹配「${escapeHtml(kw)}」的专辑</p></div>`;
    bindAlbumCards(list);
  };
  filterEl.addEventListener('input', draw);
  sortEl.addEventListener('change', draw);
  draw();
}

function bindBulkCacheControl(btnEl, progressHostEl, tracks, label = '') {
  if (!btnEl || !progressHostEl) return;
  const cacheable = (tracks || []).filter((t) => t && t.id && !t.unavailable && t.sourceType !== 'lx');
  if (!cacheable.length) {
    btnEl.classList.add('hidden');
    return;
  }
  const updateBtnLabel = () => {
    const cachedCount = cacheable.filter((t) => offline.isCached(t.id)).length;
    btnEl.innerHTML = cachedCount === cacheable.length
      ? `${icon('check', 14)} 已全部离线缓存 (${cachedCount})`
      : `${icon('cache', 14)} 离线缓存${cachedCount > 0 ? ` (${cachedCount}/${cacheable.length})` : ''}`;
  };
  updateBtnLabel();

  btnEl.addEventListener('click', async () => {
    if (state.bulkCacheAbort) {
      showToast('已有离线缓存任务正在进行，请先等待或取消', 'info');
      return;
    }
    const controller = new AbortController();
    state.bulkCacheAbort = controller;
    btnEl.disabled = true;
    progressHostEl.classList.remove('hidden');
    progressHostEl.innerHTML = `
      <div class="bulk-cache-bar">
        <div class="bulk-cache-info">
          <span id="bulkCacheText">准备缓存 ${cacheable.length} 首曲目（${escapeHtml(formatUnifiedQuality(offline.getCacheQuality()))}）…</span>
          <button type="button" class="btn btn-ghost btn-sm" id="bulkCacheCancelBtn">取消</button>
        </div>
        <div class="bulk-cache-track"><div class="bulk-cache-fill" id="bulkCacheFill" style="width:0%"></div></div>
      </div>
    `;
    $('bulkCacheCancelBtn')?.addEventListener('click', () => {
      controller.abort();
    });
    try {
      const res = await offline.cacheTracks(cacheable, {
        signal: controller.signal,
        onProgress: (p) => {
          const pct = p.total > 0 ? Math.round((p.completed / p.total) * 100) : 0;
          const fill = $('bulkCacheFill');
          const txt = $('bulkCacheText');
          if (fill) fill.style.width = `${pct}%`;
          if (txt) {
            txt.textContent = p.status === 'downloading'
              ? `正在缓存 (${p.completed + 1}/${p.total})：${p.track?.title || ''}`
              : `已处理 ${p.completed}/${p.total}（新增 ${p.cached} · 跳过 ${p.skipped}${p.failed ? ` · 失败 ${p.failed}` : ''}）`;
          }
        },
      });
      syncOfflineUI();
      syncQualityBadge();
      if (res.aborted) {
        showToast(`已取消缓存（已完成 ${res.cached} 首）`, 'info');
      } else if (res.quotaExceeded) {
        showToast(`缓存配额不足，已缓存 ${res.cached} 首，可在设置中调大配额`, 'error');
      } else {
        showToast(`${label ? `「${label}」` : ''}离线缓存完成：新增 ${res.cached} 首${res.skipped ? `，已有 ${res.skipped} 首` : ''}${res.failed ? `，失败 ${res.failed} 首` : ''}`, res.failed ? 'info' : 'success');
      }
    } catch (err) {
      showToast(`批量缓存失败: ${err.message}`, 'error');
    } finally {
      state.bulkCacheAbort = null;
      btnEl.disabled = false;
      progressHostEl.classList.add('hidden');
      progressHostEl.innerHTML = '';
      updateBtnLabel();
    }
  });
}

async function renderAlbumDetail(id) {
  const seq = state.navSeq;
  const res = await api.album(id);
  if (state.navSeq !== seq) return;
  const album = res.album || {};
  const tracks = res.tracks || [];
  const cover = api.coverUrl(album.coverId || album.id, 800);
  applyAmbientFromCover(cover);
  setViewTitle(album.name, { hideLarge: true });
  const artistLink = album.artistId
    ? `<button class="meta-link" id="albumHeroArtistBtn" type="button">${escapeHtml(album.artist)}</button>`
    : escapeHtml(album.artist);
  const totalSec = tracks.reduce((s, t) => s + (Number(t.duration) || 0), 0);
  const durStr = formatTotalDuration(totalSec);
  const losslessTrack = tracks.find((t) => isLosslessSuffix(t.suffix));
  const hasMultiDisc = new Set(tracks.map((t) => Number(t.discNumber) || 1)).size > 1;
  els.viewContainer.innerHTML = `
    <div class="detail-hero">
      <img src="${cover}" alt="" class="detail-cover" />
      <div class="detail-meta">
        <div class="detail-kicker">专辑${losslessTrack ? ` · <span class="track-lossless-tag">${escapeHtml(String(losslessTrack.suffix || 'FLAC').toUpperCase())} 无损</span>` : ''}</div>
        <h2>${escapeHtml(album.name)}</h2>
        <p>${artistLink}${album.year ? ` · ${album.year}` : ''} · ${tracks.length} 首曲目${durStr ? ` · ${durStr}` : ''}</p>
        <div class="detail-actions">
          <button class="btn btn-primary" id="playAlbumBtn" type="button">播放全部</button>
          <button class="btn btn-secondary" id="shuffleAlbumBtn" type="button">随机播放</button>
          <button class="btn btn-secondary" id="queueAlbumBtn" type="button">加入队列</button>
          <button class="btn btn-secondary" id="cacheAlbumBtn" type="button">离线缓存</button>
        </div>
        <div id="albumBulkCacheHost" class="hidden"></div>
      </div>
    </div>
    <div id="albumTrackHost"></div>
  `;
  $('albumHeroArtistBtn')?.addEventListener('click', () => navigate('artist', { id: album.artistId }));
  $('playAlbumBtn')?.addEventListener('click', () => playPlayableTracks(tracks));
  if (tracks.length) setStickyPlayContext(() => playPlayableTracks(tracks));
  $('shuffleAlbumBtn')?.addEventListener('click', () => playPlayableTracks(tracks, { shuffle: true }));
  $('queueAlbumBtn')?.addEventListener('click', () => {
    tracks.forEach((tr) => player.addToQueue(tr));
    showToast(`已将「${album.name}」的 ${tracks.length} 首曲目加入队列`, 'success');
  });
  bindBulkCacheControl($('cacheAlbumBtn'), $('albumBulkCacheHost'), tracks, album.name);
  mountFilterableTrackList('albumTrackHost', tracks, { groupByDisc: hasMultiDisc, isAlbum: true });
}

async function renderArtists() {
  const seq = state.navSeq;
  setViewTitle('艺人');
  applyDefaultAmbient();
  const res = await api.artists();
  if (state.navSeq !== seq) return;
  const artists = res.artists || [];
  if (!artists.length) {
    els.viewContainer.innerHTML = `<div class="empty-state"><h3>暂无艺人</h3></div>`;
    return;
  }
  els.viewContainer.innerHTML = `
    <div class="list-toolbar">
      <div class="list-filter-box">
        <svg viewBox="0 0 24 24" width="15" height="15" style="color:var(--text-tertiary)"><path fill="currentColor" d="M15.5 14h-.79l-.28-.27A6.47 6.47 0 0 0 16 9.5 6.5 6.5 0 1 0 9.5 16c1.61 0 3.09-.59 4.23-1.57l.27.28v.79l5 4.99L20.49 19l-4.99-5zm-6 0C7.01 14 5 11.99 5 9.5S7.01 5 9.5 5 14 7.01 14 9.5 11.99 14 9.5 14z"/></svg>
        <input type="search" id="artistsFilterInput" placeholder="筛选艺人姓名…" />
      </div>
      <div class="list-toolbar-right">
        <select class="list-sort-select" id="artistsSortSelect" aria-label="艺人排序">
          <option value="name">按名称 A-Z</option>
          <option value="tracks-desc">按曲目数降序</option>
          <option value="albums-desc">按专辑数降序</option>
        </select>
        <span class="list-summary-pill" id="artistsCountPill">${artists.length} 位艺人</span>
      </div>
    </div>
    <div id="artistsGridHost"></div>
  `;
  const host = $('artistsGridHost');
  const filterEl = $('artistsFilterInput');
  const sortEl = $('artistsSortSelect');
  const countPill = $('artistsCountPill');
  const draw = () => {
    const kw = filterEl.value.trim().toLowerCase();
    const sortKey = sortEl.value;
    let list = artists.slice();
    if (kw) list = list.filter((a) => (a.name || '').toLowerCase().includes(kw));
    if (sortKey === 'tracks-desc') list.sort((a, b) => (b.trackCount || 0) - (a.trackCount || 0));
    else if (sortKey === 'albums-desc') list.sort((a, b) => (b.albumCount || 0) - (a.albumCount || 0));
    else list.sort((a, b) => (a.name || '').localeCompare(b.name || '', 'zh-Hans-CN'));
    if (countPill) countPill.textContent = `${list.length} 位艺人`;
    host.innerHTML = list.length
      ? `<div class="artist-grid">
          ${list.map((ar) => `
            <div class="artist-card" data-artist-id="${escapeHtml(ar.id)}">
              <div class="artist-avatar-wrap">
                <img src="${api.coverUrl(ar.coverId || ar.id, 400)}" alt="" class="artist-avatar" loading="lazy" />
                <button class="card-play-overlay" data-play-artist="${escapeHtml(ar.id)}" title="播放艺人歌曲" type="button">
                  <svg viewBox="0 0 24 24" width="20" height="20"><path fill="currentColor" d="M8 5v14l11-7z"/></svg>
                </button>
              </div>
              <div class="album-title">${escapeHtml(ar.name)}</div>
              <div class="album-sub">${ar.albumCount} 张专辑 · ${ar.trackCount} 首</div>
            </div>`).join('')}
        </div>`
      : `<div class="empty-state"><p style="margin:0">没有匹配「${escapeHtml(kw)}」的艺人</p></div>`;
    host.querySelectorAll('.artist-card').forEach((card) => {
      card.addEventListener('click', (e) => {
        if (e.target.closest('[data-play-artist]')) return;
        navigate('artist', { id: card.dataset.artistId });
      });
    });
    host.querySelectorAll('[data-play-artist]').forEach((btn) => {
      btn.addEventListener('click', async (e) => {
        e.stopPropagation();
        try {
          const r = await api.artist(btn.dataset.playArtist);
          playPlayableTracks(r.tracks || []);
        } catch (err) { showToast(`播放失败: ${err.message}`, 'error'); }
      });
    });
  };
  filterEl.addEventListener('input', draw);
  sortEl.addEventListener('change', draw);
  draw();
}

async function renderArtistDetail(id) {
  const seq = state.navSeq;
  const res = await api.artist(id);
  if (state.navSeq !== seq) return;
  const artist = res.artist || {};
  const albums = res.albums || [];
  const tracks = res.tracks || [];
  const cover = api.coverUrl(artist.coverId || artist.id, 800);
  applyAmbientFromCover(cover);
  setViewTitle(artist.name, { hideLarge: true });
  const totalSec = tracks.reduce((s, t) => s + (Number(t.duration) || 0), 0);
  const durStr = formatTotalDuration(totalSec);
  els.viewContainer.innerHTML = `
    <div class="detail-hero">
      <img src="${cover}" alt="" class="detail-cover" style="border-radius:50%" />
      <div class="detail-meta">
        <div class="detail-kicker">艺人</div>
        <h2>${escapeHtml(artist.name)}</h2>
        <p>${artist.albumCount} 张专辑 · ${artist.trackCount} 首曲目${durStr ? ` · ${durStr}` : ''}</p>
        <div class="detail-actions">
          <button class="btn btn-primary" id="playArtistBtn" type="button">播放全部</button>
          <button class="btn btn-secondary" id="shuffleArtistBtn" type="button">随机播放</button>
          <button class="btn btn-secondary" id="queueArtistBtn" type="button">加入队列</button>
        </div>
      </div>
    </div>
    <div class="section-block">
      <h2 class="section-title" style="margin-bottom:14px">全部歌曲 (${tracks.length})</h2>
      <div id="artistTrackHost"></div>
    </div>
    ${albums.length ? `<div class="section-block">
      <h2 class="section-title" style="margin-bottom:14px">专辑 (${albums.length})</h2>
      ${buildAlbumGridHTML(albums)}
    </div>` : ''}
  `;
  $('playArtistBtn')?.addEventListener('click', () => playPlayableTracks(tracks));
  $('shuffleArtistBtn')?.addEventListener('click', () => playPlayableTracks(tracks, { shuffle: true }));
  $('queueArtistBtn')?.addEventListener('click', () => {
    tracks.forEach((tr) => player.addToQueue(tr));
    showToast(`已将 ${tracks.length} 首歌曲加入队列`, 'success');
  });
  if (tracks.length) setStickyPlayContext(() => playPlayableTracks(tracks));
  bindAlbumCards(albums);
  mountFilterableTrackList('artistTrackHost', tracks);
}

let tracksScrollObserver = null;

async function renderTracks(append = false) {
  const seq = state.navSeq;
  setViewTitle('歌曲');
  if (!append) applyDefaultAmbient();
  if (tracksScrollObserver) {
    tracksScrollObserver.disconnect();
    tracksScrollObserver = null;
  }
  const pageSize = 200;
  const offset = append ? state.tracksCache.length : 0;
  let res;
  try {
    res = await api.tracks({ sort: 'title', limit: pageSize, offset });
  } catch (err) {
    showToast(`加载歌曲失败: ${err.message}`, 'error');
    return;
  }
  if (state.navSeq !== seq) return;
  const batch = res.tracks || [];
  if (append && batch.length === 0) return;
  state.tracksTotal = typeof res.total === 'number' ? res.total : batch.length;
  state.tracksCache = append ? state.tracksCache.concat(batch) : batch;
  const tracks = state.tracksCache;
  const hasMore = tracks.length < state.tracksTotal;

  const existingHost = $('allTracksHost');
  if (append && existingHost && typeof existingHost._updateTracks === 'function') {
    existingHost._updateTracks(tracks);
    if (!hasMore) $('tracksScrollSentinel')?.remove();
  } else {
    els.viewContainer.innerHTML = tracks.length
      ? `
        <div style="margin-bottom:14px;display:flex;align-items:center;gap:10px;flex-wrap:wrap">
          <button class="btn btn-primary" id="playAllTracksBtn">播放全部</button>
          <button class="btn btn-secondary" id="shuffleAllTracksBtn">随机播放</button>
        </div>
        <div id="allTracksHost"></div>
        ${hasMore ? `<div id="tracksScrollSentinel" style="height:28px"></div>` : ''}
      `
      : `<div class="empty-state"><h3>暂无歌曲</h3></div>`;
    $('playAllTracksBtn')?.addEventListener('click', () => player.playQueue(state.tracksCache, 0));
    $('shuffleAllTracksBtn')?.addEventListener('click', () => {
      const shuffled = shuffleArray(state.tracksCache);
      player.playQueue(shuffled, 0);
    });
    if (tracks.length) {
      setStickyPlayContext(() => player.playQueue(state.tracksCache, 0));
      mountFilterableTrackList('allTracksHost', tracks);
    }
  }
  const sentinel = $('tracksScrollSentinel');
  if (hasMore && sentinel && 'IntersectionObserver' in window) {
    tracksScrollObserver = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) {
          tracksScrollObserver?.disconnect();
          tracksScrollObserver = null;
          renderTracks(true);
        }
      },
      { root: els.mainScroll, rootMargin: '240px' }
    );
    tracksScrollObserver.observe(sentinel);
  }
}

async function openImportPlaylistModal() {
  const isAdmin = isAdminUser();
  let dlTargets = [];
  if (isAdmin) {
    try {
      const tRes = await api.downloadTargets();
      dlTargets = (tRes?.targets || []).filter((t) => t.writable);
    } catch { /* ignore */ }
  }
  const targetOptions = dlTargets.length
    ? dlTargets.map((t) => `<option value="${escapeHtml(t.id)}">${escapeHtml(t.name)}（${t.type === 'webdav' ? 'WebDAV' : '本地'}）</option>`).join('')
    : '<option value="">默认可写目录</option>';

  openModal(`
    <h3 style="margin:0 0 6px">导入外部歌单</h3>
    <p class="panel-desc" style="margin:0 0 12px">支持网易云、QQ音乐、Apple Music、Spotify 公开链接、CSV/M3U8/JSON 文件或纯文本。本地缺少的文件也会保留在歌单中，并支持后台用 LX 源自动补齐下载。</p>
    <div class="import-mode-tabs" id="importModeTabs" role="tablist">
      <button type="button" class="settings-tab-pill active" data-import-mode="url">粘贴链接</button>
      <button type="button" class="settings-tab-pill" data-import-mode="file">上传文件</button>
      <button type="button" class="settings-tab-pill" data-import-mode="text">粘贴文本</button>
    </div>
    <form id="importPlForm">
      <input type="hidden" name="mode" id="importPlMode" value="url" />
      <div class="field" style="margin-bottom:10px">
        <label>歌单名称（粘贴链接时可留空，自动获取原歌单名）</label>
        <input name="name" id="importPlName" placeholder="例如：我的网易云收藏" />
      </div>
      <div id="importUrlPane">
        <div class="field" style="margin-bottom:10px">
          <label>公开歌单链接（支持网易云 / QQ音乐 / Spotify / Apple Music）</label>
          <input name="url" id="importPlUrl" placeholder="https://music.163.com/#/playlist?id=... 或 y.qq.com / open.spotify.com / music.apple.com" />
        </div>
      </div>
      <div id="importFilePane" class="hidden">
        <div class="form-grid" style="margin-bottom:10px">
          <div class="field">
            <label>选择歌单文件</label>
            <input type="file" id="importPlFile" accept=".csv,.tsv,.m3u,.m3u8,.json,.txt" />
          </div>
          <div class="field">
            <label>文件格式</label>
            <select name="format" id="importPlFormat">
              <option value="auto">自动识别（推荐）</option>
              <option value="csv">CSV / TSV（Spotify / Apple Music）</option>
              <option value="m3u8">M3U / M3U8</option>
              <option value="json">Auralis JSON</option>
              <option value="txt">纯文本（歌名 - 歌手）</option>
              <option value="txt-artist-first">纯文本（歌手 - 歌名）</option>
            </select>
          </div>
        </div>
      </div>
      <div id="importTextPane" class="hidden">
        <div class="field" style="margin-bottom:10px">
          <label>文本格式</label>
          <select id="importTxtOrder">
            <option value="txt">每行：歌名 - 歌手（例如：晴天 - 周杰伦）</option>
            <option value="txt-artist-first">每行：歌手 - 歌名（例如：周杰伦 - 晴天）</option>
          </select>
        </div>
      </div>
      <div id="importContentWrap" class="field hidden" style="margin-bottom:10px">
        <label>歌单内容</label>
        <textarea name="content" id="importPlContent" class="lrc-editor-textarea" rows="6" placeholder="晴天 - 周杰伦&#10;灰色轨迹 - BEYOND&#10;或粘贴 CSV / M3U8 / JSON 内容"></textarea>
      </div>
      ${isAdmin ? `
      <div class="import-backfill-box">
        <label class="downgrade-remember" style="margin:0 0 8px">
          <input type="checkbox" id="importAutoBackfill" />
          <span>导入后自动通过已启用的 LX 源在后台下载缺失歌曲</span>
        </label>
        <div class="form-grid hidden" id="importBackfillOpts" style="margin-top:8px">
          <div class="field">
            <label>下载保存到</label>
            <select id="importBackfillSource">${targetOptions}</select>
          </div>
          <div class="field">
            <label>目标音质</label>
            <select id="importBackfillQuality">
              <option value="flac">无损 FLAC（自动回退）</option>
              <option value="320k">320k 高品</option>
              <option value="128k">128k 标准</option>
            </select>
          </div>
        </div>
      </div>` : ''}
      <div class="modal-actions">
        <button type="button" class="btn btn-secondary" id="modalCancelBtn">取消</button>
        <button type="submit" class="btn btn-primary" id="importPlSubmitBtn">导入歌单</button>
      </div>
    </form>
  `);
  $('modalCancelBtn')?.addEventListener('click', closeModal);

  const setMode = (mode) => {
    const modeInput = $('importPlMode');
    if (modeInput) modeInput.value = mode;
    $('importModeTabs')?.querySelectorAll('[data-import-mode]').forEach((b) => {
      b.classList.toggle('active', b.dataset.importMode === mode);
    });
    $('importUrlPane')?.classList.toggle('hidden', mode !== 'url');
    $('importFilePane')?.classList.toggle('hidden', mode !== 'file');
    $('importTextPane')?.classList.toggle('hidden', mode !== 'text');
    $('importContentWrap')?.classList.toggle('hidden', mode === 'url');
  };
  $('importModeTabs')?.querySelectorAll('[data-import-mode]').forEach((btn) => {
    btn.addEventListener('click', () => setMode(btn.dataset.importMode));
  });
  $('importAutoBackfill')?.addEventListener('change', (e) => {
    $('importBackfillOpts')?.classList.toggle('hidden', !e.target.checked);
  });

  $('importPlFile')?.addEventListener('change', async (e) => {
    const file = e.target.files?.[0];
    if (!file) return;
    const text = await file.text();
    const contentEl = $('importPlContent');
    if (contentEl) contentEl.value = text;
    const lower = file.name.toLowerCase();
    const fmtEl = $('importPlFormat');
    if (fmtEl) {
      if (lower.endsWith('.json')) fmtEl.value = 'json';
      else if (lower.endsWith('.csv') || lower.endsWith('.tsv')) fmtEl.value = 'csv';
      else if (lower.endsWith('.m3u') || lower.endsWith('.m3u8')) fmtEl.value = 'm3u8';
      else fmtEl.value = 'auto';
    }
    const nameInput = $('importPlName');
    if (nameInput && !nameInput.value.trim()) {
      nameInput.value = file.name.replace(/\.(m3u8?|json|csv|tsv|txt)$/i, '');
    }
  });
  $('importPlForm')?.addEventListener('submit', async (e) => {
    e.preventDefault();
    const mode = $('importPlMode')?.value || 'url';
    const name = String($('importPlName')?.value || '').trim();
    const url = String($('importPlUrl')?.value || '').trim();
    const content = String($('importPlContent')?.value || '');
    let format = String($('importPlFormat')?.value || 'auto');
    if (mode === 'text') format = String($('importTxtOrder')?.value || 'txt');
    if (mode === 'url' && !url) {
      showToast('请输入公开歌单链接', 'error');
      return;
    }
    if (mode !== 'url' && !content.trim()) {
      showToast('请先选择文件或粘贴歌单内容', 'error');
      return;
    }
    const autoBackfill = Boolean($('importAutoBackfill')?.checked);
    const submitBtn = $('importPlSubmitBtn');
    if (submitBtn) { submitBtn.disabled = true; submitBtn.textContent = mode === 'url' ? '正在抓取歌单…' : '导入中…'; }
    try {
      const payload = {
        name,
        format: mode === 'url' ? 'url' : format,
        url: mode === 'url' ? url : '',
        content: mode === 'url' ? '' : content,
        autoBackfill,
        sourceId: autoBackfill ? String($('importBackfillSource')?.value || '') : '',
        quality: autoBackfill ? String($('importBackfillQuality')?.value || 'flac') : '',
      };
      const res = await api.importPlaylist(payload);
      closeModal();
      await refreshSidebarPlaylists();
      const matched = res?.matched ?? 0;
      const unmatched = res?.unmatched ?? 0;
      const bfQ = res?.backfillQueued ?? 0;
      let msg = `歌单导入成功：已匹配 ${matched} 首`;
      if (unmatched > 0) msg += `，缺少文件 ${unmatched} 首`;
      if (res?.deduplicated > 0) msg += `（已自动去重 ${res.deduplicated} 首）`;
      if (bfQ > 0) msg += `（已加入后台自动下载 ${bfQ} 首）`;
      else if (res?.backfillError) msg += `（自动补齐未启动：${res.backfillError}）`;
      showToast(msg, 'success');
      if (res?.warning) {
        setTimeout(() => showToast(res.warning, 'info', { duration: 6500 }), 3300);
      }
      if (res?.playlist?.id) navigate('playlist', { id: res.playlist.id });
      else if (state.view === 'playlists') renderPlaylistsView();
    } catch (err) {
      showToast(`导入歌单失败: ${err.message}`, 'error');
      if (submitBtn) { submitBtn.disabled = false; submitBtn.textContent = '导入歌单'; }
    }
  });
}

async function renderStats(rangeOverride = null) {
  const seq = state.navSeq;
  if (rangeOverride) state.statsRange = rangeOverride;
  const range = state.statsRange || '30d';
  setViewTitle('听歌统计');
  applyDefaultAmbient();
  const data = await api.stats(range);
  if (state.navSeq !== seq) return;

  const ranges = [
    { id: '7d', label: '近 7 天' },
    { id: '30d', label: '近 30 天' },
    { id: 'year', label: '今年' },
    { id: 'all', label: '全部' },
  ];
  const hours = Array.isArray(data?.hourlyDistribution) ? data.hourlyDistribution : new Array(24).fill(0);
  const maxHour = Math.max(1, ...hours);
  const topTracks = Array.isArray(data?.topTracks) ? data.topTracks : [];
  const topArtists = Array.isArray(data?.topArtists) ? data.topArtists : [];
  const topAlbums = Array.isArray(data?.topAlbums) ? data.topAlbums : [];
  const totalDur = formatTotalDuration(data?.totalDuration || 0) || '0 分钟';

  setViewHtml(`
    <div class="stats-range-bar" role="tablist" aria-label="统计时间范围">
      ${ranges.map((r) => `<button type="button" role="tab" aria-selected="${range === r.id}" class="settings-tab-pill ${range === r.id ? 'active' : ''}" data-stats-range="${r.id}">${r.label}</button>`).join('')}
    </div>
    <div class="stats-grid" style="margin-bottom:24px">
      <div class="stat-card"><div class="stat-value">${data?.totalPlays ?? 0}</div><div class="stat-label">播放次数</div></div>
      <div class="stat-card"><div class="stat-value">${escapeHtml(totalDur)}</div><div class="stat-label">累计听歌时长</div></div>
      <div class="stat-card"><div class="stat-value">${data?.uniqueTracks ?? 0}</div><div class="stat-label">收听不同曲目</div></div>
    </div>
    <section class="section-block panel-card" style="margin-bottom:24px">
      <h3 style="margin:0 0 12px">24 小时听歌时段分布</h3>
      <div class="stats-hourly-chart" role="img" aria-label="24 小时听歌分布柱状图">
        ${hours.map((cnt, h) => {
          const pct = Math.max(4, Math.round((cnt / maxHour) * 100));
          return `
            <div class="stats-hour-col" title="${h}:00 — ${cnt} 次播放">
              <div class="stats-hour-bar-wrap"><div class="stats-hour-bar ${cnt > 0 ? 'has-val' : ''}" style="height:${cnt > 0 ? pct : 3}%"></div></div>
              <span class="stats-hour-label">${h % 3 === 0 ? h : ''}</span>
            </div>`;
        }).join('')}
      </div>
    </section>
    ${topTracks.length ? `
      <section class="section-block" style="margin-bottom:28px">
        <div class="section-header">
          <h2 class="section-title">最常播放的歌曲</h2>
          <button type="button" class="btn btn-secondary btn-sm" id="playStatsTopBtn">播放全部</button>
        </div>
        <div id="statsTopTracksHost"></div>
      </section>` : `
      <div class="empty-state" style="margin-bottom:24px">
        <h3>该时间段暂无听歌记录</h3>
        <p>完整聆听歌曲超过 30 秒后会自动计入听歌统计。</p>
      </div>`}
    ${topArtists.length ? `
      <section class="section-block" style="margin-bottom:28px">
        <h2 class="section-title" style="margin-bottom:14px">最常听的艺人</h2>
        <div class="artist-grid">
          ${topArtists.slice(0, 8).map((ar) => `
            <div class="artist-card" data-stats-artist="${escapeHtml(ar.artistId || '')}">
              <div class="artist-avatar-wrap">
                <img src="${ar.coverId ? api.coverUrl(ar.coverId, 400) : COVER_FALLBACK_URI}" alt="" class="artist-avatar" loading="lazy" />
              </div>
              <div class="album-title">${escapeHtml(ar.name)}</div>
              <div class="album-sub">${ar.playCount} 次播放${ar.totalDuration ? ` · ${formatTotalDuration(ar.totalDuration)}` : ''}</div>
            </div>`).join('')}
        </div>
      </section>` : ''}
    ${topAlbums.length ? `
      <section class="section-block">
        <h2 class="section-title" style="margin-bottom:14px">最常听的专辑</h2>
        <div class="album-grid">
          ${topAlbums.slice(0, 8).map((al) => `
            <div class="album-card" data-stats-album="${escapeHtml(al.albumId || '')}">
              <div class="album-cover-wrap">
                <img src="${al.coverId ? api.coverUrl(al.coverId, 400) : COVER_FALLBACK_URI}" alt="" loading="lazy" />
              </div>
              <div class="album-title">${escapeHtml(al.name)}</div>
              <div class="album-sub">${escapeHtml(al.artist || '')} · ${al.playCount} 次播放</div>
            </div>`).join('')}
        </div>
      </section>` : ''}
  `);

  els.viewContainer.querySelectorAll('[data-stats-range]').forEach((btn) => {
    btn.addEventListener('click', () => renderStats(btn.dataset.statsRange));
  });
  $('playStatsTopBtn')?.addEventListener('click', () => playPlayableTracks(topTracks));
  if (topTracks.length) {
    const host = $('statsTopTracksHost');
    if (host) {
      host.innerHTML = buildTrackTableHTML(topTracks.slice(0, 15));
      bindTrackRows(topTracks.slice(0, 15), {}, host);
    }
  }
  els.viewContainer.querySelectorAll('[data-stats-artist]').forEach((card) => {
    card.addEventListener('click', () => {
      if (card.dataset.statsArtist) navigate('artist', { id: card.dataset.statsArtist });
    });
  });
  els.viewContainer.querySelectorAll('[data-stats-album]').forEach((card) => {
    card.addEventListener('click', () => {
      if (card.dataset.statsAlbum) navigate('album', { id: card.dataset.statsAlbum });
    });
  });
}

async function renderPlaylistsView() {
  const seq = state.navSeq;
  setViewTitle('播放列表');
  applyDefaultAmbient();
  await refreshSidebarPlaylists();
  if (state.navSeq !== seq) return;
  els.viewContainer.innerHTML = `
    <div style="margin-bottom:16px;display:flex;gap:10px;flex-wrap:wrap">
      <button class="btn btn-primary" id="createPlPageBtn" type="button">新建播放列表</button>
      <button class="btn btn-secondary" id="importPlPageBtn" type="button">${icon('upload', 14)} 导入歌单</button>
    </div>
    ${
      state.playlists.length
        ? `<div class="album-grid">
            ${state.playlists
              .map(
                (pl) => `
              <div class="album-card" data-pl-id="${escapeHtml(pl.id)}">
                <div class="album-cover-wrap">
                  <img src="${pl.coverId ? api.coverUrl(pl.coverId, 400) : COVER_FALLBACK_URI}" alt="" loading="lazy" />
                  <button class="card-play-overlay" data-play-pl="${escapeHtml(pl.id)}" title="立即播放歌单" type="button">
                    <svg viewBox="0 0 24 24" width="20" height="20"><path fill="currentColor" d="M8 5v14l11-7z"/></svg>
                  </button>
                </div>
                <div class="album-title">${escapeHtml(pl.name)}</div>
                <div class="album-sub">${pl.trackCount} 首曲目</div>
              </div>`
              )
              .join('')}
          </div>`
        : `<div class="empty-state"><h3>还没有播放列表</h3><p>点击上方按钮创建一个属于你的歌单，或导入 M3U8 / JSON 歌单。</p></div>`
    }
  `;
  $('createPlPageBtn')?.addEventListener('click', openNewPlaylistModal);
  $('importPlPageBtn')?.addEventListener('click', openImportPlaylistModal);
  els.viewContainer.querySelectorAll('[data-pl-id]').forEach((card) => {
    card.addEventListener('click', (e) => {
      if (e.target.closest('[data-play-pl]')) return;
      navigate('playlist', { id: card.dataset.plId });
    });
  });
  els.viewContainer.querySelectorAll('[data-play-pl]').forEach((btn) => {
    btn.addEventListener('click', async (e) => {
      e.stopPropagation();
      try {
        const res = await api.playlist(btn.dataset.playPl);
        if (res.tracks?.length) playPlayableTracks(res.tracks);
        else showToast('该歌单暂无可播放曲目');
      } catch (err) { showToast(`播放失败: ${err.message}`, 'error'); }
    });
  });
}

async function renderPlaylistDetail(id, opts = {}) {
  const seq = state.navSeq;
  const res = await api.playlist(id);
  if (state.navSeq !== seq) return;
  const playlist = res.playlist || {};
  const tracks = res.tracks || [];
  const backfillStatus = res.backfillStatus || {};
  const missingTracks = tracks.filter((t) => t.unavailable);
  const upgradeableTracks = tracks.filter((t) => !t.unavailable && !isLosslessSuffix(t.suffix));
  const lockedUpgradeableCount = upgradeableTracks.filter((t) => Boolean(t.audioLocked)).length;
  const unlockedUpgradeableTracks = upgradeableTracks.filter((t) => !t.audioLocked);
  const readyCount = tracks.length - missingTracks.length;
  const activeBackfillCount = missingTracks.filter((t) => {
    const st = backfillStatus[t.id]?.status;
    return st === 'queued' || st === 'searching' || st === 'downloading' || st === 'uploading';
  }).length;
  const onlyMissing = Boolean(opts.onlyMissing) && missingTracks.length > 0;
  const visibleTracks = onlyMissing ? missingTracks : tracks;
  const isAdmin = isAdminUser();
  let scopedTracks = visibleTracks.slice();
  const getScopedMissing = () => scopedTracks.filter((t) => t.unavailable);

  const cover = playlist.coverId ? api.coverUrl(playlist.coverId, 800) : COVER_FALLBACK_URI;
  applyAmbientFromCover(cover);
  setViewTitle(playlist.name, { hideLarge: true });
  const totalSec = tracks.reduce((s, t) => s + (Number(t.duration) || 0), 0);
  const durStr = formatTotalDuration(totalSec);
  const initialScopedMissing = getScopedMissing();
  setViewHtml(`
    <div class="detail-hero">
      <img src="${cover}" alt="" class="detail-cover" />
      <div class="detail-meta">
        <div class="detail-kicker">播放列表</div>
        <h2>${escapeHtml(playlist.name)}</h2>
        <p>${escapeHtml(playlist.description || '自定义播放列表')} · ${tracks.length} 首曲目${missingTracks.length ? `（已就绪 ${readyCount} · 缺文件 ${missingTracks.length}）` : ''}${durStr ? ` · ${durStr}` : ''}</p>
        <div class="detail-actions">
          <button class="btn btn-primary" id="playPlaylistBtn" type="button">播放</button>
          <button class="btn btn-secondary" id="shufflePlaylistBtn" type="button">随机播放</button>
          <button class="btn btn-secondary" id="cachePlaylistBtn" type="button">离线缓存</button>
          <button class="icon-btn" id="playlistMoreBtn" type="button" title="更多操作" aria-label="更多操作">⋯</button>
        </div>
        <div id="playlistBulkCacheHost" class="hidden"></div>
      </div>
    </div>
    ${missingTracks.length > 0 ? `
    <div class="playlist-missing-bar">
      <div>
        ${onlyMissing
          ? `仅看缺曲 (${missingTracks.length})${activeBackfillCount ? ` · 补齐中 ${activeBackfillCount} 首` : ''}`
          : `有 ${missingTracks.length} 首缺文件曲目${activeBackfillCount ? ` · 补齐中 ${activeBackfillCount} 首` : ''}`}
      </div>
      <div class="playlist-missing-bar-actions">
        <button class="btn btn-ghost btn-sm" id="toggleMissingFilterBtn" type="button">${onlyMissing ? '显示全部' : '仅看缺曲'}</button>
        ${onlyMissing && isAdmin ? `<button class="btn btn-primary btn-sm" id="backfillMissingBtn" type="button" ${initialScopedMissing.length === 0 ? 'disabled' : ''}>补齐这 ${initialScopedMissing.length} 首</button>` : ''}
      </div>
    </div>` : ''}
    <div id="playlistTrackHost"></div>
  `, { preserveScroll: Boolean(opts.preserveScroll) });

  const syncBackfillMissingBtn = () => {
    const btn = $('backfillMissingBtn');
    if (!btn) return;
    const list = getScopedMissing();
    btn.textContent = `补齐这 ${list.length} 首`;
    btn.disabled = list.length === 0;
  };

  const runBackfillMissing = async (targetList, { scoped = false, btn = null } = {}) => {
    if (!targetList.length) {
      showToast('当前范围内没有需要补齐的缺曲', 'info');
      return;
    }
    if (btn) { btn.disabled = true; btn.textContent = '正在加入队列…'; }
    try {
      const payload = {
        quality: 'flac',
        includeLosslessUpgrade: false,
        ...(scoped ? { trackIds: targetList.map((t) => t.id) } : {}),
      };
      const bf = await api.backfillPlaylist(playlist.id, payload);
      const parts = [];
      if (bf.rebound > 0) parts.push(`已本地关联 ${bf.rebound} 首`);
      if (bf.queuedMissing > 0) parts.push(`补齐缺曲 ${bf.queuedMissing} 首`);
      if (parts.length > 0) {
        showToast(`${parts.join(' · ')}，后台队列已启动`, 'success');
        refreshDownloadJobs().catch(() => {});
      } else if (bf.skipped > 0) {
        showToast(`相关 ${bf.skipped} 首缺曲已在后台队列中，请稍候`, 'info');
      } else {
        showToast('目标缺曲已全部处理完成', 'info');
      }
      renderPlaylistDetail(playlist.id, { preserveScroll: true, onlyMissing });
    } catch (err) {
      showToast(`启动失败: ${err.message}`, 'error');
      syncBackfillMissingBtn();
    }
  };

  const runUpgradePlaylistLossless = () => {
    if (!upgradeableTracks.length) return;
    if (!unlockedUpgradeableTracks.length && lockedUpgradeableCount > 0) {
      showToast(`歌单内 ${lockedUpgradeableCount} 首非无损曲目均已锁定音源，已跳过升级`, 'info');
      return;
    }
    const lockNote = lockedUpgradeableCount > 0 ? `（另有 ${lockedUpgradeableCount} 首已锁定音源将自动跳过）` : '';
    openConfirmModal({
      title: '升级歌单为无损音质',
      message: `将把歌单内 ${unlockedUpgradeableTracks.length} 首非无损曲目加入后台升级队列${lockNote}。替换前将执行声纹/频谱质检保护并自动备份旧音源，随时可一键撤回。确定开始？`,
      confirmText: `升级无损 (${unlockedUpgradeableTracks.length})`,
      onConfirm: async () => {
        try {
          const bf = await api.backfillPlaylist(playlist.id, {
            quality: 'flac',
            trackIds: upgradeableTracks.map((t) => t.id),
            includeLosslessUpgrade: true,
          });
          const skippedLocked = Math.max(Number(bf.skippedLocked) || 0, lockedUpgradeableCount);
          const queued = Number(bf.queuedUpgrade ?? bf.queued) || 0;
          if (queued > 0) {
            const lockPart = skippedLocked > 0 ? `，已跳过 ${skippedLocked} 首锁定音源` : '';
            showToast(`已将 ${queued} 首曲目加入无损升级队列（含质检保护${lockPart}）`, 'success');
            startDownloadPolling();
          } else if (skippedLocked > 0 && !(bf.skipped > 0)) {
            showToast(`相关 ${skippedLocked} 首曲目已锁定音源，已跳过升级`, 'info');
          } else if (bf.skipped > 0) {
            const lockPart = skippedLocked > 0 ? `（含 ${skippedLocked} 首锁定音源）` : '';
            showToast(`相关 ${bf.skipped} 首曲目已在后台队列中或已跳过${lockPart}`, 'info');
          } else {
            showToast('当前歌单曲目均已为无损音质', 'info');
          }
          renderPlaylistDetail(playlist.id, { preserveScroll: true, onlyMissing });
        } catch (err) {
          showToast(`启动升级失败: ${err.message}`, 'error');
        }
      },
    });
  };

  $('playPlaylistBtn')?.addEventListener('click', () => playPlayableTracks(tracks));
  $('shufflePlaylistBtn')?.addEventListener('click', () => playPlayableTracks(tracks, { shuffle: true }));
  $('toggleMissingFilterBtn')?.addEventListener('click', () => {
    renderPlaylistDetail(playlist.id, { preserveScroll: true, onlyMissing: !onlyMissing });
  });
  $('backfillMissingBtn')?.addEventListener('click', () => {
    runBackfillMissing(getScopedMissing(), { scoped: true, btn: $('backfillMissingBtn') });
  });
  if (activeBackfillCount > 0) {
    setTimeout(() => {
      if (state.navSeq === seq && state.view === 'playlist' && state.params?.id === playlist.id) {
        renderPlaylistDetail(playlist.id, { preserveScroll: true, onlyMissing });
      }
    }, 4000);
  }
  bindBulkCacheControl($('cachePlaylistBtn'), $('playlistBulkCacheHost'), tracks, playlist.name);
  if (tracks.length) setStickyPlayContext(() => playPlayableTracks(tracks));
  $('playlistMoreBtn')?.addEventListener('click', (e) => {
    e.stopPropagation();
    const rect = e.currentTarget.getBoundingClientRect();
    presentContextMenu(
      `
      <button class="context-menu-item" id="ctxQueuePlaylistBtn" type="button">${icon('queue', 14)} 加入待播队列</button>
      <button class="context-menu-item" id="ctxEditPlaylistBtn" type="button">${icon('edit', 14)} 编辑名称与简介</button>
      ${isAdmin ? `
      <div class="context-menu-sep"></div>
      ${missingTracks.length > 0 ? `<button class="context-menu-item" id="ctxBackfillAllBtn" type="button">${icon('download', 14)} 补齐全部缺曲 (${missingTracks.length})</button>` : ''}
      ${upgradeableTracks.length > 0 ? `<button class="context-menu-item" id="ctxUpgradeLosslessBtn" type="button">${icon('sparkles', 14)} 升级无损音质 (${unlockedUpgradeableTracks.length}${lockedUpgradeableCount > 0 ? ` · ${lockedUpgradeableCount} 锁定` : ''})</button>` : ''}
      <button class="context-menu-item" id="ctxRebindPlaylistBtn" type="button">${icon('music', 14)} 重新匹配本地曲库</button>
      ` : ''}
      <div class="context-menu-sep"></div>
      <button class="context-menu-item" id="ctxExportM3u8Btn" type="button">${icon('download', 14)} 导出 M3U8 歌单</button>
      <button class="context-menu-item" id="ctxExportJsonBtn" type="button">${icon('download', 14)} 导出 JSON 歌单</button>
      <div class="context-menu-sep"></div>
      <button class="context-menu-item danger" id="ctxDeletePlaylistBtn" type="button">${icon('trash', 14)} 删除歌单</button>
      `,
      {
        x: rect.left,
        y: rect.bottom + 6,
        title: playlist.name,
        sub: `${tracks.length} 首曲目`,
        cover: playlist.coverId ? api.coverUrl(playlist.coverId, 128) : '',
      }
    );
    $('ctxQueuePlaylistBtn')?.addEventListener('click', () => {
      closeContextMenu();
      const playable = tracks.filter((tr) => !tr.unavailable);
      playable.forEach((tr) => player.addToQueue(tr));
      showToast(`已将 ${playable.length} 首可播放歌曲加入队列`, 'success');
    });
    $('ctxEditPlaylistBtn')?.addEventListener('click', () => {
      closeContextMenu();
      openEditPlaylistModal(playlist);
    });
    $('ctxBackfillAllBtn')?.addEventListener('click', () => {
      closeContextMenu();
      runBackfillMissing(missingTracks, { scoped: false });
    });
    $('ctxUpgradeLosslessBtn')?.addEventListener('click', () => {
      closeContextMenu();
      runUpgradePlaylistLossless();
    });
    $('ctxRebindPlaylistBtn')?.addEventListener('click', async () => {
      closeContextMenu();
      try {
        const rb = await api.rebindPlaylist(playlist.id);
        if (rb?.rebound > 0) {
          showToast(`已自动关联 ${rb.rebound} 首本地曲目`, 'success');
          renderPlaylistDetail(playlist.id, { preserveScroll: true, onlyMissing });
        } else {
          showToast('暂无新增可匹配的本地曲目', 'info');
        }
      } catch (err) {
        showToast(`重新匹配失败: ${err.message}`, 'error');
      }
    });
    $('ctxExportM3u8Btn')?.addEventListener('click', () => {
      closeContextMenu();
      const a = document.createElement('a');
      a.href = api.exportPlaylistUrl(playlist.id, 'm3u8');
      a.download = '';
      a.addEventListener('click', (ev) => ev.stopPropagation(), { once: true });
      document.body.appendChild(a); a.click(); a.remove();
    });
    $('ctxExportJsonBtn')?.addEventListener('click', () => {
      closeContextMenu();
      const a = document.createElement('a');
      a.href = api.exportPlaylistUrl(playlist.id, 'json');
      a.download = '';
      a.addEventListener('click', (ev) => ev.stopPropagation(), { once: true });
      document.body.appendChild(a); a.click(); a.remove();
    });
    $('ctxDeletePlaylistBtn')?.addEventListener('click', () => {
      closeContextMenu();
      openConfirmModal({
        title: '删除播放列表',
        message: `确定要删除播放列表「${playlist.name}」吗？该操作不会删除本地音频文件。`,
        confirmText: '确认删除',
        danger: true,
        onConfirm: async () => {
          await api.deletePlaylist(playlist.id);
          showToast('已删除播放列表', 'success');
          await refreshSidebarPlaylists();
          navigate('playlists');
        },
      });
    });
  });
  mountFilterableTrackList('playlistTrackHost', visibleTracks, {
    playlistId: playlist.id,
    backfillStatus,
    draggableReorder: !onlyMissing,
    onFilterChange: ({ filteredTracks }) => {
      scopedTracks = filteredTracks;
      syncBackfillMissingBtn();
    },
    onReorder: async (newTrackIds) => {
      try {
        await api.reorderPlaylist(playlist.id, newTrackIds);
        showToast('已保存歌单排序', 'success');
      } catch (err) {
        showToast(`保存排序失败: ${err.message}`, 'error');
        renderPlaylistDetail(playlist.id, { preserveScroll: true });
      }
    },
    emptyText: '歌单内暂无歌曲，可在任意歌曲行的「+」或右键菜单中加入。',
  });
}

const BROWSE_TILE_GRADIENTS = [
  'linear-gradient(135deg, #e13300 0%, #f573a0 100%)',
  'linear-gradient(135deg, #1e3264 0%, #509bf5 100%)',
  'linear-gradient(135deg, #006450 0%, #1db954 100%)',
  'linear-gradient(135deg, #8d67ab 0%, #dc148c 100%)',
  'linear-gradient(135deg, #b02897 0%, #ff4632 100%)',
  'linear-gradient(135deg, #477d95 0%, #2d46b9 100%)',
  'linear-gradient(135deg, #a56752 0%, #e8115b 100%)',
  'linear-gradient(135deg, #148a08 0%, #0d73ec 100%)',
];

async function renderSearch(q, opts = {}) {
  const seq = state.navSeq;
  const query = String(q || '').trim();
  const genre = state.searchFacet?.genre || '';
  const lossless = Boolean(state.searchFacet?.lossless);
  const isBrowseHome = !query && !genre && !lossless;
  const cacheKey = isBrowseHome ? '__browse__' : `${query}|${genre}|${lossless ? '1' : '0'}`;
  const isReplaceMode = Boolean(state.replaceTarget?.track);
  if (!opts.keepTab && state.searchCache?.key !== cacheKey) {
    state.searchTab = isReplaceMode ? 'online' : 'all';
  }
  if (els.globalSearch && els.globalSearch.value !== query) els.globalSearch.value = query;
  if (els.mobileSearchInput && els.mobileSearchInput.value !== query) els.mobileSearchInput.value = query;
  setViewTitle(query ? `搜索：${query}` : genre ? `浏览：${genre}` : lossless ? '无损精选' : '搜索与浏览');
  applyDefaultAmbient();

  let data;
  let controller = null;
  if (state.searchCache && state.searchCache.key === cacheKey) {
    data = state.searchCache.data;
  } else {
    if (state.searchAbort) {
      try { state.searchAbort.abort(); } catch {}
    }
    controller = new AbortController();
    state.searchAbort = controller;
    try {
      data = await api.search(
        isBrowseHome
          ? { limit: 0 }
          : { q: query, genre, lossless: lossless ? '1' : '', lyrics: '1', limit: 50 },
        controller.signal
      );
    } catch (err) {
      if (err?.name === 'AbortError') return;
      showToast(`搜索失败：${err?.message || '未知错误'}`, 'error');
      return;
    }
    if (state.navSeq !== seq) return;
    state.searchCache = { key: cacheKey, data };
  }

  const ensureSearchShell = () => {
    let shell = $('searchPageShell');
    let resultsHost = $('searchResultsHost');
    let pageInput = $('searchPageInput');
    let clearBtn = $('searchClearBtn');
    if (!shell || !resultsHost || !pageInput) {
      setViewHtml(`
        <div class="search-page-shell" id="searchPageShell">
          <div class="search-hero-bar">
            <svg class="search-hero-icon" viewBox="0 0 24 24" width="18" height="18" aria-hidden="true"><path fill="currentColor" d="M15.5 14h-.79l-.28-.27A6.471 6.471 0 0 0 16 9.5 6.5 6.5 0 1 0 9.5 16c1.61 0 3.09-.59 4.23-1.57l.27.28v.79l5 4.99L20.49 19l-4.99-5zm-6 0C7.01 14 5 11.99 5 9.5S7.01 5 9.5 5 14 7.01 14 9.5 11.99 14 9.5 14z"/></svg>
            <input id="searchPageInput" class="search-hero-input" type="search" value="${escapeHtml(query)}" placeholder="搜索歌曲、艺人、专辑、歌单或歌词片段…" autocomplete="off" aria-label="搜索音乐库与在线音源" />
            <button id="searchClearBtn" class="search-clear-btn ${query || genre || lossless ? '' : 'hidden'}" type="button" title="清空搜索与筛选" aria-label="清空搜索">${icon('close', 12)}</button>
          </div>
          <div id="searchResultsHost"></div>
        </div>
      `, { preserveScroll: Boolean(opts.preserveScroll) });
      pageInput = $('searchPageInput');
      clearBtn = $('searchClearBtn');
      resultsHost = $('searchResultsHost');
      if (pageInput) {
        let pageTimer;
        pageInput.addEventListener('compositionstart', () => { state.searchComposing = true; });
        pageInput.addEventListener('compositionend', (e) => {
          state.searchComposing = false;
          const val = e.target.value.trim();
          state.search = val;
          clearTimeout(pageTimer);
          pageTimer = setTimeout(() => navigate('search', { q: val }, { replaceState: true, silent: true }), 180);
        });
        pageInput.addEventListener('input', (e) => {
          if (state.searchComposing) return;
          const val = e.target.value.trim();
          state.search = val;
          clearTimeout(pageTimer);
          pageTimer = setTimeout(() => navigate('search', { q: val }, { replaceState: true, silent: true }), 260);
        });
        pageInput.addEventListener('keydown', (e) => {
          if (e.key === 'Enter' && !state.searchComposing) {
            e.preventDefault();
            clearTimeout(pageTimer);
            const val = pageInput.value.trim();
            if (val) saveSearchHistory(val);
            state.search = val;
            navigate('search', { q: val }, { replaceState: true, silent: true });
          }
        });
      }
      clearBtn?.addEventListener('click', () => {
        state.search = '';
        state.searchFacet = { genre: '', lossless: false };
        state.searchCache = null;
        if (pageInput) pageInput.value = '';
        navigate('search', { q: '' }, { replaceState: true, silent: true, focusSearchInput: true });
      });
    } else {
      cancelPendingSkeleton();
      if (document.activeElement !== pageInput && pageInput.value !== query) {
        pageInput.value = query;
      }
      clearBtn?.classList.toggle('hidden', !(query || genre || lossless));
    }
    if (opts.focusSearchInput && pageInput && document.activeElement !== pageInput) {
      pageInput.focus();
      pageInput.setSelectionRange(pageInput.value.length, pageInput.value.length);
    }
    return resultsHost;
  };

  const resultsHost = ensureSearchShell();

  const historyHtml = state.searchHistory.length
    ? `<div class="search-history-row">
        <span class="source-meta">最近搜索：</span>
        ${state.searchHistory
          .map(
            (item) => `<span class="history-chip-wrap">
              <button class="history-chip" data-history-q="${escapeHtml(item)}" type="button">${escapeHtml(item)}</button>
              <button class="history-chip-del" data-history-del="${escapeHtml(item)}" type="button" title="删除此记录" aria-label="删除 ${escapeHtml(item)}">×</button>
            </span>`
          )
          .join('')}
        <button class="link-btn" id="clearSearchHistoryBtn" type="button" style="font-size:12px">清空</button>
      </div>`
    : '';

  const bindHistory = () => {
    resultsHost.querySelectorAll('[data-history-q]').forEach((chip) => {
      chip.addEventListener('click', () => {
        const kw = chip.dataset.historyQ;
        saveSearchHistory(kw);
        state.search = kw;
        navigate('search', { q: kw }, { replaceState: false });
      });
    });
    resultsHost.querySelectorAll('[data-history-del]').forEach((btn) => {
      btn.addEventListener('click', (e) => {
        e.stopPropagation();
        removeSearchHistoryItem(btn.dataset.historyDel);
        const wrap = btn.closest('.history-chip-wrap');
        const row = btn.closest('.search-history-row');
        wrap?.remove();
        if (row && !row.querySelector('.history-chip-wrap')) row.remove();
      });
    });
    $('clearSearchHistoryBtn')?.addEventListener('click', () => {
      clearSearchHistory();
      resultsHost.querySelector('.search-history-row')?.remove();
    });
  };

  const replaceTarget = state.replaceTarget?.track || null;
  const replaceBannerHtml = replaceTarget ? (() => {
    const metaStr = [
      replaceTarget.duration ? formatTime(replaceTarget.duration) : '',
      replaceTarget.suffix ? String(replaceTarget.suffix).toUpperCase() : '',
      replaceTarget.bitRate ? `${replaceTarget.bitRate}kbps` : '',
      replaceTarget.size ? formatMB(replaceTarget.size) : '',
    ].filter(Boolean).join(' · ');
    const curReplaceQ = getReplaceQuality();
    const pillsHtml = UNIFIED_QUALITY_OPTIONS.map((opt) => `
      <button type="button" class="replace-quality-pill ${opt.id === curReplaceQ ? 'active' : ''}" data-replace-quality="${escapeHtml(opt.id)}" aria-pressed="${opt.id === curReplaceQ ? 'true' : 'false'}">${escapeHtml(opt.short)}</button>
    `).join('');
    return `
      <div class="playlist-backfill-bar" id="replaceModeBanner">
        <div class="playlist-backfill-info">
          <strong>更换音源模式：</strong>正在替换「${escapeHtml(replaceTarget.title || '')} - ${escapeHtml(replaceTarget.artist || '未知艺人')}」${metaStr ? `（${escapeHtml(metaStr)}）` : ''}。可修改上方搜索词、先点「播放」确认完整版，再点「下载替换」。
          <div class="replace-quality-row" role="group" aria-label="替换目标音质">
            <span class="replace-quality-label">替换音质</span>
            ${pillsHtml}
            <label class="replace-keep-cover-opt" style="display:inline-flex;align-items:center;gap:5px;margin-left:10px;font-size:12px;cursor:pointer;user-select:none">
              <input type="checkbox" id="replaceKeepCoverCheck" ${replaceTarget.hasCover ? 'checked' : ''} />
              <span>保留原封面</span>
            </label>
          </div>
        </div>
        <div class="playlist-backfill-actions">
          <button type="button" class="btn btn-secondary btn-sm" id="exitReplaceModeBtn">退出替换</button>
        </div>
      </div>`;
  })() : '';

  const bindReplaceBanner = (curQuery) => {
    resultsHost.querySelectorAll('[data-replace-quality]').forEach((pill) => {
      pill.addEventListener('click', () => {
        const nextQ = setReplaceQuality(pill.dataset.replaceQuality);
        resultsHost.querySelectorAll('[data-replace-quality]').forEach((btn) => {
          const active = btn.dataset.replaceQuality === nextQ;
          btn.classList.toggle('active', active);
          btn.setAttribute('aria-pressed', String(active));
        });
        syncQualityBadge();
        document.querySelectorAll('#lxResultsSection [data-lx-download]').forEach((dlBtn) => {
          dlBtn.title = `以 ${formatUnifiedQuality(nextQ)} 下载替换`;
        });
      });
    });
    $('exitReplaceModeBtn')?.addEventListener('click', () => {
      const ret = state.replaceTarget;
      state.replaceTarget = null;
      if (ret?.returnView && ret.returnView !== 'search') {
        navigate(ret.returnView, ret.returnParams || {});
      } else {
        renderSearch(curQuery, { keepTab: false, preserveScroll: true });
      }
    });
  };

  if (isBrowseHome) {
    const genres = data.facets?.genres || [];
    const losslessCount = data.facets?.losslessCount || 0;
    const browseGridHtml = genres.length
      ? `<div class="section-block">
          <h2 class="section-title" style="margin-bottom:14px">浏览全部流派</h2>
          <div class="search-browse-grid">
            ${genres
              .slice(0, 20)
              .map((g, idx) => {
                const coverIds = Array.isArray(g.coverIds) ? g.coverIds.filter(Boolean).slice(0, 3) : [];
                const hasPoster = coverIds.length > 0;
                const bgSrc = hasPoster ? api.coverUrl(coverIds[0], 400) : '';
                const collageHtml = hasPoster
                  ? `<div class="browse-tile-collage" aria-hidden="true">${coverIds
                      .map((cid) => `<img class="browse-tile-thumb" src="${api.coverUrl(cid, 400)}" alt="" loading="lazy" />`)
                      .join('')}</div>`
                  : '';
                const subHtml = g.subLabel ? `<span class="browse-tile-sub">${escapeHtml(g.subLabel)}</span>` : '';
                return `
              <button class="browse-tile ${hasPoster ? 'has-poster' : ''}" data-browse-genre="${escapeHtml(g.value)}"${!hasPoster ? ` style="background:${BROWSE_TILE_GRADIENTS[idx % BROWSE_TILE_GRADIENTS.length]}"` : ''} type="button">
                ${hasPoster ? `<img class="browse-tile-bg" src="${bgSrc}" alt="" loading="lazy" aria-hidden="true" />` : ''}
                ${collageHtml}
                <span class="browse-tile-title">${escapeHtml(g.value)}</span>
                ${subHtml}
                <span class="browse-tile-count">${g.count} 首曲目</span>
              </button>`;
              })
              .join('')}
          </div>
        </div>`
      : `<div class="empty-state"><p style="margin:0">输入关键词搜索本地曲库（支持多词跨字段、歌词与在线音源），或先扫描添加音乐。</p></div>`;

    resultsHost.innerHTML = `
      ${replaceBannerHtml}
      ${historyHtml}
      <div class="section-block">
        <h2 class="section-title" style="margin-bottom:12px">快捷精选</h2>
        <div class="search-quick-row">
          <button class="search-facet-pill" id="browseLosslessBtn" type="button">${icon('sparkles', 13)} 无损 Hi-Res${losslessCount ? ` (${losslessCount})` : ''}</button>
          <button class="search-facet-pill" id="browseStarredBtn" type="button">${icon('heartFill', 13)} 我的收藏</button>
          <button class="search-facet-pill" id="browseRecentBtn" type="button">${icon('clock', 13)} 最近常听</button>
          <button class="search-facet-pill" id="browseArtistsBtn" type="button">${icon('artist', 13)} 全部艺人 (${data.totals?.artists || 0})</button>
          <button class="search-facet-pill" id="browseAlbumsBtn" type="button">${icon('album', 13)} 全部专辑 (${data.totals?.albums || 0})</button>
          <button class="search-facet-pill" id="browseUrlExtractBtn" type="button">${icon('download', 13)} 从链接提取音频</button>
        </div>
      </div>
      ${browseGridHtml}
    `;
    bindReplaceBanner('');
    bindHistory();
    $('browseLosslessBtn')?.addEventListener('click', () => {
      state.searchFacet = { genre: '', lossless: true };
      renderSearch('', { keepTab: false });
    });
    $('browseStarredBtn')?.addEventListener('click', () => navigate('smart-playlist', { id: 'smart-starred' }));
    $('browseRecentBtn')?.addEventListener('click', () => navigate('smart-playlist', { id: 'smart-frequent' }));
    $('browseArtistsBtn')?.addEventListener('click', () => navigate('artists'));
    $('browseAlbumsBtn')?.addEventListener('click', () => navigate('albums'));
    $('browseUrlExtractBtn')?.addEventListener('click', () => openUrlExtractModal());
    resultsHost.querySelectorAll('[data-browse-genre]').forEach((tile) => {
      tile.addEventListener('click', () => {
        state.searchFacet = { genre: tile.dataset.browseGenre, lossless: false };
        renderSearch(query, { keepTab: false });
      });
    });
    return;
  }

  const albums = data.albums || [];
  const tracks = data.tracks || [];
  const artists = data.artists || [];
  const playlists = data.playlists || [];
  const lyricMatches = data.lyricMatches || [];
  const topResult = data.topResult || null;
  const topSongs = (data.topSongs && data.topSongs.length ? data.topSongs : tracks.slice(0, 4));
  const facetGenres = data.facets?.genres || [];
  const tab = state.searchTab || 'all';
  const localTotal = artists.length + albums.length + tracks.length + playlists.length + lyricMatches.length;

  const suggestionHtml = data.suggestion
    ? `<div class="search-suggestion-banner">你是不是要找：<button class="link-btn" id="searchSuggestionBtn" type="button">${escapeHtml(data.suggestion)}</button></div>`
    : '';

  const activeGenreObj = genre ? facetGenres.find((g) => g.value === genre) : null;
  const genreHeaderHtml = genre
    ? `<div class="playlist-backfill-bar" style="margin-bottom:14px">
        <div class="playlist-backfill-info">
          <strong>流派：${escapeHtml(genre)}</strong>${activeGenreObj?.subLabel ? ` <span class="source-meta" style="margin-left:6px;text-transform:uppercase">${escapeHtml(activeGenreObj.subLabel)}</span>` : ''} · 共 ${tracks.length} 首匹配曲目
        </div>
        <div class="playlist-backfill-actions">
          ${tracks.length ? `<button class="btn btn-primary btn-sm" id="playGenreAllBtn" type="button">播放全部 (${tracks.length})</button>` : ''}
          <button class="btn btn-secondary btn-sm" id="backToBrowseBtn" type="button">全部流派</button>
        </div>
      </div>`
    : '';

  const facetPillsHtml = `
    <div class="search-facet-row" aria-label="筛选条件">
      <button class="search-facet-pill ${lossless ? 'active' : ''}" id="facetLosslessBtn" type="button">无损 Hi-Res${data.facets?.losslessCount ? ` (${data.facets.losslessCount})` : ''}</button>
      ${facetGenres
        .slice(0, 6)
        .map(
          (g) => `<button class="search-facet-pill ${genre === g.value ? 'active' : ''}" data-facet-genre="${escapeHtml(g.value)}" type="button">${escapeHtml(g.value)} (${g.count})</button>`
        )
        .join('')}
      ${genre || lossless ? `<button class="link-btn" id="clearFacetsBtn" type="button" style="font-size:12px">清除筛选</button>` : ''}
    </div>`;

  let topCardHtml = '';
  if (topResult) {
    if (topResult.type === 'artist' && topResult.artist) {
      const ar = topResult.artist;
      topCardHtml = `
        <div class="top-result-card" id="topResultCard" data-top-type="artist">
          <img class="top-result-cover is-artist" src="${api.coverUrl(ar.coverId || ar.id, 400)}" alt="" />
          <h3 class="top-result-title">${highlightQuery(ar.name, query)}</h3>
          <div class="top-result-sub">
            <span class="badge badge-accent">最佳匹配 · 艺人</span>
            <span>${ar.albumCount} 张专辑 · ${ar.trackCount} 首</span>
          </div>
          <button class="top-result-play" id="topResultPlayBtn" type="button" title="播放艺人热门歌曲">
            <svg viewBox="0 0 24 24" width="22" height="22"><path fill="currentColor" d="M8 5v14l11-7z"/></svg>
          </button>
        </div>`;
    } else if (topResult.type === 'album' && topResult.album) {
      const al = topResult.album;
      topCardHtml = `
        <div class="top-result-card" id="topResultCard" data-top-type="album">
          <img class="top-result-cover" src="${api.coverUrl(al.coverId || al.id, 400)}" alt="" />
          <h3 class="top-result-title">${highlightQuery(al.name, query)}</h3>
          <div class="top-result-sub">
            <span class="badge badge-accent">最佳匹配 · 专辑</span>
            <span>${highlightQuery(al.artist, query)}</span>
          </div>
          <button class="top-result-play" id="topResultPlayBtn" type="button" title="播放整张专辑">
            <svg viewBox="0 0 24 24" width="22" height="22"><path fill="currentColor" d="M8 5v14l11-7z"/></svg>
          </button>
        </div>`;
    } else if (topResult.type === 'playlist' && topResult.playlist) {
      const pl = topResult.playlist;
      topCardHtml = `
        <div class="top-result-card" id="topResultCard" data-top-type="playlist">
          <img class="top-result-cover" src="${pl.coverId ? api.coverUrl(pl.coverId, 400) : COVER_FALLBACK_URI}" alt="" />
          <h3 class="top-result-title">${highlightQuery(pl.name, query)}</h3>
          <div class="top-result-sub">
            <span class="badge badge-accent">最佳匹配 · 歌单</span>
            <span>${pl.trackCount} 首曲目</span>
          </div>
          <button class="top-result-play" id="topResultPlayBtn" type="button" title="播放歌单">
            <svg viewBox="0 0 24 24" width="22" height="22"><path fill="currentColor" d="M8 5v14l11-7z"/></svg>
          </button>
        </div>`;
    } else if (topResult.track) {
      const tr = topResult.track;
      topCardHtml = `
        <div class="top-result-card" id="topResultCard" data-top-type="track">
          <img class="top-result-cover" src="${api.coverUrl(tr.id, 400)}" alt="" />
          <h3 class="top-result-title">${highlightQuery(tr.title, query)}</h3>
          <div class="top-result-sub">
            <span class="badge badge-accent">最佳匹配 · 歌曲</span>
            <span>${highlightQuery(tr.artist, query)}</span>
          </div>
          <button class="top-result-play" id="topResultPlayBtn" type="button" title="立即播放">
            <svg viewBox="0 0 24 24" width="22" height="22"><path fill="currentColor" d="M8 5v14l11-7z"/></svg>
          </button>
        </div>`;
    }
  }

  const topSplitHtml = topCardHtml
    ? `<div class="search-top-grid">
        ${topCardHtml}
        <div>
          <h2 class="section-title" style="margin:0 0 10px">${topResult?.type === 'artist' ? `${escapeHtml(topResult.artist.name)} 的热门歌曲` : '热门匹配歌曲'}</h2>
          <div class="top-songs-list">
            ${topSongs
              .map(
                (tr, i) => `
              <div class="top-song-row" data-top-song-idx="${i}">
                <img class="queue-thumb" src="${api.coverUrl(tr.id, 128)}" alt="" loading="lazy" />
                <div class="queue-meta">
                  <div class="queue-title">${highlightQuery(tr.title, query)}</div>
                  <div class="queue-sub">${highlightQuery(tr.artist, query)}${tr.album ? ` · ${highlightQuery(tr.album, query)}` : ''}</div>
                </div>
                <div class="top-song-actions">
                  <button class="btn btn-ghost" data-top-next="${i}" type="button" title="下一首播放">下一首</button>
                  <button class="btn btn-ghost" data-top-enqueue="${i}" type="button" title="加入待播队列">队列</button>
                </div>
                <span class="track-duration-cell">${tr.duration ? formatTime(tr.duration) : ''}</span>
              </div>`
              )
              .join('')}
          </div>
        </div>
      </div>`
    : '';

  const tabDefs = [
    ['all', '全部', null],
    ['songs', '歌曲', tracks.length],
    ['albums', '专辑', albums.length],
    ['artists', '艺人', artists.length],
    ['playlists', '歌单', playlists.length],
    ['lyrics', '歌词', lyricMatches.length],
    ...(query ? [['online', '在线音源', null]] : []),
  ];
  const tabsHtml = `<div class="search-tab-row" role="tablist" aria-label="搜索结果分类">
      ${tabDefs
        .map(([id, label, cnt]) => {
          const countHtml = id === 'online' ? ' <span id="lxTabCount"></span>' : cnt !== null ? ` (${cnt})` : '';
          return `<button class="search-tab ${tab === id ? 'active' : ''}" data-search-tab="${id}" role="tab" aria-selected="${tab === id}" type="button">${label}${countHtml}</button>`;
        })
        .join('')}
    </div>`;

  const artistsHtml = artists.length
    ? `<div class="section-block"><h2 class="section-title" style="margin-bottom:14px">艺人 (${artists.length})</h2>
        <div class="artist-grid">${artists.map((ar) => `<div class="artist-card" data-search-artist="${escapeHtml(ar.id)}"><img src="${api.coverUrl(ar.coverId || ar.id, 400)}" alt="" class="artist-avatar" loading="lazy" /><div class="album-title">${highlightQuery(ar.name, query)}</div><div class="album-sub">${ar.albumCount} 张专辑 · ${ar.trackCount} 首</div></div>`).join('')}</div></div>`
    : (tab === 'artists' ? '<div class="empty-state"><p style="margin:0">没有找到匹配的艺人</p></div>' : '');

  const albumsHtml = albums.length
    ? `<div class="section-block"><h2 class="section-title" style="margin-bottom:14px">专辑 (${albums.length})</h2>${buildAlbumGridHTML(albums)}</div>`
    : (tab === 'albums' ? '<div class="empty-state"><p style="margin:0">没有找到匹配的专辑</p></div>' : '');

  const playlistsHtml = playlists.length
    ? `<div class="section-block"><h2 class="section-title" style="margin-bottom:14px">歌单 (${playlists.length})</h2>
        <div class="album-grid">${playlists.map((pl) => `<div class="album-card" data-search-playlist="${escapeHtml(pl.id)}"><div class="album-cover-wrap"><img src="${pl.coverId ? api.coverUrl(pl.coverId, 400) : COVER_FALLBACK_URI}" alt="" loading="lazy" /></div><div class="album-title">${highlightQuery(pl.name, query)}</div><div class="album-sub">${pl.trackCount} 首曲目</div></div>`).join('')}</div></div>`
    : (tab === 'playlists' ? '<div class="empty-state"><p style="margin:0">没有找到匹配的歌单</p></div>' : '');

  const lyricsHtml = lyricMatches.length
    ? `<div class="section-block"><h2 class="section-title" style="margin-bottom:14px">歌词匹配 (${lyricMatches.length})</h2>
        <div class="lyric-match-list">${lyricMatches
          .map(
            (lm, idx) => `
          <div class="lyric-match-card" data-lyric-match-idx="${idx}">
            <img class="queue-thumb" src="${api.coverUrl(lm.track.id, 128)}" alt="" loading="lazy" />
            <div class="queue-meta">
              <div class="queue-title">${highlightQuery(lm.track.title, query)}</div>
              <div class="queue-sub">${escapeHtml(lm.track.artist)}${lm.track.album ? ` · ${escapeHtml(lm.track.album)}` : ''}</div>
              <div class="lyric-match-snippet">“${highlightQuery(lm.snippet, query)}”</div>
            </div>
            <span class="badge">播放</span>
          </div>`
          )
          .join('')}</div></div>`
    : (tab === 'lyrics' ? '<div class="empty-state"><p style="margin:0">本地歌词中未找到匹配片段</p></div>' : '');

  const songsHtml = tracks.length
    ? `<div class="section-block"><h2 class="section-title" style="margin-bottom:14px">${tab === 'all' ? '全部匹配歌曲' : '歌曲'} (${tracks.length})</h2>${buildTrackTableHTML(tracks)}</div>`
    : (tab === 'songs' ? '<div class="empty-state"><p style="margin:0">没有找到匹配的歌曲</p></div>' : '');

  const localEmptyHtml = tab === 'all' && localTotal === 0
    ? `<div class="empty-state" id="searchLocalEmpty"><p style="margin:0">本地曲库中未找到匹配「${escapeHtml(query || genre || '无损')}」的结果${query ? '，正在检查在线音源…' : '。'}</p></div>`
    : '';

  const lxMountHtml = query && (tab === 'all' || tab === 'online') ? '<div id="lxSearchMount"></div>' : '';

  const prevScroll = opts.preserveScroll && els.mainScroll ? els.mainScroll.scrollTop : 0;
  resultsHost.innerHTML = `
    ${replaceBannerHtml}
    ${historyHtml}
    ${suggestionHtml}
    ${genreHeaderHtml}
    ${facetPillsHtml}
    ${tabsHtml}
    ${localEmptyHtml}
    ${tab === 'all' ? topSplitHtml : ''}
    ${tab === 'all' || tab === 'artists' ? artistsHtml : ''}
    ${tab === 'all' || tab === 'albums' ? albumsHtml : ''}
    ${tab === 'all' || tab === 'playlists' ? playlistsHtml : ''}
    ${tab === 'all' || tab === 'lyrics' ? lyricsHtml : ''}
    ${tab === 'all' || tab === 'songs' ? songsHtml : ''}
    ${lxMountHtml}
  `;
  if (opts.preserveScroll && els.mainScroll) {
    els.mainScroll.scrollTop = prevScroll;
  }

  bindHistory();
  $('playGenreAllBtn')?.addEventListener('click', () => playPlayableTracks(tracks));
  $('backToBrowseBtn')?.addEventListener('click', () => {
    state.searchFacet = { genre: '', lossless: false };
    state.search = '';
    renderSearch('', { keepTab: false });
  });

  $('searchSuggestionBtn')?.addEventListener('click', () => {
    const kw = data.suggestion;
    saveSearchHistory(kw);
    state.search = kw;
    navigate('search', { q: kw });
  });
  $('facetLosslessBtn')?.addEventListener('click', () => {
    state.searchFacet = { ...state.searchFacet, lossless: !lossless };
    renderSearch(query, { keepTab: true, preserveScroll: true });
  });
  els.viewContainer.querySelectorAll('[data-facet-genre]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const g = btn.dataset.facetGenre;
      state.searchFacet = { ...state.searchFacet, genre: genre === g ? '' : g };
      renderSearch(query, { keepTab: true, preserveScroll: true });
    });
  });
  $('clearFacetsBtn')?.addEventListener('click', () => {
    state.searchFacet = { genre: '', lossless: false };
    renderSearch(query, { keepTab: true, preserveScroll: true });
  });
  els.viewContainer.querySelectorAll('[data-search-tab]').forEach((btn) => {
    btn.addEventListener('click', () => {
      if (state.searchTab === btn.dataset.searchTab) return;
      state.searchTab = btn.dataset.searchTab;
      renderSearch(query, { keepTab: true, preserveScroll: true });
    });
  });
  els.viewContainer.querySelectorAll('[data-search-artist]').forEach((card) => {
    card.addEventListener('click', () => {
      if (query) saveSearchHistory(query);
      navigate('artist', { id: card.dataset.searchArtist });
    });
  });
  els.viewContainer.querySelectorAll('[data-search-playlist]').forEach((card) => {
    card.addEventListener('click', () => {
      if (query) saveSearchHistory(query);
      navigate('playlist', { id: card.dataset.searchPlaylist });
    });
  });
  els.viewContainer.querySelectorAll('[data-lyric-match-idx]').forEach((card) => {
    card.addEventListener('click', () => {
      const lm = lyricMatches[Number(card.dataset.lyricMatchIdx)];
      if (lm?.track) {
        if (query) saveSearchHistory(query);
        playSingleSearchTrack(lm.track);
      }
    });
  });

  $('topResultPlayBtn')?.addEventListener('click', async (e) => {
    e.stopPropagation();
    if (query) saveSearchHistory(query);
    if (!topResult) return;
    if (topResult.type === 'artist' && topResult.artist) {
      if (topSongs.length) {
        player.playQueue(topSongs, 0);
      } else {
        const res = await api.artist(topResult.artist.id).catch(() => null);
        if (res?.tracks?.length) player.playQueue(res.tracks, 0);
      }
    } else if (topResult.type === 'album' && topResult.album) {
      const res = await api.album(topResult.album.id).catch(() => null);
      if (res?.tracks?.length) player.playQueue(res.tracks, 0);
    } else if (topResult.type === 'playlist' && topResult.playlist) {
      const res = await api.playlist(topResult.playlist.id).catch(() => null);
      if (res?.tracks?.length) player.playQueue(res.tracks, 0);
    } else if (topResult.track) {
      playSingleSearchTrack(topResult.track);
    }
  });
  $('topResultCard')?.addEventListener('click', () => {
    if (query) saveSearchHistory(query);
    if (!topResult) return;
    if (topResult.type === 'artist' && topResult.artist) navigate('artist', { id: topResult.artist.id });
    else if (topResult.type === 'album' && topResult.album) navigate('album', { id: topResult.album.id });
    else if (topResult.type === 'playlist' && topResult.playlist) navigate('playlist', { id: topResult.playlist.id });
    else if (topResult.track?.albumId) navigate('album', { id: topResult.track.albumId });
  });
  els.viewContainer.querySelectorAll('[data-top-song-idx]').forEach((row) => {
    row.addEventListener('click', (e) => {
      if (e.target.closest('button')) return;
      const tr = topSongs[Number(row.dataset.topSongIdx)];
      if (tr) {
        if (query) saveSearchHistory(query);
        playSingleSearchTrack(tr);
      }
    });
  });
  els.viewContainer.querySelectorAll('[data-top-next]').forEach((btn) => {
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      const tr = topSongs[Number(btn.dataset.topNext)];
      if (tr) {
        player.playNext(tr);
        showToast(`已将「${tr.title}」插队到下一首`, 'success');
      }
    });
  });
  els.viewContainer.querySelectorAll('[data-top-enqueue]').forEach((btn) => {
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      const tr = topSongs[Number(btn.dataset.topEnqueue)];
      if (tr) {
        player.addToQueue(tr);
        showToast(`已将「${tr.title}」加入待播队列`, 'success');
      }
    });
  });

  bindReplaceBanner(query);
  bindAlbumCards(albums);
  bindTrackRows(tracks);
  if (query && (tab === 'all' || tab === 'online')) {
    const parseLxIntervalSec = (iv) => {
      const parts = String(iv || '').trim().split(':');
      if (parts.length === 2) {
        const m = Number(parts[0]), s = Number(parts[1]);
        if (Number.isFinite(m) && Number.isFinite(s)) return m * 60 + s;
      }
      return 0;
    };
    const localSearchMap = new Map();
    const indexTrackIntoMap = (map, tr) => {
      if (!tr || tr.unavailable) return;
      const key = canonicalTrackKey(tr.artist || '', tr.title || '');
      if (!key) return;
      const lossless = isLosslessSuffix(tr.suffix);
      const prev = map.get(key);
      if (!prev || (lossless && !prev.lossless)) {
        map.set(key, { lossless, suffix: String(tr.suffix || '').toUpperCase() || 'AUDIO' });
      }
    };
    tracks.forEach((tr) => indexTrackIntoMap(localSearchMap, tr));
    (state.tracksCache || []).forEach((tr) => indexTrackIntoMap(localSearchMap, tr));
    if (!state.localLibraryIndex && !state.localLibraryIndexPromise) {
      state.localLibraryIndexPromise = api.tracks({ limit: 5000, offset: 0 })
        .then((res) => {
          const idxMap = new Map();
          (res?.tracks || []).forEach((tr) => indexTrackIntoMap(idxMap, tr));
          state.localLibraryIndex = idxMap;
        })
        .catch(() => {})
        .finally(() => { state.localLibraryIndexPromise = null; });
    }
    const getInLibraryBadge = (hit) => {
      if (!hit) return null;
      const key = canonicalTrackKey(hit.singer || hit.artist || '', hit.name || hit.title || '');
      if (!key) return null;
      const match = localSearchMap.get(key) || state.localLibraryIndex?.get(key);
      if (!match) return null;
      if (match.lossless) {
        return {
          label: `已在库 · ${match.suffix || 'FLAC'}`,
          tier: 'lossless',
          title: `本地曲库已收录此曲的无损版本 (${match.suffix || 'FLAC'})`,
        };
      }
      return {
        label: '可升无损',
        tier: 'upgrade',
        title: `本地曲库已有 ${match.suffix || '有损'} 版本，可下载无损升级`,
      };
    };
    mountLxSearch(query, () => state.navSeq !== seq, {
      mountEl: $('lxSearchMount'),
      signal: controller?.signal,
      toast: showToast,
      replaceMode: Boolean(replaceTarget),
      downloadLabel: replaceTarget ? '下载替换' : '下载',
      getPlayQuality: () => player.quality,
      getDownloadQuality: () => (replaceTarget ? getReplaceQuality() : player.downloadQuality),
      confirmDowngrade: confirmDownloadDowngradeModal,
      isStarred: (id, hit) => isTrackStarredByIdOrMeta(id, hit),
      getInLibraryBadge,
      onOpenQuality: () => {
        closeAllPopovers('quality');
        els.qualityPopover?.classList.remove('hidden');
        els.qualityBadgeBtn?.classList.add('active');
        els.qualityBadgeBtn?.setAttribute('aria-expanded', 'true');
        renderQualityPopover();
      },
      onLoaded: (count) => {
        const badge = $('lxTabCount');
        if (badge) badge.textContent = count > 0 ? `(${count})` : '';
        const emptyEl = $('searchLocalEmpty');
        if (emptyEl) {
          if (count > 0) emptyEl.remove();
          else emptyEl.innerHTML = `<p style="margin:0">本地曲库与在线音源均未找到匹配「${escapeHtml(query)}」的结果。</p>`;
        }
      },
      onPlay: (hit, r) => {
        if (query) saveSearchHistory(query);
        playSingleSearchTrack(lxHitToTrack(hit, r));
      },
      onPlayNext: (hit, r) => {
        const tr = lxHitToTrack(hit, r);
        player.playNext(tr);
        showToast(`已将「${tr.title}」插队到下一首`, 'success');
      },
      onEnqueue: (hit, r) => {
        const tr = lxHitToTrack(hit, r);
        player.addToQueue(tr);
        showToast(`已将「${tr.title}」加入待播队列`, 'success');
      },
      onStar: async (hit, btn) => {
        const tr = lxHitToTrack(hit);
        const nowStarred = await toggleStarTrack(tr.id, tr);
        if (btn) {
          btn.textContent = nowStarred ? '♥' : '♡';
          btn.classList.toggle('active', nowStarred);
          btn.title = nowStarred ? '取消收藏' : '收藏歌曲';
        }
      },
      onAddToPlaylist: (hit) => {
        const tr = lxHitToTrack(hit);
        openAddToPlaylistModal(tr.id, tr);
      },
      onOpenMenu: (hit, event, helpers) => {
        openLxContextMenu(hit, event, helpers);
      },
      onDownload: async (hit, r, actualQ, btn) => {
        if (state.replaceTarget?.track) {
          const target = state.replaceTarget.track;
          const prevLabel = btn ? btn.textContent : '';
          if (btn) { btn.disabled = true; btn.textContent = '替换中…'; }
          try {
            const keepCoverEl = $('replaceKeepCoverCheck');
            const keepCover = keepCoverEl ? Boolean(keepCoverEl.checked) : Boolean(target.hasCover);
            const saved = await api.lxSaveToLibrary({
              token: hit.token,
              streamToken: r?.streamToken || '',
              quality: actualQ,
              replaceTrackId: target.id,
              replacePlaylistId: state.replaceTarget.playlistId || '',
              sourceId: target.sourceId || '',
              title: target.title || hit.name || '',
              artist: target.artist || hit.singer || '',
              album: target.album || hit.albumName || '',
              duration: parseLxIntervalSec(hit.interval),
              cover: hit.cover || '',
              keepCover,
              saveLyrics: true,
            });
            if (saved?.track) {
              let swappedQueue = false;
              for (let i = 0; i < player.queue.length; i += 1) {
                if (player.queue[i]?.id === target.id) {
                  player.queue[i] = { ...player.queue[i], ...saved.track };
                  swappedQueue = true;
                }
              }
              if (swappedQueue) {
                renderQueue(player.queue, player.currentIndex);
                if (state.stageOpen) renderStageQueue();
              }
              const curTrack = player.currentTrack();
              if (curTrack && curTrack.id === target.id) {
                els.playerTitle.textContent = curTrack.title;
                renderPlayerSubLinks(curTrack);
                syncQualityBadge();
                renderNowPlaying();
                if (state.stageOpen) renderStage();
                player.reloadCurrentQuality().catch(() => {});
              }
            }
            state.searchCache = null;
            refreshUpgradeBackupsCache().catch(() => {});
            const ret = state.replaceTarget;
            state.replaceTarget = null;
            const newDur = saved?.track?.duration ? formatTime(saved.track.duration) : '';
            const newSuf = saved?.track?.suffix ? String(saved.track.suffix).toUpperCase() : '';
            showToast(`已替换「${target.title}」为新音源${newSuf || newDur ? `（${[newSuf, newDur].filter(Boolean).join(' · ')}）` : ''}`, 'success');
            if (ret?.returnView && ret.returnView !== 'search') {
              navigate(ret.returnView, ret.returnParams || {});
            } else {
              renderSearch(query, { keepTab: false });
            }
          } catch (err) {
            showToast(`替换失败: ${err.message}`, 'error');
            if (btn) { btn.disabled = false; btn.textContent = prevLabel || '下载替换'; }
          }
          return;
        }
        const tr = lxHitToTrack(hit, r);
        await downloadLxTrack({ track: tr, streamUrl: r.streamUrl, actualQ, token: hit.token });
      },
      onBatchDownload: !replaceTarget && isAdminUser() ? (hits, q) => enqueueLxBatchDownloads(hits, q) : null,
    });
  }
}

function renderConnectPanel() {
  const listEl = $('connectDevicesList');
  if (!listEl) return;
  if (!state.connectDevices.length) {
    listEl.innerHTML = `<div class="source-meta">${state.connectOnline ? '仅当前设备在线' : '正在重连设备服务…'}</div>`;
    return;
  }
  listEl.innerHTML = `<div style="display:flex;flex-direction:column;gap:8px">${buildConnectDeviceCardsHTML()}</div>`;
  bindConnectDeviceCardEvents(listEl, { closePopover: false });
}

async function renderSettings(opts = {}) {
  const seq = state.navSeq;
  const isAdmin = isAdminUser();
  setViewTitle(isAdmin ? '媒体库与设置' : '偏好设置');
  applyDefaultAmbient();

  let boot = null;
  try {
    if (typeof api.settingsBootstrap === 'function') {
      boot = await api.settingsBootstrap();
    }
  } catch (err) {
    if (err?.status !== 404) {
      // Fall back to individual endpoints if bootstrap is unavailable or errored
    }
    boot = null;
  }

  let sources = [];
  let subInfo = {};
  let users = [];
  let lxRes = { enabled: false, scripts: [] };
  let health = null;
  let netSettings = { proxyUrl: '', configured: false };
  let extSourcesRes = { bilibiliEnabled: true, bilibiliSearch: false, ytmEnabled: true, ytmSearch: false, musicbrainzEnabled: true };
  let ytCookiesRes = { configured: false, status: 'unconfigured', lineCount: 0, updatedAt: '', lastError: '', lastCheckedAt: '' };
  let acoustidCfg = null;
  let upgradeSafetyRes = null;

  if (boot && typeof boot === 'object') {
    sources = Array.isArray(boot.sources) ? boot.sources : (boot.sources?.sources || []);
    subInfo = boot.subsonicInfo || {};
    users = Array.isArray(boot.users) ? boot.users : (boot.users?.users || []);
    lxRes = boot.lxStatus || { enabled: false, scripts: [] };
    health = boot.health || null;
    netSettings = boot.network || { proxyUrl: '', configured: false };
    extSourcesRes = boot.extSources || extSourcesRes;
    ytCookiesRes = boot.youtubeCookies || ytCookiesRes;
    acoustidCfg = boot.acoustid || null;
    upgradeSafetyRes = boot.upgradeSafety || null;
  } else {
    const [sourcesRes, subInfoRes, usersRes, lxFallback, healthRes, netRes, extRes, ytRes, ugSafetyRes] = await Promise.all([
      isAdmin ? api.sources().catch(() => ({ sources: [] })) : Promise.resolve({ sources: [] }),
      api.subsonicInfo().catch(() => ({})),
      isAdmin ? api.users().catch(() => ({ users: [] })) : Promise.resolve({ users: [] }),
      isAdmin ? api.lxStatus().catch(() => ({ enabled: false, scripts: [] })) : Promise.resolve({ enabled: false, scripts: [] }),
      api.health().catch(() => null),
      isAdmin ? api.networkSettings().catch(() => ({ proxyUrl: '', configured: false })) : Promise.resolve({ proxyUrl: '', configured: false }),
      isAdmin
        ? api.extSourcesSettings().catch(() => ({ bilibiliEnabled: true, bilibiliSearch: false, ytmEnabled: true, ytmSearch: false, musicbrainzEnabled: true }))
        : Promise.resolve({ bilibiliEnabled: true, bilibiliSearch: false, ytmEnabled: true, ytmSearch: false, musicbrainzEnabled: true }),
      isAdmin
        ? api.youtubeCookiesSettings().catch(() => ({ configured: false, status: 'unconfigured', lineCount: 0, updatedAt: '', lastError: '', lastCheckedAt: '' }))
        : Promise.resolve({ configured: false, status: 'unconfigured', lineCount: 0, updatedAt: '', lastError: '', lastCheckedAt: '' }),
      isAdmin ? api.getUpgradeSafetySettings().catch(() => null) : Promise.resolve(null),
    ]);
    sources = Array.isArray(sourcesRes) ? sourcesRes : (sourcesRes?.sources || []);
    subInfo = subInfoRes || {};
    users = Array.isArray(usersRes) ? usersRes : (usersRes?.users || []);
    lxRes = lxFallback || { enabled: false, scripts: [] };
    health = healthRes;
    netSettings = netRes || { proxyUrl: '', configured: false };
    extSourcesRes = extRes || extSourcesRes;
    ytCookiesRes = ytRes || ytCookiesRes;
    upgradeSafetyRes = ugSafetyRes || null;
  }
  const upgradeSafetyNeedsHydrate = isAdmin && !upgradeSafetyRes;
  const upgradeSafety = normalizeUpgradeSafety(upgradeSafetyRes);
  const ytCookiesInit = ytCookiesRes || { configured: false, status: 'unconfigured', lineCount: 0, updatedAt: '', lastError: '', lastCheckedAt: '' };
  const formatYtCookiesView = (cfg = {}) => {
    const configured = Boolean(cfg?.configured);
    const st = String(cfg?.status || (configured ? 'ready' : 'unconfigured')).toLowerCase();
    let label = '未配置';
    let badgeClass = 'badge-muted';
    if (st === 'ok') {
      label = '验证通过';
      badgeClass = 'badge-ok';
    } else if (st === 'invalid') {
      label = '可能已失效';
      badgeClass = 'badge-danger';
    } else if (st === 'ready' || configured) {
      label = '已保存';
      badgeClass = 'badge-accent';
    }
    const fmtTs = (iso) => {
      if (!iso) return '';
      const d = new Date(iso);
      if (Number.isNaN(d.getTime())) return String(iso);
      return d.toLocaleString('zh-CN', { hour12: false });
    };
    const metaParts = [];
    if (Number(cfg?.lineCount) > 0) metaParts.push(`共 ${Number(cfg.lineCount)} 条记录`);
    if (cfg?.updatedAt) metaParts.push(`更新于 ${fmtTs(cfg.updatedAt)}`);
    if (cfg?.lastCheckedAt) metaParts.push(`上次检测 ${fmtTs(cfg.lastCheckedAt)}`);
    return {
      configured,
      status: st,
      label,
      badgeClass,
      metaText: metaParts.join(' · '),
      errorText: String(cfg?.lastError || '').trim(),
    };
  };
  const ytCookiesView = formatYtCookiesView(ytCookiesInit);
  const lxStatus = lxRes || { enabled: false, scripts: [] };
  const extSources = {
    bilibiliEnabled: extSourcesRes?.bilibiliEnabled !== false,
    bilibiliSearch: Boolean(extSourcesRes?.bilibiliSearch),
    ytmEnabled: extSourcesRes?.ytmEnabled !== false,
    ytmSearch: Boolean(extSourcesRes?.ytmSearch),
    musicbrainzEnabled: extSourcesRes?.musicbrainzEnabled !== false,
  };
  if (state.navSeq !== seq) return;
  let dlTargets = [];
  let selectedTarget = null;
  const dlDest = getDownloadDestination();
  const cachedTracks = offline.listCached();
  const autoMediaStats = offline.getAutoMediaStats();
  const autoMediaPct = Math.min(100, Math.round((autoMediaStats.bytes / Math.max(1, autoMediaStats.quotaBytes)) * 100));
  const autoMediaMeterClass = autoMediaPct >= 90 ? 'danger' : autoMediaPct >= 75 ? 'warn' : '';
  const coverStats = offline.getCoverCacheStats();
  const coverPct = Math.min(100, Math.round((coverStats.bytes / Math.max(1, coverStats.quotaBytes)) * 100));
  const coverMeterClass = coverPct >= 90 ? 'danger' : coverPct >= 75 ? 'warn' : '';
  const curThemeMode = getThemeMode();
  const curAccent = normalizeAccent(document.documentElement.getAttribute('data-accent') || 'crimson');
  const curAccentPreset = ACCENT_PRESETS[curAccent] || ACCENT_PRESETS.crimson;
  const quotaBytes = Math.max(1, offline.getQuotaMB() * 1024 * 1024);
  const usedBytes = offline.totalBytes();
  const cachePct = Math.min(100, Math.round((usedBytes / quotaBytes) * 100));
  const cacheMeterClass = cachePct >= 90 ? 'danger' : cachePct >= 75 ? 'warn' : '';
  const curUser = state.auth?.user || { username: subInfo.username || 'admin', role: isAdmin ? 'admin' : 'listener', hasAvatar: false, avatarUrl: '' };
  const curUserRoleLabel = curUser.role === 'admin' ? '管理员' : '听众';
  const settingsTabs = [
    ...(isAdmin ? [{ id: 'sources', label: '媒体目录' }] : []),
    { id: 'playback', label: '外观与播放' },
    { id: 'storage', label: '下载与缓存' },
    { id: 'account', label: '账户与连接' },
    { id: 'all', label: '全部' },
  ];
  const defaultTab = isAdmin ? 'sources' : 'playback';
  const curTab = settingsTabs.some((t) => t.id === state.settingsTab) ? state.settingsTab : defaultTab;

  setViewHtml(`
    <div class="settings-tabs" id="settingsTabs" role="tablist" aria-label="设置分类">
      ${settingsTabs.map((t) => `<button type="button" role="tab" aria-selected="${curTab === t.id}" class="settings-tab-pill ${curTab === t.id ? 'active' : ''}" data-settings-tab="${t.id}">${t.label}</button>`).join('')}
    </div>
    <div class="settings-grid" id="settingsGrid">
      ${isAdmin ? `
      <div class="panel-card settings-stats-card" data-settings-cat="sources">
        <div class="media-dir-head">
          <div style="min-width:0">
            <h3 style="margin:0 0 4px">媒体库概览与维护</h3>
            <p class="panel-desc" style="margin:0">收藏、歌单与播放历史已与目录解耦，增删或更换媒体目录均不会丢失个人资料。</p>
          </div>
          <div class="media-dir-head-actions">
            <button class="btn btn-secondary btn-sm" id="forceFullScanBtn" type="button" title="忽略增量缓存，重新解析全部音频标签">全量重扫</button>
            <a class="btn btn-secondary btn-sm" id="downloadBackupBtn" href="${api.backupUrl()}" download>${icon('backup', 14)} 备份曲库</a>
          </div>
        </div>
        <div class="stats-grid">
          <div class="stat-card"><div class="stat-value">${health?.trackCount ?? 0}</div><div class="stat-label">曲目总数</div></div>
          <div class="stat-card"><div class="stat-value">${health?.albumCount ?? 0}</div><div class="stat-label">专辑数量</div></div>
          <div class="stat-card"><div class="stat-value">${health?.artistCount ?? 0}</div><div class="stat-label">艺人数量</div></div>
          <div class="stat-card"><div class="stat-value">${health?.sourceCount ?? sources.length}</div><div class="stat-label">媒体目录</div></div>
        </div>
        <div id="maintSummaryHost" style="margin-top:14px">
          <div class="skeleton-rows" style="gap:8px">
            <div class="skeleton-row skeleton-shimmer" style="height:56px;border-radius:10px"></div>
            <div class="skeleton-row skeleton-shimmer" style="height:36px;border-radius:8px"></div>
            <div class="skeleton-row skeleton-shimmer" style="height:36px;border-radius:8px"></div>
          </div>
        </div>
      </div>
      <div class="panel-card ug-safety-card" id="upgradeSafetyCard" data-settings-cat="sources">
        <div class="media-dir-head">
          <div style="min-width:0">
            <h3 style="margin:0 0 4px">无损升级安全保护与回收站</h3>
            <p class="panel-desc" style="margin:0">一键升级无损前自动核验音频质量与版本同源性，并保留原文件备份支持随时撤回。</p>
          </div>
        </div>
        <div class="ug-toggle-list">
          <div class="ug-toggle-row">
            <div class="ug-toggle-copy">
              <div class="ug-toggle-title">声纹同源校验</div>
              <div class="ug-toggle-sub">比对音频指纹，拦截翻唱 / Live / 不同版本</div>
            </div>
            <label class="src-toggle" title="声纹同源校验">
              <input type="checkbox" id="ugFingerprintToggle" ${upgradeSafety.fingerprintGate ? 'checked' : ''} />
              <span class="src-toggle-track"></span>
            </label>
          </div>
          <div class="ug-toggle-row">
            <div class="ug-toggle-copy">
              <div class="ug-toggle-title">真无损频谱验真</div>
              <div class="ug-toggle-sub">检测高频截断，拦截 128k 转假无损</div>
            </div>
            <label class="src-toggle" title="真无损频谱验真">
              <input type="checkbox" id="ugSpectralToggle" ${upgradeSafety.spectralGate ? 'checked' : ''} />
              <span class="src-toggle-track"></span>
            </label>
          </div>
          <div class="ug-toggle-row">
            <div class="ug-toggle-copy">
              <div class="ug-toggle-title">削波与相位硬伤检测</div>
              <div class="ug-toggle-sub">拦截严重破音或声道反相文件</div>
            </div>
            <label class="src-toggle" title="削波与相位硬伤检测">
              <input type="checkbox" id="ugDefectToggle" ${upgradeSafety.defectGate ? 'checked' : ''} />
              <span class="src-toggle-track"></span>
            </label>
          </div>
          <div class="ug-toggle-row ug-backup-row">
            <div class="ug-toggle-copy">
              <div class="ug-toggle-title">旧音源回收站备份</div>
              <div class="ug-toggle-sub">升级替换前自动保留原音频，可在歌曲菜单或下方列表一键撤回</div>
            </div>
            <label class="src-toggle" title="旧音源回收站备份">
              <input type="checkbox" id="ugBackupEnabledToggle" ${upgradeSafety.backupEnabled ? 'checked' : ''} />
              <span class="src-toggle-track"></span>
            </label>
          </div>
        </div>
        <div class="ug-backup-params ${upgradeSafety.backupEnabled ? '' : 'is-dimmed'}" id="ugBackupParamsRow">
          <div class="field">
            <label for="ugRetentionSelect">备份保留天数</label>
            <select id="ugRetentionSelect" ${upgradeSafety.backupEnabled ? '' : 'disabled'}>
              ${buildUpgradeRetentionOptionsHtml(upgradeSafety.backupRetentionDays)}
            </select>
          </div>
          <div class="field">
            <label for="ugMaxMBSelect">回收站空间上限</label>
            <select id="ugMaxMBSelect" ${upgradeSafety.backupEnabled ? '' : 'disabled'}>
              ${buildUpgradeMaxMBOptionsHtml(upgradeSafety.backupMaxMB)}
            </select>
          </div>
        </div>
        <div class="ug-recycle-section">
          <div class="ug-recycle-head">
            <button type="button" class="ug-recycle-toggle" id="ugBackupsToggleBtn" aria-expanded="${!state.ugBackupsCollapsed}">
              <span class="ug-recycle-caret" aria-hidden="true">${state.ugBackupsCollapsed ? '▸' : '▾'}</span>
              <span>最近升级记录与回收站</span>
              <span class="badge badge-muted" id="ugBackupsCountBadge">0</span>
            </button>
            <div class="ug-recycle-meta-actions">
              <span class="source-meta ug-recycle-usage" id="ugBackupsUsage">加载中…</span>
              <button type="button" class="btn btn-danger btn-sm" id="ugClearBackupsBtn" disabled>清空回收站</button>
            </div>
          </div>
          <div id="ugBackupsList" class="ug-backups-list ${state.ugBackupsCollapsed ? 'hidden' : ''}">
            <div class="source-meta" style="padding:10px 0">正在读取升级备份记录…</div>
          </div>
        </div>
      </div>
      <div class="panel-card" data-settings-cat="sources">
        <div class="media-dir-head">
          <div style="min-width:0">
            <h3 style="margin:0 0 4px">媒体目录</h3>
            <p class="panel-desc" style="margin:0">统一管理本地文件夹、WebDAV 与远程曲库；可写本地目录与 WebDAV 均支持作为下载保存目标。</p>
          </div>
          <div class="media-dir-head-actions">
            <button class="btn btn-primary btn-sm" id="openAddLocalModalBtn" type="button">+ 本地文件夹</button>
            <button class="btn btn-secondary btn-sm" id="openAddWebdavModalBtn" type="button">+ WebDAV</button>
            <button class="btn btn-secondary btn-sm" id="openAddSubsonicModalBtn" type="button">+ 远程曲库</button>
            <button class="btn btn-ghost btn-sm" id="settingsScanBtn" type="button">扫描全部</button>
          </div>
        </div>
        <div id="sourcesList">
          ${sources.length ? sources.map((src) => {
            const isWebdav = src.type === 'webdav';
            const isSubsonic = src.type === 'subsonic';
            const isEnabled = src.enabled !== false;
            const roTip = '环境变量挂载的默认目录不可在界面修改或删除';
            const albumModeLabel = src.albumMode === 'folder' ? '按文件夹' : '按标签';
            const fnLabel = src.filenamePattern === 'artist-title' ? '歌手-歌名' : '歌名-歌手';
            const typeText = isSubsonic ? '远程曲库' : (isWebdav ? 'WebDAV' : '本地');
            const writeLabel = isWebdav
              ? (isEnabled ? '支持写入' : '已停用')
              : (src.readOnly ? '只读保护' : '可写入');
            const specsHtml = isSubsonic
              ? `<div class="source-specs" title="OpenSubsonic 兼容远程只读曲库">模式：远程只读索引与串流</div>`
              : `<div class="source-specs" data-src-specs="${escapeHtml(src.id)}" title="专辑归类方式：${albumModeLabel}；文件名规则：${fnLabel}；写入能力：${writeLabel}">专辑：${albumModeLabel} · 命名：${fnLabel} · ${writeLabel}</div>`;
            return `
            <div class="source-item ${!isEnabled ? 'is-disabled' : ''}" data-source-row-id="${escapeHtml(src.id)}">
              <div class="source-main">
                <div class="source-name">
                  <span>${escapeHtml(src.name)}</span>
                  <span class="source-type-tag">${typeText}</span>
                  ${!isEnabled ? '<span class="badge badge-warn">已停用</span>' : ''}
                  ${src.readOnly ? '<span class="badge badge-warn" data-src-ro-badge title="环境变量挂载的默认目录">只读</span>' : '<span class="badge badge-warn hidden" data-src-ro-badge title="服务端对该目录无写入权限">只读</span>'}
                </div>
                <div class="source-meta">
                  ${escapeHtml(isWebdav || isSubsonic ? src.url : src.path)} · ${src.trackCount || 0} 首曲目${src.hasPassword ? ' · 已保存密码' : ''}
                </div>
                ${specsHtml}
              </div>
              <div class="source-actions">
                <label class="src-toggle ${src.readOnly ? 'is-locked' : ''}" title="${src.readOnly ? roTip : (isEnabled ? '停用此目录（扫描时跳过）' : '启用此目录')}">
                  <input type="checkbox" data-toggle-src-id="${escapeHtml(src.id)}" ${isEnabled ? 'checked' : ''} ${src.readOnly ? 'disabled' : ''} />
                  <span class="src-toggle-track"></span>
                </label>
                <button class="btn btn-secondary btn-sm" type="button" data-scan-src-id="${escapeHtml(src.id)}" ${!isEnabled ? 'disabled' : ''}>扫描</button>
                <button class="btn btn-secondary btn-sm" type="button" data-edit-src-id="${escapeHtml(src.id)}" ${src.readOnly ? `disabled title="${roTip}"` : ''}>编辑</button>
                <button class="btn btn-secondary btn-sm" type="button" data-test-id="${escapeHtml(src.id)}">测试</button>
                <button class="btn btn-danger btn-sm" type="button" data-del-id="${escapeHtml(src.id)}" ${src.readOnly ? `disabled title="${roTip}"` : ''}>删除</button>
              </div>
            </div>`;
          }).join('') : '<div class="empty-state" style="padding:24px 12px"><p style="margin:0">尚未添加任何媒体目录，点击右上角「+ 本地文件夹」「+ WebDAV」或「+ 远程曲库」开始。</p></div>'}
        </div>
      </div>
      <div class="settings-cat-wrap" data-settings-cat="sources" style="min-width:0;max-width:100%">${buildLxSettingsHtml(lxStatus, `
        <div id="extSourcesBlock" style="margin-top:14px;padding-top:14px;border-top:1px solid var(--border)">
          <div style="font-size:13px;font-weight:600;margin-bottom:8px">内置扩展源与元数据增强</div>
          <div style="display:flex;flex-direction:column;gap:8px;font-size:13px">
            <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap">
              <label style="display:inline-flex;align-items:center;gap:8px;cursor:pointer">
                <input type="checkbox" id="extBiliEnabledCheck" ${extSources.bilibiliEnabled ? 'checked' : ''} />
                <span>Bilibili 音频兜底</span>
              </label>
              <label style="display:inline-flex;align-items:center;gap:6px;font-size:12px;color:var(--text-secondary);cursor:pointer${extSources.bilibiliEnabled ? '' : ';opacity:0.55'}">
                <input type="checkbox" id="extBiliSearchCheck" ${extSources.bilibiliSearch ? 'checked' : ''} ${extSources.bilibiliEnabled ? '' : 'disabled'} />
                <span>参与在线搜索</span>
              </label>
            </div>
            <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap">
              <label style="display:inline-flex;align-items:center;gap:8px;cursor:pointer">
                <input type="checkbox" id="extYtmEnabledCheck" ${extSources.ytmEnabled ? 'checked' : ''} />
                <span>YouTube Music 兜底（自动复用境外代理）</span>
              </label>
              <label style="display:inline-flex;align-items:center;gap:6px;font-size:12px;color:var(--text-secondary);cursor:pointer${extSources.ytmEnabled ? '' : ';opacity:0.55'}">
                <input type="checkbox" id="extYtmSearchCheck" ${extSources.ytmSearch ? 'checked' : ''} ${extSources.ytmEnabled ? '' : 'disabled'} />
                <span>参与在线搜索</span>
              </label>
            </div>
            <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap">
              <label style="display:inline-flex;align-items:center;gap:8px;cursor:pointer">
                <input type="checkbox" id="extMbEnabledCheck" ${extSources.musicbrainzEnabled ? 'checked' : ''} />
                <span>MusicBrainz / Cover Art Archive 封面增强（500px 轻量图）</span>
              </label>
            </div>
          </div>
          <div class="field" style="margin-top:12px;padding-top:12px;border-top:1px solid var(--border)">
            <label>AcoustID Client Key（听歌识曲与指纹匹配）</label>
            <div style="display:flex;gap:8px">
              <input id="settingAcoustid" type="password" autocomplete="off" placeholder="听歌识曲用，留空则只比对曲库里已有指纹" style="flex:1" />
              <button type="button" class="btn btn-primary btn-sm" id="settingAcoustidSave">保存</button>
            </div>
            <div class="source-meta" id="settingAcoustidHint">未配置 Key 时，听歌识曲仅比对本地已有指纹，不会伪造识别结果。</div>
          </div>
        </div>
      `)}</div>
      ` : ''}
      <div class="panel-card" data-settings-cat="playback">
        <h3>外观与主题</h3>
        <p class="panel-desc">统一磨砂玻璃视觉语言，支持深浅模式、四套精致主题色，以及随专辑封面实时取色的动态模式。</p>
        <div class="appearance-controls">
          <div class="appearance-block">
            <label class="appearance-label">外观模式</label>
            <div class="appearance-seg" role="radiogroup" aria-label="外观模式">
              <button type="button" role="radio" aria-checked="${curThemeMode === 'system'}" class="appearance-seg-btn ${curThemeMode === 'system' ? 'active' : ''}" data-theme-mode="system">跟随系统</button>
              <button type="button" role="radio" aria-checked="${curThemeMode === 'dark'}" class="appearance-seg-btn ${curThemeMode === 'dark' ? 'active' : ''}" data-theme-mode="dark">深色</button>
              <button type="button" role="radio" aria-checked="${curThemeMode === 'light'}" class="appearance-seg-btn ${curThemeMode === 'light' ? 'active' : ''}" data-theme-mode="light">浅色</button>
            </div>
          </div>
        </div>
        <div class="form-grid" style="margin-top:14px">
          <div class="field">
            <label for="settingAccentSelect">主题色<span id="settingAccentDot" class="accent-swatch-sm ${curAccentPreset.swatchClass}" aria-hidden="true"></span></label>
            <select id="settingAccentSelect">
              ${ACCENT_ORDER.map((id) => {
                const preset = ACCENT_PRESETS[id];
                return `<option value="${id}" ${curAccent === id ? 'selected' : ''}>${preset.label}</option>`;
              }).join('')}
            </select>
          </div>
          <div class="field">
            <label>歌词字号</label>
            <select id="settingLyricsFont">
              <option value="sm" ${state.lyricsFontScale === 'sm' ? 'selected' : ''}>紧凑 (小)</option>
              <option value="md" ${state.lyricsFontScale === 'md' ? 'selected' : ''}>标准 (中)</option>
              <option value="lg" ${state.lyricsFontScale === 'lg' ? 'selected' : ''}>大字 (大)</option>
            </select>
          </div>
          <div class="field">
            <label>双语歌词翻译</label>
            <select id="settingLyricsTrans">
              <option value="true" ${state.lyricsShowTranslation ? 'selected' : ''}>显示翻译（存在时）</option>
              <option value="false" ${!state.lyricsShowTranslation ? 'selected' : ''}>仅显示原文</option>
            </select>
          </div>
          <div class="field">
            <label>全屏歌词专注模式</label>
            <select id="settingLyricsFocus">
              <option value="false" ${!state.lyricsFocusMode ? 'selected' : ''}>标准双栏（封面 + 歌词）</option>
              <option value="true" ${state.lyricsFocusMode ? 'selected' : ''}>沉浸居中专注</option>
            </select>
          </div>
        </div>
      </div>

      <div class="panel-card" data-settings-cat="playback">
        <h3>全局音质与播放设置</h3>
        <p class="panel-desc">本地媒体目录、WebDAV 与在线音源共用同一套音质偏好；切换播放音质会立即在当前播放进度生效（无需切歌）。</p>
        <div class="quality-setting-group">
          <div class="quality-group-title">全局播放音质（所有音源统一）</div>
          <div class="quality-opt-grid" id="streamQualityGrid">
            ${UNIFIED_QUALITY_OPTIONS.map((opt) => `
              <button type="button" class="quality-opt-card ${player.quality === opt.id ? 'active' : ''}" data-stream-q="${opt.id}">
                <div class="quality-opt-top"><strong>${escapeHtml(opt.name)}</strong><span>${escapeHtml(opt.hint)}</span></div>
                <div class="quality-opt-spec">${escapeHtml(opt.spec)}</div>
              </button>`).join('')}
          </div>
        </div>
        <div class="quality-setting-group">
          <div class="quality-group-title">在线下载偏好音质 <span class="quality-group-note">本地 / WebDAV 曲目下载默认直接导出原文件</span></div>
          <div class="quality-opt-grid" id="downloadQualityGrid">
            ${UNIFIED_QUALITY_OPTIONS.map((opt) => `
              <button type="button" class="quality-opt-card ${player.downloadQuality === opt.id ? 'active' : ''}" data-download-q="${opt.id}">
                <div class="quality-opt-top"><strong>${escapeHtml(opt.name)}</strong><span>${escapeHtml(opt.hint)}</span></div>
                <div class="quality-opt-spec">${escapeHtml(opt.spec)}</div>
              </button>`).join('')}
          </div>
        </div>
        <div class="form-grid" style="margin-top:14px">
          <div class="field">
            <label>期望下载音质不可用时</label>
            <select id="settingDowngradePolicy">
              <option value="ask" ${getDownloadDowngradePolicy() === 'ask' ? 'selected' : ''}>弹窗询问是否降级下载（推荐）</option>
              <option value="auto" ${getDownloadDowngradePolicy() === 'auto' ? 'selected' : ''}>自动按最高可用音质下载</option>
            </select>
          </div>
          <div class="field">
            <label>ReplayGain 响度均衡 <span id="settingReplayGainCoverage" class="source-meta" style="font-weight:400;margin-left:6px"></span></label>
            <select id="settingReplayGain">
              <option value="off" ${player.replayGainMode === 'off' ? 'selected' : ''}>关闭</option>
              <option value="track" ${player.replayGainMode === 'track' ? 'selected' : ''}>按单曲 (Track Gain)</option>
              <option value="album" ${player.replayGainMode === 'album' ? 'selected' : ''}>按专辑 (Album Gain)</option>
            </select>
            <div class="source-meta" style="margin-top:6px;line-height:1.45">自动拉齐不同歌曲的音量大小，不修改原文件；当前桌面浏览器生效</div>
            ${isAdmin ? `<div style="margin-top:8px"><button type="button" class="btn btn-secondary btn-sm" id="batchReplayGainBtn">批量测量未测曲目</button></div>` : ''}
          </div>
          <div class="field">
            <label>无缝切歌 (Gapless)</label>
            <select id="settingGapless">
              <option value="true" ${player.gapless ? 'selected' : ''}>开启</option>
              <option value="false" ${!player.gapless ? 'selected' : ''}>关闭</option>
            </select>
          </div>
          <div class="field">
            <label>淡入淡出 Crossfade（<span id="crossfadeVal">${player.crossfadeSec}</span> 秒）</label>
            <input id="settingCrossfade" type="range" min="0" max="8" step="1" value="${player.crossfadeSec}" />
          </div>
        </div>
      </div>

      <div class="panel-card" data-settings-cat="account">
        <h3>当前账户与头像</h3>
        <p class="panel-desc">上传个人头像（支持 JPG / PNG / WebP，最大 4 MB），将在顶部栏、菜单与设置页同步显示。</p>
        <div class="menu-user-row" id="settingsUserProfileRow">
          <div class="menu-user-avatar" id="settingsAvatarSlot">${buildUserAvatarInnerHTML(curUser)}</div>
          <div>
            <strong>${escapeHtml(curUser.username || 'admin')}</strong>
            <span class="source-meta">${curUserRoleLabel}</span>
          </div>
          <button type="button" class="btn btn-secondary btn-sm" id="settingsChangeAvatarBtn">更换头像</button>
        </div>
      </div>

      <div class="panel-card" data-settings-cat="account">
        <h3>多端连接与投送 (Connect)</h3>
        <p class="panel-desc">实时发现同一账号下的其他设备，随时无缝切换播放（也可在底部播放栏右侧一键弹出）。</p>
        <div id="connectDevicesList"></div>
      </div>

      <div class="panel-card" data-settings-cat="storage">
        <h3>自动缓存（听歌与封面）</h3>
        <p class="panel-desc">听过的歌曲、歌词与浏览过的封面会自动缓存在本机，二次播放与滑动列表秒开；达到上限后按最近最少使用（LRU）自动轮询清理，不影响已离线下载的歌曲。</p>
        <div class="source-item" style="margin-bottom:12px">
          <div style="min-width:0;flex:1">
            <div class="source-name" style="font-size:13px">自动缓存听过的歌曲与歌词</div>
            <div class="source-meta" id="autoMediaSummaryLine">已缓存 ${autoMediaStats.count} 首 · ${formatMB(autoMediaStats.bytes)} / ${autoMediaStats.quotaMB} MB（${autoMediaPct}%）</div>
          </div>
          <label class="src-toggle" title="自动缓存听过的歌曲与歌词">
            <input type="checkbox" id="autoMediaEnabledToggle" ${autoMediaStats.enabled ? 'checked' : ''} />
            <span class="src-toggle-track"></span>
          </label>
        </div>
        <div class="quota-meter-wrap" style="margin-bottom:12px" aria-label="听歌自动缓存占用">
          <div class="quota-meter-bar ${autoMediaMeterClass}" style="width:${autoMediaPct}%"></div>
        </div>
        <div class="source-item" style="margin-bottom:8px">
          <div style="min-width:0;flex:1">
            <div class="source-name" style="font-size:13px">封面海报自动缓存</div>
            <div class="source-meta" id="coverCacheSummaryLine">已缓存 ${coverStats.count} 张 · ${formatMB(coverStats.bytes)} / ${coverStats.quotaMB} MB（${coverPct}%）</div>
          </div>
        </div>
        <div class="quota-meter-wrap" style="margin-bottom:12px" aria-label="封面缓存占用">
          <div class="quota-meter-bar ${coverMeterClass}" id="coverCacheMeterBar" style="width:${coverPct}%"></div>
        </div>
        <div class="form-grid" style="margin-bottom:12px">
          <div class="field">
            <label>听歌缓存上限 (MB)</label>
            <input id="autoMediaQuotaInput" type="number" min="64" max="10240" value="${autoMediaStats.quotaMB}" />
          </div>
          <div class="field">
            <label>封面缓存上限 (MB)</label>
            <input id="coverQuotaInput" type="number" min="32" max="2048" value="${coverStats.quotaMB}" />
          </div>
        </div>
        <div style="display:flex;gap:10px;flex-wrap:wrap">
          <button class="btn btn-secondary btn-sm" id="saveAutoCacheQuotaBtn" type="button">保存缓存上限</button>
          <button class="btn btn-ghost btn-sm" id="clearAutoMediaBtn" type="button">清空听歌缓存</button>
          <button class="btn btn-ghost btn-sm" id="clearCoverCacheBtn" type="button">清空封面缓存</button>
        </div>
      </div>

      <div class="panel-card" data-settings-cat="storage">
        <h3>离线下载管理</h3>
        <p class="panel-desc">主动离线下载的歌曲会永久保留在本机（不会被自动缓存轮询清理）。当前已下载 ${cachedTracks.length} 首，占用 ${formatMB(usedBytes)} / 配额 ${offline.getQuotaMB()} MB（${cachePct}%）。</p>
        <div id="storageEstimateLine" class="source-meta" style="margin-bottom:8px">正在检测浏览器可用存储空间…</div>
        <div class="quota-meter-wrap" aria-label="离线下载占用进度">
          <div class="quota-meter-bar ${cacheMeterClass}" style="width:${cachePct}%"></div>
        </div>
        <div class="form-grid" style="margin-bottom:12px">
          <div class="field">
            <label>离线下载音质</label>
            <select id="offlineCacheQualitySelect">
              <option value="320k" ${offline.getCacheQuality() === '320k' || offline.getCacheQuality() === 'mp3-320' ? 'selected' : ''}>极高音质 (320k MP3 · 推荐)</option>
              <option value="128k" ${offline.getCacheQuality() === '128k' || offline.getCacheQuality() === 'opus-128' ? 'selected' : ''}>省流音质 (128k Opus)</option>
              <option value="original" ${offline.getCacheQuality() === 'original' || offline.getCacheQuality() === 'hires' ? 'selected' : ''}>无损原文件 (Original)</option>
            </select>
          </div>
          <div class="field">
            <label>离线下载配额上限 (MB)</label>
            <input id="offlineQuotaInput" type="number" min="50" max="20480" value="${offline.getQuotaMB()}" />
          </div>
        </div>
        <div style="display:flex;gap:10px;flex-wrap:wrap;margin-bottom:12px">
          <button class="btn btn-secondary btn-sm" id="saveQuotaBtn" type="button">保存配额</button>
          <button class="btn btn-danger btn-sm" id="clearOfflineBtn" type="button">清空全部离线下载</button>
        </div>
        ${cachedTracks.length ? `
          <div class="offline-cached-list">
            ${cachedTracks.map((item) => `
              <div class="offline-cached-row">
                <div style="min-width:0">
                  <div class="source-name" style="font-size:13px">${escapeHtml(item.title || '未知曲目')}</div>
                  <div class="source-meta">${escapeHtml(item.artist || '')} · ${escapeHtml(formatUnifiedQuality(item.quality || 'original'))} · ${formatMB(item.size || 0)}</div>
                </div>
                <button class="btn btn-ghost btn-sm" data-remove-offline="${escapeHtml(item.id)}" type="button">移除</button>
              </div>`).join('')}
          </div>` : ''}
      </div>

      <div class="panel-card" data-settings-cat="storage">
        <h3>下载位置</h3>
        <p class="panel-desc">在线下载的歌曲可直接写入任意可写的本地媒体目录并自动入库，也可改为浏览器下载。</p>
        <div class="dl-dest-mode-row">
          <button type="button" class="quality-opt-card ${dlDest.mode === 'library' ? 'active' : ''}" data-dl-mode="library">
            <div class="quality-opt-top"><strong>保存到本地媒体库</strong><span>推荐 · 自动入库</span></div>
            <div class="quality-opt-spec">下载后直接写入所选本地文件夹并自动索引</div>
          </button>
          <button type="button" class="quality-opt-card ${dlDest.mode === 'browser' ? 'active' : ''}" data-dl-mode="browser">
            <div class="quality-opt-top"><strong>浏览器下载</strong><span>存至本机下载目录</span></div>
            <div class="quality-opt-spec">通过浏览器下载音频文件到当前设备，不写入服务端曲库</div>
          </button>
        </div>
        <div id="dlLibraryOptions" style="display:${dlDest.mode === 'library' ? 'block' : 'none'}">
          <div class="source-meta" style="padding:10px 0">正在加载可写媒体目录…</div>
        </div>
      </div>

      ${isAdmin ? `
      <div class="panel-card" data-settings-cat="account">
        <div class="media-dir-head">
          <div style="min-width:0">
            <h3>多用户与权限管理 (RBAC)</h3>
            <p class="panel-desc">支持管理员与听众角色隔离，听众不可修改媒体目录或用户配置。</p>
          </div>
          <div class="media-dir-head-actions">
            <button class="btn btn-primary btn-sm" id="openAddUserModalBtn" type="button">+ 新增用户</button>
          </div>
        </div>
        <div>
          ${users
            .map(
              (u) => `
            <div class="source-item">
              <div class="source-main" style="min-width:0">
                <div class="source-name">
                  <span class="menu-user-avatar" style="width:24px;height:24px">${buildUserAvatarInnerHTML(u, 14)}</span>
                  <span>${escapeHtml(u.username)}</span>
                  <span class="badge ${u.role === 'admin' ? 'badge-accent' : ''}">${u.role === 'admin' ? '管理员' : '听众'}</span>
                </div>
              </div>
              <div class="source-actions">
                ${u.username !== subInfo.username ? `<button class="btn btn-danger btn-sm" data-del-user="${escapeHtml(u.username)}">删除</button>` : '<span class="source-meta">默认管理员</span>'}
              </div>
            </div>`
            )
            .join('')}
        </div>
      </div>` : ''}

      ${isAdmin ? `
      <div class="panel-card" data-settings-cat="account">
        <div class="media-dir-head">
          <div style="min-width:0">
            <h3>境外接口代理</h3>
            <p class="panel-desc">仅对 Spotify / Apple Music 歌单导入、iTunes 专辑补全与 LrcLib 歌词生效，不影响局域网 WebDAV、网易云/QQ 歌单与 LX 音源。</p>
          </div>
          <div class="media-dir-head-actions">
            <span class="badge ${netSettings?.configured ? 'badge-ok' : 'badge-muted'}" id="proxyStatusBadge">${netSettings?.configured ? '已启用代理' : '直连模式'}</span>
          </div>
        </div>
        <div class="field" style="margin-bottom:10px">
          <label>代理地址（支持 http://、https://、socks5://、socks5h://，留空即直连）</label>
          <input id="outboundProxyInput" value="${escapeHtml(netSettings?.proxyUrl || '')}" placeholder="例如：http://192.168.123.1:7890 或 socks5://192.168.123.1:7891" autocomplete="off" />
        </div>
        <div class="modal-actions" style="justify-content:flex-start;margin-top:0">
          <button class="btn btn-primary btn-sm" id="saveOutboundProxyBtn" type="button">保存代理</button>
          <button class="btn btn-secondary btn-sm" id="testOutboundProxyBtn" type="button">测试 Spotify 连通性</button>
          ${netSettings?.configured ? `<button class="btn btn-ghost btn-sm" id="clearOutboundProxyBtn" type="button">清空（恢复直连）</button>` : ''}
        </div>
        <div id="outboundProxyTestResult" class="source-meta" style="margin-top:8px"></div>
      </div>

      <div class="panel-card yt-cookies-card" data-settings-cat="account">
        <div class="media-dir-head">
          <div style="min-width:0">
            <h3 style="margin:0 0 4px">YouTube Cookies（可选兜底）</h3>
            <p class="panel-desc" style="margin:0">若代理出口为干净节点可免 Cookies 直接使用；仅当机房 IP 触发 YouTube 人机验证时才需配置。</p>
          </div>
          <div class="media-dir-head-actions">
            <span class="badge ${ytCookiesView.badgeClass}" id="ytCookiesStatusPill">${escapeHtml(ytCookiesView.label)}</span>
          </div>
        </div>
        <div id="ytCookiesMetaLine" class="source-meta yt-cookies-meta${ytCookiesView.metaText ? '' : ' hidden'}">${escapeHtml(ytCookiesView.metaText)}</div>
        <div id="ytCookiesErrorBox" class="yt-cookies-error${ytCookiesView.errorText ? '' : ' hidden'}" role="alert">${escapeHtml(ytCookiesView.errorText)}</div>
        <div class="yt-cookies-guide">
          <div class="yt-cookies-guide-title">推荐获取步骤（防止失效）</div>
          <p class="yt-cookies-guide-lead">强烈建议用浏览器<strong>无痕/隐私窗口</strong>登录专门的 YouTube 小号 → 用扩展（如 Get cookies.txt LOCALLY）导出 cookies.txt → <strong>导出后直接关闭无痕窗口（不要点退出登录）</strong>，避免日常浏览导致令牌轮换失效。</p>
          <ol class="yt-cookies-steps">
            <li>打开浏览器<strong>无痕/隐私窗口</strong>，登录专用 YouTube 小号并访问 <code>music.youtube.com</code>。</li>
            <li>使用扩展（如 <strong>Get cookies.txt LOCALLY</strong>）导出 Netscape 格式的 <code>cookies.txt</code>。</li>
            <li>导出后<strong>直接关闭无痕窗口（切勿点退出登录）</strong>，再在下方上传或粘贴保存。</li>
          </ol>
        </div>
        <div class="field" style="margin-bottom:10px">
          <label for="ytCookiesTextarea">粘贴 Netscape cookies.txt 内容（已保存的密钥不会回显）</label>
          <textarea id="ytCookiesTextarea" class="yt-cookies-textarea" rows="4" spellcheck="false" autocomplete="off" placeholder="# Netscape HTTP Cookie File&#10;.youtube.com&#9;TRUE&#9;/&#9;TRUE&#9;..."></textarea>
        </div>
        <input type="file" id="ytCookiesFileInput" accept=".txt,text/plain" hidden />
        <div class="modal-actions yt-cookies-actions">
          <button class="btn btn-primary btn-sm" id="ytCookiesSaveBtn" type="button">保存 Cookies</button>
          <button class="btn btn-secondary btn-sm" id="ytCookiesUploadBtn" type="button">上传 .txt 文件</button>
          <button class="btn btn-secondary btn-sm" id="ytCookiesTestBtn" type="button">测试可用性</button>
          <button class="btn btn-danger btn-sm${ytCookiesView.configured ? '' : ' hidden'}" id="ytCookiesClearBtn" type="button">清除 Cookies</button>
        </div>
        <div id="ytCookiesTestResult" class="yt-cookies-test-result hidden"></div>
      </div>` : ''}

      <div class="panel-card" data-settings-cat="account">
        <h3>OpenSubsonic 连接信息</h3>
        <p class="panel-desc">可直接接入 Auralis 跨平台客户端，或 Feishin、Symfonium、Substreamer、Amperfy。</p>
        <div class="code-kv">
          <span>Server URL</span><code style="overflow-wrap:anywhere;word-break:break-word">${escapeHtml(subInfo.serverUrl)}</code>
          <span>Username</span><code style="overflow-wrap:anywhere;word-break:break-word">${escapeHtml(state.auth?.user?.username || subInfo.username)}</code>
          ${isAdmin ? `<span>Password</span><code style="overflow-wrap:anywhere;word-break:break-word">${escapeHtml(subInfo.password)}（见 .env ADMIN_PASSWORD）</code>` : `<span>Password</span><code style="overflow-wrap:anywhere;word-break:break-word">使用当前账号密码登录</code>`}
          <span>API Version</span><code style="overflow-wrap:anywhere;word-break:break-word">${escapeHtml(subInfo.apiVersion)}</code>
        </div>
        <div style="margin-top:14px">
          <button class="btn btn-secondary btn-sm" id="copySubsonicUrlBtn">复制 Server URL</button>
        </div>
      </div>
    </div>
  `, { preserveScroll: Boolean(opts.preserveScroll) });

  const applySettingsTab = (tabId) => {
    state.settingsTab = tabId || 'all';
    els.viewContainer.querySelectorAll('[data-settings-tab]').forEach((btn) => {
      const active = btn.dataset.settingsTab === state.settingsTab;
      btn.classList.toggle('active', active);
      btn.setAttribute('aria-selected', String(active));
    });
    els.viewContainer.querySelectorAll('#settingsGrid > [data-settings-cat]').forEach((card) => {
      const match = state.settingsTab === 'all' || card.dataset.settingsCat === state.settingsTab;
      card.classList.toggle('hidden', !match);
    });
  };
  els.viewContainer.querySelectorAll('[data-settings-tab]').forEach((btn) => {
    btn.addEventListener('click', () => applySettingsTab(btn.dataset.settingsTab));
  });
  applySettingsTab(curTab);

  renderConnectPanel();
  if (isAdmin) {
    // ── Upgrade Safety & Recycle Bin card ─────────────────────────────────
    let curUgCfg = { ...upgradeSafety };
    const ugFpEl = $('ugFingerprintToggle');
    const ugSpEl = $('ugSpectralToggle');
    const ugDfEl = $('ugDefectToggle');
    const ugBkEl = $('ugBackupEnabledToggle');
    const ugRetEl = $('ugRetentionSelect');
    const ugMaxEl = $('ugMaxMBSelect');
    const ugParamsRow = $('ugBackupParamsRow');
    const ugToggleBtn = $('ugBackupsToggleBtn');
    const ugListEl = $('ugBackupsList');
    const ugUsageEl = $('ugBackupsUsage');
    const ugCountBadge = $('ugBackupsCountBadge');
    const ugClearBtn = $('ugClearBackupsBtn');

    const syncUpgradeSafetyControls = (cfg) => {
      curUgCfg = normalizeUpgradeSafety(cfg);
      if (ugFpEl) ugFpEl.checked = curUgCfg.fingerprintGate;
      if (ugSpEl) ugSpEl.checked = curUgCfg.spectralGate;
      if (ugDfEl) ugDfEl.checked = curUgCfg.defectGate;
      if (ugBkEl) ugBkEl.checked = curUgCfg.backupEnabled;
      if (ugRetEl) {
        ugRetEl.innerHTML = buildUpgradeRetentionOptionsHtml(curUgCfg.backupRetentionDays);
        ugRetEl.value = String(curUgCfg.backupRetentionDays);
        ugRetEl.disabled = !curUgCfg.backupEnabled;
      }
      if (ugMaxEl) {
        ugMaxEl.innerHTML = buildUpgradeMaxMBOptionsHtml(curUgCfg.backupMaxMB);
        ugMaxEl.value = String(curUgCfg.backupMaxMB);
        ugMaxEl.disabled = !curUgCfg.backupEnabled;
      }
      ugParamsRow?.classList.toggle('is-dimmed', !curUgCfg.backupEnabled);
    };

    const persistUpgradeSafety = async () => {
      const prev = { ...curUgCfg };
      const next = normalizeUpgradeSafety({
        fingerprintGate: Boolean(ugFpEl?.checked),
        spectralGate: Boolean(ugSpEl?.checked),
        defectGate: Boolean(ugDfEl?.checked),
        backupEnabled: Boolean(ugBkEl?.checked),
        backupRetentionDays: Number(ugRetEl?.value) || prev.backupRetentionDays,
        backupMaxMB: Number(ugMaxEl?.value) || prev.backupMaxMB,
      });
      syncUpgradeSafetyControls(next);
      try {
        const saved = await api.saveUpgradeSafetySettings(next);
        if (saved && typeof saved === 'object') syncUpgradeSafetyControls(saved);
        showToast('已保存升级安全保护设置', 'success');
      } catch (err) {
        syncUpgradeSafetyControls(prev);
        showToast(`保存升级保护设置失败: ${err.message}`, 'error');
      }
    };

    [ugFpEl, ugSpEl, ugDfEl, ugBkEl, ugRetEl, ugMaxEl].forEach((ctrl) => {
      ctrl?.addEventListener('change', persistUpgradeSafety);
    });

    if (upgradeSafetyNeedsHydrate) {
      api.getUpgradeSafetySettings().then((cfg) => {
        if (state.navSeq !== seq || !cfg) return;
        syncUpgradeSafetyControls(cfg);
      }).catch(() => {});
    }

    ugToggleBtn?.addEventListener('click', () => {
      state.ugBackupsCollapsed = !state.ugBackupsCollapsed;
      ugListEl?.classList.toggle('hidden', state.ugBackupsCollapsed);
      ugToggleBtn.setAttribute('aria-expanded', String(!state.ugBackupsCollapsed));
      const caret = ugToggleBtn.querySelector('.ug-recycle-caret');
      if (caret) caret.textContent = state.ugBackupsCollapsed ? '▸' : '▾';
    });

    const loadUpgradeBackupsSection = async () => {
      if (!ugListEl) return;
      try {
        const res = await api.getUpgradeBackups(50);
        if (state.navSeq !== seq || !ugListEl.isConnected) return;
        syncUpgradeBackupsMap(res);
        const backups = Array.isArray(res?.backups) ? res.backups : [];
        const totalBytes = Number(res?.totalBytes) || 0;
        const maxBytes = Number(res?.maxBytes) || (curUgCfg.backupMaxMB * 1024 * 1024);
        if (ugCountBadge) ugCountBadge.textContent = String(backups.length);
        if (ugUsageEl) {
          ugUsageEl.textContent = `已用 ${formatMB(totalBytes)} / ${formatByteCapacity(maxBytes)}`;
        }
        if (ugClearBtn) ugClearBtn.disabled = backups.length === 0;
        if (!backups.length) {
          ugListEl.innerHTML = '<div class="ug-backups-empty">暂无升级备份记录。开启「旧音源回收站备份」后，每次无损升级替换前的原文件都会保留在此。</div>';
          return;
        }
        ugListEl.innerHTML = backups.map((b) => {
          const oldFmt = formatUpgradeBackupFormat(b.oldSuffix, b.oldBitRate);
          const newFmt = formatUpgradeBackupFormat(b.newSuffix, b.newBitRate);
          const transLabel = [oldFmt, newFmt].filter(Boolean).join(' → ');
          const noteText = formatUpgradeBackupNote(b);
          const timeText = formatUpgradeBackupTimestamp(b.createdAt);
          const sizeText = Number(b.oldSize) > 0 ? formatMB(b.oldSize) : '';
          const metaLine = [noteText, sizeText, timeText].filter(Boolean).join(' · ');
          return `
            <div class="ug-backup-item ${b.restored ? 'is-restored' : ''}" data-ug-backup-id="${escapeHtml(b.id)}">
              <div class="ug-backup-main">
                <div class="ug-backup-title-row">
                  <span class="ug-backup-title">${escapeHtml(b.title || '未知歌曲')}</span>
                  ${b.artist ? `<span class="ug-backup-artist">${escapeHtml(b.artist)}</span>` : ''}
                </div>
                <div class="ug-backup-spec-row">
                  ${transLabel ? `<span class="ug-backup-trans">${escapeHtml(transLabel)}</span>` : ''}
                  ${metaLine ? `<span class="ug-backup-note">${escapeHtml(metaLine)}</span>` : ''}
                </div>
              </div>
              <div class="ug-backup-actions">
                ${b.restored
                  ? '<span class="badge badge-muted">已恢复</span>'
                  : `<button type="button" class="btn btn-secondary btn-sm" data-ug-restore="${escapeHtml(b.id)}">撤回恢复</button>`}
                <button type="button" class="icon-btn ug-backup-del-btn" data-ug-delete="${escapeHtml(b.id)}" title="删除此备份" aria-label="删除此备份">${icon('trash', 14)}</button>
              </div>
            </div>`;
        }).join('');

        ugListEl.querySelectorAll('[data-ug-restore]').forEach((btn) => {
          btn.addEventListener('click', () => {
            const b = backups.find((x) => x.id === btn.dataset.ugRestore);
            if (!b) return;
            confirmAndRestoreUpgradeBackup(b, {
              onRestored: () => loadUpgradeBackupsSection(),
            });
          });
        });

        ugListEl.querySelectorAll('[data-ug-delete]').forEach((btn) => {
          btn.addEventListener('click', async () => {
            const id = btn.dataset.ugDelete;
            if (!id) return;
            btn.disabled = true;
            try {
              await api.deleteUpgradeBackup(id);
              showToast('已删除该条升级备份', 'success');
              await loadUpgradeBackupsSection();
            } catch (err) {
              showToast(`删除备份失败: ${err.message}`, 'error');
              btn.disabled = false;
            }
          });
        });
      } catch (err) {
        if (state.navSeq !== seq || !ugListEl.isConnected) return;
        if (ugUsageEl) ugUsageEl.textContent = '读取失败';
        ugListEl.innerHTML = `<div class="source-meta" style="padding:10px 0">加载升级记录失败：${escapeHtml(err?.message || '请稍后重试')}</div>`;
      }
    };

    state._refreshSettingsBackups = loadUpgradeBackupsSection;
    ugClearBtn?.addEventListener('click', () => {
      openConfirmModal({
        title: '清空升级回收站',
        message: '确定要删除回收站中保留的所有旧音源备份文件吗？此操作不可撤销，但不影响曲库中当前的歌曲文件。',
        confirmText: '确认清空',
        danger: true,
        onConfirm: async () => {
          const res = await api.clearUpgradeBackups();
          showToast(res?.removed > 0 ? `已清空回收站（共清理 ${res.removed} 条备份）` : '回收站已清空', 'success');
          await loadUpgradeBackupsSection();
        },
      });
    });
    loadUpgradeBackupsSection();

    bindLxSettingsEvents(els.viewContainer, { rerender: () => renderSettings({ preserveScroll: true }), toast: showToast, confirm: openConfirmModal, scripts: lxStatus.scripts || [] });
    const extBiliEn = $('extBiliEnabledCheck');
    const extBiliSearch = $('extBiliSearchCheck');
    const extYtmEn = $('extYtmEnabledCheck');
    const extYtmSearch = $('extYtmSearchCheck');
    const extMbEn = $('extMbEnabledCheck');
    const syncExtSubState = () => {
      if (extBiliSearch && extBiliEn) {
        extBiliSearch.disabled = !extBiliEn.checked;
        if (extBiliSearch.parentElement) extBiliSearch.parentElement.style.opacity = extBiliEn.checked ? '' : '0.55';
      }
      if (extYtmSearch && extYtmEn) {
        extYtmSearch.disabled = !extYtmEn.checked;
        if (extYtmSearch.parentElement) extYtmSearch.parentElement.style.opacity = extYtmEn.checked ? '' : '0.55';
      }
    };
    const saveExtSources = async (changedInput) => {
      syncExtSubState();
      const payload = {
        bilibiliEnabled: Boolean(extBiliEn?.checked),
        bilibiliSearch: Boolean(extBiliSearch?.checked),
        ytmEnabled: Boolean(extYtmEn?.checked),
        ytmSearch: Boolean(extYtmSearch?.checked),
        musicbrainzEnabled: Boolean(extMbEn?.checked),
      };
      try {
        await api.saveExtSourcesSettings(payload);
        showToast('已保存扩展源设置', 'success');
      } catch (err) {
        if (changedInput) changedInput.checked = !changedInput.checked;
        syncExtSubState();
        showToast(`保存失败: ${err.message}`, 'error');
      }
    };
    [extBiliEn, extBiliSearch, extYtmEn, extYtmSearch, extMbEn].forEach((cb) => {
      cb?.addEventListener('change', () => saveExtSources(cb));
    });
    $('saveOutboundProxyBtn')?.addEventListener('click', async () => {
      const input = $('outboundProxyInput');
      const btn = $('saveOutboundProxyBtn');
      const proxyUrl = String(input?.value || '').trim();
      if (btn) { btn.disabled = true; btn.textContent = '保存中…'; }
      try {
        const saved = await api.saveNetworkSettings({ proxyUrl });
        showToast(saved.configured ? '已保存境外接口代理' : '已切换为直连模式', 'success');
        renderSettings({ preserveScroll: true });
      } catch (err) {
        showToast(`保存失败: ${err.message}`, 'error');
        if (btn) { btn.disabled = false; btn.textContent = '保存代理'; }
      }
    });
    $('clearOutboundProxyBtn')?.addEventListener('click', async () => {
      try {
        await api.saveNetworkSettings({ proxyUrl: '' });
        showToast('已清空代理，恢复直连模式', 'success');
        renderSettings({ preserveScroll: true });
      } catch (err) {
        showToast(`操作失败: ${err.message}`, 'error');
      }
    });
    $('testOutboundProxyBtn')?.addEventListener('click', async () => {
      const btn = $('testOutboundProxyBtn');
      const resEl = $('outboundProxyTestResult');
      const proxyUrl = String($('outboundProxyInput')?.value || '').trim();
      if (btn) { btn.disabled = true; btn.textContent = '测试中…'; }
      if (resEl) resEl.textContent = '正在测试连接 open.spotify.com…';
      try {
        const res = await api.testNetworkProxy({ proxyUrl });
        if (res.ok) {
          if (resEl) resEl.textContent = `连接成功：open.spotify.com（HTTP ${res.statusCode}，延迟 ${res.latencyMs} ms）`;
          showToast(`Spotify 连通性测试成功（${res.latencyMs} ms）`, 'success');
        } else {
          if (resEl) resEl.textContent = `连接失败（${res.latencyMs} ms）：${res.error || `HTTP ${res.statusCode}`}`;
          showToast('连接 Spotify 失败，请检查代理地址与端口', 'error');
        }
      } catch (err) {
        if (resEl) resEl.textContent = `测试失败：${err.message}`;
        showToast(`测试失败: ${err.message}`, 'error');
      } finally {
        if (btn) { btn.disabled = false; btn.textContent = '测试 Spotify 连通性'; }
      }
    });

    const syncYtCookiesUI = (cfg) => {
      const v = formatYtCookiesView(cfg);
      const pill = $('ytCookiesStatusPill');
      if (pill) {
        pill.textContent = v.label;
        pill.className = `badge ${v.badgeClass}`;
      }
      const metaEl = $('ytCookiesMetaLine');
      if (metaEl) {
        metaEl.textContent = v.metaText;
        metaEl.classList.toggle('hidden', !v.metaText);
      }
      const errEl = $('ytCookiesErrorBox');
      if (errEl) {
        errEl.textContent = v.errorText;
        errEl.classList.toggle('hidden', !v.errorText);
      }
      const clearBtn = $('ytCookiesClearBtn');
      if (clearBtn) {
        clearBtn.classList.toggle('hidden', !v.configured);
      }
    };

    const submitYouTubeCookiesText = async (rawText, triggerBtn = null, idleLabel = '保存 Cookies') => {
      const cookiesText = String(rawText || '').trim();
      if (!cookiesText) {
        showToast('请先粘贴或选择 cookies.txt 内容', 'info');
        return;
      }
      if (triggerBtn) {
        triggerBtn.disabled = true;
        triggerBtn.textContent = '保存中…';
      }
      try {
        const saved = await api.saveYouTubeCookies(cookiesText);
        const ta = $('ytCookiesTextarea');
        if (ta) ta.value = '';
        const testResEl = $('ytCookiesTestResult');
        if (testResEl) {
          testResEl.textContent = '';
          testResEl.className = 'yt-cookies-test-result hidden';
        }
        syncYtCookiesUI(saved);
        showToast('YouTube Cookies 已安全保存', 'success');
      } catch (err) {
        showToast(`保存 Cookies 失败: ${err.message}`, 'error');
      } finally {
        if (triggerBtn) {
          triggerBtn.disabled = false;
          triggerBtn.textContent = idleLabel;
        }
      }
    };

    $('ytCookiesSaveBtn')?.addEventListener('click', () => {
      submitYouTubeCookiesText($('ytCookiesTextarea')?.value || '', $('ytCookiesSaveBtn'), '保存 Cookies');
    });

    $('ytCookiesUploadBtn')?.addEventListener('click', () => {
      $('ytCookiesFileInput')?.click();
    });

    $('ytCookiesFileInput')?.addEventListener('change', async (e) => {
      const file = e.target?.files?.[0];
      e.target.value = '';
      if (!file) return;
      if (file.size > 2 * 1024 * 1024) {
        showToast('cookies.txt 文件超过 2MB 限制', 'error');
        return;
      }
      try {
        const text = await file.text();
        const ta = $('ytCookiesTextarea');
        if (ta) ta.value = text;
        await submitYouTubeCookiesText(text, $('ytCookiesUploadBtn'), '上传 .txt 文件');
      } catch (err) {
        showToast(`读取文件失败: ${err.message}`, 'error');
      }
    });

    $('ytCookiesTestBtn')?.addEventListener('click', async () => {
      const btn = $('ytCookiesTestBtn');
      const resEl = $('ytCookiesTestResult');
      if (btn) { btn.disabled = true; btn.textContent = '测试中…'; }
      if (resEl) {
        resEl.className = 'yt-cookies-test-result';
        resEl.textContent = '正在通过 YouTube Music 探测可用性…';
      }
      try {
        const res = await api.testYouTubeCookies();
        const modeTag = res?.usedCookies ? '已使用 Cookies' : '免 Cookies（直连/代理）';
        if (res?.ok) {
          const detail = res.detail ? `：${res.detail}` : '';
          if (resEl) {
            resEl.className = 'yt-cookies-test-result is-ok';
            resEl.textContent = `测试通过（${modeTag}）${detail}`;
          }
          showToast(`YouTube 可用性测试通过（${modeTag}）`, 'success');
        } else {
          const reason = res?.error || res?.detail || '探测失败';
          if (resEl) {
            resEl.className = 'yt-cookies-test-result is-fail';
            resEl.textContent = `测试失败（${modeTag}）：${reason}`;
          }
          showToast(`YouTube 测试失败：${reason}`, 'error');
        }
        const latest = await api.youtubeCookiesSettings().catch(() => null);
        if (latest) syncYtCookiesUI(latest);
      } catch (err) {
        if (resEl) {
          resEl.className = 'yt-cookies-test-result is-fail';
          resEl.textContent = `测试请求失败：${err.message}`;
        }
        showToast(`测试失败: ${err.message}`, 'error');
      } finally {
        if (btn) { btn.disabled = false; btn.textContent = '测试可用性'; }
      }
    });

    $('ytCookiesClearBtn')?.addEventListener('click', () => {
      openConfirmModal({
        title: '清除 YouTube Cookies',
        message: '确认删除已保存的 YouTube Cookies 文件？删除后将恢复免 Cookies 访问模式。',
        confirmText: '确认清除',
        danger: true,
        onConfirm: async () => {
          const cleared = await api.deleteYouTubeCookies();
          const ta = $('ytCookiesTextarea');
          if (ta) ta.value = '';
          const resEl = $('ytCookiesTestResult');
          if (resEl) {
            resEl.textContent = '';
            resEl.className = 'yt-cookies-test-result hidden';
          }
          syncYtCookiesUI(cleared || { configured: false, status: 'unconfigured' });
          showToast('已清除 YouTube Cookies', 'success');
        },
      });
    });
  }

  bindAvatarImgFallback($('settingsAvatarSlot'), 18);
  els.viewContainer.querySelectorAll('.menu-user-avatar').forEach((slot) => {
    if (slot.id !== 'settingsAvatarSlot') bindAvatarImgFallback(slot, 14);
  });
  $('settingsChangeAvatarBtn')?.addEventListener('click', () => openAvatarUploadModal());
  els.viewContainer.querySelectorAll('[data-theme-mode]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const mode = btn.dataset.themeMode;
      applyTheme(mode, { animate: true });
      const resolved = resolveTheme(mode);
      const extra = mode === 'system' ? `（当前${resolved === 'dark' ? '深色' : '浅色'}）` : '';
      showToast(`外观已设为：${THEME_MODE_LABELS[mode]}${extra}`, 'success');
    });
  });
  $('settingAccentSelect')?.addEventListener('change', (e) => {
    applyAccent(e.target.value, { toast: true });
  });
  $('settingLyricsFont')?.addEventListener('change', (e) => {
    state.lyricsFontScale = e.target.value;
    localStorage.setItem('openmusic_lyrics_size', e.target.value);
    syncLyricsControlsUI();
    showToast('已更新歌词字号偏好', 'success');
  });
  $('settingLyricsTrans')?.addEventListener('change', (e) => {
    state.lyricsShowTranslation = e.target.value === 'true';
    localStorage.setItem('openmusic_lyrics_trans', e.target.value === 'true' ? '1' : '0');
    syncLyricsControlsUI();
    showToast(state.lyricsShowTranslation ? '已开启双语歌词翻译' : '已隐藏歌词翻译', 'success');
  });
  $('settingLyricsFocus')?.addEventListener('change', (e) => {
    state.lyricsFocusMode = e.target.value === 'true';
    localStorage.setItem('openmusic_lyrics_focus', e.target.value === 'true' ? '1' : '0');
    syncLyricsControlsUI();
    showToast(state.lyricsFocusMode ? '已开启全屏歌词专注模式' : '已恢复双栏歌词舞台', 'success');
  });
  if (isAdminUser()) {
    const applyAcoustidCfg = (cfg) => {
      const input = $('settingAcoustid');
      if (input) input.value = cfg?.client || '';
      const hint = $('settingAcoustidHint');
      if (hint && cfg?.fromEnv) hint.textContent = '服务器已经设置了环境变量 ACOUSTID_CLIENT，这里保存的钥匙只在环境变量为空时使用。';
    };
    if (acoustidCfg) {
      applyAcoustidCfg(acoustidCfg);
    } else {
      api.acoustidSettings().then(applyAcoustidCfg).catch(() => {});
    }
  }
  $('settingAcoustidSave')?.addEventListener('click', async () => {
    try {
      await api.saveAcoustidSettings({ client: $('settingAcoustid')?.value?.trim() || '' });
      showToast('已保存 AcoustID client', 'success');
    } catch (err) {
      showToast(`保存失败: ${err.message}`, 'error');
    }
  });

  els.viewContainer.querySelectorAll('[data-stream-q]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const q = btn.dataset.streamQ;
      player.setQuality(q, { reloadCurrent: true });
      els.viewContainer.querySelectorAll('[data-stream-q]').forEach((b) => b.classList.toggle('active', b.dataset.streamQ === q));
      showToast(`全局播放音质已切换为 ${formatUnifiedQuality(q)}`, 'success');
    });
  });
  els.viewContainer.querySelectorAll('[data-download-q]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const q = btn.dataset.downloadQ;
      player.setDownloadQuality(q);
      els.viewContainer.querySelectorAll('[data-download-q]').forEach((b) => b.classList.toggle('active', b.dataset.downloadQ === q));
      showToast(`在线下载偏好音质已设为 ${formatUnifiedQuality(q)}`, 'success');
    });
  });
  $('settingDowngradePolicy')?.addEventListener('change', (e) => {
    setDownloadDowngradePolicy(e.target.value);
    showToast(e.target.value === 'auto' ? '音质不足时将自动按最高可用音质下载' : '音质不足时将弹窗询问是否降级下载', 'success');
  });
  $('settingReplayGain')?.addEventListener('change', (e) => {
    player.setReplayGainMode(e.target.value);
    renderNowPlaying();
    showToast('已更新 ReplayGain 模式', 'success');
  });
  $('settingGapless')?.addEventListener('change', (e) => {
    player.setGapless(e.target.value === 'true');
    showToast(player.gapless ? '已开启无缝切歌' : '已关闭无缝切歌');
  });
  $('settingCrossfade')?.addEventListener('input', (e) => {
    const sec = Number(e.target.value);
    $('crossfadeVal').textContent = String(sec);
    player.setCrossfade(sec);
  });

  $('offlineCacheQualitySelect')?.addEventListener('change', (e) => {
    const q = offline.setCacheQuality(e.target.value);
    showToast(`离线缓存音质已设为 ${q === 'original' ? '无损原文件' : q === '128k' ? '128k Opus' : '320k MP3'}`, 'success');
  });
  offline.getStorageEstimate().then((est) => {
    const el = $('storageEstimateLine');
    if (!el) return;
    if (est.supported && est.quota > 0) {
      const availMB = Math.max(0, (est.quota - est.usage) / (1024 * 1024));
      const availStr = availMB >= 1024 ? `${(availMB / 1024).toFixed(1)} GB` : `${Math.round(availMB)} MB`;
      el.textContent = `浏览器存储占用 ${formatMB(est.usage)} · 剩余可用约 ${availStr}`;
    } else {
      el.textContent = `本机缓存已用 ${formatMB(est.localBytes)} / 设定配额 ${offline.getQuotaMB()} MB`;
    }
  }).catch(() => {});

  $('forceFullScanBtn')?.addEventListener('click', () => triggerScan('', { force: true }));
  const maintHost = $('maintSummaryHost');
  const loadMaintSummary = async () => {
    if (!isAdmin || !maintHost) return;
    try {
      const m = await api.maintenanceSummary();
      if (state.navSeq !== seq || !$('maintSummaryHost')) return;
      const rgEl = $('settingReplayGainCoverage');
      const totalTracks = Number(m.totalTracks ?? health?.trackCount ?? 0);
      const rgCount = Number(m.replayGainCount) || 0;
      if (rgEl && m.replayGainCount !== undefined) {
        rgEl.textContent = `（已测 ${rgCount} / ${totalTracks} 首）`;
      }
      const task = m?.task || {};
      const taskRunning = Boolean(task.running);
      const rgBtn = $('batchReplayGainBtn');
      if (rgBtn) {
        if (taskRunning && task.kind === 'replaygain') {
          rgBtn.disabled = true;
          rgBtn.textContent = `测量中 (${task.checked || 0}/${task.total || 0})…`;
        } else if (taskRunning) {
          rgBtn.disabled = true;
          rgBtn.textContent = '批量测量未测曲目';
        } else if (totalTracks > 0 && rgCount >= totalTracks) {
          rgBtn.disabled = true;
          rgBtn.textContent = '已全部完成测量';
        } else {
          rgBtn.disabled = false;
          rgBtn.textContent = '批量测量未测曲目';
        }
      }
      const kindLabel = {
        covers: '补全封面',
        albums: '补全专辑',
        lyrics: '补全歌词',
        genres: '补全流派',
        duplicates: '清理重复曲目',
        enrich_all: '补全曲库资料',
        replaygain: '测量响度均衡',
      }[task.kind] || '整理曲库';
      const activePhaseText = task.phaseLabel ? `${task.phaseLabel}` : `后台${kindLabel}中`;
      const taskBanner = taskRunning
        ? `<div class="playlist-backfill-bar" style="margin-bottom:10px">
            <div class="playlist-backfill-info"><strong>${escapeHtml(activePhaseText)}：</strong>已处理 ${task.checked || 0} / ${task.total || 0} 首（已更新 ${task.updated || 0} 首）</div>
          </div>`
        : (task.message ? `<div class="source-meta" style="margin-bottom:8px">上次整理：${escapeHtml(task.message)}</div>` : '');

      const missingAlbums = Number(m.missingAlbums) || 0;
      const missingCovers = Number(m.missingCovers) || 0;
      const missingLyrics = Number(m.missingLyrics) || 0;
      const missingGenres = Number(m.missingGenres) || 0;
      const dirtyGenres = Number(m.dirtyGenres) || 0;
      const orphanCovers = Number(m.orphanCovers) || 0;

      if (!state.maintScopeSelection) {
        state.maintScopeSelection = {
          albums: missingAlbums > 0,
          covers: missingCovers > 0,
          lyrics: missingLyrics > 0,
          genres: missingGenres > 0,
        };
      }
      const sel = state.maintScopeSelection;
      const scopeChips = [
        { key: 'albums', label: '专辑元数据', missing: missingAlbums },
        { key: 'covers', label: '高清封面', missing: missingCovers },
        { key: 'lyrics', label: '歌词', missing: missingLyrics },
        { key: 'genres', label: '流派补全', missing: missingGenres },
      ];
      const totalMissingAll = missingAlbums + missingCovers + missingLyrics + missingGenres;
      const selectedCount = scopeChips.filter((c) => sel[c.key]).length;

      const rows = [
        { id: 'maintAuditBtn', label: '异常曲目体检', meta: m.abnormalTracks > 0 ? `发现 ${m.abnormalTracks} 首疑似试听或异常文件` : '曲库文件健康', action: '查看与修复', showBtn: true },
        { id: 'maintDupsBtn', label: '重复曲目去重', meta: m.duplicateGroups > 0 ? `发现 ${m.duplicateGroups} 组重复副本` : '无重复曲目', action: '查看与去重', showBtn: m.duplicateGroups > 0 },
        { id: 'maintUpgradeBtn', label: '无损音质升级', meta: m.nonLossless > 0 ? `${m.nonLossless} 首非无损曲目可尝试升级 FLAC` : '曲库已全部无损', action: '升级无损', showBtn: m.nonLossless > 0 },
      ];

      const stg = m.storage || null;
      const storageStripHtml = stg
        ? `<div class="maint-storage-strip">
            <span>服务端缓存占用：</span>
            <span>自定义封面 <strong>${formatMB(stg.customCoversBytes || 0)}</strong></span>
            <span>封面缩略图 <strong>${formatMB(stg.coverCacheBytes || 0)}</strong></span>
            <span>转码缓存 <strong>${formatMB(stg.transcodeCacheBytes || 0)}</strong></span>
            <span>yt-dlp 缓存 <strong>${formatMB(stg.ytdlpCacheBytes || 0)}</strong></span>
          </div>`
        : '';

      const inlineLinks = [];
      if (dirtyGenres > 0) {
        inlineLinks.push(`<button type="button" class="link-btn" id="maintCleanupGenresBtn" style="font-size:12px">立即清洗 ${dirtyGenres} 个脏流派</button>`);
      }
      if (orphanCovers > 0) {
        inlineLinks.push(`<button type="button" class="link-btn" id="maintOrphansBtn" style="font-size:12px">清理 ${orphanCovers} 个冗余封面</button>`);
      }

      maintHost.innerHTML = `
        ${taskBanner}
        <div class="maint-enrich-card">
          <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap">
            <div style="min-width:0;flex:1">
              <div style="font-weight:700;font-size:14px">曲库资料一键补全</div>
              <div class="source-meta" style="font-size:12px;margin-top:2px">${totalMissingAll > 0 ? '勾选需要补全的资料维度，后台将按阶段顺序处理并实时汇报进度。' : '专辑、封面、歌词与流派均已完整。'}</div>
            </div>
            <button type="button" class="btn btn-primary btn-sm" id="maintEnrichAllBtn" ${taskRunning || selectedCount === 0 ? 'disabled' : ''}>${taskRunning && task.kind === 'enrich_all' ? '补全中…' : '一键补全资料'}</button>
          </div>
          <div class="maint-scope-chips" role="group" aria-label="资料补全范围">
            ${scopeChips.map((c) => `
              <button type="button" class="maint-scope-chip ${sel[c.key] ? 'active' : ''}" data-maint-scope="${c.key}" aria-pressed="${Boolean(sel[c.key])}">
                <span>${c.label}</span>
                <span class="source-meta" style="font-size:11px">${c.missing > 0 ? `缺 ${c.missing}` : '已完整'}</span>
              </button>`).join('')}
          </div>
          ${inlineLinks.length ? `<div style="display:flex;align-items:center;gap:10px;flex-wrap:wrap;font-size:12px">${inlineLinks.join('<span class="source-meta">·</span>')}</div>` : ''}
        </div>
        <div>
          ${rows.map((r) => `
            <div class="maint-row">
              <div style="min-width:0">
                <div style="font-weight:600;font-size:13px">${r.label}</div>
                <div class="source-meta" style="font-size:12px">${r.meta}</div>
              </div>
              ${r.showBtn ? `<button type="button" class="btn btn-secondary btn-sm" id="${r.id}">${r.action}</button>` : `<span class="source-meta" style="font-size:12px">已就绪</span>`}
            </div>`).join('')}
        </div>
        ${storageStripHtml}
      `;

      maintHost.querySelectorAll('[data-maint-scope]').forEach((chip) => {
        chip.addEventListener('click', () => {
          const k = chip.dataset.maintScope;
          state.maintScopeSelection[k] = !state.maintScopeSelection[k];
          chip.classList.toggle('active', state.maintScopeSelection[k]);
          chip.setAttribute('aria-pressed', String(Boolean(state.maintScopeSelection[k])));
          const anyOn = Object.values(state.maintScopeSelection).some(Boolean);
          const runBtn = $('maintEnrichAllBtn');
          if (runBtn) runBtn.disabled = taskRunning || !anyOn;
        });
      });

      $('maintEnrichAllBtn')?.addEventListener('click', async () => {
        const scopes = state.maintScopeSelection || {};
        if (!scopes.albums && !scopes.covers && !scopes.lyrics && !scopes.genres) {
          showToast('请先勾选至少一项要补全的资料维度', 'info');
          return;
        }
        const btn = $('maintEnrichAllBtn');
        if (btn) { btn.disabled = true; btn.textContent = '启动中…'; }
        try {
          const res = await api.enrichAllLibrary({
            albums: Boolean(scopes.albums),
            covers: Boolean(scopes.covers),
            lyrics: Boolean(scopes.lyrics),
            genres: Boolean(scopes.genres),
            cleanOrphans: false,
          });
          showToast(res?.started ? '已启动曲库资料一键补全任务' : (res?.message || '所有选中项均已完整'), 'success');
          loadMaintSummary();
        } catch (err) {
          showToast(`启动补全失败: ${err.message}`, 'error');
          if (btn) { btn.disabled = false; btn.textContent = '一键补全资料'; }
        }
      });

      $('maintCleanupGenresBtn')?.addEventListener('click', async () => {
        const btn = $('maintCleanupGenresBtn');
        if (btn) { btn.disabled = true; btn.textContent = '清洗中…'; }
        try {
          const res = await api.cleanupGenres();
          state.searchCache = null;
          showToast(`已清洗 ${res?.cleaned || 0} 个脏流派，归一化 ${res?.normalized || 0} 条记录`, 'success');
          loadMaintSummary();
        } catch (err) {
          showToast(`清洗流派失败: ${err.message}`, 'error');
          if (btn) { btn.disabled = false; btn.textContent = `立即清洗 ${dirtyGenres} 个脏流派`; }
        }
      });

      $('maintOrphansBtn')?.addEventListener('click', async () => {
        try {
          const res = await api.cleanupOrphans();
          showToast(`已清理 ${res?.removed || 0} 个孤立封面缓存`, 'success');
          loadMaintSummary();
        } catch (err) { showToast(`清理失败: ${err.message}`, 'error'); }
      });

      $('maintUpgradeBtn')?.addEventListener('click', () => {
        openConfirmModal({
          title: '批量升级曲库无损音质',
          message: `将为曲库中 ${m.nonLossless} 首非无损曲目加入后台无损升级队列（已锁定音源将自动跳过，替换前自动执行声纹/频谱质检并备份旧音源）。确定开始？`,
          confirmText: `升级无损 (${m.nonLossless})`,
          onConfirm: async () => {
            try {
              const res = await api.upgradeLibraryLossless({});
              const skippedLocked = Number(res?.skippedLocked) || 0;
              const lockPart = skippedLocked > 0 ? `，已跳过 ${skippedLocked} 首锁定音源` : '';
              if (res?.queued > 0) {
                showToast(`已将 ${res.queued} 首非无损曲目加入无损升级队列（含质检保护${lockPart}）`, 'success');
                startDownloadPolling();
              } else if (skippedLocked > 0) {
                showToast(`非无损曲目均已锁定音源（跳过 ${skippedLocked} 首）`, 'info');
              } else {
                showToast('相关曲目已在队列中', 'info');
              }
            } catch (err) {
              showToast(`启动失败: ${err.message}`, 'error');
            }
          },
        });
      });

      $('maintDupsBtn')?.addEventListener('click', openDuplicatesModal);
      $('maintAuditBtn')?.addEventListener('click', openLibraryAuditModal);
      if (taskRunning) {
        setTimeout(() => {
          if (state.navSeq === seq && state.view === 'settings') loadMaintSummary();
        }, 2500);
      }
    } catch {}
  };
  loadMaintSummary();
  $('batchReplayGainBtn')?.addEventListener('click', async () => {
    const btn = $('batchReplayGainBtn');
    if (btn) { btn.disabled = true; btn.textContent = '启动中…'; }
    try {
      const res = await api.startBatchReplayGain();
      if (res?.started) {
        showToast(`已启动响度均衡批量测量（共 ${res.total || 0} 首未测曲目）`, 'success');
      } else {
        showToast(res?.total === 0 ? '曲库中所有曲目均已完成响度测量' : (res?.message || '批量响度任务已在运行中'), 'info');
      }
      loadMaintSummary();
    } catch (err) {
      showToast(`启动响度测量失败: ${err.message}`, 'error');
      if (btn) { btn.disabled = false; btn.textContent = '批量测量未测曲目'; }
    }
  });
  els.viewContainer.querySelectorAll('[data-scan-src-id]').forEach((btn) => {
    btn.addEventListener('click', () => triggerScan(btn.dataset.scanSrcId));
  });

  offline.reconcileCoverCacheStats().then((cs) => {
    if (state.navSeq !== seq) return;
    const pct = Math.min(100, Math.round((cs.bytes / Math.max(1, cs.quotaBytes)) * 100));
    const line = $('coverCacheSummaryLine');
    if (line) line.textContent = `已缓存 ${cs.count} 张 · ${formatMB(cs.bytes)} / ${cs.quotaMB} MB（${pct}%）`;
    const bar = $('coverCacheMeterBar');
    if (bar) {
      bar.style.width = `${pct}%`;
      bar.className = `quota-meter-bar ${pct >= 90 ? 'danger' : pct >= 75 ? 'warn' : ''}`;
    }
  }).catch(() => {});

  $('autoMediaEnabledToggle')?.addEventListener('change', (e) => {
    const on = offline.setAutoMediaEnabled(e.target.checked);
    showToast(on ? '已开启听歌自动缓存' : '已关闭听歌自动缓存', 'success');
  });
  $('saveAutoCacheQuotaBtn')?.addEventListener('click', () => {
    const mediaMB = offline.setAutoMediaQuotaMB($('autoMediaQuotaInput').value);
    const coverMB = offline.setCoverQuotaMB($('coverQuotaInput').value);
    showToast(`自动缓存上限已更新（听歌 ${mediaMB} MB · 封面 ${coverMB} MB）`, 'success');
    renderSettings({ preserveScroll: true });
  });
  $('clearAutoMediaBtn')?.addEventListener('click', async () => {
    await offline.clearAutoMediaCache();
    showToast('已清空听歌自动缓存', 'success');
    syncQualityBadge();
    renderNowPlaying();
    renderSettings({ preserveScroll: true });
  });
  $('clearCoverCacheBtn')?.addEventListener('click', async () => {
    await offline.clearCoverCache();
    showToast('已清空封面图片缓存', 'success');
    renderSettings({ preserveScroll: true });
  });

  $('saveQuotaBtn')?.addEventListener('click', () => {
    const mb = offline.setQuotaMB($('offlineQuotaInput').value);
    showToast(`离线下载配额已设为 ${mb} MB`, 'success');
    renderSettings({ preserveScroll: true });
  });
  $('clearOfflineBtn')?.addEventListener('click', () => {
    openConfirmModal({
      title: '清空离线缓存',
      message: '确定要清空本机浏览器中已缓存的所有离线歌曲与封面吗？',
      confirmText: '确认清空',
      danger: true,
      onConfirm: async () => {
        await offline.clearAll();
        showToast('已清空离线缓存', 'success');
        syncQualityBadge();
        renderNowPlaying();
        renderSettings({ preserveScroll: true });
      },
    });
  });
  els.viewContainer.querySelectorAll('[data-remove-offline]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      await offline.removeTrack(btn.dataset.removeOffline);
      showToast('已移除该离线缓存');
      syncQualityBadge();
      renderNowPlaying();
      renderSettings({ preserveScroll: true });
    });
  });

  $('settingsScanBtn')?.addEventListener('click', triggerScan);

  const updateDlPreview = () => {
    const cur = getDownloadDestination();
    const t = dlTargets.find((x) => x.id === cur.sourceId) || selectedTarget;
    const root = t ? t.path.replace(/\/+$/, '') : '/music';
    const sub = cur.subDir ? `/${cur.subDir.replace(/^\/+|\/+$/g, '')}` : '';
    const org = cur.organizeByArtistAlbum !== false ? '/艺人/专辑' : '';
    const lrcHtml = cur.saveLyrics !== false ? '<span>（同步生成同名 <code>.lrc</code>）</span>' : '';
    const previewEl = $('dlDestPreview');
    const sampleName = t?.filenamePattern === 'artist-title' ? '艺人 - 歌曲名.flac' : '歌曲名 - 艺人.flac';
    if (previewEl) previewEl.innerHTML = `保存路径预览：<code style="overflow-wrap:anywhere;word-break:break-word">${escapeHtml(`${root}${sub}${org}/${sampleName}`)}</code>${lrcHtml}`;
  };

  const renderDownloadTargetsInPlace = (targets) => {
    dlTargets = Array.isArray(targets) ? targets : [];
    const dlTargetById = new Map(dlTargets.map((t) => [t.id, t]));
    const writableTargets = dlTargets.filter((t) => t.writable);
    const curDest = getDownloadDestination();
    selectedTarget = writableTargets.find((t) => t.id === curDest.sourceId) || writableTargets[0] || dlTargets[0] || null;

    // Update local source rows' read-only badge and specs line asynchronously without blocking Settings open
    sources.forEach((src) => {
      if (src.type !== 'local') return;
      const dlInfo = dlTargetById.get(src.id);
      if (!dlInfo) return;
      const row = els.viewContainer.querySelector(`[data-source-row-id="${CSS.escape(src.id)}"]`);
      if (!row) return;
      const roBadge = row.querySelector('[data-src-ro-badge]');
      if (roBadge) {
        const showRo = Boolean(src.readOnly || !dlInfo.writable);
        roBadge.classList.toggle('hidden', !showRo);
      }
      const specsEl = row.querySelector('[data-src-specs]');
      if (specsEl) {
        const albumModeLabel = src.albumMode === 'folder' ? '按文件夹' : '按标签';
        const fnLabel = src.filenamePattern === 'artist-title' ? '歌手-歌名' : '歌名-歌手';
        const writeLabel = !dlInfo.writable ? '只读目录' : (src.readOnly ? '可写入（默认挂载）' : '可写入');
        specsEl.textContent = `专辑：${albumModeLabel} · 命名：${fnLabel} · ${writeLabel}`;
        specsEl.title = `专辑归类方式：${albumModeLabel}；文件名规则：${fnLabel}；写入能力：${writeLabel}`;
      }
    });

    const box = $('dlLibraryOptions');
    if (!box) return;
    if (!writableTargets.length) {
      box.innerHTML = `<div class="dl-dest-preview">当前未检测到可写的本地文件夹或已启用的 WebDAV 目录。可在「媒体目录」新增可写本地目录或 WebDAV；当前下载将自动回退为浏览器下载。</div>`;
      return;
    }
    const previewTargetPath = selectedTarget ? selectedTarget.path.replace(/\/+$/, '') : '/music';
    const previewSub = curDest.subDir ? `/${curDest.subDir.replace(/^\/+|\/+$/g, '')}` : '';
    const previewOrg = curDest.organizeByArtistAlbum !== false ? '/艺人/专辑' : '';
    box.innerHTML = `
      <div class="form-grid">
        <div class="field">
          <label>保存目录</label>
          <select id="settingDlSourceId">
            ${dlTargets.map((t) => `<option value="${escapeHtml(t.id)}" ${selectedTarget && t.id === selectedTarget.id ? 'selected' : ''} ${!t.writable ? 'disabled' : ''}>[${t.type === 'webdav' ? 'WebDAV' : '本地'}] ${escapeHtml(t.name)}（${escapeHtml(t.path)}）${t.writable ? ' · 可写' : ' · 只读'}</option>`).join('')}
          </select>
        </div>
        <div class="field">
          <label>子文件夹（可选）</label>
          <input id="settingDlSubDir" value="${escapeHtml(curDest.subDir || '')}" placeholder="例如：Downloads 或 收藏/无损" />
        </div>
      </div>
      ${selectedTarget?.subDirs?.length ? `
        <div class="dl-subdir-chips" id="dlSubDirChips">
          <button type="button" class="dl-subdir-chip ${!curDest.subDir ? 'active' : ''}" data-pick-subdir="">根目录</button>
          ${selectedTarget.subDirs.map((d) => `<button type="button" class="dl-subdir-chip ${curDest.subDir === d ? 'active' : ''}" data-pick-subdir="${escapeHtml(d)}">${escapeHtml(d)}</button>`).join('')}
        </div>` : ''}
      <div style="margin-top:12px;display:flex;flex-direction:column;gap:8px">
        <label class="downgrade-remember">
          <input type="checkbox" id="settingDlOrganize" ${curDest.organizeByArtistAlbum !== false ? 'checked' : ''} />
          按「艺人 / 专辑」自动归档子目录
        </label>
        <label class="downgrade-remember">
          <input type="checkbox" id="settingDlSaveLyrics" ${curDest.saveLyrics !== false ? 'checked' : ''} />
          同时保存同名 .lrc 歌词到歌曲同目录
        </label>
      </div>
      <div class="dl-dest-preview" id="dlDestPreview">保存路径预览：<code style="overflow-wrap:anywhere;word-break:break-word">${escapeHtml(`${previewTargetPath}${previewSub}${previewOrg}/${selectedTarget?.filenamePattern === 'artist-title' ? '艺人 - 歌曲名' : '歌曲名 - 艺人'}.flac`)}</code>${curDest.saveLyrics !== false ? '<span>（同步生成同名 <code>.lrc</code>）</span>' : ''}</div>
    `;
    $('settingDlSourceId')?.addEventListener('change', (e) => {
      setDownloadDestination({ sourceId: e.target.value, subDir: '' });
      showToast('已切换下载目标目录', 'success');
      renderDownloadTargetsInPlace(dlTargets);
    });
    $('settingDlSubDir')?.addEventListener('change', (e) => {
      setDownloadDestination({ subDir: e.target.value.trim() });
      updateDlPreview();
      showToast('已更新下载子文件夹', 'success');
    });
    box.querySelectorAll('[data-pick-subdir]').forEach((chip) => {
      chip.addEventListener('click', () => {
        const sub = chip.dataset.pickSubdir || '';
        setDownloadDestination({ subDir: sub });
        const inp = $('settingDlSubDir');
        if (inp) inp.value = sub;
        box.querySelectorAll('[data-pick-subdir]').forEach((c) => c.classList.toggle('active', (c.dataset.pickSubdir || '') === sub));
        updateDlPreview();
      });
    });
    $('settingDlOrganize')?.addEventListener('change', (e) => {
      setDownloadDestination({ organizeByArtistAlbum: e.target.checked });
      updateDlPreview();
      showToast(e.target.checked ? '已开启按艺人/专辑自动归档' : '已关闭按艺人/专辑自动归档', 'success');
    });
    $('settingDlSaveLyrics')?.addEventListener('change', (e) => {
      setDownloadDestination({ saveLyrics: e.target.checked });
      updateDlPreview();
      showToast(e.target.checked ? '已开启下载时同步保存 .lrc 歌词' : '已关闭下载时同步保存 .lrc 歌词', 'success');
    });
  };

  els.viewContainer.querySelectorAll('[data-dl-mode]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const mode = btn.dataset.dlMode;
      setDownloadDestination({ mode, sourceId: selectedTarget?.writable ? selectedTarget.id : getDownloadDestination().sourceId });
      els.viewContainer.querySelectorAll('[data-dl-mode]').forEach((b) => b.classList.toggle('active', b.dataset.dlMode === mode));
      const box = $('dlLibraryOptions');
      if (box) box.style.display = mode === 'library' ? 'block' : 'none';
      showToast(mode === 'library' ? '已设为直接保存到私有本地曲库' : '已设为通过浏览器下载', 'success');
    });
  });

  // Load downloadTargets asynchronously AFTER initial Settings HTML renders (never blocks Settings open!)
  api.downloadTargets().then((res) => {
    if (state.navSeq !== seq || state.view !== 'settings') return;
    renderDownloadTargetsInPlace(res?.targets || []);
  }).catch(() => {
    if (state.navSeq !== seq || state.view !== 'settings') return;
    renderDownloadTargetsInPlace([]);
  });

  const openSourceModal = (type, existing = null) => {
    const isEdit = Boolean(existing);
    const isWebdav = (existing?.type || type) === 'webdav';
    const title = isEdit
      ? (isWebdav ? '编辑 WebDAV 目录' : '编辑本地文件夹')
      : (isWebdav ? '添加 WebDAV 目录' : '添加本地文件夹');
    openModal(`
      <h3 style="margin:0 0 6px">${title}</h3>
      <p class="panel-desc" style="margin:0 0 14px">${isWebdav ? '支持 Alist / OpenList 等标准 WebDAV，后端代理转发 Range 请求。' : '添加服务端可访问的本地音乐目录；可写目录会自动出现在下载位置选项中。'}</p>
      <form id="sourceModalForm">
        <div class="form-grid">
          <div class="field">
            <label>名称</label>
            <input name="name" required value="${escapeHtml(existing?.name || '')}" placeholder="${isWebdav ? '例如：云盘曲库' : '例如：私有下载曲库'}" />
          </div>
          ${isWebdav ? `
            <div class="field">
              <label>WebDAV 地址</label>
              <input name="url" type="url" required value="${escapeHtml(existing?.url || '')}" placeholder="http://localhost:5244/dav/music" />
            </div>
            <div class="field">
              <label>用户名（可选）</label>
              <input name="username" value="${escapeHtml(existing?.username || '')}" placeholder="admin" />
            </div>
            <div class="field">
              <label>密码${isEdit && existing?.hasPassword ? '（留空保持不变）' : '（可选）'}</label>
              <input name="password" type="password" placeholder="••••••" />
            </div>
          ` : `
            <div class="field">
              <label>文件夹路径</label>
              <input name="path" required value="${escapeHtml(existing?.path || '')}" placeholder="例如：/music/downloads" />
            </div>
          `}
          <div class="field">
            <label>专辑归类方式</label>
            <select name="albumMode">
              <option value="tags" ${(existing?.albumMode || 'tags') === 'tags' ? 'selected' : ''}>按内嵌标签（标准专辑）</option>
              <option value="folder" ${existing?.albumMode === 'folder' ? 'selected' : ''}>按文件夹（合集/歌单目录推荐）</option>
            </select>
          </div>
          <div class="field">
            <label>文件名解析与保存规则</label>
            <select name="filenamePattern">
              <option value="title-artist" ${(existing?.filenamePattern || 'title-artist') === 'title-artist' ? 'selected' : ''}>歌名 - 歌手</option>
              <option value="artist-title" ${existing?.filenamePattern === 'artist-title' ? 'selected' : ''}>歌手 - 歌名</option>
            </select>
          </div>
        </div>
        <div class="modal-actions" style="margin-top:18px;flex-wrap:wrap">
          <button class="btn btn-ghost" type="button" id="cancelSourceModalBtn">取消</button>
          <button class="btn btn-primary" type="submit">${isEdit ? '保存更改' : '确认添加'}</button>
        </div>
      </form>
    `);
    $('cancelSourceModalBtn')?.addEventListener('click', closeModal);
    $('sourceModalForm')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const fd = new FormData(e.target);
      const payload = {
        name: String(fd.get('name') || '').trim(),
        albumMode: String(fd.get('albumMode') || 'tags'),
        filenamePattern: String(fd.get('filenamePattern') || 'title-artist'),
      };
      if (isWebdav) {
        payload.url = String(fd.get('url') || '').trim();
        payload.username = String(fd.get('username') || '').trim();
        const pwd = String(fd.get('password') || '');
        if (!isEdit || pwd !== '') payload.password = pwd;
      } else {
        payload.path = String(fd.get('path') || '').trim();
      }
      try {
        if (isEdit) {
          await api.updateSource(existing.id, payload);
          showToast('已保存目录设置', 'success');
        } else {
          await api.createSource({ ...payload, type: isWebdav ? 'webdav' : 'local', enabled: true });
          showToast(isWebdav ? '已添加 WebDAV 目录' : '已添加本地文件夹', 'success');
        }
        closeModal();
        renderSettings({ preserveScroll: true });
      } catch (err) {
        showToast(`${isEdit ? '保存' : '添加'}失败: ${err.message}`, 'error');
      }
    });
  };

  const openAddSubsonicSourceModal = (existing = null) => {
    const isEdit = Boolean(existing);
    openModal(`
      <h3 style="margin:0 0 6px">${isEdit ? '编辑远程曲库 (OpenSubsonic)' : '添加远程曲库 (OpenSubsonic)'}</h3>
      <p class="panel-desc" style="margin:0 0 14px">接入 Navidrome、Jellyfin（Subsonic 插件）或其他 OpenSubsonic / Subsonic 兼容服务，支持索引与串流播放。</p>
      <form id="subsonicSourceModalForm">
        <div class="form-grid">
          <div class="field">
            <label>名称</label>
            <input name="name" required value="${escapeHtml(existing?.name || '')}" placeholder="例如：Navidrome 远程曲库" />
          </div>
          <div class="field">
            <label>服务地址 (URL)</label>
            <input name="url" type="url" required value="${escapeHtml(existing?.url || '')}" placeholder="https://music.example.com" />
          </div>
          <div class="field">
            <label>用户名</label>
            <input name="username" required value="${escapeHtml(existing?.username || '')}" placeholder="admin" autocomplete="off" />
          </div>
          <div class="field">
            <label>密码${isEdit && existing?.hasPassword ? '（留空保持不变）' : ''}</label>
            <input name="password" type="password" ${isEdit ? '' : 'required'} placeholder="••••••" autocomplete="new-password" />
          </div>
        </div>
        <div class="modal-actions" style="margin-top:18px;flex-wrap:wrap">
          <button class="btn btn-ghost" type="button" id="cancelSubsonicModalBtn">取消</button>
          <button class="btn btn-primary" type="submit">${isEdit ? '保存更改' : '确认添加'}</button>
        </div>
      </form>
    `);
    $('cancelSubsonicModalBtn')?.addEventListener('click', closeModal);
    $('subsonicSourceModalForm')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const fd = new FormData(e.target);
      const name = String(fd.get('name') || '').trim();
      const url = String(fd.get('url') || '').trim();
      const username = String(fd.get('username') || '').trim();
      const password = String(fd.get('password') || '');
      try {
        if (isEdit) {
          const payload = { name, url, username };
          if (password !== '') payload.password = password;
          await api.updateSource(existing.id, payload);
          showToast('已保存远程曲库设置', 'success');
        } else {
          await api.createSource({ name, type: 'subsonic', url, username, password, enabled: true });
          showToast('已添加远程曲库', 'success');
        }
        closeModal();
        renderSettings({ preserveScroll: true });
      } catch (err) {
        showToast(`${isEdit ? '保存' : '添加'}失败: ${err.message}`, 'error');
      }
    });
  };

  $('openAddLocalModalBtn')?.addEventListener('click', () => openSourceModal('local'));
  $('openAddWebdavModalBtn')?.addEventListener('click', () => openSourceModal('webdav'));
  $('openAddSubsonicModalBtn')?.addEventListener('click', () => openAddSubsonicSourceModal());

  els.viewContainer.querySelectorAll('[data-toggle-src-id]').forEach((input) => {
    input.addEventListener('change', async () => {
      const id = input.dataset.toggleSrcId;
      const enabled = input.checked;
      input.disabled = true;
      try {
        await api.updateSource(id, { enabled });
        showToast(enabled ? '已启用该媒体目录' : '已停用该媒体目录（扫描时将跳过）', 'success');
        renderSettings({ preserveScroll: true });
      } catch (err) {
        input.checked = !enabled;
        input.disabled = false;
        showToast(`更新状态失败: ${err.message}`, 'error');
      }
    });
  });

  els.viewContainer.querySelectorAll('[data-edit-src-id]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const src = sources.find((s) => s.id === btn.dataset.editSrcId);
      if (src && !src.readOnly) {
        if (src.type === 'subsonic') openAddSubsonicSourceModal(src);
        else openSourceModal(src.type, src);
      }
    });
  });

  $('copySubsonicUrlBtn')?.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(subInfo.serverUrl);
      showToast('已复制 OpenSubsonic 地址');
    } catch {
      showToast(subInfo.serverUrl);
    }
  });

  const openAddUserModal = () => {
    openModal(`
      <h3 style="margin:0 0 6px">新增用户</h3>
      <p class="panel-desc" style="margin-bottom:16px">创建新的 Auralis 账户并分配访问角色。</p>
      <form id="addUserModalForm" class="modal-form">
        <div class="field">
          <label>用户名</label>
          <input name="username" required placeholder="例如：family" autocomplete="off" />
        </div>
        <div class="field">
          <label>密码</label>
          <input name="password" type="password" required minlength="6" placeholder="至少 6 位" autocomplete="new-password" />
        </div>
        <div class="field">
          <label>角色</label>
          <select name="role">
            <option value="listener">听众（仅听歌与管理个人歌单）</option>
            <option value="admin">管理员（可管理媒体目录与用户）</option>
          </select>
        </div>
        <div class="modal-actions">
          <button class="btn btn-secondary" type="button" id="cancelAddUserBtn">取消</button>
          <button class="btn btn-primary" type="submit">确认新增</button>
        </div>
      </form>
    `);
    $('cancelAddUserBtn')?.addEventListener('click', closeModal);
    $('addUserModalForm')?.addEventListener('submit', async (e) => {
      e.preventDefault();
      const fd = new FormData(e.target);
      try {
        await api.createUser({
          username: String(fd.get('username') || '').trim(),
          password: String(fd.get('password') || ''),
          role: String(fd.get('role') || 'listener'),
        });
        closeModal();
        showToast('已新增用户', 'success');
        renderSettings({ preserveScroll: true });
      } catch (err) {
        showToast(`新增失败: ${err.message}`, 'error');
      }
    });
  };
  $('openAddUserModalBtn')?.addEventListener('click', openAddUserModal);

  els.viewContainer.querySelectorAll('[data-del-user]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const uname = btn.dataset.delUser;
      openConfirmModal({
        title: '删除用户',
        message: `确定要删除用户「${uname}」吗？`,
        confirmText: '确认删除',
        danger: true,
        onConfirm: async () => {
          await api.deleteUser(uname);
          showToast('已删除用户', 'success');
          renderSettings({ preserveScroll: true });
        },
      });
    });
  });

  els.viewContainer.querySelectorAll('[data-test-id]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      btn.disabled = true;
      btn.textContent = '测试中…';
      try {
        const res = await api.testSource(btn.dataset.testId);
        showToast(res.ok ? `连接成功（发现 ${res.discoveredFiles || 0} 项）` : `连接失败: ${res.message}`);
      } catch (err) {
        showToast(`测试出错: ${err.message}`, 'error');
      } finally {
        btn.disabled = false;
        btn.textContent = '测试';
      }
    });
  });

  els.viewContainer.querySelectorAll('[data-del-id]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const targetSrc = sources.find((s) => s.id === btn.dataset.delId);
      if (!targetSrc || targetSrc.readOnly) return;
      openConfirmModal({
        title: '删除媒体目录',
        message: `确定要删除「${targetSrc.name}」吗？其已索引曲目将从曲库移除，你的收藏与歌单不受影响。`,
        confirmText: '确认删除',
        danger: true,
        onConfirm: async () => {
          await api.deleteSource(btn.dataset.delId);
          if (getDownloadDestination().sourceId === btn.dataset.delId) {
            setDownloadDestination({ sourceId: '', subDir: '' });
          }
          showToast('已删除媒体目录', 'success');
          renderSettings({ preserveScroll: true });
        },
      });
    });
  });
}

function buildAlbumGridHTML(albums) {
  return `<div class="album-grid">
    ${albums
      .map((al) => {
        const metaParts = [al.artist];
        if (al.year) metaParts.push(String(al.year));
        if (al.trackCount) metaParts.push(`${al.trackCount} 首`);
        return `
      <div class="album-card" data-album-id="${escapeHtml(al.id)}">
        <div class="album-cover-wrap">
          <img src="${api.coverUrl(al.coverId || al.id, 400)}" alt="" loading="lazy" />
          <button class="card-play-overlay" data-play-album="${escapeHtml(al.id)}" title="播放专辑" type="button">
            <svg viewBox="0 0 24 24" width="20" height="20"><path fill="currentColor" d="M8 5v14l11-7z"/></svg>
          </button>
        </div>
        <div class="album-title">${escapeHtml(al.name)}</div>
        <div class="album-sub">${escapeHtml(metaParts.join(' · '))}</div>
      </div>`;
      })
      .join('')}
  </div>`;
}

function isLosslessSuffix(suffix) {
  return ['flac', 'alac', 'wav', 'aiff', 'aif', 'ape', 'dsf', 'dff'].includes(String(suffix || '').toLowerCase());
}

function buildTrackTableHTML(tracks, opts = {}) {
  let lastDisc = 0;
  return `<div class="track-table-wrap"><table class="track-table">
    <thead>
      <tr>
        <th class="track-idx-cell">#</th>
        <th>歌曲</th>
        <th>专辑</th>
        <th class="track-end-cell"><span class="track-end-dur-head">时长</span></th>
      </tr>
    </thead>
    <tbody>
      ${tracks
        .map((tr, idx) => {
          const isStarred = state.starredIds.has(tr.id) || Boolean(tr.starred);
          const isSelected = state.selectedTrackIds.has(tr.id);
          const unavailable = Boolean(tr.unavailable);
          const lossless = !unavailable && isLosslessSuffix(tr.suffix);
          const audioLocked = !unavailable && Boolean(tr.audioLocked);
          const isCached = !unavailable && offline.isCached(tr.id);
          const coverSrc = tr.cover || (unavailable ? COVER_FALLBACK_URI : api.coverUrl(tr.id, 128));
          const artistHtml = !unavailable && tr.artistId
            ? `<button class="meta-link" data-jump-artist="${escapeHtml(tr.artistId)}" type="button">${escapeHtml(tr.artist)}</button>`
            : escapeHtml(tr.artist);
          const albumHtml = tr.album
            ? (!unavailable && tr.albumId
                ? `<button class="meta-link" data-jump-album="${escapeHtml(tr.albumId)}" type="button">${escapeHtml(tr.album)}</button>`
                : escapeHtml(tr.album))
            : '<span style="color:var(--text-tertiary)">—</span>';
          let discHeader = '';
          if (opts.groupByDisc) {
            const discNo = Number(tr.discNumber) || 1;
            if (discNo !== lastDisc) {
              lastDisc = discNo;
              discHeader = `<tr class="track-disc-row"><td colspan="4">Disc ${discNo}</td></tr>`;
            }
          }
          const bf = unavailable ? opts.backfillStatus?.[tr.id] : null;
          let missingTagHtml = '';
          let canOneClickBackfill = false;
          if (unavailable) {
            if (bf?.status === 'queued') {
              missingTagHtml = `<span class="track-offline-tag is-pending" title="已加入后台自动下载队列，等待轮到寻源">排队寻源</span>`;
            } else if (bf?.status === 'searching') {
              missingTagHtml = `<span class="track-offline-tag is-active" title="正在通过 LX 源自动匹配音频">正在寻源…</span>`;
            } else if (bf?.status === 'downloading' || bf?.status === 'uploading') {
              missingTagHtml = `<span class="track-offline-tag is-active" title="正在后台下载并入库">下载中 ${bf.progress || 0}%</span>`;
            } else if (bf?.status === 'failed') {
              missingTagHtml = `<span class="track-offline-tag is-failed" title="${escapeHtml(bf.error || '未找到可下载音频')}">未找到资源</span>`;
              canOneClickBackfill = Boolean(opts.playlistId && isAdminUser());
            } else {
              missingTagHtml = `<span class="track-offline-tag" title="本地曲库暂无此音频文件，下载或入库后自动点亮">缺少文件</span>`;
              canOneClickBackfill = Boolean(opts.playlistId && isAdminUser());
            }
          }
          const isSuspectedTrial = !unavailable && Number(tr.duration) > 0 && Number(tr.duration) <= 45 && Number(tr.size) > 0 && Number(tr.size) < 900 * 1024;
          return `${discHeader}
        <tr class="track-row ${isSelected ? 'selected' : ''} ${unavailable ? 'is-unavailable' : ''}" draggable="${unavailable ? 'false' : 'true'}" data-track-idx="${idx}" data-track-id="${escapeHtml(tr.id)}">
          <td class="track-idx-cell" title="${unavailable ? '缺少音频文件，可点击自动下载或手动重寻' : '点击立即播放'}">
            <span class="track-num">${opts.isAlbum ? (tr.trackNumber || idx + 1) : (idx + 1)}</span>
            <span class="track-hover-play" aria-hidden="true">${unavailable ? icon('alert', 14) : icon('play', 14)}</span>
            <span class="eq-bars" aria-hidden="true"><span></span><span></span><span></span></span>
          </td>
          <td>
            <div class="track-cell-main">
              <img src="${coverSrc}" alt="" class="track-thumb" loading="lazy" />
              <div style="min-width:0">
                <div class="track-title-row">
                  <div class="track-title">${escapeHtml(tr.title)}</div>
                  ${lossless ? `<span class="track-lossless-tag" title="${escapeHtml(String(tr.suffix || 'FLAC').toUpperCase())} 无损">无损</span>` : ''}
                  ${audioLocked ? `<span class="track-lock-tag" title="已锁定音源（一键升级将跳过）" aria-label="已锁定音源">${icon('lock', 11)}</span>` : ''}
                  ${isCached ? `<span class="track-cached-tag" title="已离线缓存，断网可播">${icon('check', 11)}</span>` : ''}
                  ${isSuspectedTrial ? `<span class="track-trial-tag" title="时长仅 ${tr.duration} 秒，疑似 VIP 试听片段；右键可「更换音源」替换完整版">疑似试听</span>` : ''}
                  ${missingTagHtml}
                </div>
                <div class="track-artist-sub">${artistHtml}</div>
              </div>
            </div>
          </td>
          <td style="color:var(--text-secondary)">${albumHtml}</td>
          <td class="track-end-cell">
            <div class="track-end-wrap">
              <button class="icon-btn track-row-action ${isStarred ? 'active' : ''}" data-star-id="${escapeHtml(tr.id)}" title="${isStarred ? '取消收藏' : '收藏歌曲'}" type="button">${icon(isStarred ? 'heartFill' : 'heart', 15)}</button>
              <span class="track-duration-cell">${tr.duration ? formatTime(tr.duration) : '—'}</span>
              <button class="icon-btn track-row-action" data-more-idx="${idx}" title="更多操作" type="button">${icon('more', 16)}</button>
            </div>
          </td>
        </tr>`;
        })
        .join('')}
    </tbody>
  </table></div>`;
}

function closeContextMenu() {
  if (!els.contextMenu) return;
  els.contextMenu.classList.add('hidden');
  els.contextMenu.classList.remove('is-sheet');
  els.contextMenu.style.left = '';
  els.contextMenu.style.top = '';
  els.contextMenu.innerHTML = '';
  els.contextSheetBackdrop?.classList.add('hidden');
}

function presentContextMenu(itemsHtml, { x = 120, y = 120, title = '', sub = '', cover = '' } = {}) {
  const menu = els.contextMenu;
  if (!menu) return;
  const useSheet = isTouchViewport() || window.innerWidth <= 720;
  if (useSheet) {
    const headHtml = title
      ? `<div class="context-sheet-head">
          ${cover ? `<img class="context-sheet-cover" src="${escapeHtml(cover)}" alt="" />` : ''}
          <div class="context-sheet-meta">
            <div class="context-sheet-title">${escapeHtml(title)}</div>
            ${sub ? `<div class="context-sheet-sub">${escapeHtml(sub)}</div>` : ''}
          </div>
        </div>`
      : '';
    menu.innerHTML = `${headHtml}<div class="context-sheet-items">${itemsHtml}</div><button type="button" class="context-sheet-cancel" data-sheet-cancel="1">取消</button>`;
    menu.classList.add('is-sheet');
    menu.style.left = '';
    menu.style.top = '';
    menu.classList.remove('hidden');
    els.contextSheetBackdrop?.classList.remove('hidden');
    menu.querySelector('[data-sheet-cancel]')?.addEventListener('click', (e) => {
      e.stopPropagation();
      closeContextMenu();
    });
  } else {
    menu.classList.remove('is-sheet');
    els.contextSheetBackdrop?.classList.add('hidden');
    menu.innerHTML = itemsHtml;
    menu.classList.remove('hidden');
    const rect = menu.getBoundingClientRect();
    const left = Math.max(8, Math.min(x, window.innerWidth - rect.width - 8));
    const top = Math.max(8, Math.min(y, window.innerHeight - rect.height - 8));
    menu.style.left = `${left}px`;
    menu.style.top = `${top}px`;
  }
}

async function openLibraryAuditModal() {
  openModal(`
    <h3 style="margin:0 0 8px">异常曲目检测</h3>
    <p class="panel-desc" style="margin:0 0 12px">自动扫描疑似 30s/60s 试听片段、伪装扩展名假无损或无法解析时长的异常文件，支持一键原位重下修复。</p>
    <div id="libraryAuditBody" class="source-meta" style="padding:18px 4px">正在扫描曲库…</div>
  `);
  const bodyEl = $('libraryAuditBody');
  try {
    const res = await api.libraryAudit();
    const issues = res?.issues || [];
    if (!bodyEl) return;
    if (!issues.length) {
      bodyEl.innerHTML = `<div style="padding:16px 0;text-align:center;color:var(--text-secondary)">未发现疑似试听、假无损或残缺曲目，曲库状态非常健康。</div>`;
      return;
    }
    const c = res.counts || {};
    const summaryParts = [];
    if (c.suspected_trial) summaryParts.push(`疑似试听 ${c.suspected_trial} 首`);
    if (c.fake_lossless) summaryParts.push(`疑似假无损 ${c.fake_lossless} 首`);
    if (c.broken) summaryParts.push(`异常文件 ${c.broken} 首`);
    bodyEl.innerHTML = `
      <div style="display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;margin-bottom:12px">
        <div style="font-size:13px;color:var(--text-secondary)">共检出 <strong>${issues.length}</strong> 首异常曲目（${summaryParts.join(' · ')}）</div>
        <button type="button" class="btn btn-primary btn-sm" id="repairAllAuditBtn">一键全部重下修复 (${issues.length})</button>
      </div>
      <div style="max-height:52vh;overflow:auto;display:flex;flex-direction:column;gap:8px">
        ${issues.map((item, idx) => {
          const tr = item.track || {};
          const tagText = item.kind === 'suspected_trial' ? '疑似试听' : item.kind === 'fake_lossless' ? '假无损' : '异常';
          return `<div style="display:flex;align-items:center;justify-content:space-between;gap:10px;padding:8px 10px;border:1px solid var(--border-subtle,rgba(255,255,255,0.08));border-radius:10px">
            <div style="min-width:0">
              <div style="font-weight:600;font-size:13px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis">${escapeHtml(tr.title || '未知曲目')} <span class="track-trial-tag">${tagText}</span></div>
              <div style="font-size:12px;color:var(--text-secondary);margin-top:2px">${escapeHtml(tr.artist || '未知艺人')} · ${escapeHtml(item.reason || '')}</div>
            </div>
            <div style="display:flex;gap:6px;flex-shrink:0">
              <button type="button" class="btn btn-secondary btn-sm" data-audit-replace="${idx}">手动替换</button>
              <button type="button" class="btn btn-ghost btn-sm" data-audit-del="${idx}">删除</button>
            </div>
          </div>`;
        }).join('')}
      </div>
    `;
    $('repairAllAuditBtn')?.addEventListener('click', async () => {
      const btn = $('repairAllAuditBtn');
      if (btn) { btn.disabled = true; btn.textContent = '正在加入队列…'; }
      try {
        const rep = await api.repairLibraryAudit({});
        if (rep?.queued > 0) {
          showToast(`已将 ${rep.queued} 首异常曲目加入后台自动替换队列`, 'success');
          refreshDownloadJobs().catch(() => {});
          closeModal();
        } else {
          showToast('相关曲目已在后台队列中', 'info');
          if (btn) { btn.disabled = false; btn.textContent = `一键全部重下修复 (${issues.length})`; }
        }
      } catch (err) {
        showToast(`启动修复失败: ${err.message}`, 'error');
        if (btn) { btn.disabled = false; btn.textContent = `一键全部重下修复 (${issues.length})`; }
      }
    });
    bodyEl.querySelectorAll('[data-audit-replace]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const tr = issues[Number(btn.dataset.auditReplace)]?.track;
        if (!tr) return;
        closeModal();
        enterReplaceTrackSourceMode(tr);
      });
    });
    bodyEl.querySelectorAll('[data-audit-del]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const tr = issues[Number(btn.dataset.auditDel)]?.track;
        if (!tr) return;
        openDeleteTrackModal(tr, { onDeleted: () => openLibraryAuditModal() });
      });
    });
  } catch (err) {
    if (bodyEl) bodyEl.innerHTML = `<div class="source-meta" style="color:var(--danger)">扫描失败: ${escapeHtml(err.message)}</div>`;
  }
}

function rankDuplicateTrackQuality(tr) {
  if (!tr) return 0;
  const losslessScore = isLosslessSuffix(tr.suffix) ? 1000000 : 0;
  const brScore = (Number(tr.bitRate) || 0) * 100;
  const sizeScore = Math.min(99, Math.floor((Number(tr.size) || 0) / (1024 * 1024)));
  return losslessScore + brScore + sizeScore;
}

async function openDuplicatesModal() {
  openModal(`
    <h3 style="margin:0 0 8px">重复曲目检测与去重</h3>
    <p class="panel-desc" style="margin:0 0 14px">按艺人和歌名检出可能重复的曲目。自动清理会先比对音频指纹：仅当确认为同一条录音时，才删除媒体库中音质较低的副本；现场版、不同编曲或指纹无法确认的均会保留。</p>
    <div id="dupModalBody" class="dup-modal-body"><div class="source-meta" style="padding:16px 0">正在扫描曲库重复项…</div></div>
    <div class="modal-actions">
      <button type="button" class="btn btn-primary" id="modalCancelBtn">关闭</button>
    </div>
  `);
  $('modalCancelBtn')?.addEventListener('click', closeModal);
  const body = $('dupModalBody');
  try {
    const res = await api.duplicates();
    const groups = Array.isArray(res?.groups) ? res.groups : [];
    if (!body) return;
    if (!groups.length) {
      body.innerHTML = '<div class="empty-state" style="padding:24px 8px"><p style="margin:0">未发现重复曲目，曲库非常整洁！</p></div>';
      return;
    }
    const rankedGroups = groups.map((group) => {
      const sorted = [...group].sort((a, b) => rankDuplicateTrackQuality(b) - rankDuplicateTrackQuality(a));
      return { bestId: sorted[0]?.id || '', items: sorted };
    });
    body.innerHTML = `
      <div style="display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;margin-bottom:12px">
        <div style="font-size:13px;color:var(--text-secondary)">共检测到 <strong>${rankedGroups.length}</strong> 组重复曲目</div>
        ${isAdminUser() ? `<button type="button" class="btn btn-primary btn-sm" id="autoCleanDupsBtn">按指纹清理同一录音</button>` : ''}
      </div>
    ` + rankedGroups.map((rg, gIdx) => {
      const head = rg.items[0] || {};
      return `
        <div class="dup-group-card">
          <div class="dup-group-head">
            <div style="min-width:0">
              <strong>${escapeHtml(head.title || '未知歌曲')}</strong>
              <span class="source-meta" style="margin-left:6px">${escapeHtml(head.artist || '')} · ${rg.items.length} 个副本</span>
            </div>
            ${isAdminUser() && rg.items.length > 1 ? `<button type="button" class="btn btn-secondary btn-sm" data-dup-keep-best="${gIdx}" title="保留音质最高的版本，删除同组其余副本">仅保留最佳</button>` : ''}
          </div>
          <div class="dup-group-items">
            ${rg.items.map((tr) => {
              const isBest = tr.id === rg.bestId;
              return `
              <div class="dup-item-row">
                <div style="min-width:0;flex:1">
                  <div class="dup-item-path">
                    ${escapeHtml(tr.album || '单曲')} · ${escapeHtml(String(tr.suffix || '').toUpperCase() || 'AUDIO')}${tr.bitRate ? ` · ${tr.bitRate}kbps` : ''}${tr.size ? ` · ${formatMB(tr.size)}` : ''}${tr.duration ? ` · ${formatTime(tr.duration)}` : ''}
                    ${isBest ? `<span class="badge badge-ok" style="margin-left:6px">推荐保留</span>` : ''}
                  </div>
                  <div class="source-meta" style="font-size:12px;word-break:break-all">${escapeHtml(tr.location || tr.id)}</div>
                </div>
                <div style="display:flex;align-items:center;gap:6px;flex-shrink:0">
                  <button type="button" class="btn btn-secondary btn-sm" data-dup-play="${escapeHtml(tr.id)}" title="试听此副本">${icon('play', 12)} 试听</button>
                  <button type="button" class="btn btn-danger btn-sm" data-dup-del="${escapeHtml(tr.id)}">删除</button>
                </div>
              </div>`;
            }).join('')}
          </div>
        </div>
      `;
    }).join('');
    $('autoCleanDupsBtn')?.addEventListener('click', () => {
      openConfirmModal({
        title: '按音频指纹清理重复曲目',
        message: '系统将逐组比对音频指纹，仅当确认为同一条录音时，才删除媒体库中音质较低的文件。现场版、不同版本及指纹无法确认的曲目均会安全保留。确定开始？',
        confirmText: '开始指纹清理',
        danger: true,
        onConfirm: async () => {
          try {
            const out = await api.autoCleanDuplicates({ confirm: true, deleteFiles: true });
            showToast(out?.message || '已开始后台指纹核对与清理', 'info');
            openDuplicatesModal();
            const pollBtn = $('autoCleanDupsBtn');
            if (pollBtn) { pollBtn.disabled = true; pollBtn.textContent = '正在核对指纹…'; }
            for (let i = 0; i < 90; i += 1) {
              await new Promise((resolve) => setTimeout(resolve, 2000));
              const st = await api.maintenanceStatus();
              if (st && st.kind === 'duplicates' && !st.running) {
                showToast(st.message || '指纹清理完成', 'success');
                state.searchCache = null;
                state.localLibraryIndex = null;
                if ($('dupModalBody')) openDuplicatesModal();
                return;
              }
              const curBtn = $('autoCleanDupsBtn');
              if (curBtn && st?.message) curBtn.textContent = st.message.slice(0, 42);
            }
            showToast('核对仍在进行，可稍后重新打开查看结果', 'info');
          } catch (err) {
            showToast(`自动去重失败: ${err.message}`, 'error');
          }
        },
      });
    });
    body.querySelectorAll('[data-dup-play]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const trackId = btn.dataset.dupPlay;
        const found = groups.flat().find((t) => t.id === trackId);
        if (found) {
          player.playQueue([found], 0);
          showToast(`正在试听：${found.title} (${String(found.suffix || 'AUDIO').toUpperCase()})`, 'info');
        }
      });
    });
    body.querySelectorAll('[data-dup-keep-best]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const rg = rankedGroups[Number(btn.dataset.dupKeepBest)];
        if (!rg || rg.items.length <= 1) return;
        const best = rg.items[0];
        const toDelete = rg.items.slice(1);
        openConfirmModal({
          title: '仅保留音质最佳副本',
          message: `将保留「${best.title}」(${String(best.suffix || '').toUpperCase()}${best.bitRate ? ` · ${best.bitRate}kbps` : ''})，并永久删除其余 ${toDelete.length} 个低音质副本（含媒体文件）。确定继续？`,
          confirmText: `删除其余 ${toDelete.length} 个副本`,
          danger: true,
          onConfirm: async () => {
            let removed = 0;
            for (const tr of toDelete) {
              try {
                await api.deleteTrack(tr.id, true);
                removed += 1;
              } catch {}
            }
            state.searchCache = null;
            state.localLibraryIndex = null;
            showToast(`已保留最佳版本并删除 ${removed} 个重复副本`, 'success');
            openDuplicatesModal();
          },
        });
      });
    });
    body.querySelectorAll('[data-dup-del]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const trackId = btn.dataset.dupDel;
        const found = groups.flat().find((t) => t.id === trackId);
        if (found) openDeleteTrackModal(found, { onDeleted: () => openDuplicatesModal() });
      });
    });
  } catch (err) {
    if (body) body.innerHTML = `<div class="source-meta" style="color:var(--accent)">检测失败：${escapeHtml(err.message)}</div>`;
  }
}

function openEditTrackModal(track) {
  if (!track || !track.id) return;
  let pendingCoverFile = null;
  let previewObjectUrl = null;
  let coverUploading = false;

  const revokePreviewUrl = () => {
    if (previewObjectUrl) {
      try { URL.revokeObjectURL(previewObjectUrl); } catch {}
      previewObjectUrl = null;
    }
  };
  const formatCoverSize = (bytes) => {
    const b = Number(bytes) || 0;
    if (b < 1024) return `${b} B`;
    if (b < 1024 * 1024) return `${(b / 1024).toFixed(1)} KB`;
    return `${(b / (1024 * 1024)).toFixed(2)} MB`;
  };
  const currentCoverSrc = withCoverBust(api.coverUrl(track.id, 400));

  openModal(
    `
    <h3 style="margin:0 0 6px">编辑曲目信息</h3>
    <p class="panel-desc" style="margin:0 0 14px">修改的元数据与自定义封面会作为覆盖记录保存在数据库中，重新扫描曲库时不会被覆盖。</p>
    <form id="editTrackForm">
      <div class="form-grid" style="margin-bottom:12px">
        <div class="field">
          <label>歌曲名称</label>
          <input name="title" required value="${escapeHtml(track.title || '')}" />
        </div>
        <div class="field">
          <label>艺人</label>
          <input name="artist" value="${escapeHtml(track.artist || '')}" />
        </div>
        <div class="field">
          <label>专辑名称</label>
          <input name="album" value="${escapeHtml(track.album || '')}" />
        </div>
        <div class="field">
          <label>专辑艺人</label>
          <input name="albumArtist" value="${escapeHtml(track.albumArtist || '')}" placeholder="合辑可填 Various Artists" />
        </div>
        <div class="field">
          <label>流派</label>
          <input name="genre" value="${escapeHtml(track.genre || '')}" />
        </div>
        <div class="field">
          <label>年份</label>
          <input name="year" type="number" min="0" max="2100" value="${track.year || ''}" />
        </div>
        <div class="field">
          <label>音轨号</label>
          <input name="trackNumber" type="number" min="0" value="${track.trackNumber || ''}" />
        </div>
        <div class="field">
          <label>碟号</label>
          <input name="discNumber" type="number" min="0" value="${track.discNumber || ''}" />
        </div>
      </div>
      <div class="field" style="margin-bottom:12px">
        <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;margin-bottom:6px">
          <label style="margin:0">替换封面图片（JPEG / PNG / WebP，最大 8MB）</label>
          <button type="button" class="btn btn-secondary btn-sm" id="editTrackCoverPickerBtn">在线搜封面</button>
        </div>
        <div class="edit-cover-uploader">
          <img id="editTrackCoverPreviewImg" class="edit-cover-preview-thumb" src="${escapeHtml(currentCoverSrc)}" alt="封面预览" />
          <div class="edit-cover-preview-body">
            <div id="editTrackCoverMeta" class="edit-cover-meta">当前封面 · 可选择本地图片即时预览并上传</div>
            <div class="edit-cover-controls">
              <button type="button" class="btn btn-secondary btn-sm" id="editTrackCoverPickBtn">选择本地图片</button>
              <button type="button" class="btn btn-primary btn-sm hidden" id="editTrackCoverUploadBtn">立即上传封面</button>
              <button type="button" class="btn btn-ghost btn-sm hidden" id="editTrackCoverClearBtn">取消</button>
            </div>
          </div>
          <input type="file" id="editTrackCoverFile" accept="image/jpeg,image/png,image/webp" hidden />
        </div>
      </div>
      <div class="modal-actions" style="flex-wrap:wrap">
        <button type="button" class="btn btn-secondary" id="editTrackEnrichBtn" style="margin-right:auto">在线匹配元数据</button>
        <button type="button" class="btn btn-secondary" id="modalCancelBtn">取消</button>
        <button type="submit" class="btn btn-primary" id="editTrackSaveBtn">保存修改</button>
      </div>
    </form>
  `,
    { onClose: revokePreviewUrl }
  );

  const coverFileInput = $('editTrackCoverFile');
  const coverPreviewImg = $('editTrackCoverPreviewImg');
  const coverMetaEl = $('editTrackCoverMeta');
  const coverPickBtn = $('editTrackCoverPickBtn');
  const coverUploadBtn = $('editTrackCoverUploadBtn');
  const coverClearBtn = $('editTrackCoverClearBtn');

  const resetPendingCover = (newCoverUrl = null) => {
    pendingCoverFile = null;
    revokePreviewUrl();
    if (coverFileInput) coverFileInput.value = '';
    if (coverPreviewImg) {
      delete coverPreviewImg.dataset.fallbackApplied;
      coverPreviewImg.src = newCoverUrl || withCoverBust(api.coverUrl(track.id, 400));
    }
    if (coverMetaEl) {
      coverMetaEl.textContent = newCoverUrl
        ? '封面已更新 · 可继续编辑信息或直接关闭'
        : '当前封面 · 可选择本地图片即时预览并上传';
    }
    coverUploadBtn?.classList.add('hidden');
    coverClearBtn?.classList.add('hidden');
  };

  coverPickBtn?.addEventListener('click', () => {
    if (coverUploading) return;
    coverFileInput?.click();
  });

  coverFileInput?.addEventListener('change', (e) => {
    const file = e.target?.files?.[0] || null;
    if (!file) return;
    if (file.size > 8 * 1024 * 1024) {
      showToast('封面图片超过 8MB 限制，请压缩后重试', 'error');
      resetPendingCover();
      return;
    }
    revokePreviewUrl();
    pendingCoverFile = file;
    previewObjectUrl = URL.createObjectURL(file);
    if (coverPreviewImg) {
      delete coverPreviewImg.dataset.fallbackApplied;
      coverPreviewImg.src = previewObjectUrl;
    }
    if (coverMetaEl) {
      coverMetaEl.textContent = `待上传：${file.name || '本地图片'}（${formatCoverSize(file.size)}）`;
    }
    coverUploadBtn?.classList.remove('hidden');
    coverClearBtn?.classList.remove('hidden');
  });

  coverClearBtn?.addEventListener('click', () => {
    if (coverUploading) return;
    resetPendingCover();
  });

  coverUploadBtn?.addEventListener('click', async () => {
    if (!pendingCoverFile || coverUploading) return;
    coverUploading = true;
    if (coverUploadBtn) {
      coverUploadBtn.disabled = true;
      coverUploadBtn.textContent = '上传中…';
    }
    if (coverPickBtn) coverPickBtn.disabled = true;
    if (coverClearBtn) coverClearBtn.disabled = true;
    try {
      const res = await api.uploadTrackCover(track.id, pendingCoverFile);
      refreshTrackCoverInUI(track.id, res);
      resetPendingCover(withCoverBust(api.coverUrl(track.id, 400)));
      showToast('封面已更新', 'success');
    } catch (err) {
      showToast(`上传封面失败: ${err.message}`, 'error');
    } finally {
      coverUploading = false;
      if (coverUploadBtn) {
        coverUploadBtn.disabled = false;
        coverUploadBtn.textContent = '立即上传封面';
      }
      if (coverPickBtn) coverPickBtn.disabled = false;
      if (coverClearBtn) coverClearBtn.disabled = false;
    }
  });

  $('modalCancelBtn')?.addEventListener('click', closeModal);
  $('editTrackCoverPickerBtn')?.addEventListener('click', () => {
    revokePreviewUrl();
    openCoverPickerModal(track, {
      openModal,
      closeModal,
      toast: showToast,
      onUpdated: (res) => refreshTrackCoverInUI(track.id, res),
    });
  });
  $('editTrackEnrichBtn')?.addEventListener('click', async () => {
    const btn = $('editTrackEnrichBtn');
    const form = $('editTrackForm');
    if (!form) return;
    const title = String(form.elements.title?.value || '').trim();
    const artist = String(form.elements.artist?.value || '').trim();
    if (btn) { btn.disabled = true; btn.textContent = '匹配中…'; }
    try {
      const res = await api.enrichTrack(track.id, { title, artist, apply: false });
      const best = res?.best;
      if (!best) {
        showToast('未在线找到匹配的专辑信息', 'info');
      } else {
        if (best.album && !form.elements.album.value.trim()) form.elements.album.value = best.album;
        if (best.albumArtist && !form.elements.albumArtist.value.trim()) form.elements.albumArtist.value = best.albumArtist;
        if (best.genre && !form.elements.genre.value.trim()) form.elements.genre.value = best.genre;
        if (best.year && !form.elements.year.value.trim()) form.elements.year.value = String(best.year);
        if (best.trackNumber && !form.elements.trackNumber.value.trim()) form.elements.trackNumber.value = String(best.trackNumber);
        if (best.discNumber && !form.elements.discNumber.value.trim()) form.elements.discNumber.value = String(best.discNumber);
        showToast(`已填入匹配结果：${best.album || best.title}（置信度 ${Math.round((best.confidence || 0) * 100)}%），请确认后保存`, 'success');
      }
    } catch (err) {
      showToast(`在线匹配失败: ${err.message}`, 'error');
    } finally {
      if (btn) { btn.disabled = false; btn.textContent = '在线匹配元数据'; }
    }
  });
  $('editTrackForm')?.addEventListener('submit', async (e) => {
    e.preventDefault();
    const saveBtn = $('editTrackSaveBtn');
    if (saveBtn) { saveBtn.disabled = true; saveBtn.textContent = '保存中…'; }
    try {
      const fd = new FormData(e.target);
      const patch = {
        title: String(fd.get('title') || '').trim(),
        artist: String(fd.get('artist') || '').trim(),
        album: String(fd.get('album') || '').trim(),
        albumArtist: String(fd.get('albumArtist') || '').trim(),
        genre: String(fd.get('genre') || '').trim(),
      };
      const year = Number(fd.get('year'));
      if (Number.isFinite(year) && year > 0) patch.year = Math.round(year);
      const tn = Number(fd.get('trackNumber'));
      if (Number.isFinite(tn) && tn > 0) patch.trackNumber = Math.round(tn);
      const dn = Number(fd.get('discNumber'));
      if (Number.isFinite(dn) && dn > 0) patch.discNumber = Math.round(dn);

      await api.updateTrack(track.id, patch);
      const coverFile = pendingCoverFile || coverFileInput?.files?.[0];
      if (coverFile) {
        const res = await api.uploadTrackCover(track.id, coverFile);
        refreshTrackCoverInUI(track.id, res);
      }
      state.searchCache = null;
      closeModal();
      showToast('曲目信息已更新', 'success');
      if (['album', 'artist', 'playlist', 'tracks', 'home', 'search'].includes(state.view)) {
        navigate(state.view, state.params || {}, { replaceState: true });
      }
    } catch (err) {
      showToast(`保存失败: ${err.message}`, 'error');
      if (saveBtn) { saveBtn.disabled = false; saveBtn.textContent = '保存修改'; }
    }
  });
}

function enterReplaceTrackSourceMode(track, extra = {}) {
  if (!track || !track.id) return;
  state.replaceTarget = {
    track,
    playlistId: extra.playlistId || '',
    returnView: state.view,
    returnParams: { ...(state.params || {}) },
  };
  state.searchTab = 'online';
  state.searchCache = null;
  const q = `${track.title || ''} ${track.artist || ''}`.trim();
  navigate('search', { q });
}

function openEditMissingTrackModal(playlistId, track) {
  if (!playlistId || !track || !track.id) return;
  openModal(`
    <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;margin-bottom:8px">
      <h3 style="margin:0">编辑缺曲信息</h3>
      <button type="button" class="btn btn-secondary btn-sm" id="swapMissingTitleArtistBtn" title="互换歌曲名称与艺人">互换歌名与歌手</button>
    </div>
    <p class="panel-desc" style="margin:0 0 12px">修正歌名或艺人后，系统会自动重新匹配本地曲库；若仍缺失，可直接触发后台 LX 自动下载。</p>
    <form id="editMissingTrackForm" class="auth-form" style="gap:10px">
      <div class="field">
        <label for="editMissingTitle">歌曲名称</label>
        <input id="editMissingTitle" type="text" required value="${escapeHtml(track.title || '')}" placeholder="输入歌曲名称" />
      </div>
      <div class="field">
        <label for="editMissingArtist">艺人</label>
        <input id="editMissingArtist" type="text" value="${escapeHtml(track.artist || '')}" placeholder="输入艺人名称" />
      </div>
      <div class="field">
        <label for="editMissingAlbum">专辑</label>
        <input id="editMissingAlbum" type="text" value="${escapeHtml(track.album || '')}" placeholder="可选" />
      </div>
      <div class="modal-actions" style="margin-top:8px">
        <button type="button" class="btn btn-secondary" id="editMissingCancelBtn">取消</button>
        <button type="button" class="btn btn-secondary" id="saveMissingOnlyBtn">仅保存</button>
        <button type="submit" class="btn btn-primary" id="saveMissingBackfillBtn">保存并自动下载</button>
      </div>
    </form>
  `);
  const titleInput = $('editMissingTitle');
  const artistInput = $('editMissingArtist');
  const albumInput = $('editMissingAlbum');
  const saveOnlyBtn = $('saveMissingOnlyBtn');
  const saveBackfillBtn = $('saveMissingBackfillBtn');

  $('editMissingCancelBtn')?.addEventListener('click', closeModal);
  $('swapMissingTitleArtistBtn')?.addEventListener('click', () => {
    if (!titleInput || !artistInput) return;
    const tmp = titleInput.value;
    titleInput.value = artistInput.value;
    artistInput.value = tmp;
  });

  const submitMissing = async (autoBackfill) => {
    const title = (titleInput?.value || '').trim();
    const artist = (artistInput?.value || '').trim();
    const album = (albumInput?.value || '').trim();
    if (!title) {
      showToast('歌曲名称不能为空', 'error');
      titleInput?.focus();
      return;
    }
    if (saveOnlyBtn) saveOnlyBtn.disabled = true;
    if (saveBackfillBtn) saveBackfillBtn.disabled = true;
    const activeBtn = autoBackfill ? saveBackfillBtn : saveOnlyBtn;
    const prevText = activeBtn ? activeBtn.textContent : '';
    if (activeBtn) activeBtn.textContent = autoBackfill ? '保存并排队中…' : '保存中…';
    try {
      const payload = { title, artist, album, autoBackfill: Boolean(autoBackfill) };
      if (autoBackfill) {
        payload.quality = player.downloadQuality || 'flac';
      }
      const res = await api.updatePlaylistTrack(playlistId, track.id, payload);
      closeModal();
      if (res?.matchedLocal) {
        showToast('已自动匹配到曲库已有歌曲！', 'success');
      } else if ((res?.backfillQueued || 0) > 0) {
        showToast('已更新信息并加入后台 LX 自动下载', 'success');
      } else {
        showToast('已保存缺曲信息', 'success');
      }
      refreshSidebarPlaylists();
      renderPlaylistDetail(playlistId, { preserveScroll: true });
    } catch (err) {
      showToast(`保存失败: ${err.message}`, 'error');
      if (saveOnlyBtn) saveOnlyBtn.disabled = false;
      if (saveBackfillBtn) saveBackfillBtn.disabled = false;
      if (activeBtn) activeBtn.textContent = prevText;
    }
  };

  $('saveMissingOnlyBtn')?.addEventListener('click', () => submitMissing(false));
  $('editMissingTrackForm')?.addEventListener('submit', (e) => {
    e.preventDefault();
    submitMissing(true);
  });
}

function openLinkLocalTrackModal(playlistId, track) {
  if (!playlistId || !track || !track.id) return;
  openModal(`
    <h3 style="margin:0 0 6px">关联曲库已有歌曲</h3>
    <p class="panel-desc" style="margin:0 0 12px">为缺失曲目「<strong>${escapeHtml(track.title || '')}${track.artist ? ` - ${escapeHtml(track.artist)}` : ''}</strong>」选择本地曲库中的对应歌曲并原位关联。</p>
    <div style="display:flex;gap:8px;margin-bottom:12px">
      <input id="linkLocalQueryInput" type="search" value="${escapeHtml(track.title || '')}" placeholder="输入歌名、艺人或专辑搜索本地曲库…" style="flex:1;min-width:0" />
      <button type="button" class="btn btn-secondary btn-sm" id="linkLocalSearchBtn">搜索</button>
    </div>
    <div id="linkLocalResults" style="max-height:320px;overflow-y:auto;display:flex;flex-direction:column;gap:6px">
      <div class="source-meta" style="padding:12px 4px">正在搜索本地曲库…</div>
    </div>
    <div class="modal-actions" style="margin-top:14px">
      <button type="button" class="btn btn-secondary" id="linkLocalCloseBtn">关闭</button>
    </div>
  `);
  const inputEl = $('linkLocalQueryInput');
  const resultsEl = $('linkLocalResults');
  let searchSeq = 0;

  $('linkLocalCloseBtn')?.addEventListener('click', closeModal);

  const runSearch = async () => {
    const q = (inputEl?.value || '').trim();
    const seq = ++searchSeq;
    if (!q) {
      if (resultsEl) resultsEl.innerHTML = '<div class="source-meta" style="padding:12px 4px">请输入关键词搜索本地曲库</div>';
      return;
    }
    if (resultsEl) resultsEl.innerHTML = '<div class="source-meta" style="padding:12px 4px">正在搜索…</div>';
    try {
      const res = await api.search({ q, limit: 20 });
      if (seq !== searchSeq || !resultsEl) return;
      const list = (res?.tracks || []).filter((t) => t && t.id && !t.unavailable);
      if (!list.length) {
        resultsEl.innerHTML = `<div class="source-meta" style="padding:12px 4px">未在本地曲库中找到匹配「${escapeHtml(q)}」的歌曲</div>`;
        return;
      }
      resultsEl.innerHTML = list
        .map((t) => {
          const specs = [
            t.suffix ? String(t.suffix).toUpperCase() : '',
            t.duration ? formatTime(t.duration) : '',
          ].filter(Boolean).join(' · ');
          const sub = [t.artist || '未知艺人', t.album || ''].filter(Boolean).join(' · ');
          return `
            <div class="source-item" style="padding:8px 10px">
              <div class="source-main" style="min-width:0">
                <div class="source-name" style="font-size:13.5px">${escapeHtml(t.title || '未知歌曲')} ${specs ? `<span class="badge" style="margin-left:4px">${escapeHtml(specs)}</span>` : ''}</div>
                <div class="source-meta">${escapeHtml(sub)}</div>
              </div>
              <div class="source-actions">
                <button type="button" class="btn btn-primary btn-sm" data-link-track-id="${escapeHtml(t.id)}">关联</button>
              </div>
            </div>`;
        })
        .join('');
      resultsEl.querySelectorAll('[data-link-track-id]').forEach((btn) => {
        btn.addEventListener('click', async () => {
          const chosen = list.find((t) => t.id === btn.dataset.linkTrackId);
          if (!chosen) return;
          btn.disabled = true;
          btn.textContent = '关联中…';
          try {
            await api.updatePlaylistTrack(playlistId, track.id, { targetTrackId: chosen.id });
            closeModal();
            showToast(`已关联到曲库歌曲「${chosen.title}」`, 'success');
            refreshSidebarPlaylists();
            renderPlaylistDetail(playlistId, { preserveScroll: true });
          } catch (err) {
            showToast(`关联失败: ${err.message}`, 'error');
            btn.disabled = false;
            btn.textContent = '关联';
          }
        });
      });
    } catch (err) {
      if (seq !== searchSeq || !resultsEl) return;
      resultsEl.innerHTML = `<div class="source-meta" style="padding:12px 4px">搜索失败: ${escapeHtml(err.message)}</div>`;
    }
  };

  $('linkLocalSearchBtn')?.addEventListener('click', runSearch);
  inputEl?.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      runSearch();
    }
  });
  runSearch();
}

function openDeleteTrackModal(track, opts = {}) {
  if (!track || !track.id) return;
  openModal(`
    <h3 style="margin:0 0 8px">删除曲目</h3>
    <p style="margin:0 0 12px;color:var(--text-secondary);font-size:14px;line-height:1.5">确定要从曲库中移除「<strong>${escapeHtml(track.title)}</strong>」（${escapeHtml(track.artist || '未知艺人')}）吗？</p>
    <label class="downgrade-remember" style="margin-bottom:14px">
      <input type="checkbox" id="deleteTrackFileCheck" />
      <span>同时删除磁盘 / WebDAV 源文件（不可撤销）</span>
    </label>
    <div class="modal-actions">
      <button type="button" class="btn btn-secondary" id="modalCancelBtn">取消</button>
      <button type="button" class="btn btn-danger" id="confirmDeleteTrackBtn">确认删除</button>
    </div>
  `);
  $('modalCancelBtn')?.addEventListener('click', closeModal);
  $('confirmDeleteTrackBtn')?.addEventListener('click', async () => {
    const deleteFile = Boolean($('deleteTrackFileCheck')?.checked);
    const btn = $('confirmDeleteTrackBtn');
    if (btn) { btn.disabled = true; btn.textContent = '删除中…'; }
    try {
      await api.deleteTrack(track.id, deleteFile);
      state.searchCache = null;
      closeModal();
      showToast(deleteFile ? '已删除曲目及源文件' : '已从曲库移除曲目', 'success');
      if (typeof opts.onDeleted === 'function') {
        opts.onDeleted();
      } else if (['album', 'artist', 'playlist', 'tracks', 'home', 'search'].includes(state.view)) {
        navigate(state.view, state.params || {}, { replaceState: true });
      }
    } catch (err) {
      showToast(`删除失败: ${err.message}`, 'error');
      if (btn) { btn.disabled = false; btn.textContent = '确认删除'; }
    }
  });
}

async function identifyAndComplete(track) {
  if (!track?.id) return;
  showToast(`正在识别「${track.title || '这首歌'}」…`);
  const res = await api.identifyTrack(track.id);
  showToast(res?.message || '识别完成', 'success');
  if (res?.track) {
    state.searchCache = null;
    if (player.currentTrack()?.id === track.id) renderNowPlaying();
  }
}

async function measureTrackReplayGain(track) {
  if (!track?.id) return;
  showToast(`正在测量「${track.title || '这首歌'}」的响度，不改音轨…`);
  const res = await api.replayGainTrack(track.id);
  const gain = Number(res?.replayGainTrack);
  if (Number.isFinite(gain)) {
    track.replayGainTrack = gain;
    if (Array.isArray(player.queue)) {
      player.queue.forEach((qTrack) => {
        if (qTrack && qTrack.id === track.id) {
          qTrack.replayGainTrack = gain;
        }
      });
    }
    const cur = player.currentTrack();
    if (cur && cur.id === track.id) {
      cur.replayGainTrack = gain;
      player.ensureAudioGraph?.(cur);
      player.applyReplayGain?.(player.activeDeckIdx, cur);
      renderNowPlaying();
    }
  }
  showToast(res?.message || '响度已写入', 'success');
}

function normalizeUpgradeSafety(raw) {
  const src = raw && typeof raw === 'object' ? raw : {};
  return {
    fingerprintGate: src.fingerprintGate !== false,
    spectralGate: src.spectralGate !== false,
    defectGate: src.defectGate !== false,
    backupEnabled: src.backupEnabled !== false,
    backupRetentionDays: Math.max(1, Number(src.backupRetentionDays) || 14),
    backupMaxMB: Math.max(64, Number(src.backupMaxMB) || 2048),
  };
}

function buildUpgradeRetentionOptionsHtml(currentDays) {
  const presets = [7, 14, 30];
  const cur = Math.max(1, Number(currentDays) || 14);
  const vals = presets.includes(cur) ? presets : [...presets, cur].sort((a, b) => a - b);
  return vals.map((d) => `<option value="${d}" ${d === cur ? 'selected' : ''}>${d} 天</option>`).join('');
}

function buildUpgradeMaxMBOptionsHtml(currentMB) {
  const presets = [
    { mb: 512, label: '512 MB' },
    { mb: 1024, label: '1 GB' },
    { mb: 2048, label: '2 GB' },
    { mb: 5120, label: '5 GB' },
  ];
  const cur = Math.max(64, Number(currentMB) || 2048);
  const list = presets.some((p) => p.mb === cur)
    ? presets
    : [...presets, { mb: cur, label: cur >= 1024 ? `${(cur / 1024).toFixed(cur % 1024 === 0 ? 0 : 1)} GB` : `${cur} MB` }].sort((a, b) => a.mb - b.mb);
  return list.map((p) => `<option value="${p.mb}" ${p.mb === cur ? 'selected' : ''}>${p.label}</option>`).join('');
}

function formatByteCapacity(bytes) {
  const n = Math.max(0, Number(bytes) || 0);
  const gb = n / (1024 * 1024 * 1024);
  if (gb >= 1) {
    return `${gb % 1 === 0 ? gb.toFixed(0) : gb.toFixed(1)} GB`;
  }
  return `${Math.round(n / (1024 * 1024))} MB`;
}

function formatUpgradeBackupFormat(suffix, bitRate) {
  const s = String(suffix || '').trim().toUpperCase();
  const br = Number(bitRate) || 0;
  if (s && br > 0) return `${s} ${br}k`;
  if (s) return s;
  if (br > 0) return `${br}k`;
  return '';
}

function formatUpgradeBackupNote(b) {
  if (!b) return '';
  if (b.qualityNote) return String(b.qualityNote).trim();
  const parts = [];
  if (Number(b.cutoffHz) > 0) parts.push(`${(Number(b.cutoffHz) / 1000).toFixed(1)} kHz`);
  if (Number(b.fingerprintSim) > 0) {
    const sim = Number(b.fingerprintSim) <= 1 ? Math.round(Number(b.fingerprintSim) * 100) : Math.round(Number(b.fingerprintSim));
    parts.push(`声纹 ${sim}%`);
  }
  if (b.reason) parts.push(String(b.reason).trim());
  return parts.join(' · ');
}

function formatUpgradeBackupTimestamp(iso) {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return String(iso);
  const pad = (n) => String(n).padStart(2, '0');
  const now = new Date();
  const sameYear = d.getFullYear() === now.getFullYear();
  return `${sameYear ? '' : `${d.getFullYear()}-`}${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function syncUpgradeBackupsMap(res) {
  state.upgradeBackupsData = res || null;
  const nextMap = new Map();
  const list = Array.isArray(res?.backups) ? res.backups : [];
  for (const b of list) {
    if (!b || b.restored || !b.trackId) continue;
    const prev = nextMap.get(b.trackId);
    if (!prev || String(b.createdAt || '') > String(prev.createdAt || '')) {
      nextMap.set(b.trackId, b);
    }
  }
  state.upgradeBackupsByTrack = nextMap;
}

async function refreshUpgradeBackupsCache(limit = 50) {
  if (state.isOffline || !isAdminUser()) return;
  try {
    const res = await api.getUpgradeBackups(limit);
    syncUpgradeBackupsMap(res);
  } catch {
    // Ignore silently when offline or backend endpoint unavailable
  }
}

function applyTrackAudioLockLocally(trackId, locked) {
  if (!trackId) return;
  const flag = Boolean(locked);
  const patchList = (list) => {
    if (!Array.isArray(list)) return;
    for (const item of list) {
      if (item && item.id === trackId) item.audioLocked = flag;
    }
  };
  patchList(state.currentTrackList);
  patchList(state.tracksCache);
  patchList(player.queue);
  const cur = player.currentTrack();
  if (cur && cur.id === trackId) cur.audioLocked = flag;
  state.searchCache = null;
  api.invalidateCache?.();

  document.querySelectorAll(`.track-row[data-track-id="${CSS.escape(trackId)}"] .track-title-row`).forEach((titleRow) => {
    const existing = titleRow.querySelector('.track-lock-tag');
    if (flag && !existing) {
      const span = document.createElement('span');
      span.className = 'track-lock-tag';
      span.title = '已锁定音源（一键升级将跳过）';
      span.setAttribute('aria-label', '已锁定音源');
      span.innerHTML = icon('lock', 11);
      const anchor = titleRow.querySelector('.track-lossless-tag') || titleRow.querySelector('.track-title');
      if (anchor) anchor.insertAdjacentElement('afterend', span);
      else titleRow.appendChild(span);
    } else if (!flag && existing) {
      existing.remove();
    }
  });
}

function confirmAndRestoreUpgradeBackup(backup, opts = {}) {
  if (!backup || !backup.id) return;
  const oldLabel = formatUpgradeBackupFormat(backup.oldSuffix, backup.oldBitRate) || '原版音频';
  openConfirmModal({
    title: '撤回无损升级',
    message: `确定将「${backup.title || '该曲目'}」恢复为升级前的原版（${oldLabel}）吗？恢复后将自动锁定此曲音源，避免后续一键升级再次覆盖。`,
    confirmText: '确认撤回恢复',
    onConfirm: async () => {
      try {
        const res = await api.restoreUpgradeBackup(backup.id, true);
        api.invalidateCache?.();
        state.searchCache = null;
        state.localLibraryIndex = null;
        if (res?.track && res.track.id) {
          const restoredTrack = { ...res.track, audioLocked: Boolean(res.audioLocked ?? res.track.audioLocked ?? true) };
          for (let i = 0; i < player.queue.length; i += 1) {
            if (player.queue[i]?.id === restoredTrack.id || player.queue[i]?.id === backup.trackId) {
              player.queue[i] = { ...player.queue[i], ...restoredTrack };
            }
          }
          const cur = player.currentTrack();
          if (cur && (cur.id === restoredTrack.id || cur.id === backup.trackId)) {
            Object.assign(cur, restoredTrack);
            syncQualityBadge();
            renderNowPlaying();
            if (state.stageOpen) renderStage();
          }
        }
        await refreshUpgradeBackupsCache().catch(() => {});
        showToast(res?.message || `已将「${backup.title || '该曲目'}」恢复为原版 ${oldLabel} 并锁定音源`, 'success');
        if (typeof opts.onRestored === 'function') {
          opts.onRestored(res);
        } else if (state.view === 'playlist' && state.params?.id) {
          renderPlaylistDetail(state.params.id, { preserveScroll: true });
        } else if (['album', 'artist', 'tracks', 'search', 'home'].includes(state.view)) {
          navigate(state.view, state.params || {}, { replaceState: true, preserveScroll: true });
        } else if (state.view === 'settings' && typeof state._refreshSettingsBackups === 'function') {
          state._refreshSettingsBackups();
        }
      } catch (err) {
        showToast(`撤回恢复失败: ${err.message}`, 'error');
      }
    },
  });
}

async function openAudioQualityModal(track) {
  if (!track || !track.id) return;
  const specHead = formatUpgradeBackupFormat(track.suffix, track.bitRate);
  openModal(`
    <div class="aq-modal-head">
      <div style="min-width:0">
        <h3 style="margin:0 0 4px">音频质检报告</h3>
        <div class="source-meta aq-modal-sub">${escapeHtml(track.title || '未知歌曲')}${track.artist ? ` · ${escapeHtml(track.artist)}` : ''}${specHead ? ` · ${escapeHtml(specHead)}` : ''}</div>
      </div>
    </div>
    <div id="audioQualityModalBody" class="aq-modal-body">
      <div class="aq-loading-box">
        <span class="scan-pulse-dot" aria-hidden="true"></span>
        <span>正在分析频谱高频截止、综合响度与削波相位，请稍候…</span>
      </div>
    </div>
    <div class="modal-actions" id="audioQualityModalActions" style="margin-top:16px">
      <button type="button" class="btn btn-secondary" id="aqCloseBtn">关闭</button>
    </div>
  `);
  $('aqCloseBtn')?.addEventListener('click', closeModal);

  const runInspect = async () => {
    const bodyEl = $('audioQualityModalBody');
    const actionsEl = $('audioQualityModalActions');
    if (!bodyEl) return;
    bodyEl.innerHTML = `
      <div class="aq-loading-box">
        <span class="scan-pulse-dot" aria-hidden="true"></span>
        <span>正在分析频谱高频截止、综合响度与削波相位，请稍候…</span>
      </div>`;
    try {
      const res = await api.analyzeTrackQuality(track.id);
      if (!bodyEl.isConnected) return;
      const r = res?.report || {};
      const verdict = String(r.verdict || 'good').toLowerCase();
      const verdictMeta = verdict === 'reject'
        ? { cls: 'is-reject', dot: '🔴', label: '异常' }
        : verdict === 'warn'
          ? { cls: 'is-warn', dot: '🟡', label: '注意' }
          : { cls: 'is-good', dot: '🟢', label: '正常' };
      const cutoffText = Number(r.cutoffHz) > 0 ? `${(Number(r.cutoffHz) / 1000).toFixed(1)} kHz` : '—';
      const lufsText = Number.isFinite(Number(r.integratedLufs)) ? `${Number(r.integratedLufs).toFixed(1)} LUFS` : '—';
      const lraText = Number.isFinite(Number(r.lra)) ? `${Number(r.lra).toFixed(1)} LU` : '—';
      const truePeakText = Number.isFinite(Number(r.truePeakDbfs))
        ? `${Number(r.truePeakDbfs).toFixed(1)} dBTP`
        : (Number.isFinite(Number(r.peakDbfs)) ? `${Number(r.peakDbfs).toFixed(1)} dBFS` : '—');
      const peakSub = Number.isFinite(Number(r.peakDbfs)) && Number.isFinite(Number(r.truePeakDbfs))
        ? `峰值 ${Number(r.peakDbfs).toFixed(1)} dBFS`
        : '';
      const clipRatio = Number(r.clippingRatio);
      const clipText = Number.isFinite(clipRatio) ? `${(clipRatio * 100).toFixed(clipRatio > 0 && clipRatio < 0.0001 ? 4 : 2)}%` : '—';
      const lrVal = Number(r.lrCorrelation);
      const lrText = Number.isFinite(lrVal) ? `${lrVal >= 0 ? '+' : ''}${lrVal.toFixed(2)}` : '—';
      const lrHint = r.phaseInverted ? '反相异常' : (Number.isFinite(lrVal) ? (lrVal < 0 ? '偏反相' : '同相正常') : '');

      const flags = [];
      if (r.suspectFakeLossless) flags.push('<span class="badge badge-danger">疑似假无损</span>');
      if (r.severeClipping) flags.push('<span class="badge badge-danger">严重削波</span>');
      if (r.phaseInverted) flags.push('<span class="badge badge-danger">声道反相</span>');

      const techParts = [];
      if (res?.suffix) techParts.push(String(res.suffix).toUpperCase());
      if (Number(res?.bitRate) > 0) techParts.push(`${Number(res.bitRate)} kbps`);
      if (Number(r.sampleRate) > 0) techParts.push(`${(Number(r.sampleRate) / 1000).toFixed(r.sampleRate % 1000 === 0 ? 0 : 1)} kHz`);
      if (Number(r.channels) > 0) techParts.push(`${Number(r.channels)} 声道`);
      if (Number(r.durationSec) > 0) techParts.push(formatTime(r.durationSec));

      bodyEl.innerHTML = `
        <div class="aq-verdict-banner ${verdictMeta.cls}">
          <div class="aq-verdict-top">
            <span class="aq-verdict-pill">${verdictMeta.dot} ${verdictMeta.label}</span>
            ${flags.length ? `<div class="aq-flag-row">${flags.join('')}</div>` : ''}
          </div>
          ${r.summary ? `<div class="aq-verdict-summary">${escapeHtml(r.summary)}</div>` : ''}
        </div>
        <div class="aq-metrics-grid">
          <div class="aq-metric-card ${r.suspectFakeLossless ? 'is-alert' : ''}">
            <div class="aq-metric-label">频谱有效高频</div>
            <div class="aq-metric-value">${escapeHtml(cutoffText)}</div>
          </div>
          <div class="aq-metric-card">
            <div class="aq-metric-label">综合响度</div>
            <div class="aq-metric-value">${escapeHtml(lufsText)}</div>
          </div>
          <div class="aq-metric-card">
            <div class="aq-metric-label">动态范围 (LRA)</div>
            <div class="aq-metric-value">${escapeHtml(lraText)}</div>
          </div>
          <div class="aq-metric-card">
            <div class="aq-metric-label">真实峰值</div>
            <div class="aq-metric-value">${escapeHtml(truePeakText)}</div>
            ${peakSub ? `<div class="aq-metric-sub">${escapeHtml(peakSub)}</div>` : ''}
          </div>
          <div class="aq-metric-card ${r.severeClipping ? 'is-alert' : ''}">
            <div class="aq-metric-label">削波比例</div>
            <div class="aq-metric-value">${escapeHtml(clipText)}</div>
          </div>
          <div class="aq-metric-card ${r.phaseInverted ? 'is-alert' : ''}">
            <div class="aq-metric-label">声道相关性</div>
            <div class="aq-metric-value">${escapeHtml(lrText)}</div>
            ${lrHint ? `<div class="aq-metric-sub">${escapeHtml(lrHint)}</div>` : ''}
          </div>
        </div>
        ${techParts.length ? `<div class="source-meta aq-tech-foot">${escapeHtml(techParts.join(' · '))}</div>` : ''}
      `;

      if (actionsEl && actionsEl.isConnected) {
        const backup = state.upgradeBackupsByTrack?.get(track.id) || null;
        const canRestore = Boolean(isAdminUser() && backup && !backup.restored);
        const canReplace = Boolean(isAdminUser() && (verdict === 'warn' || verdict === 'reject'));
        actionsEl.innerHTML = `
          ${canRestore ? `<button type="button" class="btn btn-secondary" id="aqRestoreBtn">${icon('undo', 14)} 撤回升级</button>` : ''}
          ${canReplace ? `<button type="button" class="btn btn-secondary" id="aqReplaceBtn">更换音源</button>` : ''}
          <button type="button" class="btn btn-primary" id="aqCloseBtn">关闭</button>
        `;
        $('aqCloseBtn')?.addEventListener('click', closeModal);
        $('aqReplaceBtn')?.addEventListener('click', () => {
          closeModal();
          enterReplaceTrackSourceMode(track);
        });
        $('aqRestoreBtn')?.addEventListener('click', () => {
          closeModal();
          confirmAndRestoreUpgradeBackup(backup);
        });
      }
    } catch (err) {
      if (!bodyEl.isConnected) return;
      const isAuthErr = err?.status === 401;
      const msg = isAuthErr
        ? '当前登录会话已过期或未授权，请重新登录后重试音频质检。'
        : (err?.message || '音频质检失败，请稍后重试');
      bodyEl.innerHTML = `<div class="aq-error-box">${escapeHtml(msg)}</div>`;
      if (actionsEl && actionsEl.isConnected) {
        actionsEl.innerHTML = `
          ${!isAuthErr ? '<button type="button" class="btn btn-secondary" id="aqRetryBtn">重试</button>' : ''}
          <button type="button" class="btn btn-primary" id="aqCloseBtn">关闭</button>
        `;
        $('aqCloseBtn')?.addEventListener('click', closeModal);
        $('aqRetryBtn')?.addEventListener('click', runInspect);
      }
    }
  };

  runInspect();
}

function openTrackContextMenu(track, tracks, idx, x, y, opts = {}) {
  if (!els.contextMenu || !track) return;
  const isStarred = state.starredIds.has(track.id) || Boolean(track.starred);
  const isCached = offline.isCached(track.id);
  const unavailable = Boolean(track.unavailable);
  const canManageTrack = isAdminUser() && !unavailable && track.sourceType !== 'lx';
  const canManageMissing = unavailable && Boolean(opts.playlistId) && isAdminUser();
  const isAudioLocked = Boolean(track.audioLocked);
  const trackBackup = canManageTrack ? (state.upgradeBackupsByTrack?.get(track.id) || null) : null;
  const backupOrigLabel = trackBackup && !trackBackup.restored
    ? (formatUpgradeBackupFormat(trackBackup.oldSuffix, trackBackup.oldBitRate) || '原版')
    : '';
  const itemsHtml = `
    ${unavailable ? `${canManageMissing ? `<button class="context-menu-item" data-cm="auto-backfill" type="button">${icon('download', 14)} 自动下载此曲</button>` : ''}
    <button class="context-menu-item" data-cm="refind" type="button">${icon('search', 14)} 在线重寻匹配</button>
    ${canManageMissing ? `<button class="context-menu-item" data-cm="edit-missing" type="button">${icon('edit', 14)} 编辑缺曲信息…</button>
    <button class="context-menu-item" data-cm="link-local" type="button">${icon('music', 14)} 关联曲库已有歌曲…</button>` : ''}` : `
    <button class="context-menu-item" data-cm="play" type="button">${icon('play', 14)} 立即播放</button>
    <button class="context-menu-item" data-cm="play-next" type="button">${icon('playNext', 14)} 下一首播放</button>
    <button class="context-menu-item" data-cm="add-queue" type="button">${icon('queue', 14)} 加入待播队列</button>
    ${track.sourceType !== 'lx' ? `<button class="context-menu-item" data-cm="similar-radio" type="button">${icon('radio', 14)} 播放相似电台</button>` : ''}`}
    <div class="context-menu-sep"></div>
    ${!unavailable && track.albumId ? `<button class="context-menu-item" data-cm="goto-album" type="button">${icon('album', 14)} 前往专辑</button>` : ''}
    ${!unavailable && track.artistId ? `<button class="context-menu-item" data-cm="goto-artist" type="button">${icon('artist', 14)} 前往艺人</button>` : ''}
    <button class="context-menu-item" data-cm="add-pl" type="button">${icon('plus', 14)} 添加到播放列表…</button>
    <button class="context-menu-item" data-cm="star" type="button">${icon(isStarred ? 'heartFill' : 'heart', 14)} ${isStarred ? '取消收藏' : '收藏歌曲'}</button>
    ${!unavailable ? `
    <button class="context-menu-item" data-cm="cache" type="button">${isCached ? `${icon('close', 14)} 移除离线缓存` : `${icon('cache', 14)} 离线缓存（${escapeHtml(shortUnifiedQuality(offline.getCacheQuality()))}）`}</button>
    <button class="context-menu-item" data-cm="download" type="button">${icon('download', 14)} ${track.sourceType === 'lx' ? `下载在线音频（${escapeHtml(shortUnifiedQuality(player.downloadQuality))}）` : '下载原文件'}</button>` : ''}
    ${canManageTrack ? `<div class="context-menu-sep"></div>
    <button class="context-menu-item" data-cm="analyze-quality" type="button">${icon('waveform', 14)} 音频质检</button>
    <button class="context-menu-item" data-cm="toggle-audio-lock" type="button">${icon(isAudioLocked ? 'unlock' : 'lock', 14)} ${isAudioLocked ? '取消锁定音源' : '锁定音源'}</button>
    ${backupOrigLabel ? `<button class="context-menu-item" data-cm="restore-upgrade-backup" type="button">${icon('undo', 14)} 撤回升级（恢复为原版 ${escapeHtml(backupOrigLabel)}）</button>` : ''}
    <button class="context-menu-item" data-cm="identify" type="button">${icon('search', 14)} 识别并补全</button>
    <button class="context-menu-item" data-cm="replaygain" type="button">${icon('music', 14)} 测量响度</button>
    <button class="context-menu-item" data-cm="replace-source" type="button">${icon('search', 14)} 更换音源（替换文件）</button>
    <button class="context-menu-item" data-cm="pick-cover" type="button">${icon('album', 14)} 在线换封面…</button>
    <button class="context-menu-item" data-cm="edit-track" type="button">${icon('edit', 14)} 编辑曲目信息…</button>
    <button class="context-menu-item danger" data-cm="delete-track" type="button">${icon('trash', 14)} 删除曲目…</button>` : ''}
    ${opts.playlistId ? `<div class="context-menu-sep"></div><button class="context-menu-item danger" data-cm="remove-pl" type="button">${icon('minus', 14)} 移出当前歌单</button>` : ''}
  `;
  presentContextMenu(itemsHtml, {
    x,
    y,
    title: track.title || '未知歌曲',
    sub: `${track.artist || '未知艺人'}${track.album ? ` · ${track.album}` : ''}`,
    cover: track.cover || (unavailable ? '' : api.coverUrl(track.id, 128)),
  });

  els.contextMenu.querySelectorAll('[data-cm]').forEach((btn) => {
    btn.addEventListener('click', async (e) => {
      e.stopPropagation();
      const action = btn.dataset.cm;
      closeContextMenu();
      try {
        if (action === 'auto-backfill' && opts.playlistId) {
          const bf = await api.backfillPlaylist(opts.playlistId, {
            quality: 'flac',
            trackIds: [track.id],
            includeLosslessUpgrade: false,
          });
          if (bf.queued > 0) {
            showToast(`已将「${track.title}」加入后台自动下载队列`, 'success');
            refreshDownloadJobs().catch(() => {});
          } else {
            showToast(`「${track.title}」已在后台队列中`, 'info');
          }
          if (state.view === 'playlist' && state.params?.id === opts.playlistId) {
            renderPlaylistDetail(opts.playlistId, { preserveScroll: true });
          }
        } else if (action === 'refind') {
          if (opts.playlistId && isAdminUser()) {
            enterReplaceTrackSourceMode(track, { playlistId: opts.playlistId });
          } else {
            navigate('search', { q: `${track.artist || ''} ${track.title || ''}`.trim() });
          }
        } else if (action === 'edit-missing' && opts.playlistId) {
          openEditMissingTrackModal(opts.playlistId, track);
        } else if (action === 'link-local' && opts.playlistId) {
          openLinkLocalTrackModal(opts.playlistId, track);
        } else if (action === 'play') {
          const playable = tracks.filter((t) => !t.unavailable);
          const playIdx = playable.findIndex((t) => t.id === track.id);
          if (playIdx >= 0) {
            const hadQueue = player.queue.length > 0;
            player.playQueue(playable, playIdx);
            if (hadQueue && player.canUndoQueueChange()) {
              showQueueUndoToast('已切换播放队列');
            }
          }
        } else if (action === 'play-next') {
          player.playNext(track);
          showToast(`已将「${track.title}」插队到下一首`, 'success');
        } else if (action === 'add-queue') {
          player.addToQueue(track);
          showToast(`已将「${track.title}」加入待播队列`, 'success');
        } else if (action === 'similar-radio') {
          await startSimilarRadio(track);
        } else if (action === 'goto-album' && track.albumId) {
          navigate('album', { id: track.albumId });
        } else if (action === 'goto-artist' && track.artistId) {
          navigate('artist', { id: track.artistId });
        } else if (action === 'add-pl') {
          openAddToPlaylistModal(track.id, track);
        } else if (action === 'use-cover-only') {
          const target = state.replaceTarget?.track;
          if (target && hit.cover) {
            await api.setTrackCoverUrl(target.id, { url: hit.cover, applyToAlbum: false });
            refreshTrackCoverInUI(target.id);
            showToast(`已为「${target.title}」更换封面`, 'success');
          }
        } else if (action === 'star') {
          await toggleStarTrack(track.id, track);
        } else if (action === 'cache') {
          if (offline.isCached(track.id)) {
            await offline.removeTrack(track.id);
            showToast('已移除离线缓存');
          } else {
            const cacheQ = offline.getCacheQuality();
            await offline.cacheTrack(track, cacheQ);
            showToast(`已按 ${formatUnifiedQuality(cacheQ)} 离线缓存「${track.title}」`, 'success');
          }
          syncQualityBadge();
          syncOfflineUI();
          renderNowPlaying();
        } else if (action === 'download') {
          triggerTrackDownload(track);
        } else if (action === 'analyze-quality') {
          openAudioQualityModal(track);
        } else if (action === 'toggle-audio-lock') {
          const nextLocked = !Boolean(track.audioLocked);
          const res = await api.setTrackAudioLock(track.id, nextLocked);
          const locked = Boolean(res?.audioLocked ?? nextLocked);
          track.audioLocked = locked;
          applyTrackAudioLockLocally(track.id, locked);
          showToast(locked ? `已锁定「${track.title}」音源（一键升级将跳过）` : `已取消锁定「${track.title}」音源`, 'success');
        } else if (action === 'restore-upgrade-backup' && trackBackup) {
          confirmAndRestoreUpgradeBackup(trackBackup);
        } else if (action === 'identify') {
          await identifyAndComplete(track);
        } else if (action === 'replaygain') {
          await measureTrackReplayGain(track);
        } else if (action === 'replace-source') {
          enterReplaceTrackSourceMode(track);
        } else if (action === 'pick-cover') {
          openCoverPickerModal(track, {
            openModal,
            closeModal,
            toast: showToast,
            onUpdated: (res) => refreshTrackCoverInUI(track.id, res),
          });
        } else if (action === 'edit-track') {
          openEditTrackModal(track);
        } else if (action === 'delete-track') {
          openDeleteTrackModal(track);
        } else if (action === 'remove-pl' && opts.playlistId) {
          await api.removeTrackFromPlaylist(opts.playlistId, track.id);
          showToast('已从歌单移除');
          refreshSidebarPlaylists();
          renderPlaylistDetail(opts.playlistId, { preserveScroll: true });
        }
      } catch (err) {
        showToast(`操作失败: ${err.message}`, 'error');
      }
    });
  });
}

function openLxContextMenu(hit, event, helpers = {}) {
  if (!els.contextMenu || !hit) return;
  const trackId = `lx:${hit.token}`;
  const isStarred = isTrackStarredByIdOrMeta(trackId, hit);
  const canUseCoverOnly = Boolean(state.replaceTarget?.track && hit.cover);
  const itemsHtml = `
    <button class="context-menu-item" data-lx-cm="play-next" type="button">${icon('playNext', 14)} 下一首播放</button>
    <button class="context-menu-item" data-lx-cm="add-queue" type="button">${icon('queue', 14)} 加入待播队列</button>
    ${canUseCoverOnly ? `<div class="context-menu-sep"></div>
    <button class="context-menu-item" data-lx-cm="use-cover-only" type="button">${icon('album', 14)} 仅采用此封面</button>` : ''}
    <div class="context-menu-sep"></div>
    <button class="context-menu-item" data-lx-cm="star" type="button">${icon(isStarred ? 'heartFill' : 'heart', 14)} ${isStarred ? '取消收藏' : '收藏歌曲'}</button>
    <button class="context-menu-item" data-lx-cm="add-pl" type="button">${icon('plus', 14)} 添加到播放列表…</button>
  `;
  const anchorX = event?.clientX ?? (event?.currentTarget?.getBoundingClientRect?.().right - 180) ?? 120;
  const anchorY = event?.clientY ?? (event?.currentTarget?.getBoundingClientRect?.().bottom + 6) ?? 120;
  presentContextMenu(itemsHtml, {
    x: anchorX,
    y: anchorY,
    title: hit.name || '未知歌曲',
    sub: `${hit.singer || '未知艺人'}${hit.albumName ? ` · ${hit.albumName}` : ''}`,
    cover: hit.cover || '',
  });

  els.contextMenu.querySelectorAll('[data-lx-cm]').forEach((btn) => {
    btn.addEventListener('click', async (e) => {
      e.stopPropagation();
      const action = btn.dataset.lxCm;
      closeContextMenu();
      try {
        if (action === 'play-next') {
          const r = await helpers.resolveForAction?.('加入下一首');
          if (!r) return;
          const tr = lxHitToTrack(hit, r);
          player.playNext(tr);
          showToast(`已将「${tr.title}」插队到下一首`, 'success');
        } else if (action === 'add-queue') {
          const r = await helpers.resolveForAction?.('加入队列');
          if (!r) return;
          const tr = lxHitToTrack(hit, r);
          player.addToQueue(tr);
          showToast(`已将「${tr.title}」加入待播队列`, 'success');
        } else if (action === 'use-cover-only') {
          const target = state.replaceTarget?.track;
          if (target && hit.cover) {
            await api.setTrackCoverUrl(target.id, { url: hit.cover, applyToAlbum: false });
            refreshTrackCoverInUI(target.id);
            showToast(`已为「${target.title}」更换封面`, 'success');
          }
        } else if (action === 'star') {
          const tr = lxHitToTrack(hit);
          await toggleStarTrack(tr.id, tr);
        } else if (action === 'add-pl') {
          const tr = lxHitToTrack(hit);
          openAddToPlaylistModal(tr.id, tr);
        }
      } catch (err) {
        showToast(`操作失败: ${err.message}`, 'error');
      }
    });
  });
}

function bindAlbumCards() {
  els.viewContainer.querySelectorAll('.album-card[data-album-id]').forEach((card) => {
    card.addEventListener('click', (e) => {
      if (e.target.closest('[data-play-album]')) return;
      navigate('album', { id: card.dataset.albumId });
    });
  });
  els.viewContainer.querySelectorAll('[data-play-album]').forEach((btn) => {
    btn.addEventListener('click', async (e) => {
      e.stopPropagation();
      const res = await api.album(btn.dataset.playAlbum);
      if (res.tracks?.length) player.playQueue(res.tracks, 0);
    });
  });
}

function isTouchViewport() {
  return window.matchMedia('(pointer: coarse)').matches || window.innerWidth <= 840;
}

function bindTrackRows(tracks, opts = {}, rootEl = els.viewContainer) {
  state.currentTrackList = tracks;
  const playTrackFromList = (idx) => {
    const tr = tracks[idx];
    if (!tr) return;
    if (tr.unavailable) {
      showToast(`「${tr.title}」当前音源已离线，可点击「重寻」在线匹配或重新挂载音源`, 'info');
      return;
    }
    const playable = tracks.filter((t) => !t.unavailable);
    const playIdx = playable.findIndex((t) => t.id === tr.id);
    if (playIdx >= 0) player.playQueue(playable, playIdx);
  };
  rootEl.querySelectorAll('.track-row').forEach((row) => {
    const idx = Number(row.dataset.trackIdx);
    const tr = tracks[idx];
    if (!tr) return;

    // Touch/mobile: single tap plays immediately. Desktop: click #/▶ plays, click row selects (Shift/Cmd multi-select), double-click plays.
    row.querySelector('.track-idx-cell')?.addEventListener('click', (e) => {
      e.stopPropagation();
      playTrackFromList(idx);
    });
    row.addEventListener('click', (e) => {
      if (e.target.closest('button') || e.target.closest('.track-idx-cell')) return;
      if (isTouchViewport()) {
        playTrackFromList(idx);
        return;
      }
      if (e.shiftKey && state.lastSelectedIdx >= 0) {
        const start = Math.min(state.lastSelectedIdx, idx);
        const end = Math.max(state.lastSelectedIdx, idx);
        for (let i = start; i <= end; i++) {
          if (tracks[i]) state.selectedTrackIds.add(tracks[i].id);
        }
      } else if (e.metaKey || e.ctrlKey) {
        if (state.selectedTrackIds.has(tr.id)) state.selectedTrackIds.delete(tr.id);
        else state.selectedTrackIds.add(tr.id);
      } else {
        const onlyThis = state.selectedTrackIds.size === 1 && state.selectedTrackIds.has(tr.id);
        state.selectedTrackIds.clear();
        if (!onlyThis) state.selectedTrackIds.add(tr.id);
      }
      state.lastSelectedIdx = idx;
      syncBatchBar(rootEl);
    });
    row.addEventListener('dblclick', (e) => {
      if (e.target.closest('button, a, .track-idx-cell') || isTouchViewport()) return;
      window.getSelection?.()?.removeAllRanges?.();
      playTrackFromList(idx);
    });
    row.addEventListener('contextmenu', (e) => {
      e.preventDefault();
      openTrackContextMenu(tr, tracks, idx, e.clientX, e.clientY, opts);
    });
    row.addEventListener('dragstart', (e) => {
      const ids = state.selectedTrackIds.has(tr.id) && state.selectedTrackIds.size > 1
        ? Array.from(state.selectedTrackIds)
        : [tr.id];
      e.dataTransfer.setData('application/x-openmusic-tracks', JSON.stringify(ids));
      e.dataTransfer.effectAllowed = 'copy';
      const ghost = document.createElement('div');
      ghost.className = 'drag-ghost-pill';
      ghost.textContent = ids.length > 1 ? `拖动 ${ids.length} 首歌曲` : `拖动「${tr.title}」`;
      document.body.appendChild(ghost);
      e.dataTransfer.setDragImage(ghost, 18, 18);
      requestAnimationFrame(() => ghost.remove());
    });
  });
  rootEl.querySelectorAll('[data-backfill-idx]').forEach((btn) => {
    btn.addEventListener('click', async (e) => {
      e.stopPropagation();
      const tr = tracks[Number(btn.dataset.backfillIdx)];
      if (!tr || !opts.playlistId) return;
      btn.disabled = true;
      btn.textContent = '排队中…';
      try {
        await api.backfillPlaylist(opts.playlistId, {
          trackIds: [tr.id],
          quality: player.downloadQuality || 'flac',
        });
        showToast(`已将「${tr.title}」加入后台 LX 自动下载队列`, 'success');
        renderPlaylistDetail(opts.playlistId, { preserveScroll: true });
      } catch (err) {
        showToast(`加入下载队列失败: ${err.message}`, 'error');
        btn.disabled = false;
        btn.textContent = '自动下载';
      }
    });
  });
  rootEl.querySelectorAll('[data-refind-idx]').forEach((btn) => {
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      const tr = tracks[Number(btn.dataset.refindIdx)];
      if (!tr) return;
      if (opts.playlistId && isAdminUser()) {
        enterReplaceTrackSourceMode(tr, { playlistId: opts.playlistId });
      } else {
        navigate('search', { q: `${tr.artist || ''} ${tr.title || ''}`.trim() });
      }
    });
  });
  rootEl.querySelectorAll('[data-jump-artist]').forEach((btn) => {
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      navigate('artist', { id: btn.dataset.jumpArtist });
    });
  });
  rootEl.querySelectorAll('[data-jump-album]').forEach((btn) => {
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      navigate('album', { id: btn.dataset.jumpAlbum });
    });
  });
  rootEl.querySelectorAll('[data-more-idx]').forEach((btn) => {
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      const idx = Number(btn.dataset.moreIdx);
      const tr = tracks[idx];
      const rect = btn.getBoundingClientRect();
      if (tr) openTrackContextMenu(tr, tracks, idx, rect.right - 200, rect.bottom + 6, opts);
    });
  });
  rootEl.querySelectorAll('[data-star-id]').forEach((btn) => {
    btn.addEventListener('click', async (e) => {
      e.stopPropagation();
      const tr = tracks.find((t) => t.id === btn.dataset.starId) || null;
      try {
        await toggleStarTrack(btn.dataset.starId, tr);
      } catch (err) {
        showToast(`操作失败: ${err.message}`, 'error');
      }
    });
  });
  highlightPlayingRows();
}

let activeModalCleanup = null;

function runActiveModalCleanup() {
  const fn = activeModalCleanup;
  activeModalCleanup = null;
  if (typeof fn === 'function') {
    try { fn(); } catch {}
  }
}

function openModal(html, opts = {}) {
  runActiveModalCleanup();
  if (els.modalBackdrop.classList.contains('hidden')) captureFocus();
  els.modalCard.innerHTML = html;
  els.modalBackdrop.classList.remove('hidden');
  if (typeof opts?.onClose === 'function') {
    activeModalCleanup = opts.onClose;
  }
  const focusable = els.modalCard.querySelector('input:not([type="hidden"]), button, select, textarea');
  focusable?.focus({ preventScroll: true });
}

function markWelcomeGuideSeen() {
  try {
    localStorage.setItem('openmusic-welcome-guide-seen', '1');
  } catch {}
}

function closeModal() {
  runActiveModalCleanup();
  if (els.modalCard?.querySelector('.welcome-guide')) {
    markWelcomeGuideSeen();
  }
  els.modalBackdrop.classList.add('hidden');
  restoreFocus();
}

function pickRecorderMimeType() {
  if (typeof MediaRecorder === 'undefined' || typeof MediaRecorder.isTypeSupported !== 'function') {
    return { mimeType: '', ext: 'webm' };
  }
  const candidates = [
    { mimeType: 'audio/webm;codecs=opus', ext: 'webm' },
    { mimeType: 'audio/webm', ext: 'webm' },
    { mimeType: 'audio/mp4', ext: 'm4a' },
    { mimeType: 'audio/ogg;codecs=opus', ext: 'ogg' },
    { mimeType: 'audio/ogg', ext: 'ogg' },
  ];
  for (const c of candidates) {
    try {
      if (MediaRecorder.isTypeSupported(c.mimeType)) return c;
    } catch {}
  }
  return { mimeType: '', ext: 'webm' };
}

function openIdentifyModal() {
  const MAX_SEC = 10;
  let isClosed = false;
  let isRecording = false;
  let isIdentifying = false;
  let shouldSubmitOnStop = false;
  let mediaStream = null;
  let mediaRecorder = null;
  let audioCtx = null;
  let analyser = null;
  let meterRaf = null;
  let countdownTimer = null;
  let autoStopTimer = null;
  let chunks = [];
  let chosenFormat = { mimeType: '', ext: 'webm' };

  const stopMediaResources = () => {
    if (countdownTimer) {
      clearInterval(countdownTimer);
      countdownTimer = null;
    }
    if (autoStopTimer) {
      clearTimeout(autoStopTimer);
      autoStopTimer = null;
    }
    if (meterRaf) {
      cancelAnimationFrame(meterRaf);
      meterRaf = null;
    }
    if (mediaRecorder) {
      const rec = mediaRecorder;
      mediaRecorder = null;
      try {
        if (rec.state && rec.state !== 'inactive') rec.stop();
      } catch {}
    }
    if (mediaStream) {
      const stream = mediaStream;
      mediaStream = null;
      try {
        stream.getTracks().forEach((t) => {
          try { t.stop(); } catch {}
        });
      } catch {}
    }
    if (audioCtx) {
      const ctx = audioCtx;
      audioCtx = null;
      analyser = null;
      try {
        if (ctx.state !== 'closed') ctx.close().catch(() => {});
      } catch {}
    }
    isRecording = false;
  };

  openModal(
    `
    <div class="identify-modal">
      <div class="cover-picker-head">
        <div>
          <h3 class="cover-picker-title">听歌识曲</h3>
          <div class="cover-picker-sub">通过麦克风聆听 10 秒片段，或上传本地音视频文件识别</div>
        </div>
        <button type="button" class="icon-btn" id="identifyCloseBtn" aria-label="关闭">✕</button>
      </div>

      <div class="identify-stage" id="identifyStage">
        <div class="identify-orb-wrap" id="identifyOrbWrap">
          <div class="identify-pulse-ring ring-1" aria-hidden="true"></div>
          <div class="identify-pulse-ring ring-2" aria-hidden="true"></div>
          <div class="identify-orb" id="identifyOrb" aria-hidden="true">
            <svg viewBox="0 0 24 24" width="30" height="30"><path fill="currentColor" d="M12 14a3 3 0 0 0 3-3V6a3 3 0 0 0-6 0v5a3 3 0 0 0 3 3zm5-3a5 5 0 0 1-10 0H5a7 7 0 0 0 6 6.92V21h2v-3.08A7 7 0 0 0 19 11h-2z"/></svg>
          </div>
        </div>

        <div class="identify-meter" id="identifyMeter" aria-hidden="true">
          <span></span><span></span><span></span><span></span><span></span><span></span><span></span>
        </div>

        <div class="identify-status-text" id="identifyStatusText">正在请求麦克风权限…</div>
        <div class="identify-countdown" id="identifyCountdown"></div>

        <div class="identify-progress-track hidden" id="identifyProgressTrack">
          <div class="identify-progress-fill" id="identifyProgressFill" style="width:0%"></div>
        </div>

        <div class="identify-primary-actions">
          <button type="button" class="btn btn-primary hidden" id="identifyStopBtn">停止并识别</button>
          <button type="button" class="btn btn-primary hidden" id="identifyRetryMicBtn">重新聆听</button>
          <button type="button" class="btn btn-secondary" id="identifyUploadBtn">上传音视频文件识别</button>
        </div>
        <input type="file" id="identifyModalFileInput" accept="audio/*,video/*" hidden />
      </div>

      <div class="identify-hint hidden" id="identifyHintBox" role="status"></div>
      <div class="identify-result hidden" id="identifyResultArea"></div>

      <div class="modal-actions">
        <button type="button" class="btn btn-secondary" id="identifyCancelBtn">关闭</button>
      </div>
    </div>
  `,
    {
      onClose: () => {
        isClosed = true;
        shouldSubmitOnStop = false;
        stopMediaResources();
      },
    }
  );

  const stageEl = $('identifyStage');
  const orbWrapEl = $('identifyOrbWrap');
  const meterEl = $('identifyMeter');
  const statusEl = $('identifyStatusText');
  const countdownEl = $('identifyCountdown');
  const progressTrackEl = $('identifyProgressTrack');
  const progressFillEl = $('identifyProgressFill');
  const stopBtn = $('identifyStopBtn');
  const retryMicBtn = $('identifyRetryMicBtn');
  const uploadBtn = $('identifyUploadBtn');
  const fileInput = $('identifyModalFileInput');
  const hintBox = $('identifyHintBox');
  const resultArea = $('identifyResultArea');

  const setMeterLevel = (level) => {
    const clamped = Math.max(0, Math.min(1, Number(level) || 0));
    orbWrapEl?.style.setProperty('--mic-level', clamped.toFixed(3));
    if (meterEl) {
      const bars = meterEl.querySelectorAll('span');
      const weights = [0.45, 0.72, 0.92, 1, 0.92, 0.72, 0.45];
      bars.forEach((bar, i) => {
        const h = Math.round(6 + clamped * 26 * (weights[i] || 0.7));
        bar.style.height = `${h}px`;
      });
    }
  };

  const setUploadHighlighted = (highlighted) => {
    if (!uploadBtn) return;
    uploadBtn.classList.toggle('btn-primary', highlighted);
    uploadBtn.classList.toggle('btn-secondary', !highlighted);
    uploadBtn.classList.toggle('is-highlighted', highlighted);
  };

  const setUIState = (mode, statusText = '', hintText = '') => {
    if (isClosed) return;
    stageEl?.classList.toggle('is-listening', mode === 'listening');
    stageEl?.classList.toggle('is-identifying', mode === 'identifying');
    if (statusEl && statusText) statusEl.textContent = statusText;
    if (hintBox) {
      hintBox.textContent = hintText || '';
      hintBox.classList.toggle('hidden', !hintText);
    }
    if (stopBtn) stopBtn.classList.toggle('hidden', mode !== 'listening');
    if (retryMicBtn) retryMicBtn.classList.toggle('hidden', mode === 'listening' || mode === 'identifying');
    if (progressTrackEl) progressTrackEl.classList.toggle('hidden', mode !== 'listening');
    if (mode !== 'listening') {
      if (countdownEl) countdownEl.textContent = '';
      setMeterLevel(0);
    }
    if (uploadBtn) uploadBtn.disabled = mode === 'identifying';
  };

  const playMatchedTrack = async (trackId) => {
    if (!trackId) return;
    try {
      const tr = await api.track(trackId);
      const trackObj = tr?.track || tr;
      if (trackObj && trackObj.id) {
        closeModal();
        player.playQueue([trackObj], 0);
        showToast(`开始播放：${trackObj.title || '匹配曲目'}`, 'success');
      } else {
        showToast('未能加载曲库中的该曲目', 'error');
      }
    } catch (err) {
      showToast(`播放失败: ${err.message}`, 'error');
    }
  };

  const openOnlineSearchForQuery = (query) => {
    const q = String(query || '').trim();
    if (!q) return;
    state.search = q;
    saveSearchHistory(q);
    state.searchTab = 'online';
    state.searchCache = null;
    closeModal();
    navigate('search', { q }, { keepTab: true });
  };

  const renderIdentifyResult = (res) => {
    if (isClosed || !resultArea) return;
    const matches = Array.isArray(res?.matches) ? res.matches.filter((m) => m && m.trackId) : [];
    const suggestion = res?.suggestion && (res.suggestion.title || res.suggestion.artist) ? res.suggestion : null;
    const libraryHits = Array.isArray(res?.library) ? res.library.filter((t) => t && t.id) : [];
    const parts = [];

    if (matches.length) {
      parts.push(`
        <div class="identify-result-section">
          <div class="identify-result-heading">曲库中匹配到以下录音</div>
          ${matches
            .slice(0, 4)
            .map((m) => {
              const pct = Number.isFinite(Number(m.score)) ? ` · 相似度 ${Math.round(Number(m.score) * 100)}%` : '';
              return `
                <div class="identify-match-card">
                  <img class="identify-match-cover" src="${escapeHtml(api.coverUrl(m.trackId, 128))}" alt="" />
                  <div class="identify-match-meta">
                    <div class="identify-match-title">${escapeHtml(m.title || '未知曲目')}</div>
                    <div class="identify-match-sub">${escapeHtml(m.artist || '未知艺人')}${escapeHtml(pct)}</div>
                  </div>
                  <button type="button" class="btn btn-primary btn-sm" data-identify-play="${escapeHtml(m.trackId)}">立即播放</button>
                </div>
              `;
            })
            .join('')}
        </div>
      `);
    }

    if (suggestion) {
      const displayTitle = String(suggestion.title || '').trim() || '未知曲目';
      const displayArtist = String(suggestion.artist || '').trim();
      const extraMeta = [displayArtist, suggestion.album, suggestion.year ? String(suggestion.year) : ''].filter(Boolean).join(' · ');
      const searchQuery = [displayTitle, displayArtist].filter(Boolean).join(' ');
      parts.push(`
        <div class="identify-result-section">
          <div class="identify-result-heading">在线识别结果</div>
          <div class="identify-match-card is-suggestion">
            <div class="identify-match-meta">
              <div class="identify-match-title">${escapeHtml(displayTitle)}</div>
              ${extraMeta ? `<div class="identify-match-sub">${escapeHtml(extraMeta)}</div>` : ''}
            </div>
            <button type="button" class="btn btn-primary btn-sm" data-identify-search="${escapeHtml(searchQuery)}">去在线搜索</button>
          </div>
        </div>
      `);
    }

    if (!matches.length && libraryHits.length) {
      parts.push(`
        <div class="identify-result-section">
          <div class="identify-result-heading">曲库中的相关曲目</div>
          ${libraryHits
            .slice(0, 3)
            .map(
              (tr) => `
              <div class="identify-match-card">
                <img class="identify-match-cover" src="${escapeHtml(api.coverUrl(tr.id, 128))}" alt="" />
                <div class="identify-match-meta">
                  <div class="identify-match-title">${escapeHtml(tr.title || '未知曲目')}</div>
                  <div class="identify-match-sub">${escapeHtml(tr.artist || '未知艺人')}${tr.album ? ` · ${escapeHtml(tr.album)}` : ''}</div>
                </div>
                <button type="button" class="btn btn-secondary btn-sm" data-identify-play="${escapeHtml(tr.id)}">立即播放</button>
              </div>
            `
            )
            .join('')}
        </div>
      `);
    }

    if (!parts.length) {
      parts.push(`<div class="identify-empty-msg">${escapeHtml(res?.message || '未识别到匹配歌曲，请靠近音源重试或上传更清晰的片段。')}</div>`);
    } else if (res?.message) {
      parts.unshift(`<div class="identify-summary-note">${escapeHtml(res.message)}</div>`);
    }

    resultArea.innerHTML = parts.join('');
    resultArea.classList.remove('hidden');

    resultArea.querySelectorAll('[data-identify-play]').forEach((btn) => {
      btn.addEventListener('click', () => playMatchedTrack(btn.dataset.identifyPlay));
    });
    resultArea.querySelectorAll('[data-identify-search]').forEach((btn) => {
      btn.addEventListener('click', () => openOnlineSearchForQuery(btn.dataset.identifySearch));
    });
  };

  const submitForIdentify = async (blobOrFile, filename = '') => {
    if (isClosed || isIdentifying) return;
    isIdentifying = true;
    setUploadHighlighted(false);
    setUIState('identifying', filename ? `正在识别「${filename}」…` : '正在识别音频指纹…');
    if (resultArea) {
      resultArea.innerHTML = '';
      resultArea.classList.add('hidden');
    }
    try {
      const res = await api.identifyClip(blobOrFile, filename);
      if (isClosed) return;
      isIdentifying = false;
      const hasMatch = (Array.isArray(res?.matches) && res.matches.length > 0) || Boolean(res?.suggestion?.title);
      setUIState('idle', hasMatch ? '识别完成' : '未匹配到歌曲');
      renderIdentifyResult(res);
    } catch (err) {
      if (isClosed) return;
      isIdentifying = false;
      setUIState('error', '识别未能完成');
      if (resultArea) {
        resultArea.innerHTML = `<div class="extract-error-box">${escapeHtml(err?.message || '识别失败，请稍后重试')}</div>`;
        resultArea.classList.remove('hidden');
      }
      showToast(err?.message || '识别失败', 'error');
    }
  };

  const finishRecordingAndSubmit = () => {
    if (!isRecording) return;
    shouldSubmitOnStop = true;
    if (countdownTimer) { clearInterval(countdownTimer); countdownTimer = null; }
    if (autoStopTimer) { clearTimeout(autoStopTimer); autoStopTimer = null; }
    if (meterRaf) { cancelAnimationFrame(meterRaf); meterRaf = null; }
    const rec = mediaRecorder;
    if (rec && rec.state !== 'inactive') {
      try {
        rec.stop();
      } catch {
        stopMediaResources();
      }
    } else {
      stopMediaResources();
    }
  };

  const startMicListening = async () => {
    if (isClosed || isIdentifying) return;
    stopMediaResources();
    chunks = [];
    shouldSubmitOnStop = false;
    setUploadHighlighted(false);
    if (resultArea) {
      resultArea.innerHTML = '';
      resultArea.classList.add('hidden');
    }

    const isSecure = typeof window !== 'undefined' && (window.isSecureContext || location.hostname === 'localhost' || location.hostname === '127.0.0.1');
    if (!isSecure || !navigator.mediaDevices || typeof navigator.mediaDevices.getUserMedia !== 'function') {
      setUIState(
        'fallback',
        '当前环境不支持直接麦克风录音',
        '浏览器仅在 HTTPS 或本机环境下允许访问麦克风。你可以直接上传音视频片段进行识别。'
      );
      setUploadHighlighted(true);
      return;
    }
    if (typeof MediaRecorder === 'undefined') {
      setUIState(
        'fallback',
        '当前浏览器不支持直接录音',
        '未检测到 MediaRecorder 接口，请直接点击下方按钮上传音视频文件识别。'
      );
      setUploadHighlighted(true);
      return;
    }

    setUIState('idle', '正在请求麦克风权限…');
    try {
      const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
      if (isClosed) {
        stream.getTracks().forEach((t) => { try { t.stop(); } catch {} });
        return;
      }
      mediaStream = stream;
      chosenFormat = pickRecorderMimeType();
      const recorderOpts = chosenFormat.mimeType ? { mimeType: chosenFormat.mimeType } : undefined;
      const recorder = recorderOpts ? new MediaRecorder(stream, recorderOpts) : new MediaRecorder(stream);
      mediaRecorder = recorder;

      recorder.ondataavailable = (ev) => {
        if (ev.data && ev.data.size > 0) chunks.push(ev.data);
      };

      recorder.onerror = () => {
        shouldSubmitOnStop = false;
        stopMediaResources();
        if (!isClosed) {
          setUIState('fallback', '录音中断', '麦克风采集出错，请重试或直接上传音视频文件识别。');
          setUploadHighlighted(true);
        }
      };

      recorder.onstop = () => {
        const doSubmit = shouldSubmitOnStop && !isClosed;
        const recordedChunks = chunks.slice();
        const recMime = recorder.mimeType || chosenFormat.mimeType || 'audio/webm';
        shouldSubmitOnStop = false;
        stopMediaResources();
        if (!doSubmit) return;
        if (!recordedChunks.length) {
          setUIState('fallback', '未采集到有效音频', '请确认麦克风未静音后重试，或上传音视频文件识别。');
          return;
        }
        const ext = recMime.includes('mp4') || recMime.includes('aac')
          ? 'm4a'
          : recMime.includes('ogg')
            ? 'ogg'
            : chosenFormat.ext || 'webm';
        const blob = new Blob(recordedChunks, { type: recMime });
        submitForIdentify(blob, `recording.${ext}`);
      };

      try {
        const AudioCtx = window.AudioContext || window.webkitAudioContext;
        if (AudioCtx) {
          audioCtx = new AudioCtx();
          const source = audioCtx.createMediaStreamSource(stream);
          analyser = audioCtx.createAnalyser();
          analyser.fftSize = 256;
          source.connect(analyser);
          const dataArr = new Uint8Array(analyser.fftSize);
          const tickMeter = () => {
            if (!isRecording || !analyser || isClosed) return;
            analyser.getByteTimeDomainData(dataArr);
            let sum = 0;
            for (let i = 0; i < dataArr.length; i++) {
              const norm = (dataArr[i] - 128) / 128;
              sum += norm * norm;
            }
            const rms = Math.sqrt(sum / dataArr.length);
            setMeterLevel(Math.min(1, rms * 3.8));
            meterRaf = requestAnimationFrame(tickMeter);
          };
          meterRaf = requestAnimationFrame(tickMeter);
        }
      } catch {
        // AudioContext meter is purely visual; keep recording even if blocked.
      }

      isRecording = true;
      recorder.start(250);
      const startedAt = Date.now();
      setUIState('listening', '正在聆听周围音乐…');
      if (countdownEl) countdownEl.textContent = `剩余 ${MAX_SEC} 秒`;
      if (progressFillEl) progressFillEl.style.width = '0%';

      countdownTimer = setInterval(() => {
        if (!isRecording || isClosed) return;
        const elapsedMs = Date.now() - startedAt;
        const remainSec = Math.max(0, Math.ceil((MAX_SEC * 1000 - elapsedMs) / 1000));
        const pct = Math.min(100, (elapsedMs / (MAX_SEC * 1000)) * 100);
        if (countdownEl) countdownEl.textContent = remainSec > 0 ? `剩余 ${remainSec} 秒` : '即将开始识别…';
        if (progressFillEl) progressFillEl.style.width = `${pct.toFixed(1)}%`;
      }, 150);

      autoStopTimer = setTimeout(() => {
        finishRecordingAndSubmit();
      }, MAX_SEC * 1000);
    } catch (err) {
      stopMediaResources();
      if (isClosed) return;
      const errName = String(err?.name || '');
      let hint = '无法启动麦克风录音，你可以直接上传音视频文件进行识别。';
      if (errName === 'NotAllowedError' || errName === 'PermissionDeniedError') {
        hint = '未获得麦克风权限，请在浏览器地址栏允许访问，或直接上传音视频文件识别。';
      } else if (errName === 'NotFoundError' || errName === 'DevicesNotFoundError') {
        hint = '未检测到可用的麦克风设备，请直接上传音视频文件进行识别。';
      } else if (errName === 'NotReadableError') {
        hint = '麦克风正被其他应用占用，请稍后重试或上传音视频文件识别。';
      }
      setUIState('fallback', '无法开启麦克风', hint);
      setUploadHighlighted(true);
    }
  };

  $('identifyCloseBtn')?.addEventListener('click', closeModal);
  $('identifyCancelBtn')?.addEventListener('click', closeModal);
  stopBtn?.addEventListener('click', finishRecordingAndSubmit);
  retryMicBtn?.addEventListener('click', startMicListening);
  uploadBtn?.addEventListener('click', () => {
    if (isIdentifying) return;
    if (isRecording) {
      shouldSubmitOnStop = false;
      stopMediaResources();
      setUIState('idle', '请选择要识别的音视频文件');
    }
    fileInput?.click();
  });
  fileInput?.addEventListener('change', (e) => {
    const file = e.target?.files?.[0];
    e.target.value = '';
    if (!file) return;
    submitForIdentify(file, file.name);
  });

  const isInsecureOrigin = typeof window !== 'undefined' && !window.isSecureContext && location.hostname !== 'localhost' && location.hostname !== '127.0.0.1';
  if (isInsecureOrigin) {
    setUIState(
      'fallback',
      '非 HTTPS 环境已自动切换为文件识别模式',
      '当前通过局域网 HTTP 访问，浏览器（尤其是 iOS Safari / Android Chrome）会禁止直接调用麦克风。请点击下方「上传音视频文件识别」，直接选择手机录音或相册视频即可识曲。'
    );
    setUploadHighlighted(true);
    if (retryMicBtn) retryMicBtn.classList.add('hidden');
  } else {
    startMicListening();
  }
}

function formatExtractSourceBadge(info = {}) {
  const rawCodec = String(info.audioCodec || info.audioExt || '').trim().toLowerCase();
  let codecLabel = '';
  if (rawCodec.includes('flac')) codecLabel = 'FLAC';
  else if (rawCodec.includes('alac')) codecLabel = 'ALAC';
  else if (rawCodec.includes('wav') || rawCodec.includes('pcm')) codecLabel = 'WAV';
  else if (rawCodec.includes('aac') || rawCodec.includes('mp4a')) codecLabel = 'AAC';
  else if (rawCodec.includes('opus')) codecLabel = 'Opus';
  else if (rawCodec.includes('mp3')) codecLabel = 'MP3';
  else if (rawCodec.includes('vorbis') || rawCodec.includes('ogg')) codecLabel = 'Vorbis';
  else if (rawCodec) codecLabel = rawCodec.toUpperCase();

  const rawRate = Number(info.audioBitrate) || 0;
  const kbps = rawRate > 10000 ? Math.round(rawRate / 1000) : Math.round(rawRate);

  if (info.isLossless) {
    return `原音轨：${codecLabel || '无损'} · 无损`;
  }
  if (codecLabel && kbps > 0) {
    return `原音轨：${codecLabel} · ${kbps} kbps`;
  }
  if (codecLabel) {
    return `原音轨：${codecLabel}`;
  }
  if (kbps > 0) {
    return `原音轨：${kbps} kbps`;
  }
  return '原音轨：自动最佳';
}

function openUrlExtractModal(initialUrl = '') {
  const qualityOptions = [
    { id: 'best', name: '原轨最佳', tag: '推荐', spec: '无损重封装 / 256k M4A' },
    { id: 'mp3-320', name: '通用 MP3', tag: '320 kbps', spec: '全设备兼容' },
    { id: 'm4a-128', name: '省流轻便', tag: '128k M4A', spec: '适合长音频' },
  ];
  let selectedQuality = 'best';
  let probed = null;
  let probing = false;

  openModal(`
    <h3 style="margin:0 0 8px">从链接提取音频</h3>
    <p class="panel-desc" style="margin:0 0 14px">支持 B站、YouTube、SoundCloud 等公开视频或音频链接，解析后自动提取最佳音轨并写入媒体库。</p>
    <div class="extract-url-row">
      <input id="extractUrlInput" type="url" value="${escapeHtml(initialUrl)}" placeholder="粘贴 B站 / YouTube / SoundCloud 等视频或音频链接" autocomplete="off" />
      <button type="button" class="btn btn-primary" id="extractProbeBtn">解析预览</button>
    </div>
    <div id="extractErrorBox" class="extract-error-box hidden" role="alert"></div>
    <div id="extractResultHost"></div>
    <div class="modal-actions">
      <button type="button" class="btn btn-secondary" id="extractCancelBtn">取消</button>
      <button type="button" class="btn btn-primary hidden" id="extractDownloadBtn">加入下载队列</button>
    </div>
  `);

  const urlInput = $('extractUrlInput');
  const probeBtn = $('extractProbeBtn');
  const errorBox = $('extractErrorBox');
  const resultHost = $('extractResultHost');
  const cancelBtn = $('extractCancelBtn');
  const downloadBtn = $('extractDownloadBtn');

  const showError = (msg) => {
    if (!errorBox) return;
    if (!msg) {
      errorBox.textContent = '';
      errorBox.classList.add('hidden');
      return;
    }
    errorBox.textContent = msg;
    errorBox.classList.remove('hidden');
  };

  const renderProbedResult = (info) => {
    if (!resultHost) return;
    const pillParts = [
      info.sourceSite || '外部链接',
      Number(info.duration) > 0 ? formatTime(Number(info.duration)) : '',
      formatExtractSourceBadge(info),
    ].filter(Boolean);
    const thumbSrc = info.thumbnail || COVER_FALLBACK_URI;
    resultHost.innerHTML = `
      <div class="extract-preview-card">
        <img class="extract-preview-thumb" src="${escapeHtml(thumbSrc)}" alt="" referrerpolicy="no-referrer" />
        <div class="extract-preview-meta" style="min-width:0;flex:1">
          <div class="extract-preview-title" style="font-weight:600;margin-bottom:6px;overflow-wrap:anywhere">${escapeHtml(info.title || '未命名音频')}</div>
          <div class="extract-source-pill">${escapeHtml(pillParts.join(' · '))}</div>
        </div>
      </div>
      <div class="form-grid" style="margin-top:14px">
        <div class="field" style="grid-column:1 / -1">
          <label for="extractTitleInput">歌曲名</label>
          <input id="extractTitleInput" value="${escapeHtml(info.title || '')}" placeholder="输入歌曲名" autocomplete="off" />
        </div>
        <div class="field">
          <label for="extractArtistInput">艺人</label>
          <input id="extractArtistInput" value="${escapeHtml(info.artist || '')}" placeholder="输入艺人名称" autocomplete="off" />
        </div>
        <div class="field">
          <label for="extractAlbumInput">专辑</label>
          <input id="extractAlbumInput" value="${escapeHtml(info.album || '')}" placeholder="可选，留空自动归档" autocomplete="off" />
        </div>
      </div>
      <div style="margin-top:14px">
        <label style="display:block;font-size:12px;color:var(--text-secondary);margin-bottom:8px">输出音质</label>
        <div class="extract-quality-grid" role="radiogroup" aria-label="音频提取输出音质">
          ${qualityOptions
            .map(
              (opt) => `
            <button type="button" class="quality-opt-card ${opt.id === selectedQuality ? 'active' : ''}" data-extract-quality="${escapeHtml(opt.id)}" aria-pressed="${opt.id === selectedQuality ? 'true' : 'false'}">
              <div class="quality-opt-top"><strong>${escapeHtml(opt.name)}</strong><span>${escapeHtml(opt.tag)}</span></div>
              <div class="quality-opt-spec">${escapeHtml(opt.spec)}</div>
            </button>`
            )
            .join('')}
        </div>
      </div>
    `;

    resultHost.querySelectorAll('[data-extract-quality]').forEach((card) => {
      card.addEventListener('click', () => {
        selectedQuality = card.dataset.extractQuality || 'best';
        resultHost.querySelectorAll('[data-extract-quality]').forEach((btn) => {
          const active = btn.dataset.extractQuality === selectedQuality;
          btn.classList.toggle('active', active);
          btn.setAttribute('aria-pressed', String(active));
        });
      });
    });
  };

  const runProbe = async () => {
    if (probing) return;
    const rawUrl = String(urlInput?.value || '').trim();
    if (!rawUrl) {
      showError('请先粘贴视频或音频链接');
      urlInput?.focus();
      return;
    }
    probing = true;
    probed = null;
    showError('');
    if (probeBtn) {
      probeBtn.disabled = true;
      probeBtn.textContent = '解析中…';
    }
    downloadBtn?.classList.add('hidden');
    if (resultHost) {
      resultHost.innerHTML = `<div class="extract-loading-hint">正在解析链接与音轨信息，请稍候…</div>`;
    }
    try {
      const res = await api.extractProbe(rawUrl);
      probed = { ...(res || {}), url: res?.url || rawUrl };
      renderProbedResult(probed);
      downloadBtn?.classList.remove('hidden');
    } catch (err) {
      if (resultHost) resultHost.innerHTML = '';
      showError(err?.message || '链接解析失败，请确认链接可公开访问后重试');
    } finally {
      probing = false;
      if (probeBtn) {
        probeBtn.disabled = false;
        probeBtn.textContent = '解析预览';
      }
    }
  };

  cancelBtn?.addEventListener('click', closeModal);
  probeBtn?.addEventListener('click', runProbe);
  urlInput?.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      runProbe();
    }
  });

  downloadBtn?.addEventListener('click', async () => {
    if (!probed) return;
    const targetUrl = String(probed.url || urlInput?.value || '').trim();
    const title = String($('extractTitleInput')?.value || probed.title || '').trim();
    const artist = String($('extractArtistInput')?.value || probed.artist || '').trim();
    const album = String($('extractAlbumInput')?.value || probed.album || '').trim();
    if (!targetUrl) {
      showError('链接无效，请重新解析');
      return;
    }
    showError('');
    downloadBtn.disabled = true;
    downloadBtn.textContent = '提交中…';
    const dest = getDownloadDestination();
    try {
      await api.extractDownload({
        url: targetUrl,
        title,
        artist,
        album,
        duration: Number(probed.duration) || 0,
        thumbnail: probed.thumbnail || '',
        qualityMode: selectedQuality,
        targetSourceId: dest.sourceId || '',
        subDir: dest.subDir || '',
        organizeByArtistAlbum: dest.organizeByArtistAlbum !== false,
        saveLyrics: dest.saveLyrics !== false,
      });
      closeModal();
      showToast(`已加入下载队列：${title || '音频提取任务'}`, 'success');
      startDownloadPolling();
    } catch (err) {
      showError(err?.message || '加入下载队列失败');
      downloadBtn.disabled = false;
      downloadBtn.textContent = '加入下载队列';
    }
  });
}

function openConfirmModal({ title, message, confirmText = '确认', danger = false, onConfirm }) {
  openModal(`
    <h3 style="margin:0 0 10px">${escapeHtml(title)}</h3>
    <p style="margin:0;color:var(--text-secondary);font-size:14px;line-height:1.5">${escapeHtml(message)}</p>
    <div class="modal-actions">
      <button type="button" class="btn btn-secondary" id="modalCancelBtn">取消</button>
      <button type="button" class="btn ${danger ? 'btn-danger' : 'btn-primary'}" id="modalConfirmBtn">${escapeHtml(confirmText)}</button>
    </div>
  `);
  $('modalCancelBtn').addEventListener('click', closeModal);
  $('modalConfirmBtn').addEventListener('click', async () => {
    closeModal();
    try {
      await onConfirm();
    } catch (err) {
      showToast(`操作失败: ${err.message}`, 'error');
    }
  });
}

function openNewPlaylistModal() {
  openModal(`
    <h3 style="margin:0 0 14px">新建播放列表</h3>
    <form id="newPlForm">
      <div class="field" style="margin-bottom:10px">
        <label>名称</label>
        <input name="name" required placeholder="例如：深夜轻音乐" />
      </div>
      <div class="field">
        <label>简介（可选）</label>
        <input name="description" placeholder="写点描述..." />
      </div>
      <div class="modal-actions">
        <button type="button" class="btn btn-secondary" id="modalCancelBtn">取消</button>
        <button type="submit" class="btn btn-primary">创建</button>
      </div>
    </form>
  `);
  $('modalCancelBtn').addEventListener('click', closeModal);
  $('newPlForm').addEventListener('submit', async (e) => {
    e.preventDefault();
    const fd = new FormData(e.target);
    await api.createPlaylist({ name: fd.get('name'), description: fd.get('description') });
    closeModal();
    showToast('已创建播放列表', 'success');
    await refreshSidebarPlaylists();
    if (state.view === 'playlists') renderPlaylistsView();
  });
}

async function openAddToPlaylistModal(trackId, trackObj = null) {
  await refreshSidebarPlaylists();
  const resolvedTrack =
    trackObj ||
    state.currentTrackList?.find((t) => t.id === trackId) ||
    (player.currentTrack()?.id === trackId ? player.currentTrack() : null);
  openModal(`
    <h3 style="margin:0 0 12px">添加到播放列表</h3>
    <form id="inlineCreatePlForm" class="inline-pl-create-row">
      <input id="inlineNewPlName" placeholder="+ 新建歌单并加入…" autocomplete="off" />
      <button type="submit" class="btn btn-primary btn-sm">新建并加入</button>
    </form>
    <div class="add-pl-pick-list">
      ${state.playlists.length
        ? state.playlists
            .map((pl) => {
              const contains = Array.isArray(pl.trackIds) && pl.trackIds.includes(trackId);
              return `<button class="btn btn-secondary add-pl-pick-btn ${contains ? 'is-contained' : ''}" type="button" data-pick-pl="${escapeHtml(pl.id)}">
                <span>${escapeHtml(pl.name)} <small style="opacity:.7">(${pl.trackCount})</small></span>
                ${contains ? '<span class="badge badge-ok">已在歌单</span>' : ''}
              </button>`;
            })
            .join('')
        : '<div class="source-meta" style="padding:10px 2px">还没有歌单，可在上方直接输入名称创建。</div>'}
    </div>
    <div class="modal-actions">
      <button type="button" class="btn btn-secondary" id="modalCancelBtn">关闭</button>
    </div>
  `);
  $('modalCancelBtn').addEventListener('click', closeModal);
  $('inlineCreatePlForm')?.addEventListener('submit', async (e) => {
    e.preventDefault();
    const name = ($('inlineNewPlName')?.value || '').trim();
    if (!name) return showToast('请输入新歌单名称', 'error');
    try {
      const pl = await api.createPlaylist({ name, description: '' });
      await api.addTrackToPlaylist(pl.id, trackId, buildTrackSnapshot(resolvedTrack));
      closeModal();
      showToast(`已新建歌单「${name}」并加入歌曲`, 'success');
      refreshSidebarPlaylists();
    } catch (err) {
      showToast(`操作失败: ${err.message}`, 'error');
    }
  });
  els.modalCard.querySelectorAll('[data-pick-pl]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      try {
        await api.addTrackToPlaylist(btn.dataset.pickPl, trackId, buildTrackSnapshot(resolvedTrack));
        closeModal();
        showToast('已添加到播放列表', 'success');
        refreshSidebarPlaylists();
      } catch (err) {
        showToast(`添加失败: ${err.message}`, 'error');
      }
    });
  });
}

function stopScanPolling() {
  if (state.scanPollTimer) {
    clearInterval(state.scanPollTimer);
    state.scanPollTimer = null;
  }
}

function updateScanPillUI(st) {
  if (!els.scanStatusPill) return;
  if (!st || !st.running) {
    els.scanStatusPill.classList.add('hidden');
    return;
  }
  const done = Number(st.done) || 0;
  const total = Number(st.total) || 0;
  const prefix = st.sourceName ? `扫描「${st.sourceName}」` : '扫描中';
  const progressText = total > 0 ? `${prefix} ${done}/${total}…` : `${prefix}…`;
  if (els.scanStatusText) {
    els.scanStatusText.textContent = progressText;
  } else {
    els.scanStatusPill.textContent = progressText;
  }
  els.scanStatusPill.classList.remove('hidden');
}

function startScanStatusPolling({ notifyOnFinish = true } = {}) {
  stopScanPolling();
  const check = async () => {
    try {
      const st = await api.scanStatus();
      updateScanPillUI(st);
      if (!st?.running) {
        stopScanPolling();
        if (notifyOnFinish) {
          if (st?.error) {
            showToast(`扫描异常: ${st.error}`, 'error');
          } else if (st?.lastResult) {
            const r = st.lastResult;
            showToast(`曲库已更新：${r.tracks ?? 0} 首歌曲，${r.albums ?? 0} 张专辑`, 'success');
          } else {
            showToast('曲库扫描已完成', 'success');
          }
          state.searchCache = null;
          if (['home', 'albums', 'artists', 'tracks', 'settings'].includes(state.view)) {
            navigate(state.view, state.params || {}, { replaceState: true });
          }
        }
      }
    } catch {
      stopScanPolling();
      els.scanStatusPill?.classList.add('hidden');
    }
  };
  check();
  state.scanPollTimer = setInterval(check, 1000);
}

async function triggerScan(sourceId = '', opts = {}) {
  const force = Boolean(opts && opts.force);
  if (els.scanStatusText) els.scanStatusText.textContent = force ? '正在启动全量重扫…' : '正在启动扫描…';
  els.scanStatusPill?.classList.remove('hidden');
  try {
    const res = sourceId
      ? await api.scanSource(sourceId, true, force)
      : await api.scanLibrary(true, force);
    if (res && res.running) {
      updateScanPillUI(res);
      startScanStatusPolling({ notifyOnFinish: true });
    } else if (res && typeof res.tracks === 'number') {
      els.scanStatusPill?.classList.add('hidden');
      showToast(`曲库已更新：${res.tracks} 首歌曲，${res.albums} 张专辑`, 'success');
      if (['home', 'albums', 'artists', 'tracks', 'settings'].includes(state.view)) {
        navigate(state.view, state.params || {}, { replaceState: true });
      }
    } else {
      startScanStatusPolling({ notifyOnFinish: true });
    }
  } catch (err) {
    els.scanStatusPill?.classList.add('hidden');
    showToast(`扫描失败: ${err.message}`, 'error');
  }
}

function openShortcutsModal() {
  openModal(`
    <h3 style="margin:0 0 12px">键盘快捷键</h3>
    <div class="shortcut-grid">
      <span>播放 / 暂停</span><kbd>Space</kbd>
      <span>打开悬浮命令面板</span><kbd>⌘ / Ctrl + K</kbd>
      <span>沉浸式全屏歌词舞台</span><kbd>F</kbd>
      <span>聚焦全局搜索</span><kbd>/</kbd>
      <span>快退 / 快进 5 秒</span><kbd>← / →</kbd>
      <span>上一首 / 下一首</span><kbd>Shift + ← / →</kbd>
      <span>音量增大 / 减小</span><kbd>↑ / ↓</kbd>
      <span>静音切换</span><kbd>M</kbd>
      <span>随机播放切换</span><kbd>S</kbd>
      <span>循环模式切换</span><kbd>R</kbd>
      <span>打开 / 关闭歌词抽屉</span><kbd>L</kbd>
      <span>打开 / 关闭待播队列</span><kbd>Q</kbd>
      <span>打开设置 / 切换侧栏</span><kbd>⌘ , / ⌘ B</kbd>
      <span>页面后退 / 前进</span><kbd>Alt + ← / →</kbd>
      <span>多选歌曲（列表内）</span><kbd>Shift / ⌘ + 点击</kbd>
      <span>关闭舞台 / 面板 / 弹窗</span><kbd>Esc</kbd>
      <span>显示快捷键说明</span><kbd>?</kbd>
    </div>
    <div class="modal-actions">
      <button type="button" class="btn btn-primary" id="modalCancelBtn">知道了</button>
    </div>
  `);
  $('modalCancelBtn')?.addEventListener('click', closeModal);
}


function openWelcomeGuide(step = 0) {
  const steps = [
    {
      eyebrow: 'WELCOME TO AURALIS',
      title: '你的音乐，完整呈现。',
      body: '欢迎使用 Auralis。用几次点击完成设置，然后开始探索你的自托管音乐库。',
      art: '♫',
      hints: ['本地与 WebDAV 媒体目录', '无损串流与转码', '跨端 Connect 播放'],
    },
    {
      eyebrow: 'A CALM DESKTOP SHELL',
      title: '一个界面，三个工作区。',
      body: '左侧是导航和你的资料库；中间是首页、搜索与详情；右侧是随时可用的正在播放、歌词和队列。',
      art: '◫',
      hints: ['左侧：探索与资料库', '中间：首页 / 搜索 / 详情', '右侧：正在播放视图'],
    },
    {
      eyebrow: 'MAKE IT YOURS',
      title: '选择你的视觉风味。',
      body: 'Auralis 支持深色与浅色外观，提供四套主题色与「跟随封面」动态取色，让音乐氛围自然融入界面。',
      art: '◐',
      hints: ['绯红 / 松石绿 / 靛蓝 / 琥珀金', '跟随封面动态取色'],
    },
    {
      eyebrow: 'YOU ARE READY',
      title: '开始探索你的曲库。',
      body: '扫描音乐目录后会生成专辑、艺人、智能歌单和搜索索引。按 ⌘K 可随时打开命令面板。',
      art: '✓',
      hints: ['⌘K 命令面板', 'F 全屏歌词舞台', '? 快捷键一览'],
    },
  ];
  markWelcomeGuideSeen();
  const item = steps[step];
  const dots = steps.map((_, i) => `<i class="${i === step ? 'active' : ''}"></i>`).join('');
  openModal(`
    <div class="welcome-guide" data-welcome-step="${step}" data-welcome-total="${steps.length}">
      <div class="welcome-head-row">
        <span class="welcome-step-tag">第 ${step + 1} / ${steps.length} 步</span>
        <button class="welcome-close-btn" id="welcomeCloseBtn" type="button" aria-label="跳过并关闭引导" title="跳过引导">✕</button>
      </div>
      <div class="welcome-art">${item.art}</div>
      <div class="welcome-eyebrow">${item.eyebrow}</div>
      <h2 class="welcome-title">${item.title}</h2>
      <p class="welcome-body">${item.body}</p>
      <div class="welcome-hints">${item.hints.map((h) => `<span>${h}</span>`).join('')}</div>
      ${step === 2 ? `
        <div class="welcome-theme-row">
          <div class="appearance-seg" role="radiogroup" aria-label="外观模式">
            <button type="button" role="radio" aria-checked="${getThemeMode() === 'system'}" class="appearance-seg-btn ${getThemeMode() === 'system' ? 'active' : ''}" data-theme-mode="system">跟随系统</button>
            <button type="button" role="radio" aria-checked="${getThemeMode() === 'dark'}" class="appearance-seg-btn ${getThemeMode() === 'dark' ? 'active' : ''}" data-theme-mode="dark">深色</button>
            <button type="button" role="radio" aria-checked="${getThemeMode() === 'light'}" class="appearance-seg-btn ${getThemeMode() === 'light' ? 'active' : ''}" data-theme-mode="light">浅色</button>
          </div>
          <div class="menu-accent-strip" role="radiogroup" aria-label="主题色">
            ${ACCENT_ORDER.map((id) => {
              const p = ACCENT_PRESETS[id];
              const isCur = getAccent() === id;
              const inner = id === 'dynamic'
                ? '<svg class="swatch-sparkle" viewBox="0 0 24 24" width="13" height="13" aria-hidden="true"><path fill="currentColor" d="M12 2l2.4 7.2L22 12l-7.6 2.8L12 22l-2.4-7.2L2 12l7.6-2.8z"/></svg>'
                : '<svg class="swatch-check" viewBox="0 0 24 24" width="12" height="12" aria-hidden="true"><path fill="currentColor" d="M9 16.17 4.83 12l-1.42 1.41L9 19 21 7l-1.41-1.41z"/></svg>';
              return `<button type="button" role="radio" aria-checked="${isCur}" class="menu-accent-swatch ${p.swatchClass} ${isCur ? 'active' : ''}" data-accent-pick="${id}" title="${p.label}" aria-label="${p.label}">${inner}</button>`;
            }).join('')}
          </div>
        </div>` : ''}
      <div class="welcome-foot">
        <span class="welcome-dots">${dots}</span>
        <div class="welcome-foot-actions">
          ${step < steps.length - 1 ? '<button class="btn btn-ghost" id="welcomeSkipBtn" type="button">跳过引导</button>' : ''}
          ${step > 0 ? '<button class="btn btn-secondary" id="welcomeBackBtn" type="button">上一步</button>' : ''}
          <button class="btn btn-primary" id="welcomeNextBtn" type="button">${step === steps.length - 1 ? '开始聆听' : '下一步'}</button>
        </div>
      </div>
    </div>
  `);
  const dismissGuide = () => {
    markWelcomeGuideSeen();
    closeModal();
  };
  $('welcomeSkipBtn')?.addEventListener('click', dismissGuide);
  $('welcomeCloseBtn')?.addEventListener('click', dismissGuide);
  $('welcomeNextBtn')?.addEventListener('click', () => {
    if (step >= steps.length - 1) {
      markWelcomeGuideSeen();
      closeModal();
      showToast('欢迎使用 Auralis', 'success');
    } else openWelcomeGuide(step + 1);
  });
  $('welcomeBackBtn')?.addEventListener('click', () => openWelcomeGuide(step - 1));
  els.modalCard?.querySelectorAll('[data-theme-mode]').forEach((btn) => {
    btn.addEventListener('click', () => applyTheme(btn.dataset.themeMode, { animate: true }));
  });
  els.modalCard?.querySelectorAll('[data-accent-pick]').forEach((btn) => {
    btn.addEventListener('click', () => applyAccent(btn.dataset.accentPick, { toast: true }));
  });
}

function bindEvents() {
  document.querySelectorAll('.nav-item[data-view], .mobile-nav-item[data-view], .nav-label-btn[data-view]').forEach((btn) => {
    btn.addEventListener('click', () => navigate(btn.dataset.view));
  });

  els.navBackBtn?.addEventListener('click', goBack);
  els.navForwardBtn?.addEventListener('click', goForward);
  els.stickyPlayBtn?.addEventListener('click', () => {
    if (typeof state.stickyPlayAction === 'function') state.stickyPlayAction();
  });

  // Topbar User Menu Popover
  els.userMenuBtn?.addEventListener('click', (e) => {
    e.stopPropagation();
    closeAllPopovers('userMenu');
    const hidden = els.userMenuPopover?.classList.toggle('hidden');
    els.userMenuBtn?.setAttribute('aria-expanded', hidden ? 'false' : 'true');
  });
  els.menuSettingsBtn?.addEventListener('click', () => {
    closeUserMenu();
    navigate('settings');
  });
  els.userMenuPopover?.querySelectorAll('[data-accent-pick]').forEach((btn) => {
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      applyAccent(btn.dataset.accentPick, { toast: true });
    });
  });
  els.userMenuPopover?.querySelectorAll('[data-theme-mode]').forEach((btn) => {
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      const mode = btn.dataset.themeMode;
      applyTheme(mode, { animate: true });
      const resolved = resolveTheme(mode);
      const extra = mode === 'system' ? `（当前${resolved === 'dark' ? '深色' : '浅色'}）` : '';
      showToast(`外观已设为：${THEME_MODE_LABELS[mode]}${extra}`, 'success');
    });
  });
  els.menuShortcutsBtn?.addEventListener('click', () => {
    closeUserMenu();
    openShortcutsModal();
  });
  els.menuOnboardingBtn?.addEventListener('click', () => {
    closeUserMenu();
    openWelcomeGuide();
  });
  els.nowPlayingViewBtn?.addEventListener('click', () => {
    if (els.sideDrawer.classList.contains('hidden') || state.drawerTab !== 'now') {
      openDrawer('now');
    } else {
      closeDrawer();
    }
  });
  document.addEventListener('click', (e) => {
    if (!els.userMenuPopover?.classList.contains('hidden') && !e.target.closest('.user-menu-wrap')) {
      closeUserMenu();
    }
  });

  els.sidebarCollapseBtn?.addEventListener('click', () => {
    applySidebarCollapse(!state.sidebarCollapsed);
  });
  els.sidebarFilterToggleBtn?.addEventListener('click', () => {
    const isHidden = els.sidebarLibFilterWrap?.classList.toggle('hidden');
    if (!isHidden) {
      els.sidebarLibFilter?.focus();
    } else if (els.sidebarLibFilter) {
      els.sidebarLibFilter.value = '';
      state.sidebarFilter = '';
      renderSidebarPlaylistsDOM();
    }
  });
  els.sidebarLibFilter?.addEventListener('input', (e) => {
    state.sidebarFilter = e.target.value.trim().toLowerCase();
    renderSidebarPlaylistsDOM();
  });

  // Observe #topbar height for Scheme 2 seamless sticky table headers
  const syncTopbarHeightVar = () => {
    if (!els.topbar) return;
    const h = Math.round(els.topbar.getBoundingClientRect().height);
    if (h > 0) document.documentElement.style.setProperty('--topbar-h', `${h}px`);
  };
  syncTopbarHeightVar();
  if (typeof ResizeObserver === 'function' && els.topbar) {
    new ResizeObserver(syncTopbarHeightVar).observe(els.topbar);
  } else {
    window.addEventListener('resize', syncTopbarHeightVar);
  }

  // Mobile bottom sheet backdrop closes context menu
  els.contextSheetBackdrop?.addEventListener('click', closeContextMenu);

  // Scroll-linked sticky topbar & floating play button
  els.mainScroll?.addEventListener('scroll', () => {
    closeContextMenu();
    const top = els.mainScroll.scrollTop;
    updateStickyTopbar(top);
    const showStickyPlay = Boolean(state.stickyPlayAction) && top > 180;
    els.stickyPlayBtn?.classList.toggle('hidden', !showStickyPlay);
  }, { passive: true });

  // Full-screen Fluid Stage controls
  els.stageCloseBtn?.addEventListener('click', () => closeStage());
  els.stageOverlay?.querySelectorAll('[data-stage-mobile-tab]').forEach((tabBtn) => {
    tabBtn.addEventListener('click', () => setStageMobileTab(tabBtn.dataset.stageMobileTab));
  });
  if (els.stageOverlay) {
    let swipeStartY = 0;
    let swipeDeltaY = 0;
    let swipeActive = false;
    const onStageTouchStart = (e) => {
      if (!state.stageOpen || e.touches.length !== 1) return;
      const fromHandle = Boolean(e.target.closest('#stageDragHandle, .stage-mobile-tabs'));
      const onCoverTab = state.stageMobileTab === 'cover' && !e.target.closest('input[type="range"], button, .stage-lyrics, .stage-queue');
      if (!fromHandle && !onCoverTab) return;
      swipeStartY = e.touches[0].clientY;
      swipeDeltaY = 0;
      swipeActive = true;
      els.stageOverlay.style.transition = 'none';
    };
    const onStageTouchMove = (e) => {
      if (!swipeActive || e.touches.length !== 1) return;
      const dy = e.touches[0].clientY - swipeStartY;
      if (dy > 0) {
        swipeDeltaY = dy;
        els.stageOverlay.style.transform = `translateY(${Math.min(dy, 260)}px)`;
      } else {
        swipeDeltaY = 0;
        els.stageOverlay.style.transform = '';
      }
    };
    const onStageTouchEnd = () => {
      if (!swipeActive) return;
      swipeActive = false;
      els.stageOverlay.style.transition = 'transform 0.22s ease';
      if (swipeDeltaY > 90) {
        closeStage();
      } else {
        els.stageOverlay.style.transform = '';
        setTimeout(() => {
          if (els.stageOverlay) els.stageOverlay.style.transition = '';
        }, 240);
      }
      swipeDeltaY = 0;
    };
    els.stageOverlay.addEventListener('touchstart', onStageTouchStart, { passive: true });
    els.stageOverlay.addEventListener('touchmove', onStageTouchMove, { passive: true });
    els.stageOverlay.addEventListener('touchend', onStageTouchEnd, { passive: true });
    els.stageOverlay.addEventListener('touchcancel', onStageTouchEnd, { passive: true });
  }
  els.stageSpeedBtn?.addEventListener('click', (e) => {
    e.stopPropagation();
    closeAllPopovers('audioEq');
    const willOpen = els.audioEqPopover?.classList.contains('hidden');
    els.audioEqPopover?.classList.toggle('hidden', !willOpen);
    els.audioEqBtn?.classList.toggle('popover-open', !!willOpen);
    els.audioEqBtn?.setAttribute('aria-expanded', String(Boolean(willOpen)));
    if (willOpen) renderAudioEqPopover();
  });
  els.stageSleepBtn?.addEventListener('click', (e) => {
    e.stopPropagation();
    closeAllPopovers('sleep');
    const willOpen = els.sleepPopover?.classList.contains('hidden');
    els.sleepPopover?.classList.toggle('hidden', !willOpen);
    els.sleepTimerBtn?.classList.toggle('popover-open', !!willOpen);
    els.sleepTimerBtn?.setAttribute('aria-expanded', String(Boolean(willOpen)));
    if (willOpen) renderSleepPopover();
  });
  els.stageConnectBtn?.addEventListener('click', (e) => {
    e.stopPropagation();
    closeAllPopovers('connect');
    els.connectPopover?.classList.toggle('hidden');
    els.connectToggleBtn?.setAttribute('aria-expanded', String(!els.connectPopover?.classList.contains('hidden')));
    renderConnectPopover();
  });
  els.stageShuffleBtn?.addEventListener('click', () => {
    const on = player.toggleShuffle();
    els.shuffleBtn.classList.toggle('active', on);
    syncStageControls();
  });
  els.stagePrevBtn?.addEventListener('click', () => player.prev());
  els.stageNextBtn?.addEventListener('click', () => player.next());
  els.stagePlayBtn?.addEventListener('click', () => player.togglePlay());
  els.stageRepeatBtn?.addEventListener('click', () => {
    const mode = player.cycleRepeat();
    els.repeatBtn.classList.toggle('active', mode !== 'off');
    els.repeatBtn.title = `循环模式：${mode}`;
    syncStageControls();
    showToast(mode === 'one' ? '单曲循环' : mode === 'all' ? '列表循环' : '关闭循环');
  });
  els.stageMuteBtn?.addEventListener('click', () => {
    const muted = player.toggleMute();
    els.muteBtn.classList.toggle('active', muted);
    updateRangeFill(els.volumeBar, muted ? 0 : player.volume);
    syncStageControls();
  });
  els.stageVolumeBar?.addEventListener('input', (e) => {
    const v = Number(e.target.value);
    player.setVolume(v);
    els.volumeBar.value = String(v);
    updateRangeFill(els.volumeBar, v);
    syncStageControls();
  });
  els.stageLyricsTabBtn?.addEventListener('click', () => setStagePane('lyrics'));
  els.stageQueueTabBtn?.addEventListener('click', () => setStagePane('queue'));
  bindManualScrollGuard(els.stageLyrics, 'stage');
  els.stageReturnNowBtn?.addEventListener('click', () => {
    state.stageManualScrollUntil = 0;
    els.stageReturnNowBtn?.classList.add('hidden');
    syncLyricsHighlight((player.audio.currentTime || 0) * 1000, { forceScroll: true });
  });
  els.stageOffsetMinusBtn?.addEventListener('click', () => {
    const cur = player.currentTrack();
    if (cur) setLyricsOffsetMs(cur.id, getLyricsOffsetMs(cur.id) - 500);
  });
  els.stageOffsetPlusBtn?.addEventListener('click', () => {
    const cur = player.currentTrack();
    if (cur) setLyricsOffsetMs(cur.id, getLyricsOffsetMs(cur.id) + 500);
  });
  els.stageOffsetResetBtn?.addEventListener('click', () => {
    const cur = player.currentTrack();
    if (cur) {
      setLyricsOffsetMs(cur.id, 0);
      showToast('已重置歌词时间偏移');
    }
  });
  els.stageFontSizeBtn?.addEventListener('click', cycleLyricsFontScale);
  els.stageSimpToggleBtn?.addEventListener('click', toggleLyricsScript);
  els.stageTransToggleBtn?.addEventListener('click', toggleLyricsTranslation);
  els.stageFocusToggleBtn?.addEventListener('click', toggleLyricsFocusMode);
  els.stageEditLyricsBtn?.addEventListener('click', () => openLyricsEditorModal(player.currentTrack()));
  els.stageRefetchLyricsBtn?.addEventListener('click', async () => {
    const cur = player.currentTrack();
    if (!cur) return;
    const prevRaw = state.lyrics?.raw || '';
    els.stageRefetchLyricsBtn.disabled = true;
    els.stageRefetchLyricsBtn.textContent = '匹配中…';
    try {
      await loadLyrics(cur.id, true, cur, { force: true });
      const nextRaw = state.lyrics?.raw || '';
      if (nextRaw && nextRaw !== prevRaw) {
        setLyricsOffsetMs(cur.id, 0);
      }
      showToast(state.lyricsModel.entries.length || state.lyrics.raw ? '已重新匹配在线歌词' : '未找到更匹配的歌词', state.lyricsModel.entries.length || state.lyrics.raw ? 'success' : 'info');
    } catch (err) {
      showToast(`歌词搜索失败: ${err.message}`, 'error');
    } finally {
      els.stageRefetchLyricsBtn.disabled = false;
      els.stageRefetchLyricsBtn.textContent = '重搜';
    }
  });
  els.stageStarBtn?.addEventListener('click', () => {
    const cur = player.currentTrack();
    if (cur) toggleStarTrack(cur.id, cur).catch((err) => showToast(err.message, 'error'));
  });
  els.stageSeekBar?.addEventListener('pointerdown', () => { state.isSeeking = true; });
  els.stageSeekBar?.addEventListener('pointerup', () => { state.isSeeking = false; });
  els.stageSeekBar?.addEventListener('pointercancel', () => { state.isSeeking = false; });
  els.stageSeekBar?.addEventListener('change', (e) => {
    state.isSeeking = false;
    const ratio = Number(e.target.value) / 1000;
    updateRangeFill(els.stageSeekBar, ratio);
    player.seekRatio(ratio);
  });
  els.stageSeekBar?.addEventListener('input', (e) => {
    const ratio = Number(e.target.value) / 1000;
    updateRangeFill(els.stageSeekBar, ratio);
    if (!state.isSeeking) {
      player.seekRatio(ratio);
    }
  });

  // Command Palette events
  els.cmdPaletteBackdrop?.addEventListener('click', (e) => {
    if (e.target === els.cmdPaletteBackdrop) closeCmdPalette();
  });
  let cmdTimer;
  els.cmdPaletteInput?.addEventListener('input', (e) => {
    clearTimeout(cmdTimer);
    cmdTimer = setTimeout(() => renderCmdPalette(e.target.value), 120);
  });
  els.cmdPaletteInput?.addEventListener('keydown', (e) => {
    if (e.isComposing || e.keyCode === 229) return;
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      if (state.cmdItems.length) {
        state.cmdActiveIdx = (state.cmdActiveIdx + 1) % state.cmdItems.length;
        highlightCmdItem();
      }
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      if (state.cmdItems.length) {
        state.cmdActiveIdx = (state.cmdActiveIdx - 1 + state.cmdItems.length) % state.cmdItems.length;
        highlightCmdItem();
      }
    } else if (e.key === 'Enter') {
      e.preventDefault();
      const item = state.cmdItems[state.cmdActiveIdx];
      if (item) execCmdItem(item, { shiftKey: e.shiftKey });
    } else if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      closeCmdPalette();
    }
  });

  // Multi-Select Batch Action Bar
  els.batchClearBtn?.addEventListener('click', clearSelection);
  els.batchPlayNextBtn?.addEventListener('click', () => {
    const picked = getSelectedTracks();
    if (!picked.length) return;
    for (let i = picked.length - 1; i >= 0; i--) {
      player.playNext(picked[i]);
    }
    showToast(`已将 ${picked.length} 首歌曲插队到下一首`, 'success');
    clearSelection();
  });
  els.batchAddQueueBtn?.addEventListener('click', () => {
    const picked = getSelectedTracks();
    if (!picked.length) return;
    picked.forEach((tr) => player.addToQueue(tr));
    showToast(`已将 ${picked.length} 首歌曲加入待播队列`, 'success');
    clearSelection();
  });
  els.batchAddPlBtn?.addEventListener('click', () => {
    const picked = getSelectedTracks();
    if (picked.length) openBatchAddToPlaylistModal(picked.map((t) => t.id));
  });
  els.batchCacheBtn?.addEventListener('click', async () => {
    const picked = getSelectedTracks();
    if (!picked.length) return;
    showToast(`开始批量离线缓存 ${picked.length} 首歌曲…`);
    let ok = 0;
    for (const tr of picked) {
      try {
        if (!offline.isCached(tr.id)) {
          await offline.cacheTrack(tr, player.quality);
        }
        ok++;
      } catch {
        // continue remaining tracks
      }
    }
    els.viewContainer.querySelectorAll('.track-row').forEach((row) => {
      const tid = row.dataset.trackId;
      const titleRow = row.querySelector('.track-title-row');
      if (titleRow && tid && offline.isCached(tid) && !titleRow.querySelector('.track-cached-tag')) {
        const tag = document.createElement('span');
        tag.className = 'track-cached-tag';
        tag.title = '已离线缓存，断网可播';
        tag.textContent = '✓';
        titleRow.appendChild(tag);
      }
    });
    renderNowPlaying();
    showToast(`已完成 ${ok}/${picked.length} 首离线缓存`, 'success');
    clearSelection();
  });

  const handleSearch = (val, { commitHistory = false } = {}) => {
    const trimmed = String(val || '').trim();
    state.search = trimmed;
    if (commitHistory && trimmed) saveSearchHistory(trimmed);
    const onSearch = state.view === 'search';
    navigate('search', { q: trimmed }, { replaceState: onSearch, silent: onSearch });
  };
  const bindSearchInput = (inputEl) => {
    if (!inputEl) return;
    inputEl.addEventListener('compositionstart', () => { state.searchComposing = true; });
    inputEl.addEventListener('compositionend', (e) => {
      state.searchComposing = false;
      const val = e.target.value;
      if (e.target !== els.globalSearch && els.globalSearch) els.globalSearch.value = val;
      if (e.target !== els.mobileSearchInput && els.mobileSearchInput) els.mobileSearchInput.value = val;
      if (state.view === 'search') state.search = String(val || '').trim();
    });
    inputEl.addEventListener('input', (e) => {
      if (state.searchComposing) return;
      const val = e.target.value;
      if (e.target !== els.globalSearch && els.globalSearch) els.globalSearch.value = val;
      if (e.target !== els.mobileSearchInput && els.mobileSearchInput) els.mobileSearchInput.value = val;
      if (state.view === 'search') state.search = String(val || '').trim();
    });
    inputEl.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && !state.searchComposing) {
        e.preventDefault();
        handleSearch(inputEl.value, { commitHistory: true });
      }
    });
  };
  bindSearchInput(els.globalSearch);
  bindSearchInput(els.mobileSearchInput);
  $('identifyClipBtn')?.addEventListener('click', openIdentifyModal);
  $('mobileIdentifyClipBtn')?.addEventListener('click', openIdentifyModal);

  els.sidebarImportPlBtn?.addEventListener('click', openImportPlaylistModal);
  els.newPlaylistBtn?.addEventListener('click', openNewPlaylistModal);

  // Global capturing image error fallback for all cover/avatar thumbnails
  document.addEventListener('error', (e) => {
    const img = e.target;
    if (!img || img.tagName !== 'IMG') return;
    if (img.dataset.fallbackApplied === '1') return;
    img.dataset.fallbackApplied = '1';
    img.src = COVER_FALLBACK_URI;
  }, true);

  els.playerIdleShuffleBtn?.addEventListener('click', async () => {
    try {
      let list = state.tracksCache && state.tracksCache.length ? state.tracksCache : [];
      if (!list.length) {
        const res = await api.tracks({ limit: 200, offset: 0 });
        list = res.tracks || [];
      }
      if (!list.length) {
        showToast('曲库中暂无可播放歌曲', 'info');
        return;
      }
      playPlayableTracks(list, { shuffle: true });
    } catch (err) {
      showToast(`随机播放失败: ${err.message}`, 'error');
    }
  });
  syncPlayerIdleState();
  syncPlayerStarBtn();

  (els.playerCoverWrap || els.playerCover).addEventListener('click', () => openStage());
  els.playerTitle?.closest('.player-meta')?.addEventListener('click', (e) => {
    if (window.innerWidth > 720) return;
    if (e.target.closest('button, a')) return;
    openStage();
  });
  els.playerStarBtn.addEventListener('click', () => {
    const cur = player.currentTrack();
    if (cur) toggleStarTrack(cur.id, cur).catch((err) => showToast(err.message, 'error'));
  });

  els.playPauseBtn.addEventListener('click', () => player.togglePlay());
  els.prevBtn.addEventListener('click', () => player.prev());
  els.skipBack15Btn?.addEventListener('click', () => player.skipBy(-15));
  els.skipFwd30Btn?.addEventListener('click', () => player.skipBy(30));
  els.nextBtn.addEventListener('click', () => player.next());
  syncPodcastControls();
  els.shuffleBtn.addEventListener('click', () => {
    const on = player.toggleShuffle();
    els.shuffleBtn.classList.toggle('active', on);
    syncStageControls();
  });
  els.repeatBtn.addEventListener('click', () => {
    const mode = player.cycleRepeat();
    syncStageControls();
    showToast(mode === 'one' ? '单曲循环' : mode === 'all' ? '列表循环' : '关闭循环');
  });
  els.seekBar.addEventListener('pointerdown', () => { state.isSeeking = true; });
  els.seekBar.addEventListener('pointerup', () => { state.isSeeking = false; });
  els.seekBar.addEventListener('pointercancel', () => { state.isSeeking = false; });
  els.seekBar.addEventListener('change', (e) => {
    state.isSeeking = false;
    const ratio = Number(e.target.value) / 1000;
    updateRangeFill(els.seekBar, ratio);
    player.seekRatio(ratio);
  });
  els.seekBar.addEventListener('input', (e) => {
    const ratio = Number(e.target.value) / 1000;
    updateRangeFill(els.seekBar, ratio);
    const dur = player.audio.duration;
    if (Number.isFinite(dur) && dur > 0) {
      els.currentTime.textContent = formatTime(ratio * dur);
    }
    if (!state.isSeeking) {
      player.seekRatio(ratio);
    }
  });
  els.seekBarWrap?.addEventListener('mousemove', (e) => {
    const dur = player.audio.duration;
    if (!els.seekTooltip || !Number.isFinite(dur) || dur <= 0) return;
    const rect = els.seekBar.getBoundingClientRect();
    const ratio = Math.max(0, Math.min(1, (e.clientX - rect.left) / Math.max(1, rect.width)));
    els.seekTooltip.textContent = formatTime(ratio * dur);
    els.seekTooltip.style.left = `${(ratio * 100).toFixed(2)}%`;
    els.seekTooltip.classList.remove('hidden');
  });
  els.seekBarWrap?.addEventListener('mouseleave', () => {
    els.seekTooltip?.classList.add('hidden');
  });
  els.volumeBar.addEventListener('input', (e) => {
    const v = Number(e.target.value);
    player.setVolume(v);
    syncStageControls();
  });
  els.volumeWrap?.addEventListener('wheel', (e) => {
    e.preventDefault();
    const delta = e.deltaY < 0 ? 0.05 : -0.05;
    const nextV = Math.max(0, Math.min(1, Number((player.volume + delta).toFixed(2))));
    player.setVolume(nextV);
    syncStageControls();
  }, { passive: false });
  els.muteBtn.addEventListener('click', () => {
    player.toggleMute();
    syncStageControls();
  });
  els.sleepTimerBtn?.addEventListener('click', (e) => {
    e.stopPropagation();
    closeAllPopovers('sleep');
    const willOpen = els.sleepPopover?.classList.contains('hidden');
    els.sleepPopover?.classList.toggle('hidden', !willOpen);
    els.sleepTimerBtn.classList.toggle('popover-open', !!willOpen);
    els.sleepTimerBtn.setAttribute('aria-expanded', String(Boolean(willOpen)));
    if (willOpen) renderSleepPopover();
  });
  els.audioEqBtn?.addEventListener('click', (e) => {
    e.stopPropagation();
    closeAllPopovers('audioEq');
    const willOpen = els.audioEqPopover?.classList.contains('hidden');
    els.audioEqPopover?.classList.toggle('hidden', !willOpen);
    els.audioEqBtn.classList.toggle('popover-open', !!willOpen);
    els.audioEqBtn.setAttribute('aria-expanded', String(Boolean(willOpen)));
    if (willOpen) renderAudioEqPopover();
  });
  els.downloadQueueBtn?.addEventListener('click', (e) => {
    e.stopPropagation();
    closeAllPopovers('downloadQueue');
    const willOpen = els.downloadQueuePopover?.classList.contains('hidden');
    els.downloadQueuePopover?.classList.toggle('hidden', !willOpen);
    els.downloadQueueBtn.setAttribute('aria-expanded', String(Boolean(willOpen)));
    if (willOpen) {
      renderDownloadQueuePopover();
      refreshDownloadJobs();
    }
  });

  els.lyricsToggleBtn.addEventListener('click', () => {
    if (!els.sideDrawer.classList.contains('hidden') && state.drawerTab === 'lyrics') closeDrawer();
    else openDrawer('lyrics');
  });
  els.queueToggleBtn.addEventListener('click', () => {
    if (!els.sideDrawer.classList.contains('hidden') && state.drawerTab === 'queue') closeDrawer();
    else openDrawer('queue');
  });
  els.closeDrawerBtn.addEventListener('click', closeDrawer);
  document.querySelectorAll('.drawer-tab').forEach((btn) => {
    btn.addEventListener('click', () => openDrawer(btn.dataset.drawer));
  });

  const toggleQualityPopoverFromBtn = (e) => {
    e.stopPropagation();
    closeAllPopovers('quality');
    const willOpen = els.qualityPopover?.classList.contains('hidden');
    els.qualityPopover?.classList.toggle('hidden', !willOpen);
    els.qualityBadgeBtn?.classList.toggle('active', !!willOpen);
    els.qualityBadgeBtn?.setAttribute('aria-expanded', String(Boolean(willOpen)));
    if (willOpen) renderQualityPopover();
  };
  els.qualityBadgeBtn?.addEventListener('click', toggleQualityPopoverFromBtn);
  els.playerQualityChip?.addEventListener('click', toggleQualityPopoverFromBtn);
  els.stageQualityPill?.addEventListener('click', toggleQualityPopoverFromBtn);
  els.connectToggleBtn.addEventListener('click', (e) => {
    e.stopPropagation();
    closeAllPopovers('connect');
    els.connectPopover.classList.toggle('hidden');
    els.connectToggleBtn.setAttribute('aria-expanded', String(!els.connectPopover.classList.contains('hidden')));
    renderConnectPopover();
  });
  document.addEventListener('click', (e) => {
    if (els.qualityPopover && !els.qualityPopover.classList.contains('hidden') && !e.target.closest('#qualityPopover') && !e.target.closest('#qualityBadgeBtn') && !e.target.closest('#nowQualityBtn') && !e.target.closest('#playerQualityChip') && !e.target.closest('#stageQualityPill')) {
      closeQualityPopover();
    }
    if (els.sleepPopover && !els.sleepPopover.classList.contains('hidden') && !e.target.closest('#sleepPopover') && !e.target.closest('#sleepTimerBtn') && !e.target.closest('#stageSleepBtn')) {
      closeSleepPopover();
    }
    if (els.audioEqPopover && !els.audioEqPopover.classList.contains('hidden') && !e.target.closest('#audioEqPopover') && !e.target.closest('#audioEqBtn') && !e.target.closest('#stageSpeedBtn')) {
      closeAudioEqPopover();
    }
    if (els.downloadQueuePopover && !els.downloadQueuePopover.classList.contains('hidden') && !e.target.closest('#downloadQueuePopover') && !e.target.closest('#downloadQueueBtn')) {
      closeDownloadQueuePopover();
    }
    if (!els.connectPopover.classList.contains('hidden') && !e.target.closest('#connectPopover') && !e.target.closest('#connectToggleBtn') && !e.target.closest('#stageConnectBtn') && !e.target.closest('#remoteControlBanner')) {
      els.connectPopover.classList.add('hidden');
      renderConnectPopover();
    }
    if (els.contextMenu && !els.contextMenu.classList.contains('hidden') && !e.target.closest('#contextMenu')) {
      closeContextMenu();
    }
    if (
      state.selectedTrackIds.size &&
      e.target.closest('#mainScroll') &&
      !e.target.closest('.track-row') &&
      !e.target.closest('#batchActionBar') &&
      !e.target.closest('#contextMenu') &&
      !e.target.closest('#modalCard')
    ) {
      clearSelection();
    }
  });
  window.addEventListener('resize', closeContextMenu);

  els.modalBackdrop.addEventListener('click', (e) => {
    if (e.target === els.modalBackdrop) closeModal();
  });

  window.addEventListener('keydown', (e) => {
    if (e.isComposing || e.keyCode === 229) return;
    if (e.defaultPrevented) return;
    if (els.authGate && !els.authGate.classList.contains('hidden')) return;
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      if (state.cmdOpen) closeCmdPalette();
      else openCmdPalette();
      return;
    }
    if ((e.metaKey || e.ctrlKey) && e.key === ',') {
      e.preventDefault();
      navigate('settings');
      return;
    }
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'b') {
      e.preventDefault();
      applySidebarCollapse(!state.sidebarCollapsed);
      return;
    }
    if (e.key === 'Escape') {
      const hadPopover = closeAllPopovers();
      const hadContextMenu = Boolean(els.contextMenu && !els.contextMenu.classList.contains('hidden'));
      closeContextMenu();
      if (hadPopover || hadContextMenu) {
        e.preventDefault();
        return;
      }
      if (state.cmdOpen) closeCmdPalette();
      else if (!els.modalBackdrop.classList.contains('hidden')) closeModal();
      else if (state.stageOpen) closeStage();
      else if (!els.sideDrawer.classList.contains('hidden')) closeDrawer();
      else if (state.selectedTrackIds.size) clearSelection();
      return;
    }
    if (!els.modalBackdrop.classList.contains('hidden')) {
      if (e.key === 'Tab' && els.modalCard) {
        const focusables = Array.from(
          els.modalCard.querySelectorAll('a[href], button:not([disabled]), input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])')
        ).filter((el) => el.offsetParent !== null);
        if (focusables.length) {
          const first = focusables[0];
          const last = focusables[focusables.length - 1];
          if (e.shiftKey) {
            if (document.activeElement === first || !els.modalCard.contains(document.activeElement)) {
              e.preventDefault();
              last.focus();
            }
          } else if (document.activeElement === last || !els.modalCard.contains(document.activeElement)) {
            e.preventDefault();
            first.focus();
          }
        }
        return;
      }
      const guideEl = els.modalCard?.querySelector('.welcome-guide');
      if (guideEl) {
        const curStep = Number(guideEl.dataset.welcomeStep || 0);
        const total = Number(guideEl.dataset.welcomeTotal || 4);
        if (e.key === 'ArrowRight' && curStep < total - 1) {
          e.preventDefault();
          openWelcomeGuide(curStep + 1);
          return;
        }
        if (e.key === 'ArrowLeft' && curStep > 0) {
          e.preventDefault();
          openWelcomeGuide(curStep - 1);
          return;
        }
      }
    }
    if (['INPUT', 'TEXTAREA', 'SELECT'].includes(document.activeElement?.tagName)) return;

    if (e.altKey && e.key === 'ArrowLeft') {
      e.preventDefault();
      goBack();
      return;
    }
    if (e.altKey && e.key === 'ArrowRight') {
      e.preventDefault();
      goForward();
      return;
    }
    if (e.code === 'Space') {
      e.preventDefault();
      player.togglePlay();
    } else if (e.key.toLowerCase() === 'f') {
      e.preventDefault();
      if (state.stageOpen) closeStage();
      else openStage();
    } else if (e.key === '/') {
      e.preventDefault();
      const pageInput = $('searchPageInput');
      if (state.view === 'search' && pageInput) {
        pageInput.focus();
        pageInput.select();
      } else if (state.sidebarCollapsed) {
        navigate('search', { q: state.search || '' }, { focusSearchInput: true });
      } else {
        els.globalSearch?.focus();
        els.globalSearch?.select();
      }
    } else if (e.key === '?' || (e.shiftKey && e.key === '/')) {
      e.preventDefault();
      openShortcutsModal();
    } else if (e.shiftKey && e.key === 'ArrowRight') {
      e.preventDefault();
      player.next();
    } else if (e.shiftKey && e.key === 'ArrowLeft') {
      e.preventDefault();
      player.prev();
    } else if (e.key === 'ArrowRight') {
      e.preventDefault();
      player.seekSeconds((player.audio.currentTime || 0) + 5);
    } else if (e.key === 'ArrowLeft') {
      e.preventDefault();
      player.seekSeconds(Math.max(0, (player.audio.currentTime || 0) - 5));
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      const v = Math.min(1, Number((player.volume + 0.05).toFixed(2)));
      player.setVolume(v);
      els.volumeBar.value = String(v);
      updateRangeFill(els.volumeBar, v);
      syncStageControls();
    } else if (e.key === 'ArrowDown') {
      e.preventDefault();
      const v = Math.max(0, Number((player.volume - 0.05).toFixed(2)));
      player.setVolume(v);
      els.volumeBar.value = String(v);
      updateRangeFill(els.volumeBar, v);
      syncStageControls();
    } else if (e.key.toLowerCase() === 'm') {
      const muted = player.toggleMute();
      els.muteBtn.classList.toggle('active', muted);
      updateRangeFill(els.volumeBar, muted ? 0 : player.volume);
      syncStageControls();
    } else if (e.key.toLowerCase() === 's') {
      const on = player.toggleShuffle();
      els.shuffleBtn.classList.toggle('active', on);
      syncStageControls();
    } else if (e.key.toLowerCase() === 'r') {
      const mode = player.cycleRepeat();
      els.repeatBtn.classList.toggle('active', mode !== 'off');
      els.repeatBtn.title = `循环模式：${mode}`;
      syncStageControls();
      showToast(mode === 'one' ? '单曲循环' : mode === 'all' ? '列表循环' : '关闭循环');
    } else if (e.key.toLowerCase() === 'l') {
      if (!els.sideDrawer.classList.contains('hidden') && state.drawerTab === 'lyrics') closeDrawer();
      else openDrawer('lyrics');
    } else if (e.key.toLowerCase() === 'q') {
      if (!els.sideDrawer.classList.contains('hidden') && state.drawerTab === 'queue') closeDrawer();
      else openDrawer('queue');
    } else if (e.key.toLowerCase() === 'n') {
      if (!els.sideDrawer.classList.contains('hidden') && state.drawerTab === 'now') closeDrawer();
      else openDrawer('now');
    }
  });
}

function resolveAvatarSrc(user) {
  if (!user?.hasAvatar || !user?.avatarUrl) return '';
  const base = String(user.avatarUrl);
  if (!state.avatarCacheBust) return base;
  const sep = base.includes('?') ? '&' : '?';
  return `${base}${sep}t=${state.avatarCacheBust}`;
}

function buildDefaultAvatarSvg(size = 18) {
  return `<svg viewBox="0 0 24 24" width="${size}" height="${size}" aria-hidden="true"><path fill="currentColor" d="M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8zm0 2c-3.33 0-10 1.67-10 5v2h20v-2c0-3.33-6.67-5-10-5z"/></svg>`;
}

function buildUserAvatarInnerHTML(user, iconSize = 18) {
  const src = resolveAvatarSrc(user);
  if (src) {
    return `<img src="${escapeHtml(src)}" alt="${escapeHtml(user?.username || '头像')}" />`;
  }
  return buildDefaultAvatarSvg(iconSize);
}

function bindAvatarImgFallback(containerEl, iconSize = 18) {
  if (!containerEl) return;
  const img = containerEl.querySelector('img');
  if (!img) return;
  img.addEventListener('error', () => {
    containerEl.innerHTML = buildDefaultAvatarSvg(iconSize);
  }, { once: true });
}

function syncUserAvatarUI(user = state.auth?.user) {
  const src = resolveAvatarSrc(user);
  const hasImg = Boolean(src);
  if (els.userAvatarImg && els.userAvatarFallback) {
    if (hasImg) {
      els.userAvatarImg.onerror = () => {
        els.userAvatarImg.classList.add('hidden');
        els.userAvatarFallback.classList.remove('hidden');
        els.userMenuBtn?.classList.remove('has-avatar');
      };
      els.userAvatarImg.src = src;
      els.userAvatarImg.classList.remove('hidden');
      els.userAvatarFallback.classList.add('hidden');
      els.userMenuBtn?.classList.add('has-avatar');
    } else {
      els.userAvatarImg.onerror = null;
      els.userAvatarImg.removeAttribute('src');
      els.userAvatarImg.classList.add('hidden');
      els.userAvatarFallback.classList.remove('hidden');
      els.userMenuBtn?.classList.remove('has-avatar');
    }
  }
  const showUserHeader = Boolean(state.auth?.authenticated && user);
  if (els.menuUserInfo) {
    els.menuUserInfo.classList.toggle('hidden', !showUserHeader);
    if (showUserHeader) {
      const roleLabel = user.role === 'admin' ? '管理员' : '听众';
      els.menuUserInfo.innerHTML = `
        <div class="menu-user-row">
          <div class="menu-user-avatar" id="menuUserAvatarSlot">${buildUserAvatarInnerHTML(user, 18)}</div>
          <div>
            <strong>${escapeHtml(user.username || 'admin')}</strong>
            <span>${roleLabel}</span>
          </div>
          <button type="button" class="menu-avatar-btn" id="menuChangeAvatarBtn">更换头像</button>
        </div>`;
      bindAvatarImgFallback($('menuUserAvatarSlot'), 18);
      $('menuChangeAvatarBtn')?.addEventListener('click', (e) => {
        e.stopPropagation();
        closeUserMenu();
        openAvatarUploadModal();
      });
    } else {
      els.menuUserInfo.innerHTML = '';
    }
  }
  const settingsSlot = $('settingsAvatarSlot');
  if (settingsSlot && user) {
    settingsSlot.innerHTML = buildUserAvatarInnerHTML(user, 18);
    bindAvatarImgFallback(settingsSlot, 18);
  }
}

function openAvatarUploadModal() {
  const user = state.auth?.user || { username: 'admin', role: isAdminUser() ? 'admin' : 'listener', hasAvatar: false, avatarUrl: '' };
  const hasAvatar = Boolean(user.hasAvatar && user.avatarUrl);
  const MAX_AVATAR_BYTES = 4 * 1024 * 1024;
  const ALLOWED_MIMES = new Set(['image/jpeg', 'image/png', 'image/webp']);
  let selectedFile = null;
  let previewObjectUrl = null;

  const revokePreview = () => {
    if (previewObjectUrl) {
      try { URL.revokeObjectURL(previewObjectUrl); } catch {}
      previewObjectUrl = null;
    }
  };

  openModal(`
    <h3 style="margin:0 0 6px">更换个人头像</h3>
    <p class="panel-desc" style="margin:0 0 12px">支持 JPG、PNG、WebP 图片，文件不超过 4 MB。</p>
    <div class="avatar-modal-preview" id="avatarModalPreview">${buildUserAvatarInnerHTML(user, 40)}</div>
    <input id="avatarFileInput" type="file" accept="image/jpeg,image/png,image/webp" hidden />
    <div style="display:flex;justify-content:center;margin-bottom:14px">
      <button type="button" class="btn btn-secondary btn-sm" id="avatarPickFileBtn">选择图片</button>
    </div>
    <div id="avatarModalHint" class="source-meta" style="text-align:center;margin-bottom:14px"></div>
    <div class="modal-actions" style="justify-content:space-between;flex-wrap:wrap">
      <div>
        ${hasAvatar ? '<button type="button" class="btn btn-danger btn-sm" id="avatarDeleteBtn">恢复默认</button>' : ''}
      </div>
      <div style="display:flex;gap:8px">
        <button type="button" class="btn btn-ghost" id="avatarCancelBtn">取消</button>
        <button type="button" class="btn btn-primary" id="avatarSaveBtn" disabled>保存头像</button>
      </div>
    </div>
  `, { onClose: revokePreview });

  bindAvatarImgFallback($('avatarModalPreview'), 40);
  const fileInput = $('avatarFileInput');
  const previewEl = $('avatarModalPreview');
  const hintEl = $('avatarModalHint');
  const saveBtn = $('avatarSaveBtn');
  const delBtn = $('avatarDeleteBtn');

  $('avatarCancelBtn')?.addEventListener('click', closeModal);
  $('avatarPickFileBtn')?.addEventListener('click', () => fileInput?.click());

  fileInput?.addEventListener('change', (e) => {
    const file = e.target?.files?.[0];
    e.target.value = '';
    if (!file) return;
    const extOk = /\.(jpe?g|png|webp)$/i.test(file.name || '');
    if (file.type && !ALLOWED_MIMES.has(file.type.toLowerCase()) && !extOk) {
      showToast('仅支持 JPG、PNG、WebP 格式图片', 'error');
      return;
    }
    if (!file.type && !extOk) {
      showToast('仅支持 JPG、PNG、WebP 格式图片', 'error');
      return;
    }
    if (file.size > MAX_AVATAR_BYTES) {
      showToast('图片大小不能超过 4 MB', 'error');
      return;
    }
    revokePreview();
    selectedFile = file;
    previewObjectUrl = URL.createObjectURL(file);
    if (previewEl) {
      previewEl.innerHTML = `<img src="${previewObjectUrl}" alt="头像预览" />`;
    }
    if (hintEl) {
      hintEl.textContent = `${file.name}（${(file.size / 1024).toFixed(0)} KB）`;
    }
    if (saveBtn) saveBtn.disabled = false;
  });

  saveBtn?.addEventListener('click', async () => {
    if (!selectedFile) return;
    saveBtn.disabled = true;
    saveBtn.textContent = '上传中…';
    if (delBtn) delBtn.disabled = true;
    try {
      const res = await api.uploadAvatar(selectedFile);
      if (!state.auth.user) state.auth.user = { ...user };
      state.auth.user.hasAvatar = Boolean(res?.hasAvatar);
      state.auth.user.avatarUrl = res?.avatarUrl || '';
      state.avatarCacheBust = Date.now();
      syncUserAvatarUI(state.auth.user);
      closeModal();
      showToast('头像已更新', 'success');
      if (state.view === 'settings') renderSettings({ preserveScroll: true });
    } catch (err) {
      showToast(`上传头像失败: ${err.message}`, 'error');
      saveBtn.disabled = false;
      saveBtn.textContent = '保存头像';
      if (delBtn) delBtn.disabled = false;
    }
  });

  delBtn?.addEventListener('click', async () => {
    delBtn.disabled = true;
    delBtn.textContent = '恢复中…';
    if (saveBtn) saveBtn.disabled = true;
    try {
      const res = await api.deleteAvatar();
      if (!state.auth.user) state.auth.user = { ...user };
      state.auth.user.hasAvatar = Boolean(res?.hasAvatar);
      state.auth.user.avatarUrl = res?.avatarUrl || '';
      state.avatarCacheBust = Date.now();
      syncUserAvatarUI(state.auth.user);
      closeModal();
      showToast('已恢复默认头像', 'success');
      if (state.view === 'settings') renderSettings({ preserveScroll: true });
    } catch (err) {
      showToast(`恢复默认头像失败: ${err.message}`, 'error');
      delBtn.disabled = false;
      delBtn.textContent = '恢复默认';
      if (saveBtn && selectedFile) saveBtn.disabled = false;
    }
  });
}

function syncAuthUI() {
  const auth = state.auth || { enabled: false, authenticated: true, user: null };
  const showLogout = Boolean(auth.enabled && auth.authenticated && auth.user);
  syncUserAvatarUI(auth.user);
  const isAdmin = isAdminUser();
  if (els.menuSettingsBtn) {
    els.menuSettingsBtn.textContent = isAdmin ? '媒体库与设置' : '偏好设置';
  }
  els.menuLogoutSep?.classList.toggle('hidden', !showLogout);
  els.menuLogoutBtn?.classList.toggle('hidden', !showLogout);
}

function clearSessionUI() {
  try { connect.disconnect(); } catch {}
  try { player.audio.pause(); } catch {}
  closeModal();
  closeCmdPalette();
  closeContextMenu();
  closeAllPopovers();
  stopDownloadPolling();
  stopScanPolling();
  state.remoteState = null;
  renderRemoteControlBanner();
  if (state.stageOpen) closeStage();
  state.playlists = [];
  state.smartPlaylists = [];
  state.starredIds.clear();
  state.starredCanonicalKeys.clear();
  state.searchCache = null;
  state.selectedTrackIds.clear();
  state.currentTrackList = [];
  state.upgradeBackupsByTrack.clear();
  state.upgradeBackupsData = null;
  state._refreshSettingsBackups = null;
  if (els.sidebarPlaylists) els.sidebarPlaylists.innerHTML = '';
  if (els.viewContainer) els.viewContainer.innerHTML = '';
}

function showAuthGate(message = '') {
  if (!els.authGate) return;
  els.authGate.classList.remove('hidden');
  if (els.authError) {
    els.authError.textContent = message;
    els.authError.classList.toggle('hidden', !message);
  }
  setTimeout(() => els.authUsername?.focus(), 40);
}

function hideAuthGate() {
  els.authGate?.classList.add('hidden');
  if (els.authError) {
    els.authError.textContent = '';
    els.authError.classList.add('hidden');
  }
  if (els.authPassword) els.authPassword.value = '';
}

async function loadAuthenticatedApp() {
  syncAudioEqUI();
  if (!state.isOffline) {
    connect.connect();
    if (isAdminUser()) {
      api.scanStatus().then((st) => {
        if (st?.running) startScanStatusPolling({ notifyOnFinish: true });
      }).catch(() => {});
      refreshDownloadJobs().catch(() => {});
      refreshUpgradeBackupsCache().catch(() => {});
    }
  }
  await Promise.all([
    refreshSidebarPlaylists().catch(() => {}),
    refreshStarredIds().catch(() => {}),
  ]);
  await restorePlaybackSession().catch(() => {});
  const initial = parseRouteHash();
  if (state.isOffline && initial.view === 'home' && offline.listCached().length > 0) {
    await navigate('offline', {}, { fromHash: true });
  } else {
    await navigate(initial.view, initial.params, { fromHash: true });
  }
  let guideSeen = false;
  try {
    guideSeen = localStorage.getItem('openmusic-welcome-guide-seen') === '1';
  } catch {
    guideSeen = true;
  }
  if (!guideSeen && !state.isOffline && window.innerWidth >= 720) {
    markWelcomeGuideSeen();
    setTimeout(() => openWelcomeGuide(0), 420);
  }
}

async function boot() {
  initTheme();
  initAccent();
  applySidebarCollapse(localStorage.getItem('openmusic-sidebar-collapsed') === '1');
  syncVolumeUI();
  syncRepeatButtons();
  syncSleepTimerUI();
  bindEvents();

  // Default-open the right Now Playing panel immediately on desktop (no network delay)
  if (window.innerWidth > 960 && localStorage.getItem('openmusic-now-playing-view') !== '0') {
    openDrawer('now');
  }

  state.isOffline = typeof navigator !== 'undefined' && navigator.onLine === false;
  syncOfflineUI();
  window.addEventListener('auralis-offline-change', () => {
    syncOfflineUI();
    if (state.view === 'offline') renderOfflineLibrary({ preserveScroll: true });
  });
  window.addEventListener('offline', () => setOfflineMode(true));
  window.addEventListener('online', () => tryReconnectServer());
  els.offlineBannerLibBtn?.addEventListener('click', () => navigate('offline'));
  els.offlineBannerRetryBtn?.addEventListener('click', () => tryReconnectServer());

  window.addEventListener('auralis-auth-required', () => {
    clearSessionUI();
    state.auth = { enabled: true, authenticated: false, user: null };
    syncAuthUI();
    showAuthGate('登录会话已过期，请重新登录');
  });

  els.authLoginForm?.addEventListener('submit', async (e) => {
    e.preventDefault();
    const username = String(els.authUsername?.value || '').trim();
    const password = String(els.authPassword?.value || '');
    if (!username || !password) return;
    if (els.authSubmitBtn) { els.authSubmitBtn.disabled = true; els.authSubmitBtn.textContent = '登录中…'; }
    if (els.authError) els.authError.classList.add('hidden');
    try {
      const res = await api.authLogin(username, password);
      state.auth = { enabled: true, authenticated: true, user: res.user || { username, role: 'listener' } };
      syncAuthUI();
      hideAuthGate();
      showToast(`欢迎回来，${state.auth.user.username}`, 'success');
      await loadAuthenticatedApp();
    } catch (err) {
      if (els.authError) {
        els.authError.textContent = err.message || '用户名或密码错误';
        els.authError.classList.remove('hidden');
      }
    } finally {
      if (els.authSubmitBtn) { els.authSubmitBtn.disabled = false; els.authSubmitBtn.textContent = '登录'; }
    }
  });

  els.menuLogoutBtn?.addEventListener('click', async () => {
    closeUserMenu();
    try { await api.authLogout(); } catch {}
    clearSessionUI();
    state.auth = { enabled: true, authenticated: false, user: null };
    syncAuthUI();
    showAuthGate('已退出登录');
  });

  window.addEventListener('popstate', () => {
    if (state._ignoringStagePop) {
      state._ignoringStagePop = false;
      return;
    }
    if (state.stageOpen) {
      closeStage({ fromPopState: true });
      return;
    }
    const route = parseRouteHash();
    const scrollTop = syncHistoryFromPopState(route);
    navigate(route.view, route.params, { fromHash: true, fromHistory: true, scrollTop });
  });
  window.addEventListener('beforeunload', () => savePlaybackSession(true));
  window.addEventListener('pagehide', () => savePlaybackSession(true));
  document.addEventListener('visibilitychange', () => {
    if (document.hidden) savePlaybackSession(true);
  });
  syncPodcastsVisibility();
  renderConnectPopover();
  syncQualityBadge();
  if ('serviceWorker' in navigator) {
    navigator.serviceWorker.register('/sw.js').catch(() => {});
  }

  // Check auth state before fetching library data (falls back smoothly to offline library if server is unreachable)
  try {
    const authInfo = await api.authMe();
    state.auth = {
      enabled: Boolean(authInfo?.authEnabled),
      authenticated: Boolean(authInfo?.authenticated),
      user: authInfo?.user || null,
    };
    syncAuthUI();
    if (state.auth.enabled && !state.auth.authenticated) {
      showAuthGate();
      return;
    }
  } catch {
    setOfflineMode(true, { silent: true });
  }

  await loadAuthenticatedApp();
}

boot();
