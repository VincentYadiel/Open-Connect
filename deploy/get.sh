#!/usr/bin/env bash
# Instalador de Open Connect en una línea (se publica como «install.sh» en cada versión):
#
#   curl -fsSL @RELEASE_BASE@/install.sh | sudo bash               pregunta Docker o Linux
#   curl -fsSL @RELEASE_BASE@/install.sh | sudo bash -s -- docker  con Docker
#   curl -fsSL @RELEASE_BASE@/install.sh | sudo bash -s -- linux   sin Docker (systemd)
#
# Baja el paquete de esta versión, comprueba su SHA-256 y arranca el asistente (las
# preguntas van a la terminal aunque el script llegue por una tubería). Volver a
# correrlo actualiza: conserva la configuración y los secretos.
#
# Variables: OC_DIR (carpeta con Docker, /opt/open-connect), OC_RELEASE_BASE y
# OC_IMAGE (para probar desde otro lugar), y las de setup.sh / install.sh (OC_MODE,
# OC_PUBLIC_HOST, OC_CONSOLE_HOST, OC_ACME_EMAIL…) para instalar sin preguntas.
set -euo pipefail

BASE="${OC_RELEASE_BASE:-@RELEASE_BASE@}"
IMAGE="${OC_IMAGE:-@IMAGE@}"
VERSION="@VERSION@"
DIR="${OC_DIR:-/opt/open-connect}"

die() { echo "error: $*" >&2; exit 1; }
step() { echo; echo "== $* =="; }

[[ $EUID -eq 0 ]] || die "corre como root: curl -fsSL $BASE/install.sh | sudo bash"
for c in curl tar sha256sum; do command -v "$c" >/dev/null || die "falta $c"; done

# Las preguntas van a la terminal (stdin es este script cuando llega por curl | bash).
if [[ -t 0 ]]; then tty_in=/dev/stdin
elif [[ -r /dev/tty ]] && (: </dev/tty) 2>/dev/null; then tty_in=/dev/tty
else tty_in=/dev/null; fi

method="${1:-${OC_METHOD:-}}"
if [[ -z "$method" ]]; then
  def=linux
  command -v docker >/dev/null && def=docker
  if [[ "$tty_in" != /dev/null ]]; then
    echo "Open Connect $VERSION. ¿Cómo lo instalo?"
    echo "  1) docker  con Docker (imagen ya armada; recomendado si ya usas Docker)"
    echo "  2) linux   sin Docker: Postgres, Caddy y un servicio systemd (Debian/Ubuntu)"
    read -r -p "Método [$def]: " method <"$tty_in"
  fi
  method="${method:-$def}"
fi
case "$method" in 1) method=docker ;; 2) method=linux ;; esac
[[ "$method" == docker || "$method" == linux ]] || die "método desconocido: $method (docker o linux)"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# get NOMBRE: baja el archivo y su .sha256 y comprueba que coincidan.
get() {
  curl -fsSL "$BASE/$1" -o "$tmp/$1" || die "no se pudo bajar $BASE/$1"
  curl -fsSL "$BASE/$1.sha256" -o "$tmp/$1.sha256" || die "no se pudo bajar $1.sha256"
  (cd "$tmp" && sha256sum -c --quiet "$1.sha256") || die "$1 no coincide con su SHA-256: no se instala"
}

if [[ "$method" == linux ]]; then
  step "Open Connect $VERSION sin Docker"
  get open-connect-linux-amd64.tar.gz
  tar -xzf "$tmp/open-connect-linux-amd64.tar.gz" -C "$tmp"
  cd "$tmp"/open-connect-*/
  ./install.sh <"$tty_in"
  exit 0
fi

step "Open Connect $VERSION con Docker"
command -v docker >/dev/null || die "falta Docker: instálalo (https://docs.docker.com/engine/install/) o usa el método linux"
docker compose version >/dev/null 2>&1 || die "falta el plugin docker compose"
get open-connect-docker.tar.gz
app="$DIR/docker"
install -d -m 755 "$DIR" "$app"
tar -xzf "$tmp/open-connect-docker.tar.gz" -C "$app" --strip-components=1
echo "archivos en $app"

if [[ -f "$app/.env" ]]; then
  # Actualización: misma configuración, imagen nueva.
  if grep -q '^OC_IMAGE=' "$app/.env"; then
    sed -i "s#^OC_IMAGE=.*#OC_IMAGE=$IMAGE#" "$app/.env"
  else
    echo "OC_IMAGE=$IMAGE" >> "$app/.env"
  fi
  # Carpeta de respaldos (desde la 0.16.0): la escribe el servidor (uid 65532).
  data="$(sed -n 's/^SOPORTE_DATA_DIR=//p' "$app/.env" | tail -1)"
  [[ -n "$data" ]] && install -d -m 700 -o 65532 -g 65532 "$data/backups"
  (cd "$app" && docker compose pull -q && docker compose up -d)
  step "Actualizado a $VERSION"
  echo "La consola ofrece «Actualizar» en los equipos con un agente anterior."
  exit 0
fi

cd "$app"
OC_IMAGE="$IMAGE" OC_DATA_DIR="${OC_DATA_DIR:-$DIR}" OC_START="${OC_START:-1}" ./setup.sh <"$tty_in"
