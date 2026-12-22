#!/usr/bin/env bash
# Prueba de navegador de la consola (Chromium headless con Playwright, en Docker):
# server Go local + Postgres temporal + agente Rust (Linux, plataforma simulada,
# archivos reales). Deja capturas en e2e/browser/.work/*.png.
#
#   e2e/browser/run.sh
set -euo pipefail
D="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$D/../.." && pwd)"
B="$D/.build"; W="$D/.work"
IMG=mcr.microsoft.com/playwright/python:v1.65.2-noble
cleanup() { [[ -n "${SRV:-}" ]] && kill $SRV 2>/dev/null || true; [[ -n "${PG:-}" ]] && docker rm -f $PG >/dev/null || true; }
trap cleanup EXIT

mkdir -p "$B"
(cd "$ROOT/server" && go build -o "$B/server" ./cmd/server)
(cd "$ROOT/agent" && cargo build -q && cp target/debug/OpenConnect "$B/agent")
[[ -d "$W" ]] && docker run --rm -v "$D:/d" alpine rm -rf /d/.work
mkdir -p "$W" && cp "$B/agent" "$W/agent" && chmod 777 "$W"

PG=$(docker run -d --rm -e POSTGRES_PASSWORD=pw -p 127.0.0.1::5432 postgres:17-alpine)
PORT=$(docker port $PG 5432/tcp | head -1 | cut -d: -f2)
for _ in $(seq 60); do docker exec $PG pg_isready -q -U postgres && break; sleep 0.5; done; sleep 2
export DATABASE_URL="postgres://postgres:pw@127.0.0.1:$PORT/postgres?sslmode=disable"
PEPPER=$(head -c 32 /dev/urandom | base64); TOTP_ENC_KEY=$(head -c 32 /dev/urandom | base64)
export PEPPER TOTP_ENC_KEY
export PUBLIC_HOST=127.0.0.1:18080 CONSOLE_HOST=localhost:18080 PUBLIC_SCHEME=http LISTEN_ADDR=127.0.0.1:18080
printf 'MZ placeholder\n' > "$W/placeholder.exe"; export AGENT_EXE_PATH="$W/placeholder.exe"
mkdir -p "$W/respaldos"; export BACKUP_DIR="$W/respaldos"
# Sin operadores: el navegador crea el administrador con el asistente de primer arranque.
export SETUP_CODE="PRUE-BA12-3456"
"$B/server" serve > "$W/server.log" 2>&1 & SRV=$!
for _ in $(seq 40); do curl -sf http://127.0.0.1:18080/healthz >/dev/null && break; sleep 0.25; done

docker run --rm --network host --ipc=host -e SETUP_CODE="$SETUP_CODE" -v "$W:/work" -v "$D/browser_test.py:/t.py:ro" "$IMG" \
  sh -c "pip install -q --break-system-packages --root-user-action=ignore playwright==1.65.2; python3 /t.py; rc=\$?; chown -R $(id -u):$(id -g) /work; exit \$rc"
