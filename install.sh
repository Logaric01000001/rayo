#!/bin/sh
# Instala Rayo como `rayo` en ~/.local/bin (y quita la version Python si existe).
#   curl -fsSL https://raw.githubusercontent.com/Logaric01000001/rayo/main/install.sh | sh
set -e
os=$(uname -s | tr A-Z a-z); arch=$(uname -m)
case "$arch" in x86_64|amd64) arch=amd64;; aarch64|arm64) arch=arm64;; *) echo "arquitectura no soportada: $arch"; exit 1;; esac
dest="${HOME}/.local/bin"; mkdir -p "$dest"
if command -v pipx >/dev/null 2>&1 && pipx list 2>/dev/null | grep -q "package rayo"; then
  echo "Quitando la version Python de Rayo..."; pipx uninstall rayo
fi
url="https://github.com/Logaric01000001/rayo/releases/latest/download/rayo-${os}-${arch}"
echo "Descargando Rayo..."
if curl -fsSL "$url" -o "$dest/rayo.tmp" 2>/dev/null; then
  chmod +x "$dest/rayo.tmp"; mv "$dest/rayo.tmp" "$dest/rayo"
elif command -v go >/dev/null 2>&1; then
  echo "No hay release publicado; compilando desde el codigo (Go)..."
  tmp=$(mktemp -d); git clone -q --depth 1 https://github.com/Logaric01000001/rayo "$tmp/rayo"
  (cd "$tmp/rayo/go" && CGO_ENABLED=0 go build -ldflags="-s -w" -o "$dest/rayo" .); rm -rf "$tmp"
else
  echo "No hay release publicado y no tienes Go. Pide al dueño del repo que publique una version."; exit 1
fi
case ":$PATH:" in *":$dest:"*) ;; *) echo "Anade $dest a tu PATH (en tu .bashrc/.zshrc): export PATH=\"\$HOME/.local/bin:\$PATH\"";; esac
echo "Listo:"; "$dest/rayo" --version
echo "Escribe 'rayo setup' para empezar."
