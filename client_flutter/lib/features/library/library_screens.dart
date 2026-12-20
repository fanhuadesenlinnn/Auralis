import 'dart:async';

import 'package:flutter/material.dart';

import '../../core/config/app_config.dart';
import '../../core/models/media_models.dart';
import '../../core/network/subsonic_client.dart';
import '../../core/storage/offline_cache_service.dart';
import '../../shared/theme/apple_music_theme.dart';
import '../player/audio_handler.dart';

String _timeGreeting() {
  final hour = DateTime.now().hour;
  if (hour < 6) return '夜深了，听点音乐';
  if (hour < 12) return '早上好';
  if (hour < 18) return '下午好';
  return '晚上好';
}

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
  String _filter = 'all'; // all | starred | albums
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

  Future<void> _playAlbum(AlbumModel album) async {
    try {
      final (_, tracks) = await widget.client.getAlbum(album.id);
      if (tracks.isNotEmpty) {
        await widget.handler.playTracks(tracks, 0);
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text('播放专辑失败: $e')));
      }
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

    final quickAlbums = _albums.take(_starred.isNotEmpty ? 5 : 6).toList();

    return Container(
      decoration: BoxDecoration(
        gradient: AppleMusicTheme.ambientHeaderGradient(context),
      ),
      child: RefreshIndicator(
        onRefresh: _load,
        child: ListView(
          padding: const EdgeInsets.fromLTRB(16, 8, 16, 24),
          children: [
            Text(
              _timeGreeting(),
              style: Theme.of(context)
                  .textTheme
                  .headlineSmall
                  ?.copyWith(fontWeight: FontWeight.w800),
            ),
            const SizedBox(height: 12),
            Wrap(
              spacing: 8,
              children: [
                ChoiceChip(
                  label: const Text('全部'),
                  selected: _filter == 'all',
                  onSelected: (_) => setState(() => _filter = 'all'),
                ),
                ChoiceChip(
                  label: Text('我的收藏 (${_starred.length})'),
                  selected: _filter == 'starred',
                  onSelected: (_) => setState(() => _filter = 'starred'),
                ),
                ChoiceChip(
                  label: const Text('最近专辑'),
                  selected: _filter == 'albums',
                  onSelected: (_) => setState(() => _filter = 'albums'),
                ),
              ],
            ),
            const SizedBox(height: 16),
            if (_filter == 'all' && (_starred.isNotEmpty || quickAlbums.isNotEmpty)) ...[
              GridView.count(
                crossAxisCount: MediaQuery.of(context).size.width > 720 ? 3 : 2,
                shrinkWrap: true,
                physics: const NeverScrollableScrollPhysics(),
                mainAxisSpacing: 10,
                crossAxisSpacing: 10,
                childAspectRatio: 3.1,
                children: [
                  if (_starred.isNotEmpty)
                    _QuickAccessCard(
                      title: '我的收藏',
                      imageUrl: widget.client.coverArtUrl(_starred.first.coverArtId, size: 120),
                      onTap: () => setState(() => _filter = 'starred'),
                      onPlay: () => widget.handler.playTracks(_starred, 0),
                    ),
                  ...quickAlbums.map((al) => _QuickAccessCard(
                        title: al.name,
                        imageUrl: widget.client.coverArtUrl(al.coverArtId, size: 120),
                        onTap: () {
                          Navigator.of(context).push(MaterialPageRoute(
                            builder: (_) => AlbumDetailScreen(
                              albumId: al.id,
                              client: widget.client,
                              handler: widget.handler,
                              offlineCache: widget.offlineCache,
                              config: widget.config,
                            ),
                          ));
                        },
                        onPlay: () => _playAlbum(al),
                      )),
                ],
              ),
              const SizedBox(height: 22),
            ],
            if (_filter == 'starred') ...[
              Text('我的收藏 (${_starred.length})',
                  style: Theme.of(context)
                      .textTheme
                      .titleMedium
                      ?.copyWith(fontWeight: FontWeight.bold)),
              const SizedBox(height: 8),
              if (_starred.isEmpty)
                const Padding(
                  padding: EdgeInsets.symmetric(vertical: 32),
                  child: Center(child: Text('暂无收藏歌曲')),
                )
              else
                ..._starred.asMap().entries.map((entry) => TrackListTile(
                      track: entry.value,
                      client: widget.client,
                      handler: widget.handler,
                      offlineCache: widget.offlineCache,
                      config: widget.config,
                      onTap: () => widget.handler.playTracks(_starred, entry.key),
                    )),
            ],
            if (_filter == 'all' || _filter == 'albums') ...[
              Text('最近添加专辑',
                  style: Theme.of(context)
                      .textTheme
                      .titleMedium
                      ?.copyWith(fontWeight: FontWeight.bold)),
              const SizedBox(height: 12),
              GridView.builder(
                shrinkWrap: true,
                physics: const NeverScrollableScrollPhysics(),
                gridDelegate: const SliverGridDelegateWithMaxCrossAxisExtent(
                  maxCrossAxisExtent: 196,
                  childAspectRatio: 0.76,
                  crossAxisSpacing: 12,
                  mainAxisSpacing: 12,
                ),
                itemCount: _albums.length,
                itemBuilder: (context, idx) {
                  final album = _albums[idx];
                  return Card(
                    elevation: 0,
                    color: Theme.of(context).cardColor.withValues(alpha: 0.72),
                    shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(14)),
                    child: InkWell(
                      borderRadius: BorderRadius.circular(14),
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
                      child: Padding(
                        padding: const EdgeInsets.all(10),
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Expanded(
                              child: Stack(
                                children: [
                                  Positioned.fill(
                                    child: ClipRRect(
                                      borderRadius: BorderRadius.circular(10),
                                      child: Image.network(
                                        widget.client.coverArtUrl(album.coverArtId, size: 300),
                                        fit: BoxFit.cover,
                                        errorBuilder: (_, __, ___) => Container(
                                          color: Theme.of(context).colorScheme.surface,
                                          child: const Center(
                                              child: Icon(Icons.album_rounded, size: 48)),
                                        ),
                                      ),
                                    ),
                                  ),
                                  Positioned(
                                    right: 8,
                                    bottom: 8,
                                    child: Material(
                                      color: Theme.of(context).colorScheme.primary,
                                      shape: const CircleBorder(),
                                      elevation: 4,
                                      child: InkWell(
                                        customBorder: const CircleBorder(),
                                        onTap: () => _playAlbum(album),
                                        child: const Padding(
                                          padding: EdgeInsets.all(7),
                                          child: Icon(Icons.play_arrow_rounded,
                                              color: Colors.white, size: 20),
                                        ),
                                      ),
                                    ),
                                  ),
                                ],
                              ),
                            ),
                            const SizedBox(height: 8),
                            Text(album.name,
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                                style: const TextStyle(fontWeight: FontWeight.w700)),
                            Text(album.artist,
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                                style: Theme.of(context).textTheme.bodySmall),
                          ],
                        ),
                      ),
                    ),
                  );
                },
              ),
            ],
          ],
        ),
      ),
    );
  }
}

class _QuickAccessCard extends StatelessWidget {
  final String title;
  final String imageUrl;
  final VoidCallback onTap;
  final VoidCallback onPlay;

