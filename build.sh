#!/usr/bin/env sh
# Same as build.ps1 for Git Bash / Linux cross-compile.
set -e
cd "$(dirname "$0")"
export PATH="/c/Program Files/Go/bin:$PATH" CGO_ENABLED=0 GOOS=windows GOARCH=amd64
VERSION="${1:-0.1.0}"
go run ./tools/genimages
go vet ./...
mkdir -p dist
go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o dist/nova.exe ./cmd/nova
ls -la dist/nova.exe
