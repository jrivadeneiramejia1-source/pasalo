#!/usr/bin/env python3
"""Arma web/icons.svg a partir de los SVG de lucide-static (licencia ISC).
Uso: python3 tools/gen-sprite.py <carpeta-icons-de-lucide>"""
import re, sys, pathlib

NAMES = """send download upload folder folder-open folder-plus file file-image file-video
file-audio file-text file-archive file-spreadsheet file-code settings x check circle-check wifi
laptop monitor trash-2 plus arrow-left triangle-alert info loader-circle radar refresh-cw copy
external-link shield-check lock files power arrow-up-right arrow-down-to-line arrow-right
chevron-right circle-x ban pencil link wifi-off monitor-down smartphone qr-code shield-alert search""".split()

src = pathlib.Path(sys.argv[1])
out = ['<svg xmlns="http://www.w3.org/2000/svg" style="display:none">',
       '<!-- Iconos de Lucide (ISC License, https://lucide.dev) -->']
for n in NAMES:
    svg = (src / f"{n}.svg").read_text()
    inner = re.search(r"<svg[^>]*>(.*)</svg>", svg, re.S).group(1)
    inner = re.sub(r"\s+", " ", inner).strip()
    out.append(f'<symbol id="i-{n}" viewBox="0 0 24 24" fill="none" stroke="currentColor" '
               f'stroke-width="2" stroke-linecap="round" stroke-linejoin="round">{inner}</symbol>')
out.append("</svg>")
pathlib.Path(__file__).resolve().parent.parent.joinpath("web/icons.svg").write_text("\n".join(out) + "\n")
print(f"{len(NAMES)} iconos")
