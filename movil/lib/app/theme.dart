import 'package:flutter/material.dart';

/// Colores de Pásalo (los mismos de la versión de Windows, `web/app.css`).
@immutable
class PColors extends ThemeExtension<PColors> {
  const PColors({
    required this.bg,
    required this.bg2,
    required this.surface,
    required this.surface2,
    required this.line,
    required this.lineStrong,
    required this.ink,
    required this.ink2,
    required this.ink3,
    required this.blue,
    required this.blueText,
    required this.blueSoft,
    required this.coral,
    required this.coralText,
    required this.coralSoft,
    required this.ok,
    required this.okSoft,
    required this.warn,
    required this.warnSoft,
    required this.bad,
    required this.badSoft,
    required this.gradSend,
    required this.gradRecv,
    required this.shadow,
  });

  final Color bg, bg2, surface, surface2, line, lineStrong, ink, ink2, ink3;
  final Color blue, blueText, blueSoft, coral, coralText, coralSoft;
  final Color ok, okSoft, warn, warnSoft, bad, badSoft;
  final List<Color> gradSend, gradRecv;
  final Color shadow;

  static const light = PColors(
    bg: Color(0xFFF2F4FB),
    bg2: Color(0xFFE7EBF8),
    surface: Color(0xFFFFFFFF),
    surface2: Color(0xFFF7F8FD),
    line: Color(0xFFE1E5F2),
    lineStrong: Color(0xFFCBD2E8),
    ink: Color(0xFF121936),
    ink2: Color(0xFF4F5978),
    ink3: Color(0xFF6B7597), // un poco más oscuro que en Windows para leerse bien en el sol
    blue: Color(0xFF2F52E0),
    blueText: Color(0xFF2A4BD6),
    blueSoft: Color(0xFFE8EDFF),
    coral: Color(0xFFD6432B),
    coralText: Color(0xFFC23A22),
    coralSoft: Color(0xFFFFECE6),
    ok: Color(0xFF12805A),
    okSoft: Color(0xFFDFF4EA),
    warn: Color(0xFF9A5A08),
    warnSoft: Color(0xFFFFF1D6),
    bad: Color(0xFFBF3329),
    badSoft: Color(0xFFFDE8E5),
    gradSend: [Color(0xFF3B5EEF), Color(0xFF2438B8)],
    gradRecv: [Color(0xFFEA5C42), Color(0xFFC43A28)],
    shadow: Color(0xFF121936),
  );

  static const dark = PColors(
    bg: Color(0xFF0B1022),
    bg2: Color(0xFF1A2142),
    surface: Color(0xFF131A34),
    surface2: Color(0xFF19213F),
    line: Color(0xFF242D52),
    lineStrong: Color(0xFF364172),
    ink: Color(0xFFECEFFC),
    ink2: Color(0xFFA8B0CF),
    ink3: Color(0xFF8E98BA),
    blue: Color(0xFF4D6BF5),
    blueText: Color(0xFF9DB0FF),
    blueSoft: Color(0xFF1E2A5E),
    coral: Color(0xFFE1573E),
    coralText: Color(0xFFFF9A82),
    coralSoft: Color(0xFF3A1F2A),
    ok: Color(0xFF4CD29B),
    okSoft: Color(0xFF123A30),
    warn: Color(0xFFF1BB5D),
    warnSoft: Color(0xFF3A2C12),
    bad: Color(0xFFFF8D83),
    badSoft: Color(0xFF3D1C24),
    gradSend: [Color(0xFF3F5FE8), Color(0xFF1F2F9C)],
    gradRecv: [Color(0xFFDC563F), Color(0xFFA8301F)],
    shadow: Color(0xFF000000),
  );

  @override
  PColors copyWith() => this;

  @override
  PColors lerp(ThemeExtension<PColors>? other, double t) =>
      other is PColors ? (t < 0.5 ? this : other) : this;
}

extension PTheme on BuildContext {
  PColors get c => Theme.of(this).extension<PColors>()!;
}

const String kFont = 'PlusJakartaSans';

TextStyle ts(double size, FontWeight w, Color color, {double? height, double? letter}) =>
    TextStyle(
      fontFamily: kFont,
      fontSize: size,
      fontWeight: w,
      color: color,
      height: height,
      letterSpacing: letter,
    );

ThemeData buildTheme(Brightness b) {
  final c = b == Brightness.dark ? PColors.dark : PColors.light;
  final base = ThemeData(
    brightness: b,
    useMaterial3: true,
    fontFamily: kFont,
    scaffoldBackgroundColor: c.bg,
    colorScheme: ColorScheme.fromSeed(
      seedColor: c.blue,
      brightness: b,
    ).copyWith(
      primary: c.blue,
      onPrimary: Colors.white,
      surface: c.surface,
      onSurface: c.ink,
      error: c.bad,
    ),
    extensions: [c],
    splashFactory: InkRipple.splashFactory,
    textSelectionTheme: TextSelectionThemeData(
      cursorColor: c.blue,
      selectionColor: c.blue.withValues(alpha: 0.3),
    ),
    snackBarTheme: SnackBarThemeData(
      behavior: SnackBarBehavior.floating,
      backgroundColor: c.ink,
      contentTextStyle: ts(14.5, FontWeight.w600, c.bg),
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(16)),
    ),
    dividerColor: c.line,
  );
  return base;
}
