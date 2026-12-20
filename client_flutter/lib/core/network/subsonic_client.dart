import 'dart:convert';
import 'dart:math';

import 'package:crypto/crypto.dart';
import 'package:http/http.dart' as http;

import '../config/app_config.dart';
import '../models/media_models.dart';

class SubsonicException implements Exception {
  final int code;
  final String message;

  SubsonicException(this.code, this.message);

  @override
  String toString() => 'SubsonicException($code): $message';
}

/// OpenSubsonic 1.16.1 client using Token + Salt MD5 authentication.
class SubsonicClient {
  final ServerCredentials credentials;
  final http.Client _http;
  final String clientName;
  final String apiVersion;

  SubsonicClient(
    this.credentials, {
    http.Client? httpClient,
    this.clientName = 'Auralis',
    this.apiVersion = '1.16.1',
  }) : _http = httpClient ?? http.Client();

  static String generateSalt([int length = 12]) {
    const chars = 'abcdefghijklmnopqrstuvwxyz0123456789';
    final rand = Random.secure();
    return List.generate(length, (_) => chars[rand.nextInt(chars.length)]).join();
  }

  static String computeToken(String password, String salt) {
    return md5.convert(utf8.encode('$password$salt')).toString();
  }

  Map<String, String> buildAuthParams([String? fixedSalt]) {
    final salt = fixedSalt ?? generateSalt();
    final token = computeToken(credentials.password, salt);
    return {
      'u': credentials.username,
      't': token,
      's': salt,
      'v': apiVersion,
      'c': clientName,
      'f': 'json',
    };
  }

  Uri buildUri(String endpoint, [Map<String, String>? extra]) {
    final base = credentials.serverUrl.replaceAll(RegExp(r'/+$'), '');
    final params = <String, String>{
      ...buildAuthParams(),
      ...?extra,
    };
    return Uri.parse('$base/rest/$endpoint.view').replace(queryParameters: params);
  }

  String coverArtUrl(String id, {int size = 400}) {
    return buildUri('getCoverArt', {'id': id, 'size': '$size'}).toString();
  }

  String streamUrl(String trackId, {String quality = 'raw'}) {
    final extra = <String, String>{'id': trackId};
    if (quality != 'raw' && quality != 'original') {
      final parts = quality.split('-');
      if (parts.isNotEmpty && parts[0].isNotEmpty) {
        extra['format'] = parts[0];
      }
      if (parts.length > 1 && parts[1].isNotEmpty) {
        extra['maxBitRate'] = parts[1];
      }
    }
    return buildUri('stream', extra).toString();
  }

  String downloadUrl(String trackId, {String quality = 'raw'}) {
    final extra = <String, String>{'id': trackId};
    if (quality != 'raw' && quality != 'original') {
      final parts = quality.split('-');
      if (parts.isNotEmpty && parts[0].isNotEmpty) {
        extra['format'] = parts[0];
      }
      if (parts.length > 1 && parts[1].isNotEmpty) {
        extra['maxBitRate'] = parts[1];
      }
    }
    return buildUri('download', extra).toString();
  }

  Future<Map<String, dynamic>> _call(String endpoint, [Map<String, String>? extra]) async {
    final uri = buildUri(endpoint, extra);
    final res = await _http.get(uri).timeout(const Duration(seconds: 20));
    if (res.statusCode < 200 || res.statusCode >= 300) {
      throw SubsonicException(res.statusCode, 'HTTP ${res.statusCode}');
    }
    final decoded = jsonDecode(res.body) as Map<String, dynamic>;
    final root = decoded['subsonic-response'] as Map<String, dynamic>?;
    if (root == null) {
      throw SubsonicException(-1, 'Invalid OpenSubsonic response');
    }
    if (root['status'] != 'ok') {
      final err = root['error'] as Map<String, dynamic>?;
      throw SubsonicException(
        (err?['code'] as num?)?.toInt() ?? 0,
        (err?['message'] ?? 'Unknown server error').toString(),
      );
    }
    return root;
  }

  Future<bool> ping() async {
    await _call('ping');
    return true;
  }

  Future<List<AlbumModel>> getAlbumList2({
    String type = 'newest',
    int size = 40,
    int offset = 0,
  }) async {
    final data = await _call('getAlbumList2', {
      'type': type,
      'size': '$size',
      'offset': '$offset',
    });
    final list = (data['albumList2']?['album'] as List?) ?? const [];
    return list
        .whereType<Map<String, dynamic>>()
        .map(AlbumModel.fromSubsonic)
        .toList();
  }

  Future<(AlbumModel, List<TrackModel>)> getAlbum(String id) async {
    final data = await _call('getAlbum', {'id': id});
    final al = (data['album'] as Map<String, dynamic>?) ?? const {};
    final songs = (al['song'] as List?) ?? const [];
    return (
      AlbumModel.fromSubsonic(al),
      songs.whereType<Map<String, dynamic>>().map(TrackModel.fromSubsonic).toList(),
    );
  }

