import 'dart:io';

import 'package:device_info_plus/device_info_plus.dart';
import 'package:path/path.dart' as p;
import 'package:path_provider/path_provider.dart';
import 'package:permission_handler/permission_handler.dart';
import 'package:wakelock_plus/wakelock_plus.dart';

/// Un atajo del explorador de archivos (Descargas, Cámara...).
class Shortcut {
  const Shortcut(this.label, this.path, this.key);
  final String label;
  final String path;
  final String key;
}

/// Todo lo que depende del teléfono (carpetas, permisos, nombre). En las pruebas
/// se cambia por una versión falsa.
abstract class PlatformServices {
  bool get isAndroid;
  bool get isIOS;

  /// Dónde se guardan los ajustes y el certificado.
  Future<Directory> dataDir();
  Future<String> deviceName();

  /// Carpeta donde se guarda lo recibido si la persona no eligió otra.
  Future<String> defaultDest();

  /// Carpeta "interna" de la app: siempre se puede escribir en ella.
  Future<String> fallbackDest();

  /// ¿Puede la app leer y escribir en todo el almacenamiento? (solo Android)
  Future<bool> allFilesAccess();
  Future<bool> requestAllFilesAccess();
  Future<void> openAppSettings();

  /// Raíces del explorador de archivos (almacenamiento interno, tarjeta SD).
  Future<List<Shortcut>> storageRoots();
  Future<List<Shortcut>> shortcuts();

  /// Mantiene la pantalla encendida mientras se recibe o se envía.
  Future<void> keepAwake(bool on);
}

class MobilePlatform implements PlatformServices {
  static const androidRoot = '/storage/emulated/0';

  int? _sdk;

  @override
  bool get isAndroid => Platform.isAndroid;
  @override
  bool get isIOS => Platform.isIOS;

  @override
  Future<Directory> dataDir() async {
    final base = await getApplicationSupportDirectory();
    return Directory(p.join(base.path, 'pasalo'));
  }

  @override
  Future<String> deviceName() async {
    try {
      final info = DeviceInfoPlugin();
      if (isAndroid) {
        final a = await info.androidInfo;
        _sdk = a.version.sdkInt;
        final brand = a.manufacturer.isEmpty
            ? ''
            : a.manufacturer[0].toUpperCase() + a.manufacturer.substring(1);
        final model = a.model;
        if (model.toLowerCase().startsWith(a.manufacturer.toLowerCase())) return model;
        return '$brand $model'.trim();
      }
      if (isIOS) {
        final i = await info.iosInfo;
        return i.name.isNotEmpty ? i.name : 'iPhone';
      }
    } on Object {
      // sin nombre del aparato: se usa uno genérico
    }
    return 'Mi teléfono';
  }

  Future<int> _sdkInt() async {
    if (_sdk != null) return _sdk!;
    try {
      _sdk = (await DeviceInfoPlugin().androidInfo).version.sdkInt;
    } on Object {
      _sdk = 30;
    }
    return _sdk!;
  }

  @override
  Future<String> fallbackDest() async {
    if (isAndroid) {
      final ext = await getExternalStorageDirectory();
      if (ext != null) return p.join(ext.path, 'Recibidos');
    }
    final docs = await getApplicationDocumentsDirectory();
    return p.join(docs.path, 'Pásalo');
  }

  @override
  Future<String> defaultDest() async {
    if (isAndroid && await allFilesAccess()) {
      return p.join(androidRoot, 'Download', 'Pásalo');
    }
    return fallbackDest();
  }

  @override
  Future<bool> allFilesAccess() async {
    if (!isAndroid) return false;
    try {
      if (await _sdkInt() >= 30) return await Permission.manageExternalStorage.isGranted;
      return await Permission.storage.isGranted;
    } on Object {
      return false;
    }
  }

  @override
  Future<bool> requestAllFilesAccess() async {
    if (!isAndroid) return false;
    try {
      if (await _sdkInt() >= 30) {
        return (await Permission.manageExternalStorage.request()).isGranted;
      }
      return (await Permission.storage.request()).isGranted;
    } on Object {
      return false;
    }
  }

  @override
  Future<void> openAppSettings() async {
    await openAppSettingsImpl();
  }

  @override
  Future<List<Shortcut>> storageRoots() async {
    if (!isAndroid) return const [];
    final out = <Shortcut>[];
    if (Directory(androidRoot).existsSync()) {
      out.add(const Shortcut('Almacenamiento interno', androidRoot, 'internal'));
    }
    try {
      for (final e in Directory('/storage').listSync(followLinks: false)) {
        final n = p.basename(e.path);
        if (n == 'emulated' || n == 'self') continue;
        out.add(Shortcut('Tarjeta SD', e.path, 'sd-$n'));
      }
    } on Object {
      // sin acceso a /storage: solo el interno
    }
    return out;
  }

  @override
  Future<List<Shortcut>> shortcuts() async {
    if (!isAndroid) return const [];
    const r = androidRoot;
    final all = [
      Shortcut('Descargas', p.join(r, 'Download'), 'downloads'),
      Shortcut('Cámara', p.join(r, 'DCIM', 'Camera'), 'camera'),
      Shortcut('Capturas', p.join(r, 'Pictures', 'Screenshots'), 'screens'),
      Shortcut('Imágenes', p.join(r, 'Pictures'), 'pictures'),
      Shortcut('Videos', p.join(r, 'Movies'), 'videos'),
      Shortcut('Música', p.join(r, 'Music'), 'music'),
      Shortcut('Documentos', p.join(r, 'Documents'), 'documents'),
      Shortcut('WhatsApp', p.join(r, 'Android', 'media', 'com.whatsapp', 'WhatsApp', 'Media'), 'whatsapp'),
    ];
    return all.where((s) => Directory(s.path).existsSync()).toList();
  }

  @override
  Future<void> keepAwake(bool on) async {
    try {
      if (on) {
        await WakelockPlus.enable();
      } else {
        await WakelockPlus.disable();
      }
    } on Object {
      // sin soporte: no pasa nada
    }
  }
}

Future<void> openAppSettingsImpl() => openAppSettings();
