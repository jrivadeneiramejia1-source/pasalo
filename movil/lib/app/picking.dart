import 'dart:io';

import 'package:file_picker/file_picker.dart';
import 'package:path/path.dart' as p;
import 'package:path_provider/path_provider.dart';

/// Abre el selector del sistema y devuelve rutas reales de archivos.
/// Si el sistema entrega un archivo sin ruta (por ejemplo una dirección de
/// contenido), se copia a la carpeta temporal de la app para poder enviarlo.
Future<List<String>> pickWithSystemPicker({required bool media}) async {
  final files = await FilePicker.pickFiles(type: media ? FileType.media : FileType.any);
  if (files.isEmpty) return const [];
  final out = <String>[];
  Directory? tmp;
  for (final f in files) {
    final path = f.path;
    if (path != null && File(path).existsSync()) {
      out.add(path);
      continue;
    }
    tmp ??= await Directory(p.join((await getTemporaryDirectory()).path, 'elegidos')).create(recursive: true);
    final dest = File(p.join(tmp.path, '${DateTime.now().microsecondsSinceEpoch}_${f.name}'));
    final sink = dest.openWrite();
    try {
      await sink.addStream(f.readAsByteStream());
    } finally {
      await sink.close();
    }
    out.add(dest.path);
  }
  return out;
}

Future<void> clearPickerCache() async {
  try {
    await FilePicker.clearTemporaryFiles();
    final tmp = Directory(p.join((await getTemporaryDirectory()).path, 'elegidos'));
    if (await tmp.exists()) await tmp.delete(recursive: true);
  } on Object {
    // no importa si no se puede limpiar
  }
}

Future<String?> pickFolderPath(String title) => FilePicker.getDirectoryPath(dialogTitle: title);
