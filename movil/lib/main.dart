import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_localizations/flutter_localizations.dart';
import 'package:lucide_icons_flutter/lucide_icons.dart';

import 'app/controller.dart';
import 'app/platform.dart';
import 'app/theme.dart';
import 'ui/home_page.dart';
import 'ui/incoming_sheet.dart';
import 'ui/widgets.dart';

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  final controller = AppController(MobilePlatform());
  runApp(PasaloApp(controller: controller));
  unawaited(controller.init());
}

class PasaloApp extends StatelessWidget {
  const PasaloApp({super.key, required this.controller});
  final AppController controller;

  @override
  Widget build(BuildContext context) {
    return AppScope(
      controller: controller,
      child: MaterialApp(
        title: 'Pásalo',
        debugShowCheckedModeBanner: false,
        theme: buildTheme(Brightness.light),
        darkTheme: buildTheme(Brightness.dark),
        themeMode: ThemeMode.system,
        locale: const Locale('es', 'CO'),
        supportedLocales: const [Locale('es', 'CO'), Locale('es')],
        localizationsDelegates: const [
          GlobalMaterialLocalizations.delegate,
          GlobalWidgetsLocalizations.delegate,
          GlobalCupertinoLocalizations.delegate,
        ],
        home: const _Root(),
      ),
    );
  }
}

/// Muestra "Cargando", un error, o la app; y abre la ventana de "¿aceptas?"
/// cada vez que llega una solicitud.
class _Root extends StatefulWidget {
  const _Root();

  @override
  State<_Root> createState() => _RootState();
}

class _RootState extends State<_Root> {
  String? _shown;
  bool _open = false;
  AppController? _app;

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    final app = AppScope.of(context);
    if (!identical(app, _app)) {
      _app?.removeListener(_check);
      _app = app..addListener(_check);
    }
    WidgetsBinding.instance.addPostFrameCallback((_) => _check());
  }

  @override
  void dispose() {
    _app?.removeListener(_check);
    super.dispose();
  }

  void _check() {
    final app = _app;
    if (!mounted || app == null || !app.ready) return;
    final list = app.engine.incoming;
    if (list.isEmpty) {
      _shown = null;
      return;
    }
    if (_open || _shown == list.first.id) return;
    _shown = list.first.id;
    _open = true;
    final id = list.first.id;
    showModalBottomSheet<void>(
      context: context,
      isScrollControlled: true,
      isDismissible: false,
      enableDrag: false,
      useRootNavigator: true,
      backgroundColor: context.c.surface,
      shape: const RoundedRectangleBorder(borderRadius: BorderRadius.vertical(top: Radius.circular(28))),
      builder: (_) => _IncomingHost(id: id),
    ).whenComplete(() {
      _open = false;
      // si quedó otra solicitud esperando, se muestra enseguida
      WidgetsBinding.instance.addPostFrameCallback((_) => _check());
    });
  }

  @override
  Widget build(BuildContext context) {
    final app = AppScope.of(context);
    final c = context.c;
    if (app.fatal != null) {
      return Scaffold(
        body: SafeArea(
          child: Center(
            child: Padding(
              padding: const EdgeInsets.all(28),
              child: Column(mainAxisSize: MainAxisSize.min, children: [
                Icon(LucideIcons.triangleAlert, size: 40, color: c.bad),
                const SizedBox(height: 14),
                Text('Pásalo no pudo arrancar', style: ts(20, FontWeight.w800, c.ink)),
                const SizedBox(height: 8),
                Text(app.fatal!, textAlign: TextAlign.center, style: ts(14, FontWeight.w400, c.ink2)),
              ]),
            ),
          ),
        ),
      );
    }
    if (!app.ready) {
      return Scaffold(
        body: Center(child: Column(mainAxisSize: MainAxisSize.min, children: [
          const PasaloLogo(size: 72),
          const SizedBox(height: 18),
          Text('Pásalo', style: ts(24, FontWeight.w800, c.ink, letter: -0.6)),
        ])),
      );
    }
    return const HomePage();
  }
}

/// Cierra sola la ventana si el que enviaba se fue antes de que decidieran.
class _IncomingHost extends StatelessWidget {
  const _IncomingHost({required this.id});
  final String id;

  @override
  Widget build(BuildContext context) {
    final app = AppScope.of(context);
    final exists = app.engine.incoming.any((x) => x.id == id);
    if (!exists) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (context.mounted) Navigator.of(context, rootNavigator: true).pop();
      });
    }
    return PopScope(canPop: false, child: IncomingSheet(incomingId: id));
  }
}
