part of 'engine.dart';

/// Lado que envía (cliente HTTPS que reconoce al otro equipo por su huella).

class SendFile {
  SendFile(this.abs, this.rel, this.size, this.mtime);

  final String abs;
  final String rel;
  final int size;
  final int mtime;
}

/// Cliente HTTPS que acepta certificados propios, pero solo si la huella es la
/// esperada (la que el otro equipo anunció en la búsqueda).
class _PeerHttp {
  _PeerHttp({this.expectedFp}) {
    c = HttpClient(context: SecurityContext(withTrustedRoots: false))
      ..connectionTimeout = const Duration(seconds: 5)
      ..idleTimeout = const Duration(seconds: 30)
      ..autoUncompress = false
      ..badCertificateCallback = (cert, host, port) {
        final fp = fingerprintOf(cert.der);
        seenFp = fp;
        final want = expectedFp;
        if (want != null && want.isNotEmpty && fp != want) {
          mismatch = true;
          return false;
        }
        return true;
      };
  }

  final String? expectedFp;
  late final HttpClient c;
  String? seenFp;
  bool mismatch = false;

  void close() => c.close(force: true);
}

class _PeerCanceled implements Exception {
  const _PeerCanceled();
}

class _ReadFailed implements Exception {
  const _ReadFailed(this.path, this.cause);
  final String path;
  final Object cause;
}

String _baseUrl(String addr, int port) =>
    'https://${addr.contains(':') ? '[$addr]' : addr}:$port';

extension EngineSending on Engine {
  /// Empieza a enviar la selección actual al equipo [deviceId].
  Transfer startSend(String deviceId) {
    Device? dev;
    for (final d in devices) {
      if (d.id == deviceId) dev = d;
    }
    if (dev == null) {
      throw PasaloException(
          'Ese equipo ya no aparece. Pulsa Recibir en él y vuelve a intentar');
    }
    if (selection.isEmpty) {
      throw PasaloException('Elige al menos un archivo o carpeta');
    }
    if (hasActiveSend) throw PasaloException('Ya hay un envío en curso');
    final items = [
      for (final it in selection)
        FileItem(
          id: it.id,
          path: it.path,
          name: it.name,
          isDir: it.isDir,
          size: it.size,
          count: it.count,
          ready: it.ready,
        )
    ];
    final t = Transfer(
      id: randomId(6),
      dir: TransferDir.send,
      peer: dev.name,
      status: TransferStatus.preparing,
    );
    _addTransfer(t);
    unawaited(_runSend(t, dev, items));
    return t;
  }

  Future<List<SendFile>> _expandSelection(List<FileItem> items) async {
    final out = <SendFile>[];
    for (final it in items) {
      final type = await FileSystemEntity.type(it.path, followLinks: true);
      if (type == FileSystemEntityType.notFound) {
        throw PasaloException(
            'No encuentro «${it.name}»; quizá lo movieron o lo borraron');
      }
      if (type != FileSystemEntityType.directory) {
        try {
          final st = await File(it.path).stat();
          out.add(SendFile(it.path, it.name, st.size,
              st.modified.millisecondsSinceEpoch ~/ 1000));
        } on FileSystemException {
          throw PasaloException('No pude leer «${it.name}»');
        }
        continue;
      }
      final parent = p.dirname(it.path);
      try {
        await for (final e in Directory(it.path)
            .list(recursive: true, followLinks: false)
            .handleError((Object _) {})) {
          if (e is! File) continue; // carpetas y enlaces se omiten
          try {
            final st = await e.stat();
            final rel = p.split(p.relative(e.path, from: parent)).join('/');
            out.add(SendFile(
                e.path, rel, st.size, st.modified.millisecondsSinceEpoch ~/ 1000));
          } on FileSystemException {
            // un archivo ilegible no detiene al resto
          }
        }
      } on FileSystemException {
        throw PasaloException('No pude leer la carpeta «${it.name}»');
      }
    }
    return out;
  }

