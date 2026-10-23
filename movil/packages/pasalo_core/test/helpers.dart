import 'dart:async';
import 'dart:io';
import 'dart:typed_data';

import 'package:pasalo_core/pasalo_core.dart';
import 'package:path/path.dart' as p;
import 'package:test/test.dart';

/// Red falsa: sin direcciones, para que las pruebas no manden paquetes a la red real.
class NoNet implements NetInfo {
  const NoNet();
  @override
  Future<List<LocalAddress>> localAddresses() async => [];
}

Future<int> freeUdpPort() async {
  final s = await RawDatagramSocket.bind(InternetAddress.loopbackIPv4, 0);
  final port = s.port;
  s.close();
  return port;
}

class Rig {
  Rig(this.engine, this.root, this.dest);
  final Engine engine;
  final Directory root;
  final Directory dest;
}

final _all = <Engine>[];
final _dirs = <Directory>[];

Future<Rig> newRig(
  String name, {
  int? discPort,
  List<String> targets = const [],
  bool ask = false,
}) async {
  final root = await Directory.systemTemp.createTemp('pasalo_t_');
  _dirs.add(root);
  final dest = Directory(p.join(root.path, 'recibidos'));
  await dest.create();
  final e = Engine(
    dataDir: Directory(p.join(root.path, 'data')),
    defaultName: name,
    defaultDest: dest.path,
    net: const NoNet(),
    options: EngineOptions(
      peerPort: 0,
      discPort: discPort ?? await freeUdpPort(),
      discTargets: targets,
      osName: 'test',
      sweepSubnet: false,
    ),
  );
  await e.start();
  e.cfg.askConfirm = ask;
  _all.add(e);
  return Rig(e, root, dest);
}

Future<void> cleanupRigs() async {
  for (final e in _all) {
    await e.stop();
  }
  _all.clear();
  for (final d in _dirs) {
    try {
      await d.delete(recursive: true);
    } on Object {
      // ya no estaba
    }
  }
  _dirs.clear();
}

Future<void> waitFor(String what, FutureOr<bool> Function() cond,
    {Duration timeout = const Duration(seconds: 20)}) async {
  final end = DateTime.now().add(timeout);
  while (DateTime.now().isBefore(end)) {
    if (await cond()) return;
    await Future<void>.delayed(const Duration(milliseconds: 20));
  }
  fail('tiempo agotado esperando: $what');
}

Future<void> writeSample(String path, int size, int seed) async {
  await Directory(p.dirname(path)).create(recursive: true);
  final f = File(path).openWrite();
  const chunk = 1 << 20;
  var left = size;
  var n = 0;
  while (left > 0) {
    final len = left < chunk ? left : chunk;
    final b = Uint8List(len);
    for (var i = 0; i < len; i++) {
      b[i] = ((n + i) % 251 + seed) & 0xFF;
    }
    f.add(b);
    n += len;
    left -= len;
  }
  await f.close();
}

Future<void> sameContent(String a, String b) async {
  final x = File(a), y = File(b);
  expect(await y.exists(), isTrue, reason: 'no existe $b');
  expect(await y.length(), await x.length(), reason: 'tamaño distinto: $b');
  // compara por bloques para no cargar todo en memoria
  final ra = await x.open(), rb = await y.open();
  try {
    while (true) {
      final ba = await ra.read(1 << 20);
      final bb = await rb.read(1 << 20);
      if (ba.isEmpty && bb.isEmpty) break;
      expect(bb, ba, reason: 'el contenido de $a y $b no coincide');
    }
  } finally {
    await ra.close();
    await rb.close();
  }
}

Transfer? statusOf(Engine e, String id) => e.findTransfer(id);

Future<List<String>> leftoverParts(Directory d) async {
  final out = <String>[];
  if (!await d.exists()) return out;
  await for (final e in d.list(recursive: true)) {
    if (e.path.endsWith('.part')) out.add(e.path);
  }
  return out;
}
