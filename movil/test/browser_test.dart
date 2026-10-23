import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:path/path.dart' as p;

import 'support.dart';

void main() {
  testWidgets('Explorador: navega, marca archivos y una carpeta, y los agrega al envío', (tester) async {
    final h = await boot(tester, allFiles: true, dirName: 'pasalo_ui_explorador');
    final sd = Directory(p.join(h.platform.root.path, 'sdcard'))..createSync();
    final dl = Directory(p.join(sd.path, 'Download'))..createSync();
    File(p.join(dl.path, 'Contrato.pdf')).writeAsBytesSync(List.filled(500 * 1024, 1));
    File(p.join(dl.path, 'Foto.jpg')).writeAsBytesSync(List.filled(2 * 1024 * 1024, 2));
    File(p.join(dl.path, '.oculto')).writeAsBytesSync([1]);
    Directory(p.join(dl.path, 'Proyecto')).createSync();
    File(p.join(dl.path, 'Proyecto', 'notas.txt')).writeAsBytesSync([1, 2, 3]);
    Directory(p.join(sd.path, 'DCIM', 'Camera')).createSync(recursive: true);

    await h.show();
    await tester.tap(find.byKey(const ValueKey('go-send')));
    await nav(tester);
    await tester.tap(find.text('Archivos'));
    await nav(tester);
    await until(tester, () => find.text('Elegir').evaluate().isNotEmpty, what: 'explorador');
    await until(tester, () => find.text('Almacenamiento interno').evaluate().isNotEmpty, what: 'carpeta raíz');

    // atajo a Descargas
    await tester.tap(find.byKey(const ValueKey('sc-downloads')));
    await until(tester, () => find.text('Contrato.pdf').evaluate().isNotEmpty, what: 'archivos de Descargas');
    expect(find.text('Foto.jpg'), findsOneWidget);
    expect(find.text('Proyecto'), findsOneWidget);
    expect(find.text('.oculto'), findsNothing, reason: 'los archivos ocultos no se muestran');
    await expectLater(find.byType(MaterialApp), matchesGoldenFile('goldens/13_explorador.png'));

    // marcar un archivo y la carpeta
    await tester.tap(find.byKey(const ValueKey('check-Contrato.pdf')));
    await tester.tap(find.byKey(const ValueKey('check-Proyecto')));
    await tester.pump(const Duration(milliseconds: 200));
    expect(find.textContaining('2 elegidos'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('browser-done')));
    await nav(tester);
    await refresh(tester);

    final names = h.engine.selection.map((e) => e.name).toSet();
    expect(names, {'Contrato.pdf', 'Proyecto'});
    expect(h.engine.selection.firstWhere((e) => e.name == 'Proyecto').isDir, isTrue);
    expect(find.text('Contrato.pdf'), findsOneWidget);
    await h.close();
  });

  testWidgets('Explorador: el botón de atrás sube de carpeta antes de salir', (tester) async {
    final h = await boot(tester, allFiles: true, dirName: 'pasalo_ui_explorador');
    final sd = Directory(p.join(h.platform.root.path, 'sdcard'))..createSync();
    Directory(p.join(sd.path, 'Download', 'Sub')).createSync(recursive: true);
    File(p.join(sd.path, 'Download', 'Sub', 'a.txt')).writeAsBytesSync([1]);
    await h.show();
    await tester.tap(find.byKey(const ValueKey('go-send')));
    await nav(tester);
    await tester.tap(find.text('Archivos'));
    await nav(tester);
    await tester.tap(find.byKey(const ValueKey('sc-downloads')));
    await until(tester, () => find.text('Sub').evaluate().isNotEmpty, what: 'carpeta Sub');
    await tester.tap(find.text('Sub'));
    await until(tester, () => find.text('a.txt').evaluate().isNotEmpty, what: 'archivo a.txt');
    // atrás (gesto del sistema): vuelve a Descargas, no sale
    final dynamic nav1 = tester.state(find.byType(Navigator));
    await nav1.maybePop();
    await until(tester, () => find.text('Sub').evaluate().isNotEmpty, what: 'volver a Descargas');
    expect(find.text('Elegir'), findsOneWidget);
    await h.close();
  });

  testWidgets('Explorador: sin permiso se usa el selector del sistema (no se abre el explorador)', (tester) async {
    final h = await boot(tester, dirName: 'pasalo_ui_explorador');
    expect(h.app.canBrowse, isFalse);
    await h.close();
  });
}
