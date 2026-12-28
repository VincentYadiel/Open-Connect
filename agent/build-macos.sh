#!/usr/bin/env bash
# Compila el agente para Mac (Intel y Apple Silicon en un solo programa) y arma
#   agent/dist/Open Connect.app        la app
#   agent/dist/OpenConnect-mac.zip     la app genérica que usa el servidor: al descargarla
#                                      le agrega los datos de conexión (server/internal/macapp)
# Se corre en una Mac con las herramientas de Apple (xcode-select --install) y Rust.
#
#   OC_SIGN_IDENTITY / OC_SIGN_KEYCHAIN: identidad con la que se firma. Sin ellas la firma
#   es provisional (ad hoc) y macOS vuelve a pedir los permisos con cada versión.
set -euo pipefail
cd "$(dirname "$0")"
export MACOSX_DEPLOYMENT_TARGET=12.3 # la primera con ScreenCaptureKit
targets=(x86_64-apple-darwin aarch64-apple-darwin)
rustup target add "${targets[@]}" >/dev/null 2>&1 || true
bins=()
for t in "${targets[@]}"; do
  cargo build --release --locked --target "$t"
  bins+=("target/$t/release/OpenConnect")
done
version="$(sed -n 's/^version = "\(.*\)"/\1/p' Cargo.toml | head -1)"
app="dist/Open Connect.app"
zip="dist/OpenConnect-mac.zip"
rm -rf "$app" "$zip"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
lipo -create "${bins[@]}" -output "$app/Contents/MacOS/OpenConnect"
# (-verify_arch cambió de sintaxis en las herramientas de macOS 27.)
archs=" $(lipo -archs "$app/Contents/MacOS/OpenConnect") "
[[ "$archs" == *" x86_64 "* && "$archs" == *" arm64 "* ]] || { echo "faltan arquitecturas:$archs" >&2; exit 1; }
sed "s/@VERSION@/$version/g" res/Info.plist > "$app/Contents/Info.plist"
plutil -lint -s "$app/Contents/Info.plist"

set_dir="$(mktemp -d)/oc.iconset"
mkdir -p "$set_dir"
for s in 16 32 128; do
  sips -z $s $s res/icon-mac.png --out "$set_dir/icon_${s}x${s}.png" >/dev/null
  sips -z $((s * 2)) $((s * 2)) res/icon-mac.png --out "$set_dir/icon_${s}x${s}@2x.png" >/dev/null
done
iconutil -c icns "$set_dir" -o "$app/Contents/Resources/icon.icns"
rm -rf "$(dirname "$set_dir")"

sign=(--force --options runtime --sign "${OC_SIGN_IDENTITY:--}")
[[ -z "${OC_SIGN_KEYCHAIN:-}" ]] || sign+=(--keychain "$OC_SIGN_KEYCHAIN")
codesign "${sign[@]}" "$app"
codesign --verify --strict "$app"

# El archivo que agrega el servidor no puede romper la firma: se comprueba en una copia.
tmp="$(mktemp -d)"
cp -R "$app" "$tmp/a.app"
mkdir -p "$tmp/a.app/Contents/Resources/en.lproj"
echo datos > "$tmp/a.app/Contents/Resources/en.lproj/locversion.plist"
codesign --verify --deep --strict "$tmp/a.app"
rm -rf "$tmp"

ditto -c -k --norsrc --noextattr --keepParent "$app" "$zip"
echo "listo: agent/$zip ($version, $(lipo -archs "$app/Contents/MacOS/OpenConnect"), $(du -h "$zip" | cut -f1))"
