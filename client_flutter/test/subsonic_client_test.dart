import 'package:flutter_test/flutter_test.dart';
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
  });
}
