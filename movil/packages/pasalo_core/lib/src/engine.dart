/// Motor de Pásalo para teléfonos. Hace lo mismo que `app.go`, `peer.go` y
/// `discovery.go` de Pásalo para Windows, con el mismo protocolo, así que un
/// teléfono y un computador se entienden entre sí.
///
/// No usa nada de Flutter: se puede probar en cualquier computador.
library;

import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:path/path.dart' as p;

import 'cert.dart';
import 'config.dart';
import 'constants.dart';
import 'models.dart';
import 'names.dart';
import 'net_info.dart';

part 'discovery.dart';
part 'receiver.dart';
part 'sender.dart';

class EngineOptions {
  const EngineOptions({
    this.peerPort = kDefaultPeerPort,
    this.discPort = kDefaultDiscPort,
    this.discTargets = const [],
    this.osName,
    this.version = kCoreVersion,
    this.sweepSubnet = true,
  });

  /// Puerto TCP preferido (0 = cualquiera libre).
  final int peerPort;
  final int discPort;

  /// Destinos UDP extra ("host:puerto"), para pruebas o redes que bloquean la difusión.
  final List<String> discTargets;

  /// Sistema que se anuncia a los demás ("android", "ios"...).
  final String? osName;
  final String version;

  /// Además de la difusión, preguntar una por una a las 254 direcciones de la red.
  /// Hace que se vean aunque el router o el sistema bloqueen la difusión.
  final bool sweepSubnet;
}

class Engine {
  Engine({
    required this.dataDir,
    required this.defaultName,
    required this.defaultDest,
    NetInfo? net,
    this.options = const EngineOptions(),
  }) : net = net ?? const SystemNetInfo();

  final Directory dataDir;
  final String defaultName;
  final String defaultDest;
  final NetInfo net;
  final EngineOptions options;

  late Config cfg;
  late Identity identity;

  int peerPort = 0;
  String? peerError;
  bool get discoveryOk => _disc?.ok ?? false;

  bool receiving = false;
  bool scanning = false;

  final List<FileItem> selection = [];
  final Map<String, Device> _devices = {};
  final Set<String> _manual = {};
  final List<Incoming> _incoming = [];
  final Map<String, Completer<bool>> _decisions = {};
  final List<Transfer> transfers = [];
  final Map<String, _RecvSession> _sessions = {};

  /// Se llama cuando llega una solicitud que necesita atención de la persona.
  void Function()? onAttention;

  /// Últimos mensajes técnicos (para el registro de ayuda en Ajustes).
  final List<String> logs = [];

  void debugLog(String msg) {
    final t = DateTime.now().toIso8601String().substring(11, 19);
    logs.add('$t $msg');
    if (logs.length > 200) logs.removeRange(0, logs.length - 200);
  }

  final _changes = StreamController<void>.broadcast();
  Timer? _touchTimer;
  Timer? _speedTimer;
  Timer? _janitor;
  HttpServer? _server;
  _Discovery? _disc;
  bool _started = false;
  bool _stopped = false;

  /// Zona en la que arrancó el motor; los avisos a la pantalla salen siempre de
  /// ella, sin importar desde dónde se llame (así también funciona en pruebas).
  Zone _zone = Zone.current;

  /// Avisa que algo cambió (los cambios seguidos se juntan en un solo aviso).
  Stream<void> get changes => _changes.stream;

  String get os => options.osName ?? Platform.operatingSystem;

  // ---------------------------------------------------------------- arranque

  Future<void> start() async {
    if (_started) return;
    _started = true;
    _zone = Zone.current;
    await dataDir.create(recursive: true);
    cfg = await Config.load(dataDir,
        defaultName: defaultName, defaultDest: defaultDest);
    await cfg.save(dataDir);
    identity = await loadOrCreateIdentity(dataDir);
    try {
      await _startPeerServer(options.peerPort);
    } on PasaloException catch (e) {
      peerError = e.message; // se puede enviar, pero no recibir
    }
    await _startDiscovery();
    _speedTimer = Timer.periodic(const Duration(milliseconds: 500), (_) {
      final now = DateTime.now();
      var any = false;
      for (final t in transfers) {
        if (t.status == TransferStatus.active) {
          t.sampleSpeed(now);
          any = true;
        }
      }
      if (any) touch();
    });
    touch();
  }

