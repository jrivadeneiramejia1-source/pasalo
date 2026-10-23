import 'dart:math' as math;

import 'package:flutter/material.dart';
import 'package:lucide_icons_flutter/lucide_icons.dart';

import '../app/format.dart';
import '../app/theme.dart';

/// Logo: dos flechas (azul = enviar, coral = recibir), igual que `web/icon.svg`.
class PasaloLogo extends StatelessWidget {
  const PasaloLogo({super.key, this.size = 34});
  final double size;

  @override
  Widget build(BuildContext context) =>
      CustomPaint(size: Size.square(size), painter: _LogoPainter());
}

class _LogoPainter extends CustomPainter {
  @override
  void paint(Canvas canvas, Size size) {
    final s = size.width / 256;
    canvas.save();
    canvas.scale(s);
    final rect = RRect.fromRectAndRadius(
        const Rect.fromLTWH(8, 8, 240, 240), const Radius.circular(58));
    canvas.drawRRect(
      rect,
      Paint()
        ..shader = const LinearGradient(
          begin: Alignment.topLeft,
          end: Alignment.bottomRight,
          colors: [Color(0xFF4A6CFA), Color(0xFF2237B4)],
        ).createShader(const Rect.fromLTWH(8, 8, 240, 240)),
    );
    canvas.drawRRect(
      rect,
      Paint()
        ..shader = const RadialGradient(
          center: Alignment(-0.6, -0.8),
          radius: 0.9,
          colors: [Color(0x47FFFFFF), Color(0x00FFFFFF)],
        ).createShader(const Rect.fromLTWH(8, 8, 240, 240)),
    );
    final stroke = Paint()
      ..style = PaintingStyle.stroke
      ..strokeCap = StrokeCap.round
      ..strokeJoin = StrokeJoin.round
      ..strokeWidth = 24;
    canvas.drawPath(
      Path()
        ..moveTo(64, 92)
        ..lineTo(186, 92)
        ..moveTo(152, 58)
        ..lineTo(186, 92)
        ..lineTo(152, 126),
      stroke..color = Colors.white,
    );
    canvas.drawPath(
      Path()
        ..moveTo(192, 164)
        ..lineTo(70, 164)
        ..moveTo(104, 130)
        ..lineTo(70, 164)
        ..lineTo(104, 198),
      stroke..color = const Color(0xFFFF7A5C),
    );
    canvas.restore();
  }

  @override
  bool shouldRepaint(covariant CustomPainter old) => false;
}

class PCard extends StatelessWidget {
  const PCard({super.key, required this.child, this.padding = const EdgeInsets.all(18), this.borderColor, this.gradient});
  final Widget child;
  final EdgeInsets padding;
  final Color? borderColor;
  final Gradient? gradient;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    return Container(
      padding: padding,
      decoration: BoxDecoration(
        color: gradient == null ? c.surface : null,
        gradient: gradient,
        borderRadius: BorderRadius.circular(20),
        border: Border.all(color: borderColor ?? c.line),
        boxShadow: [
          BoxShadow(color: c.shadow.withValues(alpha: 0.06), blurRadius: 18, offset: const Offset(0, 6)),
          BoxShadow(color: c.shadow.withValues(alpha: 0.06), blurRadius: 2, offset: const Offset(0, 1)),
        ],
      ),
      child: child,
    );
  }
}

enum PBtn { primary, coral, ghost, quiet, danger }

/// Botón de Pásalo. Alto mínimo de 48 para que sea fácil de tocar.
class PButton extends StatelessWidget {
  const PButton({
    super.key,
    required this.label,
    required this.onPressed,
    this.kind = PBtn.primary,
    this.icon,
    this.small = false,
    this.expand = false,
  });

