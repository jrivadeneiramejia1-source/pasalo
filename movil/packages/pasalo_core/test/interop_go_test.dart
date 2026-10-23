@Timeout(Duration(minutes: 6))
library;

import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:pasalo_core/pasalo_core.dart';
import 'package:path/path.dart' as p;
import 'package:test/test.dart';

import 'helpers.dart';

/// Prueba el núcleo del teléfono contra el Pásalo REAL (el de Go, el mismo código
/// que usa el de Windows), en los dos sentidos. Compila el de la raíz del
/// repositorio, o usa el que indique PASALO_GO_BIN.
class GoPasalo {
  GoPasalo._(this.proc, this.base, this.token, this.peerPort, this.discPort, this.dest);

  final Process proc;
  final String base;
  final String token;
  final int peerPort;
  final int discPort;
  final Directory dest;
  final _http = HttpClient();

  static Future<GoPasalo> start(
    String bin,
    Directory root, {
    required int peerPort,
    required int discPort,
    required int dartDiscPort,
    String name = 'PC-WINDOWS',
  }) async {
    final data = Directory(p.join(root.path, 'go-data'));
    final dest = Directory(p.join(root.path, 'go-recibidos'));
    await dest.create(recursive: true);
    final proc = await Process.start(bin, [
      '--no-window',
      '--data', data.path,
      '--ui-port', '0',
      '--port', '$peerPort',
      '--disc-port', '$discPort',
      '--disc-targets', '127.0.0.1:$dartDiscPort',
    ]);
    final lines = proc.stdout.transform(utf8.decoder).transform(const LineSplitter());
    final it = StreamIterator(lines);
    String next() => it.current;
    Future<String> take() async {
      if (!await it.moveNext().timeout(const Duration(seconds: 15))) {
        throw StateError('Pásalo (Go) terminó sin imprimir la dirección');
      }
      return next();
    }

    final url = await take();
    final token = await take();
    unawaited(proc.stderr.drain<void>());
    unawaited(() async {
      while (await it.moveNext()) {}
    }());
    final g = GoPasalo._(proc, url.endsWith('/') ? url.substring(0, url.length - 1) : url,
        token, peerPort, discPort, dest);
    await g.post('settings', {'name': name, 'askConfirm': false});
    await g.post('dest', {'path': dest.path});
    return g;
  }

  Future<Map<String, Object?>> post(String path, Map<String, Object?> body) =>
      _call('POST', path, body);

  Future<Map<String, Object?>> state() => _call('GET', 'state', null);

  Future<Map<String, Object?>> _call(String method, String path, Map<String, Object?>? body) async {
    final req = await _http.openUrl(method, Uri.parse('$base/api/$path'));
    req.headers.set('X-Pasalo-Token', token);
    if (body != null) {
      final b = utf8.encode(jsonEncode(body));
      req.headers.contentType = ContentType.json;
      req.contentLength = b.length;
      req.add(b);
    }
    final res = await req.close();
    final text = await utf8.decodeStream(res);
    final j = text.isEmpty ? <String, Object?>{} : jsonDecode(text) as Map<String, Object?>;
    if (res.statusCode != 200) {
      throw StateError('Pásalo (Go) /api/$path -> ${res.statusCode} ${j['error']}');
    }
    return j;
  }

  Future<List<Map<String, Object?>>> transfers() async =>
      ((await state())['transfers'] as List).cast<Map<String, Object?>>();

  Future<void> stop() async {
    _http.close(force: true);
    proc.kill();
    await proc.exitCode.timeout(const Duration(seconds: 5), onTimeout: () {
      proc.kill(ProcessSignal.sigkill);
      return -1;
    });
  }
}

Future<String?> _goBinary() async {
  final env = Platform.environment['PASALO_GO_BIN'];
  if (env != null && env.isNotEmpty) return File(env).existsSync() ? env : null;
  // raíz del repositorio de Pásalo: movil/packages/pasalo_core -> ../../..
  final repo = Directory(p.normalize(p.join(Directory.current.path, '..', '..', '..')));
  if (!File(p.join(repo.path, 'go.mod')).existsSync()) return null;
  final out = p.join(Directory.systemTemp.path, 'pasalo-go-interop');
  final r = await Process.run('go', ['build', '-o', out, '.'], workingDirectory: repo.path);
  if (r.exitCode != 0) {
    stderr.writeln('no pude compilar Pásalo (Go): ${r.stderr}');
    return null;
  }
  return out;
}

