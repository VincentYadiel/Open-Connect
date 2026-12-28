#!/usr/bin/env bash
# Compila la imagen del server (con el agente y la app de Android adentro; la app se
# compila antes con android/build-android.sh) y la sube al registro:
#   OC_IMAGE_REPO:<versión> y OC_IMAGE_REPO:latest
#
#   OC_IMAGE_REPO=ghcr.io/vincentyadiel/open-connect deploy/scripts/publish-image.sh
#   OC_PUSH_REPO=localhost:5000/open-connect …   sube por otro nombre al mismo registro
#                                                (laboratorio: registro HTTP local)
#
# La imagen pública va SIN la clave de respaldo del laboratorio (OC_UPDATE_PUBKEY vacía).
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
: "${OC_IMAGE_REPO:?falta OC_IMAGE_REPO (ej. ghcr.io/vincentyadiel/open-connect)}"
push="${OC_PUSH_REPO:-$OC_IMAGE_REPO}"
apk="$root/android/build/OpenConnect.apk"
[[ -f "$apk" ]] || { echo "falta $apk: corre antes android/build-android.sh" >&2; exit 1; }
mac="$root/agent/dist/OpenConnect-mac.zip"
[[ -f "$mac" ]] || echo "aviso: falta $mac (agent/build-macos.sh, en una Mac): esta versión no atiende Macs" >&2
version="$(sed -n 's/^version = "\(.*\)"/\1/p' "$root/agent/Cargo.toml" | head -1)"
docker build -q -f "$root/deploy/Dockerfile" --build-arg OC_UPDATE_PUBKEY= \
  -t "$push:$version" -t "$push:latest" "$root" >/dev/null
docker push -q "$push:$version"
docker push -q "$push:latest"
echo "imagen $OC_IMAGE_REPO:$version (y :latest)"
