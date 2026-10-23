import 'dart:async';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:lucide_icons_flutter/lucide_icons.dart';
import 'package:pasalo_core/pasalo_core.dart';
import 'package:path/path.dart' as p;

import '../app/controller.dart';
import '../app/format.dart';
import '../app/picking.dart';
import '../app/platform.dart';
import '../app/theme.dart';
import 'send_page.dart' show PageHead;
import 'transfer_views.dart';
import 'widgets.dart';

class ReceivePage extends StatefulWidget {
  const ReceivePage({super.key});

  @override
  State<ReceivePage> createState() => _ReceivePageState();
}

class _ReceivePageState extends State<ReceivePage> {
  late final AppController app = AppScope.of(context);
  List<_DestChoice> _choices = const [];

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) async {
      if (!mounted) return;
      try {
        app.engine.setReceiving(true);
      } on PasaloException catch (e) {
        showToast(context, e.message, kind: ToastKind.error);
      }
      await _loadChoices();
    });
  }

  @override
  void dispose() {
    app.engine.setReceiving(false);
    super.dispose();
  }

  Future<void> _loadChoices() async {
    final out = <_DestChoice>[];
    if (app.canBrowse) {
      const r = MobilePlatform.androidRoot;
      out.addAll([
        _DestChoice('Descargas', LucideIcons.download, p.join(r, 'Download', 'Pásalo')),
        _DestChoice('Documentos', LucideIcons.fileText, p.join(r, 'Documents', 'Pásalo')),
        _DestChoice('Imágenes', LucideIcons.fileImage, p.join(r, 'Pictures', 'Pásalo')),
        _DestChoice('Videos', LucideIcons.fileVideo, p.join(r, 'Movies', 'Pásalo')),
        _DestChoice('Música', LucideIcons.fileAudio, p.join(r, 'Music', 'Pásalo')),
      ]);
    } else {
      out.add(_DestChoice(
          app.platform.isIOS ? 'En Archivos › Pásalo' : 'Interna de la app',
          LucideIcons.folder,
          await app.platform.fallbackDest()));
    }
    if (mounted) setState(() => _choices = out);
  }

  Future<void> _setDest(String path) async {
    try {
      await Directory(path).create(recursive: true);
      await app.engine.setDest(path);
    } on PasaloException catch (e) {
      if (mounted) showToast(context, e.message, kind: ToastKind.error);
    } on Object catch (e) {
      if (mounted) showToast(context, 'No pude usar esa carpeta: $e', kind: ToastKind.error);
    }
  }

  Future<void> _pickOther() async {
    try {
      final path = await pickFolderPath('¿Dónde guardo lo que recibas?');
      if (path != null) await _setDest(path);
    } on Object catch (e) {
      if (mounted) showToast(context, 'No pude abrir el selector de carpetas: $e', kind: ToastKind.error);
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    final e = app.engine;
    final on = e.receiving;
    final all = e.transfers.where((t) => t.dir == TransferDir.recv).toList();
    final live = all.where((t) => t.status == TransferStatus.active).firstOrNull;
    final rest = all.where((t) => t != live).toList();
    final dest = e.cfg.destDir;
    final labels = [
      for (final a in app.ips) e.peerPort == kDefaultPeerPort ? a.ip : '${a.ip}:${e.peerPort}'
    ];

    return Scaffold(
      body: SafeArea(
        child: ListView(
          padding: const EdgeInsets.fromLTRB(20, 12, 20, 40),
          children: [
            const PageHead(title: 'Recibir', subtitle: 'Elige dónde se guardan los archivos y espera.'),
            const SizedBox(height: 18),
            if (live != null) ...[
              PCard(
                borderColor: c.coral.withValues(alpha: 0.45),
                child: Column(children: [
                  Row(children: [
                    Container(
                      width: 48,
                      height: 48,
                      decoration: BoxDecoration(color: c.coralSoft, borderRadius: BorderRadius.circular(14)),
                      child: Icon(LucideIcons.arrowDownToLine, size: 22, color: c.coralText),
                    ),
                    const SizedBox(width: 14),
                    Expanded(
                      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                        Text('Recibiendo de ${live.peer}',
                            maxLines: 2, overflow: TextOverflow.ellipsis, style: ts(15.5, FontWeight.w700, c.ink, height: 1.2)),
                        Text('${(pctOf(live.done, live.total) * 100).floor()}%',
                            style: ts(13, FontWeight.w700, c.coralText)),
                      ]),
                    ),
                    PButton(
                        label: live.cancelling ? 'Cancelando…' : 'Cancelar',
                        kind: PBtn.danger,
                        small: true,
                        onPressed: live.cancelling ? null : () => e.cancelTransfer(live.id)),
                  ]),
                  const SizedBox(height: 12),
                  PProgress(coral: true, value: live.total > 0 ? pctOf(live.done, live.total) : null),
                  const SizedBox(height: 8),
                  Row(mainAxisAlignment: MainAxisAlignment.spaceBetween, children: [
                    Expanded(
                      child: Text(
                          '${live.current.isNotEmpty ? '${live.current} · ' : ''}${fmtBytes(live.done)} de ${fmtBytes(live.total)}',
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: ts(12.5, FontWeight.w600, c.ink2)),
                    ),
                    const SizedBox(width: 8),
                    Text(live.speed > 0 ? '${fmtBytes(live.speed)}/s' : '',
                        style: ts(12.5, FontWeight.w600, c.ink2)),
                  ]),
                ]),
              ),
              const SizedBox(height: 16),
            ],
            PCard(
              padding: const EdgeInsets.fromLTRB(18, 26, 18, 22),
              gradient: LinearGradient(
                begin: Alignment.topCenter,
                end: Alignment.bottomCenter,
                colors: [c.surface, Color.lerp(c.surface, c.coralSoft, 0.6)!],
              ),
              child: Column(children: [
                Radar(icon: LucideIcons.arrowDownToLine, size: 168, coral: true, paused: !on),
                const SizedBox(height: 14),
                Text(on ? 'Listo para recibir' : 'Recibir en pausa',
                    style: ts(22, FontWeight.w800, c.ink, letter: -0.5)),
                const SizedBox(height: 6),
                Text.rich(
                  TextSpan(style: ts(15, FontWeight.w400, c.ink2), children: [
                    const TextSpan(text: 'Los otros equipos te ven como '),
                    TextSpan(text: e.cfg.deviceName, style: ts(15, FontWeight.w700, c.ink)),
                  ]),
                  textAlign: TextAlign.center,
                ),
                const SizedBox(height: 12),
                Wrap(spacing: 6, runSpacing: 6, alignment: WrapAlignment.center, children: [
                  if (labels.isEmpty)
                    Text('Sin conexión a una red Wi-Fi', style: ts(13.5, FontWeight.w600, c.warn))
                  else
                    for (final l in labels)
                      Container(
                        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 5),
                        decoration: BoxDecoration(
                          color: c.surface2,
                          borderRadius: BorderRadius.circular(999),
                          border: Border.all(color: c.line),
                        ),
                        child: Text(l, style: ts(13.5, FontWeight.w600, c.ink2)),
                      ),
                ]),
                if (e.peerError != null) ...[
                  const SizedBox(height: 12),
                  Text(e.peerError!, textAlign: TextAlign.center, style: ts(13.5, FontWeight.w600, c.bad)),
                ],
                const SizedBox(height: 18),
                PButton(
                  label: on ? 'Dejar de recibir' : 'Volver a recibir',
                  kind: on ? PBtn.ghost : PBtn.coral,
                  onPressed: () {
                    try {
                      e.setReceiving(!on);
                    } on PasaloException catch (err) {
                      showToast(context, err.message, kind: ToastKind.error);
                    }
                  },
                ),
              ]),
            ),
            const SizedBox(height: 16),
            PCard(
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                Text('GUARDAR EN', style: ts(13, FontWeight.w700, c.ink3, letter: 0.5)),
                const SizedBox(height: 12),
                Container(
                  padding: const EdgeInsets.all(14),
                  decoration: BoxDecoration(
                    color: c.surface2,
                    borderRadius: BorderRadius.circular(16),
                    border: Border.all(color: c.line),
                  ),
                  child: Row(children: [
                    Container(
                      width: 48,
                      height: 48,
                      decoration: BoxDecoration(color: c.coralSoft, borderRadius: BorderRadius.circular(14)),
                      child: Icon(LucideIcons.folderOpen, size: 22, color: c.coralText),
                    ),
                    const SizedBox(width: 14),
                    Expanded(
                      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                        Text('CARPETA DE DESTINO', style: ts(11.5, FontWeight.w700, c.ink3, letter: 0.5)),
                        const SizedBox(height: 2),
                        Text(prettyPath(dest),
                            key: const ValueKey('dest-path'),
                            style: ts(14, FontWeight.w600, c.ink, height: 1.3)),
                      ]),
                    ),
                  ]),
                ),
                if (_choices.isNotEmpty) ...[
                  const SizedBox(height: 14),
                  Wrap(spacing: 8, runSpacing: 8, children: [
                    for (final ch in _choices)
                      _Chip(
                        icon: ch.icon,
                        label: ch.label,
                        selected: sameDir(ch.path, dest),
                        onTap: () => _setDest(ch.path),
                      ),
                    if (app.canBrowse)
                      _Chip(icon: LucideIcons.folderPlus, label: 'Otra carpeta…', selected: false, onTap: _pickOther),
                  ]),
                ],
                if (app.platform.isAndroid && !app.allFiles) ...[
                  const SizedBox(height: 14),
                  Container(
                    padding: const EdgeInsets.all(12),
                    decoration: BoxDecoration(
                      color: c.warnSoft,
                      borderRadius: BorderRadius.circular(14),
                      border: Border.all(color: c.warn.withValues(alpha: 0.35)),
                    ),
                    child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                      Text(
                        'Para guardar en Descargas y otras carpetas, permite el acceso a tus archivos.',
                        style: ts(13.5, FontWeight.w400, c.ink, height: 1.4),
                      ),
                      const SizedBox(height: 10),
                      PButton(label: 'Permitir', small: true, kind: PBtn.ghost, onPressed: app.askAllFiles),
                    ]),
                  ),
                ],
                const Divider(height: 32),
                Row(children: [
                  Expanded(
                    child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                      Text('Preguntarme antes de recibir', style: ts(15, FontWeight.w700, c.ink)),
                      const SizedBox(height: 2),
                      Text('Verás quién envía y cuántos archivos, y tú decides.',
                          style: ts(13.5, FontWeight.w400, c.ink2, height: 1.35)),
                    ]),
                  ),
                  PSwitch(
                    label: 'Preguntarme antes de recibir',
                    value: e.cfg.askConfirm,
                    onChanged: (v) => e.setAskConfirm(v),
                  ),
                ]),
              ]),
            ),
            const SectionTitle('Recibidos'),
            PCard(
              padding: const EdgeInsets.all(8),
              child: rest.isEmpty
                  ? Padding(
                      padding: const EdgeInsets.symmetric(vertical: 22),
                      child: Center(
                        child: Text('Todavía no has recibido nada en esta sesión.',
                            textAlign: TextAlign.center, style: ts(14, FontWeight.w400, c.ink3)),
                      ),
                    )
                  : Column(children: [
                      for (final t in rest) TransferRow(key: ValueKey('rx-${t.id}'), transfer: t),
                    ]),
            ),
          ],
        ),
      ),
    );
  }
}

