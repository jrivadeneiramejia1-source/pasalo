part of 'engine.dart';

/// Búsqueda de equipos por UDP en la red local (igual que `discovery.go`).
/// Solo anuncia este equipo mientras está en modo Recibir y solo pregunta
/// mientras la pantalla Enviar está abierta. Nada sale a internet.
class _Discovery {
  _Discovery(this.engine, this.port, this.extras);

  final Engine engine;
  final int port;
  final List<(InternetAddress, int)> extras;
  RawDatagramSocket? sock;
  bool ok = false;
  Timer? _timer;
  bool _ticking = false;
  bool _closed = false;

  Future<void> start() async {
    try {
      final s = await RawDatagramSocket.bind(
        InternetAddress.anyIPv4,
        port,
        reuseAddress: true,
      );
      s.broadcastEnabled = true;
      s.listen((ev) {
        if (ev != RawSocketEvent.read) return;
        Datagram? d;
        while ((d = s.receive()) != null) {
          _onDatagram(d!);
        }
      }, onError: (Object _) {});
      sock = s;
      ok = true;
    } on Object catch (e) {
      engine.debugLog('descubrimiento desactivado (UDP $port): $e');
    }
    // sigue consultando equipos escritos a mano aunque no haya UDP
    _timer = Timer.periodic(const Duration(seconds: 2), (_) => unawaited(tick()));
  }

  void close() {
    _closed = true;
    _timer?.cancel();
    sock?.close();
  }

  void nudge() => unawaited(tick());

  Future<void> tick() async {
    if (_ticking || _closed) return;
    _ticking = true;
    try {
      final rx = engine.receiving;
      final sc = engine.scanning;
      if (ok && (rx || sc)) {
        final addrs = await engine.localAddresses();
        if (_closed) return;
        final to = _targets(addrs);
        if (rx) await _send(_beacon('ann'), to);
        if (sc) await _send(_beacon('q'), to);
      }
      if (sc) {
        for (final m in engine._manual.toList()) {
          unawaited(engine._pollManual(m));
        }
      }
      engine._pruneDevices();
    } finally {
      _ticking = false;
    }
  }

  /// Avisa una sola vez que este equipo ya no recibe (para que desaparezca de
  /// la lista de los demás sin esperar).
  Future<void> announceStopped() async {
    if (!ok || _closed) return;
    final addrs = await engine.localAddresses();
    await _send(_beacon('ann', rx: false), _targets(addrs));
  }

  List<(InternetAddress, int)> _targets(List<LocalAddress> addrs) {
    final out = <(InternetAddress, int)>[...extras];
    out.add((InternetAddress('255.255.255.255'), port));
    final seen = <String>{};
    for (final a in addrs) {
      if (a.rank >= 4) continue;
      final pre = a.prefix24;
      if (seen.add('$pre.255')) out.add((InternetAddress('$pre.255'), port));
    }
    if (engine.options.sweepSubnet) {
      final own = addrs.map((a) => a.ip).toSet();
      final done = <String>{};
      for (final a in addrs) {
        if (a.rank >= 4 || !done.add(a.prefix24)) continue;
        for (var i = 1; i <= 254; i++) {
          final ip = '${a.prefix24}.$i';
          if (!own.contains(ip)) out.add((InternetAddress(ip), port));
        }
      }
    }
    return out;
  }

  List<int> _beacon(String t, {bool? rx}) => utf8.encode(jsonEncode({
        'app': 'pasalo',
        'v': 1,
        't': t,
        'id': engine.cfg.deviceId,
        'name': engine.cfg.deviceName,
        'os': engine.os,
        'port': engine.peerPort,
        'fp': engine.identity.fingerprint,
        'rx': rx ?? engine.receiving,
      }));

  Future<void> _send(List<int> data, List<(InternetAddress, int)> to) async {
    final s = sock;
    if (s == null) return;
    var n = 0;
    for (final (addr, pt) in to) {
      try {
        s.send(data, addr, pt);
      } on Object {
        // red caída o destino imposible: se sigue con los demás
      }
      // la cola de envío es pequeña: se reparte para no perder paquetes
      if (++n % 32 == 0) await Future<void>.delayed(const Duration(milliseconds: 2));
    }
  }

  void _onDatagram(Datagram d) {
    Map<String, Object?> b;
    try {
      final j = jsonDecode(utf8.decode(d.data));
      if (j is! Map<String, Object?>) return;
      b = j;
    } on Object {
      return;
    }
    final id = b['id'];
    if (b['app'] != 'pasalo' || id is! String || id.isEmpty) return;
    if (id == engine.cfg.deviceId) return;
    switch (b['t']) {
      case 'q':
        if (engine.receiving) {
          try {
            sock?.send(_beacon('ann'), d.address, d.port);
          } on Object {
            // sin ruta de vuelta
          }
        }
      case 'ann':
        if (b['rx'] == true) {
          final port = b['port'];
          if (port is! int || port <= 0 || port > 65535) return;
          engine._seenDevice(Device(
            id: id,
            name: cleanName((b['name'] as String?) ?? ''),
            os: (b['os'] as String?) ?? '',
            addr: d.address.address,
            port: port,
            fp: (b['fp'] as String?) ?? '',
          ));
        } else {
          engine._forgetDevice(id);
        }
    }
  }
}

extension EngineDiscovery on Engine {
  Future<void> _startDiscovery() async {
    final extras = <(InternetAddress, int)>[];
    for (final e in options.discTargets) {
      final hp = parseHostPort(e);
      final ip = InternetAddress.tryParse(hp.$1);
      if (ip != null) extras.add((ip, hp.$2 == 0 ? options.discPort : hp.$2));
    }
    final d = _Discovery(this, options.discPort, extras);
    _disc = d;
    await d.start();
  }

  void _broadcastNow() => _disc?.nudge();

  /// Agrega un equipo conocido por otro medio (por ejemplo un código QR).
  void rememberDevice(Device d) => _seenDevice(d);

  void _seenDevice(Device d) {
    d.lastSeen = DateTime.now();
    final old = _devices[d.id];
    final merged = (old != null && old.manual && !d.manual)
        ? Device(
            id: d.id,
            name: d.name,
            os: d.os,
            addr: d.addr,
            port: d.port,
            fp: d.fp,
            manual: true,
          )
        : d;
    _devices[d.id] = merged;
    if (old == null ||
        old.name != merged.name ||
        old.addr != merged.addr ||
        old.port != merged.port) {
      touch();
    }
  }

  void _forgetDevice(String id) {
    if (_devices.remove(id) != null) touch();
  }

  void _pruneDevices() {
    final now = DateTime.now();
    final before = _devices.length;
    _devices.removeWhere((_, d) => now.difference(d.lastSeen) > kDeviceTtl);
    if (_devices.length != before) touch();
  }
}