  final String label;
  final VoidCallback? onPressed;
  final PBtn kind;
  final IconData? icon;
  final bool small;
  final bool expand;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    Color bg, fg;
    BorderSide side = BorderSide.none;
    List<BoxShadow> shadow = const [];
    switch (kind) {
      case PBtn.primary:
        bg = c.blue;
        fg = Colors.white;
        shadow = [BoxShadow(color: c.blue.withValues(alpha: 0.45), blurRadius: 14, offset: const Offset(0, 6), spreadRadius: -6)];
      case PBtn.coral:
        bg = c.coral;
        fg = Colors.white;
        shadow = [BoxShadow(color: c.coral.withValues(alpha: 0.45), blurRadius: 14, offset: const Offset(0, 6), spreadRadius: -6)];
      case PBtn.ghost:
        bg = c.surface;
        fg = c.ink;
        side = BorderSide(color: c.lineStrong);
      case PBtn.quiet:
        bg = Colors.transparent;
        fg = c.ink2;
      case PBtn.danger:
        bg = Colors.transparent;
        fg = c.bad;
        side = BorderSide(color: c.bad.withValues(alpha: 0.4));
    }
    final h = small ? 44.0 : 50.0;
    final enabled = onPressed != null;
    final child = Row(
      mainAxisSize: expand ? MainAxisSize.max : MainAxisSize.min,
      mainAxisAlignment: MainAxisAlignment.center,
      children: [
        if (icon != null) ...[Icon(icon, size: small ? 18 : 20, color: fg), const SizedBox(width: 8)],
        Flexible(
          child: Text(label,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: ts(small ? 14 : 15, FontWeight.w700, fg)),
        ),
      ],
    );
    return Opacity(
      opacity: enabled ? 1 : 0.5,
      child: DecoratedBox(
        decoration: BoxDecoration(
          color: bg,
          borderRadius: BorderRadius.circular(small ? 12 : 14),
          border: side == BorderSide.none ? null : Border.fromBorderSide(side),
          boxShadow: enabled ? shadow : const [],
        ),
        child: Material(
          type: MaterialType.transparency,
          child: InkWell(
            borderRadius: BorderRadius.circular(small ? 12 : 14),
            onTap: onPressed,
            child: Container(
              constraints: BoxConstraints(minHeight: h, minWidth: 48),
              padding: EdgeInsets.symmetric(horizontal: small ? 14 : 18),
              alignment: Alignment.center,
              child: child,
            ),
          ),
        ),
      ),
    );
  }
}

/// Botón de ícono de 48 × 48.
class PIconButton extends StatelessWidget {
  const PIconButton({super.key, required this.icon, required this.onPressed, required this.tooltip, this.filled = false});
  final IconData icon;
  final VoidCallback? onPressed;
  final String tooltip;
  final bool filled;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    return Tooltip(
      message: tooltip,
      child: Semantics(
        button: true,
        label: tooltip,
        child: Material(
          color: filled ? c.surface : Colors.transparent,
          shape: RoundedRectangleBorder(
            borderRadius: BorderRadius.circular(14),
            side: filled ? BorderSide(color: c.line) : BorderSide.none,
          ),
          elevation: filled ? 1 : 0,
          shadowColor: c.shadow.withValues(alpha: 0.2),
          child: InkWell(
            borderRadius: BorderRadius.circular(14),
            onTap: onPressed,
            child: SizedBox(width: 48, height: 48, child: Icon(icon, size: 22, color: c.ink2)),
          ),
        ),
      ),
    );
  }
}

/// Barra de progreso; sin valor = va y viene (esperando).
class PProgress extends StatefulWidget {
  const PProgress({super.key, this.value, this.height = 12, this.coral = false, this.ok = false});
  final double? value;
  final double height;
  final bool coral;
  final bool ok;

  @override
  State<PProgress> createState() => _PProgressState();
}

class _PProgressState extends State<PProgress> with SingleTickerProviderStateMixin {
  late final AnimationController _ctl =
      AnimationController(vsync: this, duration: const Duration(milliseconds: 1300));

  @override
  void initState() {
    super.initState();
    if (widget.value == null) _ctl.repeat();
  }

  @override
  void didUpdateWidget(covariant PProgress old) {
    super.didUpdateWidget(old);
    if (widget.value == null && !_ctl.isAnimating) {
      _ctl.repeat();
    } else if (widget.value != null && _ctl.isAnimating) {
      _ctl.stop();
    }
  }

  @override
  void dispose() {
    _ctl.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    final List<Color> grad = widget.ok
        ? [c.ok, c.ok]
        : widget.coral
            ? [c.coral, const Color(0xFFF07A62)]
            : [c.blue, const Color(0xFF5F7CFF)];
    final track = widget.ok ? c.okSoft : c.bg2;
    return ClipRRect(
      borderRadius: BorderRadius.circular(999),
      child: Container(
        height: widget.height,
        color: track,
        child: LayoutBuilder(builder: (context, box) {
          final w = box.maxWidth;
          Widget bar(double width) => Container(
                width: width,
                decoration: BoxDecoration(
                  borderRadius: BorderRadius.circular(999),
                  gradient: LinearGradient(colors: grad),
                ),
              );
          if (widget.value != null) {
            return Align(
              alignment: Alignment.centerLeft,
              child: AnimatedContainer(
                duration: const Duration(milliseconds: 250),
                curve: Curves.linear,
                width: w * widget.value!.clamp(0.0, 1.0),
                height: widget.height,
                decoration: BoxDecoration(
                  borderRadius: BorderRadius.circular(999),
                  gradient: LinearGradient(colors: grad),
                ),
              ),
            );
          }
          return AnimatedBuilder(
            animation: _ctl,
            builder: (_, _) => Stack(children: [
              Positioned(left: -w * 0.3 + _ctl.value * w * 1.3, child: bar(w * 0.3)),
            ]),
          );
        }),
      ),
    );
  }
}

