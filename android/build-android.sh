#!/usr/bin/env bash
# Compila la app de Android dentro de Docker (no hace falta el SDK en el equipo).
#   android/build-android.sh           → android/build/OpenConnect.apk firmado
#   android/build-android.sh test      → pruebas (JVM) y lint
#
# Firma: con la clave de OC_ANDROID_KEYSTORE (PKCS#12, contraseña en
# OC_ANDROID_KEY_PASS). Sin ella se usa (y si falta, se crea) la del laboratorio en
# $SOPORTE_DATA_DIR/secrets/android-lab.p12. Las actualizaciones de la app en un
# teléfono exigen la misma clave: no la pierdas.
set -euo pipefail
cd "$(dirname "$0")"
docker build -q -t soporte-android-build -f build.Dockerfile . >/dev/null
cache="$HOME/.cache/oc-gradle"
mkdir -p "$cache" build
run() {
  docker run --rm -u "$(id -u):$(id -g)" -e HOME=/tmp -e OC_KEY_PASS="${OC_ANDROID_KEY_PASS:-}" \
    -v "$PWD/..:/repo" -w /repo/android -v "$cache:/cache/gradle" "${extra[@]}" soporte-android-build "$@"
}
extra=()
case "${1:-release}" in
  test)
    run gradle --no-daemon -q testDebugUnitTest lintDebug
    ;;
  release)
    run gradle --no-daemon -q assembleRelease
    key="${OC_ANDROID_KEYSTORE:-}"
    if [[ -z "$key" ]]; then
      data="${SOPORTE_DATA_DIR:-$(sed -n 's/^SOPORTE_DATA_DIR=//p' ../deploy/.env 2>/dev/null | tail -1)}"
      key="${data:?define OC_ANDROID_KEYSTORE o SOPORTE_DATA_DIR}/secrets/android-lab.p12"
      export OC_ANDROID_KEY_PASS="${OC_ANDROID_KEY_PASS:-openconnect-lab}"
    fi
    : "${OC_ANDROID_KEY_PASS:?falta OC_ANDROID_KEY_PASS}"
    keydir="$(cd "$(dirname "$key")" 2>/dev/null && pwd || true)"
    if [[ ! -f "$key" ]]; then
      mkdir -p "$(dirname "$key")"
      keydir="$(cd "$(dirname "$key")" && pwd)"
      extra=(-v "$keydir:/keys")
      run keytool -genkeypair -storetype PKCS12 -keystore "/keys/$(basename "$key")" -storepass:env OC_KEY_PASS \
        -alias app -keyalg EC -groupname secp256r1 -validity 10000 -dname "CN=Open Connect" >/dev/null
      chmod 600 "$key"
      echo "clave nueva: $key"
    fi
    extra=(-v "$keydir:/keys")
    apk=app/build/outputs/apk/release/app-release-unsigned.apk
    run zipalign -f -p 4 "$apk" build/aligned.apk
    run apksigner sign --ks "/keys/$(basename "$key")" --ks-pass env:OC_KEY_PASS --ks-key-alias app \
      --out build/OpenConnect.apk build/aligned.apk
    rm -f build/aligned.apk build/OpenConnect.apk.idsig
    ls -l build/OpenConnect.apk
    ;;
  *) echo "uso: $0 [release|test]"; exit 2 ;;
esac
