/// Formatos de texto en español colombiano (igual que `web/app.js`).
library;

String fmtBytes(num n) {
  if (n <= 0) return '0 B';
  const u = ['B', 'KB', 'MB', 'GB', 'TB'];
  var i = 0;
  var v = n.toDouble();
  while (v >= 1024 && i < u.length - 1) {
    v /= 1024;
    i++;
  }
  if (i == 0) return '${v.round()} B';
  final s = v.toStringAsFixed(1);
  final txt = s.endsWith('.0') ? s.substring(0, s.length - 2) : s;
  return '${txt.replaceAll('.', ',')} ${u[i]}';
}

String fmtEta(int s) {
  if (s < 60) return '$s s';
  if (s < 3600) return '${(s / 60).ceil()} min';
  return '${s ~/ 3600} h ${((s % 3600) / 60).round()} min';
}

String ago(DateTime t, {DateTime? now}) {
  final s = (now ?? DateTime.now()).difference(t).inSeconds.clamp(0, 1 << 31);
  if (s < 45) return 'hace un momento';
  if (s < 3600) return 'hace ${(s / 60).round()} min';
  if (s < 86400) return 'hace ${(s / 3600).round()} h';
  return '${t.day}/${t.month}/${t.year}';
}

String plural(int n, String one, String many) => '$n ${n == 1 ? one : many}';

String baseName(String path) {
  final parts = path.split(RegExp(r'[\\/]+')).where((e) => e.isNotEmpty).toList();
  return parts.isEmpty ? path : parts.last;
}

enum FileKind { folder, image, video, audio, sheet, zip, code, doc, apk, other }

const _kinds = {
  FileKind.image: ['jpg', 'jpeg', 'png', 'gif', 'webp', 'bmp', 'svg', 'heic', 'heif', 'tif', 'tiff', 'ico', 'raw', 'dng'],
  FileKind.video: ['mp4', 'mkv', 'mov', 'avi', 'wmv', 'webm', 'flv', 'm4v', 'mpg', 'mpeg', '3gp'],
  FileKind.audio: ['mp3', 'wav', 'flac', 'ogg', 'm4a', 'aac', 'wma', 'opus', 'amr'],
  FileKind.sheet: ['xls', 'xlsx', 'csv', 'ods'],
  FileKind.zip: ['zip', 'rar', '7z', 'tar', 'gz', 'iso', 'bz2', 'xz'],
  FileKind.code: ['js', 'ts', 'py', 'ps1', 'json', 'html', 'css', 'sh', 'bat', 'cs', 'java', 'go', 'xml', 'yml', 'yaml', 'sql', 'md', 'cmd', 'dart', 'kt'],
  FileKind.doc: ['pdf', 'doc', 'docx', 'txt', 'rtf', 'odt', 'ppt', 'pptx', 'odp'],
  FileKind.apk: ['apk', 'xapk', 'apks'],
};

FileKind fileKind(String name, {bool isDir = false}) {
  if (isDir) return FileKind.folder;
  final dot = name.lastIndexOf('.');
  final ext = dot < 0 ? '' : name.substring(dot + 1).toLowerCase();
  for (final e in _kinds.entries) {
    if (e.value.contains(ext)) return e.key;
  }
  return FileKind.other;
}