class _DestChoice {
  const _DestChoice(this.label, this.icon, this.path);
  final String label;
  final IconData icon;
  final String path;
}

class _Chip extends StatelessWidget {
  const _Chip({required this.icon, required this.label, required this.selected, required this.onTap});
  final IconData icon;
  final String label;
  final bool selected;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    return Semantics(
      button: true,
      selected: selected,
      label: label,
      child: Material(
        color: selected ? c.coralSoft : c.surface,
        shape: StadiumBorder(side: BorderSide(color: selected ? c.coral : c.lineStrong)),
        child: InkWell(
          customBorder: const StadiumBorder(),
          onTap: onTap,
          child: Container(
            constraints: const BoxConstraints(minHeight: 44),
            padding: const EdgeInsets.symmetric(horizontal: 14),
            child: Row(mainAxisSize: MainAxisSize.min, children: [
              Icon(icon, size: 18, color: selected ? c.coralText : c.ink2),
              const SizedBox(width: 8),
              Text(label, style: ts(14, FontWeight.w600, selected ? c.coralText : c.ink2)),
            ]),
          ),
        ),
      ),
    );
  }
}

/// Muestra la ruta de forma corta: "Descargas › Pásalo".
String prettyPath(String path) {
  const roots = ['/storage/emulated/0/', '/sdcard/'];
  for (final r in roots) {
    if (path.startsWith(r)) {
      final rel = path.substring(r.length);
      final parts = rel.split('/').where((e) => e.isNotEmpty).toList();
      if (parts.isNotEmpty) {
        const names = {
          'Download': 'Descargas',
          'Documents': 'Documentos',
          'Pictures': 'Imágenes',
          'Movies': 'Videos',
          'Music': 'Música',
          'DCIM': 'Cámara',
        };
        parts[0] = names[parts[0]] ?? parts[0];
        return parts.join(' › ');
      }
    }
  }
  return path;
}

bool sameDir(String a, String b) =>
    p.normalize(a).toLowerCase() == p.normalize(b).toLowerCase();
