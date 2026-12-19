import 'package:flutter/material.dart';

import '../../core/models/media_models.dart';
import '../../core/network/subsonic_client.dart';
import '../../shared/theme/apple_music_theme.dart';
import 'audio_handler.dart';

String formatDuration(Duration d) {
  final totalSec = d.inSeconds < 0 ? 0 : d.inSeconds;
  final mins = totalSec ~/ 60;
  final secs = totalSec % 60;
  return '$mins:${secs.toString().padLeft(2, '0')}';
}

class MiniPlayerBar extends StatelessWidget {
  final OpenMusicAudioHandler handler;
  final SubsonicClient client;

  const MiniPlayerBar({
    super.key,
    required this.handler,
    required this.client,
  });

  @override
  Widget build(BuildContext context) {
    return ValueListenableBuilder<TrackModel?>(
      valueListenable: handler.currentTrackNotifier,
      builder: (context, track, _) {
        if (track == null) return const SizedBox.shrink();
        final primary = Theme.of(context).colorScheme.primary;
        return Padding(
          padding: const EdgeInsets.fromLTRB(10, 0, 10, 8),
          child: Material(
            color: Theme.of(context).cardColor,
            elevation: 8,
            borderRadius: BorderRadius.circular(14),
            clipBehavior: Clip.antiAlias,
            child: InkWell(
              onTap: () {
                showModalBottomSheet(
                  context: context,
                  isScrollControlled: true,
                  useSafeArea: true,
                  builder: (_) => FullScreenPlayerSheet(handler: handler, client: client),
                );
              },
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  ValueListenableBuilder<Duration>(
                    valueListenable: handler.positionNotifier,
                    builder: (_, pos, __) => ValueListenableBuilder<Duration>(
                      valueListenable: handler.durationNotifier,
                      builder: (_, dur, ___) {
                        final ratio = dur.inMilliseconds > 0
                            ? (pos.inMilliseconds / dur.inMilliseconds).clamp(0.0, 1.0)
                            : 0.0;
                        return LinearProgressIndicator(
                          value: ratio,
                          minHeight: 2.5,
                          color: primary,
                          backgroundColor: primary.withValues(alpha: 0.15),
                        );
                      },
                    ),
                  ),
                  Padding(
                    padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
                    child: Row(
                      children: [
                        ClipRRect(
                          borderRadius: BorderRadius.circular(8),
                          child: Image.network(
                            client.coverArtUrl(track.coverArtId, size: 120),
                            width: 44,
                            height: 44,
                            fit: BoxFit.cover,
                            errorBuilder: (_, __, ___) => const Icon(Icons.music_note, size: 36),
                          ),
                        ),
                        const SizedBox(width: 12),
                        Expanded(
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              Text(
                                track.title,
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                                style: const TextStyle(fontWeight: FontWeight.w700),
                              ),
                              Text(
                                track.artist,
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                                style: Theme.of(context).textTheme.bodySmall,
                              ),
                            ],
                          ),
                        ),
                        ValueListenableBuilder<bool>(
                          valueListenable: handler.isPlayingNotifier,
                          builder: (_, playing, __) => IconButton(
                            icon: Icon(playing ? Icons.pause_rounded : Icons.play_arrow_rounded),
                            onPressed: () => playing ? handler.pause() : handler.play(),
                          ),
                        ),
                        IconButton(
                          icon: const Icon(Icons.skip_next_rounded),
                          onPressed: handler.skipToNext,
                        ),
                      ],
                    ),
                  ),
                ],
              ),
            ),
          ),
        );
      },
    );
  }
}

class FullScreenPlayerSheet extends StatefulWidget {
  final OpenMusicAudioHandler handler;
  final SubsonicClient client;

  const FullScreenPlayerSheet({
    super.key,
    required this.handler,
    required this.client,
  });

  @override
  State<FullScreenPlayerSheet> createState() => _FullScreenPlayerSheetState();
}

class _FullScreenPlayerSheetState extends State<FullScreenPlayerSheet> {
  bool _showLyrics = false;
  final Map<String, bool> _starOverrides = {};

  int _findActiveLine(List<LyricLine> lines, int posMs) {
    var active = -1;
    for (var i = 0; i < lines.length; i++) {
      if (lines[i].timeMs <= posMs) {
        active = i;
      } else {
        break;
      }
    }
    return active;
  }

