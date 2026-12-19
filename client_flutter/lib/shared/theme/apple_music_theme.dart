import 'package:flutter/material.dart';

class AppleMusicTheme {
  static const Color accent = Color(0xFFFA2D48);
  static const Color darkBg = Color(0xFF0C0C0E);
  static const Color darkSurface = Color(0xFF17171B);
  static const Color darkCard = Color(0xFF222228);
  static const Color lightBg = Color(0xFFF6F6F8);
  static const Color lightSurface = Color(0xFFFFFFFF);

  static ThemeData dark() {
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
        backgroundColor: darkBg,
        foregroundColor: Color(0xFFF5F5F7),
        elevation: 0,
        centerTitle: false,
      ),
      navigationBarTheme: NavigationBarThemeData(
        backgroundColor: darkSurface.withOpacity(0.95),
        indicatorColor: accent.withOpacity(0.18),
      ),
      sliderTheme: const SliderThemeData(
        activeTrackColor: accent,
        thumbColor: Colors.white,
      ),
    );
  }

  static ThemeData light() {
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
        backgroundColor: lightBg,
        foregroundColor: Color(0xFF1C1C1E),
        elevation: 0,
        centerTitle: false,
      ),
      navigationBarTheme: NavigationBarThemeData(
        backgroundColor: lightSurface,
        indicatorColor: accent.withOpacity(0.14),
      ),
      sliderTheme: const SliderThemeData(
        activeTrackColor: accent,
        thumbColor: accent,
      ),
    );
  }
}
