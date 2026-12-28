# Modelo de amenazas — etapa 1

Alcance: servidor Go, Caddy, Cloudflare Tunnel, Postgres, consola web y agente Windows en modo usuario.

## Activos

| Activo | Por qué importa |
|---|---|
| Control de la pantalla y la entrada del cliente | Es el poder máximo del sistema: quien lo tenga controla el equipo con la sesión del usuario. |
| Credenciales del operador (contraseña, secreto TOTP, cookie de sesión) | Permiten crear sesiones y controlar equipos. |
| Códigos de 6 dígitos, tickets de agente y tokens WS | Son los eslabones que unen a un cliente con el operador. |
| Secretos del servidor (`PEPPER`, `TOTP_ENC_KEY`, contraseña de la BD) | Sin ellos, los hashes y el TOTP cifrado no sirven al atacante. |
| Registros de auditoría | Evidencia de quién se conectó a qué y cuándo (contienen IPs: datos personales). |

## Actores

- **Cliente legítimo**: no técnico; entra a `ayuda.`, escribe el código y ejecuta el `.exe`.
- **Operador**: el usuario dueño del sistema.
- **Atacante remoto**: cualquiera en Internet que alcance `ayuda.` o `consola.` por Cloudflare.
- **Estafador de "soporte técnico"**: alguien que convence a una víctima de entrar a `ayuda.` con un código que él mismo generó (solo posible si compromete la cuenta del operador).
- **Cloudflare**: intermediario de confianza parcial (termina TLS).
- **Usuario local del LXC** con acceso a Docker: equivale a root; fuera del alcance (el LXC es de confianza).

## Fronteras de confianza

```
Internet ─TLS─► Cloudflare ─túnel─► cloudflared (LXC) ─TLS(loopback)─► Caddy ─HTTP(red docker)─► server ─► Postgres (red interna)
```

## Amenazas y mitigaciones

| # | Amenaza (STRIDE) | Mitigación |
|---|---|---|
| T1 | Fuerza bruta de códigos de 6 dígitos (10⁶ combinaciones) | Límite por IP (5 fallos/15 min) y **límite global** (fallos/min), vida de 10 min, un solo uso, pocos códigos activos a la vez (tope configurable). |
| T2 | Robo de la base de datos → recuperar códigos | Se guarda HMAC-SHA256 con `PEPPER` (fuera de la BD). Un SHA-256 simple se rompería al instante. |
| T3 | Robo de la BD → tokens/tickets/cookies | Solo se guardan sus SHA-256 (32 bytes aleatorios: no se puede invertir). |
| T4 | Robo de la BD → secretos TOTP | Cifrados con AES-256-GCM; la clave vive en `TOTP_ENC_KEY`, fuera de la BD. |
| T5 | Fuerza bruta del login del operador | argon2id, límite por IP y por usuario, mismo tiempo de respuesta si el usuario no existe, TOTP obligatorio. |
| T6 | Replay de un código TOTP observado | Se guarda el último paso usado; un paso igual o anterior se rechaza. |
| T7 | CSRF contra la consola | Cookie `__Host-`, `SameSite=Strict`, `HttpOnly`, `Secure`; verificación de `Origin` en peticiones que cambian estado y en el WebSocket. |
| T8 | XSS en la consola (hostname/usuario del agente son datos del cliente) | Nada de `innerHTML` con datos externos (`textContent`), CSP estricta sin scripts inline, validación de longitud y caracteres en el handshake. |
| T9 | El `.exe` llega a otro equipo y alguien lo ejecuta | Ticket de un solo uso y 15 min, token de inscripción de un solo uso y 24 h; la consola muestra hostname y usuario; hace falta aceptar el UAC en ese equipo. **Desde 2026-11-28 el programa del código también instala el acceso desatendido** (decisión del usuario): quien lo ejecute y acepte el UAC deja la PC inscrita; el técnico la ve aparecer y puede revocarla. |
| T10 | Video o control sin consentimiento | El agente no captura antes de aceptar; **además** el servidor descarta video y entradas mientras la sesión no está en `consented`. |
| T11 | Secuestro de sesión WS | Token WS de 30 s y un solo uso, en cabecera (no en la URL); la consola usa cookie + `Origin`; un solo agente y una sola consola por sesión. |
| T12 | Suplantación de IP con cabeceras (`X-Forwarded-For`, `CF-Connecting-IP`) | Caddy solo escucha en loopback (solo `cloudflared` llega); el server solo cree `X-Real-IP` desde `TRUSTED_PROXY_CIDRS`. |
| T13 | Mensajes enormes o malformados por WS (DoS) | Límite de tamaño por mensaje, esquema JSON validado, campos desconocidos rechazados. |
| T14 | Consola lenta → memoria creciente | Contrapresión: se queda solo el último cuadro; los mensajes de control tienen cola acotada y, si se llena, la sesión se corta. |
| T15 | Fugas en logs | Manejador `slog` que redacta claves sensibles; nunca se registran códigos, tokens, contraseñas ni TOTP. |
| T16 | Secretos en el repo | `.gitignore`, secretos en archivos fuera del repo (`/opt/soporte/secrets/` o la ruta configurada), `.env.example` solo como plantilla. |
| T17 | Exposición de Postgres | Sin puertos publicados; red Docker `internal`. |
| T18 | Contenedores comprometidos | Imagen distroless, usuario no root, sistema de archivos de solo lectura, `cap_drop: ALL`, `no-new-privileges`. |

