#!/bin/sh
# Baut Server und Clients (Linux nativ, Windows per Zig als C-Cross-Compiler für cgo/miniaudio).
# Version aus dem Git-Tag (v0.2.0 → 0.2.0), sonst Commit; mit VERSION=… überschreibbar.
# Zig: Variable ZIG, sonst ~/.local/zig/…, sonst zig aus PATH.
# Server-Vorgabe der Clients aus deploy/local.env (DOLMETSCHER_SERVER) oder der Umgebung; ohne fragen die Clients.
set -e
cd "$(dirname "$0")"
[ -f deploy/local.env ] && . ./deploy/local.env
V=${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || true)}
V=${V#v}
V=${V:-dev}
Z=${ZIG:-$HOME/.local/zig/zig-x86_64-linux-0.17.1/zig}
[ -x "$Z" ] || command -v "$Z" >/dev/null 2>&1 || Z=zig
WIN="CGO_ENABLED=1 GOOS=windows GOARCH=amd64"
LD="-s -w -X main.version=$V"
CL="$LD"
[ -n "$DOLMETSCHER_SERVER" ] && CL="$LD -X dolmetscher/internal/clientcore.DefaultServer=$DOLMETSCHER_SERVER"
mkdir -p build
rm -f build/dolmetscher-*
CGO_ENABLED=0 go build -trimpath -ldflags "$LD" -o build/dolmetscher-server ./server
go build -trimpath -ldflags "$CL" -o build/dolmetscher-client-linux-amd64 ./cmd/dolmetscher-client
env $WIN CC="$Z cc -target x86_64-windows-gnu" CXX="$Z c++ -target x86_64-windows-gnu" \
  go build -trimpath -ldflags "$CL -H=windowsgui -extldflags=-Wl,--subsystem,windows" \
  -o build/dolmetscher-client-windows-amd64.exe ./cmd/dolmetscher-client
if [ -d cmd/dolmetscher-fenster ]; then
  go build -trimpath -ldflags "$CL" -o build/dolmetscher-fenster-linux-amd64 ./cmd/dolmetscher-fenster
  env $WIN CC="$Z cc -target x86_64-windows-gnu" CXX="$Z c++ -target x86_64-windows-gnu" \
    go build -trimpath -ldflags "$CL -H=windowsgui -extldflags=-Wl,--subsystem,windows" \
    -o build/dolmetscher-fenster-windows-amd64.exe ./cmd/dolmetscher-fenster
fi
(cd build && sha256sum $(ls dolmetscher-client-* dolmetscher-fenster-* 2>/dev/null) > SHA256SUMS)
echo "Version $V, Server-Vorgabe der Clients: ${DOLMETSCHER_SERVER:-keine}"
ls -la build
