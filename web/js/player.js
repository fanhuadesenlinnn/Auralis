import { api } from './api.js';
import { normalizeQualityId } from './quality.js';

const LX_TICKET_MAX_AGE_MS = 20 * 60 * 1000;
const AUTO_SKIP_DELAY_MS = 1500;
const MAX_CONSECUTIVE_ERRORS = 3;
const SLEEP_FADE_MS = 10000;

const MEDIA_ERROR_TEXT = {
  1: '播放被中断',
  2: '网络读取失败',
  3: '解码失败',
  4: '浏览器不支持这种音频格式',
};

async function describeMediaError(el) {
  const code = el?.error?.code;
  const named = MEDIA_ERROR_TEXT[code] || (code ? `媒体错误 ${code}` : '播放器没有给出媒体错误码');
  const browserMsg = el?.error?.message ? `，浏览器说明：${el.error.message}` : '';
  let probe = '';
  const src = el?.currentSrc || el?.src || '';
  if (src && !src.startsWith('blob:')) {
    try {
      const res = await fetch(src, { headers: { Range: 'bytes=0-1' }, credentials: 'same-origin' });
      const ctype = res.headers.get('content-type') || '未知';
      probe = `；Range 请求 HTTP ${res.status}，Content-Type ${ctype}`;
    } catch (err) {
      probe = `；探测播放地址失败：${err.message}`;
    }
  }
  return `${named}${code ? `（MediaError ${code}）` : ''}${browserMsg}${probe}`;
}

export const EQ_BANDS = [32, 64, 125, 250, 500, 1000, 2000, 4000, 8000, 16000];
export const EQ_PRESETS = {
  off: [0, 0, 0, 0, 0, 0, 0, 0, 0, 0],
  pop: [-1.5, -1, 0, 2, 4, 4, 2, 0, -1, -1.5],
  rock: [4.5, 3.5, 2.5, 1, -0.5, -1, 0.5, 2.5, 3.5, 4.5],
  vocal: [-2, -2.5, -1.5, 1, 3.5, 4, 3.5, 2, 0, -1.5],
  bass: [5.5, 4.5, 3.5, 2, 0.5, 0, 0, 0, 0, 0],
  acoustic: [3.5, 3, 2.5, 1, 2, 1.5, 2.5, 3, 2.5, 2],
  classical: [3.5, 3, 2, 1.5, -1, -1, 0, 2, 3, 3.5],
  jazz: [3, 2.5, 1, 1.5, -1.5, -1.5, 0, 1.5, 2.5, 3],
  electronic: [4.5, 4, 1.5, 0, -2, 1.5, 1, 1.5, 4, 4.5],
  lateNight: [2.5, 2, 1.5, 1, 0.5, 0, -1, -1.5, -2.5, -3],
};

function clampEQGains(gains) {
  return EQ_BANDS.map((_, i) => {
    const v = Number(gains?.[i]);
    if (!Number.isFinite(v)) return 0;
    return Math.max(-12, Math.min(12, Math.round(v * 10) / 10));
  });
}

function detectPresetName(gains) {
  for (const [name, preset] of Object.entries(EQ_PRESETS)) {
    if (preset.every((v, i) => Math.abs((gains[i] || 0) - v) < 0.05)) {
      return name;
    }
  }
  return 'custom';
}

function extractUrl(resolved) {
  if (typeof resolved === 'string') return resolved;
  if (resolved && typeof resolved === 'object' && typeof resolved.url === 'string') {
    return resolved.url;
  }
  return '';
}