  Future<List<ArtistModel>> getArtists() async {
    final data = await _call('getArtists');
    final indices = (data['artists']?['index'] as List?) ?? const [];
    final out = <ArtistModel>[];
    for (final idx in indices) {
      if (idx is Map<String, dynamic>) {
        final list = (idx['artist'] as List?) ?? const [];
        for (final item in list) {
          if (item is Map<String, dynamic>) {
            out.add(ArtistModel.fromSubsonic(item));
          }
        }
      }
    }
    return out;
  }

  Future<(ArtistModel, List<AlbumModel>)> getArtist(String id) async {
    final data = await _call('getArtist', {'id': id});
    final ar = (data['artist'] as Map<String, dynamic>?) ?? const {};
    final albums = (ar['album'] as List?) ?? const [];
    return (
      ArtistModel.fromSubsonic(ar),
      albums.whereType<Map<String, dynamic>>().map(AlbumModel.fromSubsonic).toList(),
    );
  }

  Future<(List<ArtistModel>, List<AlbumModel>, List<TrackModel>)> search3(
    String query, {
    int artistCount = 12,
    int albumCount = 20,
    int songCount = 50,
  }) async {
    final data = await _call('search3', {
      'query': query,
      'artistCount': '$artistCount',
      'albumCount': '$albumCount',
      'songCount': '$songCount',
    });
    final sr = (data['searchResult3'] as Map<String, dynamic>?) ?? const {};
    final artists = ((sr['artist'] as List?) ?? const [])
        .whereType<Map<String, dynamic>>()
        .map(ArtistModel.fromSubsonic)
        .toList();
    final albums = ((sr['album'] as List?) ?? const [])
        .whereType<Map<String, dynamic>>()
        .map(AlbumModel.fromSubsonic)
        .toList();
    final songs = ((sr['song'] as List?) ?? const [])
        .whereType<Map<String, dynamic>>()
        .map(TrackModel.fromSubsonic)
        .toList();
    return (artists, albums, songs);
  }

  Future<List<TrackModel>> getStarred2() async {
    final data = await _call('getStarred2');
    final songs = (data['starred2']?['song'] as List?) ?? const [];
    return songs
        .whereType<Map<String, dynamic>>()
        .map(TrackModel.fromSubsonic)
        .toList();
  }

  Future<void> star(String trackId) async {
    await _call('star', {'id': trackId});
  }

  Future<void> unstar(String trackId) async {
    await _call('unstar', {'id': trackId});
  }

  Future<void> scrobble(String trackId) async {
    await _call('scrobble', {'id': trackId, 'submission': 'true'});
  }

  Future<List<PlaylistModel>> getPlaylists() async {
    final data = await _call('getPlaylists');
    final list = (data['playlists']?['playlist'] as List?) ?? const [];
    return list
        .whereType<Map<String, dynamic>>()
        .map(PlaylistModel.fromSubsonic)
        .toList();
  }

  Future<(PlaylistModel, List<TrackModel>)> getPlaylist(String id) async {
    final data = await _call('getPlaylist', {'id': id});
    final pl = (data['playlist'] as Map<String, dynamic>?) ?? const {};
    final entries = (pl['entry'] as List?) ?? const [];
    return (
      PlaylistModel.fromSubsonic(pl),
      entries.whereType<Map<String, dynamic>>().map(TrackModel.fromSubsonic).toList(),
    );
  }

  Future<PlaylistModel> createPlaylist(String name) async {
    final data = await _call('createPlaylist', {'name': name.trim()});
    final pl = (data['playlist'] as Map<String, dynamic>?) ?? const {};
    return PlaylistModel.fromSubsonic(pl);
  }

  Future<void> updatePlaylist(
    String id, {
    String? name,
    String? comment,
    String? songIdToAdd,
    int? songIndexToRemove,
  }) async {
    final params = <String, String>{'playlistId': id};
    if (name != null) params['name'] = name.trim();
    if (comment != null) params['comment'] = comment.trim();
    if (songIdToAdd != null) params['songIdToAdd'] = songIdToAdd;
    if (songIndexToRemove != null) {
      params['songIndexToRemove'] = songIndexToRemove.toString();
    }
    await _call('updatePlaylist', params);
  }

  Future<void> deletePlaylist(String id) async {
    await _call('deletePlaylist', {'id': id});
  }

  Future<LyricsData> getLyricsBySongId(String songId) async {
    final data = await _call('getLyricsBySongId', {'id': songId});
    final list = (data['lyricsList']?['structuredLyrics'] as List?) ?? const [];
    if (list.isEmpty || list.first is! Map<String, dynamic>) {
      return const LyricsData(synced: false, lines: []);
    }
    final first = list.first as Map<String, dynamic>;
    final synced = first['synced'] == true;
    final rawLines = (first['line'] as List?) ?? const [];
    final lines = <LyricLine>[];
    final buf = StringBuffer();
    for (final item in rawLines) {
      if (item is Map<String, dynamic>) {
        final text = (item['value'] ?? '').toString();
        final start = (item['start'] is num) ? (item['start'] as num).toInt() : 0;
        lines.add(LyricLine(timeMs: start, text: text));
        buf.writeln(text);
      }
    }
    return LyricsData(synced: synced, lines: lines, raw: buf.toString().trim());
  }

  Future<void> startScan() async {
    await _call('startScan');
  }
}
