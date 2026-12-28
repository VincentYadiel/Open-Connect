#!/usr/bin/env bash
# shellcheck disable=SC1090  # lee el .env de la instalación anterior ($ENVF)
# Instalación de Open Connect sin Docker, en Debian 12/13 o Ubuntu 22.04/24.04
# (ver docs/instalacion.md). Se corre como root desde el paquete descomprimido:
#
#   sudo ./install.sh                     pregunta todo
#   sudo OC_MODE=direct OC_PUBLIC_HOST=ayuda.ejemplo.com OC_CONSOLE_HOST=consola.ejemplo.com \
#        OC_ACME_EMAIL=yo@ejemplo.com ./install.sh </dev/null
#
# Instala Postgres (del sistema) y Caddy (repositorio oficial), crea la base y los
# secretos, el servicio open-connect y el Caddyfile. Volver a correrlo desde un paquete
# más nuevo ACTUALIZA: conserva secretos y configuración (OC_RECONFIGURE=1 vuelve a
# preguntar) y reemplaza los programas.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
CONF=/etc/open-connect
ENVF=$CONF/open-connect.env
LIB=/usr/local/lib/open-connect
MARK="# Open Connect: generado por install.sh"

die() { echo "error: $*" >&2; exit 1; }
# psql como postgres, desde / (si no, se queja de la carpeta actual de root).
pg() { (cd / && runuser -u postgres -- "$@"); }
step() { echo; echo "== $* =="; }

[[ $EUID -eq 0 ]] || die "corre como root (sudo ./install.sh)"
[[ -r /etc/os-release ]] || die "no se reconoce el sistema"
# shellcheck disable=SC1091
. /etc/os-release
[[ "${ID:-}" == debian || "${ID:-}" == ubuntu || " ${ID_LIKE:-} " == *" debian "* ]] ||
  die "este instalador es para Debian y Ubuntu (encontré ${PRETTY_NAME:-desconocido})"
command -v systemctl >/dev/null && [[ -d /run/systemd/system ]] || die "hace falta systemd"
[[ "$(dpkg --print-architecture)" == amd64 ]] || die "el paquete es para amd64"
for f in server agent/OpenConnect.exe agent/OpenConnect.exe.version agent/OpenConnect.apk open-connect.service open-connect-admin \
  init-data.sh caddy/tunnel.Caddyfile caddy/cloudflare.Caddyfile caddy/direct.Caddyfile; do
  [[ -f "$here/$f" ]] || die "falta $f en el paquete"
done

# ---------- Configuración ----------

