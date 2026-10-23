library;

/// Información de un equipo, como la manda `GET /v1/info` y la oferta.
class PeerInfo {
  PeerInfo({
    required this.id,
    required this.name,
    required this.os,
    required this.version,
    required this.receiving,
  });

  final String id;
  final String name;
  final String os;
  final String version;
  final bool receiving;

  Map<String, Object?> toJson() => {
        'id': id,
        'name': name,
        'os': os,
        'version': version,
        'receiving': receiving,
      };

  factory PeerInfo.fromJson(Map<String, Object?> j) => PeerInfo(
        id: (j['id'] as String?) ?? '',
        name: (j['name'] as String?) ?? '',
        os: (j['os'] as String?) ?? '',
        version: (j['version'] as String?) ?? '',
        receiving: (j['receiving'] as bool?) ?? false,
      );
}

/// Un archivo dentro de una oferta. [name] es una ruta relativa con "/".
class OfferFile {
  OfferFile({required this.name, required this.size, required this.mtime});

  final String name;
  final int size;

  /// Segundos desde 1970 (0 si no se conoce).
  final int mtime;

  Map<String, Object?> toJson() => {'name': name, 'size': size, 'mtime': mtime};
}

/// Un equipo encontrado en la red.
class Device {
  Device({
    required this.id,
    required this.name,
    required this.os,
    required this.addr,
    required this.port,
    required this.fp,
    this.manual = false,
    DateTime? lastSeen,
  }) : lastSeen = lastSeen ?? DateTime.now();

  final String id;
  final String name;
  final String os;
  final String addr;
  final int port;

  /// Huella del certificado que anunció el equipo.
  final String fp;
  final bool manual;
  DateTime lastSeen;
}

/// Una solicitud de recepción esperando que la persona acepte o rechace.
class Incoming {
  Incoming({
    required this.id,
    required this.from,
    required this.addr,
    required this.count,
    required this.total,
    required this.names,
  }) : created = DateTime.now();

  final String id;
  final String from;
  final String addr;
  final int count;
  final int total;
  final List<String> names;
  final DateTime created;
}

/// Un archivo o carpeta elegido para enviar.
class FileItem {
  FileItem({
    required this.id,
    required this.path,
    required this.name,
    required this.isDir,
    this.size = 0,
    this.count = 0,
    this.ready = false,
  });

  final String id;
  final String path;
  final String name;
  final bool isDir;
  int size;
  int count;
  bool ready;
}

enum TransferDir { send, recv }

enum TransferStatus { preparing, waiting, active, done, error, canceled, rejected }

extension TransferStatusX on TransferStatus {
  bool get isBusy =>
      this == TransferStatus.preparing ||
      this == TransferStatus.waiting ||
      this == TransferStatus.active;
}

/// Una transferencia (en curso o ya terminada) para mostrar en pantalla.
class Transfer {
  Transfer({
    required this.id,
    required this.dir,
    required this.peer,
    this.status = TransferStatus.preparing,
    this.total = 0,
    this.files = 0,
    this.dest = '',
  }) : started = DateTime.now();

  final String id;
  final TransferDir dir;
  final String peer;
  TransferStatus status;
  String err = '';
  int total;
  int files;
  String current = '';
  String dest;

  /// Ruta que se abre con "Abrir carpeta".
  String reveal = '';
  final DateTime started;
  DateTime? ended;

  /// Bytes ya movidos y archivos ya terminados.
  int done = 0;
  int filesDone = 0;
  bool canceled = false;

  /// Para avisar al otro equipo antes de cortar la conexión (solo envíos).
  Future<void> Function()? cancelHook;
  void Function()? abort;

  /// La persona ya pidió cancelar y se está avisando al otro equipo.
  bool cancelling = false;

  // velocidad suavizada (bytes por segundo) y tiempo que falta
  double speed = 0;
  int eta = 0;
  DateTime? _sampleT;
  int _sampleB = 0;

  void sampleSpeed(DateTime now) {
    if (status != TransferStatus.active) {
      speed = 0;
      eta = 0;
      return;
    }
    final t0 = _sampleT;
    if (t0 == null) {
      _sampleT = now;
      _sampleB = done;
    } else {
      final dt = now.difference(t0).inMilliseconds;
      if (dt >= 400) {
        final inst = (done - _sampleB) * 1000 / dt;
        speed = speed == 0 ? inst : speed * 0.6 + inst * 0.4;
        _sampleT = now;
        _sampleB = done;
      }
    }
    eta = (speed > 1 && total > done) ? ((total - done) / speed).floor() : 0;
  }

  double get progress => total > 0 ? (done / total).clamp(0.0, 1.0) : 0.0;
}

/// Error con un mensaje listo para mostrarle a la persona (en español).
class PasaloException implements Exception {
  PasaloException(this.message);
  final String message;
  @override
  String toString() => message;
}
