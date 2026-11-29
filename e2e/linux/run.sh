#!/usr/bin/env bash
# Prueba de la instalación sin Docker: arma el paquete y lo instala en Debian 12 (modo
# tunnel) y Ubuntu 24.04 (modo direct), en contenedores limpios con systemd. Luego
# crea un administrador con open-connect-admin y vuelve a correr install.sh (actualizar).
#
#   e2e/linux/run.sh                 (OC_SKIP_AGENT=1 para no recompilar el agente)
set -euo pipefail
D="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$D/../.." && pwd)"
# Direcciones de prueba: este test instala el paquete copiándolo, no por la red.
OC_IMAGE_REPO="${OC_IMAGE_REPO:-registro.invalid/open-connect}" OC_RELEASE_BASE="${OC_RELEASE_BASE:-http://descargas.invalid}" "$ROOT/deploy/scripts/build-release.sh" >/dev/null
TAR="$ROOT/dist/latest/download/open-connect-linux-amd64.tar.gz"
echo "paquete: $(basename "$TAR")"

cleanup() { docker rm -f oc-linux-test >/dev/null 2>&1 || true; }
trap cleanup EXIT

run_case() { # imagen modo
  local img="$1" mode="$2" tag="oc-systemd-${1//[:.]/-}"
  echo
  echo "=== $img · modo $mode ==="
  docker build -q -t "$tag" - >/dev/null <<EOF
FROM $img
RUN apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq systemd systemd-sysv dbus ca-certificates curl iproute2 >/dev/null && rm -rf /var/lib/apt/lists/*
CMD ["/sbin/init"]
EOF
  cleanup
  docker run -d --name oc-linux-test --privileged --cgroupns=host -v /sys/fs/cgroup:/sys/fs/cgroup:rw \
    --tmpfs /run --tmpfs /run/lock "$tag" >/dev/null
  for _ in $(seq 30); do docker exec oc-linux-test systemctl is-system-running 2>/dev/null | grep -qE 'running|degraded' && break; sleep 1; done
  docker cp "$TAR" oc-linux-test:/root/oc.tar.gz
  docker exec -e MODE="$mode" oc-linux-test bash -euo pipefail -c '
    cd /root && tar xzf oc.tar.gz && cd open-connect-*/
    extra=()
    [[ $MODE == direct ]] && extra=(OC_ACME_EMAIL=yo@prueba.test)
    env OC_MODE=$MODE OC_PUBLIC_HOST=ayuda.prueba.test OC_CONSOLE_HOST=consola.prueba.test "${extra[@]}" ./install.sh </dev/null > /root/install.log 2>&1 ||
      { tail -40 /root/install.log; exit 1; }
    grep -A2 "código de instalación" /root/install.log | tail -1 | grep -qE "[A-Z0-9]{4}-[A-Z0-9]{4}-[A-Z0-9]{4}" || { echo "sin código de instalación"; exit 1; }
    fail() { echo "FALLA: $*"; journalctl -u open-connect -n 20 --no-pager; exit 1; }
    for s in postgresql open-connect caddy; do systemctl is-active -q $s || fail "$s no está activo"; done
    # Secretos: root y el grupo del servicio; el servicio corre como open-connect.
    [[ $(stat -c %a:%U:%G /etc/open-connect/secrets/pepper) == 440:root:open-connect ]] || fail "permisos de los secretos"
    [[ $(stat -c %a /etc/open-connect/secrets) == 750 ]] || fail "permisos de la carpeta de secretos"
    [[ $(stat -c %a /etc/open-connect/open-connect.env) == 600 ]] || fail "permisos del .env"
    u=$(stat -c %U "/proc/$(systemctl show -p MainPID --value open-connect)")
    [[ $u == open-connect ]] || fail "el servidor corre como $u"
    # Direcciones locales en las que se escucha un puerto.
    listen() { ss -ltnH "sport = :$1" | awk "{print \$4}" | sort -u | paste -sd " " -; }
    # El servidor solo en 127.0.0.1:8080.
    [[ $(listen 8080) == "127.0.0.1:8080" ]] || fail "8080 escucha en: $(listen 8080)"
    if [[ $MODE == tunnel ]]; then
      [[ $(listen 443) == "127.0.0.1:443" ]] || fail "modo tunnel: 443 escucha en: $(listen 443)"
      r=(--resolve ayuda.prueba.test:443:127.0.0.1 --resolve consola.prueba.test:443:127.0.0.1)
      # Caddy recién arrancado emite sus certificados internos: se reintenta unos segundos.
      fetch() { for _ in $(seq 30); do out=$(curl -fsSk "${r[@]}" "$1" 2>/dev/null) && { echo "$out"; return 0; }; sleep 0.5; done; return 1; }
      fetch https://ayuda.prueba.test/ | grep -q "Soporte remoto" || fail "página de ayuda"
      fetch https://consola.prueba.test/api/setup | grep -q "\"needed\":true" || fail "asistente"
      # Caddy deja pasar las imágenes de Marca (hasta 5 MB; sin sesión responde el servidor,
      # no Caddy con 413) y corta en 64 KB todo lo demás.
      head -c 1048576 /dev/zero > /tmp/big
      code=$(curl --http1.1 -sk "${r[@]}" -o /dev/null -w "%{http_code}" -X PUT -H "Content-Type: image/png" --data-binary @/tmp/big https://consola.prueba.test/api/brand/logo || true)
      [[ $code != 413 ]] || fail "Caddy corta un logo de 1 MB"
      code=$(curl --http1.1 -sk "${r[@]}" -o /dev/null -w "%{http_code}" -X POST -H "Content-Type: application/json" --data-binary @/tmp/big https://consola.prueba.test/api/auth/login || true)
      [[ $code == 413 ]] || fail "Caddy deja pasar 1 MB a otra ruta ($code)"
    else
      [[ $(listen 443) == *"*:443"* || $(listen 443) == *"0.0.0.0:443"* ]] || fail "modo direct: 443 escucha en: $(listen 443)"
      grep -q "email yo@prueba.test" /etc/caddy/Caddyfile || fail "correo de Let'"'"'s Encrypt"
    fi
    # Administrador por la línea de comandos.
    printf "una contraseña larga\n" | open-connect-admin create-operator --username admin --role admin | grep -q "otpauth://" || fail "create-operator"
    if [[ $MODE == tunnel ]]; then
      curl -fsSk "${r[@]}" https://consola.prueba.test/api/setup | grep -q "\"needed\":false" || fail "asistente cerrado"
    fi
    # Actualizar: misma configuración y secretos, servicio en marcha, el administrador sigue.
    before=$(sha256sum /etc/open-connect/secrets/* | sha256sum)
    ./install.sh </dev/null > /root/update.log 2>&1 || { tail -30 /root/update.log; exit 1; }
    grep -q "Actualizado" /root/update.log || fail "no detectó la actualización"
    [[ $(sha256sum /etc/open-connect/secrets/* | sha256sum) == "$before" ]] || fail "cambiaron los secretos"
    systemctl is-active -q open-connect || fail "open-connect tras actualizar"
    n=$(cd / && runuser -u postgres -- psql -tAd open_connect -c "SELECT count(*) FROM operators")
    [[ $n == 1 ]] || fail "operadores tras actualizar: $n"
    # Mudanza de dominio: reconfigurar con otro nombre de ayuda deja el viejo como alias.
    if [[ $MODE == tunnel ]]; then
      env OC_RECONFIGURE=1 OC_MODE=tunnel OC_PUBLIC_HOST=ayuda2.prueba.test OC_CONSOLE_HOST=consola.prueba.test ./install.sh </dev/null > /root/move.log 2>&1 ||
        { tail -30 /root/move.log; exit 1; }
      grep -q "^PUBLIC_HOST_ALIASES=ayuda.prueba.test$" /etc/open-connect/open-connect.env || fail "alias en el .env"
      grep -q "ayuda2.prueba.test, ayuda.prueba.test {" /etc/caddy/Caddyfile || fail "alias en el Caddyfile"
      r2=(--resolve ayuda.prueba.test:443:127.0.0.1 --resolve ayuda2.prueba.test:443:127.0.0.1)
      # Caddy acaba de reiniciar y emite los certificados internos: se reintenta unos segundos.
      page() { for _ in $(seq 20); do curl -fsSk "${r2[@]}" "https://$1/" 2>/dev/null | grep -q "Soporte remoto" && return 0; sleep 0.5; done; return 1; }
      page ayuda2.prueba.test || fail "ayuda por el nombre nuevo"
      page ayuda.prueba.test || fail "ayuda por el nombre viejo"
      OC_DROP_ALIASES=1 ./install.sh </dev/null > /root/drop.log 2>&1 || { tail -30 /root/drop.log; exit 1; }
      grep -q "^PUBLIC_HOST_ALIASES=$" /etc/open-connect/open-connect.env || fail "quitar el alias"
      page ayuda2.prueba.test || fail "ayuda tras quitar el alias"
      ! curl -fsSk "${r2[@]}" https://ayuda.prueba.test/ >/dev/null 2>&1 || fail "el nombre viejo sigue respondiendo"
    fi
    systemd-analyze security open-connect --no-pager 2>/dev/null | tail -1 || true
    echo "OK"
  '
}

run_case debian:12 tunnel
run_case ubuntu:24.04 direct
echo
echo "PRUEBA DE INSTALACIÓN SIN DOCKER OK"
