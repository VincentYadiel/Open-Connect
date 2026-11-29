#!/usr/bin/env bash
# Prueba de punta a punta: agente Rust (Linux, plataforma simulada, archivos reales)
# contra el servidor Go con Postgres temporal en Docker.
set -euo pipefail
cd "$(dirname "$0")"
cargo build
HQ_AGENT_BIN="$PWD/target/debug/OpenConnect" REQUIRE_AGENT=1 \
  go -C ../server test -count=1 -run TestRustAgent -v ./internal/httpapi
