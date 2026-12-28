# Protocolo WebSocket (agente ↔ servidor ↔ consola)

El servidor es un relay que **valida todo** lo que pasa: esquema estricto, tamaños máximos y compuerta de consentimiento (nada de video, entrada ni archivos antes de `consented`).

## Frames binarios: canales

El primer byte indica el canal:

| Byte | Canal | Sentido | Contenido después del byte |
|---|---|---|---|
| `0x01` | Video | agente → consola | Un cuadro JPEG. El servidor guarda solo el último cuadro. |
| `0x02` | Archivo | ambos | `u32 LE id` · `u64 LE offset` · datos (hasta 256 KiB). Nunca se descarta. |

## Mensajes de texto (JSON)

### Sesión (etapa 1)

- Agente → servidor: `consent{granted}`, `screen{width,height}`, `end{reason}`.
- Consola → servidor: `input{kind,…}`, `end`.
- Servidor → ambos: `state{state,console?,agent?,operator?}`, `ended{reason}`; a la consola, `screen`.

### Archivos (etapa 2, parte B)

`req` identifica una petición de listado; `id` identifica una transferencia (u32 elegido por la consola, único por sesión). Las rutas son de Windows, absolutas (`C:\Users\ana\Desktop`). La ruta vacía `""` significa "raíz": las unidades y las carpetas conocidas del usuario.

**Consola → agente**

| Tipo | Campos | Qué hace |
|---|---|---|
| `fs_list` | `req`, `path` | Listar una carpeta. |
| `fs_download` | `id`, `path`, `offset` | Enviar un archivo desde `offset` (reanudación). Si `path` es una carpeta, se envía como `.zip` (sin reanudación). |
| `fs_upload` | `id`, `dir`, `name`, `size`, `overwrite` | Preparar la recepción de un archivo en `dir`. |
| `fs_upload_done` | `id`, `sha256` | Ya se enviaron todos los bytes; `sha256` es el del archivo completo. |
| `fs_cancel` | `id` | Cancelar una transferencia en cualquier sentido. |
| `fs_ack` | `id`, `offset` | Control de flujo de una descarga: bytes ya escritos en disco. |

**Agente → consola**

| Tipo | Campos | Qué significa |
|---|---|---|
| `fs_list_result` | `req`, `path`, `entries[{name,dir,size,mtime,path?}]`, `error?` | Contenido de la carpeta (hasta 20 000 entradas). En la raíz (`path` vacío) cada entrada es una unidad o carpeta conocida: `name` es una etiqueta (`C:`, `Escritorio`) y `path` la ruta absoluta. Fuera de la raíz, `path` no se envía y `name` es un nombre de archivo válido. |
| `fs_download_start` | `id`, `name`, `size`, `offset`, `zip` | Empieza el envío. En un `.zip`, `size` es -1 (desconocido). |
| `fs_download_done` | `id`, `sha256` | Terminó; hash del archivo completo. |
| `fs_upload_ready` | `id`, `offset` | Listo para recibir desde `offset`. Si hay una subida parcial previa del mismo archivo, `offset` > 0 y la consola reanuda desde ahí. |
| `fs_upload_result` | `id`, `ok`, `path?`, `error?` | Resultado final de una subida (hash verificado y archivo renombrado). |
| `fs_error` | `id`, `error`, `code?` | Falla de una transferencia. `code: "exists"` = el destino ya existe y `overwrite` era falso. |
| `fs_ack` | `id`, `offset` | Control de flujo de una subida: bytes ya escritos. |

### Control de flujo

Quien envía datos no deja más de **4 MiB** sin confirmar (`offset` enviado − último `fs_ack`). El receptor confirma al menos cada 1 MiB. Así la memoria del servidor queda acotada y el video no se ahoga. Si un lado excede la ventana, el servidor corta la sesión (`slow_peer`).

### Reanudación

