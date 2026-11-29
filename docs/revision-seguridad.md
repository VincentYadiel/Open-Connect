# Revisión de seguridad (2026-11-29)

Revisión dedicada antes de publicar el proyecto. Complementa el modelo de amenazas
(`docs/threat-model.md`, T1–T42). Se repite con `scripts/security-check.sh` (y en el CI).

## Automática

| Qué | Herramienta | Resultado |
|---|---|---|
| Dependencias del servidor (Go) | `govulncheck` | sin vulnerabilidades |
| Dependencias del agente (Rust) | `cargo audit` | sin avisos |
| Imagen Docker (sistema base y binario) | Trivy, severidad alta y crítica | 0 |
| Permisos de **todas** las rutas de la consola (63) | `TestEveryConsoleRouteIsProtected` | todas clasificadas; sin huecos |
| Fuzzing (Go): overlay, imágenes y textos de la marca, URLs de webhooks, IP y User-Agent | `go test -fuzz` | sin hallazgos |
| Pruebas aleatorias (agente): overlay, mensajes de sesión y de presencia, marcos de archivos, marca | `cargo test fuzz_tests` (30 000 mutaciones cada una) | sin hallazgos |

La prueba de rutas exige que cada ruta nueva se clasifique a propósito (abierta, solo
sesión, técnico o administrador) y comprueba: Origin en todo lo que cambia algo, 401 sin
sesión, 403 para cuentas con contraseña temporal fuera de su configuración y para técnicos
en rutas de administrador, y que nada de la consola responda en el host público.

## Manual

- **Consola (XSS)**: ningún `innerHTML`, `eval` ni `new Function`; los datos del servidor se
  muestran como texto. CSP estricta (sin scripts ni estilos inline).
- **WebSockets**: el de la consola exige el Origin de la consola (además de la cookie
  `SameSite=Strict`); los de equipos y agentes no usan cookies (firma Ed25519 o token de un
  solo uso).
- **Redirecciones**: solo a rutas fijas (`/?e=<clave fija>`); la página nunca refleja la URL.
- **Tamaños**: todos los cuerpos (JSON 8 KB, imágenes 5 MB, canje 1 KB) y mensajes de
  WebSocket tienen tope; el servidor HTTP limita el tiempo y el tamaño de las cabeceras.
- **Secretos**: comparaciones en tiempo constante (contraseñas, TOTP, código de
  instalación); tokens guardados como hash; URLs de webhooks cifradas.
- **Cabeceras** en todas las respuestas (incluidos errores): CSP, HSTS, `nosniff`,
  `X-Frame-Options: DENY`, `Referrer-Policy`, `COOP`, `Permissions-Policy`.

## Riesgos aceptados que siguen vigentes

Ver «Riesgos aceptados» en `docs/threat-model.md`: quien controle el servidor controla las
PCs (y puede firmar actualizaciones), el agente sin firma de código (SmartScreen), y el
técnico con permisos de SYSTEM en la PC durante el soporte.
