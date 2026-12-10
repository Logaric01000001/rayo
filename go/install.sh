#!/bin/sh
# Instala el binario de Rayo (Go) desde GitHub Releases en ~/.local/bin
set -e
os=$(uname -s | tr A-Z a-z); arch=$(uname -m)
case "$arch" in x86_64|amd64) arch=amd64;; aarch64|arm64) arch=arm64;; *) echo "arquitectura no soportada: $arch"; exit 1;; esac
dest="${HOME}/.local/bin"; mkdir -p "$dest"
url="https://github.com/Logaric01000001/rayo/releases/latest/download/rayo-${os}-${arch}"
echo "Descargando $url"
curl -fsSL "$url" -o "$dest/rayo-go"
chmod +x "$dest/rayo-go"
echo "Instalado en $dest/rayo-go-go"; "$dest/rayo-go" --version
