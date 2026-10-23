library;

import 'dart:convert';
import 'dart:io';

import 'package:path/path.dart' as p;

import 'names.dart';

/// Ajustes que se guardan en la carpeta de datos (mismas llaves que Windows).
class Config {
  Config({
    required this.deviceId,
    required this.deviceName,
    required this.destDir,
    required this.askConfirm,
  });

  String deviceId;
  String deviceName;
  String destDir;
  bool askConfirm;

  static Future<Config> load(
    Directory dir, {
    required String defaultName,
    required String defaultDest,
  }) async {
    var cfg = Config(
        deviceId: '', deviceName: '', destDir: '', askConfirm: true);
    try {
      final f = File(p.join(dir.path, 'config.json'));
      if (await f.exists()) {
        final j = jsonDecode(await f.readAsString());
        if (j is Map) {
          cfg = Config(
            deviceId: (j['deviceId'] as String?) ?? '',
            deviceName: (j['deviceName'] as String?) ?? '',
            destDir: (j['destDir'] as String?) ?? '',
            askConfirm: (j['askConfirm'] as bool?) ?? true,
          );
        }
      }
    } on FormatException {
      // archivo dañado: se empieza de nuevo
    } on FileSystemException {
      // sin permiso o sin archivo: se empieza de nuevo
    }
    if (cfg.deviceId.isEmpty) cfg.deviceId = randomId(8);
    if (cfg.deviceName.trim().isEmpty) cfg.deviceName = defaultName;
    if (cfg.destDir.isEmpty) cfg.destDir = defaultDest;
    return cfg;
  }

  Future<void> save(Directory dir) async {
    await dir.create(recursive: true);
    final tmp = File(p.join(dir.path, 'config.json.tmp'));
    await tmp.writeAsString(
        const JsonEncoder.withIndent('  ').convert({
          'deviceId': deviceId,
          'deviceName': deviceName,
          'destDir': destDir,
          'askConfirm': askConfirm,
        }),
        flush: true);
    await tmp.rename(p.join(dir.path, 'config.json'));
  }
}
