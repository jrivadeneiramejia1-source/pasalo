#!/usr/bin/env bash
# Arma la versión de teléfono "sin computador" como sitio web estático en dist/pages
# (para subirla a GitHub Pages, Cloudflare Pages o cualquier hosting con HTTPS).
# Los teléfonos la abren una vez con internet y después funciona sin internet.
set -euo pipefail
cd "$(dirname "$0")/.."
out="${1:-dist/pages}"
rm -rf "$out"
mkdir -p "$out/static"
cp phoneweb/phone.html "$out/index.html"
cp phoneweb/sw.js "$out/sw.js"
for f in phoneweb/*; do
  case "$(basename "$f")" in
    phone.html|sw.js) ;;
    *) cp "$f" "$out/static/" ;;
  esac
done
touch "$out/.nojekyll"
echo "Listo: $out ($(du -sh "$out" | cut -f1))"