void main() {
  String? bin;
  late Directory goRoot;
  GoPasalo? go;

  setUpAll(() async {
    bin = await _goBinary();
  });

  setUp(() async {
    if (bin == null) markTestSkipped('no hay Pásalo (Go) para probar; define PASALO_GO_BIN');
  });

  tearDown(() async {
    await go?.stop();
    go = null;
    await cleanupRigs();
    try {
      await goRoot.delete(recursive: true);
    } on Object {
      // ya no estaba
    }
  });

  Future<(GoPasalo, Rig)> pair({String dartName = 'TELEFONO', bool dartAsks = false}) async {
    goRoot = await Directory.systemTemp.createTemp('pasalo_go_');
    final goPeer = await freeUdpPort(); // un puerto libre cualquiera sirve también para TCP
    final goDisc = await freeUdpPort();
    final dartDisc = await freeUdpPort();
    final g = await GoPasalo.start(bin!, goRoot,
        peerPort: goPeer, discPort: goDisc, dartDiscPort: dartDisc);
    go = g;
    final r = await newRig(dartName,
        discPort: dartDisc, targets: ['127.0.0.1:$goDisc'], ask: dartAsks);
    return (g, r);
  }

  Future<Directory> sampleFiles() async {
    final src = await Directory.systemTemp.createTemp('pasalo_src');
    addTearDown(() => src.delete(recursive: true));
    await writeSample(p.join(src.path, 'foto.jpg'), 3 * 1024 * 1024 + 17, 1);
    await writeSample(p.join(src.path, 'vacío.txt'), 0, 0);
    await writeSample(p.join(src.path, 'Mi Proyecto', 'a.txt'), 1000, 2);
    await writeSample(p.join(src.path, 'Mi Proyecto', 'sub', 'b.bin'), 2 * 1024 * 1024, 3);
    await writeSample(p.join(src.path, 'Canción ñandú.txt'), 50, 4);
    return src;
  }

  test('TELÉFONO -> WINDOWS: envía archivos y carpeta', () async {
    final (g, r) = await pair();
    await g.post('receive', {'on': true});
    await r.engine.addManual('127.0.0.1:${g.peerPort}');
    expect(r.engine.devices.single.name, 'PC-WINDOWS');
    expect(r.engine.devices.single.os, anyOf('linux', 'windows', 'darwin'));

    final src = await sampleFiles();
    r.engine.addPaths([
      p.join(src.path, 'foto.jpg'),
      p.join(src.path, 'vacío.txt'),
      p.join(src.path, 'Mi Proyecto'),
      p.join(src.path, 'Canción ñandú.txt'),
    ]);
    await waitFor('carpeta calculada', () => r.engine.selection.every((x) => x.ready));
    final tr = r.engine.startSend(r.engine.devices.single.id);
    await waitFor('envío terminado',
        () => tr.status == TransferStatus.done || tr.status == TransferStatus.error);
    expect(tr.status, TransferStatus.done, reason: tr.err);

    final d = g.dest.path;
    await sameContent(p.join(src.path, 'foto.jpg'), p.join(d, 'foto.jpg'));
    await sameContent(p.join(src.path, 'vacío.txt'), p.join(d, 'vacío.txt'));
    await sameContent(p.join(src.path, 'Mi Proyecto', 'a.txt'), p.join(d, 'Mi Proyecto', 'a.txt'));
    await sameContent(
        p.join(src.path, 'Mi Proyecto', 'sub', 'b.bin'), p.join(d, 'Mi Proyecto', 'sub', 'b.bin'));
    await sameContent(p.join(src.path, 'Canción ñandú.txt'), p.join(d, 'Canción ñandú.txt'));
    await waitFor('Windows lo da por recibido', () async {
      final t = await g.transfers();
      return t.length == 1 && t.first['status'] == 'done';
    });
    expect(await leftoverParts(g.dest), isEmpty);
  });

  test('TELÉFONO -> WINDOWS: Windows pregunta, rechaza y luego acepta', () async {
    final (g, r) = await pair();
    await g.post('settings', {'askConfirm': true});
    await g.post('receive', {'on': true});
    await r.engine.addManual('127.0.0.1:${g.peerPort}');
    final src = await sampleFiles();
    r.engine.addPaths([p.join(src.path, 'Canción ñandú.txt')]);
    final id = r.engine.devices.single.id;

    var tr = r.engine.startSend(id);
    late Map<String, Object?> inc;
    await waitFor('solicitud en Windows', () async {
      final l = ((await g.state())['incoming'] as List).cast<Map<String, Object?>>();
      if (l.isEmpty) return false;
      inc = l.first;
      return true;
    });
    expect(inc['from'], 'TELEFONO');
    expect(inc['count'], 1);
    expect(inc['total'], 50);
    await g.post('incoming/respond', {'id': inc['id'], 'accept': false});
    await waitFor('rechazo', () => tr.status == TransferStatus.rejected);

    tr = r.engine.startSend(id);
    await waitFor('solicitud 2', () async =>
        ((await g.state())['incoming'] as List).isNotEmpty);
    final inc2 = (((await g.state())['incoming'] as List).first as Map)['id'];
    await g.post('incoming/respond', {'id': inc2, 'accept': true});
    await waitFor('aceptado', () => tr.status == TransferStatus.done);
    await sameContent(p.join(src.path, 'Canción ñandú.txt'), p.join(g.dest.path, 'Canción ñandú.txt'));
  });

  test('WINDOWS -> TELÉFONO: recibe archivos y carpeta', () async {
    final (g, r) = await pair();
    r.engine.setReceiving(true);
    final src = await sampleFiles();
    await g.post('files/add', {
      'paths': [
        p.join(src.path, 'foto.jpg'),
        p.join(src.path, 'vacío.txt'),
        p.join(src.path, 'Mi Proyecto'),
        p.join(src.path, 'Canción ñandú.txt'),
      ]
    });
    await g.post('manual', {'addr': '127.0.0.1:${r.engine.peerPort}'});
    final devs = ((await g.state())['devices'] as List).cast<Map<String, Object?>>();
    expect(devs.single['name'], 'TELEFONO');
    expect(devs.single['os'], 'test');
    await waitFor('Windows terminó de calcular', () async =>
        ((await g.state())['selection'] as List).every((e) => (e as Map)['ready'] == true));
    await g.post('send', {'deviceId': devs.single['id']});
    await waitFor('envío de Windows', () async {
      final t = await g.transfers();
      return t.isNotEmpty && (t.first['status'] == 'done' || t.first['status'] == 'error');
    });
    final t = (await g.transfers()).first;
    expect(t['status'], 'done', reason: '${t['err']}');

    final d = r.dest.path;
    await sameContent(p.join(src.path, 'foto.jpg'), p.join(d, 'foto.jpg'));
    await sameContent(p.join(src.path, 'vacío.txt'), p.join(d, 'vacío.txt'));
    await sameContent(p.join(src.path, 'Mi Proyecto', 'a.txt'), p.join(d, 'Mi Proyecto', 'a.txt'));
    await sameContent(
        p.join(src.path, 'Mi Proyecto', 'sub', 'b.bin'), p.join(d, 'Mi Proyecto', 'sub', 'b.bin'));
    await sameContent(p.join(src.path, 'Canción ñandú.txt'), p.join(d, 'Canción ñandú.txt'));
    await waitFor('recepción lista', () =>
        r.engine.transfers.length == 1 && r.engine.transfers[0].status == TransferStatus.done);
    expect(r.engine.transfers[0].peer, 'PC-WINDOWS');
    expect(await leftoverParts(r.dest), isEmpty);
  });

  test('WINDOWS -> TELÉFONO: el teléfono pregunta y Windows ve el rechazo', () async {
    final (g, r) = await pair(dartAsks: true);
    r.engine.setReceiving(true);
    final src = await sampleFiles();
    await g.post('files/add', {'paths': [p.join(src.path, 'Canción ñandú.txt')]});
    await g.post('manual', {'addr': '127.0.0.1:${r.engine.peerPort}'});
    final devId = (((await g.state())['devices'] as List).first as Map)['id'];

    await g.post('send', {'deviceId': devId});
    await waitFor('solicitud en el teléfono', () => r.engine.incoming.length == 1);
    final inc = r.engine.incoming.first;
    expect(inc.from, 'PC-WINDOWS');
    expect(inc.count, 1);
    expect(inc.total, 50);
    r.engine.respondIncoming(inc.id, false);
    await waitFor('Windows ve el rechazo', () async {
      final t = await g.transfers();
      return t.isNotEmpty && t.first['status'] == 'rejected';
    });

    await g.post('send', {'deviceId': devId});
    await waitFor('solicitud 2', () => r.engine.incoming.length == 1);
    r.engine.respondIncoming(r.engine.incoming.first.id, true);
    await waitFor('Windows termina', () async {
      final t = await g.transfers();
      return t.isNotEmpty && t.first['status'] == 'done';
    });
    await sameContent(p.join(src.path, 'Canción ñandú.txt'), p.join(r.dest.path, 'Canción ñandú.txt'));
  });

  test('WINDOWS cancela mientras el teléfono todavía no decidió: la solicitud desaparece', () async {
    final (g, r) = await pair(dartAsks: true);
    r.engine.setReceiving(true);
    final src = await sampleFiles();
    await g.post('files/add', {'paths': [p.join(src.path, 'Canción ñandú.txt')]});
    await g.post('manual', {'addr': '127.0.0.1:${r.engine.peerPort}'});
    final devId = (((await g.state())['devices'] as List).first as Map)['id'];
    await g.post('send', {'deviceId': devId});
    await waitFor('solicitud en el teléfono', () => r.engine.incoming.length == 1);
    final tid = (await g.transfers()).first['id'];
    await g.post('transfer/cancel', {'id': tid});
    await waitFor('la solicitud se descarta', () => r.engine.incoming.isEmpty);
  });

  test('descubrimiento por UDP en los dos sentidos', () async {
    final (g, r) = await pair();
    // el teléfono busca y Windows recibe
    r.engine.setScanning(true);
    await g.post('receive', {'on': true});
    await waitFor('el teléfono ve a Windows', () => r.engine.devices.length == 1);
    final d = r.engine.devices.single;
    expect(d.name, 'PC-WINDOWS');
    expect(d.port, g.peerPort);
    expect(d.fp, hasLength(64));
    expect(d.manual, isFalse);
    await g.post('receive', {'on': false});
    await waitFor('el teléfono deja de verlo', () => r.engine.devices.isEmpty);
    r.engine.setScanning(false);

    // Windows busca y el teléfono recibe
    r.engine.setReceiving(true);
    await g.post('scan', {'on': true});
    await waitFor('Windows ve al teléfono', () async {
      final ds = ((await g.state())['devices'] as List).cast<Map<String, Object?>>();
      return ds.length == 1 && ds.first['name'] == 'TELEFONO' && ds.first['port'] == r.engine.peerPort;
    });
    r.engine.setReceiving(false);
    await waitFor('Windows lo quita enseguida', () async =>
        ((await g.state())['devices'] as List).isEmpty);
  });

  test('envío grande: llega completo y se mide la velocidad', () async {
    final (g, r) = await pair();
    await g.post('receive', {'on': true});
    await r.engine.addManual('127.0.0.1:${g.peerPort}');
    final src = await Directory.systemTemp.createTemp('pasalo_big');
    addTearDown(() => src.delete(recursive: true));
    await writeSample(p.join(src.path, 'video.bin'), 200 * 1024 * 1024 + 3, 5);
    r.engine.addPaths([p.join(src.path, 'video.bin')]);
    final sw = Stopwatch()..start();
    final tr = r.engine.startSend(r.engine.devices.single.id);
    await waitFor('envío', () => tr.status == TransferStatus.done || tr.status == TransferStatus.error,
        timeout: const Duration(minutes: 3));
    sw.stop();
    expect(tr.status, TransferStatus.done, reason: tr.err);
    stdout.writeln('  teléfono->Windows 200 MB en ${sw.elapsedMilliseconds} ms '
        '(${(200 * 1000 / sw.elapsedMilliseconds).toStringAsFixed(0)} MB/s)');
    await sameContent(p.join(src.path, 'video.bin'), p.join(g.dest.path, 'video.bin'));
  });

  test('recepción grande desde Windows: llega completa', () async {
    final (g, r) = await pair();
    r.engine.setReceiving(true);
    final src = await Directory.systemTemp.createTemp('pasalo_big');
    addTearDown(() => src.delete(recursive: true));
    await writeSample(p.join(src.path, 'video.bin'), 200 * 1024 * 1024 + 3, 6);
    await g.post('files/add', {'paths': [p.join(src.path, 'video.bin')]});
    await g.post('manual', {'addr': '127.0.0.1:${r.engine.peerPort}'});
    final devId = (((await g.state())['devices'] as List).first as Map)['id'];
    final sw = Stopwatch()..start();
    await g.post('send', {'deviceId': devId});
    await waitFor('recepción',
        () => r.engine.transfers.isNotEmpty &&
            (r.engine.transfers.first.status == TransferStatus.done ||
                r.engine.transfers.first.status == TransferStatus.error),
        timeout: const Duration(minutes: 3));
    sw.stop();
    expect(r.engine.transfers.first.status, TransferStatus.done, reason: r.engine.transfers.first.err);
    stdout.writeln('  Windows->teléfono 200 MB en ${sw.elapsedMilliseconds} ms '
        '(${(200 * 1000 / sw.elapsedMilliseconds).toStringAsFixed(0)} MB/s)');
    await sameContent(p.join(src.path, 'video.bin'), p.join(r.dest.path, 'video.bin'));
  });

  test('cancelaciones entre teléfono y Windows, en las cuatro combinaciones', () async {
    final (g, r) = await pair();
    final src = await Directory.systemTemp.createTemp('pasalo_big');
    addTearDown(() => src.delete(recursive: true));
    await writeSample(p.join(src.path, 'grande.bin'), 500 * 1024 * 1024, 7);

    // 1) el teléfono envía y cancela
    await g.post('receive', {'on': true});
    await r.engine.addManual('127.0.0.1:${g.peerPort}');
    r.engine.addPaths([p.join(src.path, 'grande.bin')]);
    var tr = r.engine.startSend(r.engine.devices.single.id);
    await waitFor('empezar (1)', () => tr.done > 1 << 20);
    r.engine.cancelTransfer(tr.id);
    await waitFor('teléfono: cancelado', () => tr.status == TransferStatus.canceled);
    await waitFor('Windows: cancelado', () async {
      final t = await g.transfers();
      return t.isNotEmpty && t.first['status'] == 'canceled';
    });
    await waitFor('Windows sin temporales', () async => (await g.dest.list().toList()).isEmpty);

    // 2) el teléfono envía y cancela Windows (el que recibe)
    tr = r.engine.startSend(r.engine.devices.single.id);
    await waitFor('empezar (2)', () async {
      final t = await g.transfers();
      return t.isNotEmpty && t.first['status'] == 'active' && (t.first['done'] as int) > 1 << 20;
    });
    final rid = (await g.transfers()).first['id'];
    await g.post('transfer/cancel', {'id': rid});
    await waitFor('teléfono ve que Windows canceló', () => tr.status == TransferStatus.canceled);
    expect(tr.err, contains('otro equipo'));
    await waitFor('Windows sin temporales (2)', () async => (await g.dest.list().toList()).isEmpty);
    await g.post('receive', {'on': false});
    r.engine.clearSelection();

    // 3) Windows envía y cancela Windows
    r.engine.setReceiving(true);
    await g.post('files/add', {'paths': [p.join(src.path, 'grande.bin')]});
    await g.post('manual', {'addr': '127.0.0.1:${r.engine.peerPort}'});
    final devId = (((await g.state())['devices'] as List).first as Map)['id'];
    await g.post('send', {'deviceId': devId});
    await waitFor('empezar (3)', () =>
        r.engine.transfers.isNotEmpty && r.engine.transfers.first.done > 1 << 20);
    final gid = (await g.transfers()).first['id'];
    await g.post('transfer/cancel', {'id': gid});
    await waitFor('teléfono: cancelado por Windows', () =>
        r.engine.transfers.first.status == TransferStatus.canceled);
    await waitFor('teléfono sin temporales', () => r.dest.listSync().isEmpty);

    // 4) Windows envía y cancela el teléfono (el que recibe)
    await g.post('send', {'deviceId': devId});
    await waitFor('empezar (4)', () =>
        r.engine.transfers.first.status == TransferStatus.active && r.engine.transfers.first.done > 1 << 20);
    r.engine.cancelTransfer(r.engine.transfers.first.id);
    await waitFor('Windows ve que canceló el teléfono', () async {
      final t = await g.transfers();
      return t.first['status'] == 'canceled';
    });
    final e = (await g.transfers()).first['err'] as String;
    expect(e, contains('otro equipo'));
    await waitFor('teléfono sin temporales (4)', () => r.dest.listSync().isEmpty);
  });

  test('si la huella no coincide con la que anunció Windows, el teléfono no envía', () async {
    final (g, r) = await pair();
    await g.post('receive', {'on': true});
    r.engine.rememberDevice(Device(
      id: 'x', name: 'PC-WINDOWS', os: 'windows', addr: '127.0.0.1',
      port: g.peerPort, fp: 'cd' * 32,
    ));
    final src = await sampleFiles();
    r.engine.addPaths([p.join(src.path, 'Canción ñandú.txt')]);
    final tr = r.engine.startSend('x');
    await waitFor('error', () => tr.status == TransferStatus.error);
    expect(tr.err, contains('identidad'));
    expect(g.dest.listSync(), isEmpty);
  });
}
