part of 'engine.dart';

/// Lado que recibe: servidor HTTPS con certificado propio (igual que `peer.go`).
///
///   GET  /v1/info                   quién soy y si estoy en modo Recibir
///   POST /v1/offer                  "te quiero mandar estos archivos" -> sesión
///   PUT  /v1/upload/{sesión}/{n}    el contenido del archivo n
///   POST /v1/finish/{sesión}        ya mandé todo
///   POST /v1/cancel/{sesión}        me arrepentí

class _RecvSession {
  _RecvSession(this.id, this.t, this.dest, this.files, this.rels);

  final String id;
  final Transfer t;
  final String dest;
  final List<OfferFile> files;
  final List<List<String>> rels; // tramos ya limpios
  final Map<String, String> top = {};
  final Map<int, String> saved = {};
  DateTime last = DateTime.now();
  bool finished = false;

  void bump() => last = DateTime.now();

  /// Decide un nombre libre para cada carpeta de primer nivel (así "Fotos" no se
  /// mezcla con una carpeta "Fotos" que ya existía).
  void assignTopFolders() {
    for (final segs in rels) {
      if (segs.length < 2) continue;
      final first = segs[0];
      if (top.containsKey(first)) continue;
      var name = first;
      for (var i = 1;; i++) {
        if (FileSystemEntity.typeSync(p.join(dest, name), followLinks: false) ==
            FileSystemEntityType.notFound) {
          break;
        }
        name = '$first ($i)';
      }
      top[first] = name;
    }
  }

  String? topFolderPath() => top.length == 1 ? p.join(dest, top.values.first) : null;

  /// Ruta final de un archivo; nunca sale de la carpeta de destino.
  String targetPath(int idx) {
    final segs = List<String>.of(rels[idx]);
    if (segs.length >= 2 && top.containsKey(segs[0])) segs[0] = top[segs[0]]!;
    final path = p.joinAll([dest, ...segs]);
    if (!p.isWithin(dest, path)) throw PasaloException('ruta no permitida');
    return path;
  }
}

class _Canceled implements Exception {
  const _Canceled();
}

extension EngineReceiving on Engine {
  Future<void> _startPeerServer(int preferred) async {
    final ctx = SecurityContext()
      ..useCertificateChainBytes(utf8.encode(identity.certPem))
      ..usePrivateKeyBytes(utf8.encode(identity.keyPem))
      ..minimumTlsProtocolVersion = TlsProtocolVersion.tls1_2
      ..setAlpnProtocols(const ['http/1.1'], true);
    HttpServer? srv;
    Object? lastErr;
    final tries = preferred == 0 ? 1 : kPortTries;
    for (var i = 0; i < tries; i++) {
      try {
        srv = await HttpServer.bindSecure(
          InternetAddress.anyIPv4,
          preferred == 0 ? 0 : preferred + i,
          ctx,
        );
        break;
      } on SocketException catch (e) {
        lastErr = e;
      }
    }
    if (srv == null) {
      throw PasaloException('No pude abrir un puerto para recibir: $lastErr');
    }
    srv.idleTimeout = const Duration(seconds: 60);
    srv.autoCompress = false;
    _server = srv;
    peerPort = srv.port;
    srv.listen(
      (req) => unawaited(_dispatch(req)),
      onError: (Object _) {}, // un cliente con un saludo TLS malo no debe tumbar nada
      cancelOnError: false,
    );
    _janitor = Timer.periodic(const Duration(seconds: 10), (_) {
      final now = DateTime.now();
      final stale = _sessions.values
          .where((s) => !s.finished && now.difference(s.last) > kSessionStale)
          .toList();
      for (final s in stale) {
        _failRecv(s, 'Se perdió la conexión');
      }
    });
  }