  const _QuickAccessCard({
    required this.title,
    required this.imageUrl,
    required this.onTap,
    required this.onPlay,
  });

  @override
  Widget build(BuildContext context) {
    return Material(
      color: Theme.of(context).cardColor.withValues(alpha: 0.85),
      borderRadius: BorderRadius.circular(10),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: onTap,
        child: Row(
          children: [
            AspectRatio(
              aspectRatio: 1,
              child: Image.network(
                imageUrl,
                fit: BoxFit.cover,
                errorBuilder: (_, __, ___) => const Icon(Icons.music_note_rounded),
              ),
            ),
            const SizedBox(width: 10),
            Expanded(
              child: Text(
                title,
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(fontWeight: FontWeight.w700, fontSize: 13),
              ),
            ),
            IconButton(
              icon: Icon(Icons.play_circle_fill_rounded,
                  color: Theme.of(context).colorScheme.primary),
              onPressed: onPlay,
            ),
          ],
        ),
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
  String _filterQuery = '';
  final TextEditingController _filterCtrl = TextEditingController();

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _filterCtrl.dispose();
    super.dispose();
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
    final kw = _filterQuery.trim().toLowerCase();
    final filtered = kw.isEmpty
        ? _tracks
        : _tracks
            .where((t) =>
                t.title.toLowerCase().contains(kw) || t.artist.toLowerCase().contains(kw))
            .toList();

    return Scaffold(
      body: _loading
          ? const Center(child: CircularProgressIndicator())
          : Container(
              decoration: BoxDecoration(
                gradient: AppleMusicTheme.ambientHeaderGradient(context),
              ),
              child: CustomScrollView(
                slivers: [
                  SliverAppBar(
                    pinned: true,
                    expandedHeight: 270,
                    flexibleSpace: FlexibleSpaceBar(
                      title: Text(
                        _album?.name ?? '专辑',
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                      ),
                      background: _album == null
                          ? null
                          : Stack(
                              fit: StackFit.expand,
                              children: [
                                Image.network(
                                  widget.client.coverArtUrl(_album!.coverArtId, size: 600),
                                  fit: BoxFit.cover,
                                  errorBuilder: (_, __, ___) => Container(
                                    color: Theme.of(context).cardColor,
                                    child: const Icon(Icons.album_rounded, size: 96),
                                  ),
                                ),
                                DecoratedBox(
                                  decoration: BoxDecoration(
                                    gradient: LinearGradient(
                                      begin: Alignment.topCenter,
                                      end: Alignment.bottomCenter,
                                      colors: [
                                        Colors.black.withValues(alpha: 0.15),
                                        Theme.of(context).scaffoldBackgroundColor.withValues(alpha: 0.92),
                                      ],
                                    ),
                                  ),
                                ),
                              ],
                            ),
                    ),
                  ),
                  SliverToBoxAdapter(
                    child: Padding(
                      padding: const EdgeInsets.fromLTRB(16, 12, 16, 8),
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          if (_album != null)
                            Row(
                              children: [
                                if (_album!.artistId.isNotEmpty)
                                  InkWell(
                                    borderRadius: BorderRadius.circular(8),
                                    onTap: () {
                                      Navigator.of(context).push(
                                        MaterialPageRoute(
                                          builder: (_) => ArtistDetailScreen(
                                            artistId: _album!.artistId,
                                            artistName: _album!.artist,
                                            client: widget.client,
                                            handler: widget.handler,
                                            offlineCache: widget.offlineCache,
                                            config: widget.config,
                                          ),
                                        ),
                                      );
                                    },
                                    child: Padding(
                                      padding: const EdgeInsets.symmetric(vertical: 2),
                                      child: Row(
                                        mainAxisSize: MainAxisSize.min,
                                        children: [
                                          Text(
                                            _album!.artist,
                                            style: Theme.of(context).textTheme.bodyMedium?.copyWith(
                                                  color: Theme.of(context).colorScheme.primary,
                                                  fontWeight: FontWeight.w700,
                                                ),
                                          ),
                                          Icon(
                                            Icons.chevron_right_rounded,
                                            size: 18,
                                            color: Theme.of(context).colorScheme.primary,
                                          ),
                                        ],
                                      ),
                                    ),
                                  )
                                else
                                  Text(
                                    _album!.artist,
                                    style: Theme.of(context).textTheme.bodyMedium?.copyWith(
                                          color: Theme.of(context)
                                              .colorScheme
                                              .onSurface
                                              .withValues(alpha: 0.72),
                                        ),
                                  ),
                                Text(
                                  ' · ${_tracks.length} 首曲目',
                                  style: Theme.of(context).textTheme.bodyMedium?.copyWith(
                                        color: Theme.of(context)
                                            .colorScheme
                                            .onSurface
                                            .withValues(alpha: 0.72),
                                      ),
                                ),
                              ],
                            ),
                          const SizedBox(height: 12),
                          Row(
                            children: [
                              Expanded(
                                child: FilledButton.icon(
                                  onPressed: filtered.isEmpty
                                      ? null
                                      : () => widget.handler.playTracks(filtered, 0),
                                  icon: const Icon(Icons.play_arrow_rounded),
                                  label: const Text('播放全部'),
                                ),
                              ),
                              const SizedBox(width: 10),
                              Expanded(
                                child: OutlinedButton.icon(
                                  onPressed: filtered.isEmpty
                                      ? null
                                      : () {
                                          if (!widget.handler.shuffleNotifier.value) {
                                            widget.handler.toggleShuffle();
                                          }
                                          widget.handler.playTracks(filtered, 0);
                                        },
                                  icon: const Icon(Icons.shuffle_rounded),
                                  label: const Text('随机播放'),
                                ),
                              ),
                            ],
                          ),
                          const SizedBox(height: 12),
                          TextField(
                            controller: _filterCtrl,
                            decoration: InputDecoration(
                              hintText: '在专辑内筛选歌曲…',
                              prefixIcon: const Icon(Icons.search_rounded, size: 20),
                              suffixIcon: _filterQuery.isNotEmpty
                                  ? IconButton(
                                      icon: const Icon(Icons.close_rounded, size: 18),
                                      onPressed: () {
                                        _filterCtrl.clear();
                                        setState(() => _filterQuery = '');
                                      },
                                    )
                                  : null,
                              isDense: true,
                              border: OutlineInputBorder(
                                borderRadius: BorderRadius.circular(12),
                              ),
                            ),
                            onChanged: (v) => setState(() => _filterQuery = v),
                          ),
                        ],
                      ),
                    ),
                  ),
                  SliverList(
                    delegate: SliverChildBuilderDelegate(
                      (context, idx) {
                        final track = filtered[idx];
                        return TrackListTile(
                          track: track,
                          client: widget.client,
                          handler: widget.handler,
                          offlineCache: widget.offlineCache,
                          config: widget.config,
                          onTap: () => widget.handler.playTracks(filtered, idx),
                        );
                      },
                      childCount: filtered.length,
                    ),
                  ),
                  const SliverToBoxAdapter(child: SizedBox(height: 24)),
                ],
              ),
            ),
    );
  }
}

class ArtistDetailScreen extends StatefulWidget {
  final String artistId;
  final String artistName;
  final SubsonicClient client;
  final OpenMusicAudioHandler handler;
  final OfflineCacheService offlineCache;
  final AppConfig config;

