import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:openmusic_client/core/config/app_config.dart';
import 'package:openmusic_client/core/network/subsonic_client.dart';

void main() {
  group('SubsonicClient auth & URLs', () {
    const creds = ServerCredentials(
      serverUrl: 'https://music.example.com/',
      username: 'admin',
      password: 'secret',
    );
    final client = SubsonicClient(creds);

    test('computes standard OpenSubsonic MD5 token(password+salt)', () {
      // md5("secretsalt123")
      final token = SubsonicClient.computeToken('secret', 'salt123');
      expect(token, 'e08d7995f1a80df28c69f264efe0413b');
    });

    test('builds stream URL with transcoding format and maxBitRate', () {
      final url = client.streamUrl('trk_1', quality: 'opus-128');
      final uri = Uri.parse(url);
      expect(uri.host, 'music.example.com');
      expect(uri.path, '/rest/stream.view');
      expect(uri.queryParameters['id'], 'trk_1');
      expect(uri.queryParameters['format'], 'opus');
      expect(uri.queryParameters['maxBitRate'], '128');
      expect(uri.queryParameters['u'], 'admin');
      expect(uri.queryParameters['f'], 'json');
    });

    test('builds lossless stream URL without transcode params for raw quality', () {
      final url = client.streamUrl('trk_2', quality: 'raw');
      final uri = Uri.parse(url);
      expect(uri.queryParameters['id'], 'trk_2');
      expect(uri.queryParameters.containsKey('format'), isFalse);
      expect(uri.queryParameters.containsKey('maxBitRate'), isFalse);
    });

    test('search3 parses artists, albums, and songs from searchResult3', () async {
      final mockClient = MockClient((req) async {
        expect(req.url.path, '/rest/search3.view');
        expect(req.url.queryParameters['query'], 'jay');
        return http.Response(
          jsonEncode({
            'subsonic-response': {
              'status': 'ok',
              'searchResult3': {
                'artist': [
                  {'id': 'ar_1', 'name': 'Jay Chou', 'albumCount': 2, 'coverArt': 'ar_1'}
                ],
                'album': [
                  {
                    'id': 'al_1',
                    'name': 'Fantasy',
                    'artist': 'Jay Chou',
                    'artistId': 'ar_1',
                    'songCount': 10,
                    'coverArt': 'al_1',
                  }
                ],
                'song': [
                  {
                    'id': 'tr_1',
                    'title': 'Quiet',
                    'artist': 'Jay Chou',
                    'album': 'Fantasy',
                    'albumId': 'al_1',
                    'duration': 334,
                    'coverArt': 'tr_1',
                  }
                ],
              },
            },
          }),
          200,
        );
      });
      final testClient = SubsonicClient(creds, httpClient: mockClient);
      final (artists, albums, songs) = await testClient.search3('jay');
      expect(artists.length, 1);
      expect(artists.first.name, 'Jay Chou');
      expect(albums.length, 1);
      expect(albums.first.name, 'Fantasy');
      expect(songs.length, 1);
      expect(songs.first.title, 'Quiet');
    });
  });
}
