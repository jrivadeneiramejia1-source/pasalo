#!/usr/bin/env bash
# Compila Pásalo para Windows de 64 bits → dist/Pasalo.exe
# Sirve en Linux, macOS, WSL y Git Bash. Necesita Go (https://go.dev/dl/).
set -euo pipefail
cd "$(dirname "$0")"
VERSION="${VERSION:-1.0.0}"
mkdir -p dist
go vet ./...
go test -count=1 ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -ldflags "-s -w -H windowsgui -X main.version=${VERSION}" -o dist/Pasalo.exe .
echo "Listo: dist/Pasalo.exe ($(du -h dist/Pasalo.exe | cut -f1))"
