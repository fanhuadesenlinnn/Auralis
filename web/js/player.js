import { api } from './api.js';
import { normalizeQualityId } from './quality.js';

/**
 * Audio playback controller with:
 * - Dual <audio> preloading for Gapless playback & optional Crossfade (0-8s)
 * - ReplayGain loudness normalization via Web Audio API GainNode
 * - Optional FFmpeg transcode quality selection
 * - Automatic scrobble reporting & OS Media Session API integration
 */
export class Player {
  constructor(primaryAudioEl, callbacks = {}) {
    this.decks = [primaryAudioEl, this.createSecondaryAudio()];
    this.activeDeckIdx = 0;
    this.audio = this.decks[0];
    this.cb = callbacks;
    this.queue = [];
    this.currentIndex = -1;
    this.shuffle = false;
    this.repeat = 'off'; // 'off' | 'all' | 'one'
    const savedVol = Number(localStorage.getItem('openmusic_volume'));
    this.volume = Number.isFinite(savedVol) && savedVol >= 0 && savedVol <= 1 ? savedVol : 0.85;
    this.muted = localStorage.getItem('openmusic_muted') === 'true';

    // Smart shuffle bag & back-history so shuffle never repeats immediately and prev() works
    this.shuffleBag = [];
    this.shuffleHistory = [];

    // Sleep timer state
    this._sleepTimerId = null;
    this._sleepTickId = null;
    this.sleepEndsAt = 0;
    this.sleepAfterTrack = false;

    // Phase 3 settings persisted in localStorage (unified across Local, WebDAV & Online)
    this.quality = normalizeQualityId(localStorage.getItem('openmusic_quality') || 'original');
    this.downloadQuality = normalizeQualityId(localStorage.getItem('openmusic_download_quality') || this.quality);
    this.gapless = localStorage.getItem('openmusic_gapless') !== 'false';
    this.crossfadeSec = Number(localStorage.getItem('openmusic_crossfade') || 0);
    this.replayGainMode = localStorage.getItem('openmusic_replaygain') || 'track'; // 'off' | 'track' | 'album'

    this.preloadedTrackId = null;
    this.crossfading = false;
    this.scrobbledTrackId = null;
    this.deckBlobUrls = [null, null];
    this._restoringSession = false;

    // Web Audio API graph for ReplayGain (initialized lazily on user gesture)
    this.audioCtx = null;
    this.gainNodes = [null, null];

    this.decks.forEach((el, idx) => {
      el.volume = this.volume;
      el.muted = this.muted;
      el.crossOrigin = 'anonymous';
      el.addEventListener('timeupdate', () => {
        if (idx !== this.activeDeckIdx) return;
        this.handleTimeUpdate(el);
      });
      el.addEventListener('loadedmetadata', () => {
        if (idx !== this.activeDeckIdx) return;
        this._restoringSession = false;
        this.cb.onTimeUpdate?.(el.currentTime, el.duration);
      });
      el.addEventListener('play', () => {
        if (idx !== this.activeDeckIdx) return;
        this.cb.onStateChange?.(true);
      });
      el.addEventListener('pause', () => {
        if (idx !== this.activeDeckIdx) return;
        this.cb.onStateChange?.(false);
      });
      el.addEventListener('ended', () => {
        if (idx !== this.activeDeckIdx) return;
        this.handleEnded();
      });
      el.addEventListener('error', () => {
        if (idx !== this.activeDeckIdx) return;
        if (this._restoringSession) {
          // A cross-reload auto-restore can point at an old/unavailable track. Do not
          // show the generic user-facing audio error on every refresh: drop the
          // stale session state instead.
          this._restoringSession = false;
          this.queue = [];
          this.currentIndex = -1;
          this.cb.onRestoreError?.();
          return;
        }
        const cur = this.currentTrack();
        if (cur && cur.sourceType === 'lx') {
          this.cb.onError?.('在线音源音频流无法播放（链接已失效或受平台/VIP 限制），请尝试其他平台结果或切换 LX 源');
        } else {
          this.cb.onError?.('音频加载失败，请检查文件或 WebDAV 连通性');
        }
      });
    });

    this.bindMediaSession();
  }

  createSecondaryAudio() {
    const el = document.createElement('audio');
    el.preload = 'auto';
    el.style.display = 'none';
    document.body.appendChild(el);
    return el;
  }

