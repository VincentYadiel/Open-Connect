<p align="center"><img src="server/web/static/logo.svg" alt="" width="220"></p>

# Open Connect

Soporte remoto para Windows, Mac y Android, de código abierto, que instalas en **tu** servidor. Sin
cuentas en la nube de nadie: los datos, las claves y las sesiones quedan en tu máquina.

- **Página de ayuda** (`ayuda.<tu dominio>`): el cliente escribe el código de 6 dígitos que
  le das, baja el programa y acepta el aviso de Windows. Queda instalado como servicio
  (acceso desatendido), con un ícono junto al reloj mientras estás conectado y
  desinstalación libre desde Aplicaciones.
- **Mac** (Intel y Apple Silicon, macOS 12.3 o posterior): la misma página de ayuda entrega la app con el código
  adentro. Pantalla, mouse, teclado, portapapeles y archivos; todavía sin acceso permanente. Guía: [docs/mac.md](docs/mac.md).
- **Teléfonos Android**: desde la misma página de ayuda, una app aparte (con tu nombre y tu
  logo) para ver la pantalla del teléfono o, si el cliente lo permite, tocarla.
- **Instaladores por empresa**: un mismo programa, enlace o comando de PowerShell para agregar
  muchas PCs a una empresa, con vencimiento y límite, y se puede anular.
- **Consola del técnico** (`consola.<tu dominio>`): PCs agrupadas por empresa (cada PC en
  una sola; se pueden mover), en línea o no; **Conectar** cuando quieras (también en la
  pantalla de inicio de sesión, de bloqueo y en los avisos de UAC, con Ctrl+Alt+Supr), transferencia de archivos, sesiones y
  auditoría. **Inventario** de cada PC (Windows, CPU, RAM, discos, antivirus, último reinicio, IPs),
  **servicios de Windows** (iniciar, detener, reiniciar), **procesos** (CPU, memoria, usuario) sin conectarse a la pantalla, y
  terminarlos (administradores); **terminal remota** (PowerShell o CMD) con cada comando en la auditoría. Usuarios con rol de administrador o técnico, contraseña + TOTP o passkeys.
- **Durante la sesión**: portapapeles de texto en ambos sentidos (se apaga con un botón),
  modo «solo ver» (desmarcando «Controlar mouse y teclado») y, si la PC tiene varias
  pantallas, elegir cuál ver o verlas todas juntas.
- **Tu marca**: nombre, logo, colores y textos de la página de ayuda y del programa que
  instala el cliente.
- **Respaldos** automáticos y cifrados (carpeta del servidor o de red, FTP, SFTP o S3) y
  restauración desde la consola o el servidor.
- **Avisos** por webhook (Slack, Teams, Discord o JSON): ingresos nuevos, PCs inscritas o
  revocadas, cambios de usuarios.
- **Español e inglés**: la consola y la página de ayuda según el navegador (o el enlace
  «English»/«Español», y en la consola desde Mi cuenta); el programa de Windows y la app de
  Android según el idioma del equipo.

## Instalar

En un servidor Linux (Debian/Ubuntu para la instalación sin Docker), como root:

```bash
# Con Docker (baja la imagen ya armada)
curl -fsSL https://github.com/VincentYadiel/open-connect/releases/latest/download/install.sh | sudo bash -s -- docker

# Sin Docker (Postgres, Caddy y un servicio systemd)
curl -fsSL https://github.com/VincentYadiel/open-connect/releases/latest/download/install.sh | sudo bash -s -- linux
```

El instalador comprueba el SHA-256 de lo que baja, pregunta los dos nombres de dominio y
el modo (DNS normal con Let's Encrypt, Cloudflare con proxy o Cloudflare Tunnel), y al
final muestra el código de un solo uso para crear el primer administrador. Volver a
correrlo **actualiza** sin perder la configuración.

Guía completa (modos, cambio de dominio, respaldos, recuperar una cuenta):
**[docs/instalacion.md](docs/instalacion.md)**.

Qué trae cada versión: **[CHANGELOG.md](CHANGELOG.md)**.

## Seguridad

- TLS siempre; Caddy delante, el servidor solo escucha en la máquina.
- Cada PC se autentica firmando un desafío con su propia clave Ed25519; el servidor solo
  guarda la clave pública.
- Las actualizaciones del agente van firmadas con una clave **de tu servidor**.
- Códigos de 6 dígitos de un solo uso, con vencimiento y límite de intentos; los logs no
  guardan códigos, contraseñas, tokens ni cookies.
- Auditoría de todo lo que hace cada técnico, con su IP.

Detalles en el [modelo de amenazas](docs/threat-model.md) y la
[revisión de seguridad](docs/revision-seguridad.md). Para reportar una vulnerabilidad, ver
[SECURITY.md](SECURITY.md).

## Cómo está hecho

```
Cliente ─► ayuda.  ─┐
Técnico ─► consola.─┤  Caddy (HTTPS) ─► server Go (API, relay, consola) ─► Postgres
PCs (servicio) ─────┘
```

- `server/`: Go (`net/http`, `pgx`, `coder/websocket`), web sin framework embebida en el binario.
- `agent/`: Rust, compilado para Windows desde Linux (`x86_64-pc-windows-gnu`) y para Mac en una Mac
  (`agent/src/platform/mac`).
- `android/`: la app de Android (Kotlin).
- `deploy/`: Dockerfile, `docker-compose.yml`, Caddyfiles por modo, `setup.sh`, instalación
  sin Docker (`deploy/linux/`) y los scripts de versión.
- `docs/`: [instalación](docs/instalacion.md), [atender una Mac](docs/mac.md), [protocolo](docs/protocolo.md) y
  [modelo de amenazas](docs/threat-model.md).

## Desarrollo

Necesitas Go, Rust y Docker (las pruebas de integración levantan Postgres en un contenedor).

```bash
cd server && go test ./...          # servidor, con integración
cd agent && cargo test && ./e2e.sh  # agente real (Linux, plataforma simulada) contra el server
e2e/browser/run.sh                  # consola en Chromium (Playwright)
e2e/linux/run.sh                    # instalación sin Docker en contenedores con systemd
scripts/security-check.sh           # dependencias, rutas protegidas y fuzzing
agent/build-windows.sh              # agente para Windows
agent/build-macos.sh                # app de Mac (se corre en una Mac)
android/build-android.sh            # app de Android
```

## Licencia

[AGPL-3.0](LICENSE). Si modificas el servidor y lo ofreces a otros por la red, tienes que
publicar tus cambios.

Los íconos de la consola son de [Tabler Icons](https://tabler.io/icons) (MIT,
[server/web/static/icons-LICENSE.txt](server/web/static/icons-LICENSE.txt)).
