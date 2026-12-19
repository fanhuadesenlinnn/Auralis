import 'package:flutter/material.dart';

import '../../core/config/app_config.dart';
import '../../core/models/media_models.dart';
import '../../core/network/subsonic_client.dart';
import '../../core/storage/offline_cache_service.dart';
import '../player/audio_handler.dart';

class LibraryHomeScreen extends StatefulWidget {
  final SubsonicClient client;
  final OpenMusicAudioHandler handler;
  final OfflineCacheService offlineCache;
  final AppConfig config;

  const LibraryHomeScreen({
    super.key,
    required this.client,
    required this.handler,
    required this.offlineCache,
    required this.config,
  });

  @override
  State<LibraryHomeScreen> createState() => _LibraryHomeScreenState();
}

class _LibraryHomeScreenState extends State<LibraryHomeScreen> {
  List<AlbumModel> _albums = [];
  List<TrackModel> _starred = [];
  bool _loading = true;
  String? _error;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final results = await Future.wait([
        widget.client.getAlbumList2(type: 'newest', size: 30),
        widget.client.getStarred2(),
      ]);
      if (!mounted) return;
      setState(() {
        _albums = results[0] as List<AlbumModel>;
        _starred = results[1] as List<TrackModel>;
      });
    } catch (e) {
      if (mounted) setState(() => _error = e.toString());
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    if (_loading) return const Center(child: CircularProgressIndicator());
    if (_error != null) {
      return Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Text('加载失败：$_error'),
            const SizedBox(height: 12),
            FilledButton(onPressed: _load, child: const Text('重试')),
          ],
        ),
      );
    }

    return RefreshIndicator(
      onRefresh: _load,
      child: ListView(
        padding: const EdgeInsets.all(16),
        children: [
          if (_starred.isNotEmpty) ...[
            Text('我的收藏 (${_starred.length})',
                style: Theme.of(context).textTheme.titleMedium?.copyWith(fontWeight: FontWeight.bold)),
            const SizedBox(height: 8),
            ..._starred.take(5).toList().asMap().entries.map((entry) {
              final tr = entry.value;
              return TrackListTile(
                track: tr,
                client: widget.client,
                offlineCache: widget.offlineCache,
                config: widget.config,
                onTap: () => widget.handler.playTracks(_starred, entry.key),
              );
            }),
            const SizedBox(height: 20),
          ],
          Text('最近添加专辑',
              style: Theme.of(context).textTheme.titleMedium?.copyWith(fontWeight: FontWeight.bold)),
          const SizedBox(height: 12),
          GridView.builder(
            shrinkWrap: true,
            physics: const NeverScrollableScrollPhysics(),
            gridDelegate: const SliverGridDelegateWithMaxCrossAxisExtent(
              maxCrossAxisExtent: 190,
              childAspectRatio: 0.78,
              crossAxisSpacing: 12,
              mainAxisSpacing: 12,
            ),
            itemCount: _albums.length,
            itemBuilder: (context, idx) {
              final album = _albums[idx];
              return InkWell(
                borderRadius: BorderRadius.circular(12),
                onTap: () {
                  Navigator.of(context).push(MaterialPageRoute(
                    builder: (_) => AlbumDetailScreen(
                      albumId: album.id,
                      client: widget.client,
                      handler: widget.handler,
                      offlineCache: widget.offlineCache,
                      config: widget.config,
                    ),
                  ));
                },
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Expanded(
                      child: ClipRRect(
                        borderRadius: BorderRadius.circular(12),
                        child: Image.network(
                          widget.client.coverArtUrl(album.coverArtId, size: 300),
                          width: double.infinity,
                          fit: BoxFit.cover,
                          errorBuilder: (_, __, ___) => Container(
                            color: Theme.of(context).cardColor,
                            child: const Center(child: Icon(Icons.album_rounded, size: 48)),
                          ),
                        ),
                      ),
                    ),
                    const SizedBox(height: 6),
                    Text(album.name,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(fontWeight: FontWeight.w600)),
                    Text(album.artist,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: Theme.of(context).textTheme.bodySmall),
                  ],
                ),
              );
            },
          ),
        ],
      ),
    );
  }
}