  setQuality(q, { reloadCurrent = true } = {}) {
    const next = normalizeQualityId(q || 'original');
    const changed = next !== this.quality;
    this.quality = next;
    localStorage.setItem('openmusic_quality', this.quality);
    // Invalidate standby deck preloaded at the old quality
    const standbyIdx = 1 - this.activeDeckIdx;
    this.decks[standbyIdx].pause();
    this.clearDeckUrl(standbyIdx);
    this.preloadedTrackId = null;
    if (reloadCurrent && changed) {
      this.reloadCurrentQuality().catch(() => {});
    } else {
      this.cb.onQualityChange?.(this.quality, this.currentTrack());
    }
  }

  setDownloadQuality(q) {
    this.downloadQuality = normalizeQualityId(q || 'original');
    localStorage.setItem('openmusic_download_quality', this.downloadQuality);
    this.cb.onQualityChange?.(this.quality, this.currentTrack());
  }

  async reloadCurrentQuality() {
    const track = this.currentTrack();
    if (!track || track.sourceType === 'lx') {
      this.cb.onQualityChange?.(this.quality, track);
      return false;
    }
    const pos = Number.isFinite(this.audio.currentTime) ? this.audio.currentTime : 0;
    const wasPlaying = !this.audio.paused;
    const url = await this.resolveUrl(track);
    this.setDeckUrl(this.activeDeckIdx, url);
    this.audio.volume = this.muted ? 0 : this.volume;
    this.applyReplayGain(this.activeDeckIdx, track);
    if (pos > 0.5) {
      const seekOnce = () => {
        this.seekSeconds(pos);
        this.audio.removeEventListener('loadedmetadata', seekOnce);
      };
      this.audio.addEventListener('loadedmetadata', seekOnce);
    }
    this.audio.load();
    if (wasPlaying) {
      this.audio.play().catch((err) => {
        this.cb.onError?.(`音质切换后播放受阻: ${err.message || '请点击播放按钮'}`);
      });
    }
    this.cb.onQualityChange?.(this.quality, track);
    return true;
  }

  setGapless(enabled) {
    this.gapless = Boolean(enabled);
    localStorage.setItem('openmusic_gapless', String(this.gapless));
  }

  setCrossfade(sec) {
    this.crossfadeSec = Math.max(0, Math.min(8, Number(sec) || 0));
    localStorage.setItem('openmusic_crossfade', String(this.crossfadeSec));
  }

  setReplayGainMode(mode) {
    this.replayGainMode = mode || 'off';
    localStorage.setItem('openmusic_replaygain', this.replayGainMode);
    this.applyReplayGain(this.activeDeckIdx, this.currentTrack());
  }

  ensureAudioGraph() {
    if (this.audioCtx || typeof AudioContext === 'undefined') return;
    try {
      this.audioCtx = new AudioContext();
      this.decks.forEach((el, idx) => {
        const src = this.audioCtx.createMediaElementSource(el);
        const gain = this.audioCtx.createGain();
        src.connect(gain);
        gain.connect(this.audioCtx.destination);
        this.gainNodes[idx] = gain;
      });
    } catch {
      this.audioCtx = null;
    }
  }

  applyReplayGain(deckIdx, track) {
    const gainNode = this.gainNodes[deckIdx];
    if (!gainNode) return;
    if (!track || this.replayGainMode === 'off') {
      gainNode.gain.value = 1.0;
      return;
    }
    const db = this.replayGainMode === 'album'
      ? (track.replayGainAlbum || track.replayGainTrack || 0)
      : (track.replayGainTrack || track.replayGainAlbum || 0);
    // Clamp gain between -18dB and +6dB to avoid clipping
    const clamped = Math.max(-18, Math.min(6, db));
    gainNode.gain.value = Math.pow(10, clamped / 20);
  }

  currentTrack() {
    if (this.currentIndex < 0 || this.currentIndex >= this.queue.length) return null;
    return this.queue[this.currentIndex];
  }

  peekNextIndex() {
    if (!this.queue.length) return -1;
    if (this.repeat === 'one') return this.currentIndex;
    if (this.shuffle && this.queue.length > 1) return -1;
    if (this.currentIndex + 1 < this.queue.length) return this.currentIndex + 1;
    if (this.repeat === 'all') return 0;
    return -1;
  }

  resetShuffleState() {
    this.shuffleBag = [];
    this.shuffleHistory = [];
  }