- **Descarga**: si se corta, la consola vuelve a pedir `fs_download` con el `offset` que ya escribió.
- **Subida**: el agente guarda los datos en `<nombre>.hqpart`. Al volver a pedir la misma subida (misma carpeta, nombre y tamaño), responde `fs_upload_ready` con el `offset` que tiene. Al terminar calcula el SHA-256 del archivo entero, lo compara con el de la consola y solo entonces lo renombra.

### Auditoría

El servidor registra `file_download` y `file_upload` al empezar (ruta, nombre, tamaño) y `file_transfer_done` o `file_transfer_failed` al terminar (con el SHA-256 o el error). **Nunca guarda el contenido.** Los listados de carpetas no se auditan.

### Varias pantallas

El agente manda la lista al empezar (después del consentimiento), cuando una consola se conecta y cuando cambia (enchufar o desenchufar un monitor; se revisa cada 3 s). La sesión empieza en la principal (decisión del usuario, 2026-11-29).

| Sentido | Mensaje | Qué hace |
|---|---|---|
| agente → consola | `screens{screens:[{x,y,width,height,primary}], selected}` | Pantallas en píxeles del escritorio de Windows (x, y pueden ser negativos), de izquierda a derecha, hasta 16, una sola principal. `selected` es la que se muestra; `-1` = todas juntas. |
| consola → agente | `select_screen{index}` | Mostrar la pantalla `index` (o `-1`, todas). El agente responde con `screen{width,height}` del tamaño nuevo y otra vez `screens`. |

Las coordenadas de entrada siguen siendo 0..1, ahora sobre lo que se muestra: el agente las lleva al escritorio virtual (`MOUSEEVENTF_VIRTUALDESK`). Una pantalla se captura con DXGI sobre su salida de video (GDI si falla o está girada); «todas», con GDI del escritorio virtual.

### Portapapeles

Solo texto, en ambos sentidos, después del consentimiento (decisión del usuario, 2026-11-29).

| Sentido | Mensaje | Qué hace |
|---|---|---|
| consola → agente | `clipboard_sync{enabled}` | Enciende o apaga el envío de lo que copia el usuario del equipo. El agente empieza apagado y vuelve a apagarlo cuando la consola se va (`state` con `console:false`); la consola lo manda al conectarse y con el botón «Portapapeles» del visor. |
| consola → agente | `clipboard{text}` | Lo que pega el técnico. La consola deja que el navegador dispare `paste` con Ctrl+V, manda el texto y **después** la V; el agente lo pone en el portapapeles y confirma antes de aplicar la tecla. |
| agente → consola | `clipboard{text}` | Lo que copió el usuario, si la sincronización está encendida y hay consola. Lo que había antes de la sesión y lo que puso el técnico no se envían. |

Límites: hasta 64 KiB de texto UTF-8 sin NUL (200 KiB el mensaje JSON) y una ráfaga máxima de 20 mensajes cada 10 s por sentido; lo que pase se descarta. Windows usa CRLF y el navegador LF: el agente convierte.

Auditoría: `clipboard_to_device` y `clipboard_from_device` con `bytes` (tamaño). **Nunca el contenido**: ni en la auditoría ni en los registros del agente.

## Acceso desatendido (etapa 2, parte C)

### Instalador e inscripción

**Un solo programa (desde 2026-11-28):** al canjear un código, el overlay lleva `ticket` **y** `enroll` (token por la empresa del cliente de la sesión, o sin empresa). El programa, si el servicio no está instalado (o es de otra versión), se relanza con UAC (`--install`) para instalarse, muestra «Open Connect se instaló correctamente» y **termina**: el token de inscripción recuerda la sesión del código (`enrollment_tokens.session_id`), al inscribirse la sesión pasa a ser del equipo y, en cuanto el servicio se conecta (`Ready`, justo después de `ok`), el servidor gasta el ticket y le manda `connect` para esa sesión (`device_connect` con `via: code`). Así la atiende el auxiliar como SYSTEM (pantalla de bloqueo, UAC). Si ya estaba instalada esta versión, el programa atiende la sesión él mismo, sin ventana de permiso (como usuario: para bloqueo y UAC, usar **Conectar**). Si el cliente rechaza el UAC, la sesión sigue como antes, con la ventana de permiso. La consola ya no tiene botón de instalador; los endpoints siguen para pruebas.

