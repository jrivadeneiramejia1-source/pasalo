import 'dart:async';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:lucide_icons_flutter/lucide_icons.dart';
import 'package:pasalo_core/pasalo_core.dart';

import '../app/controller.dart';
import '../app/format.dart';
import '../app/picking.dart';
import '../app/theme.dart';
import 'file_browser_page.dart';
import 'transfer_views.dart';
import 'widgets.dart';

class SendPage extends StatefulWidget {
  const SendPage({super.key});

  @override
  State<SendPage> createState() => _SendPageState();
}

class _SendPageState extends State<SendPage> {
  late final AppController app = AppScope.of(context);

  /// Envío que se está mostrando en la parte "A quién".
  Transfer? _current;
  String? _sentTo;
  final _manual = TextEditingController();
  bool _manualBusy = false;
  bool _manualOpen = false;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted) app.engine.setScanning(true);
    });
  }

  @override
  void dispose() {
    app.engine.setScanning(false);
    _manual.dispose();
    super.dispose();
  }

  Future<void> _pick(String kind) async {
    final e = app.engine;
    try {
      List<String>? paths;
      if (app.canBrowse) {
        final start = kind == 'media'
            ? (await app.platform.shortcuts()).where((s) => s.key == 'camera').map((s) => s.path).firstOrNull
            : null;
        if (!mounted) return;
        paths = await Navigator.of(context).push<List<String>>(
          MaterialPageRoute(builder: (_) => FileBrowserPage(startPath: start)),
        );
      } else {
        paths = await pickWithSystemPicker(media: kind == 'media');
      }
      if (paths == null || paths.isEmpty) return;
      final n = e.addPaths(paths);
      if (n == 0 && mounted) {
        showToast(context, 'Esos archivos ya estaban en la lista.', kind: ToastKind.info);
      }
    } on Object catch (err) {
      if (mounted) showToast(context, 'No pude abrir el selector de archivos: $err', kind: ToastKind.error);
    }
  }

  void _send(Device d) {
    try {
      final t = app.engine.startSend(d.id);
      setState(() {
        _current = t;
        _sentTo = d.id;
      });
    } on PasaloException catch (err) {
      showToast(context, err.message, kind: ToastKind.error);
    }
  }

  Future<void> _connectManual() async {
    final addr = _manual.text.trim();
    if (addr.isEmpty) {
      showToast(context, 'Escribe la dirección que aparece en el otro equipo.', kind: ToastKind.info);
      return;
    }
    setState(() => _manualBusy = true);
    try {
      await app.engine.addManual(addr);
      _manual.clear();
      if (mounted) showToast(context, 'Equipo agregado.', kind: ToastKind.ok);
    } on PasaloException catch (err) {
      if (mounted) showToast(context, err.message, kind: ToastKind.error);
    } finally {
      if (mounted) setState(() => _manualBusy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    final e = app.engine;
    final sel = e.selection;
    final total = sel.fold<int>(0, (a, b) => a + b.size);
    final calculating = sel.any((i) => !i.ready);
    final t = _current;

    return Scaffold(
      body: SafeArea(
        child: ListView(
          padding: const EdgeInsets.fromLTRB(20, 12, 20, 40),
          children: [
            _PageHead(title: 'Enviar', subtitle: 'Elige qué mandar y a cuál equipo.'),
            const SizedBox(height: 18),
            PCard(
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                _CardTitle(number: '1', title: 'Qué enviar', trailing: sel.isEmpty || (t != null && t.status.isBusy)
                    ? null
                    : PButton(label: 'Quitar todo', kind: PBtn.quiet, small: true, onPressed: e.clearSelection)),
                if (sel.isEmpty)
                  _EmptyFiles(canBrowse: app.canBrowse, isIOS: app.platform.isIOS, onPick: _pick)
                else ...[
                  for (final it in sel)
                    _FileRow(
                      key: ValueKey(it.id),
                      item: it,
                      onRemove: (t != null && t.status.isBusy) ? null : () => e.removeItem(it.id),
                    ),
                  const Divider(height: 24),
                  Row(children: [
                    Expanded(
                      child: Text(
                        '${plural(sel.length, 'elemento', 'elementos')} · ${fmtBytes(total)}${calculating ? '…' : ''}',
                        style: ts(14, FontWeight.w600, c.ink2),
                      ),
                    ),
                    PButton(
                      label: 'Añadir',
                      icon: LucideIcons.plus,
                      kind: PBtn.ghost,
                      small: true,
                      onPressed: (t != null && t.status.isBusy) ? null : () => _pick('files'),
                    ),
                  ]),
                ],
              ]),
            ),
            const SizedBox(height: 16),
            PCard(
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                _CardTitle(
                  number: '2',
                  title: 'A quién',
                  trailing: t != null
                      ? null
                      : Row(mainAxisSize: MainAxisSize.min, children: [
                          Container(
                              width: 8,
                              height: 8,
                              decoration: BoxDecoration(color: e.discoveryOk ? c.blue : c.ink3, shape: BoxShape.circle)),
                          const SizedBox(width: 8),
                          Text(e.discoveryOk ? 'Buscando…' : 'Sin búsqueda automática',
                              style: ts(13, FontWeight.w600, c.ink3)),
                        ]),
                ),
                if (t != null)
                  _SendPanel(
                    transfer: t,
                    onRetry: () {
                      final d = e.devices.where((x) => x.id == _sentTo).firstOrNull;
                      if (d == null) {
                        showToast(context, 'Ese equipo ya no aparece. Pulsa Recibir en él.', kind: ToastKind.error);
                        setState(() => _current = null);
                      } else {
                        _send(d);
                      }
                    },
                    onClose: () => setState(() => _current = null),
                    onMore: () => setState(() => _current = null),
                    onFinish: () {
                      e.clearSelection();
                      Navigator.of(context).pop();
                    },
                    onCancel: () => e.cancelTransfer(t.id),
                  )
                else ...[
                  if (e.devices.isEmpty)
                    _NoDevices(os: app.platform.isIOS)
                  else
                    for (final d in e.devices)
                      _DeviceTile(key: ValueKey(d.id), device: d, enabled: sel.isNotEmpty, onTap: () => _send(d)),
                  if (sel.isEmpty && e.devices.isNotEmpty)
                    Padding(
                      padding: const EdgeInsets.only(top: 10),
                      child: Text('Primero elige qué enviar (paso 1).',
                          style: ts(13, FontWeight.w600, c.warn)),
                    ),
                  const SizedBox(height: 8),
                  _ManualConnect(
                    controller: _manual,
                    busy: _manualBusy,
                    open: _manualOpen,
                    onToggle: () => setState(() => _manualOpen = !_manualOpen),
                    onConnect: _connectManual,
                  ),
                ],
              ]),
            ),
          ],
        ),
      ),
    );
  }
}

