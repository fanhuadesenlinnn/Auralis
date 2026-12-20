import 'dart:ui';

import 'package:audio_service/audio_service.dart';
import 'package:flutter/material.dart';

import 'core/config/app_config.dart';
import 'core/network/subsonic_client.dart';
import 'core/storage/offline_cache_service.dart';
import 'features/auth/login_screen.dart';
import 'features/library/library_screens.dart';
import 'features/player/audio_handler.dart';
import 'features/player/player_widgets.dart';
import 'features/settings/settings_screen.dart';
import 'shared/theme/apple_music_theme.dart';

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  final config = AppConfig();
  await config.load();

  final offlineCache = OfflineCacheService();
  await offlineCache.refreshIndex();

  final audioHandler = await AudioService.init(
    builder: () => OpenMusicAudioHandler(
      config: config,
      offlineCache: offlineCache,
    ),
    config: const AudioServiceConfig(
      androidNotificationChannelId: 'dev.openmusic.channel.audio',
      androidNotificationChannelName: 'Auralis Playback',
      androidNotificationOngoing: true,
    ),
  );

  runApp(OpenMusicApp(
    config: config,
    offlineCache: offlineCache,
    audioHandler: audioHandler,
  ));
}

class OpenMusicApp extends StatefulWidget {
  final AppConfig config;
  final OfflineCacheService offlineCache;
  final OpenMusicAudioHandler audioHandler;

  const OpenMusicApp({
    super.key,
    required this.config,
    required this.offlineCache,
    required this.audioHandler,
  });

  @override
  State<OpenMusicApp> createState() => _OpenMusicAppState();
}

class _OpenMusicAppState extends State<OpenMusicApp> {
  @override
  Widget build(BuildContext context) {
    return AnimatedBuilder(
      animation: widget.config,
      builder: (context, _) {
        return MaterialApp(
          title: 'Auralis',
          debugShowCheckedModeBanner: false,
          theme: AppleMusicTheme.light(accentStyle: widget.config.accentStyle),
          darkTheme: AppleMusicTheme.dark(accentStyle: widget.config.accentStyle),
          themeMode: widget.config.darkMode ? ThemeMode.dark : ThemeMode.light,
          home: widget.config.credentials.isValid
              ? MainShell(
                  config: widget.config,
                  offlineCache: widget.offlineCache,
                  audioHandler: widget.audioHandler,
                )
              : LoginScreen(
                  config: widget.config,
                  onConnected: () => setState(() {}),
                ),
        );
      },
    );
  }
}

class MainShell extends StatefulWidget {
  final AppConfig config;
  final OfflineCacheService offlineCache;
  final OpenMusicAudioHandler audioHandler;

  const MainShell({
    super.key,
    required this.config,
    required this.offlineCache,
    required this.audioHandler,
  });

  @override
  State<MainShell> createState() => _MainShellState();
}

class _MainShellState extends State<MainShell> {
  int _tabIndex = 0;
  late SubsonicClient _client;

  @override
  void initState() {
    super.initState();
    _client = SubsonicClient(widget.config.credentials);
    widget.audioHandler.attachClient(_client);
  }

  @override
  Widget build(BuildContext context) {
    final pages = [
      LibraryHomeScreen(
        client: _client,
        handler: widget.audioHandler,
        offlineCache: widget.offlineCache,
        config: widget.config,
      ),
      PlaylistsScreen(
        client: _client,
        handler: widget.audioHandler,
        offlineCache: widget.offlineCache,
        config: widget.config,
      ),
      SearchScreen(
        client: _client,
        handler: widget.audioHandler,
        offlineCache: widget.offlineCache,
        config: widget.config,
      ),
    ];

    const titles = ['现在就听', '播放列表', '搜索'];
    final surface = Theme.of(context).colorScheme.surface;

    return Scaffold(
      extendBody: true,
      appBar: AppBar(
        title: Text(titles[_tabIndex]),
        actions: [
          Padding(
            padding: const EdgeInsets.only(right: 8),
            child: IconButton(
              tooltip: '设置与音源',
              icon: CircleAvatar(
                radius: 15,
                backgroundColor: Theme.of(context).colorScheme.primary.withValues(alpha: 0.16),
                child: Icon(
                  Icons.person_rounded,
                  size: 18,
                  color: Theme.of(context).colorScheme.primary,
                ),
              ),
              onPressed: () {
                Navigator.of(context).push(
                  MaterialPageRoute(
                    builder: (_) => Scaffold(
                      appBar: AppBar(title: const Text('音源与设置')),
                      body: SettingsScreen(
                        config: widget.config,
                        client: _client,
                        offlineCache: widget.offlineCache,
                        onQualityChanged: () => widget.audioHandler.reloadCurrentQuality(),
                        onLogout: () {
                          Navigator.of(context).popUntil((route) => route.isFirst);
                        },
                      ),
                    ),
                  ),
                );
              },
            ),
          ),
        ],
      ),
      body: Stack(
        children: [
          Positioned.fill(
            child: ValueListenableBuilder(
              valueListenable: widget.audioHandler.currentTrackNotifier,
              builder: (context, currentTrack, child) {
                final bottomInset = MediaQuery.of(context).padding.bottom;
                final clearance = bottomInset + (currentTrack != null ? 148.0 : 84.0);
                return Padding(
                  padding: EdgeInsets.only(bottom: clearance),
                  child: child,
                );
              },
              child: pages[_tabIndex],
            ),
          ),
          Positioned(
            left: 0,
            right: 0,
            bottom: 0,
            child: ClipRect(
              child: BackdropFilter(
                filter: ImageFilter.blur(sigmaX: 22, sigmaY: 22),
                child: Container(
                  decoration: BoxDecoration(
                    color: surface.withValues(alpha: 0.78),
                    border: Border(
                      top: BorderSide(
                        color: Theme.of(context).dividerColor.withValues(alpha: 0.2),
                      ),
                    ),
                  ),
                  child: Column(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      const SizedBox(height: 6),
                      MiniPlayerBar(handler: widget.audioHandler, client: _client),
                      NavigationBar(
                        backgroundColor: Colors.transparent,
                        elevation: 0,
                        selectedIndex: _tabIndex,
                        onDestinationSelected: (idx) => setState(() => _tabIndex = idx),
                        destinations: const [
                          NavigationDestination(icon: Icon(Icons.home_rounded), label: '首页'),
                          NavigationDestination(icon: Icon(Icons.queue_music_rounded), label: '歌单'),
                          NavigationDestination(icon: Icon(Icons.search_rounded), label: '搜索'),
                        ],
                      ),
                    ],
                  ),
                ),
              ),
            ),
          ),
        ],
      ),
    );
  }
}
