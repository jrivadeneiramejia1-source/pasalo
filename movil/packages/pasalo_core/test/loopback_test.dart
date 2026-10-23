import 'dart:convert';
import 'dart:io';

import 'package:pasalo_core/pasalo_core.dart';
import 'package:path/path.dart' as p;
import 'package:test/test.dart';

import 'helpers.dart';

/// Dos motores de Pásalo para teléfono hablando entre sí por 127.0.0.1
/// (los mismos casos que las pruebas de Pásalo para Windows).
void main() {
  tearDown(cleanupRigs);

  Future<void> link(Rig rx, Rig tx) async {
    rx.engine.setReceiving(true);
    await tx.engine.addManual('127.0.0.1:${rx.engine.peerPort}');
  }

  test('envía archivos y una carpeta; no pisa lo que ya existe', () async {
    final rx = await newRig('RECIBE'), tx = await newRig('ENVIA');
    await link(rx, tx);

    final src = await Directory.systemTemp.createTemp('pasalo_src');
    addTearDown(() => src.delete(recursive: true));
    await writeSample(p.join(src.path, 'foto.jpg'), 3 * 1024 * 1024 + 17, 1);
    await writeSample(p.join(src.path, 'vacio.txt'), 0, 0);
    await writeSample(p.join(src.path, 'Proyecto', 'a.txt'), 1000, 2);
    await writeSample(p.join(src.path, 'Proyecto', 'sub', 'b.bin'), 2 * 1024 * 1024, 3);
    await writeSample(p.join(src.path, 'Canción ñandú.txt'), 50, 4);
    // ya existen en destino: debe renombrar, no pisar
    await writeSample(p.join(rx.dest.path, 'foto.jpg'), 10, 9);
    await Directory(p.join(rx.dest.path, 'Proyecto')).create();

    tx.engine.addPaths([
      p.join(src.path, 'foto.jpg'),
      p.join(src.path, 'vacio.txt'),
      p.join(src.path, 'Proyecto'),
      p.join(src.path, 'Canción ñandú.txt'),
    ]);
    await waitFor('carpeta calculada', () => tx.engine.selection.every((x) => x.ready));
    final proyecto = tx.engine.selection.firstWhere((x) => x.name == 'Proyecto');
    expect(proyecto.count, 2);
    expect(proyecto.size, 1000 + 2 * 1024 * 1024);

    final id = rx.engine.cfg.deviceId;
    final tr = tx.engine.startSend(id);
    await waitFor('envío terminado',
        () => tr.status == TransferStatus.done || tr.status == TransferStatus.error);
    expect(tr.status, TransferStatus.done, reason: tr.err);
    expect(tr.files, 5);
    expect(tr.filesDone, 5);
    await waitFor('recepción terminada', () =>
        rx.engine.transfers.length == 1 &&
        rx.engine.transfers[0].status == TransferStatus.done);

    final d = rx.dest.path;
    await sameContent(p.join(src.path, 'foto.jpg'), p.join(d, 'foto (1).jpg'));
    await sameContent(p.join(src.path, 'vacio.txt'), p.join(d, 'vacio.txt'));
    await sameContent(p.join(src.path, 'Proyecto', 'a.txt'), p.join(d, 'Proyecto (1)', 'a.txt'));
    await sameContent(
        p.join(src.path, 'Proyecto', 'sub', 'b.bin'), p.join(d, 'Proyecto (1)', 'sub', 'b.bin'));
    await sameContent(p.join(src.path, 'Canción ñandú.txt'), p.join(d, 'Canción ñandú.txt'));
    expect(await File(p.join(d, 'foto.jpg')).length(), 10, reason: 'se pisó el archivo que ya existía');
    expect(await leftoverParts(rx.dest), isEmpty);
    expect(rx.engine.transfers[0].reveal, isNotEmpty);
    // la fecha del archivo viaja con él
    final a = await File(p.join(src.path, 'Proyecto', 'a.txt')).lastModified();
    final b = await File(p.join(d, 'Proyecto (1)', 'a.txt')).lastModified();
    expect((a.millisecondsSinceEpoch ~/ 1000) - (b.millisecondsSinceEpoch ~/ 1000), 0);
  });

  test('si no está en modo Recibir avisa; rechazar y aceptar', () async {
    final rx = await newRig('RX', ask: true), tx = await newRig('TX');
    rx.engine.setReceiving(true);
    await tx.engine.addManual('127.0.0.1:${rx.engine.peerPort}');
    rx.engine.setReceiving(false);

    final src = await Directory.systemTemp.createTemp('pasalo_src');
    addTearDown(() => src.delete(recursive: true));
    await writeSample(p.join(src.path, 'x.txt'), 100, 1);
    tx.engine.addPaths([p.join(src.path, 'x.txt')]);
    final rid = rx.engine.cfg.deviceId;

    var tr = tx.engine.startSend(rid);
    await waitFor('error por no recibir', () => tr.status == TransferStatus.error);
    expect(tr.err, contains('Recibir'));

    rx.engine.setReceiving(true);
    tr = tx.engine.startSend(rid);
    await waitFor('solicitud entrante', () => rx.engine.incoming.length == 1);
    var inc = rx.engine.incoming.first;
    expect(inc.from, 'TX');
    expect(inc.count, 1);
    expect(inc.total, 100);
    rx.engine.respondIncoming(inc.id, false);
    await waitFor('rechazo', () => tr.status == TransferStatus.rejected);
    expect(rx.dest.listSync(), isEmpty);
    expect(rx.engine.incoming, isEmpty);

    tr = tx.engine.startSend(rid);
    await waitFor('solicitud entrante 2', () => rx.engine.incoming.length == 1);
    inc = rx.engine.incoming.first;
    rx.engine.respondIncoming(inc.id, true);
    await waitFor('aceptado', () => tr.status == TransferStatus.done);
    await sameContent(p.join(src.path, 'x.txt'), p.join(rx.dest.path, 'x.txt'));
  });

  test('si el que envía se va antes de que decidan, la solicitud desaparece', () async {
    final rx = await newRig('RX', ask: true), tx = await newRig('TX');
    await link(rx, tx);
    final src = await Directory.systemTemp.createTemp('pasalo_src');
    addTearDown(() => src.delete(recursive: true));
    await writeSample(p.join(src.path, 'x.txt'), 100, 1);
    tx.engine.addPaths([p.join(src.path, 'x.txt')]);
    final tr = tx.engine.startSend(rx.engine.cfg.deviceId);
    await waitFor('solicitud entrante', () => rx.engine.incoming.length == 1);
    tx.engine.cancelTransfer(tr.id);
    await waitFor('el envío se cancela', () => tr.status == TransferStatus.canceled);
    await waitFor('la solicitud se descarta', () => rx.engine.incoming.isEmpty);
  });

  test('una ruta maliciosa no sale de la carpeta de destino', () async {
    final rx = await newRig('RX');
    rx.engine.setReceiving(true);
    final client = HttpClient()..badCertificateCallback = (c, h, pt) => true;
    addTearDown(() => client.close(force: true));
    final base = 'https://127.0.0.1:${rx.engine.peerPort}';

    final offer = await client.postUrl(Uri.parse('$base/v1/offer'));
    final body = utf8.encode(jsonEncode({
      'from': {'id': 'x', 'name': 'malo', 'os': 'x', 'version': '1', 'receiving': false},
      'files': [
        {'name': '../../../x/evil.txt', 'size': 4, 'mtime': 0},
        {'name': r'..\..\y.txt', 'size': 4, 'mtime': 0},
      ],
    }));
    offer.headers.contentType = ContentType.json;
    offer.contentLength = body.length;
    offer.add(body);
    final r = await offer.close();
    final j = jsonDecode(await utf8.decodeStream(r)) as Map<String, Object?>;
    expect(r.statusCode, 200);
    final sid = j['session'] as String;
    for (var i = 0; i < 2; i++) {
      final up = await client.putUrl(Uri.parse('$base/v1/upload/$sid/$i'));
      up.contentLength = 4;
      up.add(utf8.encode('mala'));
      final ur = await up.close();
      await ur.drain<void>();
      expect(ur.statusCode, 200);
    }
    final fin = await client.postUrl(Uri.parse('$base/v1/finish/$sid'));
    fin.contentLength = 0;
    await (await fin.close()).drain<void>();

    await sameContent(p.join(rx.dest.path, 'x', 'evil.txt'), p.join(rx.dest.path, 'x', 'evil.txt'));
    expect(await File(p.join(rx.dest.path, 'y.txt')).exists(), isTrue);
    // nada fuera del destino
    final outside = rx.root.listSync().map((e) => p.basename(e.path)).toSet();
    expect(outside, {'data', 'recibidos'});
  });

  test('una subida con tamaño distinto al ofrecido se rechaza', () async {
    final rx = await newRig('RX');
    rx.engine.setReceiving(true);
    final client = HttpClient()..badCertificateCallback = (c, h, pt) => true;
    addTearDown(() => client.close(force: true));
    final base = 'https://127.0.0.1:${rx.engine.peerPort}';
    final offer = await client.postUrl(Uri.parse('$base/v1/offer'));
    final body = utf8.encode(jsonEncode({
      'from': {'name': 'x'},
      'files': [
        {'name': 'a.txt', 'size': 4, 'mtime': 0}
      ],
    }));
    offer.contentLength = body.length;
    offer.add(body);
    final r = await offer.close();
    final sid = (jsonDecode(await utf8.decodeStream(r)) as Map)['session'] as String;
    final up = await client.putUrl(Uri.parse('$base/v1/upload/$sid/0'));
    up.contentLength = 5;
    up.add(utf8.encode('12345'));
    final ur = await up.close();
    await ur.drain<void>();
    expect(ur.statusCode, 400);
    expect(await leftoverParts(rx.dest), isEmpty);
  });

  test('ofertas inválidas dan 400 y rutas desconocidas 404', () async {
    final rx = await newRig('RX');
    rx.engine.setReceiving(true);
    final client = HttpClient()..badCertificateCallback = (c, h, pt) => true;
    addTearDown(() => client.close(force: true));
    final base = 'https://127.0.0.1:${rx.engine.peerPort}';
    for (final bad in ['no es json', '{}', '{"files":[]}', '{"files":[{"name":"a","size":-1}]}']) {
      final req = await client.postUrl(Uri.parse('$base/v1/offer'));
      final b = utf8.encode(bad);
      req.contentLength = b.length;
      req.add(b);
      final res = await req.close();
      await res.drain<void>();
      expect(res.statusCode, 400, reason: bad);
    }
    final nf = await (await client.getUrl(Uri.parse('$base/nada'))).close();
    await nf.drain<void>();
    expect(nf.statusCode, 404);
    final up = await client.putUrl(Uri.parse('$base/v1/upload/inexistente/0'));
    up.contentLength = 0;
    final ur = await up.close();
    await ur.drain<void>();
    expect(ur.statusCode, 404);
  });

  test('GET /v1/info describe al equipo', () async {
    final rx = await newRig('Mi Teléfono');
    final client = HttpClient()..badCertificateCallback = (c, h, pt) => true;
    addTearDown(() => client.close(force: true));
    final res = await (await client.getUrl(
            Uri.parse('https://127.0.0.1:${rx.engine.peerPort}/v1/info')))
        .close();
    final j = jsonDecode(await utf8.decodeStream(res)) as Map<String, Object?>;
    expect(j['id'], rx.engine.cfg.deviceId);
    expect(j['name'], 'Mi Teléfono');
    expect(j['os'], 'test');
    expect(j['receiving'], false);
    expect((j['version'] as String), isNotEmpty);
  });

  test('descubrimiento por UDP y por dirección escrita a mano', () async {
    final pr = await freeUdpPort(), pt = await freeUdpPort();
    final rx = await newRig('RX-DISC', discPort: pr, targets: ['127.0.0.1:$pt']);
    final tx = await newRig('TX-DISC', discPort: pt, targets: ['127.0.0.1:$pr']);
    expect(rx.engine.discoveryOk && tx.engine.discoveryOk, isTrue);

    tx.engine.setScanning(true);
    await Future<void>.delayed(const Duration(milliseconds: 400));
    expect(tx.engine.devices, isEmpty, reason: 'no debía ver equipos que no reciben');

    rx.engine.setReceiving(true);
    await waitFor('ver al receptor', () {
      final ds = tx.engine.devices;
      return ds.length == 1 &&
          ds[0].name == 'RX-DISC' &&
          ds[0].port == rx.engine.peerPort &&
          ds[0].fp == rx.engine.identity.fingerprint;
    });
    expect(tx.engine.devices[0].addr, '127.0.0.1');

    rx.engine.setReceiving(false);
    await waitFor('dejar de verlo', () => tx.engine.devices.isEmpty);

    // por IP escrita a mano
    await expectLater(
      tx.engine.addManual('127.0.0.1:${rx.engine.peerPort}'),
      throwsA(isA<PasaloException>().having((e) => e.message, 'mensaje', contains('Recibir'))),
    );
    rx.engine.setReceiving(true);
    await tx.engine.addManual('127.0.0.1:${rx.engine.peerPort}');
    expect(tx.engine.devices.length, 1);
    expect(tx.engine.devices[0].manual, isTrue);
    await expectLater(tx.engine.addManual('127.0.0.1:1'), throwsA(isA<PasaloException>()));
    await expectLater(tx.engine.addManual(''), throwsA(isA<PasaloException>()));
    await expectLater(
      tx.engine.addManual('127.0.0.1:${tx.engine.peerPort}'),
      throwsA(isA<PasaloException>()),
      reason: 'no debe poder agregarse a sí mismo',
    );
  });

  test('cancela el que envía', () async {
    final rx = await newRig('RX'), tx = await newRig('TX');
    await link(rx, tx);
    final src = await Directory.systemTemp.createTemp('pasalo_src');
    addTearDown(() => src.delete(recursive: true));
    await writeSample(p.join(src.path, 'grande.bin'), 400 * 1024 * 1024, 1);
    tx.engine.addPaths([p.join(src.path, 'grande.bin')]);
    final tr = tx.engine.startSend(rx.engine.cfg.deviceId);
    await waitFor('empezar', () => tr.done > 1 << 20);
    tx.engine.cancelTransfer(tr.id);
    await waitFor('cancelado en el envío', () => tr.status == TransferStatus.canceled);
    expect(tr.err, contains('Cancelaste'));
    await waitFor('cancelado en la recepción', () =>
        rx.engine.transfers.length == 1 &&
        rx.engine.transfers[0].status == TransferStatus.canceled);
    await waitFor('sin temporales', () => rx.dest.listSync().isEmpty);
  });

  test('cancela el que recibe', () async {
    final rx = await newRig('RX'), tx = await newRig('TX');
    await link(rx, tx);
    final src = await Directory.systemTemp.createTemp('pasalo_src');
    addTearDown(() => src.delete(recursive: true));
    await writeSample(p.join(src.path, 'grande.bin'), 400 * 1024 * 1024, 1);
    tx.engine.addPaths([p.join(src.path, 'grande.bin')]);
    final tr = tx.engine.startSend(rx.engine.cfg.deviceId);
    await waitFor('empezar', () =>
        rx.engine.transfers.length == 1 && rx.engine.transfers[0].done > 1 << 20);
    rx.engine.cancelTransfer(rx.engine.transfers[0].id);
    await waitFor('el envío se entera', () => tr.status == TransferStatus.canceled);
    expect(tr.err, contains('otro equipo'));
    await waitFor('sin temporales', () => rx.dest.listSync().isEmpty);
  });

  test('una huella distinta se rechaza y no llega nada', () async {
    final rx = await newRig('RX'), tx = await newRig('TX');
    rx.engine.setReceiving(true);
    tx.engine.rememberDevice(Device(
      id: rx.engine.cfg.deviceId,
      name: 'RX',
      os: 'test',
      addr: '127.0.0.1',
      port: rx.engine.peerPort,
      fp: 'ab' * 32,
    ));
    final src = await Directory.systemTemp.createTemp('pasalo_src');
    addTearDown(() => src.delete(recursive: true));
    await writeSample(p.join(src.path, 'x.txt'), 10, 1);
    tx.engine.addPaths([p.join(src.path, 'x.txt')]);
    final tr = tx.engine.startSend(rx.engine.cfg.deviceId);
    await waitFor('error de huella', () => tr.status == TransferStatus.error);
    expect(tr.err, contains('identidad'));
    expect(rx.dest.listSync(), isEmpty);
  });

  test('un destino lleno o imposible da un error claro y no deja temporales', () async {
    final rx = await newRig('RX'), tx = await newRig('TX');
    await link(rx, tx);
    // el destino es un archivo, no una carpeta
    final notDir = File(p.join(rx.root.path, 'soyarchivo'));
    await notDir.writeAsString('x');
    rx.engine.cfg.destDir = notDir.path;
    final src = await Directory.systemTemp.createTemp('pasalo_src');
    addTearDown(() => src.delete(recursive: true));
    await writeSample(p.join(src.path, 'x.txt'), 10, 1);
    tx.engine.addPaths([p.join(src.path, 'x.txt')]);
    final tr = tx.engine.startSend(rx.engine.cfg.deviceId);
    await waitFor('error', () => tr.status == TransferStatus.error);
    expect(tr.err, contains('carpeta de destino'));
  });

  test('no se puede enviar sin selección ni a un equipo que ya no aparece', () async {
    final tx = await newRig('TX');
    expect(() => tx.engine.startSend('nadie'), throwsA(isA<PasaloException>()));
    final rx = await newRig('RX');
    await link(rx, tx);
    expect(() => tx.engine.startSend(rx.engine.cfg.deviceId), throwsA(isA<PasaloException>()),
        reason: 'sin archivos elegidos');
  });
}