**Instaladores por empresa** (0.18.0, tabla `company_installers`): el token sirve para muchas PCs, con vencimiento y límite
opcionales. La consola los maneja en `GET|POST /api/companies/{id}/installers` (`{"days","max_uses"}`, 0 = sin vencimiento /
sin límite), `DELETE /api/installers/{id}` (anular) y `GET /api/installers/{id}/file`. El enlace es
`https://ayuda…/instalar#<token>`: el token va en el fragmento, que el navegador no manda; la página lo pone en
`POST /api/public/installer` (formulario `token`), que responde el `.exe` con el overlay `enroll`. Se guarda el SHA-256 del
token y el token cifrado con `TOTP_ENC_KEY` (para volver a mostrar el enlace). Sin cuadros: `OpenConnect.exe --install`
como administrador; sale con 0, 1 (falló) o 4 (el instalador ya no sirve).
Al inscribirse con uno de estos, el nombre de Windows **no** alcanza para reemplazar a una PC: si ya hay una con ese nombre y
un equipo vigente, entra como «NOMBRE (2)». La misma máquina lo prueba con `prev_device` (su id anterior) y `prev_sig`
(Ed25519 con su clave anterior sobre `OpenConnect-device-reinstall-v1\n<token>\n<public_key nueva>`): conserva su PC y no
gasta el límite. Los tokens de un solo uso ignoran esos dos campos.