  Future<void> _runSend(Transfer t, Device dev, List<FileItem> items) async {
    final h = _PeerHttp(expectedFp: dev.fp);
    final base = _baseUrl(dev.addr, dev.port);
    var session = '';
    HttpClientRequest? current;
    t.abort = () => current?.abort();

    Future<void> failWith(Object err) async {
      if (err is _PeerCanceled) {
        _setStatus(t, TransferStatus.canceled, 'El otro equipo canceló la recepción');
      } else if (t.canceled) {
        _setStatus(t, TransferStatus.canceled, 'Cancelaste el envío');
      } else if (err is PasaloException) {
        _setStatus(t, TransferStatus.error, err.message);
      } else {
        debugLog('envío a ${dev.name} (${dev.addr}:${dev.port}): $err');
        if (session.isNotEmpty && !h.mismatch && err is! _ReadFailed &&
            await _peerAlive(dev)) {
          // la conexión se cortó pero el otro equipo sigue ahí: dejó de recibir él
          _setStatus(t, TransferStatus.canceled, 'El otro equipo detuvo la recepción');
        } else {
          _setStatus(t, TransferStatus.error, _describeSendError(err, h, dev));
          if (session.isNotEmpty) await _postCancel(h, base, session);
        }
      }
    }

    try {
      final files = await _expandSelection(items);
      if (files.isEmpty) {
        throw PasaloException(
            'No hay archivos para enviar (las carpetas vacías no se envían)');
      }
      var total = 0;
      for (final f in files) {
        total += f.size;
      }
      t
        ..total = total
        ..files = files.length;
      _setStatus(t, TransferStatus.waiting);

      // 1) la oferta: el otro equipo decide si acepta
      final offer = utf8.encode(jsonEncode({
        'from': selfInfo.toJson(),
        'files': [
          for (final f in files)
            OfferFile(name: f.rel, size: f.size, mtime: f.mtime).toJson()
        ],
      }));
      final req = await h.c.postUrl(Uri.parse('$base/v1/offer'));
      current = req;
      req.headers.contentType = ContentType.json;
      req.contentLength = offer.length;
      req.add(offer);
      final resp = await req.close().timeout(kOfferWait + const Duration(seconds: 15));
      final raw = await _readSmall(resp);
      switch (resp.statusCode) {
        case 200:
          final j = jsonDecode(raw);
          session = (j is Map ? j['session'] as String? : null) ?? '';
        case 403:
          _setStatus(t, TransferStatus.rejected, 'Rechazaron la transferencia');
          return;
        case 409:
          _setStatus(t, TransferStatus.error,
              '${dev.name} ya no está en modo Recibir');
          return;
        default:
          var msg = '';
          try {
            final j = jsonDecode(raw);
            if (j is Map) msg = (j['error'] as String?) ?? '';
          } on Object {
            // sin cuerpo útil
          }
          if (msg.isEmpty) msg = '${resp.statusCode} ${resp.reasonPhrase}';
          throw PasaloException('El otro equipo respondió: $msg');
      }
      if (session.isEmpty) {
        throw PasaloException('Respuesta inesperada del otro equipo');
      }
      t.cancelHook = () => _postCancel(h, base, session);
      _setStatus(t, TransferStatus.active);

      // 2) los archivos, uno por uno
      for (var i = 0; i < files.length; i++) {
        if (t.canceled) throw const _Canceled();
        t.current = files[i].rel;
        touch();
        await _uploadOne(h, base, session, i, files[i], t, (r) => current = r);
        t.filesDone++;
        touch();
      }

      // 3) aviso de que terminé
      final fin = await h.c.postUrl(Uri.parse('$base/v1/finish/$session'));
      current = fin;
      fin.contentLength = 0;
      final fr = await fin.close().timeout(const Duration(seconds: 30));
      await fr.drain<void>();
      if (fr.statusCode != 200) {
        throw PasaloException(
            'El otro equipo no pudo terminar de guardar los archivos');
      }
      t.current = '';
      _setStatus(t, TransferStatus.done);
    } on Object catch (e) {
      await failWith(e);
    } finally {
      t.abort = null;
      t.cancelHook = null;
      h.close();
    }
  }