  _refillShuffleBag(excludeIdx = -1) {
    const pool = [];
    for (let i = 0; i < this.queue.length; i += 1) { if (i !== excludeIdx) pool.push(i); }
    for (let i = pool.length - 1; i > 0; i -= 1) {
      const j = Math.floor(Math.random() * (i + 1));
      [pool[i], pool[j]] = [pool[j], pool[i]];
    }
    this.shuffleBag = pool;
  }

  _pickNextShuffleIndex() {
    if (this.queue.length <= 1) return this.currentIndex;
    this.shuffleBag = this.shuffleBag.filter((i) => i >= 0 && i < this.queue.length && i !== this.currentIndex);
    if (!this.shuffleBag.length) {
      this._refillShuffleBag(this.currentIndex);
    }
    return this.shuffleBag.length ? this.shuffleBag.pop() : this.currentIndex;
  }

  playQueue(tracks, startIndex = 0) {
    if (!tracks || !tracks.length) return;
    this.queue = [...tracks];
    this.currentIndex = Math.max(0, Math.min(startIndex, tracks.length - 1));
    this.resetShuffleState();
    this.loadAndPlay(this.queue[this.currentIndex]);
    this.cb.onQueueChange?.(this.queue, this.currentIndex);
  }

  /**
   * "Play Next": inserts track immediately after the current track.
   */
  playNext(track) {
    if (!track) return;
    if (!this.queue.length || this.currentIndex < 0) {
      this.playQueue([track], 0);
      return;
    }
    this.queue.splice(this.currentIndex + 1, 0, track);
    this.preloadedTrackId = null;
    this.cb.onQueueChange?.(this.queue, this.currentIndex);
  }

  /**
   * "Add to Queue": appends track to the end of the queue.
   */
  addToQueue(track) {
    if (!track) return;
    if (!this.queue.length || this.currentIndex < 0) {
      this.playQueue([track], 0);
      return;
    }
    this.queue.push(track);
    this.cb.onQueueChange?.(this.queue, this.currentIndex);
  }

  removeFromQueue(index) {
    if (index < 0 || index >= this.queue.length) return;
    if (index === this.currentIndex) return;
    this.queue.splice(index, 1);
    if (index < this.currentIndex) {
      this.currentIndex -= 1;
    }
    this.preloadedTrackId = null;
    this.cb.onQueueChange?.(this.queue, this.currentIndex);
  }

  moveInQueue(fromIdx, toIdx) {
    if (
      fromIdx < 0 || fromIdx >= this.queue.length ||
      toIdx < 0 || toIdx >= this.queue.length ||
      fromIdx === toIdx
    ) return;
    const [moved] = this.queue.splice(fromIdx, 1);
    this.queue.splice(toIdx, 0, moved);
    if (this.currentIndex === fromIdx) {
      this.currentIndex = toIdx;
    } else if (fromIdx < this.currentIndex && toIdx >= this.currentIndex) {
      this.currentIndex -= 1;
    } else if (fromIdx > this.currentIndex && toIdx <= this.currentIndex) {
      this.currentIndex += 1;
    }
    this.preloadedTrackId = null;
    this.cb.onQueueChange?.(this.queue, this.currentIndex);
  }

  clearUpcoming() {
    if (this.currentIndex < 0 || this.currentIndex >= this.queue.length - 1) return;
    this.queue = this.queue.slice(0, this.currentIndex + 1);
    this.preloadedTrackId = null;
    this.cb.onQueueChange?.(this.queue, this.currentIndex);
  }

  async restoreSession(tracks, startIndex = 0, positionSec = 0) {
    if (!tracks || !tracks.length) return;
    this.crossfading = false;
    this.preloadedTrackId = null;
    this.queue = [...tracks];
    this.currentIndex = Math.max(0, Math.min(startIndex, tracks.length - 1));
    const track = this.queue[this.currentIndex];
    this._restoringSession = true;
    let url;
    try {
      url = await this.resolveUrl(track);
    } catch {
      this._restoringSession = false;
      this.queue = [];
      this.currentIndex = -1;
      this.cb.onRestoreError?.();
      return;
    }
    this.setDeckUrl(this.activeDeckIdx, url);
    this.audio.volume = this.muted ? 0 : this.volume;
    this.applyReplayGain(this.activeDeckIdx, track);
    if (positionSec > 0) {
      const seekOnce = () => {
        this.seekSeconds(positionSec);
        this.audio.removeEventListener('loadedmetadata', seekOnce);
      };
      this.audio.addEventListener('loadedmetadata', seekOnce);
    }
    this.audio.load();
    this.updateMediaSession(track);
    this.cb.onTrackChange?.(track, this.currentIndex);
    this.cb.onQueueChange?.(this.queue, this.currentIndex);
  }