class AlbumDetailScreen extends StatefulWidget {
  final String albumId;
  final SubsonicClient client;
  final OpenMusicAudioHandler handler;
  final OfflineCacheService offlineCache;
  final AppConfig config;

  const AlbumDetailScreen({
    super.key,
    required this.albumId,
    required this.client,
    required this.handler,
    required this.offlineCache,
    required this.config,
  });

  @override
  State<AlbumDetailScreen> createState() => _AlbumDetailScreenState();
}

class _AlbumDetailScreenState extends State<AlbumDetailScreen> {
  AlbumModel? _album;
  List<TrackModel> _tracks = [];
  bool _loading = true;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final (al, trs) = await widget.client.getAlbum(widget.albumId);
      if (mounted) {
        setState(() {
          _album = al;
          _tracks = trs;
        });
      }
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(title: Text(_album?.name ?? '专辑')),
      body: _loading
          ? const Center(child: CircularProgressIndicator())
          : ListView(
              padding: const EdgeInsets.all(16),
              children: [
                if (_album != null)
                  Row(
                    children: [
                      ClipRRect(
                        borderRadius: BorderRadius.circular(14),
                        child: Image.network(
                          widget.client.coverArtUrl(_album!.coverArtId, size: 300),
                          width: 112,
                          height: 112,
                          fit: BoxFit.cover,
                          errorBuilder: (_, __, ___) => const Icon(Icons.album_rounded, size: 80),
                        ),
                      ),
                      const SizedBox(width: 16),
                      Expanded(
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Text(_album!.name,
                                style: Theme.of(context)
                                    .textTheme
                                    .titleLarge
                                    ?.copyWith(fontWeight: FontWeight.bold)),
                            const SizedBox(height: 4),
                            Text('${_album!.artist} · ${_tracks.length} 首曲目'),
                            const SizedBox(height: 10),
                            FilledButton.icon(
                              onPressed: _tracks.isEmpty
                                  ? null
                                  : () => widget.handler.playTracks(_tracks, 0),
                              icon: const Icon(Icons.play_arrow_rounded),
                              label: const Text('播放全部'),
                            ),
                          ],
                        ),
                      ),
                    ],
                  ),
                const SizedBox(height: 16),
                ..._tracks.asMap().entries.map((entry) => TrackListTile(
                      track: entry.value,
                      client: widget.client,
                      offlineCache: widget.offlineCache,
                      config: widget.config,
                      onTap: () => widget.handler.playTracks(_tracks, entry.key),
                    )),
              ],
            ),
    );
  }
}

class SearchScreen extends StatefulWidget {
  final SubsonicClient client;
  final OpenMusicAudioHandler handler;
  final OfflineCacheService offlineCache;
  final AppConfig config;

  const SearchScreen({
    super.key,
    required this.client,
    required this.handler,
    required this.offlineCache,
    required this.config,
  });

  @override
  State<SearchScreen> createState() => _SearchScreenState();
}

class _SearchScreenState extends State<SearchScreen> {
  final _ctrl = TextEditingController();
  List<TrackModel> _songs = [];
  bool _searching = false;

  Future<void> _doSearch(String q) async {
    final trimmed = q.trim();
    if (trimmed.isEmpty) {
      setState(() => _songs = []);
      return;
    }
    setState(() => _searching = true);
    try {
      final (_, songs) = await widget.client.search3(trimmed);
      if (mounted) setState(() => _songs = songs);
    } finally {
      if (mounted) setState(() => _searching = false);
    }
  }

  @override
  void dispose() {
    _ctrl.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return Column(
      children: [
        Padding(
          padding: const EdgeInsets.all(16),
          child: TextField(
            controller: _ctrl,
            textInputAction: TextInputAction.search,
            onSubmitted: _doSearch,
            decoration: InputDecoration(
              hintText: '搜索歌曲、艺人、专辑…',
              prefixIcon: const Icon(Icons.search_rounded),
              border: OutlineInputBorder(borderRadius: BorderRadius.circular(12)),
            ),
          ),
        ),
        if (_searching) const LinearProgressIndicator(),
        Expanded(
          child: ListView.builder(
            itemCount: _songs.length,
            itemBuilder: (_, idx) => TrackListTile(
              track: _songs[idx],
              client: widget.client,
              offlineCache: widget.offlineCache,
              config: widget.config,
              onTap: () => widget.handler.playTracks(_songs, idx),
            ),
          ),
        ),
      ],
    );
  }
}