  Future<void> stop() async {
    if (_stopped) return;
    _stopped = true;
    _speedTimer?.cancel();
    _janitor?.cancel();
    _touchTimer?.cancel();
    _disc?.close();
    for (final t in transfers) {
      if (t.status.isBusy) {
        t.canceled = true;
        t.abort?.call();
      }
    }
    for (final c in _decisions.values) {
      if (!c.isCompleted) c.complete(false);
    }
    await _server?.close(force: true);
    await _changes.close();
  }

  void touch() {
    if (_stopped || _touchTimer != null) return;
    _touchTimer = _zone.createTimer(const Duration(milliseconds: 60), () {
      _touchTimer = null;
      if (!_stopped) _changes.add(null);
    });
  }

  // ---------------------------------------------------------------- lo que ve la pantalla

  List<Device> get devices {
    final now = DateTime.now();
    _devices.removeWhere((_, d) => now.difference(d.lastSeen) > kDeviceTtl);
    final out = _devices.values.toList()
      ..sort((a, b) => a.name.toLowerCase().compareTo(b.name.toLowerCase()));
    return out;
  }

  List<Incoming> get incoming => List.unmodifiable(_incoming);

  List<LocalAddress> _ips = const [];
  DateTime _ipsAt = DateTime.fromMillisecondsSinceEpoch(0);

  /// Direcciones de este equipo (se guardan unos segundos para no pedirlas a cada rato).
  Future<List<LocalAddress>> localAddresses({bool force = false}) async {
    if (force || DateTime.now().difference(_ipsAt) > const Duration(seconds: 4)) {
      _ips = await net.localAddresses();
      _ipsAt = DateTime.now();
    }
    return _ips;
  }

  /// Ya calculadas (sin esperar); vacías si todavía no se pidieron.
  List<LocalAddress> get cachedAddresses => _ips;

  PeerInfo get selfInfo => PeerInfo(
        id: cfg.deviceId,
        name: cfg.deviceName,
        os: os,
        version: options.version,
        receiving: receiving,
      );

  // ---------------------------------------------------------------- selección de archivos

  /// Agrega archivos o carpetas a la lista de envío. Devuelve cuántos agregó.
  int addPaths(Iterable<String> paths) {
    var added = 0;
    for (final raw in paths) {
      var path = raw.trim();
      if (path.length > 1 && path.startsWith('"') && path.endsWith('"')) {
        path = path.substring(1, path.length - 1);
      }
      if (path.isEmpty) continue;
      final abs = p.normalize(p.absolute(path));
      final type = FileSystemEntity.typeSync(abs, followLinks: true);
      if (type == FileSystemEntityType.notFound) continue;
      if (selection.any((x) => x.path == abs)) continue;
      final isDir = type == FileSystemEntityType.directory;
      var name = p.basename(abs);
      if (name.isEmpty || name == '.' || name == '/') name = abs;
      final it = FileItem(id: randomId(4), path: abs, name: name, isDir: isDir);
      if (!isDir) {
        try {
          it
            ..size = File(abs).lengthSync()
            ..count = 1
            ..ready = true;
        } on FileSystemException {
          continue; // sin permiso para leerlo
        }
      }
      selection.add(it);
      added++;
      if (isDir) unawaited(_scanDir(it));
    }
    touch();
    return added;
  }

  Future<void> _scanDir(FileItem it) async {
    var size = 0;
    var count = 0;
    try {
      await for (final e in Directory(it.path)
          .list(recursive: true, followLinks: false)
          .handleError((Object _) {})) {
        if (e is File) {
          try {
            size += await e.length();
            count++;
          } on FileSystemException {
            // se omite
          }
        }
      }
    } on FileSystemException {
      // carpeta ilegible: queda en cero
    }
    it
      ..size = size
      ..count = count
      ..ready = true;
    touch();
  }

