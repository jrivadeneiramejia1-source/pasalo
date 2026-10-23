import 'dart:io';

import 'package:pasalo_core/pasalo_core.dart';
import 'package:path/path.dart' as p;
import 'package:test/test.dart';

void main() {
  test('las rutas peligrosas quedan dentro de la carpeta (mismos casos que Windows)', () {
    final cases = <String, List<String>>{
      '../../etc/passwd': ['etc', 'passwd'],
      r'..\..\windows\evil.exe': ['windows', 'evil.exe'],
      '/abs/olute.txt': ['abs', 'olute.txt'],
      r'C:\x\y.txt': ['C_', 'x', 'y.txt'],
      'CON': ['_CON'],
      'nul.txt': ['_nul.txt'],
      'a<b>c?.txt': ['a_b_c_.txt'],
      'fin. ': ['fin'],
      '': ['archivo'],
      '..': ['archivo'],
    };
    cases.forEach((input, want) {
      expect(sanitizeRel(input), want, reason: 'sanitizeRel("$input")');
    });
  });

  test('nombres largos se acortan conservando la extensión', () {
    final s = sanitizeSegment('${'a' * 300}.pdf');
    expect(s.runes.length, 150);
    expect(s, endsWith('.pdf'));
  });

  test('caracteres de control se cambian por guion bajo', () {
    expect(sanitizeSegment('a\u0001b\u007fc'), 'a_b_c');
  });

  test('tildes y eñes no se tocan', () {
    expect(sanitizeSegment('Canción número 1.mp3'), 'Canción número 1.mp3');
  });

  test('moveUnique nunca pisa un archivo que ya estaba', () async {
    final d = await Directory.systemTemp.createTemp('pasalo_move');
    addTearDown(() => d.delete(recursive: true));
    await File(p.join(d.path, 'foto.jpg')).writeAsString('viejo');
    await File(p.join(d.path, 'a.part')).writeAsString('nuevo');
    final got = await moveUnique(p.join(d.path, 'a.part'), p.join(d.path, 'foto.jpg'));
    expect(p.basename(got), 'foto (1).jpg');
    expect(await File(p.join(d.path, 'foto.jpg')).readAsString(), 'viejo');
    expect(await File(got).readAsString(), 'nuevo');
  });

  test('parseHostPort', () {
    expect(parseHostPort('192.168.1.25'), ('192.168.1.25', 0));
    expect(parseHostPort(' 192.168.1.25:47626 '), ('192.168.1.25', 47626));
    expect(parseHostPort('https://pc.local:47625/'), ('pc.local', 47625));
    expect(parseHostPort('10.0.0.5:99999'), ('10.0.0.5', 0));
  });
}