  Future<void> _dispatch(HttpRequest req) async {
    try {
      final path = req.uri.path;
      final m = req.method;
      if (m == 'GET' && path == '/v1/info') {
        await _writeJson(req.response, 200, selfInfo.toJson());
      } else if (m == 'POST' && path == '/v1/offer') {
        await _handleOffer(req);
      } else if (m == 'PUT' && path.startsWith('/v1/upload/')) {
        final parts = path.substring('/v1/upload/'.length).split('/');
        if (parts.length != 2) {
          await _writeJson(req.response, 404, _err('no encontrado'));
        } else {
          await _handleUpload(req, parts[0], parts[1]);
        }
      } else if (m == 'POST' && path.startsWith('/v1/finish/')) {
        await _handleFinish(req, path.substring('/v1/finish/'.length));
      } else if (m == 'POST' && path.startsWith('/v1/cancel/')) {
        await _handleCancel(req, path.substring('/v1/cancel/'.length));
      } else {
        await _writeJson(req.response, 404, _err('no encontrado'));
      }
    } on Object {
      await _writeJson(req.response, 500, _err('error interno'));
    }
  }

  Future<void> _handleOffer(HttpRequest req) async {
    // cuerpo de la oferta (máximo 64 MB)
    final body = BytesBuilder(copy: false);
    var tooBig = false;
    await for (final c in req) {
      body.add(c);
      if (body.length > kMaxOfferBytes) {
        tooBig = true;
        break;
      }
    }
    final List<OfferFile> files;
    String fromName = '';
    try {
      if (tooBig) throw const FormatException('demasiado grande');
      final j = jsonDecode(utf8.decode(body.takeBytes())) as Map<String, Object?>;
      final list = j['files'] as List<Object?>;
      if (list.isEmpty) throw const FormatException('sin archivos');
      files = [
        for (final f in list)
          () {
            final m = f as Map<String, Object?>;
            final size = (m['size'] as num).toInt();
            if (size < 0) throw const FormatException('tamaño');
            return OfferFile(
              name: m['name'] as String,
              size: size,
              mtime: ((m['mtime'] as num?) ?? 0).toInt(),
            );
          }()
      ];
      final from = j['from'];
      if (from is Map && from['name'] is String) {
        fromName = (from['name'] as String).trim();
      }
    } on Object {
      await _writeJson(req.response, 400, _err('oferta inválida'));
      return;
    }
    Future<void> Function(int, Object) reply =
        (int code, Object body) => _writeJson(req.response, code, body);
    if (!receiving) {
      await reply(409, _err('not_receiving'));
      return;
    }

    var total = 0;
    for (final f in files) {
      total += f.size;
    }
    final host = req.connectionInfo?.remoteAddress.address ?? '';
    final peerName = fromName.isEmpty ? host : fromName;

    if (cfg.askConfirm) {
      if (_incoming.length >= 5) {
        await reply(429, _err('demasiadas solicitudes'));
        return;
      }
      final inc = Incoming(
        id: randomId(6),
        from: peerName,
        addr: host,
        count: files.length,
        total: total,
        names: files.take(4).map((f) => f.name).toList(),
      );
      final decision = Completer<bool>();
      // Se toma la conexión para enterarse si el que envía se va antes de que
      // decidan (Dart no avisa eso por sí solo) y se contesta a mano.
      final socket = await req.response.detachSocket(writeHeaders: false);
      var gone = false;
      void left() {
        gone = true;
        if (!decision.isCompleted) decision.complete(false);
      }

      socket.listen((_) {}, onDone: left, onError: (Object _) => left(), cancelOnError: true);
      reply = (int code, Object body) async {
        if (gone) return;
        final data = utf8.encode(jsonEncode(body));
        final head = 'HTTP/1.1 $code ${_reason(code)}\r\n'
            'Content-Type: $kJsonUtf8\r\n'
            'Content-Length: ${data.length}\r\n'
            'Connection: close\r\n\r\n';
        try {
          socket.add(utf8.encode(head));
          socket.add(data);
          await socket.flush();
          await socket.close();
        } on Object {
          // el otro equipo ya se fue
        }
      };

      _decisions[inc.id] = decision;
      _incoming.add(inc);
      touch();
      onAttention?.call();
      var accepted = false;
      try {
        accepted = await decision.future.timeout(kOfferWait, onTimeout: () => false);
      } finally {
        _incoming.remove(inc);
        _decisions.remove(inc.id);
        touch();
      }
      if (!accepted) {
        await reply(403, _err('rejected'));
        return;
      }
      if (gone) return;
    }

    // el destino pudo cambiar mientras esperaba la confirmación
    final dest = cfg.destDir;
    try {
      await Directory(dest).create(recursive: true);
    } on FileSystemException catch (e) {
      await reply(500, _err('No pude abrir la carpeta de destino: ${e.message}'));
      return;
    }

    final t = Transfer(
      id: randomId(6),
      dir: TransferDir.recv,
      peer: peerName,
      status: TransferStatus.active,
      total: total,
      files: files.length,
      dest: dest,
    );
    final s = _RecvSession(randomId(16), t, dest, files,
        [for (final f in files) sanitizeRel(f.name)]);
    s.assignTopFolders();
    _sessions[s.id] = s;
    _addTransfer(t);
    await reply(200, {'session': s.id});
  }