  async resolveUrl(track) {
    if (this.cb.resolveUrl) {
      return await this.cb.resolveUrl(track, this.quality);
    }
    return api.streamUrl(track.id, this.quality);
  }

  setDeckUrl(deckIdx, url) {
    const prev = this.deckBlobUrls[deckIdx];
    if (prev && prev.startsWith('blob:') && prev !== url) {
      URL.revokeObjectURL(prev);
    }
    this.deckBlobUrls[deckIdx] = url && url.startsWith('blob:') ? url : null;
    this.decks[deckIdx].src = url;
  }

  clearDeckUrl(deckIdx) {
    const prev = this.deckBlobUrls[deckIdx];
    if (prev && prev.startsWith('blob:')) {
      URL.revokeObjectURL(prev);
    }
    this.deckBlobUrls[deckIdx] = null;
    this.decks[deckIdx].removeAttribute('src');
  }

  async preloadNext() {
    if (!this.gapless && this.crossfadeSec <= 0) return;
    const nextIdx = this.peekNextIndex();
    if (nextIdx < 0 || nextIdx === this.currentIndex) return;
    const nextTrack = this.queue[nextIdx];
    if (!nextTrack || this.preloadedTrackId === nextTrack.id) return;

    const standbyIdx = 1 - this.activeDeckIdx;
    const standby = this.decks[standbyIdx];
    const url = await this.resolveUrl(nextTrack);
    this.setDeckUrl(standbyIdx, url);
    standby.load();
    this.preloadedTrackId = nextTrack.id;
  }

  async loadAndPlay(track, usePreloadedStandby = false) {
    if (!track) return;
    this._restoringSession = false;
    this.ensureAudioGraph();
    if (this.audioCtx && this.audioCtx.state === 'suspended') {
      this.audioCtx.resume().catch(() => {});
    }

    this.scrobbledTrackId = null;
    this.crossfading = false;

    if (usePreloadedStandby && this.preloadedTrackId === track.id) {
      const oldIdx = this.activeDeckIdx;
      const oldAudio = this.audio;
      this.activeDeckIdx = 1 - this.activeDeckIdx;
      this.audio = this.decks[this.activeDeckIdx];
      this.preloadedTrackId = null;

      oldAudio.pause();
      oldAudio.currentTime = 0;
      this.clearDeckUrl(oldIdx);
      this.audio.volume = this.muted ? 0 : this.volume;
      this.applyReplayGain(this.activeDeckIdx, track);
      this.audio.play().catch((err) => {
        this.cb.onError?.(`播放受阻: ${err.message || '请点击播放按钮'}`);
      });
    } else {
      const standbyIdx = 1 - this.activeDeckIdx;
      const standby = this.decks[standbyIdx];
      standby.pause();
      this.clearDeckUrl(standbyIdx);
      this.preloadedTrackId = null;

      const url = await this.resolveUrl(track);
      this.setDeckUrl(this.activeDeckIdx, url);
      this.audio.volume = this.muted ? 0 : this.volume;
      this.applyReplayGain(this.activeDeckIdx, track);
      this.audio.play().catch((err) => {
        this.cb.onError?.(`播放受阻: ${err.message || '请点击播放按钮'}`);
      });
    }

    this.updateMediaSession(track);
    this.cb.onTrackChange?.(track, this.currentIndex);
  }

