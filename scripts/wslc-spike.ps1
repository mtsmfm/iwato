# Run the Phase 0 runtime spike (ADR 0052) against Windows WSLc (or Docker).
# From the repository root in PowerShell:
#   powershell -ExecutionPolicy Bypass -File .\scripts\wslc-spike.ps1
param(
  [string]$Engine = "wslc",
  [string]$Image = "ghcr.io/mtsmfm/iwato-sandbox:edge",
  [int]$TransferMiB = 1024,
  [int]$Containers = 10
)
$ErrorActionPreference = "Stop"
$repo = Split-Path -Parent $PSScriptRoot
Push-Location $repo
try {
  $arch = if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
  $linuxBin = Join-Path ([System.IO.Path]::GetTempPath()) "wslc-spike-linux-$arch-$PID"
  Write-Host "== Building Linux helper (linux/$arch)..."
  $prevGOOS = $env:GOOS; $prevGOARCH = $env:GOARCH; $prevCGO = $env:CGO_ENABLED
  try {
    $env:GOOS = "linux"; $env:GOARCH = $arch; $env:CGO_ENABLED = "0"
    & go build -trimpath "-ldflags=-s -w" -o $linuxBin ./cmd/wslc-spike
    if ($LASTEXITCODE -ne 0) { throw "Linux helper build failed" }
  } finally {
    $env:GOOS = $prevGOOS; $env:GOARCH = $prevGOARCH; $env:CGO_ENABLED = $prevCGO
  }

  & go run ./cmd/wslc-spike run `
    -engine $Engine `
    -linux-bin $linuxBin `
    -image $Image `
    -transfer-mib $TransferMiB `
    -containers $Containers
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
} finally {
  if ($linuxBin -and (Test-Path $linuxBin)) { Remove-Item -Force $linuxBin -ErrorAction SilentlyContinue }
  Pop-Location
}
