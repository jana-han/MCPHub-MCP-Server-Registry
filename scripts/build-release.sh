#!/usr/bin/env bash
# Builds the release archives and their checksums.
# Usage: scripts/build-release.sh 1.2.3 output-dir
set -euo pipefail
version=$1
mkdir -p "$2"
out=$(cd "$2" && pwd)
cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
  os=${target%/*} arch=${target#*/}
  name=mcphub_${version}_${os}_${arch}
  ext=; [ "$os" = windows ] && ext=.exe
  mkdir "$work/$name"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
    -ldflags "-s -w -X github.com/jana-han/MCPHub-MCP-Server-Registry/internal/version.release=$version" \
    -o "$work/$name/mcphub$ext" ./cmd/mcphub
  cp LICENSE NOTICE README.md "$work/$name/"
  if [ "$os" = windows ]; then
    (cd "$work" && zip -qr "$out/$name.zip" "$name")
  else
    tar -C "$work" -czf "$out/$name.tar.gz" "$name"
  fi
done
cd "$out"
sha256sum mcphub_"$version"_* > checksums.txt
