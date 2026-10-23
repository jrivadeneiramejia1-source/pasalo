import 'package:flutter/material.dart';
import 'package:lucide_icons_flutter/lucide_icons.dart';
import 'package:pasalo_core/pasalo_core.dart';

import '../app/controller.dart';
import '../app/format.dart';
import '../app/theme.dart';
import 'receive_page.dart';
import 'send_page.dart';
import 'settings_page.dart';
import 'transfer_views.dart';
import 'widgets.dart';

class HomePage extends StatelessWidget {
  const HomePage({super.key});

  @override
  Widget build(BuildContext context) {
    final app = AppScope.of(context);
    final c = context.c;
    final e = app.engine;
    final recent = e.transfers.where((t) => !t.status.isBusy).toList();
    final ip = app.ips.isEmpty ? '' : app.ips.first.ip;

    return Scaffold(
      body: SafeArea(
        child: ListView(
          padding: const EdgeInsets.fromLTRB(20, 12, 20, 40),
          children: [
            Row(children: [
              const PasaloLogo(size: 36),
              const SizedBox(width: 10),
              Text('Pásalo', style: ts(22, FontWeight.w800, c.ink, letter: -0.6)),
              const Spacer(),
              PIconButton(
                icon: LucideIcons.settings,
                tooltip: 'Ajustes',
                onPressed: () => Navigator.of(context).push(
                    MaterialPageRoute<void>(builder: (_) => const SettingsPage())),
              ),
            ]),
            const SizedBox(height: 8),
            _MeChip(name: e.cfg.deviceName, ip: ip),
            const SizedBox(height: 22),
            Text('Pasa archivos entre tus equipos',
                style: ts(30, FontWeight.w800, c.ink, height: 1.12, letter: -0.9)),
            const SizedBox(height: 10),
            Text(
              'Por la misma red Wi-Fi. Sin cuentas ni internet. Lo que envías va directo al otro equipo.',
              style: ts(15.5, FontWeight.w400, c.ink2, height: 1.45),
            ),
            if (app.platform.isAndroid && !app.allFiles) ...[
              const SizedBox(height: 20),
              _PermissionBanner(onAllow: app.askAllFiles),
            ],
            const SizedBox(height: 22),
            _ActionCard(
              key: const ValueKey('go-send'),
              gradient: c.gradSend,
              icon: LucideIcons.arrowUpRight,
              title: 'Enviar',
              text: 'Elige archivos o carpetas y mándalos a otro equipo.',
              cta: 'Elegir archivos',
              onTap: () => Navigator.of(context)
                  .push(MaterialPageRoute<void>(builder: (_) => const SendPage())),
            ),
            const SizedBox(height: 16),
            _ActionCard(
              key: const ValueKey('go-receive'),
              gradient: c.gradRecv,
              icon: LucideIcons.arrowDownToLine,
              title: 'Recibir',
              text: 'Deja este teléfono listo y elige dónde se guardan los archivos.',
              cta: 'Quedar listo',
              onTap: () => Navigator.of(context)
                  .push(MaterialPageRoute<void>(builder: (_) => const ReceivePage())),
            ),
            if (recent.isNotEmpty) ...[
              SectionTitle('Actividad reciente',
                  trailing: PButton(
                    label: 'Limpiar',
                    kind: PBtn.quiet,
                    small: true,
                    onPressed: () {
                      for (final t in recent) {
                        e.removeTransfer(t.id);
                      }
                    },
                  )),
              PCard(
                padding: const EdgeInsets.all(8),
                child: Column(children: [
                  for (final t in recent.take(8))
                    TransferRow(key: ValueKey('r-${t.id}'), transfer: t),
                ]),
              ),
            ],
          ],
        ),
      ),
    );
  }
}

class _MeChip extends StatelessWidget {
  const _MeChip({required this.name, required this.ip});
  final String name;
  final String ip;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    return Align(
      alignment: Alignment.centerLeft,
      child: Container(
        constraints: const BoxConstraints(maxWidth: 340),
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
        decoration: BoxDecoration(
          color: c.surface2,
          borderRadius: BorderRadius.circular(999),
          border: Border.all(color: c.line),
        ),
        child: Row(mainAxisSize: MainAxisSize.min, children: [
          Icon(LucideIcons.smartphone, size: 16, color: c.ink2),
          const SizedBox(width: 8),
          Flexible(
            child: Text(name,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: ts(13.5, FontWeight.w700, c.ink)),
          ),
          if (ip.isNotEmpty) ...[
            const SizedBox(width: 8),
            Text(ip, style: ts(12.5, FontWeight.w400, c.ink3)),
          ],
        ]),
      ),
    );
  }
}