  /// Contesta por el socket (sin pasar por el servidor HTTP, que cortaría la
  /// conexión de golpe) y espera un momento a que el otro equipo lo lea.
  Future<void> _answerAndLinger(HttpRequest req, int code, Object body) async {
    try {
      final sock = await req.response.detachSocket(writeHeaders: false);
      final data = utf8.encode(jsonEncode(body));
      sock.add(utf8.encode('HTTP/1.1 $code ${_reason(code)}\r\n'
          'Content-Type: $kJsonUtf8\r\n'
          'Content-Length: ${data.length}\r\n'
          'Connection: close\r\n\r\n'));
      sock.add(data);
      await sock.flush();
      final closed = Completer<void>();
      final sub = sock.listen((_) {},
          onDone: () => closed.complete(),
          onError: (Object _) => closed.complete(),
          cancelOnError: true);
      await Future.any<void>(
          [closed.future, Future<void>.delayed(const Duration(seconds: 2))]);
      await sub.cancel();
      sock.destroy();
    } on Object {
      // el otro equipo ya se fue
    }
  }

  static String _reason(int code) => switch (code) {
        200 => 'OK',
        403 => 'Forbidden',
        410 => 'Gone',
        409 => 'Conflict',
        429 => 'Too Many Requests',
        500 => 'Internal Server Error',
        _ => 'Error',
      };

  Future<void> _handleUpload(HttpRequest req, String sid, String idxText) async {
    final s = _sessions[sid];
    if (s == null) {
      await _writeJson(req.response, 404, _err('sesión desconocida'));
      return;
    }
    final idx = int.tryParse(idxText);
    if (idx == null || idx < 0 || idx >= s.files.length) {
      await _writeJson(req.response, 400, _err('archivo inválido'));
      return;
    }
    final size = s.files[idx].size;
    if (req.contentLength != size) {
      await _writeJson(req.response, 400, _err('tamaño inesperado'));
      return;
    }
    if (s.finished || s.t.canceled) {
      await _writeJson(req.response, 410, _err('transferencia terminada'));
      return;
    }
    s.bump();

    final String finalPath;
    try {
      finalPath = s.targetPath(idx);
    } on PasaloException catch (e) {
      await _writeJson(req.response, 400, _err(e.message));
      return;
    }
    s.t.current = s.files[idx].name;
    touch();

    try {
      await Directory(p.dirname(finalPath)).create(recursive: true);
    } on FileSystemException catch (e) {
      _failRecv(s, 'No pude crear la carpeta: ${e.message}');
      await _writeJson(req.response, 500, _err(e.message));
      return;
    }
    final part = '$finalPath.pasalo-${sid.substring(0, 6)}.part';
    final before = s.t.done;
    RandomAccessFile? raf;
    Object? failure;
    var written = 0;
    var responded = false;
    try {
      raf = await File(part).open(mode: FileMode.write);
      final buf = BytesBuilder();
      await for (final chunk in req.timeout(kIdleReadLimit)) {
        if (s.t.canceled) {
          // Se contesta "cancelado" ya, aunque el otro equipo siga mandando datos,
          // y se sigue leyendo (sin guardar) un par de segundos para que la
          // respuesta llegue antes de cerrar la conexión.
          responded = true;
          await _answerAndLinger(req, 410, _err('cancelado'));
          break;
        }
        written += chunk.length;
        s.t.done += chunk.length;
        s.bump();
        touch();
        buf.add(chunk);
        if (buf.length >= copyBufSize) await raf.writeFrom(buf.takeBytes());
      }
      if (s.t.canceled) throw const _Canceled();
      if (buf.length > 0) await raf.writeFrom(buf.takeBytes());
      if (written != size) failure = const FileSystemException('incompleto');
    } on Object catch (e) {
      failure = e;
    }
    try {
      await raf?.close();
    } on Object catch (e) {
      failure ??= e;
    }
    if (failure != null) {
      try {
        await File(part).delete();
      } on Object {
        // ya no estaba
      }
      s.t.done = before;
      if (s.t.canceled) {
        if (!responded) await _writeJson(req.response, 410, _err('cancelado'));
        return;
      }
      _failRecv(s, _describeRecvError(failure));
      await _writeJson(req.response, 500, _err(failure.toString()));
      return;
    }

    String saved;
    try {
      saved = await moveUnique(part, finalPath);
    } on Object catch (e) {
      try {
        await File(part).delete();
      } on Object {
        // ya no estaba
      }
      _failRecv(s, 'No pude terminar de guardar el archivo: $e');
      await _writeJson(req.response, 500, _err(e.toString()));
      return;
    }
    final mt = s.files[idx].mtime;
    if (mt > 0) {
      try {
        await File(saved)
            .setLastModified(DateTime.fromMillisecondsSinceEpoch(mt * 1000));
      } on Object {
        // la fecha es un detalle; el archivo ya quedó guardado
      }
    }
    s.saved[idx] = saved;
    s.t.filesDone++;
    if (s.t.reveal.isEmpty) s.t.reveal = saved;
    touch();
    await _writeJson(req.response, 200, {'ok': true});
  }