1. La consola pide `POST /api/installer {"company"}` (por empresa: el equipo se inscribe en la PC con su propio hostname, que se crea si no existe; reinstalar en la misma PC revoca la inscripción anterior, `device_replaced`) o `POST /api/clients/{id}/installer` (en una PC ya creada), y recibe `OpenConnect-Instalador.exe`: el mismo agente con un overlay que lleva `{"v":1,"server":"https://ayuda…","enroll":"<token>"}` (en lugar de `ticket`). El token es de un solo uso y vence en 24 h (`ENROLL_TTL`); el servidor guarda solo su SHA-256.
2. En el equipo, el instalador pide UAC (es el consentimiento; no hay más cuadros, solo se avisa si falla), copia el programa sin overlay a `Program Files\Open Connect\OpenConnect.exe` y prepara `ProgramData\Open Connect\` con permisos solo para SYSTEM y Administradores.
3. Genera una clave Ed25519 nueva e inscribe el equipo:
   `POST /api/device/enroll {"token","public_key"(base64url, 32 bytes),"hostname","username","version"}` → `201 {"device_id"}`. Guarda `device.json` (`server`, `device_id`) y `device.key` (semilla de 32 bytes).
4. Registra el servicio `OpenConnect` (automático, LocalSystem, se reinicia si se cae) y la entrada en Aplicaciones (`--uninstall`).

### Presencia: `GET /ws/device`

Conexión permanente del servicio. La autenticación va dentro del WebSocket:

| Sentido | Mensaje |
|---|---|
| servidor → equipo | `{"type":"challenge","nonce":"<base64url 32 bytes>"}` |
| equipo → servidor | `{"type":"auth","device_id","sig","user","version"}`; `sig` = Ed25519 sobre `"OpenConnect-device-auth-v1\n" + host público + "\n" + nonce` |
| servidor → equipo | `{"type":"ok"}`, o cierre 1008 si falla (cuenta en el límite por IP) |
| equipo → servidor | `{"type":"status","user","version"}` cuando cambia el usuario con sesión |
| servidor → equipo | `{"type":"connect","session_id","ws_url","ws_token","operator"}` |
| equipo → servidor | `{"type":"connect_failed","session_id","reason":"no_user"\|"launch_failed"}` |
| servidor → equipo | `{"type":"update","version","sha256","sig","url","token"}`: actualizar (ver abajo) |
| equipo → servidor | `{"type":"update_failed","reason":"rejected"|"download"|"install"}`: la actualización no se instaló (auditoría `device_update_failed`) |
| servidor → equipo | `{"type":"sas"}`: Ctrl+Alt+Supr; la consola lo pide con `POST /api/sessions/{id}/sas` (solo sesiones de equipos instalados y en curso; auditoría `device_sas`) |
| equipo → servidor | `{"type":"uninstall"}`: el desinstalador avisa; el servidor revoca el equipo, corta su sesión y cierra |
| servidor → equipo | `{"type":"processes","req"}` / `{"type":"kill","req","pid","started"}`: procesos (ver «Procesos»; agente 0.15.0+) |
| servidor → equipo | `{"type":"terminal","id","ws_url","ws_token","shell","operator"}`: abrir una terminal (ver «Terminal remota»; agente 0.15.0+) |
| equipo → servidor | `{"type":"processes_result","req",…}` / `{"type":"kill_result","req",…}`: la respuesta, con el mismo `req` |

- Hasta autenticarse, cada mensaje del equipo puede tener 4 KiB; después, las respuestas a pedidos hasta 2 MiB
  (la lista de procesos) y el resto sigue en 4 KiB.
- Una sola conexión por equipo: la nueva cierra la vieja. El servidor manda ping cada 30 s; el equipo reconecta con espera de 2 a 60 s.
- Un equipo revocado ya no pasa la autenticación.
- Si la presencia se cae (servicio detenido, desinstalado o sin red), el servidor termina la sesión de control en curso con `device_offline`: no se puede seguir ni retomar sin el servicio en línea.

### Conectar

1. La consola pide `POST /api/devices/{id}/connect`. Exige que el equipo esté en línea. Si ya hay una sesión conectada con ese equipo, se retoma; si no, el servidor crea una sesión en estado `redeemed` (sin código, con `device_id`) y un token WS de un solo uso (60 s).
2. El servicio valida la orden (`ws_url` del mismo servidor y con TLS) y lanza `OpenConnect.exe --helper` en la sesión del usuario de la consola, con la orden por su entrada estándar.
3. El auxiliar se conecta a `/ws/agent` como cualquier agente y manda `consent` sin mostrar ventana; la auditoría lo registra como `consent_granted` con `"via":"install"`. Mientras dura, se ve el ícono de Open Connect junto al reloj.
4. El servicio lanza el auxiliar **siempre como SYSTEM** en la sesión de la consola (con el entorno del usuario conectado, si hay). Así también funciona sin nadie en Windows (recién reiniciado), con la PC bloqueada y con avisos de UAC. El auxiliar sigue el escritorio de entrada (Winlogon ↔ Default) en sus hilos de captura y de entrada, así el técnico ve la pantalla de inicio de sesión y puede escribir la contraseña. Solo si no hay ninguna sesión de consola responde `connect_failed` (`device_no_user`).

### Marca propia

- Overlay: `"brand"` con el nombre del producto. Solo se agrega si el agente publicado es **0.10.0 o mayor**
  (los anteriores rechazan campos desconocidos). El programa del código lo usa en sus avisos; al instalarse lo
  guarda en `brand.json` de la carpeta de datos y en la entrada de Aplicaciones.
- Presencia, servidor → equipo, justo después de `ok` y cada vez que cambia el nombre o el logo:
  `{"type":"brand","name":"Soporte Acme","icon_sha256":"<hex o vacío>"}`. Los agentes viejos lo ignoran.
- Si el hash cambió, el servicio baja `GET /api/device/brand-icon?v=<hash>` (mismo servidor, TLS, sin
  redirecciones, hasta 1 MB), comprueba que sea un `.ico` con ese SHA-256 y lo guarda como `brand.ico`;
  luego actualiza Aplicaciones (`DisplayName`, `Publisher`, `DisplayIcon`). Hash vacío = ícono de Open Connect.
- El proceso auxiliar (SYSTEM) lee `brand.json` y `brand.ico` para la barra, el ícono junto al reloj y los avisos.

### Mudanza de dominio

- El servidor acepta el nombre actual de la ayuda y los viejos de `PUBLIC_HOST_ALIASES`. La firma de la
  presencia cubre el nombre por el que se conectó el equipo.
- Si se conectó por uno viejo, después de `brand` recibe `{"type":"move","server":"https://nuevo"}`; las
  órdenes de conectar y actualizar siguen usando el nombre por el que está conectado.
- El agente (0.11.0+) valida la dirección, **se autentica en el nombre nuevo** y solo si ese servidor
  reconoce su clave lo guarda en `device.json` y se reconecta. Si no, lo rechaza y sigue donde estaba.
- `devices.last_host` guarda el último nombre usado; la consola marca los equipos «mudándose».
  Auditoría: `device_moved` (`from`, `to`) cuando llega por el nombre nuevo.

### Actualización desde la consola

1. El server firma el agente publicado con su clave (`UPDATE_SIGNING_KEY`) y la versión de `OpenConnect.exe.version` (la imagen Docker trae los dos; `publish-agent.sh` los deja en `/agent-custom`). Manifiesto: `{"version","sha256","sig"}`, `sig` = Ed25519 sobre `"OpenConnect-update-v1\n" + versión + "\n" + sha256 en hex`. Sin clave de firma se usa un `OpenConnect.exe.json` firmado aparte. La clave pública viaja en el overlay de instalación (`"update_key"`, hex) y el agente la guarda en `device.json`.
2. La consola muestra la versión publicada (`GET /api/agent/latest`) y un botón **Actualizar** en los equipos en línea con otra versión: `POST /api/devices/{id}/update` → `{"type":"update",...}` por la presencia, con un permiso de descarga de un solo uso (10 min, en memoria). **Una a la vez por equipo**: mientras está en curso (hasta que el equipo reporta la versión nueva, avisa `update_failed` o pasan 3 min) otra orden responde 409 y la consola muestra «actualizando…» sin botón. El agente además ignora una segunda orden en el mismo proceso.
3. El servicio comprueba **la firma con su clave pública y que la versión sea mayor que la suya**, descarga `GET /api/device/agent` (permiso en `Authorization: Bearer`, nunca en la URL) del mismo servidor y comprueba el SHA-256.
4. Renombra el `.exe` en uso a `.old`, pone el nuevo en su lugar, actualiza `DisplayVersion` y termina; el administrador de servicios lo vuelve a arrancar a los 5 s con la versión nueva, que borra el `.old` y reporta su versión por la presencia.

### Procesos

Los responde el **servicio** (SYSTEM) por la presencia, sin sesión de pantalla y sin que el cliente vea nada.
Agente 0.15.0 o mayor: con uno anterior el servidor responde 409 sin preguntarle al equipo.

| Ruta | Quién | Qué hace |
|---|---|---|
| `GET /api/devices/{id}/processes` | cualquier técnico | Pide la lista. No se audita (como los listados de carpetas). |
| `POST /api/devices/{id}/processes/kill {"pid","started"}` | administradores | Termina un proceso. Se audita siempre. |

Por la presencia, cada pedido lleva un `req` (número del servidor) y la respuesta lo repite; la que llega tarde
(pasados 15 s) se descarta. Un pedido a la vez por equipo.

- `processes` → `processes_result{req, processes:[{pid, ppid, name, path?, user?, session, memory, cpu, started}],
  summary:{cpu, mem_used, mem_total, cpus}}`, o `{req, error}`. `memory` en bytes (conjunto de trabajo privado,
  como el Administrador de tareas); `cpu` en % del total del equipo, medido en 0,5 s; `started` en ms Unix
  (0 si no se sabe); `session` es la sesión de Windows (0 = servicios, -1 si no se sabe). En Windows la lista
  sale de `NtQuerySystemInformation` (incluye los procesos protegidos); ruta y usuario, de abrir cada proceso con
  el permiso mínimo (vacíos si Windows no deja).
- `kill{req, pid, started}` → `kill_result{req, ok, reason?, name?, path?}`. `started` es el de la lista: si el
  PID ya es de otro proceso, `not_found`. `reason`: `not_found`, `denied` (Windows no deja, o es el propio
  servicio), `critical` (proceso crítico de Windows: terminarlo apaga el equipo; también PID 0 y 4) o `failed`.

El servidor valida todo antes de mostrarlo: JSON estricto, hasta 4096 procesos, nombre ≤ 260 bytes, ruta ≤ 1024,
usuario ≤ 256, sin caracteres de control, CPU entre 0 y 100. Si algo no cumple, responde 422 y no muestra nada.

### Inventario y servicios

Agente 0.16.0 o mayor, por la presencia con `req` (como Procesos). El agente los atiende en tareas aparte y
responde por un canal: así sigue contestando los pings mientras reinicia un servicio.

| Pedido | Respuesta | Ruta de la consola |
|---|---|---|
| `inventory` | `inventory_result{inventory:{os, os_version, os_build, model, cpu, cores, ram, disks:[{drive,total,free}], antivirus:[{name,enabled,up_to_date}], boot, local_ip}}` | `POST /api/devices/{id}/inventory` (pide, guarda en `devices.inventory` y devuelve el equipo) |
| `services` | `services_result{services:[{name, display, state, start, pid}]}` | `GET /api/devices/{id}/services` |
| `service{name, action}` | `service_result{ok, state?, reason?}` | `POST /api/devices/{id}/services {"name","action"}` |

- `state`: `running`, `stopped`, `starting`, `stopping`, `paused`, `other`; `start`: `auto`, `delayed`, `manual`,
  `disabled`, `other`; `action`: `start`, `stop`, `restart`; `reason`: `not_found`, `denied`, `protected` (el servicio
  de Open Connect: no se detiene ni se reinicia), `dependents`, `disabled`, `timeout` (30 s por paso), `failed`.
- El inventario se pide solo al conectarse el equipo si el último tiene más de 12 h. La IP pública es `devices.last_ip`
  (la que ve el servidor). El antivirus sale de `root/SecurityCenter2` (PowerShell, hasta 20 s; no existe en Windows
  Server). El servidor valida todo (JSON estricto, largos, IP local válida, libre ≤ total) antes de guardarlo.
- Auditoría: `service_action` (`service`, `action`, `state`) y `service_action_failed` (con `reason`). El inventario
  no se audita.

### Respaldos

Rutas de la consola, **solo administradores**: `GET|PUT /api/backups/settings` (las contraseñas no vuelven;
vacías = sin cambios), `POST /api/backups/test` (409 con `fingerprint` si hay que confirmar la clave SFTP),
`POST /api/backups/run`, `GET /api/backups`, `GET /api/backups/file/{name}` y `POST /api/backups/restore`
(JSON `{name, password}` o multipart con `file` y `password`; responde y el servidor sale con código 3 para que
Docker o systemd lo vuelvan a arrancar).

Formato `.ocbak`: `OCBAK1\n`, cabecera JSON (sal y parámetros de argon2id, tamaño de bloque) y bloques de hasta
1 MiB cifrados con AES-256-GCM (nonce = número de bloque; datos asociados = cabecera + «es el último»). Adentro, un
tar con `manifest.json` (versión del esquema, tablas en orden de carga), `secrets.json` y `db/<tabla>` (COPY
binario, ordenado por la clave primaria, en una transacción de solo lectura). Restaurar: borra las tablas, aplica
las migraciones hasta la del respaldo, vacía lo que dejan y carga en una transacción, ajusta las secuencias y migra
a la versión actual.

Auditoría: `backup_config_updated` (sin secretos), `backup_created`, `backup_failed` y `backup_restored`; las dos
últimas avisan por webhook.

### Terminal remota

PowerShell o CMD en la PC, abiertos por el **servicio** (SYSTEM, sin ventana) dentro de un job de Windows:
al cerrarse la terminal se cierra el shell con todo lo que lanzó. La abren administradores y técnicos, sin
volver a confirmar la identidad y sin aviso al cliente (decisión del usuario, 2026-12-21). Todo en memoria:
el servidor no guarda la salida.

1. La consola pide `POST /api/devices/{id}/terminal {"shell":"powershell"|"cmd"}` → `201 {"id"}` (409 si el
   equipo no está en línea, tiene un agente anterior a 0.15.0 o ya tiene 4 terminales abiertas).
2. El servidor manda `terminal` por la presencia con un token de un solo uso; el equipo valida que `ws_url`
   sea de su servidor, con TLS, y se conecta a `GET /ws/device/terminal` (token en `Authorization: Bearer`).
3. La consola se conecta a `GET /ws/terminal/{id}` (cookie + `Origin`; solo quien la abrió, una ventana).
   Si los dos no se unen en 60 s, se cierra.

| Sentido | Mensaje |
|---|---|
| servidor → consola | `ready{shell, hostname}`: el equipo está conectado |
| consola → equipo | `input{data}`: una línea o un bloque (hasta 16 KiB). El equipo lo escribe en el shell y después un comando que imprime una marca (`\x1eOC <carpeta>`) |
| consola → equipo | `interrupt`: con tuberías no hay Ctrl+C; el equipo cierra el shell (con el job) y abre otro |
| equipo → consola | `output{data}` (hasta 32 KiB; salida y errores por la misma tubería, en orden), `prompt{cwd}` (terminó el comando: la marca, que no se muestra), `exit{code}`, `error{message}` |
| servidor → consola | `closed{reason}`: `console_closed`, `agent_closed`, `exit`, `timeout`, `idle` (30 min sin uso), `device_offline` (el equipo se desconectó o se revocó), `protocol_error`, `agent_error`, `server_shutdown` |

En Windows, PowerShell (`-NoProfile -Command -`) y CMD (`/Q`) arrancan con `chcp 65001` para que la salida
llegue en UTF-8. No hay pseudoconsola: los programas de pantalla completa (editores) no funcionan.

## Teléfonos Android (app aparte)

Solo **ver** y, si el cliente lo permite, **tocar**: sin archivos, portapapeles, terminal, procesos ni
acceso desatendido. La app (`android/`, Kotlin, Android 12+) habla el mismo protocolo de sesión que el agente.

1. **Ayuda**: si el navegador es Android (o con `?p=android`; `?p=pc` fuerza la de Windows) la página pide el
   código y lo manda con `platform=android`. `RedeemForApp` canjea sin crear inscripción ni `.exe` y la página
   responde con `intent://connect#Intent;scheme=openconnect;package=net.openconnect.soporte;S.server=…;S.ticket=…;S.brand=…;S.browser_fallback_url=…/android/app.apk;end`
   (`Cache-Control: no-store`; el ticket nunca va en la dirección de la página). Por JSON (`{"code","platform":"android"}`)
   responde `{"server","ticket"}`: la app lo usa cuando el cliente escribe el código adentro.
