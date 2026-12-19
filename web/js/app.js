import { api } from './api.js';
import { applyAmbientColor, defaultAccentRGB, extractCoverColor } from './color.js';
import { ConnectClient } from './connect.js';
import { findActiveLyricIndex, formatTime } from './lrc.js';
import { OfflineCacheManager } from './offline.js';
import { Player } from './player.js';

const offline = new OfflineCacheManager();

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

const state = {
  view: 'home',
  homeFilter: 'all', // all | smart | albums | tracks | starred
  search: '',
  searchHistory: loadSearchHistory(),
  history: [], // { view, params, scrollTop }
  historyIdx: -1,
  playlists: [],
  smartPlaylists: [],
  starredIds: new Set(),
  connectDevices: [],
  connectOnline: false,
  lyrics: { synced: false, raw: '', lines: [], source: '' },
  activeLyricIdx: -1,
  drawerTab: 'now',
  isSeeking: false,
  tracksCache: [],
  tracksTotal: 0,
};

const $ = (id) => document.getElementById(id);

const els = {
  mainScroll: $('mainScroll'),
  navBackBtn: $('navBackBtn'),
  navForwardBtn: $('navForwardBtn'),
  shortcutsBtn: $('shortcutsBtn'),
  contextMenu: $('contextMenu'),
  viewTitle: $('viewTitle'),
  viewContainer: $('viewContainer'),
  sidebarPlaylists: $('sidebarPlaylists'),
  globalSearch: $('globalSearch'),
  mobileSearchInput: $('mobileSearchInput'),
  quickScanBtn: $('quickScanBtn'),
  newPlaylistBtn: $('newPlaylistBtn'),
  accentToggle: $('accentToggle'),
  accentLabel: $('accentLabel'),
  themeToggle: $('themeToggle'),
  themeLabel: $('themeLabel'),
  toast: $('toast'),
  sideDrawer: $('sideDrawer'),
  closeDrawerBtn: $('closeDrawerBtn'),
  drawerNow: $('drawerNow'),
  drawerLyrics: $('drawerLyrics'),
  drawerQueue: $('drawerQueue'),
  playerCover: $('playerCover'),
  playerTitle: $('playerTitle'),
  playerArtist: $('playerArtist'),
  playerStarBtn: $('playerStarBtn'),
  shuffleBtn: $('shuffleBtn'),
  prevBtn: $('prevBtn'),
  playPauseBtn: $('playPauseBtn'),
  playIcon: $('playIcon'),
  nextBtn: $('nextBtn'),
  repeatBtn: $('repeatBtn'),
  currentTime: $('currentTime'),
  durationTime: $('durationTime'),
  seekBar: $('seekBar'),
  volumeBar: $('volumeBar'),
  muteBtn: $('muteBtn'),
  nowPlayingToggleBtn: $('nowPlayingToggleBtn'),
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

function savePlaybackSession(force = false) {
  const now = Date.now();
  if (!force && now - lastSessionSaveAt < 5000) return;
  const cur = player.currentTrack();
  if (!cur) return;
  lastSessionSaveAt = now;
  try {
    // Keep the full queue so restoring resumes the exact session.
    const queueIds = player.queue.map((t) => t.id);
    const snapshot = {
      trackId: cur.id,
      queueIds,
      currentIndex: Math.max(0, Math.min(player.currentIndex, queueIds.length - 1)),
      positionSec: Number.isFinite(player.audio.currentTime) ? Math.floor(player.audio.currentTime) : 0,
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
    const fetched = await Promise.all(ids.map((id) => api.track(id).catch(() => null)));
    const tracks = fetched.filter((t) => t && t.id);
    let idx = tracks.findIndex((t) => t.id === saved.trackId);
    if (idx < 0) {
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
    if (!tracks.length) return;
    if (idx < 0) idx = Math.max(0, Math.min(Number(saved.currentIndex) || 0, tracks.length - 1));
    await player.restoreSession(tracks, idx, Number(saved.positionSec) || 0);
  } catch {
    // ignore stale session
  }
}

function updateRangeFill(inputEl, ratio) {
  if (!inputEl) return;
  const pct = Math.max(0, Math.min(100, (Number(ratio) || 0) * 100));
  inputEl.style.setProperty('--progress', `${pct.toFixed(2)}%`);
}

function getTimeGreeting() {
  const h = new Date().getHours();
  if (h < 6) return '夜深了，听点音乐';
  if (h < 12) return '早上好';
  if (h < 18) return '下午好';
  return '晚上好';
}

async function applyAmbientFromCover(coverUrl) {
  const rgb = await extractCoverColor(coverUrl);
  applyAmbientColor(rgb);
}

function renderPlayerSubLinks(track) {
  const artistHtml = track.artistId
    ? `<button class="meta-link" data-jump-artist="${escapeHtml(track.artistId)}" type="button">${escapeHtml(track.artist)}</button>`
    : escapeHtml(track.artist);
  const albumHtml = track.albumId
    ? `<button class="meta-link" data-jump-album="${escapeHtml(track.albumId)}" type="button">${escapeHtml(track.album)}</button>`
    : escapeHtml(track.album);
  els.playerArtist.innerHTML = `${artistHtml} · ${albumHtml}`;
  els.playerArtist.querySelector('[data-jump-artist]')?.addEventListener('click', (e) => {
    navigate('artist', { id: e.currentTarget.dataset.jumpArtist });
  });
  els.playerArtist.querySelector('[data-jump-album]')?.addEventListener('click', (e) => {
    navigate('album', { id: e.currentTarget.dataset.jumpAlbum });
  });
}

const player = new Player($('audioEl'), {
  resolveUrl: (track, quality) => offline.resolvePlaybackUrl(track, quality),
  onTrackChange: (track) => {
    els.playerTitle.textContent = track.title;
    renderPlayerSubLinks(track);
    const cover = api.coverUrl(track.id);
    els.playerCover.src = cover;
    syncPlayerStarBtn();
    loadLyrics(track.id);
    renderNowPlaying();
    highlightPlayingRows();
    publishConnectState(true);
    savePlaybackSession(true);
    if (state.view === 'home') {
      applyAmbientFromCover(cover);
    }
  },
  onStateChange: (playing) => {
    els.playIcon.innerHTML = playing
      ? '<path fill="currentColor" d="M6 19h4V5H6v14zm8-14v14h4V5h-4z"/>'
      : '<path fill="currentColor" d="M8 5v14l11-7z"/>';
    publishConnectState(true);
    savePlaybackSession(true);
  },
  onTimeUpdate: (cur, dur) => {
    els.currentTime.textContent = formatTime(cur);
    els.durationTime.textContent = formatTime(dur);
    if (!state.isSeeking && Number.isFinite(dur) && dur > 0) {
      const ratio = cur / dur;
      els.seekBar.value = Math.round(ratio * 1000);
      updateRangeFill(els.seekBar, ratio);
    }
    syncLyricsHighlight(cur * 1000);
    publishConnectState(false);
    savePlaybackSession(false);
  },
  onQueueChange: (queue, idx) => {
    renderQueue(queue, idx);
    renderNowPlaying();
    savePlaybackSession(true);
  },
  onError: (msg) => showToast(msg, 'error'),
});

const connect = new ConnectClient({
  onConnectionChange: (online) => {
    state.connectOnline = online;
    renderConnectPopover();
    if (state.view === 'settings') renderConnectPanel();
  },
  onDevicesChange: (devices) => {
    state.connectDevices = devices || [];
    renderConnectPopover();
    if (state.view === 'settings') renderConnectPanel();
  },
  onTransfer: async (targetDeviceId, remoteState) => {
    if (targetDeviceId === connect.deviceId && remoteState?.trackId) {
      try {
        const track = await api.track(remoteState.trackId);
        if (track?.id) {
          player.playQueue([track], 0);
          const targetSec = typeof remoteState.positionMs === 'number'
            ? remoteState.positionMs / 1000
            : (remoteState.positionSec || 0);
          if (targetSec > 1) {
            setTimeout(() => player.seekSeconds(targetSec), 350);
          }
          showToast('已接管多端播放', 'success');
        }
      } catch {
        // ignore transfer error
      }
    } else if (targetDeviceId !== connect.deviceId && !player.audio.paused) {
      player.audio.pause();
      showToast('播放已切换至其他设备');
    }
    renderConnectPopover();
    if (state.view === 'settings') renderConnectPanel();
  },
  onCommand: (msg) => {
    if (msg.targetDeviceId && msg.targetDeviceId !== connect.deviceId) return;
    if (msg.type === 'command_play') player.audio.play().catch(() => {});
    if (msg.type === 'command_pause') player.audio.pause();
    if (msg.type === 'command_next') player.next();
    if (msg.type === 'command_prev') player.prev();
    if (msg.type === 'command_seek') {
      const sec = typeof msg.positionMs === 'number' ? msg.positionMs / 1000 : msg.positionSec;
      if (typeof sec === 'number' && Number.isFinite(sec)) {
        player.seekSeconds(sec);
      }
    }
  },
});

function publishConnectState(force) {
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
    positionMs: Number.isFinite(player.audio.currentTime) ? Math.round(player.audio.currentTime * 1000) : 0,
    playing: !player.audio.paused,
  });
}

function showToast(msg, type = 'info') {
  els.toast.textContent = msg;
  els.toast.classList.remove('hidden', 'toast-error', 'toast-success');
  if (type === 'error') els.toast.classList.add('toast-error');
  if (type === 'success') els.toast.classList.add('toast-success');
  clearTimeout(showToast._timer);
  showToast._timer = setTimeout(() => els.toast.classList.add('hidden'), 3200);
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

function initTheme() {
  const saved = localStorage.getItem('openmusic-theme') || 'dark';
  applyTheme(saved);
}

function applyTheme(theme) {
  document.documentElement.setAttribute('data-theme', theme);
  localStorage.setItem('openmusic-theme', theme);
  els.themeLabel.textContent = theme === 'dark' ? '浅色模式' : '深色模式';
}

function initAccent() {
  const saved = localStorage.getItem('openmusic-accent') || 'apple';
  applyAccent(saved);
}

function applyAccent(accent) {
  const normalized = accent === 'spotify' ? 'spotify' : 'apple';
  document.documentElement.setAttribute('data-accent', normalized);
  localStorage.setItem('openmusic-accent', normalized);
  els.accentLabel.textContent = normalized === 'spotify' ? 'Apple 绯红' : 'Spotify 翡翠绿';
  const metaTheme = document.querySelector('meta[name="theme-color"]');
  if (metaTheme) {
    metaTheme.setAttribute('content', normalized === 'spotify' ? '#1db954' : '#fa243c');
  }
  const cur = player.currentTrack();
  if (cur) applyAmbientFromCover(api.coverUrl(cur.id));
  else applyAmbientColor(defaultAccentRGB());
}

function openDrawer(tab) {
  state.drawerTab = tab;
  els.sideDrawer.classList.remove('hidden');
  document.querySelectorAll('.drawer-tab').forEach((btn) => {
    btn.classList.toggle('active', btn.dataset.drawer === tab);
  });
  els.drawerNow.classList.toggle('hidden', tab !== 'now');
  els.drawerLyrics.classList.toggle('hidden', tab !== 'lyrics');
  els.drawerQueue.classList.toggle('hidden', tab !== 'queue');
  els.nowPlayingToggleBtn.classList.toggle('active', tab === 'now');
  els.lyricsToggleBtn.classList.toggle('active', tab === 'lyrics');
  els.queueToggleBtn.classList.toggle('active', tab === 'queue');
  if (tab === 'now') renderNowPlaying();
}

function closeDrawer() {
  els.sideDrawer.classList.add('hidden');
  els.nowPlayingToggleBtn.classList.remove('active');
  els.lyricsToggleBtn.classList.remove('active');
  els.queueToggleBtn.classList.remove('active');
}

function syncPlayerStarBtn() {
  const cur = player.currentTrack();
  if (!cur) {
    els.playerStarBtn.textContent = '♡';
    els.playerStarBtn.classList.remove('active');
    return;
  }
  const starred = state.starredIds.has(cur.id);
  els.playerStarBtn.textContent = starred ? '♥' : '♡';
  els.playerStarBtn.classList.toggle('active', starred);
}

async function toggleStarTrack(trackId) {
  if (!trackId) return false;
  const starred = state.starredIds.has(trackId);
  if (starred) {
    await api.unstarTrack(trackId);
    state.starredIds.delete(trackId);
    showToast('已取消收藏');
  } else {
    await api.starTrack(trackId);
    state.starredIds.add(trackId);
    showToast('已加入收藏', 'success');
  }
  syncPlayerStarBtn();
  renderNowPlaying();
  document.querySelectorAll(`[data-star-id="${CSS.escape(trackId)}"]`).forEach((btn) => {
    const nowStarred = state.starredIds.has(trackId);
    btn.textContent = nowStarred ? '♥' : '♡';
    btn.classList.toggle('active', nowStarred);
  });
  return !starred;
}

function renderNowPlaying() {
  const cur = player.currentTrack();
  if (!cur) {
    els.drawerNow.innerHTML = `<div class="empty-state" style="padding:28px 16px"><p style="margin:0">选择一首歌曲后，这里会展示正在播放与下一首预告</p></div>`;
    return;
  }
  const isStarred = state.starredIds.has(cur.id);
  const isCached = offline.isCached(cur.id);
  const nextIdx = player.peekNextIndex();
  const nextTrack = nextIdx >= 0 ? player.queue[nextIdx] : null;
  const artistHtml = cur.artistId
    ? `<button class="meta-link" data-jump-artist="${escapeHtml(cur.artistId)}" type="button">${escapeHtml(cur.artist)}</button>`
    : escapeHtml(cur.artist);
  const albumHtml = cur.albumId
    ? `<button class="meta-link" data-jump-album="${escapeHtml(cur.albumId)}" type="button">${escapeHtml(cur.album)}</button>`
    : escapeHtml(cur.album);

  els.drawerNow.innerHTML = `
    <img class="now-cover" src="${api.coverUrl(cur.id)}" alt="" />
    <div class="now-header-row">
      <div style="min-width:0">
        <h3 class="now-title">${escapeHtml(cur.title)}</h3>
        <p class="now-sub">${artistHtml} · ${albumHtml}</p>
      </div>
      <div style="display:flex;gap:4px;flex-shrink:0">
        <button class="icon-btn ${isStarred ? 'active' : ''}" id="nowStarBtn" title="${isStarred ? '取消收藏' : '收藏'}">${isStarred ? '♥' : '♡'}</button>
        <button class="icon-btn ${isCached ? 'active' : ''}" id="nowCacheBtn" title="${isCached ? '移除离线缓存' : '离线缓存'}">${isCached ? '✓' : '↓'}</button>
      </div>
    </div>
    <div class="now-badges">
      <span class="badge">${escapeHtml(cur.suffix || 'audio')}</span>
      <span class="badge">${player.quality === 'original' ? '原声直出' : escapeHtml(player.quality)}</span>
      ${player.replayGainMode !== 'off' ? `<span class="badge badge-accent">ReplayGain: ${escapeHtml(player.replayGainMode)}</span>` : ''}
    </div>
    ${
      nextTrack
        ? `<div class="next-up-card">
            <div class="next-up-label">下一首播放</div>
            <div class="queue-item" id="nowNextUpItem" style="padding:4px 0">
              <img class="queue-thumb" src="${api.coverUrl(nextTrack.id)}" alt="" />
              <div class="queue-meta">
                <div class="queue-title">${escapeHtml(nextTrack.title)}</div>
                <div class="queue-sub">${escapeHtml(nextTrack.artist)}</div>
              </div>
            </div>
          </div>`
        : ''
    }
  `;

  els.drawerNow.querySelector('[data-jump-artist]')?.addEventListener('click', (e) => {
    navigate('artist', { id: e.currentTarget.dataset.jumpArtist });
  });
  els.drawerNow.querySelector('[data-jump-album]')?.addEventListener('click', (e) => {
    navigate('album', { id: e.currentTarget.dataset.jumpAlbum });
  });
  $('nowStarBtn')?.addEventListener('click', () => {
    toggleStarTrack(cur.id).catch((err) => showToast(`操作失败: ${err.message}`, 'error'));
  });
  $('nowCacheBtn')?.addEventListener('click', async () => {
    try {
      if (offline.isCached(cur.id)) {
        await offline.removeTrack(cur.id);
        showToast('已移除离线缓存');
      } else {
        await offline.cacheTrack(cur, player.quality);
        showToast(`已离线缓存「${cur.title}」`, 'success');
      }
      renderNowPlaying();
    } catch (err) {
      showToast(err.message, 'error');
    }
  });
  $('nowNextUpItem')?.addEventListener('click', () => player.next());
}

function renderConnectPopover() {
  if (!els.connectPopoverList) return;
  els.connectStatusDot.textContent = state.connectOnline ? '在线' : '重连中';
  const hasOthers = state.connectDevices.some((d) => d.deviceId !== connect.deviceId);
  els.connectToggleBtn.classList.toggle('active', hasOthers || !els.connectPopover.classList.contains('hidden'));

  if (!state.connectDevices.length) {
    els.connectPopoverList.innerHTML = `<div class="source-meta" style="padding:8px 4px">${state.connectOnline ? '当前仅此设备在线，打开其他浏览器或 Flutter 客户端即可实时发现。' : '正在连接 WebSocket…'}</div>`;
    return;
  }

  els.connectPopoverList.innerHTML = state.connectDevices
    .map(
      (dev) => `
      <button class="connect-dev-btn ${dev.active ? 'active' : ''}" data-pop-transfer="${escapeHtml(dev.deviceId)}" type="button">
        <div style="min-width:0">
          <div class="source-name" style="font-size:13px">${escapeHtml(dev.name)}</div>
          <div class="source-meta">${dev.deviceId === connect.deviceId ? '当前设备' : escapeHtml(dev.platform || 'client')}${dev.active ? ' · 正在播放' : ''}</div>
        </div>
        <span class="badge ${dev.active ? 'badge-accent' : ''}">${dev.active ? '主控' : '切换'}</span>
      </button>`
    )
    .join('');

  els.connectPopoverList.querySelectorAll('[data-pop-transfer]').forEach((btn) => {
    btn.addEventListener('click', () => {
      connect.transferTo(btn.dataset.popTransfer);
      els.connectPopover.classList.add('hidden');
      showToast('已发送播放接管指令', 'success');
    });
  });
}

async function loadLyrics(trackId, scrape = false) {
  state.activeLyricIdx = -1;
  try {
    const res = scrape ? await api.fetchLyrics(trackId) : await api.lyrics(trackId);
    state.lyrics = res || { synced: false, raw: '', lines: [], source: '' };
  } catch {
    state.lyrics = { synced: false, raw: '', lines: [], source: '' };
  }
  renderLyrics();
}

function renderLyrics() {
  const { synced, raw, lines, source } = state.lyrics;
  const cur = player.currentTrack();
  const sourceBadge = source ? `<div style="margin-bottom:10px;font-size:12px;color:var(--text-tertiary)">歌词来源：${escapeHtml(source)}</div>` : '';

  if (synced && lines.length) {
    els.drawerLyrics.innerHTML =
      sourceBadge +
      lines
        .map((ln, idx) => `<div class="lyrics-line" data-idx="${idx}" data-ms="${ln.timeMs}">${escapeHtml(ln.text || '♪')}</div>`)
        .join('');
    els.drawerLyrics.querySelectorAll('.lyrics-line').forEach((el) => {
      el.addEventListener('click', () => {
        player.seekSeconds(Number(el.dataset.ms) / 1000);
      });
    });
    return;
  }
  if (raw && raw.trim()) {
    els.drawerLyrics.innerHTML = `${sourceBadge}<pre style="white-space:pre-wrap;font-family:inherit;line-height:1.8;color:var(--text-secondary)">${escapeHtml(raw)}</pre>`;
    return;
  }
  els.drawerLyrics.innerHTML = `
    <div class="empty-state" style="padding:28px 16px">
      <p style="margin:0 0 12px">暂无本地 .lrc 歌词</p>
      ${cur ? `<button class="btn btn-secondary btn-sm" id="scrapeLyricsBtn">在线刮削歌词 (LrcLib)</button>` : ''}
    </div>
  `;
  $('scrapeLyricsBtn')?.addEventListener('click', async () => {
    const btn = $('scrapeLyricsBtn');
    btn.disabled = true;
    btn.textContent = '刮削中…';
    try {
      await loadLyrics(cur.id, true);
      if (state.lyrics.lines?.length || state.lyrics.raw) {
        showToast('已在线获取并缓存歌词', 'success');
      } else {
        showToast('未找到匹配的在线歌词');
      }
    } catch (err) {
      showToast(`歌词刮削失败: ${err.message}`, 'error');
    }
  });
}

function syncLyricsHighlight(currentMs) {
  if (!state.lyrics.synced || !state.lyrics.lines.length) return;
  const idx = findActiveLyricIndex(state.lyrics.lines, currentMs);
  if (idx === state.activeLyricIdx) return;
  state.activeLyricIdx = idx;
  const items = els.drawerLyrics.querySelectorAll('.lyrics-line');
  items.forEach((el, i) => el.classList.toggle('active', i === idx));
  if (idx >= 0 && items[idx]) {
    items[idx].scrollIntoView({ behavior: 'smooth', block: 'center' });
  }
}

function renderQueue(queue, currentIndex) {
  if (!queue.length) {
    els.drawerQueue.innerHTML = `<div class="empty-state" style="padding:28px 16px"><p style="margin:0">待播清单为空</p></div>`;
    return;
  }
  const cur = queue[currentIndex];
  const upcoming = queue.slice(currentIndex + 1);

  els.drawerQueue.innerHTML = `
    ${
      cur
        ? `<div class="queue-section-head"><span>正在播放</span></div>
           <div class="queue-item active" data-idx="${currentIndex}">
             <img class="queue-thumb" src="${api.coverUrl(cur.id)}" alt="" loading="lazy" />
             <div class="queue-meta">
               <div class="queue-title">${escapeHtml(cur.title)}</div>
               <div class="queue-sub">${escapeHtml(cur.artist)} · ${escapeHtml(cur.album)}</div>
             </div>
           </div>`
        : ''
    }
    <div class="queue-section-head">
      <span>接下来播放 (${upcoming.length})</span>
      ${upcoming.length ? `<button class="link-btn" id="clearUpcomingBtn" type="button" style="font-size:12px">清空待播</button>` : ''}
    </div>
    ${
      upcoming.length
        ? upcoming
            .map((tr, offset) => {
              const absIdx = currentIndex + 1 + offset;
              return `
              <div class="queue-item" draggable="true" data-idx="${absIdx}">
                <img class="queue-thumb" src="${api.coverUrl(tr.id)}" alt="" loading="lazy" />
                <div class="queue-meta">
                  <div class="queue-title">${escapeHtml(tr.title)}</div>
                  <div class="queue-sub">${escapeHtml(tr.artist)} · ${escapeHtml(tr.album)}</div>
                </div>
                <button class="queue-remove-btn" data-remove-q="${absIdx}" title="移出队列" type="button">✕</button>
              </div>`;
            })
            .join('')
        : `<div class="source-meta" style="padding:8px 4px">暂无待播曲目，右键任意歌曲可选择「下一首播放」或「加入待播队列」。</div>`
    }
  `;

  $('clearUpcomingBtn')?.addEventListener('click', () => {
    player.clearUpcoming();
    showToast('已清空待播队列');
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
    state.starredIds = new Set((res.tracks || []).map((t) => t.id));
    syncPlayerStarBtn();
  } catch {
    // ignore
  }
}

async function refreshSidebarPlaylists() {
  try {
    const res = await api.playlists();
    state.playlists = res.playlists || [];
    els.sidebarPlaylists.innerHTML = state.playlists
      .map(
        (pl) => `
        <button class="nav-item" data-playlist-id="${escapeHtml(pl.id)}">
          <svg viewBox="0 0 24 24" class="icon"><path fill="currentColor" d="M15 6H3v2h12V6zm0 4H3v2h12v-2zM3 16h8v-2H3v2zM17 6v8.18c-.31-.11-.65-.18-1-.18-1.66 0-3 1.34-3 3s1.34 3 3 3 3-1.34 3-3V8h3V6h-5z"/></svg>
          <span>${escapeHtml(pl.name)}</span>
        </button>`
      )
      .join('');
    els.sidebarPlaylists.querySelectorAll('button').forEach((btn) => {
      btn.addEventListener('click', () => navigate('playlist', { id: btn.dataset.playlistId }));
    });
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
  state.historyIdx -= 1;
  const entry = state.history[state.historyIdx];
  navigate(entry.view, entry.params, { fromHistory: true, scrollTop: entry.scrollTop });
}

function goForward() {
  if (state.historyIdx >= state.history.length - 1) return;
  if (state.history[state.historyIdx] && els.mainScroll) {
    state.history[state.historyIdx].scrollTop = els.mainScroll.scrollTop;
  }
  state.historyIdx += 1;
  const entry = state.history[state.historyIdx];
  navigate(entry.view, entry.params, { fromHistory: true, scrollTop: entry.scrollTop });
}

async function navigate(view, params = {}, opts = {}) {
  closeContextMenu();
  if (!opts.fromHistory) {
    if (state.historyIdx >= 0 && state.history[state.historyIdx] && els.mainScroll) {
      state.history[state.historyIdx].scrollTop = els.mainScroll.scrollTop;
    }
    const prev = state.history[state.historyIdx];
    const sameAsCurrent = prev && prev.view === view && JSON.stringify(prev.params || {}) === JSON.stringify(params || {});
    if (!sameAsCurrent) {
      state.history = state.history.slice(0, state.historyIdx + 1);
      state.history.push({ view, params: { ...params }, scrollTop: 0 });
      if (state.history.length > 40) {
        state.history.shift();
      }
      state.historyIdx = state.history.length - 1;
    }
  }
  syncHistoryButtons();

  state.view = view;
  document.querySelectorAll('.nav-item[data-view], .mobile-nav-item[data-view]').forEach((btn) => {
    btn.classList.toggle('active', btn.dataset.view === view);
  });

  if (view === 'home') await renderHome();
  else if (view === 'albums') await renderAlbums();
  else if (view === 'album') await renderAlbumDetail(params.id);
  else if (view === 'artists') await renderArtists();
  else if (view === 'artist') await renderArtistDetail(params.id);
  else if (view === 'tracks') await renderTracks();
  else if (view === 'playlists') await renderPlaylistsView();
  else if (view === 'playlist') await renderPlaylistDetail(params.id);
  else if (view === 'smart-playlist') await renderSmartPlaylistDetail(params.id);
  else if (view === 'settings') await renderSettings();
  else if (view === 'search') await renderSearch(params.q || state.search);

  if (els.mainScroll) {
    els.mainScroll.scrollTop = opts.fromHistory ? (opts.scrollTop || 0) : 0;
  }
}

async function renderHome() {
  els.viewTitle.textContent = getTimeGreeting();
  const [health, albumsRes, tracksRes, smartRes, starredRes] = await Promise.all([
    api.health(),
    api.albums({ sort: 'newest' }),
    api.tracks({ sort: 'newest', limit: 12 }),
    api.smartPlaylists().catch(() => ({ playlists: [] })),
    api.starred().catch(() => ({ tracks: [] })),
  ]);
  const albums = (albumsRes.albums || []).slice(0, 8);
  const tracks = tracksRes.tracks || [];
  const starredTracks = starredRes.tracks || [];
  state.smartPlaylists = smartRes.playlists || [];

  // Build Spotify 2x3 Quick-Access Grid items (Smart Playlists + Recent Albums)
  const quickItems = [];
  for (const sp of state.smartPlaylists) {
    const cover = sp.tracks?.[0] ? api.coverUrl(sp.tracks[0].id) : '/icons/icon.svg';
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
      cover: api.coverUrl(al.coverId || al.id),
    });
  }

  const cur = player.currentTrack();
  if (cur) {
    applyAmbientFromCover(api.coverUrl(cur.id));
  } else if (quickItems[0]) {
    applyAmbientFromCover(quickItems[0].cover);
  } else {
    applyAmbientColor(defaultAccentRGB());
  }

  const f = state.homeFilter;
  const showQuick = f === 'all' || f === 'smart';
  const showAlbums = f === 'all' || f === 'albums';
  const showTracks = f === 'all' || f === 'tracks';
  const showStarred = f === 'starred';

  els.viewContainer.innerHTML = `
    <div class="filter-pills">
      <button class="filter-pill ${f === 'all' ? 'active' : ''}" data-home-filter="all">全部</button>
      <button class="filter-pill ${f === 'smart' ? 'active' : ''}" data-home-filter="smart">智能推荐</button>
      <button class="filter-pill ${f === 'albums' ? 'active' : ''}" data-home-filter="albums">最近专辑</button>
      <button class="filter-pill ${f === 'tracks' ? 'active' : ''}" data-home-filter="tracks">最新曲目</button>
      <button class="filter-pill ${f === 'starred' ? 'active' : ''}" data-home-filter="starred">我的收藏 (${starredTracks.length})</button>
    </div>

    ${
      tracks.length === 0
        ? `<div class="empty-state">
            <h3>曲库还是空的</h3>
            <p>把音频文件放入 <code>./music</code> 目录，或在「音源与设置」中添加 Alist / OpenList WebDAV 音源后点击扫描。</p>
            <div style="display:flex;gap:10px;justify-content:center;flex-wrap:wrap">
              <button class="btn btn-primary" id="emptyScanBtn">立即扫描曲库</button>
              <button class="btn btn-secondary" id="emptySettingsBtn">配置 WebDAV 音源</button>
            </div>
          </div>`
        : `
          ${
            showQuick && quickItems.length
              ? `<div class="quick-grid">
                  ${quickItems
                    .map(
                      (item, idx) => `
                    <div class="quick-card" data-quick-idx="${idx}">
                      <img class="quick-thumb" src="${item.cover}" alt="" loading="lazy" />
                      <div class="quick-meta">
                        <div class="quick-title">${escapeHtml(item.title)}</div>
                        <div class="quick-sub">${escapeHtml(item.sub)}</div>
                      </div>
                      <button class="quick-play-btn" data-quick-play="${idx}" title="立即播放" type="button">
                        <svg viewBox="0 0 24 24" width="18" height="18"><path fill="currentColor" d="M8 5v14l11-7z"/></svg>
                      </button>
                    </div>`
                    )
                    .join('')}
                </div>`
              : ''
          }
          ${
            showStarred
              ? `<div class="section-block">
                  <div class="section-header">
                    <h2 class="section-title">我的收藏</h2>
                    ${starredTracks.length ? `<button class="btn btn-primary btn-sm" id="playStarredHomeBtn">播放全部</button>` : ''}
                  </div>
                  ${starredTracks.length ? buildTrackTableHTML(starredTracks) : `<div class="empty-state"><p style="margin:0">还没有收藏歌曲，点击任意歌曲行的「♡」即可加入。</p></div>`}
                </div>`
              : ''
          }
          ${
            showAlbums
              ? `<div class="section-block">
                  <div class="section-header">
                    <h2 class="section-title">最近添加专辑</h2>
                    <button class="link-btn" id="seeAllAlbumsBtn">查看全部</button>
                  </div>
                  ${buildAlbumGridHTML(albums)}
                </div>`
              : ''
          }
          ${
            showTracks
              ? `<div class="section-block">
                  <div class="section-header">
                    <h2 class="section-title">最新曲目</h2>
                    <button class="link-btn" id="seeAllTracksBtn">查看全部</button>
                  </div>
                  ${buildTrackTableHTML(tracks)}
                </div>`
              : ''
          }
          <div class="stats-grid">
            <div class="stat-card"><div class="stat-value">${health.trackCount}</div><div class="stat-label">曲目总数</div></div>
            <div class="stat-card"><div class="stat-value">${health.albumCount}</div><div class="stat-label">专辑数量</div></div>
            <div class="stat-card"><div class="stat-value">${health.artistCount}</div><div class="stat-label">艺人数量</div></div>
            <div class="stat-card"><div class="stat-value">${health.sourceCount}</div><div class="stat-label">音源连接</div></div>
          </div>
        `
    }
  `;

  els.viewContainer.querySelectorAll('[data-home-filter]').forEach((btn) => {
    btn.addEventListener('click', () => {
      state.homeFilter = btn.dataset.homeFilter;
      renderHome();
    });
  });

  els.viewContainer.querySelectorAll('[data-quick-idx]').forEach((card) => {
    const item = quickItems[Number(card.dataset.quickIdx)];
    if (!item) return;
    card.addEventListener('mouseenter', () => applyAmbientFromCover(item.cover));
    card.addEventListener('click', (e) => {
      if (e.target.closest('[data-quick-play]')) return;
      if (item.kind === 'smart') navigate('smart-playlist', { id: item.id });
      else navigate('album', { id: item.id });
    });
  });

  els.viewContainer.querySelectorAll('[data-quick-play]').forEach((btn) => {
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
  $('playStarredHomeBtn')?.addEventListener('click', () => player.playQueue(starredTracks, 0));

  bindAlbumCards(albums);
  bindTrackRows(showStarred ? starredTracks : tracks);
}

function mountFilterableTrackList(hostId, sourceTracks, opts = {}) {
  const host = $(hostId);
  if (!host) return;
  if (!sourceTracks.length) {
    host.innerHTML = `<div class="empty-state"><p style="margin:0">${escapeHtml(opts.emptyText || '暂无曲目')}</p></div>`;
    return;
  }
  host.innerHTML = `
    <div class="list-toolbar">
      <div class="list-filter-box">
        <svg viewBox="0 0 24 24" width="15" height="15" style="color:var(--text-tertiary)"><path fill="currentColor" d="M15.5 14h-.79l-.28-.27A6.47 6.47 0 0 0 16 9.5 6.5 6.5 0 1 0 9.5 16c1.61 0 3.09-.59 4.23-1.57l.27.28v.79l5 4.99L20.49 19l-4.99-5zm-6 0C7.01 14 5 11.99 5 9.5S7.01 5 9.5 5 14 7.01 14 9.5 11.99 14 9.5 14z"/></svg>
        <input type="search" data-list-filter placeholder="在当前列表内筛选歌名 / 艺人 / 专辑…" />
      </div>
      <select class="list-sort-select" data-list-sort aria-label="排序方式">
        <option value="default">默认顺序</option>
        <option value="title">按歌名 A-Z</option>
        <option value="artist">按艺人 A-Z</option>
        <option value="album">按专辑 A-Z</option>
        <option value="suffix">按格式分组</option>
      </select>
    </div>
    <div data-list-table></div>
  `;
  const filterInput = host.querySelector('[data-list-filter]');
  const sortSelect = host.querySelector('[data-list-sort]');
  const tableHost = host.querySelector('[data-list-table]');

  const renderFiltered = () => {
    const kw = filterInput.value.trim().toLowerCase();
    const sortKey = sortSelect.value;
    let list = sourceTracks.slice();
    if (kw) {
      list = list.filter(
        (t) =>
          (t.title || '').toLowerCase().includes(kw) ||
          (t.artist || '').toLowerCase().includes(kw) ||
          (t.album || '').toLowerCase().includes(kw)
      );
    }
    if (sortKey !== 'default') {
      list.sort((a, b) => String(a[sortKey] || '').localeCompare(String(b[sortKey] || ''), 'zh-Hans-CN'));
    }
    if (!list.length) {
      tableHost.innerHTML = `<div class="empty-state"><p style="margin:0">没有匹配「${escapeHtml(kw)}」的曲目</p></div>`;
      return;
    }
    tableHost.innerHTML = buildTrackTableHTML(list, opts);
    bindTrackRows(list, opts, tableHost);
  };

  filterInput.addEventListener('input', renderFiltered);
  sortSelect.addEventListener('change', renderFiltered);
  renderFiltered();
}

async function renderSmartPlaylistDetail(id) {
  if (!state.smartPlaylists.length) {
    const res = await api.smartPlaylists().catch(() => ({ playlists: [] }));
    state.smartPlaylists = res.playlists || [];
  }
  const sp = state.smartPlaylists.find((p) => p.id === id);
  if (!sp) return navigate('home');
  const tracks = sp.tracks || [];
  const cover = tracks[0] ? api.coverUrl(tracks[0].id) : '/icons/icon.svg';
  applyAmbientFromCover(cover);
  els.viewTitle.textContent = sp.name;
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
  $('playSmartPlBtn')?.addEventListener('click', () => player.playQueue(tracks, 0));
  $('backHomeBtn')?.addEventListener('click', () => navigate('home'));
  mountFilterableTrackList('smartTrackHost', tracks, { emptyText: '暂无符合条件的曲目，多听几首歌后会自动生成。' });
}

async function renderAlbums() {
  els.viewTitle.textContent = '专辑';
  applyAmbientColor(defaultAccentRGB());
  const res = await api.albums({ sort: 'name' });
  const albums = res.albums || [];
  els.viewContainer.innerHTML = albums.length
    ? buildAlbumGridHTML(albums)
    : `<div class="empty-state"><h3>暂无专辑</h3><p>扫描曲库后会在这里按专辑展示封面网格。</p></div>`;
  bindAlbumCards(albums);
}

async function renderAlbumDetail(id) {
  const res = await api.album(id);
  const { album, tracks } = res;
  const cover = api.coverUrl(album.coverId || album.id);
  applyAmbientFromCover(cover);
  els.viewTitle.textContent = album.name;
  const artistLink = album.artistId
    ? `<button class="meta-link" id="albumHeroArtistBtn" type="button">${escapeHtml(album.artist)}</button>`
    : escapeHtml(album.artist);
  els.viewContainer.innerHTML = `
    <div class="detail-hero">
      <img src="${cover}" alt="" class="detail-cover" />
      <div class="detail-meta">
        <h2>${escapeHtml(album.name)}</h2>
        <p>${artistLink}${album.year ? ` · ${album.year}` : ''} · ${tracks.length} 首曲目</p>
        <div class="detail-actions">
          <button class="btn btn-primary" id="playAlbumBtn">播放全部</button>
          <button class="btn btn-secondary" id="shuffleAlbumBtn">随机播放</button>
        </div>
      </div>
    </div>
    <div id="albumTrackHost"></div>
  `;
  $('albumHeroArtistBtn')?.addEventListener('click', () => navigate('artist', { id: album.artistId }));
  $('playAlbumBtn')?.addEventListener('click', () => player.playQueue(tracks, 0));
  $('shuffleAlbumBtn')?.addEventListener('click', () => {
    player.shuffle = true;
    els.shuffleBtn.classList.add('active');
    player.playQueue(tracks, Math.floor(Math.random() * tracks.length));
  });
  mountFilterableTrackList('albumTrackHost', tracks);
}

async function renderArtists() {
  els.viewTitle.textContent = '艺人';
  applyAmbientColor(defaultAccentRGB());
  const res = await api.artists();
  const artists = res.artists || [];
  els.viewContainer.innerHTML = artists.length
    ? `<div class="artist-grid">
        ${artists
          .map(
            (ar) => `
          <div class="artist-card" data-artist-id="${escapeHtml(ar.id)}">
            <img src="${api.coverUrl(ar.coverId || ar.id)}" alt="" class="artist-avatar" loading="lazy" />
            <div class="album-title">${escapeHtml(ar.name)}</div>
            <div class="album-sub">${ar.albumCount} 张专辑 · ${ar.trackCount} 首</div>
          </div>`
          )
          .join('')}
      </div>`
    : `<div class="empty-state"><h3>暂无艺人</h3></div>`;
  els.viewContainer.querySelectorAll('.artist-card').forEach((card) => {
    card.addEventListener('click', () => navigate('artist', { id: card.dataset.artistId }));
  });
}

async function renderArtistDetail(id) {
  const res = await api.artist(id);
  const { artist, albums, tracks } = res;
  const cover = api.coverUrl(artist.coverId || artist.id);
  applyAmbientFromCover(cover);
  els.viewTitle.textContent = artist.name;
  els.viewContainer.innerHTML = `
    <div class="detail-hero">
      <img src="${cover}" alt="" class="detail-cover" style="border-radius:50%" />
      <div class="detail-meta">
        <h2>${escapeHtml(artist.name)}</h2>
        <p>${artist.albumCount} 张专辑 · ${artist.trackCount} 首曲目</p>
        <div class="detail-actions">
          <button class="btn btn-primary" id="playArtistBtn">播放热门歌曲</button>
        </div>
      </div>
    </div>
    <div class="section-block">
      <h2 class="section-title" style="margin-bottom:14px">专辑</h2>
      ${buildAlbumGridHTML(albums)}
    </div>
    <div class="section-block">
      <h2 class="section-title" style="margin-bottom:14px">全部歌曲</h2>
      <div id="artistTrackHost"></div>
    </div>
  `;
  $('playArtistBtn')?.addEventListener('click', () => player.playQueue(tracks, 0));
  bindAlbumCards(albums);
  mountFilterableTrackList('artistTrackHost', tracks);
}

async function renderTracks(append = false) {
  els.viewTitle.textContent = '歌曲';
  if (!append) applyAmbientColor(defaultAccentRGB());
  const pageSize = 200;
  const offset = append ? state.tracksCache.length : 0;
  const res = await api.tracks({ sort: 'title', limit: pageSize, offset });
  const batch = res.tracks || [];
  state.tracksTotal = typeof res.total === 'number' ? res.total : batch.length;
  state.tracksCache = append ? state.tracksCache.concat(batch) : batch;
  const tracks = state.tracksCache;
  const hasMore = tracks.length < state.tracksTotal;
  els.viewContainer.innerHTML = tracks.length
    ? `
      <div style="margin-bottom:14px;display:flex;align-items:center;gap:10px;flex-wrap:wrap">
        <button class="btn btn-primary" id="playAllTracksBtn">播放已加载 (${tracks.length}/${state.tracksTotal})</button>
      </div>
      <div id="allTracksHost"></div>
      ${hasMore ? `<div style="margin-top:16px;text-align:center"><button class="btn btn-secondary" id="loadMoreTracksBtn">加载更多（剩余 ${state.tracksTotal - tracks.length} 首）</button></div>` : ''}
    `
    : `<div class="empty-state"><h3>暂无歌曲</h3></div>`;
  $('playAllTracksBtn')?.addEventListener('click', () => player.playQueue(tracks, 0));
  $('loadMoreTracksBtn')?.addEventListener('click', () => renderTracks(true));
  if (tracks.length) mountFilterableTrackList('allTracksHost', tracks);
}

async function renderPlaylistsView() {
  els.viewTitle.textContent = '播放列表';
  applyAmbientColor(defaultAccentRGB());
  await refreshSidebarPlaylists();
  els.viewContainer.innerHTML = `
    <div style="margin-bottom:16px">
      <button class="btn btn-primary" id="createPlPageBtn">新建播放列表</button>
    </div>
    ${
      state.playlists.length
        ? `<div class="album-grid">
            ${state.playlists
              .map(
                (pl) => `
              <div class="album-card" data-pl-id="${escapeHtml(pl.id)}">
                <div class="album-cover-wrap">
                  <img src="${pl.coverId ? api.coverUrl(pl.coverId) : '/icons/icon.svg'}" alt="" loading="lazy" />
                </div>
                <div class="album-title">${escapeHtml(pl.name)}</div>
                <div class="album-sub">${pl.trackCount} 首曲目</div>
              </div>`
              )
              .join('')}
          </div>`
        : `<div class="empty-state"><h3>还没有播放列表</h3><p>点击上方按钮创建一个属于你的歌单。</p></div>`
    }
  `;
  $('createPlPageBtn')?.addEventListener('click', openNewPlaylistModal);
  els.viewContainer.querySelectorAll('[data-pl-id]').forEach((card) => {
    card.addEventListener('click', () => navigate('playlist', { id: card.dataset.plId }));
  });
}

async function renderPlaylistDetail(id) {
  const res = await api.playlist(id);
  const { playlist, tracks } = res;
  const cover = playlist.coverId ? api.coverUrl(playlist.coverId) : '/icons/icon.svg';
  applyAmbientFromCover(cover);
  els.viewTitle.textContent = playlist.name;
  els.viewContainer.innerHTML = `
    <div class="detail-hero">
      <img src="${cover}" alt="" class="detail-cover" />
      <div class="detail-meta">
        <h2>${escapeHtml(playlist.name)}</h2>
        <p>${escapeHtml(playlist.description || '自定义播放列表')} · ${tracks.length} 首曲目</p>
        <div class="detail-actions">
          <button class="btn btn-primary" id="playPlaylistBtn">播放列表</button>
          <button class="btn btn-danger" id="deletePlaylistBtn">删除歌单</button>
        </div>
      </div>
    </div>
    <div id="playlistTrackHost"></div>
  `;
  $('playPlaylistBtn')?.addEventListener('click', () => player.playQueue(tracks, 0));
  $('deletePlaylistBtn')?.addEventListener('click', () => {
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
  mountFilterableTrackList('playlistTrackHost', tracks, {
    playlistId: playlist.id,
    emptyText: '歌单内暂无歌曲，可在任意歌曲行的「+」或右键菜单中加入。',
  });
}

async function renderSearch(q) {
  const query = String(q || '').trim();
  if (query) saveSearchHistory(query);
  els.viewTitle.textContent = query ? `搜索：${query}` : '搜索';
  applyAmbientColor(defaultAccentRGB());
  const [albumsRes, tracksRes] = query
    ? await Promise.all([api.albums({ q: query }), api.tracks({ q: query, limit: 100 })])
    : [{ albums: [] }, { tracks: [] }];
  const albums = albumsRes.albums || [];
  const tracks = tracksRes.tracks || [];
  const historyHtml = state.searchHistory.length
    ? `<div class="search-history-row">
        <span class="source-meta">最近搜索：</span>
        ${state.searchHistory
          .map((item) => `<button class="history-chip" data-history-q="${escapeHtml(item)}" type="button">${escapeHtml(item)}</button>`)
          .join('')}
        <button class="link-btn" id="clearSearchHistoryBtn" type="button" style="font-size:12px">清空</button>
      </div>`
    : '';
  els.viewContainer.innerHTML = `
    ${historyHtml}
    ${albums.length ? `<div class="section-block"><h2 class="section-title" style="margin-bottom:14px">专辑</h2>${buildAlbumGridHTML(albums)}</div>` : ''}
    <div class="section-block">
      <h2 class="section-title" style="margin-bottom:14px">歌曲 (${tracks.length})</h2>
      ${tracks.length ? buildTrackTableHTML(tracks) : `<div class="empty-state"><p style="margin:0">没有找到匹配的歌曲</p></div>`}
    </div>
  `;
  els.viewContainer.querySelectorAll('[data-history-q]').forEach((chip) => {
    chip.addEventListener('click', () => {
      const kw = chip.dataset.historyQ;
      state.search = kw;
      els.globalSearch.value = kw;
      els.mobileSearchInput.value = kw;
      navigate('search', { q: kw });
    });
  });
  $('clearSearchHistoryBtn')?.addEventListener('click', () => {
    clearSearchHistory();
    renderSearch(query);
  });
  bindAlbumCards(albums);
  bindTrackRows(tracks);
}

function renderConnectPanel() {
  const listEl = $('connectDevicesList');
  if (!listEl) return;
  if (!state.connectDevices.length) {
    listEl.innerHTML = `<div class="source-meta">${state.connectOnline ? '仅当前设备在线' : 'WebSocket 重连中…'}</div>`;
    return;
  }
  listEl.innerHTML = state.connectDevices
    .map(
      (dev) => `
      <div class="source-item">
        <div>
          <div class="source-name">
            ${escapeHtml(dev.name)}
            <span class="badge ${dev.deviceId === connect.deviceId ? 'badge-accent' : ''}">${dev.deviceId === connect.deviceId ? '本机' : escapeHtml(dev.platform || 'client')}</span>
          </div>
          <div class="source-meta">${dev.active ? '当前主控播放设备' : '待命设备'}</div>
        </div>
        <div class="source-actions">
          <button class="btn btn-secondary btn-sm" data-transfer-id="${escapeHtml(dev.deviceId)}">切换至此设备</button>
        </div>
      </div>`
    )
    .join('');
  listEl.querySelectorAll('[data-transfer-id]').forEach((btn) => {
    btn.addEventListener('click', () => {
      connect.transferTo(btn.dataset.transferId);
      showToast('已发送播放接管指令', 'success');
    });
  });
}

async function renderSettings() {
  els.viewTitle.textContent = '音源与设置';
  applyAmbientColor(defaultAccentRGB());
  const [sourcesRes, subInfo, usersRes] = await Promise.all([
    api.sources(),
    api.subsonicInfo(),
    api.users().catch(() => ({ users: [] })),
  ]);
  const sources = sourcesRes.sources || [];
  const users = usersRes.users || [];
  const cachedTracks = offline.listCached();
  const curAccent = document.documentElement.getAttribute('data-accent') || 'apple';

  els.viewContainer.innerHTML = `
    <div class="settings-grid">
      <div class="panel-card">
        <h3>外观与视觉风味</h3>
        <p class="panel-desc">融合 Apple Music 毛玻璃质感与 Spotify 动态环境光，可自由切换强调色。</p>
        <div class="form-grid">
          <div class="field">
            <label>视觉强调色</label>
            <select id="settingAccent">
              <option value="apple" ${curAccent === 'apple' ? 'selected' : ''}>Apple 绯红 (#FA243C)</option>
              <option value="spotify" ${curAccent === 'spotify' ? 'selected' : ''}>Spotify 翡翠绿 (#1DB954)</option>
            </select>
          </div>
        </div>
      </div>

      <div class="panel-card">
        <h3>播放与转码设置</h3>
        <p class="panel-desc">支持 FFmpeg 实时转码、双缓冲无缝切歌（Gapless）、平滑淡入淡出（Crossfade）及 Web Audio ReplayGain 响度均衡。</p>
        <div class="form-grid">
          <div class="field">
            <label>串流音质</label>
            <select id="settingQuality">
              <option value="original" ${player.quality === 'original' ? 'selected' : ''}>原始无损直出 (Original)</option>
              <option value="mp3-320" ${player.quality === 'mp3-320' ? 'selected' : ''}>MP3 320 kbps</option>
              <option value="mp3-192" ${player.quality === 'mp3-192' ? 'selected' : ''}>MP3 192 kbps</option>
              <option value="opus-128" ${player.quality === 'opus-128' ? 'selected' : ''}>Opus 128 kbps（省流量）</option>
            </select>
          </div>
          <div class="field">
            <label>ReplayGain 响度均衡</label>
            <select id="settingReplayGain">
              <option value="off" ${player.replayGainMode === 'off' ? 'selected' : ''}>关闭</option>
              <option value="track" ${player.replayGainMode === 'track' ? 'selected' : ''}>按单曲 (Track Gain)</option>
              <option value="album" ${player.replayGainMode === 'album' ? 'selected' : ''}>按专辑 (Album Gain)</option>
            </select>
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

      <div class="panel-card">
        <h3>多端连接与投送 (Connect)</h3>
        <p class="panel-desc">通过 WebSocket 实时发现同一服务端下的 Web / 移动端设备，随时切换播放接管（也可在底部播放栏右侧一键弹出）。</p>
        <div id="connectDevicesList"></div>
      </div>

      <div class="panel-card">
        <h3>离线缓存管理</h3>
        <p class="panel-desc">已缓存 ${cachedTracks.length} 首曲目，占用 ${formatMB(offline.totalBytes())} / 配额 ${offline.getQuotaMB()} MB。断网时优先从本地 Cache Storage 播放。</p>
        <div class="form-grid" style="margin-bottom:12px">
          <div class="field">
            <label>缓存配额上限 (MB)</label>
            <input id="offlineQuotaInput" type="number" min="50" max="10240" value="${offline.getQuotaMB()}" />
          </div>
        </div>
        <div style="display:flex;gap:10px;flex-wrap:wrap">
          <button class="btn btn-secondary btn-sm" id="saveQuotaBtn">保存配额</button>
          <button class="btn btn-danger btn-sm" id="clearOfflineBtn">清空全部离线缓存</button>
        </div>
      </div>

      <div class="panel-card">
        <h3>已配置音源</h3>
        <p class="panel-desc">支持本地只读目录及标准 WebDAV（Alist / OpenList），密码在 API 响应中已自动脱敏。</p>
        <div id="sourcesList">
          ${sources
            .map(
              (src) => `
            <div class="source-item">
              <div>
                <div class="source-name">
                  ${escapeHtml(src.name)}
                  <span class="badge ${src.type === 'webdav' ? 'badge-accent' : ''}">${escapeHtml(src.type)}</span>
                </div>
                <div class="source-meta">
                  ${escapeHtml(src.type === 'webdav' ? src.url : src.path)} · ${src.trackCount} 首曲目
                  ${src.hasPassword ? ' · 已保存密码' : ''}
                </div>
              </div>
              <div class="source-actions">
                <button class="btn btn-secondary btn-sm" data-test-id="${escapeHtml(src.id)}">测试</button>
                ${!src.readOnly ? `<button class="btn btn-danger btn-sm" data-del-id="${escapeHtml(src.id)}">删除</button>` : ''}
              </div>
            </div>`
            )
            .join('')}
        </div>
        <div style="margin-top:14px">
          <button class="btn btn-primary" id="settingsScanBtn">立即扫描全部音源</button>
        </div>
      </div>

      <div class="panel-card">
        <h3>添加 WebDAV 音源（Alist / OpenList）</h3>
        <p class="panel-desc">后端会代理 WebDAV 请求并透传 HTTP Range，无跨域问题，支持无损拖拽。</p>
        <form id="addWebdavForm">
          <div class="form-grid">
            <div class="field">
              <label>音源名称</label>
              <input name="name" required placeholder="例如：OpenList 云盘曲库" />
            </div>
            <div class="field">
              <label>WebDAV 地址</label>
              <input name="url" type="url" required placeholder="http://localhost:5244/dav/music" />
            </div>
            <div class="field">
              <label>用户名（可选）</label>
              <input name="username" placeholder="admin" />
            </div>
            <div class="field">
              <label>密码（可选）</label>
              <input name="password" type="password" placeholder="••••••" />
            </div>
          </div>
          <div style="margin-top:14px">
            <button class="btn btn-primary" type="submit">保存音源</button>
          </div>
        </form>
      </div>

      <div class="panel-card">
        <h3>多用户与权限管理 (RBAC)</h3>
        <p class="panel-desc">支持管理员（admin）与听众（listener）角色隔离，听众不可修改音源或用户配置。</p>
        <div style="margin-bottom:14px">
          ${users
            .map(
              (u) => `
            <div class="source-item">
              <div>
                <div class="source-name">
                  ${escapeHtml(u.username)}
                  <span class="badge ${u.role === 'admin' ? 'badge-accent' : ''}">${escapeHtml(u.role)}</span>
                </div>
              </div>
              <div class="source-actions">
                ${u.username !== subInfo.username ? `<button class="btn btn-danger btn-sm" data-del-user="${escapeHtml(u.username)}">删除</button>` : '<span class="source-meta">默认管理员</span>'}
              </div>
            </div>`
            )
            .join('')}
        </div>
        <form id="addUserForm">
          <div class="form-grid">
            <div class="field">
              <label>用户名</label>
              <input name="username" required placeholder="例如：family" />
            </div>
            <div class="field">
              <label>密码</label>
              <input name="password" type="password" required placeholder="至少 6 位" />
            </div>
            <div class="field">
              <label>角色</label>
              <select name="role">
                <option value="listener">listener（听众）</option>
                <option value="admin">admin（管理员）</option>
              </select>
            </div>
          </div>
          <div style="margin-top:12px">
            <button class="btn btn-secondary btn-sm" type="submit">新增用户</button>
          </div>
        </form>
      </div>

      <div class="panel-card">
        <h3>OpenSubsonic 连接信息</h3>
        <p class="panel-desc">可直接接入 OpenMusic Flutter 跨平台客户端，或 Feishin、Symfonium、Substreamer、Amperfy。</p>
        <div class="code-kv">
          <span>Server URL</span><code>${escapeHtml(subInfo.serverUrl)}</code>
          <span>Username</span><code>${escapeHtml(subInfo.username)}</code>
          <span>Password</span><code>${escapeHtml(subInfo.password)}（见 .env ADMIN_PASSWORD）</code>
          <span>API Version</span><code>${escapeHtml(subInfo.apiVersion)}</code>
        </div>
        <div style="margin-top:14px">
          <button class="btn btn-secondary btn-sm" id="copySubsonicUrlBtn">复制 Server URL</button>
        </div>
      </div>
    </div>
  `;

  renderConnectPanel();

  $('settingAccent')?.addEventListener('change', (e) => {
    applyAccent(e.target.value);
    showToast(e.target.value === 'spotify' ? '已切换至 Spotify 翡翠绿' : '已切换至 Apple 绯红', 'success');
  });

  $('settingQuality')?.addEventListener('change', (e) => {
    player.setQuality(e.target.value);
    renderNowPlaying();
    showToast('已更新串流音质，将在下一首生效', 'success');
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

  $('saveQuotaBtn')?.addEventListener('click', () => {
    const mb = offline.setQuotaMB($('offlineQuotaInput').value);
    showToast(`离线缓存配额已设为 ${mb} MB`, 'success');
    renderSettings();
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
        renderSettings();
      },
    });
  });

  $('settingsScanBtn')?.addEventListener('click', triggerScan);
  $('copySubsonicUrlBtn')?.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(subInfo.serverUrl);
      showToast('已复制 OpenSubsonic 地址');
    } catch {
      showToast(subInfo.serverUrl);
    }
  });

  $('addWebdavForm')?.addEventListener('submit', async (e) => {
    e.preventDefault();
    const fd = new FormData(e.target);
    try {
      await api.createSource({
        name: fd.get('name'),
        type: 'webdav',
        url: fd.get('url'),
        username: fd.get('username'),
        password: fd.get('password'),
        enabled: true,
      });
      showToast('已添加 WebDAV 音源', 'success');
      renderSettings();
    } catch (err) {
      showToast(`添加失败: ${err.message}`, 'error');
    }
  });

  $('addUserForm')?.addEventListener('submit', async (e) => {
    e.preventDefault();
    const fd = new FormData(e.target);
    try {
      await api.createUser({
        username: fd.get('username'),
        password: fd.get('password'),
        role: fd.get('role'),
      });
      showToast('已新增用户', 'success');
      renderSettings();
    } catch (err) {
      showToast(`新增失败: ${err.message}`, 'error');
    }
  });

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
          renderSettings();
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
      openConfirmModal({
        title: '删除音源',
        message: `确定要删除音源「${targetSrc ? targetSrc.name : btn.dataset.delId}」吗？其已索引曲目也将从曲库移除。`,
        confirmText: '确认删除',
        danger: true,
        onConfirm: async () => {
          await api.deleteSource(btn.dataset.delId);
          showToast('已删除音源', 'success');
          renderSettings();
        },
      });
    });
  });
}

