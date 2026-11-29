#!/usr/bin/env bash
# Instalación de Open Connect con Docker (ver docs/instalacion.md).
#
#   deploy/setup.sh            pregunta todo
#   OC_MODE=direct OC_PUBLIC_HOST=ayuda.ejemplo.com OC_CONSOLE_HOST=consola.ejemplo.com \
#   OC_ACME_EMAIL=yo@ejemplo.com OC_DATA_DIR=/opt/open-connect OC_START=1 deploy/setup.sh
#
# Crea la carpeta de datos con sus secretos, escribe deploy/.env y (si se pide) levanta
# todo con docker compose. No sobrescribe secretos ni un .env existente sin preguntar.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
env_file="$here/.env"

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


echo "== Open Connect: instalación =="
echo
echo "¿Cómo llega Internet a este servidor?"
echo "  1) tunnel      Cloudflare Tunnel (no abre puertos; cloudflared aparte)"
echo "  2) cloudflare  DNS en Cloudflare con la nube naranja hacia la IP de este servidor"
echo "  3) direct      DNS normal (Namecheap, Bluehost, …): subdominios apuntando a esta IP"
ask OC_MODE "Modo (tunnel, cloudflare o direct)" "direct"
case "$OC_MODE" in 1) OC_MODE=tunnel ;; 2) OC_MODE=cloudflare ;; 3) OC_MODE=direct ;; esac
[[ "$OC_MODE" =~ ^(tunnel|cloudflare|direct)$ ]] || { echo "modo inválido: $OC_MODE"; exit 1; }

ask OC_PUBLIC_HOST "Dominio de la página de ayuda (clientes), ej. ayuda.miempresa.com" ""
ask OC_CONSOLE_HOST "Dominio de la consola (técnicos), ej. consola.miempresa.com" ""
host_ok "$OC_PUBLIC_HOST" || { echo "dominio de ayuda inválido"; exit 1; }
host_ok "$OC_CONSOLE_HOST" || { echo "dominio de consola inválido"; exit 1; }
[[ "$OC_PUBLIC_HOST" != "$OC_CONSOLE_HOST" ]] || { echo "los dos dominios deben ser distintos"; exit 1; }
if [[ "$OC_MODE" == direct ]]; then
  ask OC_ACME_EMAIL "Correo para Let's Encrypt (avisos de certificados)" ""
  [[ "$OC_ACME_EMAIL" == *@* ]] || { echo "correo inválido"; exit 1; }
fi
ask OC_CONSOLE_CIDRS "Redes que pueden abrir la consola (vacío = todas; ej. 203.0.113.10/32,10.0.0.0/8)" ""
ask OC_DATA_DIR "Carpeta de datos (secretos y agente)" "/opt/open-connect"

old_public="" old_aliases=""
if [[ -e "$env_file" ]]; then
  old_public="$(sed -n 's/^PUBLIC_HOST=//p' "$env_file" | tail -1)"
  old_aliases="$(sed -n 's/^PUBLIC_HOST_ALIASES=//p' "$env_file" | tail -1)"
fi
aliases="$(compute_aliases "$OC_PUBLIC_HOST" "$old_public" "$old_aliases")"
if [[ -n "$aliases" && -t 0 ]]; then
  read -r -p "Nombres viejos de la ayuda que se siguen aceptando mientras las PCs se mudan: $aliases. ¿Mantenerlos? [S/n]: " yn
  [[ "$yn" =~ ^[nN]$ ]] && aliases=""
fi
sites="$OC_PUBLIC_HOST${aliases:+, ${aliases//,/, }}"

if [[ -e "$env_file" ]]; then
  if [[ -t 0 ]]; then
    read -r -p "Ya existe deploy/.env. ¿Reemplazarlo? (se guarda una copia) [s/N]: " yn
    [[ "$yn" =~ ^[sS]$ ]] || { echo "No se tocó nada."; exit 0; }
  fi
  cp "$env_file" "$env_file.bak.$(date +%s)"
fi

"$here/scripts/init-data.sh" "$OC_DATA_DIR" >/dev/null

case "$OC_MODE" in
  tunnel) https_bind="127.0.0.1:443"; http_bind="127.0.0.1:8880" ;;
  *)      https_bind="0.0.0.0:443";   http_bind="0.0.0.0:80" ;;
