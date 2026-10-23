import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:pasalo_core/pasalo_core.dart';
import 'package:pasalo_movil/app/controller.dart';
import 'package:pasalo_movil/app/platform.dart';
import 'package:pasalo_movil/main.dart';
import 'package:path/path.dart' as p;

/// Teléfono falso: carpetas temporales y permisos que se pueden cambiar.
class FakePlatform implements PlatformServices {
  FakePlatform(this.root, {this.android = true, this.ios = false, this.allFiles = false});

  final Directory root;
  final bool android;
  final bool ios;
  bool allFiles;
  int askedAllFiles = 0;
  bool awake = false;

  @override
  bool get isAndroid => android;
  @override
  bool get isIOS => ios;
  @override
  Future<Directory> dataDir() async => Directory(p.join(root.path, 'data'));
  @override
  Future<String> deviceName() async => 'Samsung Galaxy A15';
  @override
  Future<String> defaultDest() async =>
      allFiles ? p.join(root.path, 'Download', 'Pásalo') : await fallbackDest();
  @override
  Future<String> fallbackDest() async => p.join(root.path, 'app', 'Recibidos');
  @override
  Future<bool> allFilesAccess() async => allFiles;
  @override
  Future<bool> requestAllFilesAccess() async {
    askedAllFiles++;
    allFiles = true;
    return true;
  }

  @override
  Future<void> openAppSettings() async {}
  @override
  Future<List<Shortcut>> storageRoots() async =>
      [Shortcut('Almacenamiento interno', p.join(root.path, 'sdcard'), 'internal')];
  @override
  Future<List<Shortcut>> shortcuts() async => [
        Shortcut('Descargas', p.join(root.path, 'sdcard', 'Download'), 'downloads'),
        Shortcut('Cámara', p.join(root.path, 'sdcard', 'DCIM', 'Camera'), 'camera'),
      ].where((s) => Directory(s.path).existsSync()).toList();
  @override
  Future<void> keepAwake(bool on) async => awake = on;
}

/// Espera a que termine el cambio de pantalla (sin esperar a las animaciones
/// que no paran, como el radar).
Future<void> nav(WidgetTester tester) async {
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 500));
}

/// Espera (con tiempo real) a que se cumpla algo que depende de la red o del
/// disco, avanzando la pantalla mientras tanto.
Future<void> until(WidgetTester tester, bool Function() cond, {int ms = 10000, String what = ''}) async {
  final sw = Stopwatch()..start();
  while (!cond() && sw.elapsedMilliseconds < ms) {
    await tester.runAsync(() => Future<void>.delayed(const Duration(milliseconds: 20)));
    await tester.pump(const Duration(milliseconds: 20));
  }
  expect(cond(), isTrue, reason: 'tiempo agotado esperando: $what');
  // deja que el aviso a la pantalla (que sale 60 ms después) llegue antes de seguir
  await tester.runAsync(() => Future<void>.delayed(const Duration(milliseconds: 150)));
  await tester.pump(const Duration(milliseconds: 20));
}

/// Deja llegar a la pantalla los avisos del motor (salen 60 ms después).
Future<void> refresh(WidgetTester tester) async {
  await tester.runAsync(() => Future<void>.delayed(const Duration(milliseconds: 150)));
  await tester.pump(const Duration(milliseconds: 50));
}

class Harness {
  Harness(this.tester, this.platform, this.app);
  final WidgetTester tester;
  final FakePlatform platform;
  final AppController app;
  Engine get engine => app.engine;

  Future<void> show() async {
    await tester.pumpWidget(PasaloApp(controller: app));
    await tester.pump(const Duration(milliseconds: 100));
  }

  Future<void> close() async {
    await tester.pumpWidget(const SizedBox());
    await tester.runAsync(() async {
      app.dispose();
      await Future<void>.delayed(const Duration(milliseconds: 50));
    });
  }
}

Future<Harness> boot(
  WidgetTester tester, {
  bool allFiles = false,
  bool android = true,
  bool ios = false,
  Size size = const Size(390, 844),
  Brightness? brightness,
  String dirName = 'pasalo_ui_fijo',
}) async {
  tester.view.physicalSize = Size(size.width * 3, size.height * 3);
  tester.view.devicePixelRatio = 3;
  if (brightness != null) tester.platformDispatcher.platformBrightnessTestValue = brightness;
  addTearDown(() {
    tester.view.reset();
    tester.platformDispatcher.clearAllTestValues();
  });
  // carpeta con nombre fijo para que las capturas siempre salgan iguales
  final root = Directory('${Directory.systemTemp.path}/$dirName');
  if (root.existsSync()) root.deleteSync(recursive: true);
  root.createSync(recursive: true);
  addTearDown(() {
    if (root.existsSync()) root.deleteSync(recursive: true);
  });
  final plat = FakePlatform(root, allFiles: allFiles, android: android, ios: ios);
  final app = AppController(
    plat,
    options: const EngineOptions(peerPort: 0, discPort: 0, osName: 'android', sweepSubnet: false),
    net: const FixedNet(),
  );
  await tester.runAsync(() => app.init());
  expect(app.fatal, isNull);
  return Harness(tester, plat, app);
}

Transfer fakeTransfer({
  required TransferDir dir,
  required String peer,
  TransferStatus status = TransferStatus.active,
  int total = 0,
  int done = 0,
  int files = 1,
  String current = '',
  String err = '',
  double speed = 0,
  int eta = 0,
  String reveal = '',
}) {
  final t = Transfer(id: randomId(3), dir: dir, peer: peer, status: status, total: total, files: files)
    ..done = done
    ..current = current
    ..err = err
    ..speed = speed
    ..eta = eta
    ..reveal = reveal
    ..dest = '/storage/emulated/0/Download/Pásalo';
  if (!status.isBusy) t.ended = DateTime.now();
  return t;
}

Device fakeDevice(String name, String os, String addr, {bool manual = false}) => Device(
      id: randomId(4),
      name: name,
      os: os,
      addr: addr,
      port: 47625,
      fp: 'ab' * 32,
      manual: manual,
    );

/// Otro Pásalo (el motor del núcleo) que recibe de verdad por 127.0.0.1.
class FakeReceiver {
  FakeReceiver(this.engine, this.dest, this.root);
  final Engine engine;
  final Directory dest;
  final Directory root;
}

Future<FakeReceiver> startReceiver(String name, {bool ask = false}) async {
  final root = Directory.systemTemp.createTempSync('pasalo_rx_');
  final dest = Directory(p.join(root.path, 'recibidos'))..createSync();
  final e = Engine(
    dataDir: Directory(p.join(root.path, 'data')),
    defaultName: name,
    defaultDest: dest.path,
    net: const _NoNet(),
    options: const EngineOptions(peerPort: 0, discPort: 0, osName: 'windows', sweepSubnet: false),
  );
  await e.start();
  e.cfg.askConfirm = ask;
  e.setReceiving(true);
  return FakeReceiver(e, dest, root);
}

class _NoNet implements NetInfo {
  const _NoNet();
  @override
  Future<List<LocalAddress>> localAddresses() async => [];
}

/// Una sola dirección fija, para que las capturas no dependan de la red de quien las genera.
class FixedNet implements NetInfo {
  const FixedNet();
  @override
  Future<List<LocalAddress>> localAddresses() async => [LocalAddress('192.168.1.50', 'wlan0', 0)];
}