  const ArtistDetailScreen({
    super.key,
    required this.artistId,
    required this.artistName,
    required this.client,
    required this.handler,
    required this.offlineCache,
    required this.config,
  });

  @override
  State<ArtistDetailScreen> createState() => _ArtistDetailScreenState();
}

class _ArtistDetailScreenState extends State<ArtistDetailScreen> {
  ArtistModel? _artist;
  List<AlbumModel> _albums = [];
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
      final (artist, albums) = await widget.client.getArtist(widget.artistId);
      if (!mounted) return;
      setState(() {
        _artist = artist;
        _albums = albums;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = '$e');
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  Future<void> _playArtist({bool shuffle = false}) async {
    if (_albums.isEmpty) return;
    try {
      final results = await Future.wait(
        _albums.map((al) => widget.client.getAlbum(al.id)),
      );
      final list = <TrackModel>[];
      for (final (_, tracks) in results) {
        list.addAll(tracks);
      }
      if (!mounted || list.isEmpty) return;
      if (shuffle) list.shuffle();
      await widget.handler.playTracks(list, 0);
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('播放失败：$e')),
      );
    }
  }

  @override
  Widget build(BuildContext context) {
    final name = _artist?.name ?? widget.artistName;
    final coverId = _artist?.coverArtId.isNotEmpty == true
        ? _artist!.coverArtId
        : (_albums.isNotEmpty ? _albums.first.coverArtId : '');
    return Scaffold(
      body: _loading
          ? const Center(child: CircularProgressIndicator())
          : _error != null
              ? Center(
                  child: Column(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      Text('加载失败：$_error'),
                      const SizedBox(height: 12),
                      FilledButton(onPressed: _load, child: const Text('重试')),
                    ],
                  ),
                )
              : RefreshIndicator(
                  onRefresh: _load,
                  child: CustomScrollView(
                    slivers: [
                      SliverAppBar(
                        pinned: true,
                        expandedHeight: 250,
                        flexibleSpace: FlexibleSpaceBar(
                          title: Text(
                            name,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                          ),
                          background: Stack(
                            fit: StackFit.expand,
                            children: [
                              if (coverId.isNotEmpty)
                                Image.network(
                                  widget.client.coverArtUrl(coverId, size: 600),
                                  fit: BoxFit.cover,
                                  errorBuilder: (_, __, ___) => Container(
                                    color: Theme.of(context).cardColor,
                                    child: const Icon(Icons.person_rounded, size: 96),
                                  ),
                                )
                              else
                                Container(
                                  color: Theme.of(context).cardColor,
                                  child: const Icon(Icons.person_rounded, size: 96),
                                ),
                              DecoratedBox(
                                decoration: BoxDecoration(
                                  gradient: LinearGradient(
                                    begin: Alignment.topCenter,
                                    end: Alignment.bottomCenter,
                                    colors: [
                                      Colors.black.withValues(alpha: 0.15),
                                      Theme.of(context)
                                          .scaffoldBackgroundColor
                                          .withValues(alpha: 0.92),
                                    ],
                                  ),
                                ),
                              ),
                            ],
                          ),
                        ),
                      ),
                      SliverToBoxAdapter(
                        child: Padding(
                          padding: const EdgeInsets.fromLTRB(16, 12, 16, 12),
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              Text(
                                '${_albums.length} 张专辑',
                                style: Theme.of(context).textTheme.bodyMedium?.copyWith(
                                      color: Theme.of(context)
                                          .colorScheme
                                          .onSurface
                                          .withValues(alpha: 0.72),
                                    ),
                              ),
                              const SizedBox(height: 12),
                              Row(
                                children: [
                                  Expanded(
                                    child: FilledButton.icon(
                                      onPressed: _albums.isEmpty ? null : () => _playArtist(),
                                      icon: const Icon(Icons.play_arrow_rounded),
                                      label: const Text('播放热门'),
                                    ),
                                  ),
                                  const SizedBox(width: 12),
                                  Expanded(
                                    child: OutlinedButton.icon(
                                      onPressed: _albums.isEmpty
                                          ? null
                                          : () => _playArtist(shuffle: true),
                                      icon: const Icon(Icons.shuffle_rounded),
                                      label: const Text('随机播放'),
                                    ),
                                  ),
                                ],
                              ),
                            ],
                          ),
                        ),
                      ),
                      if (_albums.isEmpty)
                        const SliverFillRemaining(
                          hasScrollBody: false,
                          child: Center(child: Text('该歌手暂无专辑')),
                        )
                      else
                        SliverPadding(
                          padding: const EdgeInsets.fromLTRB(16, 4, 16, 110),
                          sliver: SliverGrid(
                            gridDelegate: const SliverGridDelegateWithFixedCrossAxisCount(
                              crossAxisCount: 2,
                              mainAxisSpacing: 14,
                              crossAxisSpacing: 14,
                              childAspectRatio: 0.78,
                            ),
                            delegate: SliverChildBuilderDelegate(
                              (context, index) {
                                final al = _albums[index];
                                return InkWell(
                                  borderRadius: BorderRadius.circular(14),
                                  onTap: () {
                                    Navigator.of(context).push(
                                      MaterialPageRoute(
                                        builder: (_) => AlbumDetailScreen(
                                          albumId: al.id,
                                          client: widget.client,
                                          handler: widget.handler,
                                          offlineCache: widget.offlineCache,
                                          config: widget.config,
                                        ),
                                      ),
                                    );
                                  },
                                  child: Column(
                                    crossAxisAlignment: CrossAxisAlignment.start,
                                    children: [
                                      Expanded(
                                        child: ClipRRect(
                                          borderRadius: BorderRadius.circular(14),
                                          child: Image.network(
                                            widget.client.coverArtUrl(al.coverArtId, size: 400),
                                            width: double.infinity,
                                            fit: BoxFit.cover,
                                            errorBuilder: (_, __, ___) => Container(
                                              color: Theme.of(context).cardColor,
                                              child: const Center(
                                                child: Icon(Icons.album_rounded, size: 42),
                                              ),
                                            ),
                                          ),
                                        ),
                                      ),
                                      const SizedBox(height: 6),
                                      Text(
                                        al.name,
                                        maxLines: 1,
                                        overflow: TextOverflow.ellipsis,
                                        style: const TextStyle(fontWeight: FontWeight.w700),
                                      ),
                                      Text(
                                        al.year > 0
                                            ? '${al.year} · ${al.songCount} 首'
                                            : '${al.songCount} 首',
                                        maxLines: 1,
                                        overflow: TextOverflow.ellipsis,
                                        style: Theme.of(context).textTheme.bodySmall,
                                      ),
                                    ],
                                  ),
                                );
                              },
                              childCount: _albums.length,
                            ),
                          ),
                        ),
                    ],
                  ),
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
  Timer? _debounce;
  int _searchSeq = 0;
  List<ArtistModel> _artists = [];
  List<AlbumModel> _albums = [];
  List<TrackModel> _songs = [];
  final List<String> _history = [];
  String _tab = 'all';
  String _activeQuery = '';
  bool _searching = false;
  String? _error;

  void _saveHistory(String q) {
    final trimmed = q.trim();
    if (trimmed.isEmpty) return;
    _history.remove(trimmed);
    _history.insert(0, trimmed);
    if (_history.length > 8) _history.removeLast();
  }

  Future<void> _doSearch(String q, {bool recordHistory = false}) async {
    final trimmed = q.trim();
    final seq = ++_searchSeq;
    if (trimmed.isEmpty) {
      setState(() {
        _activeQuery = '';
        _artists = [];
        _albums = [];
        _songs = [];
        _searching = false;
        _error = null;
        _tab = 'all';
      });
      return;
    }
    if (recordHistory) _saveHistory(trimmed);
    setState(() {
      _activeQuery = trimmed;
      _searching = true;
      _error = null;
    });
    try {
      final (artists, albums, songs) = await widget.client.search3(trimmed);
      if (!mounted || seq != _searchSeq) return;
      setState(() {
        _artists = artists;
        _albums = albums;
        _songs = songs;
      });
    } catch (e) {
      if (!mounted || seq != _searchSeq) return;
      setState(() => _error = '$e');
    } finally {
      if (mounted && seq == _searchSeq) setState(() => _searching = false);
    }
  }

  void _onQueryChanged(String val) {
    setState(() {});
    if (_ctrl.value.composing.isValid && !_ctrl.value.composing.isCollapsed) {
      return;
    }
    _debounce?.cancel();
    _debounce = Timer(const Duration(milliseconds: 280), () {
      _doSearch(val);
    });
  }

  Future<void> _playAlbum(AlbumModel album) async {
    final (_, tracks) = await widget.client.getAlbum(album.id);
    if (tracks.isNotEmpty) {
      await widget.handler.playTracks(tracks, 0);
    }
  }

  Future<void> _playArtist(ArtistModel artist) async {
    final (_, albums) = await widget.client.getArtist(artist.id);
    if (albums.isEmpty) return;
    final results = await Future.wait(albums.take(4).map((al) => widget.client.getAlbum(al.id)));
    final tracks = <TrackModel>[];
    for (final (_, t) in results) {
      tracks.addAll(t);
    }
    if (tracks.isNotEmpty) {
      await widget.handler.playTracks(tracks, 0);
    }
  }

  void _openArtist(ArtistModel ar) {
    _saveHistory(_activeQuery);
    Navigator.of(context).push(MaterialPageRoute(
      builder: (_) => ArtistDetailScreen(
        artistId: ar.id,
        artistName: ar.name,
        client: widget.client,
        handler: widget.handler,
        offlineCache: widget.offlineCache,
        config: widget.config,
      ),
    ));
  }

  void _openAlbum(AlbumModel al) {
    _saveHistory(_activeQuery);
    Navigator.of(context).push(MaterialPageRoute(
      builder: (_) => AlbumDetailScreen(
        albumId: al.id,
        client: widget.client,
        handler: widget.handler,
        offlineCache: widget.offlineCache,
        config: widget.config,
      ),
    ));
  }

  @override
  void dispose() {
    _debounce?.cancel();
    _ctrl.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final qLower = _activeQuery.toLowerCase();
    ArtistModel? topArtist;
    AlbumModel? topAlbum;
    TrackModel? topSong;
    if (_artists.isNotEmpty &&
        (_artists.first.name.toLowerCase() == qLower ||
            _artists.first.name.toLowerCase().startsWith(qLower))) {
      topArtist = _artists.first;
    } else if (_albums.isNotEmpty && _albums.first.name.toLowerCase() == qLower) {
      topAlbum = _albums.first;
    } else if (_songs.isNotEmpty) {
      topSong = _songs.first;
    } else if (_artists.isNotEmpty) {
      topArtist = _artists.first;
    } else if (_albums.isNotEmpty) {
      topAlbum = _albums.first;
    }
    final primary = Theme.of(context).colorScheme.primary;
    final hasResults = _artists.isNotEmpty || _albums.isNotEmpty || _songs.isNotEmpty;

    return Column(
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 12, 16, 8),
          child: TextField(
            controller: _ctrl,
            textInputAction: TextInputAction.search,
            onSubmitted: (v) {
              _debounce?.cancel();
              _doSearch(v, recordHistory: true);
            },
            onChanged: _onQueryChanged,
            decoration: InputDecoration(
              hintText: '想听点什么？搜索歌曲、艺人、专辑…',
              prefixIcon: const Icon(Icons.search_rounded),
              suffixIcon: _ctrl.text.isNotEmpty
                  ? IconButton(
                      icon: const Icon(Icons.close_rounded, size: 18),
                      onPressed: () {
                        _debounce?.cancel();
                        _ctrl.clear();
                        _doSearch('');
                      },
                    )
                  : null,
              filled: true,
              border: OutlineInputBorder(
                borderRadius: BorderRadius.circular(999),
                borderSide: BorderSide.none,
              ),
            ),
          ),
        ),
        if (_history.isNotEmpty)
          SizedBox(
            height: 42,
            child: ListView(
              scrollDirection: Axis.horizontal,
              padding: const EdgeInsets.symmetric(horizontal: 16),
              children: [
                for (final kw in _history)
                  Padding(
                    padding: const EdgeInsets.only(right: 8),
                    child: InputChip(
                      label: Text(kw),
                      onPressed: () {
                        _ctrl.text = kw;
                        _doSearch(kw, recordHistory: true);
                      },
                      onDeleted: () => setState(() => _history.remove(kw)),
                    ),
                  ),
              ],
            ),
          ),
        if (_activeQuery.isNotEmpty)
          SizedBox(
            height: 42,
            child: ListView(
              scrollDirection: Axis.horizontal,
              padding: const EdgeInsets.symmetric(horizontal: 16),
              children: [
                for (final item in [
                  ('all', '全部'),
                  ('songs', '歌曲 (${_songs.length})'),
                  ('albums', '专辑 (${_albums.length})'),
                  ('artists', '艺人 (${_artists.length})'),
                ])
                  Padding(
                    padding: const EdgeInsets.only(right: 8),
                    child: ChoiceChip(
                      label: Text(item.$2),
                      selected: _tab == item.$1,
                      onSelected: (_) => setState(() => _tab = item.$1),
                    ),
                  ),
              ],
            ),
          ),
        if (_searching) const LinearProgressIndicator(),
        Expanded(
          child: _activeQuery.isEmpty
              ? ListView(
                  padding: const EdgeInsets.fromLTRB(16, 12, 16, 24),
                  children: [
                    Text(
                      '快速发现',
                      style: Theme.of(context)
                          .textTheme
                          .titleMedium
                          ?.copyWith(fontWeight: FontWeight.bold),
                    ),
                    const SizedBox(height: 10),
                    Wrap(
                      spacing: 8,
                      runSpacing: 8,
                      children: [
                        for (final preset in const ['FLAC', 'Live', 'OST', 'Acoustic', 'Remix', 'Jazz'])
                          ActionChip(
                            avatar: const Icon(Icons.explore_rounded, size: 16),
                            label: Text(preset),
                            onPressed: () {
                              _ctrl.text = preset;
                              _doSearch(preset, recordHistory: true);
                            },
                          ),
                      ],
                    ),
                  ],
                )
              : _error != null
                  ? Center(child: Text('搜索失败：$_error'))
                  : !hasResults && !_searching
                      ? Center(child: Text('未找到匹配「$_activeQuery」的艺人、专辑或歌曲'))
                      : ListView(
                          padding: const EdgeInsets.only(bottom: 24),
                          children: [
                            if (_tab == 'all' && (topArtist != null || topSong != null || topAlbum != null))
                              Padding(
                                padding: const EdgeInsets.fromLTRB(16, 10, 16, 14),
                                child: Card(
                                  elevation: 0,
                                  color: Theme.of(context).cardColor.withValues(alpha: 0.85),
                                  shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(16)),
                                  child: InkWell(
                                    borderRadius: BorderRadius.circular(16),
                                    onTap: () {
                                      if (topArtist != null) {
                                        _openArtist(topArtist);
                                      } else if (topSong != null) {
                                        _saveHistory(_activeQuery);
                                        widget.handler.playTracks(_songs, 0);
                                      } else if (topAlbum != null) {
                                        _openAlbum(topAlbum);
                                      }
                                    },
                                    child: Padding(
                                      padding: const EdgeInsets.all(14),
                                      child: Row(
                                        children: [
                                          ClipRRect(
                                            borderRadius: BorderRadius.circular(topArtist != null ? 36 : 12),
                                            child: Image.network(
                                              widget.client.coverArtUrl(
                                                topArtist?.coverArtId ??
                                                    topSong?.coverArtId ??
                                                    topAlbum!.coverArtId,
                                                size: 200,
                                              ),
                                              width: 72,
                                              height: 72,
                                              fit: BoxFit.cover,
                                              errorBuilder: (_, __, ___) => Icon(
                                                topArtist != null
                                                    ? Icons.person_rounded
                                                    : Icons.music_note_rounded,
                                                size: 56,
                                              ),
                                            ),
                                          ),
                                          const SizedBox(width: 14),
                                          Expanded(
                                            child: Column(
                                              crossAxisAlignment: CrossAxisAlignment.start,
                                              children: [
                                                Text(
                                                  topArtist != null
                                                      ? '最佳匹配 · 艺人'
                                                      : topSong != null
                                                          ? '最佳匹配 · 歌曲'
                                                          : '最佳匹配 · 专辑',
                                                  style: TextStyle(
                                                    fontSize: 12,
                                                    fontWeight: FontWeight.w700,
                                                    color: primary,
                                                  ),
                                                ),
                                                const SizedBox(height: 4),
                                                Text(
                                                  topArtist?.name ?? topSong?.title ?? topAlbum!.name,
                                                  maxLines: 1,
                                                  overflow: TextOverflow.ellipsis,
                                                  style: Theme.of(context)
                                                      .textTheme
                                                      .titleMedium
                                                      ?.copyWith(fontWeight: FontWeight.w800),
                                                ),
                                                Text(
                                                  topArtist != null
                                                      ? '${topArtist.albumCount} 张专辑'
                                                      : topSong?.artist ?? topAlbum!.artist,
                                                  maxLines: 1,
                                                  overflow: TextOverflow.ellipsis,
                                                  style: Theme.of(context).textTheme.bodySmall,
                                                ),
                                              ],
                                            ),
                                          ),
                                          FilledButton(
                                            style: FilledButton.styleFrom(
                                              shape: const CircleBorder(),
                                              padding: const EdgeInsets.all(12),
                                            ),
                                            onPressed: () {
                                              if (topArtist != null) {
                                                _playArtist(topArtist);
                                              } else if (topSong != null) {
                                                _saveHistory(_activeQuery);
                                                widget.handler.playTracks(_songs, 0);
                                              } else if (topAlbum != null) {
                                                _playAlbum(topAlbum);
                                              }
                                            },
                                            child: const Icon(Icons.play_arrow_rounded),
                                          ),
                                        ],
                                      ),
                                    ),
                                  ),
                                ),
                              ),
                            if ((_tab == 'all' || _tab == 'artists') && _artists.isNotEmpty) ...[
                              Padding(
                                padding: const EdgeInsets.fromLTRB(16, 4, 16, 8),
                                child: Text(
                                  '匹配艺人 (${_artists.length})',
                                  style: Theme.of(context)
                                      .textTheme
                                      .titleMedium
                                      ?.copyWith(fontWeight: FontWeight.bold),
                                ),
                              ),
                              SizedBox(
                                height: 140,
                                child: ListView.separated(
                                  scrollDirection: Axis.horizontal,
                                  padding: const EdgeInsets.symmetric(horizontal: 16),
                                  itemCount: _artists.length,
                                  separatorBuilder: (_, __) => const SizedBox(width: 14),
                                  itemBuilder: (_, idx) {
                                    final ar = _artists[idx];
                                    return SizedBox(
                                      width: 96,
                                      child: InkWell(
                                        borderRadius: BorderRadius.circular(12),
                                        onTap: () => _openArtist(ar),
                                        child: Column(
                                          children: [
                                            ClipOval(
                                              child: Image.network(
                                                widget.client.coverArtUrl(ar.coverArtId, size: 200),
                                                width: 84,
                                                height: 84,
                                                fit: BoxFit.cover,
                                                errorBuilder: (_, __, ___) => Container(
                                                  width: 84,
                                                  height: 84,
                                                  color: Theme.of(context).cardColor,
                                                  child: const Icon(Icons.person_rounded, size: 38),
                                                ),
                                              ),
                                            ),
                                            const SizedBox(height: 6),
                                            Text(
                                              ar.name,
                                              maxLines: 1,
                                              overflow: TextOverflow.ellipsis,
                                              textAlign: TextAlign.center,
                                              style: const TextStyle(fontWeight: FontWeight.w700, fontSize: 13),
                                            ),
                                            Text(
                                              '${ar.albumCount} 张专辑',
                                              maxLines: 1,
                                              overflow: TextOverflow.ellipsis,
                                              style: Theme.of(context).textTheme.bodySmall,
                                            ),
                                          ],
                                        ),
                                      ),
                                    );
                                  },
                                ),
                              ),
                              const SizedBox(height: 12),
                            ],
                            if ((_tab == 'all' || _tab == 'albums') && _albums.isNotEmpty) ...[
                              Padding(
                                padding: const EdgeInsets.fromLTRB(16, 4, 16, 8),
                                child: Text(
                                  '匹配专辑 (${_albums.length})',
                                  style: Theme.of(context)
                                      .textTheme
                                      .titleMedium
                                      ?.copyWith(fontWeight: FontWeight.bold),
                                ),
                              ),
                              SizedBox(
                                height: 168,
                                child: ListView.separated(
                                  scrollDirection: Axis.horizontal,
                                  padding: const EdgeInsets.symmetric(horizontal: 16),
                                  itemCount: _albums.length,
                                  separatorBuilder: (_, __) => const SizedBox(width: 12),
                                  itemBuilder: (_, idx) {
                                    final al = _albums[idx];
                                    return SizedBox(
                                      width: 120,
                                      child: InkWell(
                                        borderRadius: BorderRadius.circular(12),
                                        onTap: () => _openAlbum(al),
                                        child: Column(
                                          crossAxisAlignment: CrossAxisAlignment.start,
                                          children: [
                                            ClipRRect(
                                              borderRadius: BorderRadius.circular(10),
                                              child: Image.network(
                                                widget.client.coverArtUrl(al.coverArtId, size: 240),
                                                width: 120,
                                                height: 120,
                                                fit: BoxFit.cover,
                                                errorBuilder: (_, __, ___) => Container(
                                                  width: 120,
                                                  height: 120,
                                                  color: Theme.of(context).cardColor,
                                                  child: const Icon(Icons.album_rounded, size: 40),
                                                ),
                                              ),
                                            ),
                                            const SizedBox(height: 6),
                                            Text(
                                              al.name,
                                              maxLines: 1,
                                              overflow: TextOverflow.ellipsis,
                                              style: const TextStyle(fontWeight: FontWeight.w700, fontSize: 13),
                                            ),
                                            Text(
                                              al.artist,
                                              maxLines: 1,
                                              overflow: TextOverflow.ellipsis,
                                              style: Theme.of(context).textTheme.bodySmall,
                                            ),
                                          ],
                                        ),
                                      ),
                                    );
                                  },
                                ),
                              ),
                              const SizedBox(height: 12),
                            ],
                            if ((_tab == 'all' || _tab == 'songs') && _songs.isNotEmpty) ...[
                              Padding(
                                padding: const EdgeInsets.fromLTRB(16, 4, 16, 4),
                                child: Text(
                                  '匹配歌曲 (${_songs.length})',
                                  style: Theme.of(context)
                                      .textTheme
                                      .titleMedium
                                      ?.copyWith(fontWeight: FontWeight.bold),
                                ),
                              ),
                              for (var idx = 0; idx < _songs.length; idx++)
                                TrackListTile(
                                  track: _songs[idx],
                                  client: widget.client,
                                  handler: widget.handler,
                                  offlineCache: widget.offlineCache,
                                  config: widget.config,
                                  onTap: () {
                                    _saveHistory(_activeQuery);
                                    widget.handler.playTracks(_songs, idx);
                                  },
                                ),
                            ],
                          ],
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

  Future<void> _createPlaylistDialog() async {
    final ctrl = TextEditingController();
    final name = await showDialog<String>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('新建播放列表'),
        content: TextField(
          controller: ctrl,
          autofocus: true,
          decoration: const InputDecoration(
            labelText: '歌单名称',
            hintText: '例如：深夜循环',
          ),
          onSubmitted: (v) => Navigator.of(ctx).pop(v.trim()),
        ),
        actions: [
          TextButton(onPressed: () => Navigator.of(ctx).pop(), child: const Text('取消')),
          FilledButton(
            onPressed: () => Navigator.of(ctx).pop(ctrl.text.trim()),
            child: const Text('创建'),
          ),
        ],
      ),
    );
    ctrl.dispose();
    if (name == null || name.isEmpty) return;
    try {
      await widget.client.createPlaylist(name);
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text('已创建歌单「$name」')));
        await _load();
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text('创建失败: $e')));
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    if (_loading) return const Center(child: CircularProgressIndicator());
    return Stack(
      children: [
        _playlists.isEmpty
            ? Center(
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    const Text('暂无播放列表'),
                    const SizedBox(height: 12),
                    FilledButton.icon(
                      onPressed: _createPlaylistDialog,
                      icon: const Icon(Icons.add_rounded),
                      label: const Text('新建播放列表'),
                    ),
                  ],
                ),
              )
            : RefreshIndicator(
                onRefresh: _load,
                child: ListView.builder(
                  padding: const EdgeInsets.fromLTRB(0, 8, 0, 80),
                  itemCount: _playlists.length,
                  itemBuilder: (_, idx) {
                    final pl = _playlists[idx];
                    return ListTile(
                      leading: Container(
                        width: 48,
                        height: 48,
                        decoration: BoxDecoration(
                          color: Theme.of(context).colorScheme.primary.withValues(alpha: 0.14),
                          borderRadius: BorderRadius.circular(10),
                        ),
                        child: Icon(Icons.queue_music_rounded,
                            color: Theme.of(context).colorScheme.primary),
                      ),
                      title: Text(pl.name, style: const TextStyle(fontWeight: FontWeight.w700)),
                      subtitle: Text('${pl.songCount} 首曲目'),
                      trailing: IconButton(
                        icon: const Icon(Icons.play_circle_fill_rounded),
                        color: Theme.of(context).colorScheme.primary,
                        tooltip: '立即播放歌单',
                        onPressed: () async {
                          final (_, tracks) = await widget.client.getPlaylist(pl.id);
                          if (tracks.isNotEmpty) {
                            widget.handler.playTracks(tracks, 0);
                          }
                        },
                      ),
                      onTap: () async {
                        final changed = await Navigator.of(context).push<bool>(MaterialPageRoute(
                          builder: (_) => PlaylistDetailScreen(
                            playlistId: pl.id,
                            playlistName: pl.name,
                            client: widget.client,
                            handler: widget.handler,
                            offlineCache: widget.offlineCache,
                            config: widget.config,
                          ),
                        ));
                        if (changed == true && mounted) _load();
                      },
                    );
                  },
                ),
              ),
        if (_playlists.isNotEmpty)
          Positioned(
            right: 16,
            bottom: 16,
            child: FloatingActionButton.extended(
              onPressed: _createPlaylistDialog,
              icon: const Icon(Icons.add_rounded),
              label: const Text('新建歌单'),
            ),
          ),
      ],
    );
  }
}

