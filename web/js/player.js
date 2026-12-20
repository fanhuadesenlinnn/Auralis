import { api } from './api.js?v=30';
import { normalizeQualityId } from './quality.js?v=30';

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

    // Web Audio API graph for ReplayGain (desktop-only, lazily attached when needed so
    // mobile & background playback stay on native <audio> without AudioContext suspension)
    this.audioCtx = null;
    this.gainNodes = [null, null];
    this.isMobile = this.detectMobileBrowser();
    this._lastPosSyncTs = 0;
    this._pendingRestorePos = 0;
    this._isBuffering = false;

    this.decks.forEach((el, idx) => {
      el.volume = this.volume;
      el.muted = this.muted;
      el.preload = 'auto';
      el.playsInline = true;
      el.setAttribute('playsinline', '');
      el.setAttribute('webkit-playsinline', '');
      el.setAttribute('x-webkit-airplay', 'allow');
      el.addEventListener('timeupdate', () => {
        if (idx !== this.activeDeckIdx) return;
        this.handleTimeUpdate(el);
      });
      el.addEventListener('loadedmetadata', () => {
        if (idx !== this.activeDeckIdx) return;
        this._restoringSession = false;
        this.applyPendingRestoreSeek(el, false);
        const reportTime = this._pendingRestorePos > 0 && (el.currentTime || 0) < 0.5
          ? Math.min(this._pendingRestorePos, el.duration || this._pendingRestorePos)
          : el.currentTime;
        this.cb.onTimeUpdate?.(reportTime, el.duration);
        this.emitBufferUpdate(el);
        this.updatePositionState(el, true);
      });
      el.addEventListener('loadeddata', () => {
        if (idx !== this.activeDeckIdx) return;
        this.applyPendingRestoreSeek(el, false);
        this.emitBufferUpdate(el);
      });
      el.addEventListener('progress', () => {
        if (idx !== this.activeDeckIdx) return;
        this.emitBufferUpdate(el);
      });
      el.addEventListener('waiting', () => {
        if (idx !== this.activeDeckIdx) return;
        this._isBuffering = true;
        this.emitBufferUpdate(el);
      });
      el.addEventListener('stalled', () => {
        if (idx !== this.activeDeckIdx) return;
        this._isBuffering = !el.paused;
        this.emitBufferUpdate(el);
      });
      el.addEventListener('canplay', () => {
        if (idx !== this.activeDeckIdx) return;
        this._isBuffering = false;
        this.applyPendingRestoreSeek(el, true);
        this.emitBufferUpdate(el);
      });
      el.addEventListener('playing', () => {
        if (idx !== this.activeDeckIdx) return;
        this._isBuffering = false;
        this.emitBufferUpdate(el);
      });
      el.addEventListener('seeked', () => {
        if (idx !== this.activeDeckIdx) return;
        this.cb.onTimeUpdate?.(el.currentTime, el.duration);
        this.emitBufferUpdate(el);
        this.updatePositionState(el, true);
      });
      el.addEventListener('play', () => {
        if (idx !== this.activeDeckIdx) return;
        this.applyPendingRestoreSeek(el, true);
        this.setMediaPlaybackState('playing');
        this.updatePositionState(el, true);
        this.cb.onStateChange?.(true);
      });
      el.addEventListener('pause', () => {
        if (idx !== this.activeDeckIdx) return;
        this._isBuffering = false;
        this.emitBufferUpdate(el);
        this.setMediaPlaybackState('paused');
        this.updatePositionState(el, true);
        this.cb.onStateChange?.(false);
      });
      el.addEventListener('ended', () => {
        if (idx !== this.activeDeckIdx) return;
        this._isBuffering = false;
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
          this.cb.onError?.('LX 源接口返回的音频流无法播放（链接已失效、受平台/VIP 限制或源站不可用），请尝试其他平台结果或切换 LX 源');
        } else {
          this.cb.onError?.('音频加载失败，请检查文件或 WebDAV 连通性');
        }
      });
    });

    this.bindMediaSession();
    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', () => {
        if (document.hidden) return;
        if (this.audioCtx && this.audioCtx.state === 'suspended' && this.audio && !this.audio.paused) {
          this.audioCtx.resume().catch(() => {});
        }
        if (this.currentTrack()) {
          this.setMediaPlaybackState(this.audio.paused ? 'paused' : 'playing');
          this.updatePositionState(this.audio, true);
        }
      });
    }
  }

  detectMobileBrowser() {
    if (typeof navigator === 'undefined') return false;
    const ua = navigator.userAgent || '';
    if (/Android|iPhone|iPad|iPod|Mobile|HarmonyOS/i.test(ua)) return true;
    return Boolean(navigator.maxTouchPoints > 1 && /Macintosh/i.test(ua));
  }

  createSecondaryAudio() {
    const el = document.createElement('audio');
    el.preload = 'auto';
    el.playsInline = true;
    el.setAttribute('playsinline', '');
    el.setAttribute('webkit-playsinline', '');
    el.setAttribute('x-webkit-airplay', 'allow');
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

  ensureAudioGraph(track = null) {
    // Never bind Web Audio MediaElementSource on mobile browsers: iOS/Android suspend
    // AudioContext in background/lock-screen, which silently kills audio playback.
    if (this.isMobile || this.audioCtx || typeof AudioContext === 'undefined') return;
    if (this.replayGainMode === 'off') return;
    if (!track || track.sourceType === 'lx') return;
    const hasRg = Number(track.replayGainTrack || 0) !== 0 || Number(track.replayGainAlbum || 0) !== 0;
    if (!hasRg) return;
    try {
      this.audioCtx = new AudioContext();
      this.decks.forEach((el, idx) => {
        el.crossOrigin = 'anonymous';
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

  getBufferedRatio(el = this.audio) {
    if (!el || !Number.isFinite(el.duration) || el.duration <= 0) return 0;
    try {
      const b = el.buffered;
      if (!b || b.length === 0) return 0;
      const cur = Number.isFinite(el.currentTime) ? el.currentTime : 0;
      let end = 0;
      for (let i = 0; i < b.length; i += 1) {
        const s = b.start(i);
        const e = b.end(i);
        if (cur >= s - 1 && cur <= e + 1) {
          end = Math.max(end, e);
        }
      }
      if (end <= 0) {
        end = b.end(b.length - 1);
      }
      return Math.max(0, Math.min(1, end / el.duration));
    } catch {
      return 0;
    }
  }

  emitBufferUpdate(el = this.audio) {
    this.cb.onBufferUpdate?.(this.getBufferedRatio(el), Boolean(this._isBuffering));
  }

  applyPendingRestoreSeek(el, clearAfter = false) {
    if (!el || !this._pendingRestorePos || this._pendingRestorePos <= 0) return;
    if (!Number.isFinite(el.duration) || el.duration <= 0) return;
    const target = Math.max(0, Math.min(this._pendingRestorePos, Math.max(0, el.duration - 0.5)));
    try {
      if (Math.abs((el.currentTime || 0) - target) > 0.75) {
        el.currentTime = target;
      }
    } catch {}
    if (clearAfter || Math.abs((el.currentTime || 0) - target) <= 1.5) {
      this._pendingRestorePos = 0;
    }
  }

  async restoreSession(tracks, startIndex = 0, positionSec = 0) {
    if (!tracks || !tracks.length) return;
    this.crossfading = false;
    this.preloadedTrackId = null;
    this.queue = [...tracks];
    this.currentIndex = Math.max(0, Math.min(startIndex, tracks.length - 1));
    const track = this.queue[this.currentIndex];
    this._restoringSession = true;
    const targetPos = Math.max(0, Number(positionSec) || 0);
    this._pendingRestorePos = targetPos;
    let url;
    try {
      url = await this.resolveUrl(track);
    } catch {
      this._restoringSession = false;
      this._pendingRestorePos = 0;
      this.queue = [];
      this.currentIndex = -1;
      this.cb.onRestoreError?.();
      return;
    }
    this.audio.preload = 'auto';
    this.setDeckUrl(this.activeDeckIdx, url);
    this.audio.volume = this.muted ? 0 : this.volume;
    this.applyReplayGain(this.activeDeckIdx, track);
    this.audio.load();
    if (this.audio.readyState >= 1) {
      this.applyPendingRestoreSeek(this.audio, false);
    }
    this.updateMediaSession(track);
    this.cb.onTrackChange?.(track, this.currentIndex);
    this.cb.onQueueChange?.(this.queue, this.currentIndex);
    if (targetPos > 0 && Number.isFinite(track.duration) && track.duration > 0) {
      this.cb.onTimeUpdate?.(Math.min(targetPos, track.duration), track.duration);
    }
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
    this._pendingRestorePos = 0;
    this.ensureAudioGraph(track);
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
    this.emitBufferUpdate(el);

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

    this.updatePositionState(el, false);

    // Eagerly preload next track 30s before end (or at 50% for short tracks)
    if (Number.isFinite(dur) && dur > 5 && (dur - cur <= 30 || cur >= dur * 0.5)) {
      this.preloadNext();
    }

    // Crossfade trigger when enabled (skip while tab is hidden so background timer throttling never stalls track switch)
    const isHidden = typeof document !== 'undefined' && document.hidden;
    if (!isHidden && this.crossfadeSec > 0 && !this.crossfading && Number.isFinite(dur) && dur > this.crossfadeSec + 2) {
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
    this._pendingRestorePos = 0;
    if (!Number.isFinite(this.audio.duration) || this.audio.duration <= 0) return;
    this.audio.currentTime = Math.max(0, Math.min(1, ratio)) * this.audio.duration;
  }

  seekSeconds(sec) {
    this._pendingRestorePos = 0;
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
    const safeSet = (action, handler) => {
      try { ms.setActionHandler(action, handler); } catch {}
    };
    safeSet('play', () => {
      if (this.audioCtx && this.audioCtx.state === 'suspended') {
        this.audioCtx.resume().catch(() => {});
      }
      this.audio.play().catch(() => {});
    });
    safeSet('pause', () => this.audio.pause());
    safeSet('stop', () => {
      this.audio.pause();
      this.seekSeconds(0);
      this.setMediaPlaybackState('none');
    });
    safeSet('previoustrack', () => this.prev());
    safeSet('nexttrack', () => this.next());
    safeSet('seekto', (details) => {
      if (details?.seekTime != null) {
        this.seekSeconds(details.seekTime);
        this.updatePositionState(this.audio, true);
      }
    });
    safeSet('seekbackward', (details) => {
      const offset = Number(details?.seekOffset) || 10;
      this.seekSeconds(Math.max(0, (this.audio.currentTime || 0) - offset));
      this.updatePositionState(this.audio, true);
    });
    safeSet('seekforward', (details) => {
      const offset = Number(details?.seekOffset) || 10;
      const dur = Number.isFinite(this.audio.duration) ? this.audio.duration : 0;
      this.seekSeconds(Math.min(dur || (this.audio.currentTime || 0) + offset, (this.audio.currentTime || 0) + offset));
      this.updatePositionState(this.audio, true);
    });
  }

  setMediaPlaybackState(state) {
    if (!('mediaSession' in navigator)) return;
    try { navigator.mediaSession.playbackState = state; } catch {}
  }

  updatePositionState(el, force = false) {
    if (!('mediaSession' in navigator) || typeof navigator.mediaSession.setPositionState !== 'function') return;
    if (!el || !Number.isFinite(el.duration) || el.duration <= 0) return;
    const now = Date.now();
    if (!force && now - this._lastPosSyncTs < 1000) return;
    this._lastPosSyncTs = now;
    const position = Math.max(0, Math.min(el.duration, Number.isFinite(el.currentTime) ? el.currentTime : 0));
    try {
      navigator.mediaSession.setPositionState({
        duration: el.duration,
        playbackRate: el.playbackRate || 1,
        position,
      });
    } catch {}
  }

  updateMediaSession(track) {
    if (!('mediaSession' in navigator) || !track) return;
    const rawCover = track.cover || api.coverUrl(track.id);
    let coverSrc = rawCover;
    try {
      coverSrc = new URL(rawCover, window.location.href).href;
    } catch {}
    try {
      navigator.mediaSession.metadata = new MediaMetadata({
        title: track.title || '',
        artist: track.artist || '',
        album: track.album || '',
        artwork: coverSrc ? [
          { src: coverSrc, sizes: '256x256' },
          { src: coverSrc, sizes: '512x512' },
        ] : [],
      });
    } catch {}
    this.updatePositionState(this.audio, true);
  }
}