2. **App**: valida que el servidor sea `https://host[:puerto]`, el cliente elige «Solo ver» o «Ver y tocar» y
   acepta compartir la pantalla (MediaProjection, pantalla entera). `POST /api/agent/handshake` con
   `"platform":"android"` (hostname = modelo, usuario = «Android N»); el `ws_url` tiene que ser del mismo servidor.
   La sesión queda con `platform = android` (migración 00016).
3. **WebSocket**: `consent{granted:true, view_only?}`; si `view_only`, el servidor descarta toda la entrada de
   la consola y le avisa en `state{…, view_only:true}`. Video: JPEG por el canal `0x01` (lado largo ≤ 1280,
   ~10 cuadros/s, solo cuando cambia la pantalla); `screen{width,height}` al empezar y al girar.
4. **Control** (servicio de accesibilidad, si el cliente lo activó): `mousedown/move/up` con botón 0 → un gesto
   (toque, toque largo o deslizamiento), botón 2 → Atrás, `wheel` → deslizar, `input{kind:"nav", code:"back"|"home"|"recents"}`
   → acciones globales, `keydown` → texto en el campo con foco (Borrar, Enter).

`GET /android/app.apk`: el APK genérico con el nombre de **Marca** (tabla de textos de `resources.arsc`) y su logo
(PNG de 192 px), sin la firma vieja, alineado y firmado con el **esquema v2** con la clave del servidor (ECDSA
P-256, en `settings.android_signing_key` cifrada con `TOTP_ENC_KEY`). Se arma al pedirlo y queda en memoria hasta
que cambian el APK, el nombre o el logo (`server/internal/apk`).

