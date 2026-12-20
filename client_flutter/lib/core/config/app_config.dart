import 'package:flutter/material.dart';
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
  static const _kDarkMode = 'openmusic_dark_mode';
  static const _kThemeMode = 'openmusic_theme_mode';
  static const _kAccentStyle = 'openmusic_accent_style';
  static const _kCacheQuotaMB = 'openmusic_cache_quota_mb';

  ServerCredentials _credentials = const ServerCredentials(
    serverUrl: '',
    username: '',
    password: '',
  );
  String _streamQuality = 'raw'; // raw | mp3-320 | mp3-192 | opus-128
  ThemeMode _themeMode = ThemeMode.system;
  String _accentStyle = 'crimson'; // crimson | emerald
  int _cacheQuotaMB = 500;

  ServerCredentials get credentials => _credentials;
  String get streamQuality => _streamQuality;
  ThemeMode get themeMode => _themeMode;
  bool get darkMode => _themeMode == ThemeMode.dark;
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
    final savedThemeMode = prefs.getString(_kThemeMode);
    if (savedThemeMode == 'dark') {
      _themeMode = ThemeMode.dark;
    } else if (savedThemeMode == 'light') {
      _themeMode = ThemeMode.light;
    } else if (savedThemeMode == 'system') {
      _themeMode = ThemeMode.system;
    } else if (prefs.containsKey(_kDarkMode)) {
      _themeMode = (prefs.getBool(_kDarkMode) ?? true) ? ThemeMode.dark : ThemeMode.light;
    } else {
      _themeMode = ThemeMode.system;
    }
    _accentStyle = prefs.getString(_kAccentStyle) ?? 'crimson';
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

  Future<void> setThemeMode(ThemeMode mode) async {
    final prefs = await SharedPreferences.getInstance();
    final raw = mode == ThemeMode.dark
        ? 'dark'
        : mode == ThemeMode.light
            ? 'light'
            : 'system';
    await prefs.setString(_kThemeMode, raw);
    if (mode != ThemeMode.system) {
      await prefs.setBool(_kDarkMode, mode == ThemeMode.dark);
    }
    _themeMode = mode;
    notifyListeners();
  }

  Future<void> setDarkMode(bool dark) =>
      setThemeMode(dark ? ThemeMode.dark : ThemeMode.light);

  Future<void> setAccentStyle(String style) async {
    final clean = style == 'emerald' ? 'emerald' : 'crimson';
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
