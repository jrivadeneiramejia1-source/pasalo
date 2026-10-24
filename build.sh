#!/usr/bin/env bash
# Compila Pásalo para Windows de 64 bits → dist/Pasalo.exe
# Sirve en Linux, macOS, WSL y Git Bash. Necesita Go (https://go.dev/dl/).
set -euo pipefail
cd "$(dirname "$0")"
VERSION="${VERSION:-1.3.0}"
mkdir -p dist
# Receptor del botón «Compartir» de Windows (C#, .NET Framework 4.8). Sin dotnet ni sharepkg/PasaloShare.exe, el programa no ofrece ese botón.
if command -v dotnet >/dev/null 2>&1; then
  (cd share && dotnet build -c Release -nologo -v q && cp bin/Release/net48/PasaloShare.exe bin/Release/net48/PasaloShare.exe.config ../sharepkg/)
fi
go vet ./...
go test -count=1 ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -ldflags "-s -w -H windowsgui -X main.version=${VERSION}" -o dist/Pasalo.exe .
echo "Listo: dist/Pasalo.exe ($(du -h dist/Pasalo.exe | cut -f1))"