/**
 * Audio playback controller with:
 * - Dual <audio> preloading for Gapless playback & optional Crossfade (0-8s, desktop)
 * - ReplayGain loudness normalization + 10-band WebAudio EQ with True Original-Sound Bypass (desktop-only)
 * - LX stream auto-refresh, dead-track auto-skip with circuit breaker, unified quality switching
 * - Accurate elapsed-time scrobbling, sleep timer fade-out, playback rate, queue undo, auto-continue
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

    // Separate playback speed memory: music (default 1.0x) vs podcasts (default 1.25x)
    const parseSavedRate = (raw, fallback) => {
      const n = Number(raw);
      return Number.isFinite(n) && n >= 0.75 && n <= 2.5
        ? Math.round(n * 100) / 100
        : fallback;
    };
    const rawMusicRate = localStorage.getItem('openmusic_speed') ?? localStorage.getItem('openmusic_playback_rate');
    this.musicPlaybackRate = parseSavedRate(rawMusicRate, 1.0);
    this.podcastPlaybackRate = parseSavedRate(localStorage.getItem('openmusic_podcast_speed'), 1.25);
    this.playbackRate = this.musicPlaybackRate;
    this.voiceBoost = false;
    try { localStorage.removeItem('openmusic_voice_boost'); } catch {}
    this._loadSeq = 0;

    // Auto-continue / Radio when queue ends
    this.autoContinue = localStorage.getItem('openmusic_auto_continue') !== 'false';
    this._fetchingAutoContinue = false;

    // 1-step queue undo snapshot
    this._prevQueueSnapshot = null;

    // Smart shuffle bag & back-history so shuffle never repeats immediately and prev() works
    this.shuffleBag = [];
    this.shuffleHistory = [];

    // Sleep timer state
    this._sleepTimerId = null;
    this._sleepTickId = null;
    this._sleepFadeTimerId = null;
    this._sleepFading = false;
    this._sleepEndsAt = 0;
    this.sleepAfterTrack = false;

    // Playback quality & transition settings persisted in localStorage
    this.quality = normalizeQualityId(localStorage.getItem('openmusic_quality') || 'original');
    this.downloadQuality = normalizeQualityId(localStorage.getItem('openmusic_download_quality') || this.quality);
    this.gapless = localStorage.getItem('openmusic_gapless') !== 'false';
    this.crossfadeSec = Number(localStorage.getItem('openmusic_crossfade') || 0);
    this.replayGainMode = localStorage.getItem('openmusic_replaygain') || 'track'; // 'off' | 'track' | 'album'

    this.preloadedTrackId = null;
    this.crossfading = false;
    this._crossfadeTimer = null;
    this.scrobbledTrackId = null;
    this._playedSec = 0;
    this._lastPlayTickTs = 0;
    this._lastValidTime = 0;

    this.deckBlobUrls = [null, null];
    this._deckResolvedAt = [0, 0];
    this._restoringSession = false;

    // Error recovery & circuit breaker state
    this._consecutiveErrors = 0;
    this._autoSkipTimer = null;
    this._lxRefreshAttemptedFor = null;
    this._lxRefreshing = false;

    // Desktop-only Web Audio API graph: ReplayGain + 10-band EQ (with true bypass) + conditional Limiter
    this.audioCtx = null;
    this.gainNodes = [null, null];
    this.eqFilters = [];
    this.limiterNode = null;
    this._graphRouteKey = null;
    this.isMobile = this.detectMobileBrowser();
    this._loadSavedEQ();

    this._lastPosSyncTs = 0;
    this._pendingRestorePos = 0;
    this._isBuffering = false;

    this.decks.forEach((el, idx) => {
      el.volume = this.volume;
      el.muted = this.muted;
      el.playbackRate = this.playbackRate;
      el.preload = 'auto';
      el.playsInline = true;
      el.setAttribute('playsinline', '');
      el.setAttribute('webkit-playsinline', '');
      el.setAttribute('x-webkit-airplay', 'allow');

      el.addEventListener('loadstart', () => {
        if (idx !== this.activeDeckIdx) return;
        if (!this._restoringSession && !el.paused) {
          this._setBuffering(true);
        }
        this.emitBufferUpdate(el);
      });
      el.addEventListener('timeupdate', () => {
        if (idx !== this.activeDeckIdx) return;
        this.handleTimeUpdate(el);
      });
      el.addEventListener('loadedmetadata', () => {
        if (idx !== this.activeDeckIdx) return;
        this._restoringSession = false;
        if (el.paused) {
          this._setBuffering(false);
        }
        el.playbackRate = this.playbackRate;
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
        this._flushPlayedElapsed();
        this._setBuffering(true);
        this.emitBufferUpdate(el);
      });
      el.addEventListener('stalled', () => {
        if (idx !== this.activeDeckIdx) return;
        this._flushPlayedElapsed();
        if (!el.paused && el.readyState < 3) {
          this._setBuffering(true);
        }
        this.emitBufferUpdate(el);
      });
      el.addEventListener('canplay', () => {
        if (idx !== this.activeDeckIdx) return;
        this._setBuffering(false);
        this.applyPendingRestoreSeek(el, true);
        this.emitBufferUpdate(el);
      });
      el.addEventListener('canplaythrough', () => {
        if (idx !== this.activeDeckIdx) return;
        this._setBuffering(false);
        this.emitBufferUpdate(el);
      });
      el.addEventListener('playing', () => {
        if (idx !== this.activeDeckIdx) return;
        this._consecutiveErrors = 0;
        this._clearAutoSkipTimer();
        this._lastPlayTickTs = Date.now();
        this._setBuffering(false);
        this.emitBufferUpdate(el);
      });
      el.addEventListener('seeking', () => {
        if (idx !== this.activeDeckIdx) return;
        this._flushPlayedElapsed();
      });
      el.addEventListener('seeked', () => {
        if (idx !== this.activeDeckIdx) return;
        if (!el.paused) this._lastPlayTickTs = Date.now();
        if (el.readyState >= 3) {
          this._setBuffering(false);
        }
        this.cb.onTimeUpdate?.(el.currentTime, el.duration);
        this.emitBufferUpdate(el);
        this.updatePositionState(el, true);
      });
      el.addEventListener('play', () => {
        if (idx !== this.activeDeckIdx) return;
        this._restoringSession = false;
        el.playbackRate = this.playbackRate;
        this.applyPendingRestoreSeek(el, true);
        this.setMediaPlaybackState('playing');
        this.updatePositionState(el, true);
        this.cb.onStateChange?.(true);
      });
      el.addEventListener('pause', () => {
        if (idx !== this.activeDeckIdx) return;
        this._flushPlayedElapsed();
        this._setBuffering(false);
        this.emitBufferUpdate(el);
        this.setMediaPlaybackState('paused');
        this.updatePositionState(el, true);
        this.cb.onStateChange?.(false);
      });
      el.addEventListener('ended', () => {
        if (idx !== this.activeDeckIdx) return;
        this._flushPlayedElapsed();
        this._setBuffering(false);
        this.handleEnded();
      });
      el.addEventListener('error', () => {
        if (idx !== this.activeDeckIdx) return;
        this._flushPlayedElapsed();
        this._setBuffering(false);
        this.emitBufferUpdate(el);
        this._handleAudioError(el);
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

  get sleepEndsAt() {
    return this._sleepEndsAt;
  }

  set sleepEndsAt(val) {
    this._sleepEndsAt = Number(val) || 0;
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

  _setBuffering(flag) {
    const next = Boolean(flag);
    if (this._isBuffering === next) return;
    this._isBuffering = next;
    this.cb.onBufferingChange?.(next);
  }

  _flushPlayedElapsed() {
    if (this._lastPlayTickTs > 0) {
      const delta = (Date.now() - this._lastPlayTickTs) / 1000;
      if (delta > 0 && delta < 5) {
        this._playedSec += delta;
      }
      this._lastPlayTickTs = 0;
    }
  }

  _resetTrackPlayCounters() {
    this.scrobbledTrackId = null;
    this._playedSec = 0;
    this._lastPlayTickTs = 0;
    this._lastValidTime = 0;
    this._lxRefreshAttemptedFor = null;
  }

  _clearAutoSkipTimer() {
    if (this._autoSkipTimer) {
      clearTimeout(this._autoSkipTimer);
      this._autoSkipTimer = null;
    }
  }

  cancelCrossfade() {
    if (this._crossfadeTimer) {
      clearInterval(this._crossfadeTimer);
      this._crossfadeTimer = null;
    }
    if (this.crossfading) {
      this.crossfading = false;
      const standbyIdx = 1 - this.activeDeckIdx;
      const standby = this.decks[standbyIdx];
      if (standby) {
        standby.pause();
        standby.currentTime = 0;
      }
      const targetVol = this.muted ? 0 : this.volume;
      this.decks.forEach((el) => {
        el.volume = targetVol;
      });
    }
  }

  _isIgnorablePlayError(err, seq) {
    if (seq !== undefined && seq !== this._loadSeq) return true;
    if (!err) return true;
    if (err.name === 'AbortError') return true;
    if (String(err.message || '').includes('interrupted by a new load request')) return true;
    return false;
  }

  _handlePlayRejection(err, seq, prefix = '播放受阻') {
    if (this._isIgnorablePlayError(err, seq)) return;
    if (err?.name === 'NotAllowedError') {
      this.cb.onError?.('浏览器阻止了自动播放，请点击播放按钮继续');
      return;
    }
    this.cb.onError?.(`${prefix}: ${err?.message || '请点击播放按钮'}`);
  }

  _isSameOriginApiUrl(url) {
    if (!url || typeof url !== 'string') return false;
    if (url.startsWith('/api/')) return true;
    try {
      const u = new URL(url, window.location.href);
      return u.origin === window.location.origin && u.pathname.startsWith('/api/');
    } catch {
      return false;
    }
  }

  async _tryRefreshLxTrack(track, resumePos = 0, shouldPlay = true) {
    if (!track || track.sourceType !== 'lx' || typeof this.cb.refreshTrackUrl !== 'function') {
      return false;
    }
    if (this._lxRefreshing) return false;
    const seq = ++this._loadSeq;
    this._lxRefreshing = true;
    try {
      const resolved = await this.cb.refreshTrackUrl(track, this.quality);
      if (seq !== this._loadSeq) return false;
      const url = extractUrl(resolved);
      if (!url) return false;
      if (this.currentTrack()?.id !== track.id) return false;
      this.setDeckUrl(this.activeDeckIdx, url);
      this.audio.volume = this.muted ? 0 : this.volume;
      this.audio.playbackRate = this.playbackRate;
      this.applyReplayGain(this.activeDeckIdx, track);
      if (resumePos > 0.5) {
        this._pendingRestorePos = resumePos;
      }
      this.audio.load();
      if (shouldPlay) {
        try {
          await this.audio.play();
        } catch (err) {
          if (this._isIgnorablePlayError(err, seq)) return false;
          throw err;
        }
      }
      return true;
    } catch {
      return false;
    } finally {
      this._lxRefreshing = false;
    }
  }

  async _handleAudioError(el) {
    if (this._restoringSession) {
      this._restoringSession = false;
      this.queue = [];
      this.currentIndex = -1;
      this.cb.onRestoreError?.();
      return;
    }
    const cur = this.currentTrack();
    const resumePos = Math.max(
      Number.isFinite(el?.currentTime) ? el.currentTime : 0,
      this._lastValidTime || 0
    );

    // Attempt a single auto-refresh for expired/broken LX stream URLs.
    if (
      cur &&
      cur.sourceType === 'lx' &&
      typeof this.cb.refreshTrackUrl === 'function' &&
      this._lxRefreshAttemptedFor !== cur.id
    ) {
      this._lxRefreshAttemptedFor = cur.id;
      const recovered = await this._tryRefreshLxTrack(cur, resumePos, true);
      if (recovered) {
        return;
      }
    }

    // Unrecoverable playback error: emit toast + auto-skip with 3-strike circuit breaker.
    this._consecutiveErrors += 1;
    const mediaDetail = await describeMediaError(el);
    const baseMsg = cur && cur.sourceType === 'lx'
      ? `LX 音频流无法播放。${mediaDetail}`
      : `音频加载失败。${mediaDetail}`;

    const nextIdx = this.peekNextIndex();
    const canSkip = nextIdx >= 0 && nextIdx !== this.currentIndex;

    if (this._consecutiveErrors >= MAX_CONSECUTIVE_ERRORS) {
      this._clearAutoSkipTimer();
      this.cb.onError?.(`${baseMsg}（连续 ${MAX_CONSECUTIVE_ERRORS} 首播放失败，已暂停自动跳过）`);
      return;
    }

    if (canSkip) {
      this.cb.onError?.(`${baseMsg}，1.5 秒后自动跳过`);
      this._clearAutoSkipTimer();
      this._autoSkipTimer = setTimeout(() => {
        this._autoSkipTimer = null;
        this.next(false);
      }, AUTO_SKIP_DELAY_MS);
    } else {
      this.cb.onError?.(baseMsg);
    }
  }

  // ── Quality & Playback Settings ────────────────────────────────────────────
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
    const seq = ++this._loadSeq;
    this.cancelCrossfade();
    const track = this.currentTrack();
    if (!track) {
      this.cb.onQualityChange?.(this.quality, track);
      return false;
    }
    const pos = Math.max(
      Number.isFinite(this.audio.currentTime) ? this.audio.currentTime : 0,
      this._lastValidTime || 0
    );
    const wasPlaying = !this.audio.paused;

    if (track.sourceType === 'lx') {
      if (typeof this.cb.refreshTrackUrl !== 'function') {
        this.cb.onQualityChange?.(this.quality, track);
        return false;
      }
      const ok = await this._tryRefreshLxTrack(track, pos, wasPlaying);
      if (this.currentTrack()?.id !== track.id) return false;
      this.cb.onQualityChange?.(this.quality, track);
      return ok;
    }

    const url = await this.resolveUrl(track);
    if (seq !== this._loadSeq) return false;
    this.setDeckUrl(this.activeDeckIdx, url);
    this.audio.volume = this.muted ? 0 : this.volume;
    this.audio.playbackRate = this.playbackRate;
    this.applyReplayGain(this.activeDeckIdx, track);
    if (pos > 0.5) {
      this._pendingRestorePos = pos;
    }
    this.audio.load();
    if (wasPlaying) {
      this.audio.play().catch((err) => {
        this._handlePlayRejection(err, seq, '音质切换后播放受阻');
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

  setAutoContinue(enabled) {
    this.autoContinue = Boolean(enabled);
    localStorage.setItem('openmusic_auto_continue', String(this.autoContinue));
  }

  getPlaybackRate() {
    return this.playbackRate;
  }

  _applyTrackPlaybackRate(track) {
    const nextRate = track?.isPodcast ? this.podcastPlaybackRate : this.musicPlaybackRate;
    const changed = Math.abs(this.playbackRate - nextRate) >= 0.005;
    this.playbackRate = nextRate;
    this.decks.forEach((el) => {
      el.playbackRate = nextRate;
    });
    if (changed) {
      this.cb.onPlaybackRateChange?.(nextRate);
    }
    return nextRate;
  }

  setPlaybackRate(rate) {
    const parsed = Number(rate);
    const clamped = Number.isFinite(parsed)
      ? Math.max(0.75, Math.min(2.5, Math.round(parsed * 100) / 100))
      : 1;
    this.playbackRate = clamped;
    if (this.currentTrack()?.isPodcast) {
      this.podcastPlaybackRate = clamped;
      localStorage.setItem('openmusic_podcast_speed', String(clamped));
    } else {
      this.musicPlaybackRate = clamped;
      localStorage.setItem('openmusic_speed', String(clamped));
      localStorage.setItem('openmusic_playback_rate', String(clamped));
    }
    this.decks.forEach((el) => {
      el.playbackRate = clamped;
    });
    this.updatePositionState(this.audio, true);
    this.cb.onPlaybackRateChange?.(clamped);
    return clamped;
  }

  setReplayGainMode(mode) {
    this.replayGainMode = mode || 'off';
    localStorage.setItem('openmusic_replaygain', this.replayGainMode);
    this.ensureAudioGraph(this.currentTrack());
    this.applyReplayGain(this.activeDeckIdx, this.currentTrack());
    this.reconnectAudioGraph();
  }

  // ── Desktop 10-band WebAudio EQ + True Original-Sound Bypass ──────────────
  _loadSavedEQ() {
    this.eqGains = [...EQ_PRESETS.off];
    this.eqPreset = 'off';
    this.eqEnabled = false;
    try {
      this.eqEnabled = localStorage.getItem('openmusic_eq_enabled') === 'true';

      // Migrate or clean up any legacy 5-band openmusic_eq_gains key
      const legacyGainsRaw = localStorage.getItem('openmusic_eq_gains');
      if (legacyGainsRaw !== null) {
        try {
          const parsed = JSON.parse(legacyGainsRaw);
          if (!Array.isArray(parsed) || parsed.length !== EQ_BANDS.length) {
            localStorage.removeItem('openmusic_eq_gains');
          } else if (!localStorage.getItem('openmusic_eq')) {
            this.eqGains = clampEQGains(parsed);
            this.eqPreset = detectPresetName(this.eqGains);
          }
        } catch {
          localStorage.removeItem('openmusic_eq_gains');
        }
      }

      const raw = JSON.parse(localStorage.getItem('openmusic_eq') || 'null');
      if (raw && Array.isArray(raw.gains)) {
        if (raw.gains.length === EQ_BANDS.length) {
          this.eqGains = clampEQGains(raw.gains);
          let preset = typeof raw.preset === 'string' ? raw.preset : '';
          if (preset === 'flat' || !preset) {
            preset = detectPresetName(this.eqGains);
          } else if (preset !== 'custom' && !EQ_PRESETS[preset]) {
            preset = detectPresetName(this.eqGains);
          }
          this.eqPreset = preset;
        } else {
          // Cleanly migrate persisted 5-band EQ to 10-band off
          this.eqGains = [...EQ_PRESETS.off];
          this.eqPreset = 'off';
          this.eqEnabled = false;
          localStorage.setItem('openmusic_eq', JSON.stringify({ preset: 'off', gains: this.eqGains }));
          localStorage.setItem('openmusic_eq_enabled', 'false');
        }
      } else if (raw && raw.preset === 'flat') {
        this.eqGains = [...EQ_PRESETS.off];
        this.eqPreset = 'off';
        this.eqEnabled = false;
        localStorage.setItem('openmusic_eq', JSON.stringify({ preset: 'off', gains: this.eqGains }));
        localStorage.setItem('openmusic_eq_enabled', 'false');
      }
    } catch {
      this.eqGains = [...EQ_PRESETS.off];
      this.eqPreset = 'off';
      this.eqEnabled = false;
    }
  }

  _persistEQ() {
    try {
      localStorage.setItem('openmusic_eq', JSON.stringify({ preset: this.eqPreset, gains: this.eqGains }));
      localStorage.setItem('openmusic_eq_enabled', String(this.eqEnabled));
    } catch {}
  }

  _hasActiveEQ() {
    return this.eqGains.some((g) => Math.abs(g) >= 0.05);
  }

  isEQBypassed() {
    return !this.eqEnabled || !this._hasActiveEQ();
  }

  getEQ() {
    return {
      enabled: Boolean(this.eqEnabled),
      bypassed: this.isEQBypassed(),
      preset: this.eqPreset,
      gains: [...this.eqGains],
      bands: [...EQ_BANDS],
      presets: EQ_PRESETS,
      voiceBoost: false,
      supported: !this.isMobile,
    };
  }

  getVoiceBoost() {
    return false;
  }

  setVoiceBoost() {
    this.voiceBoost = false;
    try { localStorage.removeItem('openmusic_voice_boost'); } catch {}
    return false;
  }

  setEQEnabled(enabled) {
    this.eqEnabled = Boolean(enabled);
    this._persistEQ();
    if (!this.isMobile && !this.isEQBypassed()) {
      this.ensureAudioGraph(this.currentTrack(), true);
    }
    this.applyEQ();
    this.reconnectAudioGraph();
    const state = this.getEQ();
    this.cb.onEQChange?.(state);
    return this.eqEnabled;
  }

  setEQPreset(name) {
    const key = name === 'flat' ? 'off' : String(name || '');
    if (!EQ_PRESETS[key]) return this.getEQ();
    this.eqPreset = key;
    this.eqGains = [...EQ_PRESETS[key]];
    this.eqEnabled = key !== 'off';
    this._persistEQ();
    if (!this.isMobile && !this.isEQBypassed()) {
      this.ensureAudioGraph(this.currentTrack(), true);
    }
    this.applyEQ();
    this.reconnectAudioGraph();
    const state = this.getEQ();
    this.cb.onEQChange?.(state);
    return state;
  }

  setEQBand(idx, db) {
    const i = Number(idx);
    if (!Number.isInteger(i) || i < 0 || i >= EQ_BANDS.length) return this.getEQ();
    const v = Number(db);
    const clamped = Number.isFinite(v) ? Math.max(-12, Math.min(12, Math.round(v * 10) / 10)) : 0;
    const next = [...this.eqGains];
    next[i] = clamped;
    this.eqGains = next;
    this.eqPreset = detectPresetName(this.eqGains);
    if (this._hasActiveEQ() && !this.eqEnabled) {
      this.eqEnabled = true;
    }
    this._persistEQ();
    if (!this.isMobile && !this.isEQBypassed()) {
      this.ensureAudioGraph(this.currentTrack(), true);
    }
    this.applyEQ();
    this.reconnectAudioGraph();
    const state = this.getEQ();
    this.cb.onEQChange?.(state);
    return state;
  }

  setEQ(gainsOrPreset) {
    let nextGains;
    let nextPreset;
    if (typeof gainsOrPreset === 'string') {
      const key = gainsOrPreset === 'flat' ? 'off' : gainsOrPreset;
      if (EQ_PRESETS[key]) {
        return this.setEQPreset(key);
      }
      return this.getEQ();
    } else if (Array.isArray(gainsOrPreset)) {
      nextGains = clampEQGains(gainsOrPreset);
      nextPreset = detectPresetName(nextGains);
    } else if (gainsOrPreset && typeof gainsOrPreset === 'object') {
      const key = gainsOrPreset.preset === 'flat' ? 'off' : gainsOrPreset.preset;
      if (typeof key === 'string' && EQ_PRESETS[key] && !Array.isArray(gainsOrPreset.gains)) {
        return this.setEQPreset(key);
      }
      nextGains = clampEQGains(gainsOrPreset.gains || this.eqGains);
      nextPreset = detectPresetName(nextGains);
    } else {
      return this.getEQ();
    }

    this.eqGains = nextGains;
    this.eqPreset = nextPreset;
    if (this._hasActiveEQ() && !this.eqEnabled) {
      this.eqEnabled = true;
    }
    this._persistEQ();

    if (!this.isMobile && !this.isEQBypassed()) {
      this.ensureAudioGraph(this.currentTrack(), true);
    }
    this.applyEQ();
    this.reconnectAudioGraph();
    const state = this.getEQ();
    this.cb.onEQChange?.(state);
    return state;
  }

  applyEQ() {
    if (!this.eqFilters.length) return;
    this.eqFilters.forEach((filter, i) => {
      filter.gain.value = this.eqGains[i] || 0;
    });
  }

  _getActiveReplayGainDb(track = this.currentTrack()) {
    if (!track || this.replayGainMode === 'off') return 0;
    const db = this.replayGainMode === 'album'
      ? (track.replayGainAlbum || track.replayGainTrack || 0)
      : (track.replayGainTrack || track.replayGainAlbum || 0);
    const n = Number(db);
    if (!Number.isFinite(n)) return 0;
    return Math.max(-18, Math.min(6, n));
  }

  reconnectAudioGraph() {
    if (!this.audioCtx || !this.gainNodes.some(Boolean)) return;
    const ctx = this.audioCtx;
    const bypassed = this.isEQBypassed();
    const filters = this.eqFilters;
    const limiter = this.limiterNode;

    let routeKey = 'bypass';
    let needsLimiter = false;
    if (!bypassed && filters.length) {
      const maxEqGain = Math.max(0, ...this.eqGains);
      const activeRgDb = this._getActiveReplayGainDb(this.currentTrack());
      needsLimiter = Boolean(limiter && (maxEqGain + activeRgDb > 0.2));
      routeKey = needsLimiter ? 'eq-limiter' : 'eq-direct';
    }
    if (routeKey === this._graphRouteKey) return;

    this.gainNodes.forEach((g) => {
      if (!g) return;
      try { g.disconnect(); } catch {}
    });
    if (filters.length) {
      try { filters[filters.length - 1].disconnect(); } catch {}
    }
    if (limiter) {
      try { limiter.disconnect(); } catch {}
    }

    if (routeKey === 'bypass') {
      // True Original-Sound Bypass: gainNode -> ctx.destination (zero filters, zero compressor)
      this.gainNodes.forEach((g) => {
        if (g) g.connect(ctx.destination);
      });
    } else {
      this.gainNodes.forEach((g) => {
        if (g) g.connect(filters[0]);
      });
      const lastFilter = filters[filters.length - 1];
      if (needsLimiter) {
        lastFilter.connect(limiter);
        limiter.connect(ctx.destination);
      } else {
        lastFilter.connect(ctx.destination);
      }
    }
    this._graphRouteKey = routeKey;
  }

  ensureAudioGraph(track = null, forceForEQ = false) {
    // Never bind Web Audio MediaElementSource on mobile browsers: iOS/Android suspend
    // AudioContext in background/lock-screen, which silently kills audio playback.
    if (this.isMobile || this.audioCtx || typeof AudioContext === 'undefined') return;
    if (track && track.sourceType === 'lx') return;

    const needsEQ = forceForEQ || !this.isEQBypassed();
    const hasRg = Boolean(
      track &&
      this.replayGainMode !== 'off' &&
      (Number(track.replayGainTrack || 0) !== 0 || Number(track.replayGainAlbum || 0) !== 0)
    );
    if (!needsEQ && !hasRg) return;

    try {
      const ctx = new AudioContext();
      this.audioCtx = ctx;

      // Build shared 10-band ISO EQ chain: 32Hz (lowshelf), 64..8kHz (peaking Q=1.4), 16kHz (highshelf)
      const filters = EQ_BANDS.map((freq, i) => {
        const node = ctx.createBiquadFilter();
        if (i === 0) {
          node.type = 'lowshelf';
        } else if (i === EQ_BANDS.length - 1) {
          node.type = 'highshelf';
        } else {
          node.type = 'peaking';
          node.Q.value = 1.4;
        }
        node.frequency.value = freq;
        node.gain.value = this.eqGains[i] || 0;
        return node;
      });
      for (let i = 0; i < filters.length - 1; i += 1) {
        filters[i].connect(filters[i + 1]);
      }

      // Protective soft limiter (engaged ONLY when EQ is active and net peak boost > 0.2 dB)
      const limiter = ctx.createDynamicsCompressor();
      limiter.threshold.value = -1.0;
      limiter.knee.value = 0.0;
      limiter.ratio.value = 12.0;
      limiter.attack.value = 0.003;
      limiter.release.value = 0.15;

      this.eqFilters = filters;
      this.limiterNode = limiter;
      this._graphRouteKey = null;

      this.decks.forEach((el, idx) => {
        const curSrc = el.currentSrc || el.getAttribute('src') || '';
        if (!curSrc || this._isSameOriginApiUrl(curSrc)) {
          el.crossOrigin = 'anonymous';
        }
        const src = ctx.createMediaElementSource(el);
        const gain = ctx.createGain();
        src.connect(gain);
        this.gainNodes[idx] = gain;
      });

      this.reconnectAudioGraph();
    } catch {
      this.audioCtx = null;
      this.eqFilters = [];
      this.limiterNode = null;
      this._graphRouteKey = null;
      this.gainNodes = [null, null];
    }
  }

  applyReplayGain(deckIdx, track) {
    const gainNode = this.gainNodes[deckIdx];
    if (!gainNode) return;
    if (!track || this.replayGainMode === 'off') {
      gainNode.gain.value = 1.0;
    } else {
      const clamped = this._getActiveReplayGainDb(track);
      gainNode.gain.value = Math.pow(10, clamped / 20);
    }
    if (deckIdx === this.activeDeckIdx && this.audioCtx) {
      this.reconnectAudioGraph();
    }
  }

  // ── Queue & Shuffle Management ─────────────────────────────────────────────
  currentTrack() {
    if (this.currentIndex < 0 || this.currentIndex >= this.queue.length) return null;
    return this.queue[this.currentIndex];
  }

  peekNextIndex() {
    if (!this.queue.length) return -1;
    if (this.repeat === 'one') return this.currentIndex;
    if (this.shuffle && this.queue.length > 1) {
      this.shuffleBag = this.shuffleBag.filter((i) => i >= 0 && i < this.queue.length && i !== this.currentIndex);
      if (!this.shuffleBag.length) {
        this._refillShuffleBag(this.currentIndex);
      }
      return this.shuffleBag.length ? this.shuffleBag[this.shuffleBag.length - 1] : -1;
    }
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
    for (let i = 0; i < this.queue.length; i += 1) {
      if (i !== excludeIdx) pool.push(i);
    }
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

  _saveQueueSnapshot() {
    if (!this.queue.length) return;
    this._prevQueueSnapshot = {
      queue: [...this.queue],
      currentIndex: this.currentIndex,
    };
  }

  canUndoQueueChange() {
    return Boolean(this._prevQueueSnapshot && this._prevQueueSnapshot.queue.length > 0);
  }

  undoQueueChange() {
    if (!this.canUndoQueueChange()) return false;
    const snap = this._prevQueueSnapshot;
    this._prevQueueSnapshot = null;
    const prevTrackId = this.currentTrack()?.id;
    this.queue = [...snap.queue];
    this.currentIndex = Math.max(0, Math.min(snap.currentIndex, this.queue.length - 1));
    this.preloadedTrackId = null;
    this.shuffleBag = [];
    const nextTrack = this.currentTrack();
    if (nextTrack && nextTrack.id !== prevTrackId) {
      this.loadAndPlay(nextTrack, false);
    }
    this.cb.onQueueChange?.(this.queue, this.currentIndex);
    return true;
  }

  playQueue(tracks, startIndex = 0, opts = {}) {
    if (!tracks || !tracks.length) return;
    this._saveQueueSnapshot();
    this.cancelCrossfade();
    this._clearAutoSkipTimer();
    this.queue = [...tracks];
    this.currentIndex = Math.max(0, Math.min(startIndex, tracks.length - 1));
    this.resetShuffleState();
    this.loadAndPlay(this.queue[this.currentIndex], false, opts);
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
    this.shuffleBag = [];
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
    this.shuffleBag = [];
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
    this.shuffleBag = [];
    this.preloadedTrackId = null;
    this.cb.onQueueChange?.(this.queue, this.currentIndex);
  }

  clearUpcoming() {
    if (this.currentIndex < 0 || this.currentIndex >= this.queue.length - 1) return;
    this._saveQueueSnapshot();
    this.queue = this.queue.slice(0, this.currentIndex + 1);
    this.shuffleBag = [];
    this.preloadedTrackId = null;
    this.cb.onQueueChange?.(this.queue, this.currentIndex);
  }

  // ── Buffering & Session Restore ────────────────────────────────────────────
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
    const seq = ++this._loadSeq;
    this.cancelCrossfade();
    this._clearAutoSkipTimer();
    this.preloadedTrackId = null;
    this.queue = [...tracks];
    this.currentIndex = Math.max(0, Math.min(startIndex, tracks.length - 1));
    const track = this.queue[this.currentIndex];
    this._resetTrackPlayCounters();
    this._restoringSession = true;
    const targetPos = Math.max(0, Number(positionSec) || 0);
    this._pendingRestorePos = targetPos;
    let url;
    try {
      url = await this.resolveUrl(track);
    } catch {
      if (seq !== this._loadSeq) return;
      this._restoringSession = false;
      this._pendingRestorePos = 0;
      this.queue = [];
      this.currentIndex = -1;
      this.cb.onRestoreError?.();
      return;
    }
    if (seq !== this._loadSeq) return;
    this.audio.preload = 'auto';
    this._applyTrackPlaybackRate(track);
    this.setDeckUrl(this.activeDeckIdx, url);
    this.audio.volume = this.muted ? 0 : this.volume;
    this.audio.playbackRate = this.playbackRate;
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
    this._deckResolvedAt[deckIdx] = Date.now();
    const el = this.decks[deckIdx];
    if (this._isSameOriginApiUrl(url)) {
      if (this.audioCtx) el.crossOrigin = 'anonymous';
    } else {
      el.removeAttribute('crossorigin');
    }
    el.src = url;
  }

  clearDeckUrl(deckIdx) {
    const prev = this.deckBlobUrls[deckIdx];
    if (prev && prev.startsWith('blob:')) {
      URL.revokeObjectURL(prev);
    }
    this.deckBlobUrls[deckIdx] = null;
    this._deckResolvedAt[deckIdx] = 0;
    this.decks[deckIdx].removeAttribute('src');
  }

  async preloadNext() {
    if (this.isMobile) return;
    if (!this.gapless && this.crossfadeSec <= 0) return;
    const nextIdx = this.peekNextIndex();
    if (nextIdx < 0 || nextIdx === this.currentIndex) return;
    const nextTrack = this.queue[nextIdx];
    if (!nextTrack || this.preloadedTrackId === nextTrack.id) return;

    const seq = this._loadSeq;
    const standbyIdx = 1 - this.activeDeckIdx;
    const standby = this.decks[standbyIdx];
    const url = await this.resolveUrl(nextTrack);
    if (seq !== this._loadSeq) return;
    this.setDeckUrl(standbyIdx, url);
    standby.playbackRate = this.playbackRate;
    standby.load();
    this.preloadedTrackId = nextTrack.id;
  }

  async loadAndPlay(track, usePreloadedStandby = false, opts = {}) {
    if (!track) return;
    const seq = ++this._loadSeq;
    this.cancelCrossfade();
    this._clearAutoSkipTimer();
    this._restoringSession = false;
    const startPos = Number(opts?.startPositionSec);
    this._pendingRestorePos = Number.isFinite(startPos) && startPos > 0.5 ? startPos : 0;
    this._applyTrackPlaybackRate(track);
    this.ensureAudioGraph(track);
    if (this.audioCtx && this.audioCtx.state === 'suspended') {
      this.audioCtx.resume().catch(() => {});
    }

    this._resetTrackPlayCounters();

    const standbyIdx = 1 - this.activeDeckIdx;
    const standbyExpiredLx = track.sourceType === 'lx' &&
      this._deckResolvedAt[standbyIdx] > 0 &&
      Date.now() - this._deckResolvedAt[standbyIdx] > LX_TICKET_MAX_AGE_MS;

    // On mobile (especially iOS Safari), never switch to standby decks[1]: only decks[0]
    // is user-gesture unlocked, so playing decks[1] on auto-next triggers NotAllowedError.
    const canUseStandby =
      !this.isMobile &&
      usePreloadedStandby &&
      this.preloadedTrackId === track.id &&
      !standbyExpiredLx;

    if (canUseStandby) {
      const oldIdx = this.activeDeckIdx;
      const oldAudio = this.audio;
      this.activeDeckIdx = standbyIdx;
      this.audio = this.decks[this.activeDeckIdx];
      this.preloadedTrackId = null;

      oldAudio.pause();
      oldAudio.currentTime = 0;
      this.clearDeckUrl(oldIdx);
      this._setBuffering(this.audio.readyState < 3);
      this.audio.volume = this.muted ? 0 : this.volume;
      this.audio.playbackRate = this.playbackRate;
      this.applyReplayGain(this.activeDeckIdx, track);
      this.audio.play().catch((err) => {
        this._handlePlayRejection(err, seq);
      });
    } else {
      if (this.isMobile && this.activeDeckIdx !== 0) {
        this.audio.pause();
        this.clearDeckUrl(this.activeDeckIdx);
        this.activeDeckIdx = 0;
        this.audio = this.decks[0];
      }
      const idleIdx = 1 - this.activeDeckIdx;
      const standby = this.decks[idleIdx];
      standby.pause();
      this.clearDeckUrl(idleIdx);
      this.preloadedTrackId = null;

      const url = await this.resolveUrl(track);
      if (seq !== this._loadSeq) return;
      this.setDeckUrl(this.activeDeckIdx, url);
      this.audio.volume = this.muted ? 0 : this.volume;
      this.audio.playbackRate = this.playbackRate;
      this.applyReplayGain(this.activeDeckIdx, track);
      this.audio.play().catch((err) => {
        this._handlePlayRejection(err, seq);
      });
    }

    this.updateMediaSession(track);
    this.cb.onTrackChange?.(track, this.currentIndex);
  }

  handleTimeUpdate(el) {
    const cur = el.currentTime;
    const dur = el.duration;
    if (
      this._isBuffering &&
      !el.paused &&
      (el.readyState >= 3 || (Number.isFinite(cur) && cur > this._lastValidTime + 0.05))
    ) {
      this._setBuffering(false);
    }
    if (Number.isFinite(cur) && cur > 0) {
      this._lastValidTime = cur;
    }
    this.cb.onTimeUpdate?.(cur, dur);
    this.emitBufferUpdate(el);

    // Check sleep timer inside timeupdate to prevent mobile background timer drift
    if (this._sleepEndsAt > 0) {
      const now = Date.now();
      const remMs = this._sleepEndsAt - now;
      if (remMs <= 0) {
        this._fireSleepTimer();
        return;
      }
      if (!this.isMobile && remMs <= SLEEP_FADE_MS && !this._sleepFading) {
        this._startSleepFadeOut();
      }
    }

    const track = this.currentTrack();
    if (!track) return;

    // Accumulate real elapsed playback seconds for accurate scrobbling
    if (!el.paused && !this._isBuffering) {
      const now = Date.now();
      if (this._lastPlayTickTs > 0) {
        const delta = (now - this._lastPlayTickTs) / 1000;
        if (delta > 0 && delta < 5) {
          this._playedSec += delta;
        }
      }
      this._lastPlayTickTs = now;
    }

    // Scrobble once after 30s or 50% of REAL elapsed playback (seeking to 0:31 will not falsely scrobble)
    if (!track.isPodcast && this.scrobbledTrackId !== track.id && Number.isFinite(dur) && dur > 5) {
      if (this._playedSec >= 30 || this._playedSec >= dur * 0.5) {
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

    // Eagerly preload next track 30s before end (desktop only; mobile uses single deck)
    if (!this.isMobile && Number.isFinite(dur) && dur > 5 && (dur - cur <= 30 || cur >= dur * 0.5)) {
      this.preloadNext();
    }

    // Crossfade trigger (desktop only, visible tab only, gated on incoming.readyState >= 3)
    const isHidden = typeof document !== 'undefined' && document.hidden;
    if (!this.isMobile && !isHidden && this.crossfadeSec > 0 && !this.crossfading && Number.isFinite(dur) && dur > this.crossfadeSec + 2) {
      const remaining = dur - cur;
      const nextIdx = this.peekNextIndex();
      const standby = this.decks[1 - this.activeDeckIdx];
      if (
        remaining <= this.crossfadeSec &&
        nextIdx >= 0 &&
        nextIdx !== this.currentIndex &&
        this.preloadedTrackId === this.queue[nextIdx].id &&
        standby &&
        standby.readyState >= 3
      ) {
        this.startCrossfade(nextIdx, remaining);
      }
    }
  }

  startCrossfade(nextIdx, durationSec) {
    if (this.isMobile) return;
    this.cancelCrossfade();
    const incomingIdx = 1 - this.activeDeckIdx;
    const incoming = this.decks[incomingIdx];
    if (!incoming || incoming.readyState < 3) return;

    this.crossfading = true;
    const nextTrack = this.queue[nextIdx];
    const outgoingIdx = this.activeDeckIdx;
    const outgoing = this.audio;

    // Keep shuffle history & bag consistent when crossfading in shuffle mode
    if (this.shuffle && this.queue.length > 1) {
      if (this.currentIndex >= 0) {
        this.shuffleHistory.push(this.currentIndex);
        if (this.shuffleHistory.length > 100) this.shuffleHistory.shift();
      }
      if (this.shuffleBag.length && this.shuffleBag[this.shuffleBag.length - 1] === nextIdx) {
        this.shuffleBag.pop();
      } else {
        this.shuffleBag = this.shuffleBag.filter((i) => i !== nextIdx);
      }
    }

    this.currentIndex = nextIdx;
    this.activeDeckIdx = incomingIdx;
    this.audio = incoming;
    this.preloadedTrackId = null;
    this._resetTrackPlayCounters();
    this._applyTrackPlaybackRate(nextTrack);
    this._setBuffering(this.audio.readyState < 3);

    incoming.volume = 0;
    incoming.playbackRate = this.playbackRate;
    this.applyReplayGain(incomingIdx, nextTrack);
    const seq = this._loadSeq;
    incoming.play().catch((err) => {
      if (this._isIgnorablePlayError(err, seq)) return;
    });

    this.updateMediaSession(nextTrack);
    this.cb.onTrackChange?.(nextTrack, this.currentIndex);
    this.cb.onQueueChange?.(this.queue, this.currentIndex);

    const steps = 20;
    const stepMs = Math.max(50, (durationSec * 1000) / steps);
    let step = 0;
    this._crossfadeTimer = setInterval(() => {
      step += 1;
      const ratio = Math.min(1, step / steps);
      const targetVol = this.muted ? 0 : this.volume;
      incoming.volume = targetVol * ratio;
      outgoing.volume = targetVol * (1 - ratio);
      if (step >= steps) {
        clearInterval(this._crossfadeTimer);
        this._crossfadeTimer = null;
        outgoing.pause();
        outgoing.currentTime = 0;
        outgoing.volume = targetVol;
        this.clearDeckUrl(outgoingIdx);
        this.crossfading = false;
      }
    }, stepMs);
  }

  togglePlay() {
    const cur = this.currentTrack();
    if (!cur) return;
    if (this.audio.paused) {
      // Auto-refresh expired LX stream ticket (> 20 min) before resuming
      const resolvedAt = this._deckResolvedAt[this.activeDeckIdx] || 0;
      if (
        cur.sourceType === 'lx' &&
        resolvedAt > 0 &&
        Date.now() - resolvedAt > LX_TICKET_MAX_AGE_MS &&
        typeof this.cb.refreshTrackUrl === 'function'
      ) {
        const resumePos = Math.max(
          Number.isFinite(this.audio.currentTime) ? this.audio.currentTime : 0,
          this._lastValidTime || 0
        );
        this._tryRefreshLxTrack(cur, resumePos, true).then((ok) => {
          if (!ok) {
            const seq = this._loadSeq;
            this.audio.play().catch((err) => this._handlePlayRejection(err, seq));
          }
        });
        return;
      }
      if (this.audioCtx && this.audioCtx.state === 'suspended') {
        this.audioCtx.resume().catch(() => {});
      }
      const seq = this._loadSeq;
      this.audio.play().catch((err) => this._handlePlayRejection(err, seq));
    } else {
      this._clearAutoSkipTimer();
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

  skipBy(deltaSec) {
    const delta = Number(deltaSec) || 0;
    if (!delta) return;
    this._pendingRestorePos = 0;
    const cur = Number.isFinite(this.audio.currentTime) ? this.audio.currentTime : 0;
    const dur = Number.isFinite(this.audio.duration) && this.audio.duration > 0 ? this.audio.duration : Infinity;
    const target = Math.max(0, Math.min(dur, cur + delta));
    this.audio.currentTime = target;
    this.cb.onTimeUpdate?.(target, this.audio.duration);
    this.updatePositionState(this.audio, true);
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
    this.preloadedTrackId = null;
    return this.shuffle;
  }

  cycleRepeat() {
    this.repeat = this.repeat === 'off' ? 'all' : this.repeat === 'all' ? 'one' : 'off';
    this.preloadedTrackId = null;
    return this.repeat;
  }

  // ── Sleep Timer ────────────────────────────────────────────────────────────
  getSleepTimerState() {
    if (this.sleepAfterTrack) {
      return { active: true, mode: 'track', label: '本曲后停', remainingMin: 0 };
    }
    if (this._sleepEndsAt > Date.now()) {
      const remMs = this._sleepEndsAt - Date.now();
      const mins = Math.max(1, Math.ceil(remMs / 60000));
      return { active: true, mode: 'duration', label: `${mins}m`, remainingMin: mins };
    }
    return { active: false, mode: 'off', label: '', remainingMin: 0 };
  }

  _stopSleepFade(restoreVolume = true) {
    if (this._sleepFadeTimerId) {
      clearInterval(this._sleepFadeTimerId);
      this._sleepFadeTimerId = null;
    }
    this._sleepFading = false;
    if (restoreVolume && this.audio) {
      this.audio.volume = this.muted ? 0 : this.volume;
    }
  }

  _startSleepFadeOut() {
    if (this.isMobile || this._sleepFading) return;
    this._sleepFading = true;
    const startVol = this.muted ? 0 : this.audio.volume;
    const tick = () => {
      if (!this._sleepFading || this._sleepEndsAt <= 0) {
        this._stopSleepFade(false);
        return;
      }
      const remMs = this._sleepEndsAt - Date.now();
      if (remMs <= 0) {
        this._fireSleepTimer();
        return;
      }
      const ratio = Math.max(0, Math.min(1, remMs / SLEEP_FADE_MS));
      this.audio.volume = startVol * ratio;
    };
    tick();
    this._sleepFadeTimerId = setInterval(tick, 250);
  }

  _fireSleepTimer() {
    this.audio.pause();
    this._stopSleepFade(true);
    this.cancelSleepTimer();
    this.cb.onSleepTimerFired?.();
  }

  _armSleepTimers() {
    if (this._sleepTimerId) clearTimeout(this._sleepTimerId);
    if (this._sleepTickId) clearInterval(this._sleepTickId);
    const remMs = Math.max(0, this._sleepEndsAt - Date.now());
    this._sleepTimerId = setTimeout(() => {
      this._fireSleepTimer();
    }, remMs);
    this._sleepTickId = setInterval(() => {
      const left = this._sleepEndsAt - Date.now();
      if (left <= 0) {
        this._fireSleepTimer();
        return;
      }
      if (!this.isMobile && left <= SLEEP_FADE_MS && !this._sleepFading) {
        this._startSleepFadeOut();
      }
      this.cb.onSleepTimerChange?.(this.getSleepTimerState());
    }, 5000);
  }

  setSleepTimer(minutes) {
    this.cancelSleepTimer({ silent: true });
    const ms = Math.max(1, Number(minutes) || 0) * 60000;
    this._sleepEndsAt = Date.now() + ms;
    this._armSleepTimers();
    this.cb.onSleepTimerChange?.(this.getSleepTimerState());
  }

  extendSleepTimer(extraMin = 15) {
    const addMs = Math.max(1, Number(extraMin) || 0) * 60000;
    this.sleepAfterTrack = false;
    this._stopSleepFade(true);
    if (this._sleepEndsAt > Date.now()) {
      this._sleepEndsAt += addMs;
    } else {
      this._sleepEndsAt = Date.now() + addMs;
    }
    this._armSleepTimers();
    this.cb.onSleepTimerChange?.(this.getSleepTimerState());
    return this.getSleepTimerState();
  }

  setSleepAfterTrack() {
    this.cancelSleepTimer({ silent: true });
    this.sleepAfterTrack = true;
    this.cb.onSleepTimerChange?.(this.getSleepTimerState());
  }

  cancelSleepTimer({ silent = false } = {}) {
    if (this._sleepTimerId) clearTimeout(this._sleepTimerId);
    if (this._sleepTickId) clearInterval(this._sleepTickId);
    this._stopSleepFade(true);
    this._sleepTimerId = null;
    this._sleepTickId = null;
    this._sleepEndsAt = 0;
    this.sleepAfterTrack = false;
    if (!silent) this.cb.onSleepTimerChange?.(this.getSleepTimerState());
  }

  // ── Transport & Auto-Continue ──────────────────────────────────────────────
  _triggerQueueExhausted() {
    const cur = this.currentTrack();
    if (!this.autoContinue || !cur || typeof this.cb.onQueueExhausted !== 'function' || this._fetchingAutoContinue) {
      return;
    }
    this._fetchingAutoContinue = true;
    const prevLen = this.queue.length;
    Promise.resolve(this.cb.onQueueExhausted(cur))
      .then((added) => {
        if (Array.isArray(added) && added.length > 0 && this.queue.length === prevLen) {
          this.queue.push(...added);
          this.cb.onQueueChange?.(this.queue, this.currentIndex);
        }
        if (this.queue.length > prevLen && this.currentIndex + 1 < this.queue.length) {
          this.currentIndex += 1;
          this.loadAndPlay(this.queue[this.currentIndex], false);
          this.cb.onQueueChange?.(this.queue, this.currentIndex);
        }
      })
      .catch(() => {})
      .finally(() => {
        this._fetchingAutoContinue = false;
      });
  }

  next(preferPreloaded = false) {
    if (!this.queue.length) return;
    this.cancelCrossfade();
    this._clearAutoSkipTimer();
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
      this._triggerQueueExhausted();
      return;
    }
    this.loadAndPlay(this.queue[this.currentIndex], preferPreloaded);
    this.cb.onQueueChange?.(this.queue, this.currentIndex);
  }

  prev() {
    if (!this.queue.length) return;
    this.cancelCrossfade();
    this._clearAutoSkipTimer();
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
    this.cb.onTrackEnded?.(this.currentTrack());
    if (this.sleepAfterTrack) {
      this.cancelSleepTimer();
      this.audio.pause();
      this.cb.onSleepTimerFired?.();
      return;
    }
    if (this.repeat === 'one') {
      this._resetTrackPlayCounters();
      this.audio.currentTime = 0;
      const seq = this._loadSeq;
      this.audio.play().catch((err) => this._handlePlayRejection(err, seq));
      return;
    }
    this.next(!this.isMobile && this.gapless);
  }

  // ── OS Media Session API ───────────────────────────────────────────────────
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
      const seq = this._loadSeq;
      this.audio.play().catch((err) => this._handlePlayRejection(err, seq));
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
        playbackRate: el.playbackRate || this.playbackRate || 1,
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
