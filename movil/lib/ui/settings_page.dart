import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:lucide_icons_flutter/lucide_icons.dart';
import 'package:pasalo_core/pasalo_core.dart';

import '../app/controller.dart';
import '../app/theme.dart';
import 'send_page.dart' show PageHead;
import 'widgets.dart';

class SettingsPage extends StatefulWidget {
  const SettingsPage({super.key});

  @override
  State<SettingsPage> createState() => _SettingsPageState();
}

class _SettingsPageState extends State<SettingsPage> {
  late final AppController app = AppScope.of(context);
  late final TextEditingController _name = TextEditingController(text: app.engine.cfg.deviceName);
  bool _showLog = false;

  @override
  void dispose() {
    _name.dispose();
    super.dispose();
  }

  Future<void> _saveName() async {
    FocusScope.of(context).unfocus();
    await app.engine.setDeviceName(_name.text);
    _name.text = app.engine.cfg.deviceName;
    if (mounted) showToast(context, 'Nombre guardado.', kind: ToastKind.ok);
  }

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    final e = app.engine;
    final addrs = app.ips.map((a) => a.ip).join(', ');

    return Scaffold(
      body: SafeArea(
        child: ListView(
          padding: const EdgeInsets.fromLTRB(20, 12, 20, 40),
          children: [
            const PageHead(title: 'Ajustes', subtitle: 'Nombre, permisos y ayuda.'),
            const SizedBox(height: 18),
            PCard(
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                Text('ESTE TELÉFONO', style: ts(12.5, FontWeight.w700, c.ink3, letter: 0.5)),
                const SizedBox(height: 12),
                Row(children: [
                  Expanded(
                    child: TextField(
                      key: const ValueKey('name-field'),
                      controller: _name,
                      maxLength: 40,
                      maxLengthEnforcement: MaxLengthEnforcement.enforced,
                      autocorrect: false,
                      style: ts(15, FontWeight.w400, c.ink),
                      onSubmitted: (_) => _saveName(),
                      decoration: InputDecoration(
                        hintText: 'Nombre del teléfono',
                        counterText: '',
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
                  PButton(label: 'Guardar', kind: PBtn.ghost, onPressed: _saveName),
                ]),
                const SizedBox(height: 8),
                Text('Así te verán los otros equipos en la lista.', style: ts(13, FontWeight.w400, c.ink3)),
              ]),
            ),
            if (app.platform.isAndroid) ...[
              const SizedBox(height: 16),
              PCard(
                child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                  Text('ACCESO A ARCHIVOS', style: ts(12.5, FontWeight.w700, c.ink3, letter: 0.5)),
                  const SizedBox(height: 12),
                  if (app.allFiles)
                    Row(children: [
                      Icon(LucideIcons.circleCheck, size: 20, color: c.ok),
                      const SizedBox(width: 8),
                      Expanded(
                        child: Text('Permitido. Puedes enviar carpetas y guardar en Descargas.',
                            style: ts(14.5, FontWeight.w600, c.ok, height: 1.35)),
                      ),
                    ])
                  else ...[
                    Text(
                      'Sin este permiso solo puedes elegir archivos uno a uno, y lo recibido se guarda dentro de la app.',
                      style: ts(14, FontWeight.w400, c.ink2, height: 1.4),
                    ),
                    const SizedBox(height: 12),
                    PButton(label: 'Permitir acceso', icon: LucideIcons.shieldCheck, onPressed: app.askAllFiles),
                  ],
                  const SizedBox(height: 12),
                  PButton(
                      label: 'Abrir ajustes de Android',
                      kind: PBtn.quiet,
                      small: true,
                      onPressed: app.platform.openAppSettings),
                ]),
              ),
            ],
            const SizedBox(height: 16),
            PCard(
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                Text('ACERCA DE', style: ts(12.5, FontWeight.w700, c.ink3, letter: 0.5)),
                const SizedBox(height: 12),
                _AboutLine('Pásalo', kCoreVersion),
                _AboutLine('Dirección', addrs.isEmpty ? 'sin red' : addrs),
                _AboutLine('Puerto', e.peerPort == 0 ? 'no disponible' : '${e.peerPort}'),
                _AboutLine('Búsqueda automática', e.discoveryOk ? 'activa' : 'no disponible'),
                const SizedBox(height: 10),
                Text(
                  'Pásalo habla con Pásalo para Windows y con otros teléfonos que tengan Pásalo. Todo viaja cifrado y directo, sin internet.',
                  style: ts(13, FontWeight.w400, c.ink3, height: 1.45),
                ),
              ]),
            ),
            const SizedBox(height: 16),
            PCard(
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                Row(children: [
                  Expanded(child: Text('REGISTRO DE AYUDA', style: ts(12.5, FontWeight.w700, c.ink3, letter: 0.5))),
                  PButton(
                      label: _showLog ? 'Ocultar' : 'Ver',
                      kind: PBtn.quiet,
                      small: true,
                      onPressed: () => setState(() => _showLog = !_showLog)),
                ]),
                if (_showLog) ...[
                  const SizedBox(height: 8),
                  Container(
                    width: double.infinity,
                    padding: const EdgeInsets.all(12),
                    decoration: BoxDecoration(color: c.surface2, borderRadius: BorderRadius.circular(12)),
                    child: SelectableText(
                      e.logs.isEmpty ? 'Sin avisos. Todo bien.' : e.logs.join('\n'),
                      style: ts(12, FontWeight.w400, c.ink2, height: 1.5),
                    ),
                  ),
                  const SizedBox(height: 10),
                  PButton(
                    label: 'Copiar',
                    kind: PBtn.ghost,
                    small: true,
                    icon: LucideIcons.copy,
                    onPressed: () async {
                      await Clipboard.setData(ClipboardData(text: e.logs.join('\n')));
                      if (context.mounted) showToast(context, 'Copiado.', kind: ToastKind.ok);
                    },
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

class _AboutLine extends StatelessWidget {
  const _AboutLine(this.k, this.v);
  final String k;
  final String v;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
        SizedBox(width: 150, child: Text(k, style: ts(13.5, FontWeight.w400, c.ink3))),
        Expanded(child: Text(v, style: ts(13.5, FontWeight.w600, c.ink))),
      ]),
    );
  }
}