/// Radar: círculos que se expanden desde el centro (busca / espera).
class Radar extends StatefulWidget {
  const Radar({super.key, required this.icon, this.size = 132, this.coral = false, this.paused = false});
  final IconData icon;
  final double size;
  final bool coral;
  final bool paused;

  @override
  State<Radar> createState() => _RadarState();
}

class _RadarState extends State<Radar> with SingleTickerProviderStateMixin {
  late final AnimationController _ctl =
      AnimationController(vsync: this, duration: const Duration(milliseconds: 2800));

  @override
  void initState() {
    super.initState();
    if (!widget.paused) _ctl.repeat();
  }

  @override
  void didUpdateWidget(covariant Radar old) {
    super.didUpdateWidget(old);
    if (widget.paused && _ctl.isAnimating) {
      _ctl.stop();
    } else if (!widget.paused && !_ctl.isAnimating) {
      _ctl.repeat();
    }
  }

  @override
  void dispose() {
    _ctl.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    final ring = widget.coral ? c.coral : c.blue;
    final soft = widget.coral ? c.coralSoft : c.blueSoft;
    final fg = widget.coral ? c.coralText : c.blueText;
    final reduce = MediaQuery.of(context).disableAnimations;
    return SizedBox(
      width: widget.size,
      height: widget.size,
      child: Stack(
        alignment: Alignment.center,
        children: [
          if (!widget.paused && !reduce)
            AnimatedBuilder(
              animation: _ctl,
              builder: (_, _) => CustomPaint(
                size: Size.square(widget.size),
                painter: _RingsPainter(_ctl.value, ring),
              ),
            ),
          Container(
            width: widget.size * 0.44,
            height: widget.size * 0.44,
            decoration: BoxDecoration(color: soft, shape: BoxShape.circle),
            child: Icon(widget.icon, size: widget.size * 0.19, color: fg),
          ),
        ],
      ),
    );
  }
}

class _RingsPainter extends CustomPainter {
  _RingsPainter(this.t, this.color);
  final double t;
  final Color color;

  @override
  void paint(Canvas canvas, Size size) {
    for (var i = 0; i < 3; i++) {
      final p = (t + i / 3) % 1.0;
      final scale = 0.42 + 0.58 * Curves.easeOut.transform(p);
      final alpha = 0.55 * (1 - p);
      canvas.drawCircle(
        size.center(Offset.zero),
        size.width / 2 * scale,
        Paint()
          ..style = PaintingStyle.stroke
          ..strokeWidth = 2
          ..color = color.withValues(alpha: alpha),
      );
    }
  }

  @override
  bool shouldRepaint(covariant _RingsPainter old) => old.t != t || old.color != color;
}

/// Cuadro de color con el ícono del tipo de archivo.
class KindIcon extends StatelessWidget {
  const KindIcon({super.key, required this.kind, this.size = 44, this.coral = false});
  final FileKind kind;
  final double size;
  final bool coral;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    Color bg = c.blueSoft, fg = c.blueText;
    IconData icon = LucideIcons.file;
    switch (kind) {
      case FileKind.folder:
        bg = c.warnSoft;
        fg = c.warn;
        icon = LucideIcons.folder;
      case FileKind.image:
        icon = LucideIcons.fileImage;
      case FileKind.video:
        bg = c.coralSoft;
        fg = c.coralText;
        icon = LucideIcons.fileVideo;
      case FileKind.audio:
        bg = c.coralSoft;
        fg = c.coralText;
        icon = LucideIcons.fileAudio;
      case FileKind.sheet:
        bg = c.okSoft;
        fg = c.ok;
        icon = LucideIcons.fileSpreadsheet;
      case FileKind.zip:
        bg = c.warnSoft;
        fg = c.warn;
        icon = LucideIcons.fileArchive;
      case FileKind.code:
        bg = c.warnSoft;
        fg = c.warn;
        icon = LucideIcons.fileCode;
      case FileKind.doc:
        icon = LucideIcons.fileText;
      case FileKind.apk:
        bg = c.okSoft;
        fg = c.ok;
        icon = LucideIcons.package;
      case FileKind.other:
        icon = LucideIcons.file;
    }
    return Container(
      width: size,
      height: size,
      decoration: BoxDecoration(color: bg, borderRadius: BorderRadius.circular(size * 0.3)),
      child: Icon(icon, size: size * 0.46, color: fg),
    );
  }
}

