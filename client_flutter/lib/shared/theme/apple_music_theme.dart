import 'package:flutter/material.dart';

class AppleMusicTheme {
  static const Color appleAccent = Color(0xFFFA2D48);
  static const Color spotifyAccent = Color(0xFF1DB954);

  // Spotify-inspired deep canvas + Apple crisp surface hierarchy
  static const Color darkBg = Color(0xFF121214);
  static const Color darkSurface = Color(0xFF18181C);
  static const Color darkCard = Color(0xFF232329);
  static const Color lightBg = Color(0xFFF6F6F8);
  static const Color lightSurface = Color(0xFFFFFFFF);

  static Color accentFor(String style) =>
      style == 'spotify' ? spotifyAccent : appleAccent;

  static LinearGradient ambientHeaderGradient(BuildContext context) {
    final primary = Theme.of(context).colorScheme.primary;
    final isDark = Theme.of(context).brightness == Brightness.dark;
    return LinearGradient(
      begin: Alignment.topCenter,
      end: Alignment.bottomCenter,
      colors: [
        primary.withValues(alpha: isDark ? 0.30 : 0.16),
        primary.withValues(alpha: isDark ? 0.08 : 0.04),
        Colors.transparent,
      ],
      stops: const [0.0, 0.45, 1.0],
    );
  }

  static ThemeData dark({String accentStyle = 'apple'}) {
    final accent = accentFor(accentStyle);
    return ThemeData(
      useMaterial3: true,
      brightness: Brightness.dark,
      colorScheme: ColorScheme.dark(
        primary: accent,
        secondary: accent,
        surface: darkSurface,
        onPrimary: Colors.white,
        onSurface: const Color(0xFFF5F5F7),
      ),
      scaffoldBackgroundColor: darkBg,
      cardColor: darkCard,
      appBarTheme: const AppBarTheme(
        backgroundColor: Colors.transparent,
        foregroundColor: Color(0xFFF5F5F7),
        elevation: 0,
        scrolledUnderElevation: 0,
        centerTitle: false,
      ),
      navigationBarTheme: NavigationBarThemeData(
        backgroundColor: darkSurface.withValues(alpha: 0.96),
        indicatorColor: accent.withValues(alpha: 0.18),
      ),
      sliderTheme: SliderThemeData(
        activeTrackColor: accent,
        thumbColor: Colors.white,
        trackHeight: 3.5,
      ),
      chipTheme: const ChipThemeData(
        shape: StadiumBorder(),
        selectedColor: Color(0xFFF5F5F7),
        backgroundColor: darkCard,
        labelStyle: TextStyle(fontWeight: FontWeight.w600, fontSize: 13),
      ),
    );
  }

  static ThemeData light({String accentStyle = 'apple'}) {
    final accent = accentFor(accentStyle);
    return ThemeData(
      useMaterial3: true,
      brightness: Brightness.light,
      colorScheme: ColorScheme.light(
        primary: accent,
        secondary: accent,
        surface: lightSurface,
        onPrimary: Colors.white,
        onSurface: const Color(0xFF1C1C1E),
      ),
      scaffoldBackgroundColor: lightBg,
      cardColor: lightSurface,
      appBarTheme: const AppBarTheme(
        backgroundColor: Colors.transparent,
        foregroundColor: Color(0xFF1C1C1E),
        elevation: 0,
        scrolledUnderElevation: 0,
        centerTitle: false,
      ),
      navigationBarTheme: NavigationBarThemeData(
        backgroundColor: lightSurface,
        indicatorColor: accent.withValues(alpha: 0.14),
      ),
      sliderTheme: SliderThemeData(
        activeTrackColor: accent,
        thumbColor: accent,
        trackHeight: 3.5,
      ),
      chipTheme: const ChipThemeData(
        shape: StadiumBorder(),
        labelStyle: TextStyle(fontWeight: FontWeight.w600, fontSize: 13),
      ),
    );
  }
}
