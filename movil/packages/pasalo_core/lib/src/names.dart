/// Nombres de archivo seguros. Es el mismo criterio que `peer.go` de Windows:
/// aunque el teléfono no tenga "nombres reservados", se limpian igual para que lo
/// recibido se pueda pasar luego a un computador sin problemas.
library;

import 'dart:io';
import 'dart:math';

import 'package:path/path.dart' as p;

const _reserved = {
  'CON', 'PRN', 'AUX', 'NUL',
  'COM1', 'COM2', 'COM3', 'COM4', 'COM5', 'COM6', 'COM7', 'COM8', 'COM9',
  'LPT1', 'LPT2', 'LPT3', 'LPT4', 'LPT5', 'LPT6', 'LPT7', 'LPT8', 'LPT9',
};

const _badChars = '<>:"|?*\\/';

/// Limpia un solo tramo de ruta ("a.jpg", "Fotos"...). Devuelve '' si no queda nada.
String sanitizeSegment(String s) {
  final b = StringBuffer();
  for (final r in s.runes) {
    if (r < 32 || r == 127) {
      b.write('_');
    } else if (r < 128 && _badChars.contains(String.fromCharCode(r))) {
      b.write('_');
    } else {
      b.writeCharCode(r);
    }
  }
  var out = b.toString();
  // quita puntos y espacios al final, y espacios al inicio
  var end = out.length;
  while (end > 0 && (out[end - 1] == '.' || out[end - 1] == ' ')) {
    end--;
  }
  out = out.substring(0, end);
  var start = 0;
  while (start < out.length && out[start] == ' ') {
    start++;
  }
  out = out.substring(start);
  if (out.isEmpty) return '';

  final base = out.split('.').first.toUpperCase();
  if (_reserved.contains(base)) out = '_$out';

  final runes = out.runes.toList();
  if (runes.length > 150) {
    var ext = p.extension(out);
    if (ext.runes.length > 20) ext = '';
    final keep = 150 - ext.runes.length;
    out = String.fromCharCodes(runes.take(keep)) + ext;
  }
  return out;
}

/// "Fotos/../a.jpg" -> ["Fotos", "a.jpg"]. Nunca sale de la carpeta de destino.
List<String> sanitizeRel(String name) {
  final segs = <String>[];
  for (final part in name.replaceAll('\\', '/').split('/')) {
    if (part.isEmpty || part == '.' || part == '..') continue;
    final s = sanitizeSegment(part);
    if (s.isNotEmpty) segs.add(s);
  }
  if (segs.isEmpty) segs.add('archivo');
  return segs;
}

/// Mueve [src] a [dst]; si [dst] ya existe usa "nombre (1).ext", "nombre (2).ext"...
/// Nunca pisa un archivo que ya estaba.
Future<String> moveUnique(String src, String dst) async {
  final ext = p.extension(dst);
  final base = ext.isEmpty ? dst : dst.substring(0, dst.length - ext.length);
  var cand = dst;
  for (var i = 1; i < 10000; i++) {
    if (await FileSystemEntity.type(cand, followLinks: false) ==
        FileSystemEntityType.notFound) {
      Object? last;
      for (var t = 0; t < 5; t++) {
        try {
          await File(src).rename(cand);
          return cand;
        } on FileSystemException catch (e) {
          last = e;
          await Future<void>.delayed(const Duration(milliseconds: 150));
        }
      }
      throw last!;
    }
    cand = '$base ($i)$ext';
  }
  throw const FileSystemException('demasiados archivos con el mismo nombre');
}

final _rng = Random.secure();

/// [n] bytes al azar escritos en hexadecimal (2 letras por byte), como en Windows.
String randomId(int n) {
  final b = StringBuffer();
  for (var i = 0; i < n; i++) {
    b.write(_rng.nextInt(256).toRadixString(16).padLeft(2, '0'));
  }
  return b.toString();
}