## Mac (app aparte, solo con código)

El mismo agente en Rust (`agent/src/platform/mac`), con el protocolo de sesión completo salvo lo del acceso
desatendido.

1. **Ayuda**: si el navegador es de Mac (o con `?p=mac`) la página manda el código con `platform=macos`. `RedeemForMac`
   canjea sin crear inscripción; el ticket vale al menos 30 minutos, porque la primera vez hay que autorizar la app y sus
   permisos. La respuesta es un `.zip` con la app (`server/internal/macapp`): las entradas de `OpenConnect-mac.zip`
   copiadas tal cual, la carpeta con el nombre de **Marca** y los datos (el mismo formato que el overlay del `.exe`) en
   `Contents/Resources/en.lproj/locversion.plist`, una ruta que el sello de la firma de Apple no cubre.
2. **App**: comprueba los permisos de macOS **antes** de usar el ticket y hace el `handshake` con `"platform":"macos"`
   (migración 00020). Por JSON (`{"code","platform":"macos"}`) la respuesta es el mismo `.zip`.

### Auditoría

`installer_created`, `device_enrolled`, `device_enroll_failed`, `device_online`, `device_offline`, `device_auth_failed`, `device_connect`, `device_revoked`, `device_uninstalled`, `device_replaced`, `device_sas`, `device_update` (de qué versión a cuál), `device_update_failed`. Marca: `brand_updated`, `brand_image_set`,
`brand_image_removed` (con `kind`: `logo` o `background`). Seguridad: `security_updated` (minutos de inactividad y redes de la
consola). Avisos: `webhook_added`, `webhook_removed` (con
el dominio, nunca la URL completa). PCs: `client_deleted` (con `client_id`, `name`, `company`,
`devices_revoked`; antes van los `device_revoked` y el fin de sus sesiones). Empresas: `company_created`,
`company_renamed` (con `old_name`), `company_deleted` y `clients_moved` (con `client_ids` y la empresa de destino).
Terminal: `terminal_opened` (`shell`), `terminal_command` (el comando, hasta 4 KiB; **nunca la salida**) y
`terminal_closed` (`commands`, `seconds`, `reason`), todos con `device_id`, `hostname` y `terminal_id`.
Procesos: `process_killed` y `process_kill_failed` (con `device_id`, `hostname`, `pid`, `name`, `path` y, si
falló, `reason`; el nombre y la ruta los informa el equipo).

