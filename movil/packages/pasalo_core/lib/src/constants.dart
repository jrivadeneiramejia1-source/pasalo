/// Valores del protocolo. Son los mismos que usa Pásalo para Windows
/// (`app.go`, `peer.go`): si se cambian aquí, los equipos dejan de verse.
library;

const String kCoreVersion = '1.0.0';

/// Puerto TCP para recibir (se prueban hasta [kPortTries] puertos seguidos).
const int kDefaultPeerPort = 47625;

/// Puerto UDP para encontrar equipos.
const int kDefaultDiscPort = 47625;

const int kPortTries = 10;

/// Un equipo deja de aparecer si no se le oye en este tiempo.
const Duration kDeviceTtl = Duration(seconds: 7);

const int kMaxHistory = 30;

/// Cuánto espera el que recibe a que la persona acepte.
const Duration kOfferWait = Duration(seconds: 90);

/// Si el otro equipo no manda datos en este tiempo, se corta.
const Duration kIdleReadLimit = Duration(seconds: 60);

/// Una recepción sin actividad por este tiempo se da por perdida.
const Duration kSessionStale = Duration(minutes: 3);

/// Tope del cuerpo de una oferta (igual que Windows: 64 MB).
const int kMaxOfferBytes = 64 << 20;

const String kJsonUtf8 = 'application/json; charset=utf-8';

/// Se junta hasta este tamaño antes de escribir en disco (menos idas y vueltas).
const int copyBufSize = 1 << 20;