  Future<String> _readSmall(HttpClientResponse r) async {
    final b = BytesBuilder(copy: false);
    await for (final c in r) {
      b.add(c);
      if (b.length > (1 << 20)) break;
    }
    return utf8.decode(b.takeBytes(), allowMalformed: true);
  }

  Future<void> _uploadOne(_PeerHttp h, String base, String sid, int idx,
      SendFile f, Transfer t, void Function(HttpClientRequest) setCurrent) async {
    final req = await h.c.putUrl(Uri.parse('$base/v1/upload/$sid/$idx'));
    setCurrent(req);
    req.headers.set(HttpHeaders.contentTypeHeader, 'application/octet-stream');
    req.contentLength = f.size;
    final answer = req.done..ignore();
    try {
      if (f.size > 0) {
        final src = File(f.abs)
            .openRead()
            .transform(StreamTransformer<List<int>, List<int>>.fromHandlers(
              handleError: (e, st, sink) => sink.addError(_ReadFailed(f.abs, e), st),
            ))
            .map((chunk) {
          if (t.canceled) throw const _Canceled();
          t.done += chunk.length;
          touch();
          return chunk;
        });
        await req.addStream(src);
      }
      final resp = await req.close();
      await resp.drain<void>();
      if (resp.statusCode == 200) return;
      if (resp.statusCode == 410) throw const _PeerCanceled();
      throw PasaloException(
          'El otro equipo no pudo guardar «${p.basename(f.abs)}» (${resp.statusCode})');
    } on Object {
      answer.ignore();
      rethrow;
    }
  }

  /// ¿Sigue ahí el otro equipo? (Pregunta quién es; sirve para saber si se cayó la
  /// red o si fue él quien dejó de recibir.)
  Future<bool> _peerAlive(Device dev) async {
    final h = _PeerHttp();
    try {
      final r = await _probeOnce(h, dev.addr, dev.port)
          .timeout(const Duration(milliseconds: 2000));
      return r.info.id == dev.id;
    } on Object {
      return false;
    } finally {
      h.close();
    }
  }

  Future<void> _postCancel(_PeerHttp h, String base, String sid) async {
    try {
      final req = await h.c
          .postUrl(Uri.parse('$base/v1/cancel/$sid'))
          .timeout(const Duration(seconds: 2));
      req.contentLength = 0;
      final r = await req.close().timeout(const Duration(seconds: 2));
      await r.drain<void>();
    } on Object {
      // si no se pudo avisar, el otro equipo lo notará por sí solo
    }
  }

  String _describeSendError(Object err, _PeerHttp h, Device dev) {
    if (h.mismatch) {
      return 'El equipo cambió de identidad. Vuelve a buscarlo en la lista.';
    }
    if (err is _ReadFailed) {
      return 'No pude leer «${p.basename(err.path)}». Puede que lo hayan movido o borrado.';
    }
    if (err is _Canceled) return 'Cancelaste el envío';
    if (err is TimeoutException ||
        (err is SocketException && (err.osError?.errorCode == 110 || err.message.contains('timed out')))) {
      final wf = dev.os == 'windows' ? ' Revisa el Firewall de Windows.' : '';
      return 'No pude conectar con el otro equipo (se acabó el tiempo). '
          '¿Siguen en la misma red?$wf';
    }
    if (err is SocketException) {
      final code = err.osError?.errorCode;
      if (code == 111 || code == 61 || code == 10061) {
        return 'El otro equipo rechazó la conexión. ¿Sigue abierto Pásalo en modo Recibir?';
      }
    }
    return 'Se interrumpió la conexión.';
  }

  // ---------------------------------------------------------------- equipos escritos a mano

