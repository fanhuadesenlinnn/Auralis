import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:http/http.dart' as http;
import 'package:path_provider/path_provider.dart';

import '../models/media_models.dart';
import '../network/subsonic_client.dart';

class OfflineCacheService extends ChangeNotifier {
  final Map<String, String> _cachedPaths = {};
  int _totalBytes = 0;

  int get cachedCount => _cachedPaths.length;
  int get totalBytes => _totalBytes;

  bool isCached(String trackId) => _cachedPaths.containsKey(trackId);
  String? localPathFor(String trackId) => _cachedPaths[trackId];

  Future<Directory> _cacheDir() async {
    final base = await getApplicationDocumentsDirectory();
    final dir = Directory('${base.path}/openmusic_offline');
    if (!await dir.exists()) {
      await dir.create(recursive: true);
    }
    return dir;
  }

  Future<void> refreshIndex() async {
    _cachedPaths.clear();
    _totalBytes = 0;
    final dir = await _cacheDir();
    await for (final entity in dir.list()) {
      if (entity is File) {
        final name = entity.uri.pathSegments.last;
        final dot = name.lastIndexOf('.');
        final trackId = dot > 0 ? name.substring(0, dot) : name;
        _cachedPaths[trackId] = entity.path;
        _totalBytes += await entity.length();
      }
    }
    notifyListeners();
  }

  Future<File> downloadTrack({
    required SubsonicClient client,
    required TrackModel track,
    required String quality,
    required int quotaMB,
  }) async {
    final quotaBytes = quotaMB * 1024 * 1024;
    if (_totalBytes + track.size > quotaBytes) {
      throw StateError('超出离线缓存配额 ($quotaMB MB)，请先清理部分缓存');
    }

    final url = client.streamUrl(track.id, quality: quality);
    final dir = await _cacheDir();
    final ext = track.suffix.isNotEmpty ? track.suffix : 'audio';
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
    await refreshIndex();
  }

  Future<void> clearAll() async {
    final dir = await _cacheDir();
    if (await dir.exists()) {
      await dir.delete(recursive: true);
    }
    await refreshIndex();
  }
}
