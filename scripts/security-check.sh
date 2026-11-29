#!/usr/bin/env bash
# Revisión de seguridad automática (antes de cada versión y en el CI):
#   1. dependencias con fallas conocidas: govulncheck (Go) y cargo audit (agente);
#   2. la prueba de permisos de todas las rutas de la consola;
#   3. fuzzing corto de lo que llega de afuera (Go) y las pruebas aleatorias del agente;
#   4. (con OC_SCAN_IMAGE=imagen) escaneo de la imagen Docker con Trivy.
#
#   scripts/security-check.sh                FUZZTIME=30s para fuzzear más tiempo
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
fuzztime="${FUZZTIME:-10s}"
PATH="$PATH:$(go env GOPATH)/bin:$HOME/.cargo/bin"
export PATH

echo "== Dependencias (Go) =="
command -v govulncheck >/dev/null || go install golang.org/x/vuln/cmd/govulncheck@latest
(cd "$root/server" && govulncheck ./...)

echo "== Dependencias (agente) =="
command -v cargo-audit >/dev/null || cargo install --locked cargo-audit
(cd "$root/agent" && cargo audit)

echo "== Permisos de todas las rutas =="
(cd "$root/server" && go test -count=1 -run 'TestEveryConsoleRouteIsProtected' ./internal/httpapi/)

echo "== Fuzzing ($fuzztime cada uno) =="
for t in "relay FuzzDecodeClipboard" "overlay FuzzParse" "brand FuzzImages" "brand FuzzSettings" "notify FuzzCheckURL" "notify FuzzNetworkBrowser"; do
  set -- $t
  (cd "$root/server" && go test "./internal/$1/" -run '^$' -fuzz "^$2\$" -fuzztime "$fuzztime" >/dev/null) && echo "ok   $2"
done
(cd "$root/agent" && cargo test --release -q fuzz_tests)

if [[ -n "${OC_SCAN_IMAGE:-}" ]]; then
  echo "== Imagen $OC_SCAN_IMAGE =="
  docker run --rm -v /var/run/docker.sock:/var/run/docker.sock aquasec/trivy:latest image \
    --quiet --scanners vuln --severity HIGH,CRITICAL --exit-code 1 "$OC_SCAN_IMAGE"
fi
echo
echo "REVISIÓN DE SEGURIDAD OK"
