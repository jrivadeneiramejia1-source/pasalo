#!/usr/bin/env python3
"""Empaqueta un binario darwin de Pásalo en un bundle Pasalo.app dentro de un .zip.

Funciona en Linux, macOS y Windows (solo usa la biblioteca estándar de Python 3):
- Genera un archivo AppIcon.icns válido a partir de los PNG de assets/.
- Crea Contents/Info.plist con descripción de red local para macOS Sequoia+.
- Fija permisos Unix 0755 en Pasalo.app/Contents/MacOS/Pasalo dentro del .zip.
"""

from __future__ import annotations

import argparse
import os
import stat
import struct
import sys
import zipfile
from xml.sax.saxutils import escape


def build_icns(png256: bytes, png512: bytes) -> bytes:
    chunks = bytearray()
    for tag, data in ((b"ic08", png256), (b"ic09", png512)):
        chunks += tag + struct.pack(">I", len(data) + 8) + data
    total = 8 + len(chunks)
    return b"icns" + struct.pack(">I", total) + bytes(chunks)


def build_info_plist(version: str) -> bytes:
    v = escape(version.lstrip("v") or "2.4.0")
    xml = f"""<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
\t<key>CFBundleDevelopmentRegion</key>
\t<string>es</string>
\t<key>CFBundleDisplayName</key>
\t<string>Pásalo</string>
\t<key>CFBundleExecutable</key>
\t<string>Pasalo</string>
\t<key>CFBundleIconFile</key>
\t<string>AppIcon</string>
\t<key>CFBundleIdentifier</key>
\t<string>com.pasalo.app</string>
\t<key>CFBundleInfoDictionaryVersion</key>
\t<string>6.0</string>
\t<key>CFBundleName</key>
\t<string>Pásalo</string>
\t<key>CFBundlePackageType</key>
\t<string>APPL</string>
\t<key>CFBundleShortVersionString</key>
\t<string>{v}</string>
\t<key>CFBundleVersion</key>
\t<string>{v}</string>
\t<key>LSMinimumSystemVersion</key>
\t<string>12.0</string>
\t<key>NSHighResolutionCapable</key>
\t<true/>
\t<key>NSLocalNetworkUsageDescription</key>
\t<string>Pásalo busca otros computadores en tu mismo Wi-Fi para pasar archivos directamente sin pasar por internet.</string>
</dict>
</plist>
"""
    return xml.encode("utf-8")


def add_zip_file(zf: zipfile.ZipFile, arcname: str, data: bytes, mode: int) -> None:
    zi = zipfile.ZipInfo(arcname)
    zi.create_system = 3  # Unix
    zi.compress_type = zipfile.ZIP_DEFLATED
    zi.external_attr = (stat.S_IFREG | mode) << 16
    zf.writestr(zi, data)


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--binary", required=True, help="Ruta al binario darwin compilado")
    ap.add_argument("--version", required=True, help="Versión semver (ej. 2.4.0)")
    ap.add_argument("--out", required=True, help="Ruta del .zip de salida")
    ap.add_argument("--icon-256", default="assets/icon-256.png")
    ap.add_argument("--icon-512", default="assets/icon-512.png")
    args = ap.parse_args()

    with open(args.binary, "rb") as f:
        bin_bytes = f.read()
    # Verificar cabecera Mach-O 64-bit little-endian (0xfeedfacf) o Universal/Fat (0xcafebabe)
    if len(bin_bytes) < 4 or bin_bytes[:4] not in (b"\xcf\xfa\xed\xfe", b"\xca\xfe\xba\xbe"):
        print(f"error: {args.binary} no parece un binario Mach-O de macOS", file=sys.stderr)
        return 1

    with open(args.icon_256, "rb") as f:
        png256 = f.read()
    with open(args.icon_512, "rb") as f:
        png512 = f.read()

    icns = build_icns(png256, png512)
    plist = build_info_plist(args.version)

    os.makedirs(os.path.dirname(os.path.abspath(args.out)), exist_ok=True)
    with zipfile.ZipFile(args.out, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=6) as zf:
        add_zip_file(zf, "Pasalo.app/Contents/Info.plist", plist, 0o644)
        add_zip_file(zf, "Pasalo.app/Contents/PkgInfo", b"APPL????", 0o644)
        add_zip_file(zf, "Pasalo.app/Contents/Resources/AppIcon.icns", icns, 0o644)
        add_zip_file(zf, "Pasalo.app/Contents/MacOS/Pasalo", bin_bytes, 0o755)

    print(f"Empaquetado: {args.out} ({os.path.getsize(args.out) / (1024 * 1024):.1f} MB)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
