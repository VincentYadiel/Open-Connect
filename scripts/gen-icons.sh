#!/usr/bin/env bash
# Arma server/web/static/icons.svg: un «sprite» con los íconos de la consola, tomados de
# Tabler Icons (MIT, https://tabler.io/icons) en una versión fija y comprobada.
#
#   scripts/gen-icons.sh            vuelve a generar el sprite (para agregar un ícono,
#                                   súmalo a ICONS y corre esto)
#
# En la consola: <svg class="ic"><use href="/static/icons.svg#i-NOMBRE"></use></svg>,
# o icon("NOMBRE") en JavaScript. El color y el grosor del trazo salen del CSS (.ic).
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
VERSION=3.53.0
INTEGRITY="sha512-7V77PESErZob7+Ie4ibDs9tjRoMmZyjr3RpxRK3KLJejwggzxrkhVunbQ7xGYewjwdUyPc6dHpMvvft0prkkzQ=="

ICONS=(
  # Menú lateral y usuario
  layout-dashboard device-desktop list-details building users palette bell shield-check
  user-circle logout chevron-down chevron-left
  # Acciones
  plug-connected folder refresh ban trash copy check maximize aspect-ratio keyboard
  player-stop arrow-left x home arrow-up arrow-down download upload plus pencil eye dots
  send key device-mobile login user-plus lock qrcode fingerprint
  # Tipos de archivo
  file photo file-type-pdf file-zip file-text file-spreadsheet file-word file-type-ppt
  file-music movie file-code app-window server-2 folder-open
  # Estados, panel y auditoría
  circle-check circle-x alert-triangle info-circle clock world hash rocket
  device-desktop-plus device-desktop-off user-edit user-off user-check history
  arrows-transfer-down eye-off minimize clipboard clipboard-off clipboard-check
  # Empresas
  building-plus chevron-right arrows-exchange terminal-2 database
)

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
curl -fsSL "https://registry.npmjs.org/@tabler/icons/-/icons-$VERSION.tgz" -o "$tmp/pkg.tgz"
got="sha512-$(openssl dgst -sha512 -binary "$tmp/pkg.tgz" | base64 -w0)"
[[ "$got" == "$INTEGRITY" ]] || { echo "Tabler $VERSION no coincide con su SHA-512: no se usa" >&2; exit 1; }
tar -xzf "$tmp/pkg.tgz" -C "$tmp"

python3 - "$tmp/package/icons/outline" "$root/server/web/static/icons.svg" "$VERSION" "${ICONS[@]}" <<'PY'
import re, sys
src, out, version, names = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4:]
parts = [
    '<svg xmlns="http://www.w3.org/2000/svg">',
    f'<!-- Tabler Icons {version} (MIT, https://tabler.io/icons). Generado por scripts/gen-icons.sh: no editar a mano. -->',
]
for n in sorted(set(names)):
    s = open(f"{src}/{n}.svg", encoding="utf-8").read()
    body = s[s.index(">", s.index("<svg")) + 1 : s.rindex("</svg>")]
    body = re.sub(r'<path stroke="none" d="M0 0h24v24H0z" fill="none"\s*/>', "", body)
    body = re.sub(r"\s+", " ", body).strip()
    parts.append(f'<symbol id="i-{n}" viewBox="0 0 24 24">{body}</symbol>')
parts.append("</svg>")
open(out, "w", encoding="utf-8").write("\n".join(parts) + "\n")
print(f"{out}: {len(set(names))} íconos")
PY