esac
umask 077
cat > "$env_file" <<EOF
# Generado por setup.sh el $(date -u +%Y-%m-%d). No se commitea.
PROXY_MODE=$OC_MODE
PUBLIC_HOST=$OC_PUBLIC_HOST
PUBLIC_HOST_ALIASES=$aliases
PUBLIC_SITES="$sites"
CONSOLE_HOST=$OC_CONSOLE_HOST
ACME_EMAIL=${OC_ACME_EMAIL:-}
CONSOLE_ALLOWED_CIDRS=${OC_CONSOLE_CIDRS:-}
SOPORTE_DATA_DIR=$OC_DATA_DIR
HTTPS_BIND=$https_bind
HTTP_BIND=$http_bind
EOF
# Imagen a usar (el instalador de una línea la pasa; si no, la del docker-compose.yml).
[[ -n "${OC_IMAGE:-}" ]] && echo "OC_IMAGE=$OC_IMAGE" >> "$env_file"
# Se conservan las demás líneas del .env anterior (las que este script no maneja, como
# AGENT_EXE_PATH, OC_UPDATE_PUBKEY o COMPOSE_PROJECT_NAME).
managed=" PROXY_MODE PUBLIC_HOST PUBLIC_HOST_ALIASES PUBLIC_SITES CONSOLE_HOST ACME_EMAIL CONSOLE_ALLOWED_CIDRS SOPORTE_DATA_DIR HTTPS_BIND HTTP_BIND "
[[ -n "${OC_IMAGE:-}" ]] && managed="$managed OC_IMAGE "
prev="$(ls -t "$env_file".bak.* 2>/dev/null | head -1 || true)"
if [[ -n "$prev" ]]; then
  kept=0
  while IFS= read -r line; do
    key="${line%%=*}"
    [[ "$line" =~ ^[A-Z_][A-Z0-9_]*= && "$managed" != *" $key "* ]] || continue
    echo "$line" >> "$env_file"
    kept=$((kept + 1))
  done < "$prev"
  [[ $kept -gt 0 ]] && echo "Se conservaron $kept ajuste(s) del .env anterior."
fi
echo "Escrito $env_file"

echo
echo "== Pasos de DNS =="
if [[ -n "$aliases" ]]; then
  echo "Mudanza: $aliases tiene(n) que seguir apuntando a este servidor (y, en modo tunnel, publicado(s)"
  echo "en el túnel) hasta que en la consola no quede ningún equipo «mudándose». Después:"
  echo "OC_DROP_ALIASES=1 $0 con los mismos datos."
  echo
fi
case "$OC_MODE" in
  tunnel)
    echo "En Cloudflare Zero Trust › Tunnels, publica $OC_PUBLIC_HOST y $OC_CONSOLE_HOST hacia"
    echo "https://127.0.0.1:443 con «No TLS Verify» activado." ;;
  cloudflare)
    echo "1. Registros A de $OC_PUBLIC_HOST y $OC_CONSOLE_HOST hacia la IP de este servidor, con la nube naranja."
    echo "2. SSL/TLS › Overview: modo «Full (strict)»."
    echo "3. SSL/TLS › Origin Server: crea un certificado para los dos nombres y guárdalo en"
    echo "   $OC_DATA_DIR/cloudflare/origin.pem y origin.key (chmod 644 el .pem, 640 el .key)."
    echo "4. Firewall del servidor: abre 80 y 443." ;;
  direct)
    echo "1. En tu proveedor de DNS crea registros A: $OC_PUBLIC_HOST y $OC_CONSOLE_HOST → IP de este servidor."
    echo "2. Firewall del servidor: abre 80 y 443 (Let's Encrypt usa los dos)."
    echo "   Los certificados salen solos al primer acceso." ;;
esac

if [[ "${OC_START:-}" == 1 ]] || { [[ -t 0 ]] && read -r -p "¿Levantar ahora con docker compose? [S/n]: " yn && [[ ! "$yn" =~ ^[nN]$ ]]; }; then
  if [[ -f "$here/docker-compose.override.yml" ]]; then
    # Repositorio (desarrollo y laboratorio): compila la imagen.
    (cd "$here" && docker compose up -d --build)
  else
    # Paquete de instalación: baja la imagen del registro.
    (cd "$here" && docker compose pull -q && docker compose up -d)
  fi
fi

echo
echo "== Primer ingreso =="
echo "Abre https://$OC_CONSOLE_HOST y crea el administrador con este código de instalación:"
echo
echo "    $(cat "$OC_DATA_DIR/secrets/setup_code")"
echo
echo "Sirve una sola vez (hasta que exista el primer administrador). No lo compartas."
