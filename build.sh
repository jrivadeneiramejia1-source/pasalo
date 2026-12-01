#!/usr/bin/env bash
# Compila Pásalo para Windows (dist/Pasalo.exe) y macOS (dist/Pasalo-macos-*.zip).
# Sirve en Linux, macOS, WSL y Git Bash. Necesita Go (https://go.dev/dl/) y Python 3.
set -euo pipefail
cd "$(dirname "$0")"
VERSION="${VERSION:-2.5.1}"
mkdir -p dist
# Receptor del botón «Compartir» de Windows (C#, .NET Framework 4.8). Si no hay dotnet se usa el ya compilado en sharepkg/.
if command -v dotnet >/dev/null 2>&1; then
  (cd share && dotnet build -c Release -nologo -v q && cp bin/Release/net48/PasaloShare.exe bin/Release/net48/PasaloShare.exe.config ../sharepkg/)
fi
go vet ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./...
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go vet ./...
CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go vet ./...
go test -race -count=1 ./...

CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -ldflags "-s -w -H windowsgui -X main.version=${VERSION}" -o dist/Pasalo.exe .
echo "Listo: dist/Pasalo.exe ($(du -h dist/Pasalo.exe | cut -f1))"

if command -v python3 >/dev/null 2>&1; then
  CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o dist/pasalo-darwin-arm64 .
  python3 tools/pack-macos-app.py --binary dist/pasalo-darwin-arm64 --version "${VERSION}" --out dist/Pasalo-macos-apple-silicon.zip

  CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o dist/pasalo-darwin-amd64 .
  python3 tools/pack-macos-app.py --binary dist/pasalo-darwin-amd64 --version "${VERSION}" --out dist/Pasalo-macos-intel.zip
fi