  Future<void> _toggleStar(TrackModel track, bool currentlyStarred) async {
    final next = !currentlyStarred;
    setState(() => _starOverrides[track.id] = next);
    try {
      if (next) {
        await widget.client.star(track.id);
      } else {
        await widget.client.unstar(track.id);
      }
      widget.handler.updateStarred(track.id, next);
    } catch (_) {
      if (mounted) {
        setState(() => _starOverrides[track.id] = currentlyStarred);
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    return ValueListenableBuilder<TrackModel?>(
      valueListenable: widget.handler.currentTrackNotifier,
      builder: (context, track, _) {
        if (track == null) return const SizedBox.shrink();
        final primary = Theme.of(context).colorScheme.primary;
        final starred = _starOverrides[track.id] ?? track.starred;
        return Scaffold(
          appBar: AppBar(
            leading: IconButton(
              icon: const Icon(Icons.keyboard_arrow_down_rounded),
              onPressed: () => Navigator.of(context).pop(),
            ),
            title: Text(track.album, style: const TextStyle(fontSize: 15)),
            actions: [
              IconButton(
                icon: Icon(_showLyrics ? Icons.album_rounded : Icons.lyrics_rounded),
                tooltip: _showLyrics ? '显示封面' : '显示同步歌词',
                onPressed: () => setState(() => _showLyrics = !_showLyrics),
              ),
            ],
          ),
          body: Container(
            decoration: BoxDecoration(
              gradient: AppleMusicTheme.ambientHeaderGradient(context),
            ),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 24, vertical: 12),
              child: Column(
                children: [
                  Expanded(
                    child: _showLyrics ? _buildLyricsView() : _buildCoverView(track),
                  ),
                  const SizedBox(height: 16),
                  Row(
                    children: [
                      Expanded(
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Text(
                              track.title,
                              style: Theme.of(context)
                                  .textTheme
                                  .titleLarge
                                  ?.copyWith(fontWeight: FontWeight.w800),
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                            ),
                            Text(
                              '${track.artist} · ${track.album}',
                              style: Theme.of(context).textTheme.bodyMedium?.copyWith(
                                    color: Theme.of(context)
                                        .colorScheme
                                        .onSurface
                                        .withValues(alpha: 0.7),
                                  ),
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                            ),
                          ],
                        ),
                      ),
                      IconButton(
                        icon: Icon(
                          starred ? Icons.favorite_rounded : Icons.favorite_border_rounded,
                          color: starred ? primary : null,
                        ),
                        onPressed: () => _toggleStar(track, starred),
                      ),
                    ],
                  ),
                  const SizedBox(height: 12),
                  ValueListenableBuilder<Duration>(
                    valueListenable: widget.handler.positionNotifier,
                    builder: (_, pos, __) {
                      return ValueListenableBuilder<Duration>(
                        valueListenable: widget.handler.durationNotifier,
                        builder: (_, dur, ___) {
                          final maxMs =
                              dur.inMilliseconds > 0 ? dur.inMilliseconds.toDouble() : 1.0;
                          final curMs = pos.inMilliseconds.clamp(0, maxMs.toInt()).toDouble();
                          return Column(
                            children: [
                              Slider(
                                value: curMs,
                                max: maxMs,
                                onChanged: (v) =>
                                    widget.handler.seek(Duration(milliseconds: v.toInt())),
                              ),
                              Row(
                                mainAxisAlignment: MainAxisAlignment.spaceBetween,
                                children: [
                                  Text(formatDuration(pos),
                                      style: Theme.of(context).textTheme.bodySmall),
                                  Text(formatDuration(dur),
                                      style: Theme.of(context).textTheme.bodySmall),
                                ],
                              ),
                            ],
                          );
                        },
                      );
                    },
                  ),
                  const SizedBox(height: 8),
                  Row(
                    mainAxisAlignment: MainAxisAlignment.spaceEvenly,
                    children: [
                      IconButton(
                        iconSize: 36,
                        icon: const Icon(Icons.skip_previous_rounded),
                        onPressed: widget.handler.skipToPrevious,
                      ),
                      ValueListenableBuilder<bool>(
                        valueListenable: widget.handler.isPlayingNotifier,
                        builder: (_, playing, __) => FilledButton(
                          style: FilledButton.styleFrom(
                            shape: const CircleBorder(),
                            padding: const EdgeInsets.all(16),
                          ),
                          onPressed: () =>
                              playing ? widget.handler.pause() : widget.handler.play(),
                          child: Icon(
                            playing ? Icons.pause_rounded : Icons.play_arrow_rounded,
                            size: 36,
                          ),
                        ),
                      ),
                      IconButton(
                        iconSize: 36,
                        icon: const Icon(Icons.skip_next_rounded),
                        onPressed: widget.handler.skipToNext,
                      ),
                    ],
                  ),
                  const SizedBox(height: 16),
                ],
              ),
            ),
          ),
        );
      },
    );
  }

  Widget _buildCoverView(TrackModel track) {
    return Center(
      child: AspectRatio(
        aspectRatio: 1,
        child: ClipRRect(
          borderRadius: BorderRadius.circular(20),
          child: Image.network(
            widget.client.coverArtUrl(track.coverArtId, size: 600),
            fit: BoxFit.cover,
            errorBuilder: (_, __, ___) => Container(
              color: Theme.of(context).cardColor,
              child: const Icon(Icons.music_note_rounded, size: 96),
            ),
          ),
        ),
      ),
    );
  }

  Widget _buildLyricsView() {
    return ValueListenableBuilder<LyricsData>(
      valueListenable: widget.handler.lyricsNotifier,
      builder: (_, data, __) {
        if (data.lines.isEmpty && data.raw.isEmpty) {
          return const Center(child: Text('暂无歌词'));
        }
        if (!data.synced) {
          return SingleChildScrollView(
            child: Text(data.raw, style: const TextStyle(height: 1.8, fontSize: 16)),
          );
        }
        return ValueListenableBuilder<Duration>(
          valueListenable: widget.handler.positionNotifier,
          builder: (_, pos, ___) {
            final activeIdx = _findActiveLine(data.lines, pos.inMilliseconds);
            return ListView.builder(
              itemCount: data.lines.length,
              itemBuilder: (_, idx) {
                final line = data.lines[idx];
                final isActive = idx == activeIdx;
                return InkWell(
                  onTap: () => widget.handler.seek(Duration(milliseconds: line.timeMs)),
                  child: Padding(
                    padding: const EdgeInsets.symmetric(vertical: 8),
                    child: Text(
                      line.text.isEmpty ? '♪' : line.text,
                      textAlign: TextAlign.center,
                      style: TextStyle(
                        fontSize: isActive ? 20 : 16,
                        fontWeight: isActive ? FontWeight.bold : FontWeight.normal,
                        color: isActive
                            ? Theme.of(context).colorScheme.primary
                            : Theme.of(context).colorScheme.onSurface.withValues(alpha: 0.55),
                      ),
                    ),
                  ),
                );
              },
            );
          },
        );
      },
    );
  }
}
