#!/bin/sh
set -eu

arch=${1-}
if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
    echo 'usage: sh scripts/build-router.sh <386|amd64|arm64|armv5|armv6|armv7|mips|mipsle|mips64|mips64le> [output-directory]' >&2
    exit 2
fi

export CGO_ENABLED=0 GOOS=linux GOARCH="$arch"
case "$arch" in
    armv5|armv6|armv7)
        export GOARCH=arm GOARM="${arch#armv},softfloat"
        ;;
    mips|mipsle) export GOMIPS=softfloat ;;
    mips64|mips64le) export GOMIPS64=softfloat ;;
    386) export GO386=softfloat ;;
    amd64) export GOAMD64=v1 ;;
    arm64) export GOARM64=v8.0 ;;
    *) echo "unsupported router architecture: $arch" >&2; exit 2 ;;
esac

out=${2:-bin}
mkdir -p "$out"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
version=${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}
package="cdn-mesh-router-linux-$arch.tar.gz"
go build -tags router_only -trimpath -ldflags="-s -w -X cdnmesh/internal/build.Version=$version" \
    -o "$work/cdn-mesh" ./cmd/cdn-mesh
tar -czf "$out/$package" -C "$work" cdn-mesh
(cd "$out" && sha256sum "$package" > "$package.sha256")
printf '%s\n' "$out/$package"
