#!/bin/sh
# Builds the files for a release into dist/, on a Mac with Apple's command line
# tools. The same source, Go and tools give the same bytes, so anyone with the
# same versions can check a release.
set -eu
cd "$(dirname "$0")"
version="${1:?use: ./release.sh v0.1.0}"
mkdir -p dist
export MACOSX_DEPLOYMENT_TARGET=13.0
for arch in arm64 amd64; do
  [ $arch = arm64 ] && cc="clang -arch arm64" || cc="clang -arch x86_64"
  CC=$cc CGO_ENABLED=1 GOOS=darwin GOARCH=$arch go build -trimpath -buildvcs=false -ldflags "-s -w -buildid= -X main.version=$version" -o "dist/contain-darwin-$arch" ./cmd/contain
done
cd dist && shasum -a 256 contain-darwin-arm64 contain-darwin-amd64 | tee checksums.txt
