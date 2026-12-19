import 'dart:async';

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

  SubsonicClient? _client;
  List<TrackModel> _tracks = [];
  int _currentIndex = -1;
  LyricsData _lyrics = const LyricsData(synced: false, lines: []);
  String? _scrobbledTrackId;

  final ValueNotifier<TrackModel?> currentTrackNotifier = ValueNotifier(null);
  final ValueNotifier<bool> isPlayingNotifier = ValueNotifier(false);
  final ValueNotifier<Duration> positionNotifier = ValueNotifier(Duration.zero);
  final ValueNotifier<Duration> durationNotifier = ValueNotifier(Duration.zero);
  final ValueNotifier<LyricsData> lyricsNotifier =
      ValueNotifier(const LyricsData(synced: false, lines: []));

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

  /// Keeps queued/current track models in sync after a star/unstar action.
  void updateStarred(String trackId, bool starred) {
    for (var i = 0; i < _tracks.length; i++) {
      if (_tracks[i].id == trackId) {
        _tracks[i] = _tracks[i].copyWith(starred: starred);
      }
    }
    final cur = currentTrackNotifier.value;
    if (cur != null && cur.id == trackId && cur.starred != starred) {
      currentTrackNotifier.value = cur.copyWith(starred: starred);
    }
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
        skipToNext();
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
    await _loadCurrentAndPlay();
  }

  Future<void> _loadCurrentAndPlay() async {
    if (_client == null || _currentIndex < 0 || _currentIndex >= _tracks.length) return;
    final track = _tracks[_currentIndex];
    _scrobbledTrackId = null;
    currentTrackNotifier.value = track;

    mediaItem.add(MediaItem(
      id: track.id,
      title: track.title,
      artist: track.artist,
      album: track.album,
      duration: Duration(seconds: track.durationSec),
      artUri: Uri.tryParse(_client!.coverArtUrl(track.coverArtId)),
    ));

    final localPath = offlineCache.localPathFor(track.id);
    if (localPath != null) {
      await _player.setFilePath(localPath);
    } else {
      final url = _client!.streamUrl(track.id, quality: config.streamQuality);
      await _player.setUrl(url);
    }
    unawaited(_loadLyrics(track.id));
    await _player.play();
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
    if (_currentIndex + 1 < _tracks.length) {
      _currentIndex += 1;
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
    if (_currentIndex > 0) {
      _currentIndex -= 1;
      await _loadCurrentAndPlay();
    }
  }

  @override
  Future<void> stop() async {
    await _player.stop();
    return super.stop();
  }
}
