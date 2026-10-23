import 'package:flutter/material.dart';
import 'package:lucide_icons_flutter/lucide_icons.dart';
import 'package:pasalo_core/pasalo_core.dart';

import '../app/controller.dart';
import '../app/format.dart';
import '../app/theme.dart';
import 'receive_page.dart' show prettyPath;
import 'widgets.dart';

/// Pregunta quién quiere enviar y si se acepta. Se queda abierta hasta que la
/// persona decide o el que envía se va.
class IncomingSheet extends StatelessWidget {
  const IncomingSheet({super.key, required this.incomingId});
  final String incomingId;

  @override
  Widget build(BuildContext context) {
    final app = AppScope.of(context);
    final c = context.c;
    final e = app.engine;
    final list = e.incoming;
    final inc = list.where((x) => x.id == incomingId).firstOrNull;
    if (inc == null) return const SizedBox(height: 1);
    final names = inc.names.map(baseName).toList();
    final extra = inc.count - names.length;

    void answer(bool accept) {
      try {
        e.respondIncoming(inc.id, accept);
      } on PasaloException catch (err) {
        showToast(context, err.message, kind: ToastKind.info);
      }
    }

    return SafeArea(
      child: Padding(
        padding: const EdgeInsets.fromLTRB(22, 8, 22, 22),
        child: Column(mainAxisSize: MainAxisSize.min, children: [
          Container(
            width: 68,
            height: 68,
            decoration: BoxDecoration(color: c.coralSoft, borderRadius: BorderRadius.circular(22)),
            child: Icon(LucideIcons.download, size: 30, color: c.coralText),
          ),
          const SizedBox(height: 14),
          Text.rich(
            TextSpan(style: ts(22, FontWeight.w800, c.ink, height: 1.2, letter: -0.5), children: [
              TextSpan(text: inc.from, style: ts(22, FontWeight.w800, c.coralText, height: 1.2, letter: -0.5)),
              TextSpan(text: ' quiere enviarte ${inc.count == 1 ? 'un archivo' : '${inc.count} archivos'}'),
            ]),
            textAlign: TextAlign.center,
          ),
          const SizedBox(height: 8),
          Text('${fmtBytes(inc.total)}${inc.addr.isNotEmpty ? ' · desde ${inc.addr}' : ''}',
              style: ts(14.5, FontWeight.w400, c.ink2)),
          const SizedBox(height: 16),
          Container(
            width: double.infinity,
            padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 12),
            decoration: BoxDecoration(
              color: c.surface2,
              borderRadius: BorderRadius.circular(14),
              border: Border.all(color: c.line),
            ),
            child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              for (final n in names)
                Text(n, maxLines: 1, overflow: TextOverflow.ellipsis, style: ts(14, FontWeight.w400, c.ink2)),
              if (extra > 0) Text('y $extra más…', style: ts(14, FontWeight.w400, c.ink3)),
            ]),
          ),
          const SizedBox(height: 14),
          Row(mainAxisAlignment: MainAxisAlignment.center, children: [
            Icon(LucideIcons.folderOpen, size: 18, color: c.ink2),
            const SizedBox(width: 8),
            Flexible(
              child: Text.rich(
                TextSpan(style: ts(14, FontWeight.w400, c.ink2), children: [
                  const TextSpan(text: 'Se guardarán en '),
                  TextSpan(text: prettyPath(e.cfg.destDir), style: ts(14, FontWeight.w700, c.ink)),
                ]),
              ),
            ),
          ]),
          const SizedBox(height: 20),
          Row(children: [
            Expanded(child: PButton(label: 'Rechazar', kind: PBtn.ghost, onPressed: () => answer(false))),
            const SizedBox(width: 12),
            Expanded(
                child: PButton(
                    label: 'Aceptar', kind: PBtn.coral, icon: LucideIcons.check, onPressed: () => answer(true))),
          ]),
          if (list.length > 1) ...[
            const SizedBox(height: 12),
            Text('Hay ${list.length - 1} solicitud(es) más esperando.',
                style: ts(13, FontWeight.w400, c.ink3)),
          ],
        ]),
      ),
    );
  }
}