class PlaylistDetailScreen extends StatefulWidget {
  final String playlistId;
  final String playlistName;
  final SubsonicClient client;
  final OpenMusicAudioHandler handler;
  final OfflineCacheService offlineCache;
  final AppConfig config;

  const PlaylistDetailScreen({
    super.key,
    required this.playlistId,
    required this.playlistName,
    required this.client,
    required this.handler,
    required this.offlineCache,
    required this.config,
  });

  @override
  State<PlaylistDetailScreen> createState() => _PlaylistDetailScreenState();
}

class _PlaylistDetailScreenState extends State<PlaylistDetailScreen> {
  PlaylistModel? _playlist;
  List<TrackModel> _tracks = [];
  bool _loading = true;
  String _filterQuery = '';
  final TextEditingController _filterCtrl = TextEditingController();

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _filterCtrl.dispose();
    super.dispose();
  }

  bool _mutated = false;

  Future<void> _load() async {
    try {
      final (pl, trs) = await widget.client.getPlaylist(widget.playlistId);
      if (mounted) {
        setState(() {
          _playlist = pl;
          _tracks = trs;
        });
      }
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  Future<void> _renamePlaylist() async {
    final ctrl = TextEditingController(text: _playlist?.name ?? widget.playlistName);
    final nextName = await showDialog<String>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('重命名歌单'),
        content: TextField(
          controller: ctrl,
          autofocus: true,
          decoration: const InputDecoration(labelText: '新名称'),
          onSubmitted: (v) => Navigator.of(ctx).pop(v.trim()),
        ),
        actions: [
          TextButton(onPressed: () => Navigator.of(ctx).pop(), child: const Text('取消')),
          FilledButton(
            onPressed: () => Navigator.of(ctx).pop(ctrl.text.trim()),
            child: const Text('保存'),
          ),
        ],
      ),
    );
    ctrl.dispose();
    if (nextName == null || nextName.isEmpty) return;
    try {
      await widget.client.updatePlaylist(widget.playlistId, name: nextName);
      _mutated = true;
      await _load();
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(const SnackBar(content: Text('已更新歌单名称')));
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text('更新失败: $e')));
      }
    }
  }

  Future<void> _deletePlaylist() async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('删除歌单'),
        content: Text('确定要删除「${_playlist?.name ?? widget.playlistName}」吗？不会删除本地音频文件。'),
        actions: [
          TextButton(onPressed: () => Navigator.of(ctx).pop(false), child: const Text('取消')),
          FilledButton(
            onPressed: () => Navigator.of(ctx).pop(true),
            child: const Text('确认删除'),
          ),
        ],
      ),
    );
    if (ok != true) return;
    try {
      await widget.client.deletePlaylist(widget.playlistId);
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(const SnackBar(content: Text('已删除歌单')));
        Navigator.of(context).pop(true);
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text('删除失败: $e')));
      }
    }
  }

  Future<void> _removeTrack(TrackModel track) async {
    final origIdx = _tracks.indexWhere((t) => t.id == track.id);
    if (origIdx < 0) return;
    try {
      await widget.client.updatePlaylist(widget.playlistId, songIndexToRemove: origIdx);
      _mutated = true;
      if (mounted) {
        setState(() => _tracks.removeAt(origIdx));
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text('已从歌单移出「${track.title}」')));
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text('移出失败: $e')));
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final kw = _filterQuery.trim().toLowerCase();
    final filtered = kw.isEmpty
        ? _tracks
        : _tracks
            .where((t) =>
                t.title.toLowerCase().contains(kw) ||
                t.artist.toLowerCase().contains(kw) ||
                t.album.toLowerCase().contains(kw))
            .toList();
    final coverId = _tracks.isNotEmpty ? _tracks.first.coverArtId : '';

    return PopScope(
      canPop: false,
      onPopInvokedWithResult: (didPop, _) {
        if (!didPop) Navigator.of(context).pop(_mutated);
      },
      child: Scaffold(
      body: _loading
          ? const Center(child: CircularProgressIndicator())
          : Container(
              decoration: BoxDecoration(
                gradient: AppleMusicTheme.ambientHeaderGradient(context),
              ),
              child: CustomScrollView(
                slivers: [
                  SliverAppBar(
                    pinned: true,
                    expandedHeight: 240,
                    actions: [
                      PopupMenuButton<String>(
                        tooltip: '管理歌单',
                        onSelected: (val) {
                          if (val == 'rename') _renamePlaylist();
                          if (val == 'delete') _deletePlaylist();
                        },
                        itemBuilder: (_) => const [
                          PopupMenuItem(value: 'rename', child: Text('重命名歌单')),
                          PopupMenuItem(value: 'delete', child: Text('删除歌单')),
                        ],
                      ),
                    ],
                    flexibleSpace: FlexibleSpaceBar(
                      title: Text(
                        _playlist?.name ?? widget.playlistName,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                      ),
                      background: coverId.isEmpty
                          ? Container(
                              decoration: BoxDecoration(
                                gradient: AppleMusicTheme.ambientHeaderGradient(context),
                              ),
                              child: const Center(
                                  child: Icon(Icons.queue_music_rounded, size: 84)),
                            )
                          : Stack(
                              fit: StackFit.expand,
                              children: [
                                Image.network(
                                  widget.client.coverArtUrl(coverId, size: 600),
                                  fit: BoxFit.cover,
                                  errorBuilder: (_, __, ___) => Container(
                                    color: Theme.of(context).cardColor,
                                    child: const Icon(Icons.queue_music_rounded, size: 84),
                                  ),
                                ),
                                DecoratedBox(
                                  decoration: BoxDecoration(
                                    gradient: LinearGradient(
                                      begin: Alignment.topCenter,
                                      end: Alignment.bottomCenter,
                                      colors: [
                                        Colors.black.withValues(alpha: 0.18),
                                        Theme.of(context)
                                            .scaffoldBackgroundColor
                                            .withValues(alpha: 0.92),
                                      ],
                                    ),
                                  ),
                                ),
                              ],
                            ),
                    ),
                  ),
                  SliverToBoxAdapter(
                    child: Padding(
                      padding: const EdgeInsets.fromLTRB(16, 12, 16, 8),
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text(
                            '播放列表 · ${_tracks.length} 首曲目',
                            style: Theme.of(context).textTheme.bodyMedium?.copyWith(
                                  color: Theme.of(context)
                                      .colorScheme
                                      .onSurface
                                      .withValues(alpha: 0.72),
                                ),
                          ),
                          const SizedBox(height: 12),
                          Row(
                            children: [
                              Expanded(
                                child: FilledButton.icon(
                                  onPressed: filtered.isEmpty
                                      ? null
                                      : () => widget.handler.playTracks(filtered, 0),
                                  icon: const Icon(Icons.play_arrow_rounded),
                                  label: const Text('播放全部'),
                                ),
                              ),
                              const SizedBox(width: 10),
                              Expanded(
                                child: OutlinedButton.icon(
                                  onPressed: filtered.isEmpty
                                      ? null
                                      : () {
                                          if (!widget.handler.shuffleNotifier.value) {
                                            widget.handler.toggleShuffle();
                                          }
                                          widget.handler.playTracks(filtered, 0);
                                        },
                                  icon: const Icon(Icons.shuffle_rounded),
                                  label: const Text('随机播放'),
                                ),
                              ),
                            ],
                          ),
                          const SizedBox(height: 12),
                          TextField(
                            controller: _filterCtrl,
                            decoration: InputDecoration(
                              hintText: '在歌单内筛选歌曲 / 艺人 / 专辑…',
                              prefixIcon: const Icon(Icons.search_rounded, size: 20),
                              suffixIcon: _filterQuery.isNotEmpty
                                  ? IconButton(
                                      icon: const Icon(Icons.close_rounded, size: 18),
                                      onPressed: () {
                                        _filterCtrl.clear();
                                        setState(() => _filterQuery = '');
                                      },
                                    )
                                  : null,
                              isDense: true,
                              border: OutlineInputBorder(
                                borderRadius: BorderRadius.circular(12),
                              ),
                            ),
                            onChanged: (v) => setState(() => _filterQuery = v),
                          ),
                        ],
                      ),
                    ),
                  ),
                  SliverList(
                    delegate: SliverChildBuilderDelegate(
                      (context, idx) {
                        final track = filtered[idx];
                        return Dismissible(
                          key: ValueKey('pl_${widget.playlistId}_${track.id}_$idx'),
                          direction: DismissDirection.endToStart,
                          background: Container(
                            color: Theme.of(context).colorScheme.error,
                            alignment: Alignment.centerRight,
                            padding: const EdgeInsets.only(right: 20),
                            child: const Icon(Icons.delete_outline_rounded, color: Colors.white),
                          ),
                          onDismissed: (_) => _removeTrack(track),
                          child: TrackListTile(
                            track: track,
                            client: widget.client,
                            handler: widget.handler,
                            offlineCache: widget.offlineCache,
                            config: widget.config,
                            onTap: () => widget.handler.playTracks(filtered, idx),
                          ),
                        );
                      },
                      childCount: filtered.length,
                    ),
                  ),
                  const SliverToBoxAdapter(child: SizedBox(height: 24)),
                ],
              ),
            ),
      ),
    );
  }
}