class PlaylistsScreen extends StatefulWidget {
  final SubsonicClient client;
  final OpenMusicAudioHandler handler;
  final OfflineCacheService offlineCache;
  final AppConfig config;

  const PlaylistsScreen({
    super.key,
    required this.client,
    required this.handler,
    required this.offlineCache,
    required this.config,
  });

  @override
  State<PlaylistsScreen> createState() => _PlaylistsScreenState();
}

class _PlaylistsScreenState extends State<PlaylistsScreen> {
  List<PlaylistModel> _playlists = [];
  bool _loading = true;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    setState(() => _loading = true);
    try {
      final list = await widget.client.getPlaylists();
      if (mounted) setState(() => _playlists = list);
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    if (_loading) return const Center(child: CircularProgressIndicator());
    if (_playlists.isEmpty) {
      return const Center(child: Text('暂无播放列表'));
    }
    return RefreshIndicator(
      onRefresh: _load,
      child: ListView.builder(
        itemCount: _playlists.length,
        itemBuilder: (_, idx) {
          final pl = _playlists[idx];
          return ListTile(
            leading: const Icon(Icons.queue_music_rounded),
            title: Text(pl.name),
            subtitle: Text('${pl.songCount} 首曲目'),
            onTap: () async {
              final (_, tracks) = await widget.client.getPlaylist(pl.id);
              if (tracks.isNotEmpty) {
                widget.handler.playTracks(tracks, 0);
              }
            },
          );
        },
      ),
    );
  }
}

class TrackListTile extends StatefulWidget {
  final TrackModel track;
  final SubsonicClient client;
  final OfflineCacheService offlineCache;
  final AppConfig config;
  final VoidCallback onTap;

  const TrackListTile({
    super.key,
    required this.track,
    required this.client,
    required this.offlineCache,
    required this.config,
    required this.onTap,
  });

  @override
  State<TrackListTile> createState() => _TrackListTileState();
}

class _TrackListTileState extends State<TrackListTile> {
  bool _downloading = false;

  @override
  Widget build(BuildContext context) {
    final cached = widget.offlineCache.isCached(widget.track.id);
    return ListTile(
      onTap: widget.onTap,
      leading: ClipRRect(
        borderRadius: BorderRadius.circular(8),
        child: Image.network(
          widget.client.coverArtUrl(widget.track.coverArtId, size: 100),
          width: 44,
          height: 44,
          fit: BoxFit.cover,
          errorBuilder: (_, __, ___) => const Icon(Icons.music_note_rounded),
        ),
      ),
      title: Text(widget.track.title, maxLines: 1, overflow: TextOverflow.ellipsis),
      subtitle: Text('${widget.track.artist} · ${widget.track.album}',
          maxLines: 1, overflow: TextOverflow.ellipsis),
      trailing: IconButton(
        icon: _downloading
            ? const SizedBox(
                width: 18,
                height: 18,
                child: CircularProgressIndicator(strokeWidth: 2),
              )
            : Icon(cached ? Icons.download_done_rounded : Icons.download_rounded),
        tooltip: cached ? '移除离线缓存' : '缓存离线播放',
        onPressed: _downloading
            ? null
            : () async {
                if (cached) {
                  await widget.offlineCache.removeTrack(widget.track.id);
                  if (mounted) setState(() {});
                  return;
                }
                setState(() => _downloading = true);
                try {
                  await widget.offlineCache.downloadTrack(
                    client: widget.client,
                    track: widget.track,
                    quality: widget.config.streamQuality,
                    quotaMB: widget.config.cacheQuotaMB,
                  );
                } catch (e) {
                  if (mounted) {
                    ScaffoldMessenger.of(context)
                        .showSnackBar(SnackBar(content: Text('缓存失败: $e')));
                  }
                } finally {
                  if (mounted) setState(() => _downloading = false);
                }
              },
      ),
    );
  }
}
