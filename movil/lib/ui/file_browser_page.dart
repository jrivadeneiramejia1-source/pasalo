import 'dart:async';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:lucide_icons_flutter/lucide_icons.dart';
import 'package:path/path.dart' as p;

import '../app/controller.dart';
import '../app/format.dart';
import '../app/platform.dart';
import '../app/theme.dart';
import 'send_page.dart' show FileThumb;
import 'widgets.dart';

/// Explorador de archivos propio (Android con acceso a todos los archivos).
/// Las carpetas y los archivos se marcan y se envían por su ruta real: no se
/// hacen copias, así que un video de varios GB sale tal cual.
class FileBrowserPage extends StatefulWidget {
  const FileBrowserPage({super.key, this.startPath, this.rootsOverride});

  final String? startPath;

  /// Solo para pruebas: raíces del explorador.
  final List<Shortcut>? rootsOverride;

  @override
  State<FileBrowserPage> createState() => _FileBrowserPageState();
}

class _Entry {
  _Entry(this.path, this.isDir, this.size, this.modified);
  final String path;
  final bool isDir;
  final int size;
  final DateTime modified;
  String get name => p.basename(path);
}

class _FileBrowserPageState extends State<FileBrowserPage> {
  late final AppController app = AppScope.of(context);
  List<Shortcut> _roots = const [];
  List<Shortcut> _shortcuts = const [];
  String? _dir; // null = lista de almacenamientos
  List<_Entry> _entries = const [];
  final Set<String> _selected = {};
  String? _error;
  bool _loading = true;
  bool _recentFirst = true;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) => _init());
  }

  Future<void> _init() async {
    _roots = widget.rootsOverride ?? await app.platform.storageRoots();
    _shortcuts = widget.rootsOverride != null ? const [] : await app.platform.shortcuts();
    if (!mounted) return;
    final start = widget.startPath;
    if (start != null && Directory(start).existsSync()) {
      await _open(start);
    } else if (_roots.length == 1) {
      await _open(_roots.first.path);
    } else {
      setState(() => _loading = false);
    }
  }

  String? get _root {
    final d = _dir;
    if (d == null) return null;
    for (final r in _roots) {
      if (p.isWithin(r.path, d) || p.equals(r.path, d)) return r.path;
    }
    return null;
  }

  Future<void> _open(String path) async {
    setState(() {
      _loading = true;
      _error = null;
    });
    final out = <_Entry>[];
    String? err;
    try {
      await for (final e in Directory(path).list(followLinks: false).handleError((Object _) {})) {
        final name = p.basename(e.path);
        if (name.startsWith('.')) continue;
        try {
          final st = e.statSync();
          if (e is Directory) {
            out.add(_Entry(e.path, true, 0, st.modified));
          } else if (e is File) {
            out.add(_Entry(e.path, false, st.size, st.modified));
          }
        } on FileSystemException {
          // un archivo que no se deja leer se omite
        }
      }
    } on FileSystemException catch (e) {
      err = 'No puedo abrir esta carpeta${e.osError != null ? ' (${e.osError!.message})' : ''}.';
    }
    if (!mounted) return;
    setState(() {
      _dir = path;
      _entries = out;
      _error = err;
      _loading = false;
    });
    _sort();
  }

  void _sort() {
    final list = [..._entries];
    list.sort((a, b) {
      if (a.isDir != b.isDir) return a.isDir ? -1 : 1;
      if (!a.isDir && _recentFirst) return b.modified.compareTo(a.modified);
      return a.name.toLowerCase().compareTo(b.name.toLowerCase());
    });
    setState(() => _entries = list);
  }

  Future<bool> _up() async {
    final d = _dir;
    if (d == null) return false;
    final root = _root;
    if (root == null || p.equals(root, d)) {
      if (_roots.length > 1 || root == null) {
        setState(() {
          _dir = null;
          _entries = const [];
        });
        return true;
      }
      return false;
    }
    await _open(p.dirname(d));
    return true;
  }

  int _selectedBytes() {
    var n = 0;
    for (final e in _entries) {
      if (_selected.contains(e.path) && !e.isDir) n += e.size;
    }
    return n;
  }

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    final dir = _dir;
    final allFilesHere = _entries.where((e) => !e.isDir).map((e) => e.path).toList();
    final allSelected = allFilesHere.isNotEmpty && allFilesHere.every(_selected.contains);

    return PopScope<List<String>>(
      canPop: false,
      onPopInvokedWithResult: (didPop, _) async {
        if (didPop) return;
        if (!await _up() && context.mounted) Navigator.of(context).pop();
      },
      child: Scaffold(
        body: SafeArea(
          child: Column(children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 12, 20, 6),
              child: Row(children: [
                PIconButton(
                  icon: LucideIcons.arrowLeft,
                  tooltip: 'Volver',
                  filled: true,
                  onPressed: () async {
                    if (!await _up() && context.mounted) Navigator.of(context).pop();
                  },
                ),
                const SizedBox(width: 14),
                Expanded(
                  child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                    Text('Elegir', style: ts(24, FontWeight.w800, c.ink, letter: -0.7)),
                    Text(
                      dir == null ? 'Dónde están tus archivos' : _crumb(dir),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: ts(13.5, FontWeight.w400, c.ink2),
                    ),
                  ]),
                ),
                if (dir != null)
                  PIconButton(
                    icon: _recentFirst ? LucideIcons.clock : LucideIcons.arrowDownAZ,
                    tooltip: _recentFirst ? 'Ordenados por fecha. Tocar para ordenar por nombre' : 'Ordenados por nombre. Tocar para ordenar por fecha',
                    onPressed: () {
                      _recentFirst = !_recentFirst;
                      _sort();
                    },
                  ),
              ]),
            ),
            if (_shortcuts.isNotEmpty)
              SizedBox(
                height: 52,
                child: ListView.separated(
                  scrollDirection: Axis.horizontal,
                  padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 4),
                  itemCount: _shortcuts.length,
                  separatorBuilder: (_, _) => const SizedBox(width: 8),
                  itemBuilder: (_, i) {
                    final s = _shortcuts[i];
                    final on = dir != null && p.equals(dir, s.path);
                    return _ShortcutChip(
                      key: ValueKey('sc-${s.key}'),
                      label: s.label,
                      selected: on,
                      onTap: () => _open(s.path),
                    );
                  },
                ),
              ),
            Expanded(
              child: _loading
                  ? const Center(child: CircularProgressIndicator())
                  : dir == null
                      ? _RootList(roots: _roots, onOpen: _open)
                      : _error != null
                          ? Center(
                              child: Padding(
                                padding: const EdgeInsets.all(24),
                                child: Text(_error!,
                                    textAlign: TextAlign.center, style: ts(15, FontWeight.w600, c.bad)),
                              ),
                            )
                          : _entries.isEmpty
                              ? Center(child: Text('Esta carpeta está vacía.', style: ts(15, FontWeight.w400, c.ink3)))
                              : Column(children: [
                                  if (allFilesHere.isNotEmpty)
                                    Padding(
                                      padding: const EdgeInsets.fromLTRB(20, 0, 20, 0),
                                      child: Align(
                                        alignment: Alignment.centerRight,
                                        child: PButton(
                                          label: allSelected ? 'Quitar selección' : 'Marcar todos los archivos',
                                          kind: PBtn.quiet,
                                          small: true,
                                          onPressed: () => setState(() {
                                            if (allSelected) {
                                              _selected.removeAll(allFilesHere);
                                            } else {
                                              _selected.addAll(allFilesHere);
                                            }
                                          }),
                                        ),
                                      ),
                                    ),
                                  Expanded(
                                    child: ListView.builder(
                                      padding: const EdgeInsets.fromLTRB(12, 0, 12, 12),
                                      itemCount: _entries.length,
                                      itemBuilder: (_, i) {
                                        final e = _entries[i];
                                        return _EntryRow(
                                          key: ValueKey(e.path),
                                          entry: e,
                                          selected: _selected.contains(e.path),
                                          onToggle: () => setState(() {
                                            if (!_selected.remove(e.path)) _selected.add(e.path);
                                          }),
                                          onOpen: e.isDir
                                              ? () => _open(e.path)
                                              : () => setState(() {
                                                    if (!_selected.remove(e.path)) _selected.add(e.path);
                                                  }),
                                        );
                                      },
                                    ),
                                  ),
                                ]),
            ),
            if (_selected.isNotEmpty)
              Container(
                padding: const EdgeInsets.fromLTRB(20, 12, 20, 14),
                decoration: BoxDecoration(
                  color: c.surface,
                  border: Border(top: BorderSide(color: c.line)),
                ),
                child: Row(children: [
                  Expanded(
                    child: Text(
                      '${plural(_selected.length, 'elegido', 'elegidos')}${_selectedBytes() > 0 ? ' · ${fmtBytes(_selectedBytes())}' : ''}',
                      style: ts(14.5, FontWeight.w700, c.ink),
                    ),
                  ),
                  PButton(
                    key: const ValueKey('browser-done'),
                    label: 'Listo',
                    icon: LucideIcons.check,
                    onPressed: () => Navigator.of(context).pop(_selected.toList()),
                  ),
                ]),
              ),
          ]),
        ),
      ),
    );
  }

  String _crumb(String path) {
    final root = _root;
    if (root == null) return path;
    final rel = p.relative(path, from: root);
    final label = _roots.firstWhere((r) => r.path == root).label;
    if (rel == '.') return label;
    const names = {
      'Download': 'Descargas',
      'Documents': 'Documentos',
      'Pictures': 'Imágenes',
      'Movies': 'Videos',
      'Music': 'Música',
      'DCIM': 'Cámara',
    };
    final parts = rel.split(p.separator);
    parts[0] = names[parts[0]] ?? parts[0];
    return '$label › ${parts.join(' › ')}';
  }
}

