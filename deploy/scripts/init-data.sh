#!/usr/bin/env bash
# Crea la carpeta de datos fuera del repo: secretos aleatorios, carpeta del agente y de
# certificados. No sobrescribe secretos existentes (cambiar TOTP_ENC_KEY dejaría
# inservibles los TOTP de los operadores; cambiar el pepper invalida los códigos
# activos; cambiar la clave de firma deja a las PCs instaladas sin actualizaciones).
#
# Uso: deploy/scripts/init-data.sh /opt/open-connect
set -euo pipefail
dir="${1:?uso: $0 CARPETA (ej. /opt/open-connect)}"
umask 077
mkdir -p "$dir/secrets" "$dir/agent" "$dir/cloudflare" "$dir/backups"
chmod 700 "$dir" "$dir/secrets" "$dir/backups"
chmod 755 "$dir/agent" "$dir/cloudflare"
# Respaldos: los escribe el servidor (uid 65532 en el contenedor).
chown 65532:65532 "$dir/backups" 2>/dev/null || echo "aviso: no se pudo dar $dir/backups al usuario del servidor (65532): corre como root"

# Legibles dentro de los contenedores (postgres uid 70, server uid 65532). En el host la
# carpeta secrets/ es 700, así que nadie más puede llegar a los archivos.
put() { # nombre contenido
  local f="$dir/secrets/$1"
  if [[ -s "$f" ]]; then
    echo "existe: $f (no se toca)"
  else
    printf '%s' "$2" > "$f"
    echo "creado: $f"
  fi
  chmod 444 "$f"
}
rnd() { head -c "$1" /dev/urandom | base64 -w0; }

put db_password "$(rnd 32)"
put pepper "$(rnd 48)"
put totp_enc_key "$(rnd 32)"
# Semilla Ed25519 con la que este servidor firma las actualizaciones del agente.
put update_signing_key "$(rnd 32)"
# Código del asistente de primer arranque: 3 grupos de 4 letras/números sin ambiguos.
# (sin pipefail: tr termina por SIGPIPE cuando head ya tiene sus 12 caracteres)
code="$(set +o pipefail; LC_ALL=C tr -dc 'ABCDEFGHJKMNPQRSTUVWXYZ23456789' < /dev/urandom | head -c 12 | sed 's/.\{4\}/&-/g; s/-$//')"
put setup_code "$code"