### Empresas

Una empresa (el negocio del cliente) agrupa sus PCs; cada PC está en **una sola** empresa o en ninguna
(tabla `companies`; las PCs, los instaladores y las sesiones con código guardan su nombre con una clave
foránea `ON UPDATE CASCADE`, así que renombrar se propaga solo). Cualquier técnico puede:

- `GET /api/companies` → `[{id, name, created_at, pcs}]`; `POST /api/companies {"name"}` (409 si ya existe,
  sin distinguir mayúsculas); `PUT /api/companies/{id} {"name"}`; `DELETE /api/companies/{id}` (409 si
  todavía tiene PCs vigentes; lo que quedara apuntándola, como PCs eliminadas o códigos sin usar, queda sin empresa).
- `POST /api/clients/move {"client_ids":[…], "company_id": n | null}`: mueve PCs (todas o ninguna; 409 si en
  el destino ya hay una PC con el mismo nombre). `null` = sin empresa.
- `POST /api/sessions {"company_id"}` (sin `client_id`): la PC que se instale con ese código queda en esa empresa
  con su nombre de Windows, y la sesión pasa a su historial. Con `client_id` manda la empresa de la PC.

`POST /api/clients` y `PUT /api/clients/{id}` siguen aceptando `company` como texto y crean la empresa si no existe.
