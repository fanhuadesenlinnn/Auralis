import 'dart:async';
import 'dart:math';

import 'package:audio_service/audio_service.dart';
import 'package:audio_session/audio_session.dart';
import 'package:flutter/foundation.dart';
import 'package:just_audio/just_audio.dart';

import '../../core/config/app_config.dart';
import '../../core/models/media_models.dart';
import '../../core/network/subsonic_client.dart';
import '../../core/storage/offline_cache_service.dart';

class OpenMusicAudioHandler extends BaseAudioHandler with QueueHandler, SeekHandler {
  final AudioPlayer _player = AudioPlayer();
  final AppConfig config;
  final OfflineCacheService offlineCache;
  final Random _rng = Random();

  SubsonicClient? _client;
  List<TrackModel> _tracks = [];
  int _currentIndex = -1;
  final List<int> _shuffleBag = [];
  final List<int> _shuffleHistory = [];
  LyricsData _lyrics = const LyricsData(synced: false, lines: []);
  String? _scrobbledTrackId;

  final ValueNotifier<TrackModel?> currentTrackNotifier = ValueNotifier(null);
  final ValueNotifier<bool> isPlayingNotifier = ValueNotifier(false);
  final ValueNotifier<Duration> positionNotifier = ValueNotifier(Duration.zero);
  final ValueNotifier<Duration> durationNotifier = ValueNotifier(Duration.zero);
  final ValueNotifier<LyricsData> lyricsNotifier =
      ValueNotifier(const LyricsData(synced: false, lines: []));
  final ValueNotifier<List<TrackModel>> queueNotifier = ValueNotifier(const []);
  final ValueNotifier<bool> shuffleNotifier = ValueNotifier(false);
  // 'off' | 'all' | 'one'
  final ValueNotifier<String> repeatModeNotifier = ValueNotifier('off');
  final ValueNotifier<String?> sleepTimerLabelNotifier = ValueNotifier(null);

  Timer? _sleepTimer;
  Timer? _sleepTicker;
  DateTime? _sleepEndsAt;
  bool _sleepAfterCurrentTrack = false;

  OpenMusicAudioHandler({
    required this.config,
    required this.offlineCache,
  }) {
    _initSession();
    _bindPlayerStreams();
  }

  void attachClient(SubsonicClient client) {
    _client = client;
  }

  List<TrackModel> get tracks => List.unmodifiable(_tracks);
  int get currentIndex => _currentIndex;
  LyricsData get lyrics => _lyrics;

  void _emitQueue() {
    queueNotifier.value = List<TrackModel>.unmodifiable(_tracks);
  }

  /// Sets a sleep timer that pauses playback after [duration], or cancels if null.
  void setSleepTimer(Duration? duration) {
    cancelSleepTimer();
    if (duration == null) return;
    _sleepEndsAt = DateTime.now().add(duration);
    _updateSleepLabel();
    _sleepTicker = Timer.periodic(const Duration(seconds: 15), (_) => _updateSleepLabel());
    _sleepTimer = Timer(duration, () {
      pause();
      cancelSleepTimer();
    });
  }

  /// Pauses playback right when the active track finishes.
  void setSleepAfterCurrentTrack() {
    cancelSleepTimer();
    _sleepAfterCurrentTrack = true;
    sleepTimerLabelNotifier.value = '本曲播完后停止';
  }

  void cancelSleepTimer() {
    _sleepTimer?.cancel();
    _sleepTicker?.cancel();
    _sleepTimer = null;
    _sleepTicker = null;
    _sleepEndsAt = null;
    _sleepAfterCurrentTrack = false;
    sleepTimerLabelNotifier.value = null;
  }

  void _updateSleepLabel() {
    final end = _sleepEndsAt;
    if (end == null) return;
    final rem = end.difference(DateTime.now());
    if (rem.isNegative) {
      sleepTimerLabelNotifier.value = null;
      return;
    }
    final mins = rem.inMinutes + (rem.inSeconds % 60 > 0 ? 1 : 0);
    sleepTimerLabelNotifier.value = '$mins 分钟后停止';
  }

  /// Keeps queued/current track models in sync after a star/unstar action.
  void updateStarred(String trackId, bool starred) {
    for (var i = 0; i < _tracks.length; i++) {
      if (_tracks[i].id == trackId) {
        _tracks[i] = _tracks[i].copyWith(starred: starred);
      }
    }
    _emitQueue();
    final cur = currentTrackNotifier.value;
    if (cur != null && cur.id == trackId && cur.starred != starred) {
      currentTrackNotifier.value = cur.copyWith(starred: starred);
    }
  }

  void _resetShuffleState() {
    _shuffleBag.clear();
    _shuffleHistory.clear();
  }

  void _refillShuffleBag(int excludeIndex) {
    _shuffleBag.clear();
    for (var i = 0; i < _tracks.length; i++) {
      if (i != excludeIndex) _shuffleBag.add(i);
    }
    for (var i = _shuffleBag.length - 1; i > 0; i--) {
      final j = _rng.nextInt(i + 1);
      final tmp = _shuffleBag[i];
      _shuffleBag[i] = _shuffleBag[j];
      _shuffleBag[j] = tmp;
    }
  }

