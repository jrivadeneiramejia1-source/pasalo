import 'dart:io';

import 'package:pasalo_core/src/cert.dart';
import 'package:path/path.dart' as p;
import 'package:test/test.dart';

void main() {
  late Directory tmp;
  setUp(() async => tmp = await Directory.systemTemp.createTemp('pasalo_cert'));
  tearDown(() async => tmp.delete(recursive: true));

  test('crea un certificado y lo reutiliza con la misma huella', () async {
    final a = await loadOrCreateIdentity(tmp);
    final b = await loadOrCreateIdentity(tmp);
    expect(a.fingerprint, hasLength(64));
    expect(a.fingerprint, matches(RegExp(r'^[0-9a-f]{64}$')));
    expect(b.fingerprint, a.fingerprint);
  });

  test('openssl lo entiende y la firma es válida', () async {
    final id = await loadOrCreateIdentity(tmp);
    final res = await Process.run('openssl', [
      'x509', '-in', p.join(tmp.path, 'cert.pem'), '-noout', '-text',
      '-fingerprint', '-sha256',
    ]);
    if (res.exitCode == 127) markTestSkipped('sin openssl');
    expect(res.exitCode, 0, reason: '${res.stderr}');
    final out = res.stdout as String;
    expect(out, contains('ecdsa-with-SHA256'));
    expect(out, contains('prime256v1'));
    expect(out, contains('CN = Pasalo'));
    expect(out, contains('TLS Web Server Authentication'));
    final fp = RegExp(r'Fingerprint=([0-9A-F:]+)').firstMatch(out)!.group(1)!;
    expect(fp.replaceAll(':', '').toLowerCase(), id.fingerprint);

    // la clave privada es válida y es la que corresponde al certificado
    final key = await Process.run(
        'openssl', ['ec', '-in', p.join(tmp.path, 'key.pem'), '-check', '-noout']);
    expect(key.exitCode, 0, reason: '${key.stderr}');
    final pubFromCert = await Process.run('openssl',
        ['x509', '-in', p.join(tmp.path, 'cert.pem'), '-pubkey', '-noout']);
    final pubFromKey = await Process.run(
        'openssl', ['ec', '-in', p.join(tmp.path, 'key.pem'), '-pubout']);
    expect(pubFromKey.stdout, pubFromCert.stdout);

    // verifica la autofirma
    final v = await Process.run('openssl', [
      'verify', '-CAfile', p.join(tmp.path, 'cert.pem'), '-partial_chain',
      p.join(tmp.path, 'cert.pem'),
    ]);
    expect(v.stdout.toString(), contains('OK'), reason: '${v.stdout}${v.stderr}');
  });

  test('Dart lo usa para una conexión segura de verdad', () async {
    final id = await loadOrCreateIdentity(tmp);
    final ctx = SecurityContext()
      ..useCertificateChainBytes(id.certPem.codeUnits)
      ..usePrivateKeyBytes(id.keyPem.codeUnits);
    final server = await HttpServer.bindSecure(InternetAddress.loopbackIPv4, 0, ctx);
    server.listen((r) {
      r.response
        ..write('hola')
        ..close();
    });
    String? seen;
    final client = HttpClient()
      ..badCertificateCallback = (cert, host, port) {
        seen = fingerprintOf(cert.der);
        return true;
      };
    final req = await client.getUrl(Uri.parse('https://127.0.0.1:${server.port}/'));
    final resp = await req.close();
    expect(resp.statusCode, 200);
    expect(seen, id.fingerprint);
    client.close(force: true);
    await server.close(force: true);
  });
}
