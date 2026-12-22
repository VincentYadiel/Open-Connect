# Open Connect

Soporte remoto para Windows, de código abierto (AGPL-3.0), que cada uno instala en su
servidor. El protocolo está en `docs/protocolo.md`, el modelo de amenazas en
`docs/threat-model.md` y la instalación en `docs/instalacion.md`.

**Idioma**: documentación, mensajes y commits en español. Los identificadores del código
van en inglés.

## Reglas

1. **Seguridad desde el diseño**: TLS siempre; secretos en variables de entorno o en
   archivos fuera del repo (nunca commiteados); logs sin datos sensibles (códigos,
   contraseñas, TOTP, tokens, tickets, cookies). Consentimiento al instalar: ejecutar el
   programa y aceptar el aviso de Windows (UAC) es el consentimiento, sin más cuadros.
2. **Commits pequeños y frecuentes**, con mensajes claros.
3. **Pruebas automáticas** para todo lo que no dependa de Windows (códigos, vencimientos,
   límites de intentos, relay, permisos de rutas).
4. **Decisiones de producto**: preguntar en vez de asumir.
5. **Español e inglés**: el texto visible se escribe en español; en la consola con `t("...")` y su
   traducción en `server/web/static/i18n-en.js` (también los errores del servidor y las plantillas:
   las pruebas fallan si falta alguno); en el agente con `tr!("...", "...")` y en Android con
   `L.t("...", "...")`.

## Decisiones clave

- Un solo binario Go: API, relay en memoria y web embebida (`server/web/`). Sin CORS.
- Dos hosts: `PUBLIC_HOST` (página de ayuda, agente) y `CONSOLE_HOST` (técnicos).
- IP del cliente: el server solo cree `X-Real-IP` desde `TRUSTED_PROXY_CIDRS`.
- Códigos de 6 dígitos guardados como HMAC-SHA256(pepper); tokens aleatorios de 32 bytes
  guardados como SHA-256. Auditoría con IPs, retención de 365 días.
- Cada PC se autentica con su clave Ed25519. Actualizaciones del agente firmadas por cada
  servidor (`secrets/update_signing_key`).
- Instalación: `deploy/setup.sh` (Docker) y `deploy/linux/install.sh` (systemd); versión
  con `deploy/scripts/build-release.sh` (ver `.github/workflows/release.yml`).

## Comandos

```bash
cd server && go test ./...        # incluye integración: levanta Postgres en Docker si no hay TEST_DATABASE_URL
cd server && go vet ./...
cd agent && cargo test
cd deploy && docker compose up -d --build
```

Si Docker no está disponible, las pruebas de integración se saltan, salvo con
`REQUIRE_DB=1`, que las hace fallar.