  int _pickNextShuffleIndex() {
    if (_tracks.length <= 1) return _currentIndex;
    _shuffleBag.removeWhere((i) => i < 0 || i >= _tracks.length || i == _currentIndex);
    if (_shuffleBag.isEmpty) {
      _refillShuffleBag(_currentIndex);
    }
    return _shuffleBag.isNotEmpty ? _shuffleBag.removeLast() : _currentIndex;
  }

  void toggleShuffle() {
    shuffleNotifier.value = !shuffleNotifier.value;
    _resetShuffleState();
  }

  void cycleRepeat() {
    final cur = repeatModeNotifier.value;
    repeatModeNotifier.value = cur == 'off' ? 'all' : cur == 'all' ? 'one' : 'off';
  }

  /// Apple Music "Play Next": inserts track immediately after the active track.
  Future<void> playNext(TrackModel track) async {
    if (_tracks.isEmpty || _currentIndex < 0) {
      await playTracks([track], 0);
      return;
    }
    _tracks.insert(_currentIndex + 1, track);
    _resetShuffleState();
    _emitQueue();
  }

  /// Spotify "Add to Queue": appends track to the end of the queue.
  Future<void> addToQueue(TrackModel track) async {
    if (_tracks.isEmpty || _currentIndex < 0) {
      await playTracks([track], 0);
      return;
    }
    _tracks.add(track);
    _resetShuffleState();
    _emitQueue();
  }

  void removeFromQueue(int index) {
    if (index < 0 || index >= _tracks.length || index == _currentIndex) return;
    _tracks.removeAt(index);
    if (index < _currentIndex) {
      _currentIndex -= 1;
    }
    _resetShuffleState();
    _emitQueue();
  }

  /// Reorders an item within the upcoming slice (indices after [_currentIndex]).
  void reorderUpcoming(int oldOffset, int newOffset) {
    if (_currentIndex < 0) return;
    final start = _currentIndex + 1;
    final upcomingLen = _tracks.length - start;
    if (oldOffset < 0 || oldOffset >= upcomingLen) return;
    var target = newOffset;
    if (target > oldOffset) target -= 1;
    if (target < 0 || target >= upcomingLen || target == oldOffset) return;
    final item = _tracks.removeAt(start + oldOffset);
    _tracks.insert(start + target, item);
    _resetShuffleState();
    _emitQueue();
  }

  void clearUpcoming() {
    if (_currentIndex < 0 || _currentIndex >= _tracks.length - 1) return;
    _tracks = _tracks.sublist(0, _currentIndex + 1);
    _resetShuffleState();
    _emitQueue();
  }

  Future<void> jumpToQueueIndex(int index) async {
    if (index < 0 || index >= _tracks.length) return;
    _currentIndex = index;
    await _loadCurrentAndPlay();
  }

  Future<void> _initSession() async {
    final session = await AudioSession.instance;
    await session.configure(const AudioSessionConfiguration.music());
  }

  void _bindPlayerStreams() {
    _player.playbackEventStream.listen((event) {
      final playing = _player.playing;
      playbackState.add(playbackState.value.copyWith(
        controls: [
          MediaControl.skipToPrevious,
          playing ? MediaControl.pause : MediaControl.play,
          MediaControl.skipToNext,
        ],
        systemActions: const {MediaAction.seek},
        processingState: _mapProcessingState(_player.processingState),
        playing: playing,
        updatePosition: _player.position,
        bufferedPosition: _player.bufferedPosition,
        speed: _player.speed,
        queueIndex: _currentIndex >= 0 ? _currentIndex : null,
      ));
    });

    _player.playingStream.listen((playing) {
      isPlayingNotifier.value = playing;
    });

    _player.positionStream.listen((pos) {
      positionNotifier.value = pos;
      _maybeScrobble(pos);
    });

    _player.durationStream.listen((dur) {
      durationNotifier.value = dur ?? Duration.zero;
    });

    _player.processingStateStream.listen((state) {
      if (state == ProcessingState.completed) {
        if (_sleepAfterCurrentTrack) {
          cancelSleepTimer();
          pause();
          return;
        }
        if (repeatModeNotifier.value == 'one') {
          _player.seek(Duration.zero);
          _player.play();
        } else {
          skipToNext();
        }
      }
    });
  }

  AudioProcessingState _mapProcessingState(ProcessingState s) {
    switch (s) {
      case ProcessingState.idle:
        return AudioProcessingState.idle;
      case ProcessingState.loading:
        return AudioProcessingState.loading;
      case ProcessingState.buffering:
        return AudioProcessingState.buffering;
      case ProcessingState.ready:
        return AudioProcessingState.ready;
      case ProcessingState.completed:
        return AudioProcessingState.completed;
    }
  }