class _PageHead extends StatelessWidget {
  const _PageHead({required this.title, required this.subtitle});
  final String title;
  final String subtitle;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    return Row(children: [
      PIconButton(
        icon: LucideIcons.arrowLeft,
        tooltip: 'Volver',
        filled: true,
        onPressed: () => Navigator.of(context).maybePop(),
      ),
      const SizedBox(width: 14),
      Expanded(
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text(title, style: ts(26, FontWeight.w800, c.ink, height: 1.15, letter: -0.8)),
          Text(subtitle, style: ts(14, FontWeight.w400, c.ink2)),
        ]),
      ),
    ]);
  }
}

/// Se comparte con la pantalla de Recibir.
class PageHead extends StatelessWidget {
  const PageHead({super.key, required this.title, required this.subtitle});
  final String title;
  final String subtitle;
  @override
  Widget build(BuildContext context) => _PageHead(title: title, subtitle: subtitle);
}

class _CardTitle extends StatelessWidget {
  const _CardTitle({required this.number, required this.title, this.trailing});
  final String number;
  final String title;
  final Widget? trailing;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    return Padding(
      padding: const EdgeInsets.only(bottom: 12),
      child: Row(children: [
        Container(
          width: 24,
          height: 24,
          alignment: Alignment.center,
          decoration: BoxDecoration(color: c.blueSoft, shape: BoxShape.circle),
          child: Text(number, style: ts(12, FontWeight.w700, c.blueText)),
        ),
        const SizedBox(width: 10),
        Expanded(child: Text(title.toUpperCase(), style: ts(13, FontWeight.w700, c.ink3, letter: 0.5))),
        ?trailing,
      ]),
    );
  }
}