class _ShortcutChip extends StatelessWidget {
  const _ShortcutChip({super.key, required this.label, required this.selected, required this.onTap});
  final String label;
  final bool selected;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    return Material(
      color: selected ? c.blueSoft : c.surface,
      shape: StadiumBorder(side: BorderSide(color: selected ? c.blue : c.lineStrong)),
      child: InkWell(
        customBorder: const StadiumBorder(),
        onTap: onTap,
        child: Container(
          constraints: const BoxConstraints(minHeight: 44),
          padding: const EdgeInsets.symmetric(horizontal: 16),
          alignment: Alignment.center,
          child: Text(label, style: ts(14, FontWeight.w600, selected ? c.blueText : c.ink2)),
        ),
      ),
    );
  }
}

class _RootList extends StatelessWidget {
  const _RootList({required this.roots, required this.onOpen});
  final List<Shortcut> roots;
  final void Function(String path) onOpen;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    if (roots.isEmpty) {
      return Center(
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: Text('No encuentro el almacenamiento del teléfono.',
              textAlign: TextAlign.center, style: ts(15, FontWeight.w600, c.bad)),
        ),
      );
    }
    return ListView(padding: const EdgeInsets.all(20), children: [
      for (final r in roots)
        Padding(
          padding: const EdgeInsets.only(bottom: 10),
          child: Material(
            color: c.surface,
            shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(16), side: BorderSide(color: c.line)),
            child: InkWell(
              borderRadius: BorderRadius.circular(16),
              onTap: () => onOpen(r.path),
              child: Padding(
                padding: const EdgeInsets.all(14),
                child: Row(children: [
                  Container(
                    width: 44,
                    height: 44,
                    decoration: BoxDecoration(color: c.blueSoft, borderRadius: BorderRadius.circular(13)),
                    child: Icon(LucideIcons.smartphone, size: 21, color: c.blueText),
                  ),
                  const SizedBox(width: 14),
                  Expanded(child: Text(r.label, style: ts(15.5, FontWeight.w700, c.ink))),
                  Icon(LucideIcons.chevronRight, size: 20, color: c.ink3),
                ]),
              ),
            ),
          ),
        ),
    ]);
  }
}