class SectionTitle extends StatelessWidget {
  const SectionTitle(this.text, {super.key, this.trailing});
  final String text;
  final Widget? trailing;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    return Padding(
      padding: const EdgeInsets.fromLTRB(4, 26, 4, 10),
      child: Row(children: [
        Expanded(
          child: Text(text.toUpperCase(),
              style: ts(12.5, FontWeight.w700, c.ink3, letter: 0.5)),
        ),
        ?trailing,
      ]),
    );
  }
}

class Pill extends StatelessWidget {
  const Pill(this.text, {super.key, required this.kind});
  final String text;
  final PillKind kind;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    final (bg, fg) = switch (kind) {
      PillKind.ok => (c.okSoft, c.ok),
      PillKind.bad => (c.badSoft, c.bad),
      PillKind.warn => (c.warnSoft, c.warn),
      PillKind.busy => (c.blueSoft, c.blueText),
      PillKind.busyCoral => (c.coralSoft, c.coralText),
    };
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 3),
      decoration: BoxDecoration(color: bg, borderRadius: BorderRadius.circular(999)),
      child: Text(text, style: ts(12, FontWeight.w700, fg)),
    );
  }
}

enum PillKind { ok, bad, warn, busy, busyCoral }

/// Interruptor al estilo de Pásalo.
class PSwitch extends StatelessWidget {
  const PSwitch({super.key, required this.value, required this.onChanged, required this.label});
  final bool value;
  final ValueChanged<bool> onChanged;
  final String label;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    return Semantics(
      toggled: value,
      label: label,
      child: GestureDetector(
        behavior: HitTestBehavior.opaque,
        onTap: () => onChanged(!value),
        child: SizedBox(
          width: 56,
          height: 48,
          child: Center(
            child: AnimatedContainer(
              duration: const Duration(milliseconds: 200),
              width: 50,
              height: 30,
              padding: const EdgeInsets.all(3),
              decoration: BoxDecoration(
                color: value ? c.blue : c.lineStrong,
                borderRadius: BorderRadius.circular(999),
              ),
              alignment: value ? Alignment.centerRight : Alignment.centerLeft,
              child: Container(
                width: 24,
                height: 24,
                decoration: const BoxDecoration(
                  color: Colors.white,
                  shape: BoxShape.circle,
                  boxShadow: [BoxShadow(color: Color(0x4D000000), blurRadius: 6, offset: Offset(0, 2))],
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }
}

/// Gira sin parar (cargando).
class Spin extends StatefulWidget {
  const Spin({super.key, required this.child});
  final Widget child;

  @override
  State<Spin> createState() => _SpinState();
}

class _SpinState extends State<Spin> with SingleTickerProviderStateMixin {
  late final AnimationController _c =
      AnimationController(vsync: this, duration: const Duration(seconds: 1))..repeat();

  @override
  void dispose() {
    _c.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => RotationTransition(turns: _c, child: widget.child);
}

double pctOf(int done, int total) => total <= 0 ? 0 : math.min(1, done / total);

void showToast(BuildContext context, String msg, {ToastKind kind = ToastKind.info}) {
  final c = context.c;
  final (icon, color) = switch (kind) {
    ToastKind.ok => (LucideIcons.circleCheck, const Color(0xFF4CD29B)),
    ToastKind.error => (LucideIcons.triangleAlert, const Color(0xFFFF8D83)),
    ToastKind.info => (LucideIcons.info, const Color(0xFF9DB0FF)),
  };
  final m = ScaffoldMessenger.of(context);
  m.hideCurrentSnackBar();
  m.showSnackBar(SnackBar(
    duration: const Duration(milliseconds: 4200),
    margin: const EdgeInsets.fromLTRB(16, 0, 16, 20),
    content: Row(children: [
      Icon(icon, size: 20, color: color),
      const SizedBox(width: 10),
      Expanded(child: Text(msg, style: ts(14.5, FontWeight.w600, c.bg))),
    ]),
  ));
}

enum ToastKind { ok, error, info }
