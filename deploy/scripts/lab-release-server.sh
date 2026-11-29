#!/usr/bin/env bash
# SOLO LABORATORIO: hace de «GitHub» en este equipo para probar la instalación como la
# hará cualquiera: un registro de imágenes (HTTP, puerto 5000, en lugar de GHCR) y las
# descargas de dist/ (puerto 8070, en lugar de GitHub Releases). Luego publica la
# imagen y arma la versión apuntando acá.
#
#   deploy/scripts/lab-release-server.sh            (OC_LAB_HOST=IP si hay varias)
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
host="${OC_LAB_HOST:-$(hostname -I | awk '{print $1}')}"
mkdir -p "$root/dist"

running() { [[ "$(docker inspect -f '{{.State.Running}}' "$1" 2>/dev/null)" == true ]]; }
running oc-registry || { docker rm -f oc-registry >/dev/null 2>&1 || true
  docker run -d --name oc-registry --restart unless-stopped -p 5000:5000 -v oc-registry:/var/lib/registry registry:2 >/dev/null; }
running oc-releases || { docker rm -f oc-releases >/dev/null 2>&1 || true
  docker run -d --name oc-releases --restart unless-stopped -p 8070:80 -v "$root/dist:/usr/share/nginx/html:ro" nginx:alpine >/dev/null; }

repo="$host:5000/open-connect"
# Se sube por localhost (Docker acepta HTTP solo ahí); es el mismo registro.
OC_IMAGE_REPO="$repo" OC_PUSH_REPO=localhost:5000/open-connect "$root/deploy/scripts/publish-image.sh"
OC_IMAGE_REPO="$repo" OC_RELEASE_BASE="http://$host:8070/latest/download" "$root/deploy/scripts/build-release.sh" >/dev/null

base="http://$host:8070/latest/download"
cat <<EOF

Listo (versión $(cat "$root/dist/latest/VERSION")):
  registro   $repo
  descargas  $base

En el equipo con Docker, una vez (registro HTTP del laboratorio):
  echo '{"insecure-registries":["$host:5000"]}' | sudo tee /etc/docker/daemon.json && sudo systemctl restart docker

Instalar:
  curl -fsSL $base/install.sh | sudo bash -s -- docker
  curl -fsSL $base/install.sh | sudo bash -s -- linux
EOF