class _EmptyFiles extends StatelessWidget {
  const _EmptyFiles({required this.canBrowse, required this.isIOS, required this.onPick});
  final bool canBrowse;
  final bool isIOS;
  final void Function(String kind) onPick;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    return Column(children: [
      const SizedBox(height: 4),
      Container(
        width: 72,
        height: 72,
        decoration: BoxDecoration(color: c.blueSoft, borderRadius: BorderRadius.circular(24)),
        child: Icon(LucideIcons.files, size: 32, color: c.blueText),
      ),
      const SizedBox(height: 14),
      Text('Elige lo que quieres enviar', style: ts(18, FontWeight.w800, c.ink, letter: -0.3)),
      const SizedBox(height: 6),
      Text(
        canBrowse
            ? 'Puedes escoger varios archivos o carpetas completas.'
            : 'Puedes escoger varios archivos a la vez.',
        textAlign: TextAlign.center,
        style: ts(14.5, FontWeight.w400, c.ink2, height: 1.4),
      ),
      const SizedBox(height: 16),
      Wrap(spacing: 10, runSpacing: 10, alignment: WrapAlignment.center, children: [
        PButton(label: 'Archivos', icon: LucideIcons.file, onPressed: () => onPick('files')),
        PButton(
            label: 'Fotos y videos',
            icon: LucideIcons.fileImage,
            kind: PBtn.ghost,
            onPressed: () => onPick('media')),
      ]),
    ]);
  }
}

class _FileRow extends StatelessWidget {
  const _FileRow({super.key, required this.item, required this.onRemove});
  final FileItem item;
  final VoidCallback? onRemove;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    final kind = fileKind(item.name, isDir: item.isDir);
    final meta = item.isDir
        ? (item.ready
            ? 'Carpeta · ${plural(item.count, 'archivo', 'archivos')} · ${fmtBytes(item.size)}'
            : 'Carpeta · calculando…')
        : fmtBytes(item.size);
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 5),
      child: Row(children: [
        FileThumb(path: item.path, kind: kind, size: 44),
        const SizedBox(width: 12),
        Expanded(
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Text(item.name, maxLines: 1, overflow: TextOverflow.ellipsis, style: ts(15, FontWeight.w600, c.ink)),
            Text(meta, maxLines: 1, overflow: TextOverflow.ellipsis, style: ts(13, FontWeight.w400, c.ink2)),
          ]),
        ),
        if (onRemove != null)
          PIconButton(icon: LucideIcons.x, tooltip: 'Quitar ${item.name}', onPressed: onRemove),
      ]),
    );
  }
}

/// Miniatura de la foto o ícono del tipo de archivo.
class FileThumb extends StatelessWidget {
  const FileThumb({super.key, required this.path, required this.kind, this.size = 44});
  final String path;
  final FileKind kind;
  final double size;

  @override
  Widget build(BuildContext context) {
    final icon = KindIcon(kind: kind, size: size);
    if (kind != FileKind.image) return icon;
    return ClipRRect(
      borderRadius: BorderRadius.circular(size * 0.3),
      child: Image.file(
        File(path),
        width: size,
        height: size,
        fit: BoxFit.cover,
        cacheWidth: (size * 3).round(),
        gaplessPlayback: true,
        errorBuilder: (_, _, _) => icon,
      ),
    );
  }
}

class _NoDevices extends StatelessWidget {
  const _NoDevices({required this.os});
  final bool os;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    return Column(children: [
      Radar(icon: LucideIcons.wifi),
      const SizedBox(height: 4),
      Text('Buscando equipos cerca…', style: ts(18, FontWeight.w800, c.ink, letter: -0.3)),
      const SizedBox(height: 6),
      Text.rich(
        TextSpan(style: ts(14.5, FontWeight.w400, c.ink2, height: 1.4), children: [
          const TextSpan(text: 'En el otro equipo abre '),
          TextSpan(text: 'Pásalo', style: ts(14.5, FontWeight.w700, c.ink)),
          const TextSpan(text: ' y pulsa '),
          TextSpan(text: 'Recibir', style: ts(14.5, FontWeight.w700, c.ink)),
          const TextSpan(text: '. Los dos deben estar en la misma red Wi-Fi.'),
        ]),
        textAlign: TextAlign.center,
      ),
      const SizedBox(height: 8),
    ]);
  }
}