## Riesgos aceptados (MVP)

- **Cloudflare ve el tráfico en claro** en su borde (video y teclas). Mitigación futura posible: cifrado de extremo a extremo dentro del WebSocket.
- **Tramo `cloudflared` → Caddy sin verificar certificado** (`No TLS Verify`): es tráfico en loopback dentro del LXC.
- `.exe` sin firmar con overlay: SmartScreen/Defender pueden bloquearlo; en el laboratorio se usa una exclusión.
- En modo usuario no se controlan UAC ni Ctrl+Alt+Supr.
- Relay en memoria: si el server se reinicia, las sesiones activas se cortan.
- Si el operador está comprometido (contraseña + TOTP), el atacante puede crear códigos. Mitigaciones: Cloudflare Access recomendado delante de `consola.`, y el consentimiento visible en el equipo del cliente.
- Las IPs en la auditoría son datos personales; se borran a los 365 días.

## Etapa 2, parte C: acceso desatendido

Cambio de modelo: el consentimiento se da **una vez, al instalar**. Desde 2026-11-28 no hay instalador aparte: el programa que el cliente baja con el código se instala (si acepta el UAC) y después abre la sesión del código sin ventana de permiso. Desde 2026-11-28, por decisión del usuario, la instalación es directa: ejecutar el instalador y aceptar el aviso de Windows (UAC) es el consentimiento; no hay cuadro propio ni mensaje final. Después, el técnico entra cuando quiere, sin preguntar; el usuario solo ve un ícono discreto junto al reloj mientras hay alguien conectado.

### Activos nuevos

| Activo | Por qué importa |
|---|---|
| Equipos inscritos | Cada uno se puede controlar sin intervención del usuario. |
| Clave privada Ed25519 del equipo | Identifica al equipo ante el servidor. Vive en `ProgramData`, legible solo por SYSTEM y Administradores. |
| Tokens de inscripción | Permiten agregar un equipo a la lista del técnico. |

### Amenazas y mitigaciones

