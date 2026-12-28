#!/usr/bin/env bash
# Arma una versión de Open Connect en dist/:
#
#   dist/<versión>/                            los archivos de la versión
#   dist/latest/download/                      los mismos, con nombres sin versión (como
#                                              github.com/…/releases/latest/download/)
#     install.sh                               instalador de una línea (Docker o Linux)
#     open-connect-docker.tar.gz (+ .sha256)   compose, setup.sh, Caddyfiles (baja la imagen)
#     open-connect-linux-amd64.tar.gz (+ .sha256)  servidor, agente, install.sh, systemd
#     OpenConnect.exe (+ .sha256)              el agente de Windows, suelto
#     OpenConnect.apk (+ .sha256)              la app de Android genérica, suelta (cada
#                                              servidor le pone su marca y su firma)
#     OpenConnect-mac.zip (+ .sha256)          la app de Mac genérica (agent/build-macos.sh)
#
# Variables obligatorias (dónde va a estar todo):
#   OC_IMAGE_REPO     repositorio de la imagen, ej. ghcr.io/vincentyadiel/open-connect
#   OC_RELEASE_BASE   URL de descarga, ej. https://github.com/VincentYadiel/open-connect/releases/latest/download
# Opcional: OC_SKIP_AGENT=1 usa el agente ya compilado (solo pruebas: puede traer la
# clave de respaldo del laboratorio).
#
# Necesita Go, Docker (el agente se compila con agent/build-windows.sh) y la app ya
# compilada (android/build-android.sh). La imagen la
# compila y sube deploy/scripts/publish-image.sh.
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
: "${OC_IMAGE_REPO:?falta OC_IMAGE_REPO (ej. ghcr.io/vincentyadiel/open-connect)}"
: "${OC_RELEASE_BASE:?falta OC_RELEASE_BASE (ej. https://github.com/VincentYadiel/open-connect/releases/latest/download)}"
version="$(sed -n 's/^version = "\(.*\)"/\1/p' "$root/agent/Cargo.toml" | head -1)"
rev="$(git -C "$root" rev-parse --short HEAD 2>/dev/null || echo local)"
[[ -z "$(git -C "$root" status --porcelain 2>/dev/null)" ]] || rev="$rev-mod"
image="$OC_IMAGE_REPO:$version"
apk="$root/android/build/OpenConnect.apk"
[[ -f "$apk" ]] || { echo "falta $apk: corre antes android/build-android.sh" >&2; exit 1; }
mac="$root/agent/dist/OpenConnect-mac.zip"
[[ -f "$mac" ]] || echo "aviso: falta $mac (agent/build-macos.sh, en una Mac): esta versión no atiende Macs" >&2
exe="$root/agent/target/x86_64-pc-windows-gnu/release/OpenConnect.exe"
out="$root/dist/$version"
latest="$root/dist/latest/download"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

if [[ "${OC_SKIP_AGENT:-}" != 1 || ! -f "$exe" ]]; then
  # Sin la clave de respaldo del laboratorio (deploy/.env): cada servidor manda la suya.
  OC_UPDATE_PUBKEY='' "$root/agent/build-windows.sh" >/dev/null
fi
rm -rf "$out" "$latest"
mkdir -p "$out" "$latest"

# ---------- Linux (sin Docker) ----------
lin="$work/open-connect-$version-$rev"
mkdir -p "$lin/agent" "$lin/caddy"
(cd "$root/server" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$lin/server" ./cmd/server)
cp "$exe" "$lin/agent/OpenConnect.exe"
printf '%s\n' "$version" > "$lin/agent/OpenConnect.exe.version"
cp "$apk" "$lin/agent/OpenConnect.apk"
[[ ! -f "$mac" ]] || cp "$mac" "$lin/agent/OpenConnect-mac.zip"
cp "$root/deploy/linux/install.sh" "$root/deploy/linux/open-connect.service" "$root/deploy/linux/open-connect-admin" "$lin/"
cp "$root/deploy/scripts/init-data.sh" "$lin/"
cp "$root"/deploy/caddy/*.Caddyfile "$lin/caddy/"
chmod 755 "$lin/install.sh" "$lin/open-connect-admin" "$lin/init-data.sh" "$lin/server"
cat > "$lin/LEEME.txt" <<EOF
Open Connect $version ($rev) para Debian 12/13 y Ubuntu 22.04/24.04 (amd64).
Instalar o actualizar (como root):   sudo ./install.sh
Guía: docs/instalacion.md del proyecto (sección «Sin Docker»).
EOF
tar -C "$work" -czf "$out/open-connect-$version-linux-amd64.tar.gz" "$(basename "$lin")"

# ---------- Docker ----------
dock="$work/open-connect-docker-$version"
mkdir -p "$dock/caddy" "$dock/scripts"
# El compose baja la imagen de esta versión (sin el override del repo, no compila).
sed "s#\${OC_IMAGE:-open-connect-server:local}#\${OC_IMAGE:-$image}#" "$root/deploy/docker-compose.yml" > "$dock/docker-compose.yml"
grep -q "$image" "$dock/docker-compose.yml" || { echo "no se pudo fijar la imagen en el compose" >&2; exit 1; }
cp "$root/deploy/setup.sh" "$dock/"
cp "$root/deploy/scripts/init-data.sh" "$dock/scripts/"
cp "$root"/deploy/caddy/*.Caddyfile "$dock/caddy/"
cp "$root/deploy/.env.example" "$dock/.env.example"
chmod 755 "$dock/setup.sh" "$dock/scripts/init-data.sh"
cat > "$dock/LEEME.txt" <<EOF
Open Connect $version ($rev) con Docker. Imagen: $image
Instalar (como root):   ./setup.sh
Actualizar: vuelve a correr el instalador de una línea, o: docker compose pull && docker compose up -d
EOF
tar -C "$work" -czf "$out/open-connect-docker-$version.tar.gz" "$(basename "$dock")"

# ---------- Agente e instalador de una línea ----------
cp "$exe" "$out/OpenConnect-$version.exe"
cp "$apk" "$out/OpenConnect-$version.apk"
[[ ! -f "$mac" ]] || cp "$mac" "$out/OpenConnect-$version-mac.zip"
sed -e "s#@RELEASE_BASE@#$OC_RELEASE_BASE#g" -e "s#@IMAGE@#$image#g" -e "s#@VERSION@#$version#g" \
  "$root/deploy/get.sh" > "$out/install.sh"
chmod 755 "$out/install.sh"

# ---------- latest/download: nombres sin versión ----------
cp "$out/install.sh" "$latest/install.sh"
cp "$out/open-connect-$version-linux-amd64.tar.gz" "$latest/open-connect-linux-amd64.tar.gz"
cp "$out/open-connect-docker-$version.tar.gz" "$latest/open-connect-docker.tar.gz"
cp "$out/OpenConnect-$version.exe" "$latest/OpenConnect.exe"
cp "$out/OpenConnect-$version.apk" "$latest/OpenConnect.apk"
[[ ! -f "$mac" ]] || cp "$mac" "$latest/OpenConnect-mac.zip"
for d in "$out" "$latest"; do
  (cd "$d" && for f in *; do [[ "$f" == *.sha256 ]] || sha256sum "$f" > "$f.sha256"; done)
done
echo "$version" > "$root/dist/latest/VERSION"
echo "Versión $version ($rev) en $out"
ls -l "$latest"