function buildAlbumGridHTML(albums) {
  return `<div class="album-grid">
    ${albums
      .map(
        (al) => `
      <div class="album-card" data-album-id="${escapeHtml(al.id)}">
        <div class="album-cover-wrap">
          <img src="${api.coverUrl(al.coverId || al.id)}" alt="" loading="lazy" />
          <button class="card-play-overlay" data-play-album="${escapeHtml(al.id)}" title="播放专辑" type="button">
            <svg viewBox="0 0 24 24" width="20" height="20"><path fill="currentColor" d="M8 5v14l11-7z"/></svg>
          </button>
        </div>
        <div class="album-title">${escapeHtml(al.name)}</div>
        <div class="album-sub">${escapeHtml(al.artist)}</div>
      </div>`
      )
      .join('')}
  </div>`;
}

function buildTrackTableHTML(tracks, opts = {}) {
  return `<table class="track-table">
    <thead>
      <tr>
        <th style="width:42px;text-align:center">#</th>
        <th>歌曲</th>
        <th>专辑</th>
        <th>格式</th>
        <th style="width:162px;text-align:right">操作</th>
      </tr>
    </thead>
    <tbody>
      ${tracks
        .map((tr, idx) => {
          const isStarred = state.starredIds.has(tr.id) || Boolean(tr.starred);
          const isCached = offline.isCached(tr.id);
          const artistHtml = tr.artistId
            ? `<button class="meta-link" data-jump-artist="${escapeHtml(tr.artistId)}" type="button">${escapeHtml(tr.artist)}</button>`
            : escapeHtml(tr.artist);
          const albumHtml = tr.albumId
            ? `<button class="meta-link" data-jump-album="${escapeHtml(tr.albumId)}" type="button">${escapeHtml(tr.album)}</button>`
            : escapeHtml(tr.album);
          return `
        <tr class="track-row" data-track-idx="${idx}" data-track-id="${escapeHtml(tr.id)}">
          <td class="track-idx-cell">
            <span class="track-num">${tr.trackNumber || idx + 1}</span>
            <span class="track-hover-play" aria-hidden="true">▶</span>
            <span class="eq-bars" aria-hidden="true"><span></span><span></span><span></span></span>
          </td>
          <td>
            <div class="track-cell-main">
              <img src="${api.coverUrl(tr.id)}" alt="" class="track-thumb" loading="lazy" />
              <div>
                <div class="track-title">${escapeHtml(tr.title)}</div>
                <div class="track-artist-sub">${artistHtml}</div>
              </div>
            </div>
          </td>
          <td style="color:var(--text-secondary)">${albumHtml}</td>
          <td><span class="badge">${escapeHtml(tr.suffix || 'audio')}</span></td>
          <td style="text-align:right;white-space:nowrap">
            <button class="icon-btn ${isStarred ? 'active' : ''}" data-star-id="${escapeHtml(tr.id)}" title="${isStarred ? '取消收藏' : '收藏歌曲'}">${isStarred ? '♥' : '♡'}</button>
            <button class="icon-btn ${isCached ? 'active' : ''}" data-cache-idx="${idx}" title="${isCached ? '已离线缓存（点击移除）' : '缓存到本地离线播放'}">${isCached ? '✓' : '↓'}</button>
            ${
              opts.playlistId
                ? `<button class="icon-btn" data-remove-pl="${escapeHtml(tr.id)}" title="移出歌单">−</button>`
                : `<button class="icon-btn" data-add-pl="${escapeHtml(tr.id)}" title="添加到歌单">+</button>`
            }
            <button class="icon-btn" data-more-idx="${idx}" title="更多操作" type="button">⋯</button>
          </td>
        </tr>`;
        })
        .join('')}
    </tbody>
  </table>`;
}

