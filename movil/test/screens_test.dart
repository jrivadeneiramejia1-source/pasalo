import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:pasalo_core/pasalo_core.dart';
import 'package:path/path.dart' as p;

import 'support.dart';

void main() {
  testWidgets('Inicio: pide el permiso y lleva a Enviar y Recibir', (tester) async {
    final h = await boot(tester);
    await h.show();
    expect(find.text('Pásalo'), findsWidgets);
    expect(find.text('Pasa archivos entre tus equipos'), findsOneWidget);
    expect(find.text('Permite el acceso a tus archivos'), findsOneWidget);
    await expectLater(find.byType(MaterialApp), matchesGoldenFile('goldens/01_inicio_claro.png'));

    await tester.tap(find.text('Permitir'));
    await tester.pump(const Duration(milliseconds: 200));
    await tester.runAsync(() => Future<void>.delayed(const Duration(milliseconds: 50)));
    await tester.pump(const Duration(milliseconds: 200));
    expect(h.platform.askedAllFiles, 1);
    expect(find.text('Permite el acceso a tus archivos'), findsNothing);
    await h.close();
  });

  testWidgets('Inicio oscuro y con actividad reciente', (tester) async {
    final h = await boot(tester, allFiles: true, brightness: Brightness.dark);
    h.engine.transfers.addAll([
      fakeTransfer(dir: TransferDir.send, peer: 'PC-OFICINA', status: TransferStatus.done, total: 482 * 1024 * 1024, files: 12),
      fakeTransfer(dir: TransferDir.recv, peer: 'Xiaomi de Laura', status: TransferStatus.done, total: 3 * 1024 * 1024, files: 1, reveal: '/x/foto.jpg'),
      fakeTransfer(dir: TransferDir.send, peer: 'PC-OFICINA', status: TransferStatus.rejected),
    ]);
    await h.show();
    await tester.drag(find.byType(ListView), const Offset(0, -500));
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.text('ACTIVIDAD RECIENTE'), findsOneWidget);
    await expectLater(find.byType(MaterialApp), matchesGoldenFile('goldens/02_inicio_oscuro.png'));
    await h.close();
  });

  testWidgets('Enviar: vacío, con archivos y equipos', (tester) async {
    final h = await boot(tester, allFiles: true);
    await h.show();
    await tester.tap(find.byKey(const ValueKey('go-send')));
    await nav(tester);
    expect(find.text('Elige lo que quieres enviar'), findsOneWidget);
    expect(find.text('Buscando equipos cerca…'), findsOneWidget);
    expect(h.engine.scanning, isTrue);
    await expectLater(find.byType(MaterialApp), matchesGoldenFile('goldens/03_enviar_vacio.png'));

    final src = Directory(p.join(h.platform.root.path, 'src'))..createSync();
    File(p.join(src.path, 'Foto de la boda.jpg')).writeAsBytesSync(List.filled(3 * 1024 * 1024, 1));
    File(p.join(src.path, 'Informe mensual.pdf')).writeAsBytesSync(List.filled(820 * 1024, 2));
    Directory(p.join(src.path, 'Proyecto web')).createSync();
    File(p.join(src.path, 'Proyecto web', 'index.html')).writeAsBytesSync(List.filled(2000, 3));
    await tester.runAsync(() async {
      h.engine.addPaths([
        p.join(src.path, 'Foto de la boda.jpg'),
        p.join(src.path, 'Informe mensual.pdf'),
        p.join(src.path, 'Proyecto web'),
      ]);
      await Future<void>.delayed(const Duration(milliseconds: 200));
    });
    h.engine.rememberDevice(fakeDevice('PC-OFICINA', 'windows', '192.168.1.25'));
    h.engine.rememberDevice(fakeDevice('Xiaomi de Laura', 'android', '192.168.1.40'));
    await tester.pump(const Duration(milliseconds: 400));
    await tester.runAsync(() => Future<void>.delayed(const Duration(milliseconds: 100)));
    await tester.pump(const Duration(milliseconds: 200));
    expect(find.text('3 elementos', findRichText: false, skipOffstage: false), findsNothing);
    expect(find.textContaining('3 elementos'), findsOneWidget);
    expect(find.text('PC-OFICINA'), findsOneWidget);
    await expectLater(find.byType(MaterialApp), matchesGoldenFile('goldens/04_enviar_equipos.png'));
    await h.close();
  });

  testWidgets('Enviar de punta a punta: esperando, enviando y listo', (tester) async {
    final h = await boot(tester, allFiles: true);
    final rx = (await tester.runAsync(() => startReceiver('PC-OFICINA', ask: true)))!;
    try {
      await tester.runAsync(() => h.engine.addManual('127.0.0.1:${rx.engine.peerPort}'));
      final src = File(p.join(h.platform.root.path, 'Informe mensual.pdf'))
        ..writeAsBytesSync(List.filled(900 * 1024, 7));
      h.engine.addPaths([src.path]);
      await h.show();
      await tester.tap(find.byKey(const ValueKey('go-send')));
      await nav(tester);
      expect(find.text('PC-OFICINA'), findsOneWidget);

      await tester.tap(find.text('PC-OFICINA'));
      await until(tester, () => rx.engine.incoming.isNotEmpty, what: 'solicitud en el receptor');
      await tester.pump(const Duration(milliseconds: 200));
      expect(find.text('Esperando a PC-OFICINA…'), findsOneWidget);
      await expectLater(find.byType(MaterialApp), matchesGoldenFile('goldens/05_enviar_esperando.png'));

      rx.engine.respondIncoming(rx.engine.incoming.first.id, true);
      await until(tester, () => h.engine.transfers.first.status == TransferStatus.done, ms: 40000, what: 'envío terminado');
      await tester.pump(const Duration(milliseconds: 300));
      expect(find.text('¡Listo! Enviado a PC-OFICINA'), findsOneWidget);
      expect(find.text('Terminar'), findsOneWidget);
      await expectLater(find.byType(MaterialApp), matchesGoldenFile('goldens/06_enviar_listo.png'));
      expect(File(p.join(rx.dest.path, 'Informe mensual.pdf')).lengthSync(), 900 * 1024);

      await tester.tap(find.text('Terminar'));
      await nav(tester);
      expect(h.engine.selection, isEmpty);
      expect(find.text('Pasa archivos entre tus equipos'), findsOneWidget);
    } finally {
      await h.close();
      await tester.runAsync(() => rx.engine.stop());
      rx.root.deleteSync(recursive: true);
    }
  });

  testWidgets('Enviar: si el otro equipo rechaza se puede reintentar', (tester) async {
    final h = await boot(tester, allFiles: true);
    final rx = (await tester.runAsync(() => startReceiver('PC-OFICINA', ask: true)))!;
    try {
      await tester.runAsync(() => h.engine.addManual('127.0.0.1:${rx.engine.peerPort}'));
      final src = File(p.join(h.platform.root.path, 'a.txt'))..writeAsBytesSync([1, 2, 3]);
      h.engine.addPaths([src.path]);
      await h.show();
      await tester.tap(find.byKey(const ValueKey('go-send')));
      await nav(tester);
      await tester.tap(find.text('PC-OFICINA'));
      await until(tester, () => rx.engine.incoming.isNotEmpty, what: 'solicitud');
      rx.engine.respondIncoming(rx.engine.incoming.first.id, false);
      await until(tester, () => h.engine.transfers.first.status == TransferStatus.rejected, what: 'rechazo');
      await tester.pump(const Duration(milliseconds: 300));
      expect(find.text('PC-OFICINA rechazó el envío'), findsOneWidget);
      await expectLater(find.byType(MaterialApp), matchesGoldenFile('goldens/07_enviar_rechazado.png'));
      expect(find.text('Reintentar'), findsOneWidget);

      // reintentar: ahora aceptan
      await tester.tap(find.text('Reintentar'));
      await until(tester, () => rx.engine.incoming.isNotEmpty, what: 'segunda solicitud');
      rx.engine.respondIncoming(rx.engine.incoming.first.id, true);
      await until(tester, () => h.engine.transfers.first.status == TransferStatus.done, what: 'envío');
      expect(File(p.join(rx.dest.path, 'a.txt')).readAsBytesSync(), [1, 2, 3]);
    } finally {
      await h.close();
      await tester.runAsync(() => rx.engine.stop());
      rx.root.deleteSync(recursive: true);
    }
  });

  testWidgets('Recibir: en espera, recibiendo y con archivos recibidos', (tester) async {
    final h = await boot(tester, allFiles: true);
    await h.show();
    await tester.tap(find.byKey(const ValueKey('go-receive')));
    await nav(tester);
    expect(h.engine.receiving, isTrue);
    expect(find.text('Listo para recibir'), findsOneWidget);
    expect(find.textContaining('Samsung Galaxy A15', findRichText: true), findsWidgets);
    expect(find.text('Descargas'), findsOneWidget);
    expect(find.byKey(const ValueKey('dest-path')), findsOneWidget);
    await expectLater(find.byType(MaterialApp), matchesGoldenFile('goldens/08_recibir_espera.png'));
    await tester.dragUntilVisible(find.text('Todavía no has recibido nada en esta sesión.'),
        find.byType(ListView), const Offset(0, -200));
    await tester.drag(find.byType(ListView), const Offset(0, 3000));
    await tester.pump(const Duration(milliseconds: 100));

    // llega algo en curso y algo ya recibido
    final live = fakeTransfer(
        dir: TransferDir.recv, peer: 'PC-OFICINA', total: 482 * 1024 * 1024, done: 180 * 1024 * 1024,
        files: 12, current: 'Fotos/Boda/IMG_20260112_1830.jpg', speed: 14.5 * 1024 * 1024, eta: 21);
    h.engine.transfers.insertAll(0, [
      live,
      fakeTransfer(dir: TransferDir.recv, peer: 'Xiaomi de Laura', status: TransferStatus.done, total: 3 * 1024 * 1024, reveal: '/x/foto.jpg'),
      fakeTransfer(dir: TransferDir.recv, peer: 'PC-OFICINA', status: TransferStatus.error, err: 'No hay espacio suficiente en el teléfono'),
    ]);
    h.engine.touch();
    await refresh(tester);
    expect(find.text('Recibiendo de PC-OFICINA'), findsOneWidget);
    expect(find.text('Cancelar'), findsOneWidget);
    await expectLater(find.byType(MaterialApp), matchesGoldenFile('goldens/09_recibir_en_curso.png'));

    // dejar de recibir y salir apaga el modo Recibir
    await tester.ensureVisible(find.text('Dejar de recibir'));
    await tester.pump(const Duration(milliseconds: 100));
    await tester.tap(find.text('Dejar de recibir'));
    await refresh(tester);
    expect(h.engine.receiving, isFalse);
    expect(find.text('Recibir en pausa'), findsOneWidget);
    await tester.ensureVisible(find.text('Volver a recibir'));
    await tester.pump(const Duration(milliseconds: 100));
    await tester.tap(find.text('Volver a recibir'));
    await refresh(tester);
    expect(h.engine.receiving, isTrue);
    await tester.drag(find.byType(ListView), const Offset(0, 3000));
    await tester.pump(const Duration(milliseconds: 200));
    await tester.tap(find.byTooltip('Volver'));
    await nav(tester);
    await refresh(tester);
    expect(h.engine.receiving, isFalse);
    await h.close();
  });

  testWidgets('Recibir sin permiso: avisa y usa la carpeta interna', (tester) async {
    final h = await boot(tester);
    await h.show();
    await tester.ensureVisible(find.byKey(const ValueKey('go-receive')));
    await tester.pump(const Duration(milliseconds: 100));
    await tester.tap(find.byKey(const ValueKey('go-receive')));
    await nav(tester);
    expect(find.textContaining('permite el acceso a tus archivos'), findsOneWidget);
    expect(find.text('Interna de la app'), findsOneWidget);
    expect(find.text('Descargas'), findsNothing);
    await expectLater(find.byType(MaterialApp), matchesGoldenFile('goldens/10_recibir_sin_permiso.png'));
    await h.close();
  });

  testWidgets('Solicitud entrante: pregunta, y se cierra sola si el otro se va', (tester) async {
    final h = await boot(tester, allFiles: true);
    await h.show();
    await tester.tap(find.byKey(const ValueKey('go-receive')));
    await nav(tester);
    final tx = (await tester.runAsync(() => startReceiver('Xiaomi de Laura')))!;
    try {
      final src = File(p.join(h.platform.root.path, 'Foto.jpg'))..writeAsBytesSync(List.filled(3000, 5));
      tx.engine.addPaths([src.path]);
      // el receptor "tx" actúa de emisor: se lo ofrece al teléfono
      final port = h.engine.peerPort;
      await tester.runAsync(() => tx.engine.addManual('127.0.0.1:$port'));
      final t = tx.engine.startSend(h.engine.cfg.deviceId);
      await until(tester, () => h.engine.incoming.isNotEmpty, what: 'solicitud entrante');
      await nav(tester);
      expect(find.textContaining('quiere enviarte un archivo', findRichText: true), findsOneWidget);
      expect(find.text('Foto.jpg'), findsOneWidget);
      await expectLater(find.byType(MaterialApp), matchesGoldenFile('goldens/11_solicitud_entrante.png'));

      await tester.tap(find.text('Aceptar'));
      await until(tester, () => t.status == TransferStatus.done, what: 'transferencia');
      await tester.pump(const Duration(milliseconds: 500));
      expect(find.textContaining('quiere enviarte', findRichText: true), findsNothing);
      expect(File(p.join(h.engine.cfg.destDir, 'Foto.jpg')).lengthSync(), 3000);
    } finally {
      await tester.pumpWidget(const SizedBox());
      await h.close();
      await tester.runAsync(() => tx.engine.stop());
      tx.root.deleteSync(recursive: true);
    }
  });

  testWidgets('Ajustes: cambia el nombre y muestra el registro', (tester) async {
    final h = await boot(tester, allFiles: true);
    await h.show();
    await tester.tap(find.byTooltip('Ajustes'));
    await nav(tester);
    expect(find.text('Ajustes'), findsOneWidget);
    expect(find.text('Permitido. Puedes enviar carpetas y guardar en Descargas.'), findsOneWidget);
    await tester.enterText(find.byKey(const ValueKey('name-field')), 'Teléfono de Jeiler');
    await tester.tap(find.text('Guardar'));
    await tester.pump(const Duration(milliseconds: 100));
    await tester.runAsync(() => Future<void>.delayed(const Duration(milliseconds: 100)));
    await tester.pump(const Duration(milliseconds: 100));
    expect(h.engine.cfg.deviceName, 'Teléfono de Jeiler');
    await expectLater(find.byType(MaterialApp), matchesGoldenFile('goldens/12_ajustes.png'));
    await h.close();
  });
}
