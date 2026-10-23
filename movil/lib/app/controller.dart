import 'dart:async';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:flutter/widgets.dart';
import 'package:pasalo_core/pasalo_core.dart';

import 'picking.dart';
import 'platform.dart';

/// Une el motor de Pásalo con la pantalla: avisa cuando algo cambia, vigila los
/// permisos y mantiene la pantalla encendida mientras se transfiere.
class AppController extends ChangeNotifier with WidgetsBindingObserver {
  AppController(this.platform, {this.options, this.net});

  final PlatformServices platform;
  final EngineOptions? options;

  /// De dónde salen las direcciones de red (se cambia en las pruebas).
  final NetInfo? net;
  late Engine engine;

  bool ready = false;
  String? fatal;
  bool allFiles = false;
  List<LocalAddress> ips = const [];

  /// Envíos que la persona ya cerró en pantalla.
  final Set<String> dismissed = {};
  StreamSubscription<void>? _sub;
  Timer? _ipTimer;
  bool _awake = false;
  bool _disposed = false;

  Future<void> init() async {
    try {
      final dir = await platform.dataDir();
      final name = await platform.deviceName();
      allFiles = await platform.allFilesAccess();
      final dest = await platform.defaultDest();
      engine = Engine(
        dataDir: dir,
        defaultName: name,
        defaultDest: dest,
        net: net,
        options: options ??
            EngineOptions(osName: platform.isIOS ? 'ios' : 'android'),
      );
      await engine.start();
      await _fixDest();
      engine.onAttention = () => HapticFeedback.mediumImpact();
      _sub = engine.changes.listen((_) {
        _updateAwake();
        notifyListeners();
      });
      await _refreshIps();
      _ipTimer = Timer.periodic(const Duration(seconds: 4), (_) => _refreshIps());
      WidgetsBinding.instance.addObserver(this);
      ready = true;
      if (platform.isAndroid || platform.isIOS) unawaited(clearPickerCache());
    } on Object catch (e) {
      fatal = '$e';
    }
    notifyListeners();
  }

  /// Si la persona dio acceso a todos los archivos después de instalar, la
  /// carpeta "interna" se cambia sola por Descargas/Pásalo.
  Future<void> _fixDest() async {
    final fallback = await platform.fallbackDest();
    if (engine.cfg.destDir == fallback && allFiles) {
      final better = await platform.defaultDest();
      if (better != fallback) {
        await Directory(better).create(recursive: true);
        await engine.setDest(better);
      }
    }
  }

  Future<void> _refreshIps() async {
    final next = await engine.localAddresses(force: true);
    if (_disposed) return;
    final same = next.length == ips.length &&
        Iterable<int>.generate(next.length).every((i) => next[i].ip == ips[i].ip);
    if (!same) {
      ips = next;
      notifyListeners();
    }
  }

  void _updateAwake() {
    final busy = engine.receiving || engine.transfers.any((t) => t.status.isBusy);
    if (busy != _awake) {
      _awake = busy;
      unawaited(platform.keepAwake(busy));
    }
  }

  Future<void> refreshPermissions() async {
    final now = await platform.allFilesAccess();
    if (now != allFiles) {
      allFiles = now;
      if (now) await _fixDest();
      notifyListeners();
    }
  }

  Future<void> askAllFiles() async {
    await platform.requestAllFilesAccess();
    await refreshPermissions();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed && ready) {
      unawaited(refreshPermissions());
      unawaited(_refreshIps());
    }
  }

  /// Puede explorar todo el almacenamiento (Android con permiso).
  bool get canBrowse => platform.isAndroid && allFiles;

  @override
  void dispose() {
    _disposed = true;
    _sub?.cancel();
    _ipTimer?.cancel();
    WidgetsBinding.instance.removeObserver(this);
    if (ready) unawaited(engine.stop());
    unawaited(platform.keepAwake(false));
    super.dispose();
  }
}

class AppScope extends InheritedNotifier<AppController> {
  const AppScope({super.key, required AppController controller, required super.child})
      : super(notifier: controller);

  static AppController of(BuildContext context) {
    final s = context.dependOnInheritedWidgetOfExactType<AppScope>();
    assert(s != null, 'Falta AppScope');
    return s!.notifier!;
  }
}
