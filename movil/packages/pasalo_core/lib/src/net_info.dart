library;

import 'dart:io';

/// Una dirección de este equipo en la red local.
class LocalAddress {
  LocalAddress(this.ip, this.ifaceName, this.rank);

  final String ip;
  final String ifaceName;

  /// 0 = red de casa u oficina, 4 = adaptador virtual (se muestra al final).
  final int rank;

  /// Los tres primeros números ("192.168.1"), para buscar en toda la red local.
  String get prefix24 => ip.substring(0, ip.lastIndexOf('.'));
}

/// De dónde sale la lista de direcciones. Se puede cambiar en las pruebas.
abstract class NetInfo {
  Future<List<LocalAddress>> localAddresses();
}

class SystemNetInfo implements NetInfo {
  const SystemNetInfo();

  // Datos móviles (no sirven para hablar con equipos de la red local).
  static const _cellular = ['rmnet', 'ccmni', 'pdp_ip', 'clat', 'ifb', 'dummy'];
  static const _virtual = [
    'vethernet', 'vmware', 'virtualbox', 'hyper-v', 'docker', 'veth',
    'wsl', 'vpn', 'tap', 'tun', 'utun', 'br-',
  ];

  @override
  Future<List<LocalAddress>> localAddresses() async {
    List<NetworkInterface> ifs;
    try {
      ifs = await NetworkInterface.list(
        includeLoopback: false,
        includeLinkLocal: false,
        type: InternetAddressType.IPv4,
      );
    } on SocketException {
      return [];
    }
    final out = <LocalAddress>[];
    for (final ifc in ifs) {
      final low = ifc.name.toLowerCase();
      if (_cellular.any(low.contains)) continue;
      for (final a in ifc.addresses) {
        if (a.type != InternetAddressType.IPv4 || a.isLoopback || a.isLinkLocal) {
          continue;
        }
        out.add(LocalAddress(a.address, ifc.name, _rank(a.rawAddress, low)));
      }
    }
    out.sort((a, b) => a.rank.compareTo(b.rank));
    return out;
  }

  static int _rank(List<int> ip, String lowName) {
    if (_virtual.any(lowName.contains)) return 4;
    if (ip[0] == 192 && ip[1] == 168) return 0;
    if (ip[0] == 10) return 1;
    if (ip[0] == 172 && ip[1] >= 16 && ip[1] <= 31) return 2;
    return 3;
  }
}