function closeContextMenu() {
  if (!els.contextMenu) return;
  els.contextMenu.classList.add('hidden');
  els.contextMenu.innerHTML = '';
}

function openTrackContextMenu(track, tracks, idx, x, y, opts = {}) {
  if (!els.contextMenu || !track) return;
  const isStarred = state.starredIds.has(track.id) || Boolean(track.starred);
  const isCached = offline.isCached(track.id);
  els.contextMenu.innerHTML = `
    <button class="context-menu-item" data-cm="play" type="button">▶ 立即播放</button>
    <button class="context-menu-item" data-cm="play-next" type="button">⤴ 下一首播放</button>
    <button class="context-menu-item" data-cm="add-queue" type="button">☰ 加入待播队列</button>
    <div class="context-menu-sep"></div>
    ${track.albumId ? `<button class="context-menu-item" data-cm="goto-album" type="button">◎ 前往专辑</button>` : ''}
    ${track.artistId ? `<button class="context-menu-item" data-cm="goto-artist" type="button">♪ 前往艺人</button>` : ''}
    <button class="context-menu-item" data-cm="add-pl" type="button">＋ 添加到播放列表…</button>
    <button class="context-menu-item" data-cm="star" type="button">${isStarred ? '♥ 取消收藏' : '♡ 收藏歌曲'}</button>
    <button class="context-menu-item" data-cm="cache" type="button">${isCached ? '✕ 移除离线缓存' : '↓ 离线缓存'}</button>
    ${opts.playlistId ? `<div class="context-menu-sep"></div><button class="context-menu-item danger" data-cm="remove-pl" type="button">− 移出当前歌单</button>` : ''}
  `;
  els.contextMenu.classList.remove('hidden');
  const rect = els.contextMenu.getBoundingClientRect();
  const left = Math.max(8, Math.min(x, window.innerWidth - rect.width - 8));
  const top = Math.max(8, Math.min(y, window.innerHeight - rect.height - 8));
  els.contextMenu.style.left = `${left}px`;
  els.contextMenu.style.top = `${top}px`;

  els.contextMenu.querySelectorAll('[data-cm]').forEach((btn) => {
    btn.addEventListener('click', async (e) => {
      e.stopPropagation();
      const action = btn.dataset.cm;
      closeContextMenu();
      try {
        if (action === 'play') {
          player.playQueue(tracks, idx);
        } else if (action === 'play-next') {
          player.playNext(track);
          showToast(`已将「${track.title}」插队到下一首`, 'success');
        } else if (action === 'add-queue') {
          player.addToQueue(track);
          showToast(`已将「${track.title}」加入待播队列`, 'success');
        } else if (action === 'goto-album' && track.albumId) {
          navigate('album', { id: track.albumId });
        } else if (action === 'goto-artist' && track.artistId) {
          navigate('artist', { id: track.artistId });
        } else if (action === 'add-pl') {
          openAddToPlaylistModal(track.id);
        } else if (action === 'star') {
          await toggleStarTrack(track.id);
        } else if (action === 'cache') {
          if (offline.isCached(track.id)) {
            await offline.removeTrack(track.id);
            showToast('已移除离线缓存');
          } else {
            await offline.cacheTrack(track, player.quality);
            showToast(`已离线缓存「${track.title}」`, 'success');
          }
          renderNowPlaying();
        } else if (action === 'remove-pl' && opts.playlistId) {
          await api.removeTrackFromPlaylist(opts.playlistId, track.id);
          showToast('已从歌单移除');
          renderPlaylistDetail(opts.playlistId);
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

function bindTrackRows(tracks, opts = {}, rootEl = els.viewContainer) {
  rootEl.querySelectorAll('.track-row').forEach((row) => {
    const idx = Number(row.dataset.trackIdx);
    row.addEventListener('click', (e) => {
      if (e.target.closest('button')) return;
      player.playQueue(tracks, idx);
    });
    row.addEventListener('contextmenu', (e) => {
      e.preventDefault();
      const tr = tracks[idx];
      if (tr) openTrackContextMenu(tr, tracks, idx, e.clientX, e.clientY, opts);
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
      try {
        await toggleStarTrack(btn.dataset.starId);
      } catch (err) {
        showToast(`操作失败: ${err.message}`, 'error');
      }
    });
  });
  rootEl.querySelectorAll('[data-cache-idx]').forEach((btn) => {
    btn.addEventListener('click', async (e) => {
      e.stopPropagation();
      const tr = tracks[Number(btn.dataset.cacheIdx)];
      if (!tr) return;
      if (offline.isCached(tr.id)) {
        await offline.removeTrack(tr.id);
        btn.textContent = '↓';
        btn.classList.remove('active');
        showToast('已移除离线缓存');
        renderNowPlaying();
        return;
      }
      btn.disabled = true;
      btn.textContent = '…';
      try {
        await offline.cacheTrack(tr, player.quality);
        btn.textContent = '✓';
        btn.classList.add('active');
        showToast(`已离线缓存「${tr.title}」`, 'success');
        renderNowPlaying();
      } catch (err) {
        btn.textContent = '↓';
        showToast(err.message, 'error');
      } finally {
        btn.disabled = false;
      }
    });
  });
  rootEl.querySelectorAll('[data-add-pl]').forEach((btn) => {
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      openAddToPlaylistModal(btn.dataset.addPl);
    });
  });
  rootEl.querySelectorAll('[data-remove-pl]').forEach((btn) => {
    btn.addEventListener('click', async (e) => {
      e.stopPropagation();
      if (!opts.playlistId) return;
      await api.removeTrackFromPlaylist(opts.playlistId, btn.dataset.removePl);
      showToast('已从歌单移除');
      renderPlaylistDetail(opts.playlistId);
    });
  });
  highlightPlayingRows();
}

function openModal(html) {
  els.modalCard.innerHTML = html;
  els.modalBackdrop.classList.remove('hidden');
}

function closeModal() {
  els.modalBackdrop.classList.add('hidden');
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

async function openAddToPlaylistModal(trackId) {
  await refreshSidebarPlaylists();
  if (!state.playlists.length) {
    showToast('请先创建一个播放列表');
    openNewPlaylistModal();
    return;
  }
  openModal(`
    <h3 style="margin:0 0 14px">添加到播放列表</h3>
    <div style="display:flex;flex-direction:column;gap:8px">
      ${state.playlists
        .map(
          (pl) => `<button class="btn btn-secondary" style="text-align:left" data-pick-pl="${escapeHtml(pl.id)}">${escapeHtml(pl.name)} (${pl.trackCount})</button>`
        )
        .join('')}
    </div>
    <div class="modal-actions">
      <button type="button" class="btn btn-secondary" id="modalCancelBtn">关闭</button>
    </div>
  `);
  $('modalCancelBtn').addEventListener('click', closeModal);
  els.modalCard.querySelectorAll('[data-pick-pl]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      await api.addTrackToPlaylist(btn.dataset.pickPl, trackId);
      closeModal();
      showToast('已添加到播放列表', 'success');
      refreshSidebarPlaylists();
    });
  });
}

async function triggerScan() {
  els.quickScanBtn.disabled = true;
  els.quickScanBtn.textContent = '扫描中…';
  try {
    const res = await api.scanLibrary();
    showToast(`扫描完成：${res.tracks} 首歌曲，${res.albums} 张专辑（${res.durationMs}ms）`, 'success');
    if (['home', 'albums', 'artists', 'tracks', 'settings'].includes(state.view)) {
      navigate(state.view);
    }
  } catch (err) {
    showToast(`扫描失败: ${err.message}`, 'error');
  } finally {
    els.quickScanBtn.disabled = false;
    els.quickScanBtn.textContent = '扫描曲库';
  }
}

function openShortcutsModal() {
  openModal(`
    <h3 style="margin:0 0 12px">键盘快捷键</h3>
    <div class="shortcut-grid">
      <span>播放 / 暂停</span><kbd>Space</kbd>
      <span>聚焦全局搜索</span><kbd>/</kbd>
      <span>快捷命令搜索</span><kbd>⌘ / Ctrl + K</kbd>
      <span>快退 / 快进 5 秒</span><kbd>← / →</kbd>
      <span>上一首 / 下一首</span><kbd>Shift + ← / →</kbd>
      <span>音量增大 / 减小</span><kbd>↑ / ↓</kbd>
      <span>静音切换</span><kbd>M</kbd>
      <span>随机播放切换</span><kbd>S</kbd>
      <span>循环模式切换</span><kbd>R</kbd>
      <span>打开 / 关闭歌词面板</span><kbd>L</kbd>
      <span>打开 / 关闭待播队列</span><kbd>Q</kbd>
      <span>页面后退 / 前进</span><kbd>Alt + ← / →</kbd>
      <span>关闭弹窗 / 菜单 / 抽屉</span><kbd>Esc</kbd>
      <span>显示快捷键说明</span><kbd>?</kbd>
    </div>
    <div class="modal-actions">
      <button type="button" class="btn btn-primary" id="modalCancelBtn">知道了</button>
    </div>
  `);
  $('modalCancelBtn')?.addEventListener('click', closeModal);
}

function bindEvents() {
  document.querySelectorAll('.nav-item[data-view], .mobile-nav-item[data-view]').forEach((btn) => {
    btn.addEventListener('click', () => navigate(btn.dataset.view));
  });

  els.navBackBtn?.addEventListener('click', goBack);
  els.navForwardBtn?.addEventListener('click', goForward);
  els.shortcutsBtn?.addEventListener('click', openShortcutsModal);

  const handleSearch = (val) => {
    state.search = val.trim();
    if (!state.search) return navigate('home');
    navigate('search', { q: state.search });
  };
  let searchTimer;
  const onInput = (e) => {
    const val = e.target.value;
    if (e.target !== els.globalSearch) els.globalSearch.value = val;
    if (e.target !== els.mobileSearchInput) els.mobileSearchInput.value = val;
    clearTimeout(searchTimer);
    searchTimer = setTimeout(() => handleSearch(val), 260);
  };
  els.globalSearch.addEventListener('input', onInput);
  els.mobileSearchInput.addEventListener('input', onInput);

  els.quickScanBtn.addEventListener('click', triggerScan);
  els.newPlaylistBtn.addEventListener('click', openNewPlaylistModal);
  els.themeToggle.addEventListener('click', () => {
    const cur = document.documentElement.getAttribute('data-theme');
    applyTheme(cur === 'dark' ? 'light' : 'dark');
  });
  els.accentToggle.addEventListener('click', () => {
    const cur = document.documentElement.getAttribute('data-accent');
    const next = cur === 'spotify' ? 'apple' : 'spotify';
    applyAccent(next);
    showToast(next === 'spotify' ? '已切换至 Spotify 翡翠绿' : '已切换至 Apple 绯红', 'success');
  });

  els.playerCover.addEventListener('click', () => openDrawer('now'));
  els.playerStarBtn.addEventListener('click', () => {
    const cur = player.currentTrack();
    if (cur) toggleStarTrack(cur.id).catch((err) => showToast(err.message, 'error'));
  });

  els.playPauseBtn.addEventListener('click', () => player.togglePlay());
  els.prevBtn.addEventListener('click', () => player.prev());
  els.nextBtn.addEventListener('click', () => player.next());
  els.shuffleBtn.addEventListener('click', () => {
    const on = player.toggleShuffle();
    els.shuffleBtn.classList.toggle('active', on);
  });
  els.repeatBtn.addEventListener('click', () => {
    const mode = player.cycleRepeat();
    els.repeatBtn.classList.toggle('active', mode !== 'off');
    els.repeatBtn.title = `循环模式：${mode}`;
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
    if (!state.isSeeking) {
      player.seekRatio(ratio);
    }
  });
  els.volumeBar.addEventListener('input', (e) => {
    const v = Number(e.target.value);
    updateRangeFill(els.volumeBar, v);
    player.setVolume(v);
  });
  els.muteBtn.addEventListener('click', () => {
    const muted = player.toggleMute();
    els.muteBtn.classList.toggle('active', muted);
    updateRangeFill(els.volumeBar, muted ? 0 : player.volume);
  });

  els.nowPlayingToggleBtn.addEventListener('click', () => {
    if (!els.sideDrawer.classList.contains('hidden') && state.drawerTab === 'now') closeDrawer();
    else openDrawer('now');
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

  els.connectToggleBtn.addEventListener('click', (e) => {
    e.stopPropagation();
    els.connectPopover.classList.toggle('hidden');
    renderConnectPopover();
  });
  document.addEventListener('click', (e) => {
    if (!els.connectPopover.classList.contains('hidden') && !e.target.closest('#connectPopover') && !e.target.closest('#connectToggleBtn')) {
      els.connectPopover.classList.add('hidden');
      renderConnectPopover();
    }
    if (els.contextMenu && !els.contextMenu.classList.contains('hidden') && !e.target.closest('#contextMenu')) {
      closeContextMenu();
    }
  });
  els.mainScroll?.addEventListener('scroll', closeContextMenu, { passive: true });
  window.addEventListener('resize', closeContextMenu);

  els.modalBackdrop.addEventListener('click', (e) => {
    if (e.target === els.modalBackdrop) closeModal();
  });

  window.addEventListener('keydown', (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      els.globalSearch?.focus();
      els.globalSearch?.select();
      return;
    }
    if (e.key === 'Escape') {
      closeContextMenu();
      if (!els.modalBackdrop.classList.contains('hidden')) closeModal();
      else if (!els.sideDrawer.classList.contains('hidden')) closeDrawer();
      return;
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
    } else if (e.key === '/') {
      e.preventDefault();
      els.globalSearch?.focus();
      els.globalSearch?.select();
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
    } else if (e.key === 'ArrowDown') {
      e.preventDefault();
      const v = Math.max(0, Number((player.volume - 0.05).toFixed(2)));
      player.setVolume(v);
      els.volumeBar.value = String(v);
      updateRangeFill(els.volumeBar, v);
    } else if (e.key.toLowerCase() === 'm') {
      const muted = player.toggleMute();
      els.muteBtn.classList.toggle('active', muted);
      updateRangeFill(els.volumeBar, muted ? 0 : player.volume);
    } else if (e.key.toLowerCase() === 's') {
      const on = player.toggleShuffle();
      els.shuffleBtn.classList.toggle('active', on);
    } else if (e.key.toLowerCase() === 'r') {
      const mode = player.cycleRepeat();
      els.repeatBtn.classList.toggle('active', mode !== 'off');
      els.repeatBtn.title = `循环模式：${mode}`;
      showToast(mode === 'one' ? '单曲循环' : mode === 'all' ? '列表循环' : '关闭循环');
    } else if (e.key.toLowerCase() === 'l') {
      if (!els.sideDrawer.classList.contains('hidden') && state.drawerTab === 'lyrics') closeDrawer();
      else openDrawer('lyrics');
    } else if (e.key.toLowerCase() === 'q') {
      if (!els.sideDrawer.classList.contains('hidden') && state.drawerTab === 'queue') closeDrawer();
      else openDrawer('queue');
    }
  });
}

async function boot() {
  initTheme();
  initAccent();
  updateRangeFill(els.volumeBar, player.volume);
  bindEvents();
  connect.connect();
  renderConnectPopover();
  if ('serviceWorker' in navigator) {
    navigator.serviceWorker.register('/sw.js').catch(() => {});
  }
  await Promise.all([refreshSidebarPlaylists(), refreshStarredIds()]);
  await restorePlaybackSession();
  await navigate('home');
}

boot();
