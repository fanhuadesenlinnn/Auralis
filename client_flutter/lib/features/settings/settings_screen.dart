import 'package:flutter/material.dart';

import '../../core/config/app_config.dart';
import '../../core/network/subsonic_client.dart';
import '../../core/storage/offline_cache_service.dart';

class SettingsScreen extends StatelessWidget {
  final AppConfig config;
  final SubsonicClient client;
  final OfflineCacheService offlineCache;
  final VoidCallback onLogout;

  const SettingsScreen({
    super.key,
    required this.config,
    required this.client,
    required this.offlineCache,
    required this.onLogout,
  });

  @override
  Widget build(BuildContext context) {
    return AnimatedBuilder(
      animation: Listenable.merge([config, offlineCache]),
      builder: (context, _) {
        final usedMB = (offlineCache.totalBytes / (1024 * 1024)).toStringAsFixed(1);
        return ListView(
          padding: const EdgeInsets.all(16),
          children: [
            Card(
              child: ListTile(
                leading: const Icon(Icons.dns_rounded),
                title: Text(config.credentials.serverUrl),
                subtitle: Text('当前用户：${config.credentials.username}'),
                trailing: TextButton(
                  onPressed: () async {
                    await config.clearCredentials();
                    onLogout();
                  },
                  child: const Text('切换服务器'),
                ),
              ),
            ),
            const SizedBox(height: 12),
            Card(
              child: Column(
                children: [
                  ListTile(
                    title: const Text('视觉强调色'),
                    subtitle: const Text('Apple Music 绯红 / Spotify 翡翠绿'),
                    trailing: DropdownButton<String>(
                      value: config.accentStyle,
                      underline: const SizedBox.shrink(),
                      items: const [
                        DropdownMenuItem(value: 'apple', child: Text('Apple 绯红')),
                        DropdownMenuItem(value: 'spotify', child: Text('Spotify 翡翠绿')),
                      ],
                      onChanged: (v) {
                        if (v != null) config.setAccentStyle(v);
                      },
                    ),
                  ),
                  SwitchListTile(
                    title: const Text('深色外观'),
                    value: config.darkMode,
                    onChanged: config.setDarkMode,
                  ),
                  ListTile(
                    title: const Text('串流音质 / FFmpeg 转码'),
                    subtitle: const Text('移动网络建议选择 Opus 128 kbps 节省流量'),
                    trailing: DropdownButton<String>(
                      value: config.streamQuality,
                      underline: const SizedBox.shrink(),
                      items: const [
                        DropdownMenuItem(value: 'raw', child: Text('无损直出')),
                        DropdownMenuItem(value: 'mp3-320', child: Text('MP3 320k')),
                        DropdownMenuItem(value: 'mp3-192', child: Text('MP3 192k')),
                        DropdownMenuItem(value: 'opus-128', child: Text('Opus 128k')),
                      ],
                      onChanged: (v) {
                        if (v != null) config.setStreamQuality(v);
                      },
                    ),
                  ),
                ],
              ),
            ),
            const SizedBox(height: 12),
            Card(
              child: Column(
                children: [
                  ListTile(
                    leading: const Icon(Icons.offline_pin_rounded),
                    title: const Text('离线缓存管理'),
                    subtitle: Text(
                      '已缓存 ${offlineCache.cachedCount} 首 · 已用 $usedMB MB / 配额 ${config.cacheQuotaMB} MB',
                    ),
                    trailing: TextButton(
                      onPressed: () async {
                        await offlineCache.clearAll();
                        if (context.mounted) {
                          ScaffoldMessenger.of(context)
                              .showSnackBar(const SnackBar(content: Text('已清空全部离线缓存')));
                        }
                      },
                      child: const Text('清空'),
                    ),
                  ),
                  ListTile(
                    leading: const Icon(Icons.refresh_rounded),
                    title: const Text('触发服务端扫描曲库'),
                    onTap: () async {
                      try {
                        await client.startScan();
                        if (context.mounted) {
                          ScaffoldMessenger.of(context)
                              .showSnackBar(const SnackBar(content: Text('已触发服务端曲库扫描')));
                        }
                      } catch (e) {
                        if (context.mounted) {
                          ScaffoldMessenger.of(context)
                              .showSnackBar(SnackBar(content: Text('扫描失败: $e')));
                        }
                      }
                    },
                  ),
                ],
              ),
            ),
          ],
        );
      },
    );
  }
}
