import 'package:flutter/foundation.dart';
import 'package:shared_preferences/shared_preferences.dart';

class ServerCredentials {
  final String serverUrl;
  final String username;
  final String password;

  const ServerCredentials({
    required this.serverUrl,
    required this.username,
    required this.password,
  });

  bool get isValid => serverUrl.isNotEmpty && username.isNotEmpty && password.isNotEmpty;
}

class AppConfig extends ChangeNotifier {
  static const _kServerUrl = 'openmusic_server_url';
  static const _kUsername = 'openmusic_username';
  static const _kPassword = 'openmusic_password';
  static const _kQuality = 'openmusic_stream_quality';
  static const _kDownloadQuality = 'openmusic_download_quality';
  static const _kDarkMode = 'openmusic_dark_mode';
  static const _kAccentStyle = 'openmusic_accent_style';
  static const _kCacheQuotaMB = 'openmusic_cache_quota_mb';

  ServerCredentials _credentials = const ServerCredentials(
    serverUrl: '',
    username: '',
    password: '',
  );
  String _streamQuality = 'raw'; // raw | mp3-320 | mp3-192 | opus-128
  String _downloadQuality = 'raw'; // raw | mp3-320 | mp3-192 | opus-128
  bool _darkMode = true;
  String _accentStyle = 'apple'; // apple | spotify
  int _cacheQuotaMB = 500;

  ServerCredentials get credentials => _credentials;
  String get streamQuality => _streamQuality;
  String get downloadQuality => _downloadQuality;
  bool get darkMode => _darkMode;
  String get accentStyle => _accentStyle;
  int get cacheQuotaMB => _cacheQuotaMB;

  Future<void> load() async {
    final prefs = await SharedPreferences.getInstance();
    _credentials = ServerCredentials(
      serverUrl: (prefs.getString(_kServerUrl) ?? '').trim(),
      username: (prefs.getString(_kUsername) ?? '').trim(),
      password: prefs.getString(_kPassword) ?? '',
    );
    _streamQuality = prefs.getString(_kQuality) ?? 'raw';
    _downloadQuality = prefs.getString(_kDownloadQuality) ?? _streamQuality;
    _darkMode = prefs.getBool(_kDarkMode) ?? true;
    _accentStyle = prefs.getString(_kAccentStyle) ?? 'apple';
    _cacheQuotaMB = prefs.getInt(_kCacheQuotaMB) ?? 500;
    notifyListeners();
  }

  Future<void> saveCredentials(ServerCredentials creds) async {
    final prefs = await SharedPreferences.getInstance();
    final normalized = creds.serverUrl.trim().replaceAll(RegExp(r'/+$'), '');
    await prefs.setString(_kServerUrl, normalized);
    await prefs.setString(_kUsername, creds.username.trim());
    await prefs.setString(_kPassword, creds.password);
    _credentials = ServerCredentials(
      serverUrl: normalized,
      username: creds.username.trim(),
      password: creds.password,
    );
    notifyListeners();
  }

  Future<void> clearCredentials() async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.remove(_kServerUrl);
    await prefs.remove(_kUsername);
    await prefs.remove(_kPassword);
    _credentials = const ServerCredentials(serverUrl: '', username: '', password: '');
    notifyListeners();
  }

  Future<void> setStreamQuality(String q) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(_kQuality, q);
    _streamQuality = q;
    notifyListeners();
  }

  Future<void> setDownloadQuality(String q) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(_kDownloadQuality, q);
    _downloadQuality = q;
    notifyListeners();
  }

  Future<void> setDarkMode(bool dark) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setBool(_kDarkMode, dark);
    _darkMode = dark;
    notifyListeners();
  }

  Future<void> setAccentStyle(String style) async {
    final clean = style == 'spotify' ? 'spotify' : 'apple';
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(_kAccentStyle, clean);
    _accentStyle = clean;
    notifyListeners();
  }

  Future<void> setCacheQuotaMB(int mb) async {
    final clean = mb.clamp(50, 10240);
    final prefs = await SharedPreferences.getInstance();
    await prefs.setInt(_kCacheQuotaMB, clean);
    _cacheQuotaMB = clean;
    notifyListeners();
  }
}
