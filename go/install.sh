#!/bin/sh
# Instala Rayo (binario Go) como `rayo` en ~/.local/bin y quita la version Python si existe.
set -e
os=$(uname -s | tr A-Z a-z); arch=$(uname -m)
case "$arch" in x86_64|amd64) arch=amd64;; aarch64|arm64) arch=arm64;; *) echo "arquitectura no soportada: $arch"; exit 1;; esac
dest="${HOME}/.local/bin"; mkdir -p "$dest"
if command -v pipx >/dev/null 2>&1 && pipx list 2>/dev/null | grep -q "package rayo"; then
  echo "Quitando la version Python de Rayo..."; pipx uninstall rayo
fi
url="https://github.com/Logaric01000001/rayo/releases/latest/download/rayo-${os}-${arch}"
echo "Descargando $url"
curl -fsSL "$url" -o "$dest/rayo"
chmod +x "$dest/rayo"
echo "Instalado en $dest/rayo"; "$dest/rayo" --version