class _DeviceTile extends StatelessWidget {
  const _DeviceTile({super.key, required this.device, required this.enabled, required this.onTap});
  final Device device;
  final bool enabled;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    final phone = device.os == 'android' || device.os == 'ios';
    return Padding(
      padding: const EdgeInsets.only(bottom: 10),
      child: Opacity(
        opacity: enabled ? 1 : 0.55,
        child: Material(
          color: c.surface,
          shape: RoundedRectangleBorder(
              borderRadius: BorderRadius.circular(16), side: BorderSide(color: c.line)),
          child: InkWell(
            borderRadius: BorderRadius.circular(16),
            onTap: enabled ? onTap : null,
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 12),
              child: Row(children: [
                Container(
                  width: 44,
                  height: 44,
                  decoration: BoxDecoration(color: c.blueSoft, borderRadius: BorderRadius.circular(13)),
                  child: Icon(phone ? LucideIcons.smartphone : LucideIcons.laptop, size: 21, color: c.blueText),
                ),
                const SizedBox(width: 14),
                Expanded(
                  child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                    Row(children: [
                      Flexible(
                        child: Text(device.name,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: ts(15.5, FontWeight.w700, c.ink)),
                      ),
                      if (device.manual) ...[
                        const SizedBox(width: 6),
                        Container(
                          padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 2),
                          decoration: BoxDecoration(color: c.bg2, borderRadius: BorderRadius.circular(999)),
                          child: Text('dirección', style: ts(11, FontWeight.w700, c.ink2)),
                        ),
                      ],
                    ]),
                    Text(device.addr, style: ts(13, FontWeight.w400, c.ink3)),
                  ]),
                ),
                Text('Enviar', style: ts(14, FontWeight.w700, c.blueText)),
                const SizedBox(width: 6),
                Icon(LucideIcons.arrowRight, size: 18, color: c.blueText),
              ]),
            ),
          ),
        ),
      ),
    );
  }
}

class _ManualConnect extends StatelessWidget {
  const _ManualConnect({
    required this.controller,
    required this.busy,
    required this.open,
    required this.onToggle,
    required this.onConnect,
  });

  final TextEditingController controller;
  final bool busy;
  final bool open;
  final VoidCallback onToggle;
  final VoidCallback onConnect;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    return Container(
      margin: const EdgeInsets.only(top: 8),
      padding: const EdgeInsets.only(top: 6),
      decoration: BoxDecoration(border: Border(top: BorderSide(color: c.lineStrong))),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        InkWell(
          borderRadius: BorderRadius.circular(10),
          onTap: onToggle,
          child: SizedBox(
            height: 48,
            child: Row(children: [
              Icon(LucideIcons.link, size: 18, color: c.ink2),
              const SizedBox(width: 8),
              Expanded(
                child: Text('¿No aparece? Conéctalo con su dirección',
                    style: ts(14, FontWeight.w600, c.ink2)),
              ),
              Icon(open ? LucideIcons.chevronUp : LucideIcons.chevronDown, size: 18, color: c.ink3),
            ]),
          ),
        ),
        if (open) ...[
          Row(children: [
            Expanded(
              child: TextField(
                key: const ValueKey('manual-addr'),
                controller: controller,
                keyboardType: const TextInputType.numberWithOptions(decimal: true),
                autocorrect: false,
                enableSuggestions: false,
                style: ts(15, FontWeight.w400, c.ink),
                onSubmitted: (_) => onConnect(),
                decoration: InputDecoration(
                  hintText: 'Ej. 192.168.1.25',
                  hintStyle: ts(15, FontWeight.w400, c.ink3),
                  filled: true,
                  fillColor: c.surface2,
                  contentPadding: const EdgeInsets.symmetric(horizontal: 14, vertical: 14),
                  border: OutlineInputBorder(
                      borderRadius: BorderRadius.circular(12), borderSide: BorderSide(color: c.lineStrong)),
                  enabledBorder: OutlineInputBorder(
                      borderRadius: BorderRadius.circular(12), borderSide: BorderSide(color: c.lineStrong)),
                  focusedBorder: OutlineInputBorder(
                      borderRadius: BorderRadius.circular(12), borderSide: BorderSide(color: c.blue, width: 2)),
                ),
              ),
            ),
            const SizedBox(width: 10),
            PButton(
                label: busy ? 'Conectando…' : 'Conectar',
                kind: PBtn.ghost,
                onPressed: busy ? null : onConnect),
          ]),
          const SizedBox(height: 8),
          Text('La dirección aparece en la pantalla Recibir del otro equipo.',
              style: ts(13, FontWeight.w400, c.ink3)),
          const SizedBox(height: 6),
        ],
      ]),
    );
  }
}

class _SendPanel extends StatelessWidget {
  const _SendPanel({
    required this.transfer,
    required this.onRetry,
    required this.onClose,
    required this.onMore,
    required this.onFinish,
    required this.onCancel,
  });

