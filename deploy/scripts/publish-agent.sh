#!/usr/bin/env bash
# Publica un agente compilado aparte (agent/build-windows.sh) en $SOPORTE_DATA_DIR/agent,
# con su versión. El server lo usa si AGENT_EXE_PATH=/agent-custom/OpenConnect.exe;
# si no, usa el agente que viene dentro de la imagen. El server firma solo las
# actualizaciones con su clave (secrets/update_signing_key): no hace falta reiniciar.
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
# shellcheck disable=SC1091
source "$root/deploy/.env"
src="$root/agent/target/x86_64-pc-windows-gnu/release/OpenConnect.exe"
dst="${SOPORTE_DATA_DIR:?}/agent/OpenConnect.exe"
version="$(sed -n 's/^version = "\(.*\)"/\1/p' "$root/agent/Cargo.toml" | head -1)"
[[ -f "$src" ]] || { echo "falta $src (corre agent/build-windows.sh)"; exit 1; }

install -m 644 "$src" "$dst.tmp"
printf '%s\n' "$version" > "$dst.version.tmp"
mv "$dst.tmp" "$dst"
mv "$dst.version.tmp" "$dst.version"
chmod 644 "$dst.version"
sha256sum "$dst"
echo "publicado: versión $version"

# App de Android (android/build-android.sh), si está compilada: la sirve /android/app.apk.
apk="$root/android/build/OpenConnect.apk"
if [[ -f "$apk" ]]; then
  adst="$(dirname "$dst")/OpenConnect.apk"
  install -m 644 "$apk" "$adst.tmp"
  mv "$adst.tmp" "$adst"
  echo "publicada la app de Android ($(du -h "$adst" | cut -f1))"
fi

# App de Mac (agent/build-macos.sh, en una Mac; se copia a agent/dist), si está.
mac="$root/agent/dist/OpenConnect-mac.zip"
if [[ -f "$mac" ]]; then
  mdst="$(dirname "$dst")/OpenConnect-mac.zip"
  install -m 644 "$mac" "$mdst.tmp"
  mv "$mdst.tmp" "$mdst"
  echo "publicada la app de Mac ($(du -h "$mdst" | cut -f1))"
fi
