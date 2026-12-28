# Instalar Open Connect en un servidor

Open Connect corre en un servidor Linux: el server (API, consola y relay, con el agente de
Windows adentro), Postgres y Caddy (HTTPS). Se instala **con Docker** (abajo) o **sin
Docker**, con systemd, en Debian y Ubuntu (ver [Sin Docker](#sin-docker)). Necesitas **dos nombres de
dominio**: uno para los clientes (por ejemplo `ayuda.miempresa.com`) y otro para los
técnicos (`consola.miempresa.com`).

## Requisitos

- Linux (Debian/Ubuntu u otro) con Docker y el plugin `docker compose`.
- 1 vCPU y 1 GB de RAM alcanzan para empezar. El video pasa por el servidor: cuenta
  entre 100 y 500 KB/s por sesión.
- Los dos nombres de dominio apuntando al servidor (ver el modo elegido abajo).

## Instalación en una línea

Con Docker (baja la imagen ya armada) o sin Docker (Postgres, Caddy y systemd en
Debian/Ubuntu); el instalador pregunta los dominios y deja todo andando:

```bash
curl -fsSL https://github.com/VincentYadiel/open-connect/releases/latest/download/install.sh | sudo bash -s -- docker
curl -fsSL https://github.com/VincentYadiel/open-connect/releases/latest/download/install.sh | sudo bash -s -- linux
```

Sin `docker`/`linux`, pregunta. Comprueba el SHA-256 de lo que baja. Volver a correrlo
**actualiza** (misma configuración y secretos). Con Docker los archivos quedan en
`/opt/open-connect/docker` y los datos en `/opt/open-connect`.

Para instalar sin preguntas, pasa las variables del asistente, por ejemplo
`… | sudo env OC_MODE=direct OC_PUBLIC_HOST=ayuda.miempresa.com OC_CONSOLE_HOST=consola.miempresa.com OC_ACME_EMAIL=yo@miempresa.com bash -s -- docker`.

## Instalación desde el código (desarrollo)

```bash
git clone https://github.com/VincentYadiel/open-connect.git && cd open-connect
deploy/setup.sh
```

`setup.sh` pregunta el modo, los dominios y la carpeta de datos (por defecto
`/opt/open-connect`), genera los secretos, escribe `deploy/.env` y levanta todo con
`docker compose up -d --build`. Al final muestra el **código de instalación**.

Abre `https://consola.miempresa.com`: como todavía no hay administrador, la consola
muestra **Crear el administrador**. Escribe el código de instalación, tu usuario y
contraseña, escanea el código QR con tu app de autenticación (o escribe la clave) y
confirma con un código de 6 dígitos. El asistente se cierra para siempre en cuanto existe el primer administrador.

> El código de instalación nunca se escribe en los logs. Si lo perdiste, está en
> `secrets/setup_code` de la carpeta de datos.

### Usuarios de la consola

En **Usuarios** (solo administradores) se dan de alta los técnicos. Hay dos roles:

- **Técnico**: sesiones con código, conectarse, archivos, actualizar y revocar PCs,
  empresas e instaladores, auditoría.
- **Administrador**: todo lo anterior, más usuarios, marca y configuración.

Al crear un usuario, la consola muestra una **contraseña temporal** (una sola vez; vence
a las 72 h). Pásasela por un canal seguro. En su primer ingreso la persona deja vacío el
código, elige su contraseña y registra su segundo factor: una app de autenticación o una
**passkey** (Windows Hello, Touch ID o una llave de seguridad). **Restablecer acceso**
genera otra contraseña temporal, borra su app y sus passkeys y cierra sus sesiones.
**Desactivar** le corta el acceso enseguida (se puede reactivar).

Cada uno, en **Mi cuenta**, cambia su contraseña, su app de autenticación y sus passkeys.
Con una passkey se entra con «Entrar con passkey» (contraseña + passkey, sin código).

> Las passkeys quedan atadas al nombre de la consola (`CONSOLE_HOST`). Si cambias ese
> nombre, hay que registrarlas de nuevo (el TOTP sigue sirviendo).

Desde la línea de comandos (por ejemplo, si nadie puede entrar):

```bash
docker compose exec server /server admin create-operator --username ana --role admin
docker compose exec server /server admin set-role --username ana --role technician
docker compose exec server /server admin reset-totp --username ana
docker compose exec server /server admin reset-password --username ana
```

**Olvidaste la contraseña** (o perdiste el TOTP) **y no hay otro administrador que pueda
entrar**: `reset-password` hace lo mismo que «Restablecer» en Usuarios. Muestra una
contraseña temporal (vale 72 h), borra el segundo factor (TOTP y passkeys) y cierra las
sesiones; al entrar con ella, la consola pide una contraseña nueva y un TOTP nuevo. Queda en
la auditoría como `user_reset` hecho por `cli`. Solo lo puede correr quien ya es root en el
servidor. Corre los comandos `docker compose` en la carpeta de la instalación
(`/opt/open-connect/docker` si usaste el instalador de una línea).

Sin preguntas (por ejemplo, en un script):

```bash
OC_MODE=direct OC_PUBLIC_HOST=ayuda.miempresa.com OC_CONSOLE_HOST=consola.miempresa.com \
OC_ACME_EMAIL=yo@miempresa.com OC_DATA_DIR=/opt/open-connect OC_START=1 deploy/setup.sh </dev/null
```

### Instaladores por empresa

Para agregar varias PCs sin dar un código a cada una: en **Equipos**, «Instalador» junto a la empresa (o
**Instaladores** en su menú ⋯). Elige la validez y, si quieres, un límite de PCs; el mismo instalador sirve para
todas y cada una queda en esa empresa con su nombre de Windows.

- **Descargar**: el programa, para llevarlo en un pendrive o una carpeta compartida.
- **Copiar enlace**: una página para mandarle a alguien, que descarga e instala en su PC.
- **Copiar comando**: instala sin cuadros desde un PowerShell abierto como administrador, una directiva de grupo
  (script de inicio) o una herramienta de administración remota.

Quien tenga el instalador puede agregar PCs a esa empresa, pero no entrar a ninguna. Si se filtró, **Anular**: las PCs
ya instaladas siguen igual. Si una PC nueva se llama igual que otra que ya está, entra como «NOMBRE (2)».

### Marca propia

En **Marca** (solo administradores) cambias el **nombre del producto**, el **logo**, el **color
principal** y la **página de ayuda** (título, bienvenida, pie, color o imagen de fondo).

- El nombre aparece en la ayuda, la consola, el programa que descargan tus clientes
  (`SoporteAcme.exe`, `SoporteAcme-Instalador.exe`), el aviso «Soporte Acme se instaló
  correctamente», la barra del técnico, el ícono junto al reloj y Configuración › Aplicaciones.
- El logo (PNG o JPG; se guarda reducido) reemplaza las iniciales y es también el **ícono** del
  programa en las PCs (junto al reloj y en Aplicaciones).
- El color principal tiene que contrastar con texto blanco (botones); si es muy claro, la consola
  lo rechaza.
- Las PCs ya instaladas reciben el nombre y el ícono nuevos solas, al conectarse. Los nombres
  internos (servicio, carpetas, `OpenConnect.exe` en Archivos de programa) no cambian.
- Con marca propia se muestra un crédito pequeño «con tecnología de Open Connect»; se puede quitar.

> Las PCs con un agente anterior a la 0.10.0 conservan «Open Connect» hasta que las actualices
> desde **Equipos › Actualizar**.

### Avisos

En **Avisos** (solo administradores) agregas uno o más **webhooks** que reciben avisos de
seguridad: inicio de sesión nuevo (un usuario entra con un navegador o desde una red que no
había usado), equipo inscrito, revocado o PC eliminada, y cambios de usuarios. El mensaje sale
con el formato de **Slack**, **Microsoft Teams** (flujo de trabajo «Publicar en un canal cuando
se recibe una solicitud de webhook»), **Discord** o **JSON genérico**. «Probar» manda un aviso
de prueba; la tabla muestra el último envío o error.

Cada usuario puede cargar además **su propio webhook** en **Mi cuenta › Mis avisos**: ahí le
llegan sus inicios de sesión nuevos.

> Solo se aceptan direcciones `https://` de Internet. Para un destino en tu red local
> (por ejemplo n8n), pon `WEBHOOK_ALLOW_PRIVATE=1` en `deploy/.env`.

## Modos (cómo llega Internet al servidor)

| Modo | DNS | Certificado | Puertos abiertos | IP real del cliente |
|---|---|---|---|---|
| `direct` | Registros **A** en tu proveedor (Namecheap, Bluehost, GoDaddy…) hacia la IP del servidor | Let's Encrypt automático | 80 y 443 | la de la conexión |
| `cloudflare` | Registros **A** en Cloudflare con la **nube naranja** | Certificado de origen de Cloudflare, modo SSL «Full (strict)» | 80 y 443, y Caddy **corta todo lo que no venga de Cloudflare** | `CF-Connecting-IP`, solo desde los rangos de Cloudflare |
| `tunnel` | Cloudflare Tunnel (`cloudflared` aparte) | interno; en el túnel, «No TLS Verify» | **ninguno** (Caddy escucha en 127.0.0.1) | `CF-Connecting-IP` |

### `direct` (DNS normal)

1. En el panel de tu proveedor de DNS crea dos registros **A**: `ayuda` y `consola`
   (o los nombres que quieras) con la IP pública del servidor.
2. Abre los puertos 80 y 443 en el firewall del servidor y del proveedor del VPS.
3. Los certificados salen solos en el primer acceso (puede tardar unos segundos).

### `cloudflare` (nube naranja)

1. En Cloudflare › DNS crea dos registros **A** hacia la IP del servidor, con el proxy
   activado (nube naranja).
2. SSL/TLS › Overview: modo **Full (strict)**.
3. SSL/TLS › Origin Server › Create Certificate, para los dos nombres. Guarda el
   certificado y la clave en `<carpeta de datos>/cloudflare/origin.pem` y `origin.key`.
4. Abre 80 y 443. Caddy rechaza cualquier conexión que no venga de Cloudflare.

### `tunnel` (Cloudflare Tunnel)

1. Instala `cloudflared` en el servidor y crea un túnel en Cloudflare Zero Trust.
2. Publica los dos nombres hacia `https://127.0.0.1:443`, con **No TLS Verify**
   activado en las opciones TLS de cada ruta.
3. No hace falta abrir puertos.

## Proteger la consola

Quien entre a la consola controla todas las PCs instaladas. Además de contraseña +
segundo factor (TOTP o passkey), elige al menos una de estas opciones:

- **Lista de redes permitidas**: en la consola, **Seguridad › Redes que pueden abrir la
  consola** (solo administradores; no deja guardar una lista que excluya tu red actual), o
  `CONSOLE_ALLOWED_CIDRS=203.0.113.10/32,10.0.0.0/8` en `deploy/.env` (o al responder
  `setup.sh`). Si están las dos, la IP tiene que estar en ambas. Desde otras redes, la
  consola responde 403; la página de ayuda sigue abierta para los clientes. Si alguien
  queda afuera: `docker compose exec server /server admin clear-console-networks` (sin
  Docker: `sudo open-connect-admin clear-console-networks`) vacía la lista del panel.
- **Cloudflare Access** (modos `cloudflare` y `tunnel`): una aplicación de Access para
  el nombre de la consola, con tu correo o tu proveedor de identidad.
- **Solo por VPN** (WireGuard, Tailscale): no publiques el nombre de la consola en el
  DNS público y deja `CONSOLE_ALLOWED_CIDRS` con la red de la VPN.

Además, la sesión de la consola se cierra tras **10 minutos sin actividad** (se cambia en
**Seguridad**; avisa un minuto antes). También: SSH solo con llave, firewall que deje pasar solo 80/443 (o nada, con `tunnel`)
y respaldos de la carpeta de datos.

## Actualizaciones del agente

El servidor firma el agente con su propia clave (`secrets/update_signing_key`) y le
manda la clave pública al instalarse. Desde la consola, **Equipos › Actualizar** instala
la versión nueva en las PCs; el agente solo acepta binarios con firma válida de *ese*
servidor y de una versión mayor.

> **Respaldar `secrets/`**. Si se pierde `update_signing_key`, las PCs instaladas ya no
> aceptan actualizaciones (hay que reinstalarlas con un código). Si se pierde
> `totp_enc_key`, los administradores tienen que volver a configurar su TOTP.

## App de Android

La página de ayuda abierta en un teléfono Android ofrece la app (`/android/app.apk`). El
servidor la arma a partir de `OpenConnect.apk` (junto al agente) con el nombre y el logo de
**Marca**, y la firma con su propia clave: se crea la primera vez y se guarda **en la base**,
cifrada con `totp_enc_key`. Android solo deja actualizar la app con la misma firma: si se
pierde la base o `totp_enc_key`, los teléfonos tienen que desinstalar la app y volver a
bajarla. Compilar la app (para desarrollar): `android/build-android.sh`.

## App de Mac

> Cómo atender una Mac paso a paso, los permisos y los problemas comunes: **[mac.md](mac.md)**. Desde la 0.19.0.

La página de ayuda abierta en una Mac (o con `/?p=mac`) entrega `OpenConnect-mac.zip` (junto al agente) con el
nombre de **Marca** y los datos de conexión adentro. Viene en la imagen y en el paquete de Linux. Compilarla (para
desarrollar) solo se puede en una Mac: `agent/build-macos.sh`; con la imagen compilada en tu servidor, copia antes el
resultado a `agent/dist/`. Si falta, la página avisa que el programa no está disponible y el código no se gasta.

- Sirve para Intel y Apple Silicon, con macOS 12.3 o posterior.
- No está notarizada por Apple: la primera vez el cliente tiene que autorizarla en Ajustes del Sistema › Privacidad y
  seguridad › **Abrir igualmente**. Si la compilas con un certificado Developer ID y la notarizas, ese paso desaparece
  (el servidor agrega los datos sin romper la firma).
- macOS pide dos permisos: grabar la pantalla y controlar la Mac (Accesibilidad; en macOS 27.3, «Anular la protección
  del sistema y de las apps»). Solo los puede dar el usuario de esa Mac.

## Cambiar de dominio

Los dominios se pueden cambiar sin reinstalar las PCs:

1. Apunta el **nombre nuevo** al servidor (DNS o túnel) **sin quitar el viejo**.
2. Vuelve a correr el instalador con los nombres nuevos: `deploy/setup.sh` (Docker) o
   `sudo OC_RECONFIGURE=1 ./install.sh` (sin Docker). El nombre viejo de la ayuda queda
   como alias (`PUBLIC_HOST_ALIASES`): el servidor y Caddy lo siguen aceptando.
3. Cada PC instalada que se conecta por el nombre viejo recibe el nuevo, **prueba
   conectarse ahí** y, si ese servidor la reconoce, lo guarda (agente 0.11.0 o mayor; las
   más viejas, actualízalas primero). En **Equipos** se ve cuántas faltan.
4. Cuando no quede ninguna, quita el nombre viejo: `OC_DROP_ALIASES=1 deploy/setup.sh`
   (o `sudo OC_DROP_ALIASES=1 ./install.sh`) y después el registro DNS o la ruta del túnel.

Si cambia el nombre de la **consola**, las passkeys hay que registrarlas de nuevo (el TOTP
sigue sirviendo).

## Actualizar el servidor

Se actualiza por el mismo camino por el que se instaló. Ninguno toca la configuración ni
los secretos, y las migraciones de la base corren solas al arrancar.

**1. Respaldo de la base** (las migraciones no se deshacen solas). Con Docker, desde la
carpeta del compose (`/opt/open-connect/docker` si se instaló en una línea):

```bash
cd /opt/open-connect/docker
docker compose exec -T postgres pg_dump -U soporte soporte > /root/respaldo-$(date +%F).sql
tail -3 /root/respaldo-*.sql    # debe terminar con «dump complete» (y \unrestrict)
```

Sin Docker: `sudo -u postgres pg_dump open_connect > /root/respaldo-$(date +%F).sql`.

**2. Actualizar**, según cómo se instaló:

- **En una línea**: vuelve a correr el instalador. Si encuentra una instalación, no
  pregunta nada: cambia la imagen (`OC_IMAGE` en `.env`), la baja y reinicia.

  ```bash
  curl -fsSL https://github.com/VincentYadiel/open-connect/releases/latest/download/install.sh | sudo bash -s -- docker
  ```

  Si se instaló sin Docker, el mismo comando terminado en `linux`. Para una versión concreta, cambia
  `latest/download` por `download/v0.19.0`.
- **Desde el código**: `git pull` y `cd deploy && docker compose up -d --build`.
- **Sin Docker, con el paquete**: descomprime el paquete nuevo y corre `sudo ./install.sh` (ver
  [Sin Docker](#sin-docker)).

Al reiniciar se cortan las sesiones abiertas; las PCs se reconectan solas.

**3. Comprobar**:

```bash
docker compose ps    # el servidor con la imagen nueva y «healthy»
docker compose exec -T postgres psql -U soporte -d soporte -Atc "select max(version_id) from goose_db_version"
```

Sin Docker: `systemctl status open-connect` y `journalctl -u open-connect`.

**4. Actualizar las PCs**: la imagen trae el agente de su versión. Recarga la consola y
usa **Equipos › Actualizar** en cada PC. Las apps de Mac y Android no se actualizan desde ahí: la página de ayuda
entrega la nueva en la próxima descarga.

**Volver atrás**: pon la versión anterior en `OC_IMAGE` (en `.env`) y restaura el respaldo:

```bash
docker compose stop server
docker compose exec -T postgres psql -U soporte -d postgres -c "DROP DATABASE soporte" -c "CREATE DATABASE soporte OWNER soporte"
docker compose exec -T postgres psql -U soporte -d soporte < /root/respaldo-AAAA-MM-DD.sql
docker compose up -d
```

## Sin Docker

Para Debian 12/13 y Ubuntu 22.04/24.04 (amd64) con systemd. El paquete
`open-connect-<versión>-linux-amd64.tar.gz` trae el servidor, el agente de Windows,
`install.sh`, la unidad systemd y los Caddyfile (lo arma `deploy/scripts/build-release.sh`).

```bash
tar xzf open-connect-*-linux-amd64.tar.gz && cd open-connect-*/
sudo ./install.sh
```

Hace las mismas preguntas que `setup.sh` (modo, dominios, correo, redes de la consola) y:

- instala **Postgres** (del sistema) y **Caddy** (de su repositorio oficial) y crea la base
  `open_connect`, que solo escucha en 127.0.0.1;
- genera los secretos en `/etc/open-connect/secrets` (solo root y el usuario del servicio);
- instala el servidor en `/usr/local/lib/open-connect`, el servicio `open-connect` (usuario
  de sistema `open-connect`, solo en 127.0.0.1:8080, sistema de archivos de solo lectura,
  sin capacidades) y escribe `/etc/caddy/Caddyfile` (guarda una copia del anterior);
- al final muestra los pasos de DNS y el **código de instalación** para crear el administrador.

Sin preguntas: `sudo OC_MODE=direct OC_PUBLIC_HOST=… OC_CONSOLE_HOST=… OC_ACME_EMAIL=… ./install.sh </dev/null`.

**Actualizar**: descomprime el paquete nuevo y vuelve a correr `sudo ./install.sh`. Conserva
la configuración (`/etc/open-connect/open-connect.env`) y los secretos, reemplaza el servidor
y el agente y reinicia (las migraciones corren solas). `OC_RECONFIGURE=1` vuelve a preguntar.

**Administración**: `sudo open-connect-admin create-operator --username ana --role admin`
(también `reset-password`, `reset-totp`, `set-role`, `set-name`). Registros: `journalctl -u open-connect`.

**Respaldos**: `/etc/open-connect/secrets` y la base
(`sudo -u postgres pg_dump open_connect > respaldo.sql`).

## Respaldos

En la consola, **Respaldos** (administradores): destino, hora del respaldo diario, cuántos se
guardan y la **contraseña** con la que se cifran. Cada respaldo (`openconnect-AAAAMMDD-HHMMSS.ocbak`)
lleva la base entera y las claves del servidor (`pepper`, `totp_enc_key`, `update_signing_key`):
con él y su contraseña se rearma el servidor. **Guarda la contraseña fuera del servidor.**

- **Destinos**: la carpeta del servidor (`BACKUP_DIR`: `<datos>/backups` con Docker,
  `/var/lib/open-connect/backups` sin Docker), una carpeta de red (SMB: Windows o Samba), FTP o FTPS,
  SFTP (la primera vez «Probar conexión» muestra la huella del servidor para confirmarla) y S3 o
  compatible (Amazon, Backblaze B2, Wasabi, MinIO; con MinIO marca «bucket en la ruta»). Conviene
  que no sea solo la carpeta del servidor: si se pierde el servidor, se pierden con él.
- Si un respaldo falla, avisa a los webhooks de **Avisos** y la página muestra el error.
- Los respaldos hechos antes de la 0.16.0 con `pg_dump` siguen sirviendo (`psql < respaldo.sql`).

### Restaurar

- **Desde la consola** (mismo servidor: por ejemplo, para volver a ayer): elige uno de la lista o sube
  el archivo, escribe su contraseña y confirma. El servidor reemplaza la base y se reinicia solo.
  Respaldos de otro servidor (otras claves) se rechazan: usa el comando.
- **Con el comando** (también para pasar a un servidor nuevo): instala Open Connect en el servidor
  nuevo y después, con el servidor detenido:

```bash
# Docker (desde la carpeta del compose; <datos> = SOPORTE_DATA_DIR de .env)
docker compose stop server
docker compose run --rm --no-deps --user 0 -v /ruta/openconnect-….ocbak:/r.ocbak:ro \
  -v <datos>/secrets:/restore-secrets server admin restore --file /r.ocbak --secrets-dir /restore-secrets
docker compose up -d --force-recreate server

# Sin Docker
sudo systemctl stop open-connect
sudo open-connect-admin restore --file /ruta/openconnect-….ocbak --secrets-dir /etc/open-connect/secrets
sudo systemctl start open-connect
```

Pide la contraseña del respaldo (o `OC_BACKUP_PASSWORD`). Restaura la base (también de una versión
anterior: después aplica las migraciones) y, con `--secrets-dir`, deja las claves del respaldo, así
siguen sirviendo los TOTP, los avisos, la app de Android y las actualizaciones de las PCs. Si el
dominio es el mismo, las PCs se reconectan solas.

Un respaldo a mano: `docker compose exec server /server admin backup --out /backups/openconnect-AAAAMMDD-HHMMSS-manual.ocbak`
(sin Docker: `sudo open-connect-admin backup --out /ruta/archivo.ocbak`).