  void removeItem(String id) {
    selection.removeWhere((x) => x.id == id);
    touch();
  }

  void clearSelection() {
    selection.clear();
    touch();
  }

  // ---------------------------------------------------------------- ajustes

  Future<void> setDeviceName(String name) async {
    name = name.trim();
    if (name.isEmpty) name = defaultName;
    if (name.runes.length > 40) {
      name = String.fromCharCodes(name.runes.take(40));
    }
    cfg.deviceName = name;
    await cfg.save(dataDir);
    _broadcastNow();
    touch();
  }

  Future<void> setAskConfirm(bool v) async {
    cfg.askConfirm = v;
    await cfg.save(dataDir);
    touch();
  }

  Future<void> setDest(String path) async {
    final type = FileSystemEntity.typeSync(path);
    if (type == FileSystemEntityType.notFound) {
      throw PasaloException('Esa carpeta no existe');
    }
    if (type != FileSystemEntityType.directory) {
      throw PasaloException('Elige una carpeta, no un archivo');
    }
    cfg.destDir = path;
    await cfg.save(dataDir);
    touch();
  }

  void setReceiving(bool v) {
    if (receiving == v) return;
    if (v && peerPort == 0) {
      throw PasaloException(peerError ?? 'No pude abrir un puerto para recibir');
    }
    receiving = v;
    if (v) {
      _broadcastNow();
    } else {
      unawaited(_disc?.announceStopped() ?? Future<void>.value());
    }
    touch();
  }

  void setScanning(bool v) {
    scanning = v;
    if (v) _broadcastNow();
  }

  // ---------------------------------------------------------------- historial

  void _addTransfer(Transfer t) {
    transfers.insert(0, t);
    if (transfers.length > kMaxHistory) {
      transfers.removeRange(kMaxHistory, transfers.length);
    }
    touch();
  }

  Transfer? findTransfer(String id) {
    for (final t in transfers) {
      if (t.id == id) return t;
    }
    return null;
  }

  void _setStatus(Transfer t, TransferStatus s, [String err = '']) {
    t.status = s;
    t.err = err;
    if (!s.isBusy) t.ended = DateTime.now();
    touch();
  }

  void removeTransfer(String id) {
    transfers.removeWhere((t) => t.id == id && !t.status.isBusy);
    touch();
  }

  bool get hasActiveSend => transfers
      .any((t) => t.dir == TransferDir.send && t.status.isBusy);

  bool get hasActiveRecv => transfers
      .any((t) => t.dir == TransferDir.recv && t.status.isBusy);

  /// Cancela un envío o una recepción desde la pantalla.
  void cancelTransfer(String id) {
    final t = findTransfer(id);
    if (t == null) return;
    if (t.dir == TransferDir.recv) {
      for (final s in _sessions.values) {
        if (identical(s.t, t)) {
          _cancelRecv(s, 'Cancelaste la recepción');
          return;
        }
      }
      return;
    }
    if (t.cancelling || !t.status.isBusy) return;
    t.cancelling = true;
    touch();
    unawaited(_cancelSend(t));
  }

  /// Primero se le avisa al otro equipo y después se corta (así lo entiende como
  /// "cancelado" y no como un fallo de la red).
  Future<void> _cancelSend(Transfer t) async {
    final hook = t.cancelHook;
    if (hook != null) {
      try {
        await hook().timeout(const Duration(seconds: 3));
      } on Object {
        // si no se pudo avisar, se corta igual
      }
    }
    t.canceled = true;
    t.abort?.call();
    touch();
  }
}

Future<void> _writeJson(HttpResponse res, int code, Object body) async {
  try {
    res.statusCode = code;
    res.headers.contentType = ContentType('application', 'json', charset: 'utf-8');
    res.write(jsonEncode(body));
    await res.close();
  } on Object {
    // el otro equipo ya se fue
  }
}

Map<String, String> _err(String m) => {'error': m};