  handleTimeUpdate(el) {
    const cur = el.currentTime;
    const dur = el.duration;
    this.cb.onTimeUpdate?.(cur, dur);

    const track = this.currentTrack();
    if (!track) return;

    // Scrobble once after 30s or 50% of track (supports both local/WebDAV and online tracks via snapshot)
    if (this.scrobbledTrackId !== track.id && Number.isFinite(dur) && dur > 5) {
      if (cur >= 30 || cur >= dur * 0.5) {
        this.scrobbledTrackId = track.id;
        api.scrobble(track.id, {
          title: track.title || '',
          artist: track.artist || '',
          album: track.album || '',
          duration: Math.round(track.duration || dur || 0),
          cover: track.cover || '',
          sourceType: track.sourceType || '',
        }).catch(() => {});
      }
    }

    // Preload next track 15s before end
    if (Number.isFinite(dur) && dur > 15 && dur - cur <= 15) {
      this.preloadNext();
    }

    // Crossfade trigger when enabled
    if (this.crossfadeSec > 0 && !this.crossfading && Number.isFinite(dur) && dur > this.crossfadeSec + 2) {
      const remaining = dur - cur;
      const nextIdx = this.peekNextIndex();
      if (remaining <= this.crossfadeSec && nextIdx >= 0 && nextIdx !== this.currentIndex && this.preloadedTrackId === this.queue[nextIdx].id) {
        this.startCrossfade(nextIdx, remaining);
      }
    }
  }

  startCrossfade(nextIdx, durationSec) {
    this.crossfading = true;
    const nextTrack = this.queue[nextIdx];
    const outgoingIdx = this.activeDeckIdx;
    const outgoing = this.audio;
    const incomingIdx = 1 - this.activeDeckIdx;
    const incoming = this.decks[incomingIdx];

    this.currentIndex = nextIdx;
    this.activeDeckIdx = incomingIdx;
    this.audio = incoming;
    this.preloadedTrackId = null;
    this.scrobbledTrackId = null;

    incoming.volume = 0;
    this.applyReplayGain(incomingIdx, nextTrack);
    incoming.play().catch(() => {});

    this.updateMediaSession(nextTrack);
    this.cb.onTrackChange?.(nextTrack, this.currentIndex);
    this.cb.onQueueChange?.(this.queue, this.currentIndex);

    const steps = 20;
    const stepMs = Math.max(50, (durationSec * 1000) / steps);
    let step = 0;
    const timer = setInterval(() => {
      step += 1;
      const ratio = Math.min(1, step / steps);
      const targetVol = this.muted ? 0 : this.volume;
      incoming.volume = targetVol * ratio;
      outgoing.volume = targetVol * (1 - ratio);
      if (step >= steps) {
        clearInterval(timer);
        outgoing.pause();
        outgoing.currentTime = 0;
        outgoing.volume = targetVol;
        this.clearDeckUrl(outgoingIdx);
        this.crossfading = false;
      }
    }, stepMs);
  }

  togglePlay() {
    if (!this.currentTrack()) return;
    if (this.audio.paused) {
      this.audio.play().catch(() => {});
    } else {
      this.audio.pause();
    }
  }

  seekRatio(ratio) {
    if (!Number.isFinite(this.audio.duration) || this.audio.duration <= 0) return;
    this.audio.currentTime = Math.max(0, Math.min(1, ratio)) * this.audio.duration;
  }

  seekSeconds(sec) {
    if (!Number.isFinite(this.audio.duration)) return;
    this.audio.currentTime = Math.max(0, Math.min(this.audio.duration, sec));
  }

  setVolume(val) {
    this.muted = false;
    this.volume = Math.max(0, Math.min(1, val));
    this.decks.forEach((el) => {
      el.muted = false;
      el.volume = this.volume;
    });
    localStorage.setItem('openmusic_volume', String(this.volume));
    localStorage.setItem('openmusic_muted', 'false');
  }

  toggleMute() {
    this.muted = !this.muted;
    this.decks.forEach((el) => { el.muted = this.muted; });
    localStorage.setItem('openmusic_muted', String(this.muted));
    return this.muted;
  }

  toggleShuffle() {
    this.shuffle = !this.shuffle;
    this.resetShuffleState();
    return this.shuffle;
  }

  cycleRepeat() {
    this.repeat = this.repeat === 'off' ? 'all' : this.repeat === 'all' ? 'one' : 'off';
    return this.repeat;
  }

  // ── Sleep Timer ────────────────────────────────────────────────────────────
  getSleepTimerState() {
    if (this.sleepAfterTrack) {
      return { active: true, mode: 'track', label: '本曲后停', remainingMin: 0 };
    }
    if (this.sleepEndsAt > Date.now()) {
      const remMs = this.sleepEndsAt - Date.now();
      const mins = Math.max(1, Math.ceil(remMs / 60000));
      return { active: true, mode: 'duration', label: `${mins}m`, remainingMin: mins };
    }
    return { active: false, mode: 'off', label: '', remainingMin: 0 };
  }

