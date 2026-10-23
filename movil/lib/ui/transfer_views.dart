import 'package:flutter/material.dart';
import 'package:lucide_icons_flutter/lucide_icons.dart';
import 'package:open_filex/open_filex.dart';
import 'package:pasalo_core/pasalo_core.dart';

import '../app/controller.dart';
import '../app/format.dart';
import '../app/theme.dart';
import 'home_page.dart' show transferMeta;
import 'widgets.dart';

/// Una fila del historial (enviado / recibido), con barra si está en curso.
class TransferRow extends StatelessWidget {
  const TransferRow({super.key, required this.transfer});
  final Transfer transfer;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    final t = transfer;
    final send = t.dir == TransferDir.send;
    final busy = t.status.isBusy;
    final title = switch (t.status) {
      TransferStatus.preparing => send ? 'Preparando envío' : 'Preparando',
      TransferStatus.waiting => 'Esperando a ${t.peer}',
      TransferStatus.active => send ? 'Enviando a ${t.peer}' : 'Recibiendo de ${t.peer}',
      TransferStatus.done => send ? 'Enviado a ${t.peer}' : 'Recibido de ${t.peer}',
      TransferStatus.error => send ? 'No se pudo enviar a ${t.peer}' : 'No se pudo recibir de ${t.peer}',
      TransferStatus.canceled => 'Cancelado · ${t.peer}',
      TransferStatus.rejected => '${t.peer} rechazó el envío',
    };
    final stateColor = switch (t.status) {
      TransferStatus.done => c.ok,
      TransferStatus.error => c.bad,
      TransferStatus.canceled || TransferStatus.rejected => c.warn,
      _ => c.ink2,
    };
    final canOpen = !send && t.status == TransferStatus.done && t.reveal.isNotEmpty;

    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 8),
      child: Column(children: [
        Row(children: [
          Container(
            width: 42,
            height: 42,
            decoration: BoxDecoration(
              color: send ? c.blueSoft : c.coralSoft,
              borderRadius: BorderRadius.circular(13),
            ),
            child: Icon(send ? LucideIcons.arrowUpRight : LucideIcons.arrowDownToLine,
                size: 20, color: send ? c.blueText : c.coralText),
          ),
          const SizedBox(width: 12),
          Expanded(
            child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text(title,
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: ts(15, FontWeight.w600, c.ink, height: 1.25)),
              Text(transferMeta(t),
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: ts(13, FontWeight.w400, t.status.isBusy || t.status == TransferStatus.done ? c.ink2 : stateColor, height: 1.3)),
            ]),
          ),
          if (canOpen) ...[
            const SizedBox(width: 4),
            PIconButton(
              icon: LucideIcons.folderOpen,
              tooltip: 'Abrir',
              onPressed: () => openReceived(context, t),
            ),
          ],
          if (busy && t.status == TransferStatus.active)
            PIconButton(
              icon: LucideIcons.x,
              tooltip: 'Cancelar',
              onPressed: () => AppScope.of(context).engine.cancelTransfer(t.id),
            ),
        ]),
        if (busy) ...[
          const SizedBox(height: 10),
          Padding(
            padding: const EdgeInsets.only(left: 54),
            child: Column(children: [
              PProgress(
                  height: 8,
                  coral: !send,
                  value: t.status == TransferStatus.active && t.total > 0 ? pctOf(t.done, t.total) : null),
              const SizedBox(height: 6),
              Row(mainAxisAlignment: MainAxisAlignment.spaceBetween, children: [
                Text(t.status == TransferStatus.active ? '${fmtBytes(t.done)} de ${fmtBytes(t.total)}' : '',
                    style: ts(12.5, FontWeight.w600, c.ink2)),
                Text(speedText(t), style: ts(12.5, FontWeight.w600, c.ink2)),
              ]),
            ]),
          ),
        ],
      ]),
    );
  }
}

String speedText(Transfer t) => t.status == TransferStatus.active && t.speed > 0
    ? '${fmtBytes(t.speed)}/s · faltan ${fmtEta(t.eta)}'
    : '';

Future<void> openReceived(BuildContext context, Transfer t) async {
  final res = await OpenFilex.open(t.reveal);
  if (res.type != ResultType.done && context.mounted) {
    showToast(context, 'Se guardó en ${t.dest}', kind: ToastKind.info);
  }
}
