#!/bin/sh
# Compila binarios estaticos para Linux y macOS (amd64/arm64) y Windows en ./dist
set -e
mkdir -p dist
for t in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
  os=${t%/*}; arch=${t#*/}; ext=""; [ "$os" = windows ] && ext=".exe"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags="-s -w" -o "dist/rayo-$os-$arch$ext" .
done
ls -la dist