  Future<void> playTracks(List<TrackModel> list, int startIndex) async {
    if (list.isEmpty || _client == null) return;
    _tracks = List.of(list);
    _currentIndex = startIndex.clamp(0, _tracks.length - 1);
    _resetShuffleState();
    _emitQueue();
    await _loadCurrentAndPlay();
  }

  Future<void> _loadCurrentAndPlay() async {
    if (_client == null || _currentIndex < 0 || _currentIndex >= _tracks.length) return;
    final track = _tracks[_currentIndex];
    _scrobbledTrackId = null;
    currentTrackNotifier.value = track;
    _emitQueue();

    mediaItem.add(MediaItem(
      id: track.id,
      title: track.title,
      artist: track.artist,
      album: track.album,
      duration: Duration(seconds: track.durationSec),
      artUri: Uri.tryParse(_client!.coverArtUrl(track.coverArtId)),
    ));

    final localPath = offlineCache.localPathFor(track.id);
    if (localPath != null && offlineCache.willUseCache(track.id, config.streamQuality)) {
      await _player.setFilePath(localPath);
    } else {
      final url = _client!.streamUrl(track.id, quality: config.streamQuality);
      try {
        await _player.setUrl(url);
      } catch (_) {
        if (localPath != null) {
          await _player.setFilePath(localPath);
        } else {
          rethrow;
        }
      }
    }
    unawaited(_loadLyrics(track.id));
    await _player.play();
  }

  /// Hot-reloads the currently playing track at the updated stream quality while preserving position.
  Future<void> reloadCurrentQuality() async {
    if (_client == null || _currentIndex < 0 || _currentIndex >= _tracks.length) return;
    final track = _tracks[_currentIndex];
    final resumePos = _player.position;
    final wasPlaying = _player.playing;
    final localPath = offlineCache.localPathFor(track.id);
    if (localPath != null && offlineCache.willUseCache(track.id, config.streamQuality)) {
      await _player.setFilePath(localPath, initialPosition: resumePos);
    } else {
      final url = _client!.streamUrl(track.id, quality: config.streamQuality);
      try {
        await _player.setUrl(url, initialPosition: resumePos);
      } catch (_) {
        if (localPath != null) {
          await _player.setFilePath(localPath, initialPosition: resumePos);
        } else {
          rethrow;
        }
      }
    }
    if (wasPlaying) {
      await _player.play();
    }
  }

  Future<void> _loadLyrics(String songId) async {
    if (_client == null) return;
    try {
      _lyrics = await _client!.getLyricsBySongId(songId);
    } catch (_) {
      _lyrics = const LyricsData(synced: false, lines: []);
    }
    lyricsNotifier.value = _lyrics;
  }

  void _maybeScrobble(Duration pos) {
    final track = currentTrackNotifier.value;
    if (track == null || _client == null || _scrobbledTrackId == track.id) return;
    final total = durationNotifier.value;
    if (total.inSeconds < 5) return;
    if (pos.inSeconds >= 30 || pos.inMilliseconds >= total.inMilliseconds * 0.5) {
      _scrobbledTrackId = track.id;
      unawaited(_client!.scrobble(track.id).catchError((_) {}));
    }
  }

  @override
  Future<void> play() => _player.play();

  @override
  Future<void> pause() => _player.pause();

  @override
  Future<void> seek(Duration position) => _player.seek(position);

  @override
  Future<void> skipToNext() async {
    if (_tracks.isEmpty) return;
    if (shuffleNotifier.value && _tracks.length > 1) {
      if (_currentIndex >= 0) {
        _shuffleHistory.add(_currentIndex);
        if (_shuffleHistory.length > 100) _shuffleHistory.removeAt(0);
      }
      _currentIndex = _pickNextShuffleIndex();
      await _loadCurrentAndPlay();
      return;
    }
    if (_currentIndex + 1 < _tracks.length) {
      _currentIndex += 1;
      await _loadCurrentAndPlay();
    } else if (repeatModeNotifier.value == 'all') {
      _currentIndex = 0;
      await _loadCurrentAndPlay();
    }
  }

  @override
  Future<void> skipToPrevious() async {
    if (_tracks.isEmpty) return;
    if (_player.position.inSeconds > 3) {
      await _player.seek(Duration.zero);
      return;
    }
    if (shuffleNotifier.value && _shuffleHistory.isNotEmpty) {
      final prevIdx = _shuffleHistory.removeLast();
      if (prevIdx >= 0 && prevIdx < _tracks.length) {
        _currentIndex = prevIdx;
        await _loadCurrentAndPlay();
        return;
      }
    }
    if (_currentIndex > 0) {
      _currentIndex -= 1;
      await _loadCurrentAndPlay();
    } else if (repeatModeNotifier.value == 'all') {
      _currentIndex = _tracks.length - 1;
      await _loadCurrentAndPlay();
    } else {
      await _player.seek(Duration.zero);
    }
  }

  @override
  Future<void> stop() async {
    cancelSleepTimer();
    await _player.stop();
    return super.stop();
  }
}
