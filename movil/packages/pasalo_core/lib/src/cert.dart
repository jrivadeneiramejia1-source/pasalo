/// Certificado propio de cada equipo (se crea una sola vez). Sirve para que lo que
/// viaja por la red vaya cifrado; los demás equipos reconocen este por su huella
/// (SHA-256 del certificado), que se anuncia en la búsqueda.
library;

import 'dart:convert';
import 'dart:io';
import 'dart:math';
import 'dart:typed_data';

import 'package:crypto/crypto.dart';
import 'package:path/path.dart' as p;
import 'package:pointycastle/export.dart';

class Identity {
  Identity(this.certPem, this.keyPem, this.fingerprint);
  final String certPem;
  final String keyPem;

  /// SHA-256 del certificado en hexadecimal minúscula (igual que Windows).
  final String fingerprint;
}

String fingerprintOf(List<int> der) => sha256.convert(der).toString();

/// Lee el certificado guardado en [dir] o crea uno nuevo (válido 20 años).
Future<Identity> loadOrCreateIdentity(Directory dir) async {
  final certFile = File(p.join(dir.path, 'cert.pem'));
  final keyFile = File(p.join(dir.path, 'key.pem'));
  try {
    if (await certFile.exists() && await keyFile.exists()) {
      final certPem = await certFile.readAsString();
      final keyPem = await keyFile.readAsString();
      final der = _pemToDer(certPem);
      if (der != null && keyPem.contains('PRIVATE KEY')) {
        return Identity(certPem, keyPem, fingerprintOf(der));
      }
    }
  } on FileSystemException {
    // si no se puede leer, se crea uno nuevo
  }
  final id = generateIdentity();
  await dir.create(recursive: true);
  await _writeSecret(certFile, id.certPem);
  await _writeSecret(keyFile, id.keyPem);
  return id;
}

Future<void> _writeSecret(File f, String text) async {
  final tmp = File('${f.path}.tmp');
  await tmp.writeAsString(text, flush: true);
  await tmp.rename(f.path);
}

Uint8List? _pemToDer(String pem) {
  final m = RegExp(r'-----BEGIN CERTIFICATE-----([^-]+)-----END CERTIFICATE-----')
      .firstMatch(pem);
  if (m == null) return null;
  try {
    return base64.decode(m.group(1)!.replaceAll(RegExp(r'\s'), ''));
  } on FormatException {
    return null;
  }
}

/// Crea un par de claves ECDSA P-256 y un certificado X.509 autofirmado.
Identity generateIdentity({DateTime? now}) {
  final domain = ECDomainParameters('prime256v1');
  final seed = Random.secure();
  final rng = FortunaRandom()
    ..seed(KeyParameter(
        Uint8List.fromList(List<int>.generate(32, (_) => seed.nextInt(256)))));
  final gen = ECKeyGenerator()
    ..init(ParametersWithRandom(ECKeyGeneratorParameters(domain), rng));
  final pair = gen.generateKeyPair();
  final priv = pair.privateKey;
  final pub = pair.publicKey;
  final pubBytes = pub.Q!.getEncoded(false); // 04 || X || Y

  final from = (now ?? DateTime.now()).toUtc().subtract(const Duration(days: 1));
  final to = DateTime.utc(from.year + 20, from.month, from.day, 0, 0, 0);

  final sigAlg = _seq([_oid('1.2.840.10045.4.3.2')]); // ecdsa-with-SHA256
  final name = _seq([
    _set([
      _seq([_oid('2.5.4.3'), _utf8('Pasalo')])
    ])
  ]);
  final spki = _seq([
    _seq([_oid('1.2.840.10045.2.1'), _oid('1.2.840.10045.3.1.7')]),
    _bitString(pubBytes),
  ]);
  final extensions = _tlv(0xA3, [
    _seq([
      // keyUsage: digitalSignature (crítica)
      _seq([
        _oid('2.5.29.15'),
        _tlv(0x01, [Uint8List.fromList([0xFF])]),
        _octet(_bitString(Uint8List.fromList([0x80]), unused: 7)),
      ]),
      // extendedKeyUsage: serverAuth
      _seq([
        _oid('2.5.29.37'),
        _octet(_seq([_oid('1.3.6.1.5.5.7.3.1')])),
      ]),
      // basicConstraints: CA = false
      _seq([
        _oid('2.5.29.19'),
        _tlv(0x01, [Uint8List.fromList([0xFF])]),
        _octet(_seq([])),
      ]),
    ])
  ]);
  final serial = _positiveInt(List<int>.generate(12, (_) => seed.nextInt(256)));
  final tbs = _seq([
    _tlv(0xA0, [_int(BigInt.two)]), // versión 3
    serial,
    sigAlg,
    name,
    _seq([_utcTime(from), _utcTime(to)]),
    name,
    spki,
    extensions,
  ]);

  final signer = ECDSASigner(SHA256Digest(), HMac(SHA256Digest(), 64))
    ..init(true, PrivateKeyParameter<ECPrivateKey>(priv));
  final sig = signer.generateSignature(tbs) as ECSignature;
  final cert = _seq([
    tbs,
    sigAlg,
    _bitString(_seq([_int(sig.r), _int(sig.s)])),
  ]);

  final d = _bigToFixed(priv.d!, 32);
  final keyDer = _seq([
    _int(BigInt.one),
    _octet(d),
    _tlv(0xA0, [_oid('1.2.840.10045.3.1.7')]),
    _tlv(0xA1, [_bitString(pubBytes)]),
  ]);

  return Identity(
    _pem('CERTIFICATE', cert),
    _pem('EC PRIVATE KEY', keyDer),
    fingerprintOf(cert),
  );
}