| # | Amenaza | Mitigación |
|---|---|---|
| T19 | **Compromiso de la consola o del servidor = control de todos los equipos inscritos** | TOTP obligatorio; auditoría de cada conexión; lista fija de comandos del servidor al servicio (conectar, desconectar, y más adelante actualizar con binario firmado y desinstalar). **No existe "ejecutar comando".** |
| T20 | Instalador filtrado | Token de un solo uso, vida de 24 h, guardado como SHA-256. La consola muestra el hostname de cada equipo inscrito y el técnico puede revocarlo. |
| T21 | Suplantar un equipo inscrito | El equipo firma un desafío aleatorio del servidor con su clave Ed25519. El servidor guarda solo la clave pública; ningún secreto reutilizable viaja ni queda en la BD. |
| T22 | Robo de la BD → tomar equipos | La BD solo tiene claves públicas y hashes; para controlar un equipo hace falta el servidor en marcha con una sesión de operador. |
| T23 | Escalada local: un usuario sin privilegios usa el servicio (SYSTEM) | El servicio no abre puertos locales ni acepta órdenes locales; los archivos en `Program Files` y `ProgramData` tienen ACL de solo administradores. **Desde C3 el proceso auxiliar corre siempre como SYSTEM** en la sesión de la consola (como MeshAgent o ScreenConnect), para ver y usar la pantalla de inicio de sesión, la de bloqueo y el UAC. Lleva el entorno del usuario conectado (sus carpetas en el panel de archivos), pero lee y escribe con permisos de SYSTEM. Sus ventanas (ícono, barra) tienen integridad de sistema: UIPI impide que procesos del usuario les manden mensajes. Ctrl+Alt+Supr lo hace el servicio (`SendSAS`), con la política `SoftwareSASGeneration` que Open Connect activa si hace falta y quita al desinstalar. |
| T24 | Control sin que el usuario lo sepa | Consentimiento al instalar: ejecutar el instalador y aceptar el UAC (sin cuadro propio, decisión del usuario), ícono en la bandeja mientras hay técnico conectado, auditoría, desinstalación libre desde Aplicaciones. |
| T27 | Actualización maliciosa (binario cambiado en el camino, o de otro servidor) | Cada servidor firma con su propia clave Ed25519 (`secrets/update_signing_key`) y el agente solo acepta la clave que recibió al instalarse; comprueba el SHA-256 y rechaza versiones iguales o menores. La descarga exige un permiso de un solo uso. **Riesgo aceptado** (decisión del usuario, por ser open source y fácil de instalar): quien tome el servidor puede firmar actualizaciones; ya podría controlar las PCs desde la consola. |
| T28 | Alguien llega primero a una instalación nueva y crea el administrador | El asistente de primer arranque exige el código de instalación (`secrets/setup_code`, 60 bits, nunca en logs) y tiene límite de intentos; se cierra para siempre en cuanto existe un operador. |
| T29 | Consola expuesta a Internet | `CONSOLE_ALLOWED_CIDRS` (lista de redes), Cloudflare Access o solo VPN (ver `docs/instalacion.md`). En el modo `cloudflare`, Caddy corta las conexiones que no vienen de Cloudflare. |
| T30 | Un técnico (o su cuenta robada) gestiona usuarios o la configuración | Roles: *administrador* y *técnico*. Las rutas de usuarios exigen administrador en el servidor (`requireAdmin` y otra vez en el caso de uso), no solo en la interfaz. El rol se lee en cada petición: un cambio de rol o una baja vale enseguida. |
| T31 | Contraseña temporal interceptada al pasarla | La genera el servidor (16 caracteres, ~79 bits), se muestra una sola vez, vence a las 72 h y solo sirve para **completar la configuración**: con ella no se ve ni se controla nada (403 en todo lo demás) hasta elegir otra contraseña y registrar un segundo factor. «Restablecer acceso» cierra las sesiones y borra TOTP y passkeys. |
| T32 | Un administrador se bloquea a sí mismo o deja la consola sin administradores | Ningún administrador puede desactivarse, quitarse el rol ni restablecerse a sí mismo: como quien actúa es un administrador activo, siempre queda al menos uno. |
| T33 | Robo de la cookie de sesión → persistencia (nuevo factor) | Registrar una passkey o cambiar/quitar el TOTP pide la contraseña actual (con límite de intentos). Cambiar la contraseña cierra las demás sesiones. Nunca se quita el último segundo factor. |
| T34 | Phishing del TOTP | Passkeys (WebAuthn) como alternativa al TOTP: la firma queda atada al origen de la consola (RP ID = host de la consola), así que un sitio falso no puede reusarla. Ceremonias de un solo uso que vencen a los 3 minutos; un contador de firmas que retrocede (posible copia) se rechaza. |
| T35 | Imagen de marca maliciosa (SVG con scripts, archivo «políglota», bomba de descompresión) | Solo PNG y JPG; se revisan las dimensiones antes de decodificar (máx. 8000 px por lado y 40 Mpx) y se vuelven a codificar (logo PNG ≤ 512 px, fondo JPG ≤ 2560 px, ícono .ico generado): nunca se sirven los bytes subidos. Se sirven con `X-Content-Type-Options: nosniff` y `CSP: default-src 'none'; sandbox`. Solo administradores las suben. |
| T36 | Ícono falso para el agente (instalarle una imagen manipulada) | El agente baja el ícono solo de su servidor (TLS, sin redirecciones, ≤ 1 MB) y comprueba el SHA-256 que llegó por la presencia autenticada y que sea un .ico; Windows lo dibuja con sus propios decodificadores. El nombre se valida (1–40 caracteres, sin controles). |
| T37 | Marca usada para suplantar (p. ej. «Microsoft Soporte») | Riesgo aceptado: el dueño del servidor ya controla lo que ve el cliente. El crédito «con tecnología de Open Connect» es visible por defecto y la licencia AGPL obliga a publicar los cambios del servidor. |
| T38 | Webhooks: la consola usada para llegar a la red interna (SSRF) o filtrar sus secretos | Solo `https`, sin seguir redirecciones, con límite de tiempo; la IP a la que se conecta (después de resolver el nombre) no puede ser loopback, privada, enlace local ni CGNAT, salvo `WEBHOOK_ALLOW_PRIVATE=1`. La URL (lleva el token de Slack/Teams/Discord) se guarda cifrada (AES-GCM con `TOTP_ENC_KEY`), la consola solo muestra el dominio, y no va a los logs ni a los errores. Los generales solo los cargan administradores; agregar o quitar un webhook queda en la auditoría. |
| T39 | Uso indebido de una cuenta sin que nadie se entere | Aviso de inicio de sesión nuevo (navegador normalizado o red /24 o /48 nuevos) al webhook general y al propio del usuario; los orígenes conocidos se guardan sin la IP exacta y se purgan a los 365 días sin uso. |
| T40 | Consola abierta en una PC sin nadie (o una cookie robada que se usa tarde) | Cierre por inactividad en el servidor (10 min por defecto, configurable): cuenta solo la actividad real (acciones o la señal de la consola por clics, teclas o un visor abierto), no el sondeo de las listas; una sesión cerrada no se revive. Además, vida máxima de 12 h. |
| T41 | Cambiar las redes permitidas y quedar todos afuera | No se puede guardar una lista que excluya la IP de quien la edita; comando de emergencia `clear-console-networks` desde el servidor; `CONSOLE_ALLOWED_CIDRS` sigue como límite del servidor (se suma a la lista del panel). |
| T42 | Usar la mudanza de dominio para llevarse PCs a otro servidor | El aviso `move` solo llega por la presencia ya autenticada (TLS al servidor de siempre) y el agente, antes de guardar el nombre nuevo, se autentica ahí con su clave: un servidor que no la tiene no la reconoce y el cambio se descarta. Los nombres viejos solo se aceptan si el dueño los pone en `PUBLIC_HOST_ALIASES`. |
| T43 | El portapapeles filtra secretos (el usuario copia una contraseña mientras el técnico está conectado) | Solo texto y solo con una consola conectada que lo pidió (`clipboard_sync`); lo copiado antes de la sesión no se envía; el técnico lo apaga con un botón (el navegador lo recuerda). La auditoría guarda dirección y tamaño, nunca el contenido, y el agente tampoco lo registra. Límite de tamaño y de ráfaga. |
| T44 | Procesos: terminar uno que tira el equipo, o otro que tomó el mismo PID | Solo administradores; el agente rechaza los procesos críticos de Windows (`IsProcessCritical`, PID 0 y 4) y a sí mismo, y compara el inicio del proceso con el de la lista. Todo intento queda en la auditoría. El servidor valida la lista (tamaños, caracteres) antes de mostrarla. |
| T45 | Terminal remota: control total de la PC (SYSTEM) sin que el cliente lo vea | Decisión del usuario (2026-12-21): la abren administradores y técnicos, sin reconfirmar identidad ni avisar al cliente. Mitigación: cada comando va a la auditoría (sin la salida) con técnico, PC e IP; solo el técnico que la abrió puede usarla (cookie + `Origin`, una ventana); el equipo se une con un token de un uso que viaja por la presencia autenticada y solo a su propio servidor por TLS; se cierra si el equipo se desconecta o se revoca y tras 30 min sin uso; a lo sumo 4 por equipo. Riesgo aceptado: una cuenta de técnico comprometida es una cuenta con terminal (igual que con «Conectar»). |
| T46 | App de Android usada para espiar un teléfono, o un enlace que la lleva a otro servidor | Cada sesión necesita un código que da el técnico y que el cliente escriba en la página; la app muestra el servidor y Android pide permiso para compartir la pantalla en **cada** sesión (con su aviso en la barra) y deja terminarla desde la notificación. Tocar exige que el cliente elija «Ver y tocar» y active a mano la accesibilidad; con «Solo ver» el servidor descarta la entrada. La app solo acepta servidores `https` y un `ws_url` del mismo servidor; el ticket es de un uso y no va en la URL de la página. Sin acceso desatendido. |
| T47 | APK falsificado o actualización de otro | Cada servidor firma su APK (esquema v2) con una clave propia guardada cifrada en la base; Android no deja actualizar una app con otra firma. Se sirve por TLS desde la ayuda del servidor. |
| T48 | Robo de un respaldo (en un FTP, S3 o carpeta ajena) | Cifrado con AES-256-GCM y una clave argon2id de la contraseña del administrador (mínimo 12 caracteres); no se pueden cortar ni alterar bloques sin que falle. La contraseña y las del destino se guardan cifradas con `TOTP_ENC_KEY` y nunca vuelven a la consola; la auditoría no las lleva. Riesgo aceptado: quien tenga el respaldo **y** la contraseña tiene todo el servidor. |
| T49 | Restaurar desde la consola con una sesión robada (borrar o volver atrás todo) | Solo administradores, con `Origin`, la contraseña del respaldo y confirmación; solo respaldos de este mismo servidor (mismas claves); queda en la auditoría restaurada y avisa por webhook. Pasar a otras claves solo se puede desde el servidor (comando). |
| T50 | El destino de respaldos usado para llegar a la red interna | Lo configura solo un administrador; SFTP exige confirmar la clave del servidor; los errores muestran el motivo de la conexión, nunca contraseñas. |
| T51 | Un instalador de empresa (o su enlace) termina en manos ajenas | Solo permite **agregar** una PC a esa empresa: no da acceso a ninguna. Vencimiento, límite de PCs y anulación inmediata; cada alta queda en la auditoría con el instalador usado y sale en los avisos. El token va en el fragmento del enlace (no llega a registros) y se guarda cifrado. |
| T52 | Con ese instalador, una PC se hace pasar por otra (mismo nombre de Windows) para desplazarla o para que el técnico se conecte a ella | El nombre no alcanza: entra aparte como «NOMBRE (2)». Solo retoma una PC quien firma con la clave de la instalación anterior, atada al token y a la clave nueva. Queda el riesgo de nombres parecidos: conviene revisar las altas y usar límite o vencimiento. |
| T53 | Reemplazar el programa mientras lo instala el comando de PowerShell como SYSTEM | Se baja por HTTPS a un archivo con nombre al azar y se borra al terminar. |
| T54 | App de Mac usada para espiar, o una copia alterada | Cada sesión necesita un código del técnico y que el cliente acepte; la barra «Cortar» queda a la vista. Ver la pantalla y controlar la Mac exigen además dos permisos de macOS que solo el dueño puede dar. El ticket es de un uso y vence. Sin acceso desatendido. Riesgo aceptado: la app no está notarizada por Apple, así que el cliente la autoriza a mano y debe bajarla solo de la página de ayuda del servidor (TLS); los datos de la sesión van en un archivo que la firma no cubre, y solo dicen a qué servidor conectarse. |
| T25 | Conexiones simultáneas o fantasmas | Un solo WebSocket de presencia por equipo (el nuevo reemplaza al viejo); una sola sesión de control a la vez. |
| T26 | Acceso después de desinstalar | El desinstalador avisa al servidor (`uninstall` por la presencia, firmado con la clave del equipo) y el servidor lo revoca; además mata los auxiliares que sigan corriendo y borra la clave. Si la presencia se cae, el servidor corta la sesión en curso y no deja retomarla sin el servicio en línea. |

### Riesgos aceptados (laboratorio)

- **Sin Cloudflare Access delante de `consola.`** en el laboratorio. Las passkeys (WebAuthn) ya están disponibles, pero no son obligatorias: cada usuario elige TOTP o passkey.
- **Ceremonias de passkey y TOTP propuestos en memoria**: si el servidor se reinicia a mitad de un registro o de un login con passkey, hay que repetirlo. Con varias réplicas del server habría que guardarlos en la BD.
- **Binario sin firmar**: Defender y SmartScreen pueden bloquearlo; en la VM se usa una exclusión. No se instala en clientes reales hasta tener firma de código.
- Con C3, el técnico puede escribir en la pantalla de inicio de sesión y aceptar avisos de UAC (por ejemplo, con la contraseña de un administrador que conozca). Es lo esperado del acceso desatendido; queda en la auditoría (`device_connect`, `device_sas`).