class _EntryRow extends StatelessWidget {
  const _EntryRow({
    super.key,
    required this.entry,
    required this.selected,
    required this.onToggle,
    required this.onOpen,
  });

  final _Entry entry;
  final bool selected;
  final VoidCallback onToggle;
  final VoidCallback onOpen;

  @override
  Widget build(BuildContext context) {
    final c = context.c;
    final kind = fileKind(entry.name, isDir: entry.isDir);
    final meta = entry.isDir
        ? 'Carpeta'
        : '${fmtBytes(entry.size)} · ${entry.modified.day}/${entry.modified.month}/${entry.modified.year}';
    return Material(
      color: selected ? c.blueSoft : Colors.transparent,
      borderRadius: BorderRadius.circular(14),
      child: InkWell(
        borderRadius: BorderRadius.circular(14),
        onTap: onOpen,
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 6),
          child: Row(children: [
            FileThumb(path: entry.path, kind: kind, size: 46),
            const SizedBox(width: 12),
            Expanded(
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                Text(entry.name,
                    maxLines: 1, overflow: TextOverflow.ellipsis, style: ts(15, FontWeight.w600, c.ink)),
                Text(meta, maxLines: 1, overflow: TextOverflow.ellipsis, style: ts(12.5, FontWeight.w400, c.ink2)),
              ]),
            ),
            Semantics(
              checked: selected,
              label: 'Marcar ${entry.name}',
              child: InkResponse(
                key: ValueKey('check-${entry.name}'),
                onTap: onToggle,
                radius: 26,
                child: SizedBox(
                  width: 48,
                  height: 48,
                  child: Center(
                    child: AnimatedContainer(
                      duration: const Duration(milliseconds: 150),
                      width: 26,
                      height: 26,
                      decoration: BoxDecoration(
                        color: selected ? c.blue : Colors.transparent,
                        borderRadius: BorderRadius.circular(8),
                        border: Border.all(color: selected ? c.blue : c.lineStrong, width: 2),
                      ),
                      child: selected ? const Icon(LucideIcons.check, size: 16, color: Colors.white) : null,
                    ),
                  ),
                ),
              ),
            ),
          ]),
        ),
      ),
    );
  }
}