class TrackListTile extends StatefulWidget {
  final TrackModel track;
  final SubsonicClient client;
  final OpenMusicAudioHandler? handler;
  final OfflineCacheService offlineCache;
  final AppConfig config;
  final VoidCallback onTap;

  const TrackListTile({
    super.key,
    required this.track,
    required this.client,
    this.handler,
    required this.offlineCache,
    required this.config,
    required this.onTap,
  });

  @override
  State<TrackListTile> createState() => _TrackListTileState();
}

class _TrackListTileState extends State<TrackListTile> {
  bool _downloading = false;
  late bool _starred;

  @override
  void initState() {
    super.initState();
    _starred = widget.track.starred;
    widget.handler?.currentTrackNotifier.addListener(_onCurrentTrackChanged);
  }

  @override
  void didUpdateWidget(covariant TrackListTile oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.track.id != widget.track.id ||
        oldWidget.track.starred != widget.track.starred) {
      _starred = widget.track.starred;
    }
    if (oldWidget.handler != widget.handler) {
      oldWidget.handler?.currentTrackNotifier.removeListener(_onCurrentTrackChanged);
      widget.handler?.currentTrackNotifier.addListener(_onCurrentTrackChanged);
    }
  }

  @override
  void dispose() {
    widget.handler?.currentTrackNotifier.removeListener(_onCurrentTrackChanged);
    super.dispose();
  }

  void _onCurrentTrackChanged() {
    final cur = widget.handler?.currentTrackNotifier.value;
    if (mounted && cur != null && cur.id == widget.track.id && cur.starred != _starred) {
      setState(() => _starred = cur.starred);
    }
  }

  Future<void> _toggleStar() async {
    final next = !_starred;
    setState(() => _starred = next);
    try {
      if (next) {
        await widget.client.star(widget.track.id);
      } else {
        await widget.client.unstar(widget.track.id);
      }
      widget.handler?.updateStarred(widget.track.id, next);
    } catch (_) {
      if (mounted) setState(() => _starred = !next);
    }
  }

  Future<void> _toggleCache() async {
    if (_downloading) return;
    final messenger = ScaffoldMessenger.of(context);
    final cached = widget.offlineCache.isCached(widget.track.id);
    if (cached) {
      await widget.offlineCache.removeTrack(widget.track.id);
      if (mounted) {
        setState(() {});
        messenger.showSnackBar(const SnackBar(content: Text('已移除离线缓存')));
      }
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
      if (mounted) {
        messenger.showSnackBar(SnackBar(content: Text('已离线缓存「${widget.track.title}」')));
      }
    } catch (e) {
      if (mounted) {
        messenger.showSnackBar(SnackBar(content: Text('缓存失败: $e')));
      }
    } finally {
      if (mounted) setState(() => _downloading = false);
    }
  }

  void _openTrackActionSheet(BuildContext context) {
    final cached = widget.offlineCache.isCached(widget.track.id);
    final handler = widget.handler;
    final messenger = ScaffoldMessenger.of(context);
    showModalBottomSheet(
      context: context,
      useSafeArea: true,
      builder: (sheetCtx) => SafeArea(
        child: SingleChildScrollView(
          child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            ListTile(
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
              title: Text(
                widget.track.title,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(fontWeight: FontWeight.w700),
              ),
              subtitle: Text(
                '${widget.track.artist} · ${widget.track.album}',
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
              ),
            ),
            const Divider(height: 1),
            ListTile(
              leading: const Icon(Icons.play_arrow_rounded),
              title: const Text('立即播放'),
              onTap: () {
                Navigator.of(sheetCtx).pop();
                widget.onTap();
              },
            ),
            if (handler != null) ...[
              ListTile(
                leading: const Icon(Icons.playlist_play_rounded),
                title: const Text('下一首播放'),
                onTap: () {
                  Navigator.of(sheetCtx).pop();
                  handler.playNext(widget.track);
                  messenger.showSnackBar(
                    SnackBar(content: Text('已将「${widget.track.title}」插队到下一首')),
                  );
                },
              ),
              ListTile(
                leading: const Icon(Icons.queue_music_rounded),
                title: const Text('加入待播队列'),
                onTap: () {
                  Navigator.of(sheetCtx).pop();
                  handler.addToQueue(widget.track);
                  messenger.showSnackBar(
                    SnackBar(content: Text('已将「${widget.track.title}」加入待播队列')),
                  );
                },
              ),
            ],
            if (widget.track.albumId.isNotEmpty && handler != null)
              ListTile(
                leading: const Icon(Icons.album_rounded),
                title: const Text('前往专辑'),
                onTap: () {
                  Navigator.of(sheetCtx).pop();
                  Navigator.of(context).push(
                    MaterialPageRoute(
                      builder: (_) => AlbumDetailScreen(
                        albumId: widget.track.albumId,
                        client: widget.client,
                        handler: handler,
                        offlineCache: widget.offlineCache,
                        config: widget.config,
                      ),
                    ),
                  );
                },
              ),
            ListTile(
              leading: Icon(
                _starred ? Icons.favorite_rounded : Icons.favorite_border_rounded,
              ),
              title: Text(_starred ? '取消收藏' : '收藏歌曲'),
              onTap: () {
                Navigator.of(sheetCtx).pop();
                _toggleStar();
              },
            ),
            ListTile(
              leading: Icon(
                cached ? Icons.delete_outline_rounded : Icons.download_rounded,
              ),
              title: Text(cached ? '移除离线缓存' : '缓存离线播放'),
              onTap: () {
                Navigator.of(sheetCtx).pop();
                _toggleCache();
              },
            ),
            const SizedBox(height: 8),
          ],
        ),
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final cached = widget.offlineCache.isCached(widget.track.id);
    final accent = Theme.of(context).colorScheme.primary;
    final handler = widget.handler;

    Widget buildTitle(bool isPlaying) => Text(
          widget.track.title,
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
          style: TextStyle(
            fontWeight: FontWeight.w600,
            color: isPlaying ? accent : null,
          ),
        );

    return ListTile(
      onTap: widget.onTap,
      onLongPress: () => _openTrackActionSheet(context),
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
      title: handler == null
          ? buildTitle(false)
          : ValueListenableBuilder<TrackModel?>(
              valueListenable: handler.currentTrackNotifier,
              builder: (_, cur, __) => buildTitle(cur?.id == widget.track.id),
            ),
      subtitle: Text(
        '${widget.track.artist} · ${widget.track.album}',
        maxLines: 1,
        overflow: TextOverflow.ellipsis,
      ),
      trailing: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          IconButton(
            icon: Icon(
              _starred ? Icons.favorite_rounded : Icons.favorite_border_rounded,
              color: _starred ? accent : null,
              size: 20,
            ),
            onPressed: _toggleStar,
          ),
          IconButton(
            icon: _downloading
                ? const SizedBox(
                    width: 18,
                    height: 18,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  )
                : Icon(
                    cached ? Icons.download_done_rounded : Icons.download_rounded,
                    color: cached ? accent : null,
                    size: 20,
                  ),
            tooltip: cached ? '移除离线缓存' : '缓存离线播放',
            onPressed: _downloading ? null : _toggleCache,
          ),
          IconButton(
            icon: const Icon(Icons.more_horiz_rounded, size: 20),
            tooltip: '更多操作',
            onPressed: () => _openTrackActionSheet(context),
          ),
        ],
      ),
    );
  }
}