// ---------------------------------------------------------------- DER mínimo

Uint8List _tlv(int tag, List<Uint8List> parts) {
  final len = parts.fold<int>(0, (a, b) => a + b.length);
  final out = BytesBuilder(copy: false)..addByte(tag);
  if (len < 0x80) {
    out.addByte(len);
  } else {
    final bytes = <int>[];
    var n = len;
    while (n > 0) {
      bytes.insert(0, n & 0xFF);
      n >>= 8;
    }
    out
      ..addByte(0x80 | bytes.length)
      ..add(bytes);
  }
  for (final x in parts) {
    out.add(x);
  }
  return out.toBytes();
}

Uint8List _seq(List<Uint8List> parts) => _tlv(0x30, parts);
Uint8List _set(List<Uint8List> parts) => _tlv(0x31, parts);
Uint8List _octet(Uint8List v) => _tlv(0x04, [v]);
Uint8List _utf8(String s) => _tlv(0x0C, [Uint8List.fromList(utf8.encode(s))]);

Uint8List _bitString(Uint8List v, {int unused = 0}) =>
    _tlv(0x03, [Uint8List.fromList([unused, ...v])]);

Uint8List _int(BigInt v) {
  // entero positivo en complemento a dos
  var bytes = _bigToBytes(v);
  if (bytes.isEmpty) bytes = Uint8List.fromList([0]);
  if (bytes.first & 0x80 != 0) bytes = Uint8List.fromList([0, ...bytes]);
  return _tlv(0x02, [bytes]);
}

Uint8List _positiveInt(List<int> raw) {
  final b = List<int>.from(raw);
  b[0] &= 0x7F; // que no sea negativo
  if (b.every((x) => x == 0)) b[b.length - 1] = 1;
  var i = 0;
  while (i < b.length - 1 && b[i] == 0) {
    i++;
  }
  var v = Uint8List.fromList(b.sublist(i));
  if (v.first & 0x80 != 0) v = Uint8List.fromList([0, ...v]);
  return _tlv(0x02, [v]);
}

Uint8List _bigToBytes(BigInt v) {
  if (v == BigInt.zero) return Uint8List(0);
  final out = <int>[];
  var n = v;
  while (n > BigInt.zero) {
    out.insert(0, (n & BigInt.from(0xFF)).toInt());
    n >>= 8;
  }
  return Uint8List.fromList(out);
}

Uint8List _bigToFixed(BigInt v, int size) {
  final raw = _bigToBytes(v);
  if (raw.length > size) return Uint8List.fromList(raw.sublist(raw.length - size));
  return Uint8List.fromList([...List<int>.filled(size - raw.length, 0), ...raw]);
}

Uint8List _oid(String dotted) {
  final nums = dotted.split('.').map(int.parse).toList();
  final body = <int>[nums[0] * 40 + nums[1]];
  for (final n in nums.skip(2)) {
    final chunk = <int>[n & 0x7F];
    var v = n >> 7;
    while (v > 0) {
      chunk.insert(0, 0x80 | (v & 0x7F));
      v >>= 7;
    }
    body.addAll(chunk);
  }
  return _tlv(0x06, [Uint8List.fromList(body)]);
}

/// UTCTime hasta el año 2049 y GeneralizedTime desde 2050 (así lo pide X.509).
Uint8List _utcTime(DateTime t) {
  String two(int n) => n.toString().padLeft(2, '0');
  final rest = '${two(t.month)}${two(t.day)}${two(t.hour)}${two(t.minute)}'
      '${two(t.second)}Z';
  if (t.year < 2050) {
    return _tlv(0x17, [Uint8List.fromList(ascii.encode('${two(t.year % 100)}$rest'))]);
  }
  return _tlv(0x18, [Uint8List.fromList(ascii.encode('${t.year}$rest'))]);
}

String _pem(String label, Uint8List der) {
  final b64 = base64.encode(der);
  final lines = <String>[];
  for (var i = 0; i < b64.length; i += 64) {
    lines.add(b64.substring(i, min(i + 64, b64.length)));
  }
  return '-----BEGIN $label-----\n${lines.join('\n')}\n-----END $label-----\n';
}