  String _describeRecvError(Object e) {
    if (e is _Canceled) return 'Cancelado';
    if (e is TimeoutException) return 'La conexión se quedó sin datos';
    if (e is FileSystemException && e.osError?.errorCode == 28) {
      return 'No hay espacio suficiente en el teléfono';
    }
    if (e is FileSystemException && e.message != 'incompleto') {
      return 'No pude guardar el archivo: ${e.message}';
    }
    return 'Se interrumpió la conexión';
  }

  void _failRecv(_RecvSession s, String msg) {
    s.finished = true;
    _setStatus(s.t, TransferStatus.error, msg);
    _sessions.remove(s.id);
  }

  Future<void> _handleFinish(HttpRequest req, String sid) async {
    final s = _sessions[sid];
    if (s == null) {
      await _writeJson(req.response, 404, _err('sesión desconocida'));
      return;
    }
    final complete = s.saved.length == s.files.length;
    s.finished = true;
    if (!complete) {
      _setStatus(s.t, TransferStatus.error, 'Faltaron archivos por recibir');
      _sessions.remove(s.id);
      await _writeJson(req.response, 409, _err('incompleto'));
      return;
    }
    s.t.current = '';
    if (s.files.length > 1 || s.rels[0].length > 1) {
      // carpeta o varios archivos: "Abrir carpeta" lleva a la de destino
      s.t.reveal = s.topFolderPath() ?? s.dest;
    }
    _setStatus(s.t, TransferStatus.done);
    _sessions.remove(s.id);
    onAttention?.call();
    await _writeJson(req.response, 200, {'ok': true});
  }

  Future<void> _handleCancel(HttpRequest req, String sid) async {
    final s = _sessions[sid];
    if (s != null) _cancelRecv(s, 'El otro equipo canceló');
    await _writeJson(req.response, 200, {'ok': true});
  }

  void _cancelRecv(_RecvSession s, String msg) {
    s.t.canceled = true;
    s.finished = true;
    _setStatus(s.t, TransferStatus.canceled, msg);
    _sessions.remove(s.id);
  }

  /// La persona acepta o rechaza una solicitud que llegó.
  void respondIncoming(String id, bool accept) {
    final c = _decisions[id];
    if (c == null || c.isCompleted) {
      throw PasaloException('Esa solicitud ya no existe');
    }
    c.complete(accept);
  }
}
