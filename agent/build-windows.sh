#!/usr/bin/env bash
# Compila el agente para Windows dentro de Docker (no hace falta mingw en el host).
#   agent/build-windows.sh            → release
#   agent/build-windows.sh check      → cargo check + clippy para Windows
# Resultado: agent/target/x86_64-pc-windows-gnu/release/OpenConnect.exe
#
# Si deploy/.env define OC_UPDATE_PUBKEY, queda como clave de respaldo de las
# actualizaciones (para equipos instalados antes de que el servidor la mandara).
set -euo pipefail
cd "$(dirname "$0")"
docker build -q -t soporte-agent-build -f build.Dockerfile . >/dev/null
mkdir -p "$HOME/.cargo/registry"
# Solo si la variable no está definida (el paquete de release la pasa vacía: la clave
# del laboratorio no debe quedar en un agente público).
if [[ -z "${OC_UPDATE_PUBKEY+x}" && -f ../deploy/.env ]]; then
  OC_UPDATE_PUBKEY="$(sed -n 's/^OC_UPDATE_PUBKEY=//p' ../deploy/.env | tail -1)"
fi
run() {
  docker run --rm -u "$(id -u):$(id -g)" -e OC_UPDATE_PUBKEY="${OC_UPDATE_PUBKEY:-}" \
    -v "$PWD:/src" -v "$HOME/.cargo/registry:/cargo/registry" \
    soporte-agent-build "$@"
}
case "${1:-release}" in
  check) run cargo clippy --target x86_64-pc-windows-gnu --all-targets -- -D warnings ;;
  release) run cargo build --release --target x86_64-pc-windows-gnu
           ls -l target/x86_64-pc-windows-gnu/release/OpenConnect.exe ;;
  *) echo "uso: $0 [release|check]"; exit 2 ;;
esac
