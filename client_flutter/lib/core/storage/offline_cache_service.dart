import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:http/http.dart' as http;
import 'package:path_provider/path_provider.dart';

import '../models/media_models.dart';
import '../network/subsonic_client.dart';

class OfflineCacheService extends ChangeNotifier {
  static const _metaFileName = '.cache_meta.json';
  final Map<String, String> _cachedPaths = {};
  final Map<String, String> _cachedQualities = {};
  int _totalBytes = 0;

  int get cachedCount => _cachedPaths.length;
  int get totalBytes => _totalBytes;

  bool isCached(String trackId) => _cachedPaths.containsKey(trackId);
  String? localPathFor(String trackId) => _cachedPaths[trackId];
  String cachedQualityFor(String trackId) => _cachedQualities[trackId] ?? 'raw';

  static const Map<String, int> _qualityRank = {
    'opus-128': 1,
    'mp3-192': 2,
    'mp3-320': 3,
    'raw': 4,
    'original': 4,
  };

  bool willUseCache(String trackId, String requestedQuality) {
    if (!isCached(trackId)) return false;
    final cachedRank = _qualityRank[cachedQualityFor(trackId)] ?? 4;
    final reqRank = _qualityRank[requestedQuality] ?? 4;
    return cachedRank >= reqRank;
  }

  static String extForQuality(String quality, String fallbackSuffix) {
    switch (quality) {
      case 'mp3-320':
      case 'mp3-192':
        return 'mp3';
      case 'opus-128':
        return 'ogg';
      default:
        return fallbackSuffix.isNotEmpty ? fallbackSuffix : 'audio';
    }
  }

  static int estimateDownloadBytes(TrackModel track, String quality) {
    final kbps = switch (quality) {
      'mp3-320' => 320,
      'mp3-192' => 192,
      'opus-128' => 128,
      _ => 0,
    };
    if (kbps > 0 && track.durationSec > 0) {
      return ((track.durationSec * kbps * 1000) / 8 * 1.15).ceil();
    }
    return track.size;
  }

  Future<Directory> _cacheDir() async {
    final base = await getApplicationDocumentsDirectory();
    final dir = Directory('${base.path}/openmusic_offline');
    if (!await dir.exists()) {
      await dir.create(recursive: true);
    }
    return dir;
  }

  Future<void> _saveMeta(Directory dir) async {
    try {
      final f = File('${dir.path}/$_metaFileName');
      await f.writeAsString(jsonEncode(_cachedQualities));
    } catch (_) {
      // ignore metadata write errors
    }
  }

  Future<void> refreshIndex() async {
    _cachedPaths.clear();
    _cachedQualities.clear();
    _totalBytes = 0;
    final dir = await _cacheDir();
    final metaFile = File('${dir.path}/$_metaFileName');
    if (await metaFile.exists()) {
      try {
        final raw = jsonDecode(await metaFile.readAsString());
        if (raw is Map) {
          for (final entry in raw.entries) {
            _cachedQualities[entry.key.toString()] = entry.value.toString();
          }
        }
      } catch (_) {
        // ignore corrupted meta
      }
    }
    await for (final entity in dir.list()) {
      if (entity is File) {
        final name = entity.uri.pathSegments.last;
        if (name == _metaFileName) continue;
        final dot = name.lastIndexOf('.');
        final trackId = dot > 0 ? name.substring(0, dot) : name;
        _cachedPaths[trackId] = entity.path;
        _totalBytes += await entity.length();
      }
    }
    _cachedQualities.removeWhere((k, _) => !_cachedPaths.containsKey(k));
    notifyListeners();
  }

  Future<File> downloadTrack({
    required SubsonicClient client,
    required TrackModel track,
    required String quality,
    required int quotaMB,
  }) async {
    final quotaBytes = quotaMB * 1024 * 1024;
    final estimatedBytes = estimateDownloadBytes(track, quality);
    if (_totalBytes + estimatedBytes > quotaBytes) {
      throw StateError('超出离线缓存配额 ($quotaMB MB)，请先清理部分缓存');
    }

    final url = client.streamUrl(track.id, quality: quality);
    final dir = await _cacheDir();
    final prevPath = _cachedPaths[track.id];
    final ext = extForQuality(quality, track.suffix);
    final file = File('${dir.path}/${track.id}.$ext');

    final httpClient = http.Client();
    IOSink? sink;
    try {
      final req = http.Request('GET', Uri.parse(url));
      final res = await httpClient
          .send(req)
          .timeout(const Duration(seconds: 30));
      if (res.statusCode < 200 || res.statusCode >= 300) {
        throw HttpException('下载失败: HTTP ${res.statusCode}');
      }

      sink = file.openWrite();
      var written = 0;
      await for (final chunk in res.stream.timeout(const Duration(seconds: 30))) {
        written += chunk.length;
        if (_totalBytes + written > quotaBytes) {
          throw StateError('超出离线缓存配额 ($quotaMB MB)，请先清理部分缓存');
        }
        sink.add(chunk);
      }
      await sink.flush();
      await sink.close();
      sink = null;
    } catch (_) {
      await sink?.close();
      if (await file.exists()) {
        await file.delete();
      }
      rethrow;
    } finally {
      httpClient.close();
    }

    if (prevPath != null && prevPath != file.path) {
      final oldFile = File(prevPath);
      if (await oldFile.exists()) {
        await oldFile.delete();
      }
    }
    _cachedQualities[track.id] = quality;
    await _saveMeta(dir);
    await refreshIndex();
    return file;
  }

  Future<void> removeTrack(String trackId) async {
    final path = _cachedPaths[trackId];
    if (path != null) {
      final f = File(path);
      if (await f.exists()) {
        await f.delete();
      }
    }
    _cachedQualities.remove(trackId);
    final dir = await _cacheDir();
    await _saveMeta(dir);
    await refreshIndex();
  }

  Future<void> clearAll() async {
    final dir = await _cacheDir();
    if (await dir.exists()) {
      await dir.delete(recursive: true);
    }
    _cachedQualities.clear();
    await refreshIndex();
  }
}