  setSleepTimer(minutes) {
    this.cancelSleepTimer({ silent: true });
    const ms = Math.max(1, Number(minutes) || 0) * 60000;
    this.sleepEndsAt = Date.now() + ms;
    this._sleepTimerId = setTimeout(() => {
      this.audio.pause();
      this.cancelSleepTimer();
      this.cb.onSleepTimerFired?.();
    }, ms);
    this._sleepTickId = setInterval(() => {
      this.cb.onSleepTimerChange?.(this.getSleepTimerState());
    }, 15000);
    this.cb.onSleepTimerChange?.(this.getSleepTimerState());
  }

  setSleepAfterTrack() {
    this.cancelSleepTimer({ silent: true });
    this.sleepAfterTrack = true;
    this.cb.onSleepTimerChange?.(this.getSleepTimerState());
  }

  cancelSleepTimer({ silent = false } = {}) {
    if (this._sleepTimerId) clearTimeout(this._sleepTimerId);
    if (this._sleepTickId) clearInterval(this._sleepTickId);
    this._sleepTimerId = null;
    this._sleepTickId = null;
    this.sleepEndsAt = 0;
    this.sleepAfterTrack = false;
    if (!silent) this.cb.onSleepTimerChange?.(this.getSleepTimerState());
  }

  next(preferPreloaded = false) {
    if (!this.queue.length) return;
    if (this.shuffle && this.queue.length > 1) {
      if (this.currentIndex >= 0) {
        this.shuffleHistory.push(this.currentIndex);
        if (this.shuffleHistory.length > 100) this.shuffleHistory.shift();
      }
      this.currentIndex = this._pickNextShuffleIndex();
    } else if (this.currentIndex + 1 < this.queue.length) {
      this.currentIndex += 1;
    } else if (this.repeat === 'all') {
      this.currentIndex = 0;
    } else {
      return;
    }
    this.loadAndPlay(this.queue[this.currentIndex], preferPreloaded);
    this.cb.onQueueChange?.(this.queue, this.currentIndex);
  }

  prev() {
    if (!this.queue.length) return;
    if (this.audio.currentTime > 3) {
      this.audio.currentTime = 0;
      return;
    }
    if (this.shuffle && this.shuffleHistory.length) {
      const prevIdx = this.shuffleHistory.pop();
      if (prevIdx >= 0 && prevIdx < this.queue.length) {
        this.currentIndex = prevIdx;
        this.loadAndPlay(this.queue[this.currentIndex], false);
        this.cb.onQueueChange?.(this.queue, this.currentIndex);
        return;
      }
    }
    if (this.currentIndex > 0) {
      this.currentIndex -= 1;
    } else if (this.repeat === 'all') {
      this.currentIndex = this.queue.length - 1;
    } else {
      this.audio.currentTime = 0;
      return;
    }
    this.loadAndPlay(this.queue[this.currentIndex], false);
    this.cb.onQueueChange?.(this.queue, this.currentIndex);
  }

  handleEnded() {
    if (this.crossfading) return;
    if (this.sleepAfterTrack) {
      this.cancelSleepTimer();
      this.audio.pause();
      this.cb.onSleepTimerFired?.();
      return;
    }
    if (this.repeat === 'one') {
      this.audio.currentTime = 0;
      this.audio.play().catch(() => {});
      return;
    }
    this.next(this.gapless);
  }

  bindMediaSession() {
    if (!('mediaSession' in navigator)) return;
    const ms = navigator.mediaSession;
    ms.setActionHandler('play', () => this.audio.play().catch(() => {}));
    ms.setActionHandler('pause', () => this.audio.pause());
    ms.setActionHandler('previoustrack', () => this.prev());
    ms.setActionHandler('nexttrack', () => this.next());
    ms.setActionHandler('seekto', (details) => {
      if (details.seekTime != null) this.seekSeconds(details.seekTime);
    });
  }

  updateMediaSession(track) {
    if (!('mediaSession' in navigator)) return;
    const coverSrc = track.cover || api.coverUrl(track.id);
    navigator.mediaSession.metadata = new MediaMetadata({
      title: track.title,
      artist: track.artist,
      album: track.album,
      artwork: [
        { src: coverSrc, sizes: '400x400' },
      ],
    });
  }
}