ask() { # variable pregunta valor_por_defecto
  local var="$1" q="$2" def="${3:-}" cur="${!1:-}"
  if [[ -n "$cur" ]]; then return; fi
  if [[ ! -t 0 ]]; then printf -v "$var" '%s' "$def"; return; fi
  read -r -p "$q${def:+ [$def]}: " cur
  printf -v "$var" '%s' "${cur:-$def}"
}
host_ok() { [[ "$1" =~ ^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$ && "$1" == *.* ]]; }
# Mudanza de dominio: si cambia el nombre de la ayuda, el anterior sigue aceptándose
# (PUBLIC_HOST_ALIASES) hasta que las PCs instaladas se muden solas; OC_DROP_ALIASES=1
# los quita. Imprime la lista (separada por comas) para el nombre nuevo $1.
compute_aliases() { # nuevo viejo_principal viejos_alias
  local new="$1" list="" a
  [[ "${OC_DROP_ALIASES:-}" == 1 ]] && return 0
  for a in ${3//,/ } "$2"; do
    a="${a// /}"
    [[ -z "$a" || "${a,,}" == "${new,,}" || ",$list," == *",$a,"* ]] && continue
    list="${list:+$list,}$a"
  done
  printf '%s' "$list"
}


updating=0
if [[ -f "$ENVF" && "${OC_RECONFIGURE:-}" != 1 ]]; then
  updating=1
  # shellcheck disable=SC1090
  OC_MODE=$(. "$ENVF"; echo "${PROXY_MODE:-}")
  OC_PUBLIC_HOST=$(. "$ENVF"; echo "${PUBLIC_HOST:-}")
  OC_CONSOLE_HOST=$(. "$ENVF"; echo "${CONSOLE_HOST:-}")
  OC_ACME_EMAIL=$(. "$ENVF"; echo "${ACME_EMAIL:-}")
  OC_CONSOLE_CIDRS=$(. "$ENVF"; echo "${CONSOLE_ALLOWED_CIDRS:-}")
  OC_WEBHOOK_PRIVATE=$(. "$ENVF"; echo "${WEBHOOK_ALLOW_PRIVATE:-}")
  OC_ALIASES=$(. "$ENVF"; echo "${PUBLIC_HOST_ALIASES:-}")
  echo "Actualización: se conserva la configuración de $ENVF (OC_RECONFIGURE=1 para cambiarla)."
else
  echo "== Open Connect: instalación sin Docker =="
  echo
  echo "¿Cómo llega Internet a este servidor?"
  echo "  1) tunnel      Cloudflare Tunnel (no abre puertos; cloudflared aparte)"
  echo "  2) cloudflare  DNS en Cloudflare con la nube naranja hacia la IP de este servidor"
  echo "  3) direct      DNS normal (Namecheap, Bluehost, …): subdominios apuntando a esta IP"
  ask OC_MODE "Modo (tunnel, cloudflare o direct)" "direct"
  ask OC_PUBLIC_HOST "Dominio de la página de ayuda (clientes), ej. ayuda.miempresa.com" ""
  ask OC_CONSOLE_HOST "Dominio de la consola (técnicos), ej. consola.miempresa.com" ""
  [[ "${OC_MODE:-}" == 3 || "${OC_MODE:-}" == direct ]] && ask OC_ACME_EMAIL "Correo para Let's Encrypt (avisos de certificados)" ""
  ask OC_CONSOLE_CIDRS "Redes que pueden abrir la consola (vacío = todas; ej. 203.0.113.10/32,10.0.0.0/8)" ""
fi
case "$OC_MODE" in 1) OC_MODE=tunnel ;; 2) OC_MODE=cloudflare ;; 3) OC_MODE=direct ;; esac
[[ "$OC_MODE" =~ ^(tunnel|cloudflare|direct)$ ]] || die "modo inválido: $OC_MODE"
host_ok "$OC_PUBLIC_HOST" || die "dominio de ayuda inválido: '$OC_PUBLIC_HOST'"
host_ok "$OC_CONSOLE_HOST" || die "dominio de consola inválido: '$OC_CONSOLE_HOST'"
[[ "$OC_PUBLIC_HOST" != "$OC_CONSOLE_HOST" ]] || die "los dos dominios deben ser distintos"
if [[ "$OC_MODE" == direct ]]; then [[ "${OC_ACME_EMAIL:-}" == *@* ]] || die "falta un correo válido (OC_ACME_EMAIL)"; fi
[[ "${OC_CONSOLE_CIDRS:-}" =~ ^[0-9a-fA-F.:/,\ ]*$ ]] || die "redes de la consola inválidas"
# Mudanza de dominio: al reconfigurar con otro nombre de ayuda, el anterior queda como alias.
if [[ $updating == 1 ]]; then
  aliases="$(compute_aliases "$OC_PUBLIC_HOST" "" "${OC_ALIASES:-}")"
else
  prev_public="" prev_aliases=""
  if [[ -f "$ENVF" ]]; then
    prev_public=$(. "$ENVF"; echo "${PUBLIC_HOST:-}")
    prev_aliases=$(. "$ENVF"; echo "${PUBLIC_HOST_ALIASES:-}")
  fi
  aliases="$(compute_aliases "$OC_PUBLIC_HOST" "$prev_public" "$prev_aliases")"
fi
sites="$OC_PUBLIC_HOST${aliases:+, ${aliases//,/, }}"

# ---------- Paquetes ----------

step "Paquetes (Postgres y Caddy)"
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq postgresql curl ca-certificates gnupg debian-keyring debian-archive-keyring apt-transport-https >/dev/null
if ! command -v caddy >/dev/null; then
  # Repositorio oficial de Caddy (https://caddyserver.com/docs/install#debian-ubuntu-raspbian).
  curl -1sLf https://dl.cloudsmith.io/public/caddy/stable/gpg.key | gpg --dearmor --yes -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
  curl -1sLf https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt > /etc/apt/sources.list.d/caddy-stable.list
  apt-get update -qq
  apt-get install -y -qq caddy >/dev/null
fi
echo "Postgres $(pg psql -tAc 'SHOW server_version' 2>/dev/null || echo '(arrancando)') · $(caddy version | cut -d' ' -f1)"

