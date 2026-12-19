import 'dart:ui';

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
          child: GestureDetector(
            onHorizontalDragEnd: (details) {
              final velocity = details.primaryVelocity ?? 0;
              if (velocity < -260) {
                handler.skipToNext();
              } else if (velocity > 260) {
                handler.skipToPrevious();
              }
            },
            onVerticalDragEnd: (details) {
              final velocity = details.primaryVelocity ?? 0;
              if (velocity < -220) {
                showModalBottomSheet(
                  context: context,
                  isScrollControlled: true,
                  useSafeArea: true,
                  builder: (_) => FullScreenPlayerSheet(handler: handler, client: client),
                );
              }
            },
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
  final ScrollController _lyricsScrollCtrl = ScrollController();
  int _lastScrolledLyricIdx = -1;
  String? _lastLyricsTrackId;

  @override
  void dispose() {
    _lyricsScrollCtrl.dispose();
    super.dispose();
  }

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

  void _scrollToLyricLine(int activeIdx) {
    if (activeIdx < 0 || activeIdx == _lastScrolledLyricIdx) return;
    _lastScrolledLyricIdx = activeIdx;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted || !_lyricsScrollCtrl.hasClients) return;
      const estimatedRowHeight = 44.0;
      final viewport = _lyricsScrollCtrl.position.viewportDimension;
      final target = (activeIdx * estimatedRowHeight - viewport * 0.38)
          .clamp(0.0, _lyricsScrollCtrl.position.maxScrollExtent);
      _lyricsScrollCtrl.animateTo(
        target,
        duration: const Duration(milliseconds: 360),
        curve: Curves.easeOutCubic,
      );
    });
  }

  Future<void> _toggleStar(TrackModel track) async {
    final next = !track.starred;
    widget.handler.updateStarred(track.id, next);
    try {
      if (next) {
        await widget.client.star(track.id);
      } else {
        await widget.client.unstar(track.id);
      }
    } catch (_) {
      widget.handler.updateStarred(track.id, track.starred);
    }
  }

  void _openQueueSheet(BuildContext context) {
    showModalBottomSheet(
      context: context,
      isScrollControlled: true,
      useSafeArea: true,
      builder: (_) => _QueueBottomSheet(handler: widget.handler, client: widget.client),
    );
  }

  void _openSleepTimerSheet(BuildContext context) {
    final messenger = ScaffoldMessenger.of(context);
    showModalBottomSheet(
      context: context,
      useSafeArea: true,
      builder: (sheetCtx) => SafeArea(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            const ListTile(
              title: Text(
                '睡眠定时',
                style: TextStyle(fontSize: 17, fontWeight: FontWeight.w800),
              ),
              subtitle: Text('到时后自动暂停播放'),
            ),
            const Divider(height: 1),
            for (final mins in [15, 30, 45, 60])
              ListTile(
                leading: const Icon(Icons.timer_outlined),
                title: Text('$mins 分钟后停止'),
                onTap: () {
                  Navigator.of(sheetCtx).pop();
                  widget.handler.setSleepTimer(Duration(minutes: mins));
                  messenger.showSnackBar(SnackBar(content: Text('已设置 $mins 分钟后自动暂停')));
                },
              ),
            ListTile(
              leading: const Icon(Icons.music_off_rounded),
              title: const Text('本曲播完后停止'),
              onTap: () {
                Navigator.of(sheetCtx).pop();
                widget.handler.setSleepAfterCurrentTrack();
                messenger.showSnackBar(const SnackBar(content: Text('本曲播完后将自动暂停')));
              },
            ),
            if (widget.handler.sleepTimerLabelNotifier.value != null)
              ListTile(
                leading: const Icon(Icons.cancel_outlined),
                title: const Text('关闭睡眠定时'),
                onTap: () {
                  Navigator.of(sheetCtx).pop();
                  widget.handler.cancelSleepTimer();
                  messenger.showSnackBar(const SnackBar(content: Text('已取消睡眠定时')));
                },
              ),
            const SizedBox(height: 8),
          ],
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    return ValueListenableBuilder<TrackModel?>(
      valueListenable: widget.handler.currentTrackNotifier,
      builder: (context, track, _) {
        if (track == null) return const SizedBox.shrink();
        final primary = Theme.of(context).colorScheme.primary;
        final isDark = Theme.of(context).brightness == Brightness.dark;
        final starred = track.starred;
        return Scaffold(
          extendBodyBehindAppBar: true,
          backgroundColor: Theme.of(context).scaffoldBackgroundColor,
          appBar: AppBar(
            backgroundColor: Colors.transparent,
            elevation: 0,
            leading: IconButton(
              icon: const Icon(Icons.keyboard_arrow_down_rounded),
              onPressed: () => Navigator.of(context).pop(),
            ),
            title: ValueListenableBuilder<String?>(
              valueListenable: widget.handler.sleepTimerLabelNotifier,
              builder: (_, sleepLabel, __) => Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Text(
                    track.album,
                    style: const TextStyle(fontSize: 15),
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                  ),
                  if (sleepLabel != null)
                    Text(
                      sleepLabel,
                      style: TextStyle(fontSize: 12, color: primary, fontWeight: FontWeight.w600),
                    ),
                ],
              ),
            ),
            actions: [
              ValueListenableBuilder<String?>(
                valueListenable: widget.handler.sleepTimerLabelNotifier,
                builder: (_, sleepLabel, __) => IconButton(
                  icon: Icon(
                    Icons.bedtime_rounded,
                    color: sleepLabel != null ? primary : null,
                  ),
                  tooltip: sleepLabel ?? '睡眠定时',
                  onPressed: () => _openSleepTimerSheet(context),
                ),
              ),
              IconButton(
                icon: const Icon(Icons.queue_music_rounded),
                tooltip: '待播队列',
                onPressed: () => _openQueueSheet(context),
              ),
              IconButton(
                icon: Icon(_showLyrics ? Icons.album_rounded : Icons.lyrics_rounded),
                tooltip: _showLyrics ? '显示封面' : '显示同步歌词',
                onPressed: () {
                  _lastScrolledLyricIdx = -1;
                  setState(() => _showLyrics = !_showLyrics);
                },
              ),
            ],
          ),
          body: Stack(
            fit: StackFit.expand,
            children: [
              ImageFiltered(
                imageFilter: ImageFilter.blur(sigmaX: 52, sigmaY: 52),
                child: Image.network(
                  widget.client.coverArtUrl(track.coverArtId, size: 300),
                  fit: BoxFit.cover,
                  errorBuilder: (_, __, ___) => Container(
                    decoration: BoxDecoration(
                      gradient: AppleMusicTheme.ambientHeaderGradient(context),
                    ),
                  ),
                ),
              ),
              DecoratedBox(
                decoration: BoxDecoration(
                  gradient: LinearGradient(
                    begin: Alignment.topCenter,
                    end: Alignment.bottomCenter,
                    colors: isDark
                        ? [
                            Colors.black.withValues(alpha: 0.48),
                            Colors.black.withValues(alpha: 0.78),
                          ]
                        : [
                            Theme.of(context).scaffoldBackgroundColor.withValues(alpha: 0.72),
                            Theme.of(context).scaffoldBackgroundColor.withValues(alpha: 0.90),
                          ],
                  ),
                ),
              ),
              SafeArea(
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
                        onPressed: () => _toggleStar(track),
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
                      ValueListenableBuilder<bool>(
                        valueListenable: widget.handler.shuffleNotifier,
                        builder: (_, shuffleOn, __) => IconButton(
                          icon: Icon(
                            Icons.shuffle_rounded,
                            color: shuffleOn ? primary : null,
                          ),
                          tooltip: shuffleOn ? '关闭随机播放' : '开启随机播放',
                          onPressed: widget.handler.toggleShuffle,
                        ),
                      ),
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
                      ValueListenableBuilder<String>(
                        valueListenable: widget.handler.repeatModeNotifier,
                        builder: (_, mode, __) => IconButton(
                          icon: Icon(
                            mode == 'one' ? Icons.repeat_one_rounded : Icons.repeat_rounded,
                            color: mode != 'off' ? primary : null,
                          ),
                          tooltip: mode == 'one'
                              ? '单曲循环'
                              : mode == 'all'
                                  ? '列表循环'
                                  : '关闭循环',
                          onPressed: widget.handler.cycleRepeat,
                        ),
                      ),
                    ],
                  ),
                  const SizedBox(height: 16),
                ],
              ),
            ),
          ),
            ],
          ),
        );
      },
    );
  }

  Widget _buildCoverView(TrackModel track) {
    return GestureDetector(
      onHorizontalDragEnd: (details) {
        final velocity = details.primaryVelocity ?? 0;
        if (velocity < -260) {
          widget.handler.skipToNext();
        } else if (velocity > 260) {
          widget.handler.skipToPrevious();
        }
      },
      child: Center(
        child: AspectRatio(
          aspectRatio: 1,
          child: Container(
            decoration: BoxDecoration(
              borderRadius: BorderRadius.circular(22),
              boxShadow: [
                BoxShadow(
                  color: Colors.black.withValues(alpha: 0.35),
                  blurRadius: 28,
                  offset: const Offset(0, 14),
                ),
              ],
            ),
            child: ClipRRect(
              borderRadius: BorderRadius.circular(22),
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
            final curId = widget.handler.currentTrackNotifier.value?.id;
            if (curId != _lastLyricsTrackId) {
              _lastLyricsTrackId = curId;
              _lastScrolledLyricIdx = -1;
            }
            final activeIdx = _findActiveLine(data.lines, pos.inMilliseconds);
            _scrollToLyricLine(activeIdx);
            return ListView.builder(
              controller: _lyricsScrollCtrl,
              padding: const EdgeInsets.symmetric(vertical: 80),
              itemCount: data.lines.length,
              itemBuilder: (_, idx) {
                final line = data.lines[idx];
                final isActive = idx == activeIdx;
                return InkWell(
                  onTap: () => widget.handler.seek(Duration(milliseconds: line.timeMs)),
                  child: Padding(
                    padding: const EdgeInsets.symmetric(vertical: 10),
                    child: AnimatedDefaultTextStyle(
                      duration: const Duration(milliseconds: 220),
                      style: TextStyle(
                        fontSize: isActive ? 22 : 16,
                        fontWeight: isActive ? FontWeight.w800 : FontWeight.normal,
                        color: isActive
                            ? Theme.of(context).colorScheme.primary
                            : Theme.of(context).colorScheme.onSurface.withValues(alpha: 0.45),
                      ),
                      child: Text(
                        line.text.isEmpty ? '♪' : line.text,
                        textAlign: TextAlign.center,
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

class _QueueBottomSheet extends StatelessWidget {
  final OpenMusicAudioHandler handler;
  final SubsonicClient client;

  const _QueueBottomSheet({
    required this.handler,
    required this.client,
  });

  @override
  Widget build(BuildContext context) {
    final primary = Theme.of(context).colorScheme.primary;
    return DraggableScrollableSheet(
      expand: false,
      initialChildSize: 0.72,
      minChildSize: 0.45,
      maxChildSize: 0.92,
      builder: (context, scrollController) {
        return ValueListenableBuilder<List<TrackModel>>(
          valueListenable: handler.queueNotifier,
          builder: (context, queue, _) {
            final curIdx = handler.currentIndex;
            final hasCur = curIdx >= 0 && curIdx < queue.length;
            final curTrack = hasCur ? queue[curIdx] : null;
            final upcoming = hasCur ? queue.sublist(curIdx + 1) : const <TrackModel>[];

            return Column(
              children: [
                Padding(
                  padding: const EdgeInsets.fromLTRB(20, 14, 12, 8),
                  child: Row(
                    children: [
                      const Expanded(
                        child: Text(
                          '待播队列',
                          style: TextStyle(fontSize: 18, fontWeight: FontWeight.w800),
                        ),
                      ),
                      if (upcoming.isNotEmpty)
                        TextButton(
                          onPressed: handler.clearUpcoming,
                          child: const Text('清空待播'),
                        ),
                      IconButton(
                        icon: const Icon(Icons.close_rounded),
                        onPressed: () => Navigator.of(context).pop(),
                      ),
                    ],
                  ),
                ),
                const Divider(height: 1),
                if (curTrack != null) ...[
                  Align(
                    alignment: Alignment.centerLeft,
                    child: Padding(
                      padding: const EdgeInsets.fromLTRB(16, 10, 16, 2),
                      child: Text(
                        '正在播放',
                        style: Theme.of(context)
                            .textTheme
                            .labelMedium
                            ?.copyWith(color: primary, fontWeight: FontWeight.w700),
                      ),
                    ),
                  ),
                  ListTile(
                    dense: true,
                    leading: ClipRRect(
                      borderRadius: BorderRadius.circular(8),
                      child: Image.network(
                        client.coverArtUrl(curTrack.coverArtId, size: 100),
                        width: 44,
                        height: 44,
                        fit: BoxFit.cover,
                        errorBuilder: (_, __, ___) =>
                            const Icon(Icons.music_note_rounded),
                      ),
                    ),
                    title: Text(
                      curTrack.title,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontWeight: FontWeight.w700, color: primary),
                    ),
                    subtitle: Text(
                      '${curTrack.artist} · ${curTrack.album}',
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                    ),
                    trailing: Icon(Icons.graphic_eq_rounded, color: primary),
                  ),
                  const Divider(height: 1),
                ],
                Padding(
                  padding: const EdgeInsets.fromLTRB(16, 10, 16, 4),
                  child: Row(
                    children: [
                      Text(
                        '接下来播放 (${upcoming.length})',
                        style: Theme.of(context).textTheme.labelMedium?.copyWith(
                              color: Theme.of(context)
                                  .colorScheme
                                  .onSurface
                                  .withValues(alpha: 0.7),
                              fontWeight: FontWeight.w700,
                            ),
                      ),
                      const Spacer(),
                      if (upcoming.length > 1)
                        Text(
                          '拖动排序 · 左滑移出',
                          style: Theme.of(context).textTheme.bodySmall?.copyWith(
                                color: Theme.of(context)
                                    .colorScheme
                                    .onSurface
                                    .withValues(alpha: 0.45),
                              ),
                        ),
                    ],
                  ),
                ),
                Expanded(
                  child: queue.isEmpty
                      ? const Center(child: Text('待播队列为空'))
                      : upcoming.isEmpty
                          ? const Padding(
                              padding: EdgeInsets.symmetric(horizontal: 16, vertical: 16),
                              child: Text('暂无待播曲目，长按或点击曲目右侧「⋯」可加入队列'),
                            )
                          : ReorderableListView.builder(
                              scrollController: scrollController,
                              buildDefaultDragHandles: false,
                              padding: const EdgeInsets.only(bottom: 24),
                              itemCount: upcoming.length,
                              onReorder: handler.reorderUpcoming,
                              itemBuilder: (context, i) {
                                final item = upcoming[i];
                                final absIdx = curIdx + 1 + i;
                                return Dismissible(
                                  key: ValueKey('${item.id}_$absIdx'),
                                  direction: DismissDirection.endToStart,
                                  background: Container(
                                    color: Colors.redAccent.withValues(alpha: 0.85),
                                    alignment: Alignment.centerRight,
                                    padding: const EdgeInsets.only(right: 20),
                                    child: const Icon(Icons.delete_outline_rounded,
                                        color: Colors.white),
                                  ),
                                  onDismissed: (_) => handler.removeFromQueue(absIdx),
                                  child: ListTile(
                                    onTap: () => handler.jumpToQueueIndex(absIdx),
                                    leading: ClipRRect(
                                      borderRadius: BorderRadius.circular(8),
                                      child: Image.network(
                                        client.coverArtUrl(item.coverArtId, size: 100),
                                        width: 44,
                                        height: 44,
                                        fit: BoxFit.cover,
                                        errorBuilder: (_, __, ___) =>
                                            const Icon(Icons.music_note_rounded),
                                      ),
                                    ),
                                    title: Text(
                                      item.title,
                                      maxLines: 1,
                                      overflow: TextOverflow.ellipsis,
                                    ),
                                    subtitle: Text(
                                      '${item.artist} · ${item.album}',
                                      maxLines: 1,
                                      overflow: TextOverflow.ellipsis,
                                    ),
                                    trailing: Row(
                                      mainAxisSize: MainAxisSize.min,
                                      children: [
                                        IconButton(
                                          icon: const Icon(Icons.close_rounded, size: 18),
                                          tooltip: '移出队列',
                                          onPressed: () => handler.removeFromQueue(absIdx),
                                        ),
                                        ReorderableDragStartListener(
                                          index: i,
                                          child: const Padding(
                                            padding: EdgeInsets.symmetric(horizontal: 4),
                                            child: Icon(Icons.drag_handle_rounded, size: 20),
                                          ),
                                        ),
                                      ],
                                    ),
                                  ),
                                );
                              },
                            ),
                ),
              ],
            );
          },
        );
      },
    );
  }
}
