# Compila Pásalo para Windows de 64 bits -> dist\Pasalo.exe
# Uso (PowerShell 7):  pwsh -File .\build.ps1
# Necesita Go instalado (https://go.dev/dl/).
$ErrorActionPreference = 'Stop'
Set-Location $PSScriptRoot
$version = if ($env:VERSION) { $env:VERSION } else { '1.3.0' }
New-Item -ItemType Directory -Force dist | Out-Null
# Receptor del boton Compartir (C#). Sin dotnet ni sharepkg\PasaloShare.exe, el programa no ofrece ese boton.
if (Get-Command dotnet -ErrorAction SilentlyContinue) {
  Push-Location share
  dotnet build -c Release -nologo -v q; if ($LASTEXITCODE) { throw 'dotnet build fallo' }
  Copy-Item bin\Release\net48\PasaloShare.exe, bin\Release\net48\PasaloShare.exe.config ..\sharepkg\ -Force
  Pop-Location
}
go vet ./...;  if ($LASTEXITCODE) { throw 'go vet falló' }
go test -count=1 ./...;  if ($LASTEXITCODE) { throw 'las pruebas fallaron' }
$env:CGO_ENABLED = '0'; $env:GOOS = 'windows'; $env:GOARCH = 'amd64'
go build -trimpath -ldflags "-s -w -H windowsgui -X main.version=$version" -o dist\Pasalo.exe .
if ($LASTEXITCODE) { throw 'la compilación falló' }
'Listo: dist\Pasalo.exe'