# ---------- Secretos ----------

step "Secretos"
install -d -m 755 "$CONF"
"$here/init-data.sh" "$CONF" >/dev/null
rmdir "$CONF/agent" 2>/dev/null || true
# init-data.sh deja la carpeta en 700 (es la de Docker); acá el servicio tiene que
# poder entrar: el .env queda en 600 y los secretos en 750/440.
chmod 755 "$CONF"
id -u open-connect >/dev/null 2>&1 ||
  useradd --system --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin open-connect
chown -R root:open-connect "$CONF/secrets"
chmod 750 "$CONF/secrets"
chmod 440 "$CONF"/secrets/*
# Certificado de origen de Cloudflare (modo cloudflare): lo lee Caddy.
chown root:caddy "$CONF/cloudflare"
chmod 750 "$CONF/cloudflare"
echo "en $CONF/secrets (solo root y el usuario del servicio, open-connect)"

# ---------- Base de datos ----------

step "Base de datos"
systemctl enable --now postgresql >/dev/null 2>&1
for _ in $(seq 30); do pg pg_isready -q && break; sleep 1; done
pw="$(cat "$CONF/secrets/db_password")"
# La contraseña va por la entrada estándar (no aparece en la lista de procesos).
{
  printf "\\set pw '%s'\n" "$pw"
  cat <<'SQL'
SELECT 'CREATE ROLE open_connect LOGIN' WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'open_connect')\gexec
ALTER ROLE open_connect PASSWORD :'pw';
SELECT 'CREATE DATABASE open_connect OWNER open_connect' WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'open_connect')\gexec
SQL
} | pg psql -q -v ON_ERROR_STOP=1 >/dev/null
unset pw
echo "base open_connect (usuario open_connect, solo por 127.0.0.1)"

# ---------- Programas ----------

step "Programas"
install -d -m 755 "$LIB" "$LIB/agent"
# Respaldos en la carpeta del servidor (los otros destinos se configuran en la consola).
install -d -m 700 -o open-connect -g open-connect /var/lib/open-connect /var/lib/open-connect/backups
install -m 755 "$here/server" "$LIB/server.new" && mv -f "$LIB/server.new" "$LIB/server"
install -m 644 "$here/agent/OpenConnect.exe" "$LIB/agent/OpenConnect.exe"
install -m 644 "$here/agent/OpenConnect.exe.version" "$LIB/agent/OpenConnect.exe.version"
install -m 644 "$here/agent/OpenConnect.apk" "$LIB/agent/OpenConnect.apk"
[[ ! -f "$here/agent/OpenConnect-mac.zip" ]] || install -m 644 "$here/agent/OpenConnect-mac.zip" "$LIB/agent/OpenConnect-mac.zip"
install -m 755 "$here/open-connect-admin" /usr/local/sbin/open-connect-admin
echo "servidor en $LIB, agente $(cat "$LIB/agent/OpenConnect.exe.version")"

umask 077
cat > "$ENVF.new" <<EOF
$MARK el $(date -u +%Y-%m-%d). Volver a correr install.sh lo conserva.
PROXY_MODE=$OC_MODE
PUBLIC_HOST=$OC_PUBLIC_HOST
PUBLIC_HOST_ALIASES=$aliases
CONSOLE_HOST=$OC_CONSOLE_HOST
ACME_EMAIL=${OC_ACME_EMAIL:-}
CONSOLE_ALLOWED_CIDRS=${OC_CONSOLE_CIDRS:-}
WEBHOOK_ALLOW_PRIVATE=${OC_WEBHOOK_PRIVATE:-}
LISTEN_ADDR=127.0.0.1:8080
DATABASE_URL=postgres://open_connect@127.0.0.1:5432/open_connect?sslmode=disable
TRUSTED_PROXY_CIDRS=127.0.0.1/32,::1/128
CLIENT_IP_HEADER=X-Real-IP
AGENT_EXE_PATH=$LIB/agent/OpenConnect.exe
BACKUP_DIR=/var/lib/open-connect/backups
EOF
mv -f "$ENVF.new" "$ENVF"
umask 022
install -m 644 "$here/open-connect.service" /etc/systemd/system/open-connect.service

# ---------- Caddy ----------

step "Caddy ($OC_MODE)"
cf=/etc/caddy/Caddyfile
if [[ -f "$cf" ]] && ! grep -q "^$MARK" "$cf"; then
  cp "$cf" "$cf.antes-de-open-connect.$(date +%s)"
  echo "el Caddyfile anterior quedó en $cf.antes-de-open-connect.*"
fi
{
  echo "$MARK (modo $OC_MODE). Se reescribe al actualizar."
  sed -e "s#server:8080#127.0.0.1:8080#g" \
      -e "s#/certs/#$CONF/cloudflare/#g" \
      -e "s#{\$PUBLIC_SITES}#$sites#g" \
      -e "s#{\$PUBLIC_HOST}#$OC_PUBLIC_HOST#g" \
      -e "s#{\$CONSOLE_HOST}#$OC_CONSOLE_HOST#g" \
      -e "s#{\$ACME_EMAIL}#${OC_ACME_EMAIL:-}#g" \
      "$here/caddy/$OC_MODE.Caddyfile" |
    if [[ "$OC_MODE" == tunnel ]]; then
      # Sin Docker no hay mapeo de puertos: Caddy escucha solo en 127.0.0.1 (cloudflared).
      sed -e "0,/admin off/s//admin off\n\tdefault_bind 127.0.0.1/"
    else cat; fi
} > "$cf.new"
caddy validate --config "$cf.new" --adapter caddyfile >/dev/null 2>&1 ||
  { caddy validate --config "$cf.new" --adapter caddyfile; die "el Caddyfile generado no es válido"; }
mv -f "$cf.new" "$cf"
chmod 644 "$cf"
if [[ "$OC_MODE" == cloudflare && ! -f "$CONF/cloudflare/origin.pem" ]]; then
  echo "AVISO: falta el certificado de origen de Cloudflare ($CONF/cloudflare/origin.pem y origin.key)."
fi

# ---------- Arranque ----------

step "Arranque"
systemctl daemon-reload
systemctl enable open-connect >/dev/null 2>&1
systemctl restart open-connect
ok=0
for _ in $(seq 40); do
  if curl -fs -o /dev/null http://127.0.0.1:8080/healthz; then ok=1; break; fi
  sleep 0.5
done
[[ $ok == 1 ]] || { journalctl -u open-connect -n 30 --no-pager; die "open-connect no arrancó"; }
systemctl enable caddy >/dev/null 2>&1
# El Caddyfile apaga la API de administración: se reinicia en vez de recargar.
systemctl restart caddy || { journalctl -u caddy -n 30 --no-pager; die "Caddy no arrancó"; }
echo "open-connect y caddy en marcha"

if [[ $updating == 1 ]]; then
  step "Actualizado"
  echo "Listo: $(cat "$LIB/agent/OpenConnect.exe.version") publicado. La consola ofrece «Actualizar» en los equipos."
  exit 0
fi

step "Pasos de DNS"
case "$OC_MODE" in
  tunnel)
    echo "En Cloudflare Zero Trust › Tunnels, publica $OC_PUBLIC_HOST y $OC_CONSOLE_HOST hacia"
    echo "https://127.0.0.1:443 con «No TLS Verify» activado." ;;
  cloudflare)
    echo "1. Registros A de $OC_PUBLIC_HOST y $OC_CONSOLE_HOST hacia la IP de este servidor, con la nube naranja."
    echo "2. SSL/TLS › Overview: modo «Full (strict)»."
    echo "3. SSL/TLS › Origin Server: crea un certificado para los dos nombres y guárdalo en"
    echo "   $CONF/cloudflare/origin.pem y origin.key (chgrp caddy; chmod 640), y: systemctl restart caddy"
    echo "4. Firewall: abre 80 y 443." ;;
  direct)
    echo "1. En tu proveedor de DNS crea registros A: $OC_PUBLIC_HOST y $OC_CONSOLE_HOST → IP de este servidor."
    echo "2. Firewall: abre 80 y 443 (Let's Encrypt usa los dos). Los certificados salen solos al primer acceso." ;;
esac

step "Primer ingreso"
echo "Abre https://$OC_CONSOLE_HOST y crea el administrador con este código de instalación:"
echo
echo "    $(cat "$CONF/secrets/setup_code")"
echo
echo "Sirve una sola vez. Respalda $CONF/secrets: sin update_signing_key las PCs instaladas"
echo "no reciben actualizaciones, y sin totp_enc_key hay que volver a configurar los TOTP."
