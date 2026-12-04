# Builds dist\nova.exe (windows/amd64, static, no console window flag kept so logs show).
# Usage:  .\build.ps1 [-Version 1.0.0]
param([string]$Version = "0.1.0")
$ErrorActionPreference = "Stop"
$env:CGO_ENABLED = "0"
$env:GOOS = "windows"
$env:GOARCH = "amd64"
if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    $env:Path = "C:\Program Files\Go\bin;" + $env:Path
}
Set-Location $PSScriptRoot
go run ./tools/genimages
go vet ./...
if ($LASTEXITCODE -ne 0) { throw "go vet failed" }
New-Item -ItemType Directory -Force dist | Out-Null
go build -trimpath -ldflags "-s -w -X main.version=$Version" -o dist\nova.exe ./cmd/nova
if ($LASTEXITCODE -ne 0) { throw "go build failed" }
Get-Item dist\nova.exe | Select-Object Name, Length, LastWriteTime
Write-Host "Built dist\nova.exe $Version. Copy it to the VM; nova.json is created on first run."
