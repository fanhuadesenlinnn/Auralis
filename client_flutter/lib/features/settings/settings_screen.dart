import 'package:flutter/material.dart';

import '../../core/config/app_config.dart';
import '../../core/network/subsonic_client.dart';
import '../../core/storage/offline_cache_service.dart';

class SettingsScreen extends StatelessWidget {
  final AppConfig config;
  final SubsonicClient client;
  final OfflineCacheService offlineCache;
  final VoidCallback onLogout;
  final Future<void> Function()? onQualityChanged;

  const SettingsScreen({
    super.key,
    required this.config,
    required this.client,
    required this.offlineCache,
    required this.onLogout,
    this.onQualityChanged,
  });

  static const _qualityItems = [
    DropdownMenuItem(value: 'raw', child: Text('无损直出 (~30MB/首)')),
    DropdownMenuItem(value: 'mp3-320', child: Text('MP3 320k (~9MB/首)')),
    DropdownMenuItem(value: 'mp3-192', child: Text('MP3 192k (~5.5MB/首)')),
    DropdownMenuItem(value: 'opus-128', child: Text('Opus 128k (~3.5MB/首)')),
  ];

  static const _quotaOptions = [100, 250, 500, 1024, 2048, 5120];

  @override
  Widget build(BuildContext context) {
    return AnimatedBuilder(
      animation: Listenable.merge([config, offlineCache]),
      builder: (context, _) {
        final usedBytesMB = offlineCache.totalBytes / (1024 * 1024);
        final usedMB = usedBytesMB.toStringAsFixed(1);
        final quotaValue = _quotaOptions.contains(config.cacheQuotaMB)
            ? config.cacheQuotaMB
            : 500;
        final quotaRatio = config.cacheQuotaMB > 0
            ? (usedBytesMB / config.cacheQuotaMB).clamp(0.0, 1.0)
            : 0.0;
        final quotaPct = (quotaRatio * 100).round();
        final meterColor = quotaRatio >= 0.9
            ? Theme.of(context).colorScheme.error
            : quotaRatio >= 0.72
                ? Colors.amber.shade700
                : Theme.of(context).colorScheme.primary;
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
                  Padding(
                    padding: const EdgeInsets.fromLTRB(16, 4, 16, 12),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        const Text('外观模式', style: TextStyle(fontSize: 15, fontWeight: FontWeight.w600)),
                        const SizedBox(height: 8),
                        SizedBox(
                          width: double.infinity,
                          child: SegmentedButton<ThemeMode>(
                            segments: const [
                              ButtonSegment(
                                value: ThemeMode.system,
                                label: Text('跟随系统'),
                                icon: Icon(Icons.brightness_auto_rounded, size: 16),
                              ),
                              ButtonSegment(
                                value: ThemeMode.dark,
                                label: Text('深色'),
                                icon: Icon(Icons.dark_mode_rounded, size: 16),
                              ),
                              ButtonSegment(
                                value: ThemeMode.light,
                                label: Text('浅色'),
                                icon: Icon(Icons.light_mode_rounded, size: 16),
                              ),
                            ],
                            selected: {config.themeMode},
                            onSelectionChanged: (selection) {
                              if (selection.isNotEmpty) {
                                config.setThemeMode(selection.first);
                              }
                            },
                          ),
                        ),
                      ],
                    ),
                  ),
                  ListTile(
                    title: const Text('全局音质偏好'),
                    subtitle: const Text('本地媒体目录、在线音源与离线缓存统一生效；切换后当前播放立即重载'),
                    trailing: DropdownButton<String>(
                      value: config.streamQuality,
                      underline: const SizedBox.shrink(),
                      items: _qualityItems,
                      onChanged: (v) async {
                        if (v == null) return;
                        await config.setStreamQuality(v);
                        await onQualityChanged?.call();
                        if (context.mounted) {
                          ScaffoldMessenger.of(context).showSnackBar(
                            const SnackBar(content: Text('全局音质偏好已更新并立即生效')),
                          );
                        }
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
                    leading: const Icon(Icons.storage_rounded),
                    title: const Text('离线缓存配额上限'),
                    subtitle: const Text('超出配额前将提示清理部分缓存'),
                    trailing: DropdownButton<int>(
                      value: quotaValue,
                      underline: const SizedBox.shrink(),
                      items: _quotaOptions
                          .map(
                            (mb) => DropdownMenuItem(
                              value: mb,
                              child: Text(mb >= 1024 ? '${mb ~/ 1024} GB' : '$mb MB'),
                            ),
                          )
                          .toList(),
                      onChanged: (v) {
                        if (v != null) config.setCacheQuotaMB(v);
                      },
                    ),
                  ),
                  ListTile(
                    leading: const Icon(Icons.offline_pin_rounded),
                    title: const Text('离线缓存管理'),
                    subtitle: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        const SizedBox(height: 4),
                        Text(
                          '已缓存 ${offlineCache.cachedCount} 首 · 已用 $usedMB MB / 配额 ${config.cacheQuotaMB} MB ($quotaPct%)',
                        ),
                        const SizedBox(height: 8),
                        ClipRRect(
                          borderRadius: BorderRadius.circular(999),
                          child: LinearProgressIndicator(
                            value: quotaRatio,
                            minHeight: 6,
                            color: meterColor,
                            backgroundColor:
                                Theme.of(context).colorScheme.onSurface.withValues(alpha: 0.1),
                          ),
                        ),
                      ],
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
