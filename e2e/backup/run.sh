#!/usr/bin/env bash
# Prueba los destinos de los respaldos contra servidores de verdad: SFTP, FTP y SMB
# (imagen Debian de esta carpeta) y S3 (SeaweedFS, con la clave de s3.json). Usa la red
# del equipo (puertos 2121, 2222, 4445, 9000 y 30000-30009).
#
#   e2e/backup/run.sh
set -euo pipefail
D="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$D/../.." && pwd)"
cleanup() { docker rm -f oc-bk-servers oc-bk-minio >/dev/null 2>&1 || true; }
trap cleanup EXIT
cleanup
docker build -q -t oc-backup-servers "$D" >/dev/null
docker run -d --name oc-bk-servers --network host oc-backup-servers >/dev/null
docker run -d --name oc-bk-minio --network host -v "$D/s3.json:/etc/s3.json:ro" \
  chrislusf/seaweedfs:3.80 server -ip=127.0.0.1 -s3 -s3.port=9000 -s3.config=/etc/s3.json -dir=/tmp >/dev/null
for _ in $(seq 120); do
  (echo > /dev/tcp/127.0.0.1/9000 && echo > /dev/tcp/127.0.0.1/2222 && echo > /dev/tcp/127.0.0.1/4445) 2>/dev/null && break
  sleep 0.5
done
cd "$ROOT/server"
OC_TEST_DESTS=1 go test ./internal/backup -run TestDestinations -count=1 -v