  final Transfer transfer;
  final VoidCallback onRetry, onClose, onMore, onFinish, onCancel;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    final t = transfer;
    final peer = t.peer.isEmpty ? 'el otro equipo' : t.peer;
    final (String title, String sub) = switch (t.status) {
      TransferStatus.preparing => ('Preparando…', 'Revisando los archivos.'),
      TransferStatus.waiting => ('Esperando a $peer…', 'En el otro equipo debe pulsar Aceptar.'),
      TransferStatus.active => (
          'Enviando a $peer',
          'Archivo ${(t.filesDone + 1).clamp(1, t.files < 1 ? 1 : t.files)} de ${t.files}'
        ),
      TransferStatus.done => ('¡Listo! Enviado a $peer', '${plural(t.files, 'archivo', 'archivos')} · ${fmtBytes(t.total)}'),
      TransferStatus.error => ('No se pudo enviar', t.err),
      TransferStatus.rejected => ('$peer rechazó el envío', 'Puedes intentarlo de nuevo cuando quieras.'),
      TransferStatus.canceled => ('Envío cancelado', t.err),
    };
    final busy = t.status.isBusy;
    final done = t.status == TransferStatus.done;
    final failed = !busy && !done;
    final (Color bg, Color fg, IconData icon) = switch (t.status) {
      TransferStatus.done => (c.okSoft, c.ok, LucideIcons.circleCheck),
      TransferStatus.error || TransferStatus.rejected => (c.badSoft, c.bad, LucideIcons.triangleAlert),
      TransferStatus.canceled => (c.warnSoft, c.warn, LucideIcons.ban),
      _ => (c.blueSoft, c.blueText, LucideIcons.loaderCircle),
    };
    final indet = t.status == TransferStatus.preparing ||
        t.status == TransferStatus.waiting ||
        (t.status == TransferStatus.active && t.total == 0);
    final pct = t.total > 0 ? (pctOf(t.done, t.total) * 100).floor() : 0;

    return Column(children: [
      const SizedBox(height: 6),
      Container(
        key: const ValueKey('send-panel'),
        width: 76,
        height: 76,
        decoration: BoxDecoration(color: bg, shape: BoxShape.circle),
        child: busy ? Spin(child: Icon(icon, size: 32, color: fg)) : Icon(icon, size: 32, color: fg),
      ),
      const SizedBox(height: 14),
      Text(title, textAlign: TextAlign.center, style: ts(20, FontWeight.w800, c.ink, letter: -0.4)),
      const SizedBox(height: 4),
      Text(sub, textAlign: TextAlign.center, style: ts(14.5, FontWeight.w400, c.ink2, height: 1.35)),
      if (!failed) ...[
        const SizedBox(height: 18),
        PProgress(value: indet ? null : (done ? 1 : pctOf(t.done, t.total)), ok: done),
        const SizedBox(height: 10),
        Row(mainAxisAlignment: MainAxisAlignment.spaceBetween, children: [
          Text(t.status == TransferStatus.active ? '$pct%' : (done ? '100%' : ''),
              style: ts(15, FontWeight.w800, c.ink)),
          Flexible(
            child: Text(
              t.status == TransferStatus.active
                  ? (t.speed > 0 ? speedText(t) : '${fmtBytes(t.done)} de ${fmtBytes(t.total)}')
                  : '',
              textAlign: TextAlign.right,
              style: ts(13.5, FontWeight.w600, c.ink2),
            ),
          ),
        ]),
        if (busy && t.current.isNotEmpty) ...[
          const SizedBox(height: 10),
          Text(t.current,
              maxLines: 1, overflow: TextOverflow.ellipsis, style: ts(13, FontWeight.w400, c.ink3)),
        ],
      ],
      const SizedBox(height: 18),
      Wrap(spacing: 10, runSpacing: 10, alignment: WrapAlignment.center, children: [
        if (busy)
          PButton(
              label: t.cancelling ? 'Cancelando…' : 'Cancelar',
              kind: PBtn.danger,
              onPressed: t.cancelling ? null : onCancel),
        if (failed) ...[
          PButton(label: 'Reintentar', kind: PBtn.ghost, onPressed: onRetry),
          PButton(label: 'Cerrar', kind: PBtn.ghost, onPressed: onClose),
        ],
        if (done) ...[
          PButton(label: 'Enviar a otro equipo', kind: PBtn.ghost, onPressed: onMore),
          PButton(label: 'Terminar', onPressed: onFinish),
        ],
      ]),
    ]);
  }
}