class _PermissionBanner extends StatelessWidget {
  const _PermissionBanner({required this.onAllow});
  final VoidCallback onAllow;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    return PCard(
      padding: const EdgeInsets.all(16),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Container(
            width: 44,
            height: 44,
            decoration: BoxDecoration(color: c.blueSoft, borderRadius: BorderRadius.circular(14)),
            child: Icon(LucideIcons.shieldCheck, size: 22, color: c.blueText),
          ),
          const SizedBox(width: 14),
          Expanded(
            child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text('Permite el acceso a tus archivos', style: ts(15, FontWeight.w700, c.ink)),
              const SizedBox(height: 4),
              Text(
                'Así Pásalo puede enviar carpetas completas y guardar lo que recibas en Descargas. Solo se usa para esto.',
                style: ts(13.5, FontWeight.w400, c.ink2, height: 1.4),
              ),
            ]),
          ),
        ]),
        const SizedBox(height: 14),
        PButton(label: 'Permitir', icon: LucideIcons.check, onPressed: onAllow, expand: true),
      ]),
    );
  }
}

class _ActionCard extends StatelessWidget {
  const _ActionCard({
    super.key,
    required this.gradient,
    required this.icon,
    required this.title,
    required this.text,
    required this.cta,
    required this.onTap,
  });

  final List<Color> gradient;
  final IconData icon;
  final String title;
  final String text;
  final String cta;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    return Semantics(
      button: true,
      label: '$title. $text',
      child: Container(
        decoration: BoxDecoration(
          borderRadius: BorderRadius.circular(28),
          gradient: LinearGradient(begin: Alignment.topLeft, end: Alignment.bottomRight, colors: gradient),
          boxShadow: [BoxShadow(color: c.shadow.withValues(alpha: 0.18), blurRadius: 36, offset: const Offset(0, 16), spreadRadius: -8)],
        ),
        child: Material(
          type: MaterialType.transparency,
          child: InkWell(
            borderRadius: BorderRadius.circular(28),
            onTap: onTap,
            child: ClipRRect(
              borderRadius: BorderRadius.circular(28),
              child: Stack(children: [
                Positioned(
                  right: -90,
                  top: -100,
                  child: Container(
                    width: 280,
                    height: 280,
                    decoration: BoxDecoration(
                      shape: BoxShape.circle,
                      border: Border.all(color: Colors.white.withValues(alpha: 0.16), width: 1.5),
                    ),
                  ),
                ),
                Positioned(
                  right: -26,
                  top: -26,
                  child: Container(
                    width: 160,
                    height: 160,
                    decoration: BoxDecoration(
                      shape: BoxShape.circle,
                      color: Colors.white.withValues(alpha: 0.06),
                      border: Border.all(color: Colors.white.withValues(alpha: 0.16), width: 1.5),
                    ),
                  ),
                ),
                Padding(
                  padding: const EdgeInsets.all(24),
                  child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                    Container(
                      width: 56,
                      height: 56,
                      decoration: BoxDecoration(
                        color: Colors.white.withValues(alpha: 0.2),
                        borderRadius: BorderRadius.circular(18),
                      ),
                      child: Icon(icon, size: 26, color: Colors.white),
                    ),
                    const SizedBox(height: 28),
                    Text(title, style: ts(30, FontWeight.w800, Colors.white, letter: -0.9)),
                    const SizedBox(height: 6),
                    Text(text,
                        style: ts(15, FontWeight.w400, Colors.white.withValues(alpha: 0.9), height: 1.4)),
                    const SizedBox(height: 16),
                    Row(children: [
                      Text(cta, style: ts(15, FontWeight.w700, Colors.white)),
                      const SizedBox(width: 8),
                      const Icon(LucideIcons.arrowRight, size: 20, color: Colors.white),
                    ]),
                  ]),
                ),
              ]),
            ),
          ),
        ),
      ),
    );
  }
}

/// Texto de una fila de transferencia (también lo usan las pruebas).
String transferMeta(Transfer t) {
  switch (t.status) {
    case TransferStatus.active:
      return t.current.isNotEmpty ? t.current : 'En curso';
    case TransferStatus.waiting:
      return 'Esperando que acepten en el otro equipo';
    case TransferStatus.error:
    case TransferStatus.canceled:
    case TransferStatus.rejected:
      if (t.err.isNotEmpty) return t.err;
    case TransferStatus.preparing:
    case TransferStatus.done:
      break;
  }
  return [
    if (t.files > 0) plural(t.files, 'archivo', 'archivos'),
    if (t.total > 0) fmtBytes(t.total),
    ago(t.ended ?? t.started),
  ].join(' · ');
}