  /// Conecta con un equipo cuya dirección escribió la persona (ej. 192.168.1.25).
  Future<void> addManual(String addr) async {
    final hp = parseHostPort(addr);
    final host = hp.$1;
    if (host.isEmpty) {
      throw PasaloException(
          'Escribe la dirección que aparece en el otro equipo, por ejemplo 192.168.1.25');
    }
    if (InternetAddress.tryParse(host) == null && host.contains(RegExp(r'[ /\\]'))) {
      throw PasaloException('Esa dirección no es válida');
    }
    _ProbeResult pr;
    try {
      pr = await _probe(host, hp.$2);
    } on Object {
      throw PasaloException(
          'No encontré Pásalo en $host. Revisa que esté abierto allá y que ambos estén en la misma red');
    }
    if (pr.info.id == cfg.deviceId) {
      throw PasaloException('Esa es la dirección de este mismo equipo');
    }
    if (!pr.info.receiving) {
      throw PasaloException(
          '${cleanName(pr.info.name)} está abierto pero no en modo Recibir. Pulsa Recibir allá');
    }
    _manual.add('$host:${pr.port}');
    _seenDevice(Device(
      id: pr.info.id,
      name: cleanName(pr.info.name),
      os: pr.info.os,
      addr: host,
      port: pr.port,
      fp: pr.fp,
      manual: true,
    ));
  }

  Future<void> _pollManual(String hostport) async {
    final hp = parseHostPort(hostport);
    try {
      final pr = await _probe(hp.$1, hp.$2);
      if (!pr.info.receiving) return;
      _seenDevice(Device(
        id: pr.info.id,
        name: cleanName(pr.info.name),
        os: pr.info.os,
        addr: hp.$1,
        port: pr.port,
        fp: pr.fp,
        manual: true,
      ));
    } on Object {
      // no responde por ahora; se vuelve a intentar en el próximo ciclo
    }
  }

  Future<_ProbeResult> _probe(String host, int port) async {
    final ports = port != 0
        ? [port]
        : [for (var i = 0; i < kPortTries; i++) kDefaultPeerPort + i];
    final done = Completer<_ProbeResult>();
    final clients = <_PeerHttp>[];
    var failed = 0;
    for (final pt in ports) {
      final h = _PeerHttp();
      clients.add(h);
      unawaited(() async {
        try {
          final r = await _probeOnce(h, host, pt).timeout(const Duration(milliseconds: 2500));
          if (!done.isCompleted) done.complete(r);
        } on Object catch (e) {
          if (++failed == ports.length && !done.isCompleted) done.completeError(e);
        }
      }());
    }
    try {
      return await done.future;
    } finally {
      for (final h in clients) {
        h.close();
      }
    }
  }

  Future<_ProbeResult> _probeOnce(_PeerHttp h, String host, int port) async {
    final req = await h.c.getUrl(Uri.parse('${_baseUrl(host, port)}/v1/info'));
    final resp = await req.close();
    final raw = await _readSmall(resp);
    if (resp.statusCode != 200) throw PasaloException('no es Pásalo');
    final j = jsonDecode(raw);
    if (j is! Map<String, Object?>) throw PasaloException('no es Pásalo');
    final info = PeerInfo.fromJson(j);
    if (info.id.isEmpty) throw PasaloException('no es Pásalo');
    return _ProbeResult(info, port, h.seenFp ?? '');
  }
}

class _ProbeResult {
  _ProbeResult(this.info, this.port, this.fp);
  final PeerInfo info;
  final int port;
  final String fp;
}

/// "192.168.1.25", "192.168.1.25:47625", "https://host:47625/" -> (host, puerto o 0).
(String, int) parseHostPort(String s) {
  s = s.trim();
  for (final pre in ['https://', 'http://']) {
    if (s.startsWith(pre)) s = s.substring(pre.length);
  }
  while (s.endsWith('/')) {
    s = s.substring(0, s.length - 1);
  }
  final i = s.lastIndexOf(':');
  if (i > 0 && s.indexOf(':') == i && !s.startsWith('[')) {
    final n = int.tryParse(s.substring(i + 1));
    if (n != null && n > 0 && n < 65536) return (s.substring(0, i), n);
    return (s.substring(0, i), 0);
  }
  return (s, 0);
}

String cleanName(String s) {
  s = s.trim();
  if (s.runes.length > 40) s = String.fromCharCodes(s.runes.take(40));
  return s.isEmpty ? 'Equipo sin nombre' : s;
}
