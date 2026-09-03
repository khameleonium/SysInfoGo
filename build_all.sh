#!/usr/bin/env bash
# Cross-compiles SysInfoGo for every supported target into ./dist/
# Usage:  ./build_all.sh
set -euo pipefail

version="$(git describe --tags --always 2>/dev/null || echo dev)"
version="${version#v}"   # tags are vX.Y.Z, main.version wants X.Y.Z
ldflags="-s -w -X main.version=${version}"

targets=(
    "windows/amd64/sysinfogo_windows_amd64.exe"
    "windows/arm64/sysinfogo_windows_arm64.exe"
    "linux/amd64/sysinfogo_linux_amd64"
    "linux/arm64/sysinfogo_linux_arm64"
    "darwin/amd64/sysinfogo_darwin_amd64"
    "darwin/arm64/sysinfogo_darwin_arm64"
)

mkdir -p dist
for t in "${targets[@]}"; do
    IFS=/ read -r os arch out <<< "$t"
    echo "Building ${os}/${arch} -> dist/${out}"
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
        go build -trimpath -ldflags "$ldflags" -o "dist/${out}" ./cmd/sysinfogo
done

echo
echo "Done. Artifacts in ./dist/  (version: ${version})"
