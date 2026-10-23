/// Núcleo de Pásalo para teléfonos: mismo protocolo que Pásalo para Windows.
library;

export 'src/cert.dart' show Identity, fingerprintOf, loadOrCreateIdentity, generateIdentity;
export 'src/config.dart';
export 'src/constants.dart';
export 'src/engine.dart'
    show Engine, EngineOptions, EngineReceiving, EngineSending, EngineDiscovery, SendFile, parseHostPort, cleanName;
export 'src/models.dart';
export 'src/names.dart' show sanitizeRel, sanitizeSegment, moveUnique, randomId;
export 'src/net_info.dart';
