# Cambios

Cada versión se publica en [Releases](https://github.com/VincentYadiel/open-connect/releases) con
el instalador de una línea, los paquetes Docker y Linux y el agente de Windows. Para actualizar un
servidor, vuelve a correr el instalador de una línea; las PCs instaladas se actualizan desde la
consola («Actualizar»).

## Próxima versión

- **Mac**: la página de ayuda reconoce una Mac y entrega la app con el código adentro, con los pasos para abrirla.
  - Un solo programa para **Intel y Apple Silicon** (M1 y posteriores), desde macOS 12.3 hasta macOS 27.
  - Pantalla (una o varias), mouse, teclado, portapapeles y archivos, con el permiso del cliente y la barra «Cortar».
    En la consola, el menú Teclas muestra los atajos de Mac; tu Ctrl izquierdo actúa como Comando.
  - macOS pide dos permisos la primera vez (grabar la pantalla y controlar la Mac): la app dice cuáles son con el nombre
    que tienen en esa versión de macOS.
  - Todavía sin acceso permanente, y sin la notarización de Apple: la primera vez hay que autorizarla en Ajustes.

## 0.18.0

- **Instaladores por empresa**: en el menú de cada empresa (o en «Instalador», en Equipos) se crea un instalador
  que sirve para **muchas PCs**: cada una queda en esa empresa con su nombre de Windows, sin códigos.
  - Eliges cuánto vale (1 día a 1 año, o sin vencimiento) y, si quieres, un límite de PCs. Se ve cuántas entraron
    y se puede **anular** en cualquier momento (las PCs ya instaladas siguen igual).
  - Tres formas de usarlo: **descargar** el programa, **copiar el enlace** a una página de instalación para mandarlo,
    o **copiar el comando** de PowerShell, que instala sin cuadros (directiva de grupo, RMM).
  - Una PC no puede ocupar el lugar de otra por llamarse igual: entra aparte, como «NOMBRE (2)». Reinstalar en la
    misma máquina sí conserva su lugar (lo prueba con su clave anterior) y no gasta el límite.
- **Reinstalar es más seguro**: el programa se inscribe antes de tocar la instalación anterior. Un instalador vencido
  o la falta de red ya no dejan a la PC sin acceso.
- Si un instalador ya no sirve, el programa lo dice (antes se cerraba sin avisar).
- **Logo nuevo de Open Connect** (dos monitores unidos por un infinito): consola, ingreso, ayuda, programa de Windows
  y app de Android. La consola y la ayuda ahora tienen **ícono en la pestaña** del navegador: el de Open Connect o, con
  marca propia, tu logo (o tus iniciales, si no cargaste uno).

## 0.17.0

- **Español e inglés en todo**:
  - **Consola y página de ayuda**: en el idioma del navegador (inglés si no es español). Se cambia con el
    enlace «English» / «Español» de la ayuda y del ingreso, o en la consola desde **Mi cuenta › Idioma**; queda
    guardado en ese navegador. Los mensajes de error del servidor también se traducen.
  - **Programa de Windows** (aviso de permiso, barra de sesión, ícono junto al reloj, avisos, entrada en
    Aplicaciones, carpetas del explorador) y **app de Android**: en el idioma de Windows o del teléfono.
  - Los textos de la ayuda que cambiaste en **Marca** se muestran tal cual en los dos idiomas; los que siguen
    con su valor por defecto, traducidos.
  - **Avisos por webhook**: cada webhook (los generales y el propio de Mi cuenta) tiene su idioma. Se elige al
    agregarlo y se cambia después sin volver a cargar la dirección; los que ya estaban siguen en español.
- La **app de Android** viene en la imagen Docker y en el paquete Linux: se instala y se actualiza con el servidor.
- Arreglos de los respaldos: la contraseña de los respaldos se perdía al guardar con un destino que tiene su
  propia contraseña (FTP, carpeta de red, SFTP); con Cloudflare delante, un fallo al probar el destino se veía
  como «error 502» sin el motivo (ahora los fallos de equipos y destinos responden 422).
- Seguridad: Go 1.27.5 y otra librería para los respaldos en carpetas de red (GO-2026-5051 y seis fallas de la
  biblioteca estándar de Go).
- Para el programa y la app en inglés, actualiza las PCs al agente 0.17.0 («Actualizar» en la consola).

## 0.16.0

- **Inventario de cada PC**: en la ficha, Windows (edición, versión y compilación), equipo, procesador y
  núcleos, memoria, espacio libre de cada disco (en naranja si queda menos del 10 %), antivirus (activo y al
  día, o no), último reinicio, IP local e IP pública. Se actualiza solo cuando la PC se conecta (si el último
  tiene más de 12 horas) y con «Actualizar»; se sigue viendo con la PC apagada.
- **Servicios de Windows**: pestaña nueva en la ficha, con búsqueda y filtro (en ejecución / detenidos);
  **Iniciar**, **Detener** y **Reiniciar** para administradores y técnicos, cada acción en la auditoría
  (`service_action`, o `service_action_failed`). El servicio de Open Connect no se puede detener desde ahí.
- **Respaldos automáticos** (página **Respaldos**, administradores): cada día a la hora que elijas, a la
  carpeta del servidor, a una carpeta de red (Windows/Samba), FTP o FTPS, SFTP o S3 (Amazon, Backblaze,
  Wasabi, MinIO…). Llevan la base entera y las claves del servidor, **cifrados con tu contraseña**. Se guardan
  los últimos N; «Respaldar ahora», «Probar conexión» y descargar; si uno falla, avisa por webhook.
- **Restaurar** desde la consola (uno del destino o un archivo subido; solo de este mismo servidor) o con
  `server admin restore` (también para pasar todo a un servidor nuevo, con sus claves). Sirve con respaldos de
  versiones anteriores.
- Inventario y servicios necesitan el agente 0.16.0 («Actualizar» en la consola).

## 0.15.0

- **Procesos de cada PC**: la ficha de la PC tiene ahora dos pestañas, **Sesiones** y **Procesos**. Procesos
  muestra lo que corre en el equipo (nombre, ruta, PID, usuario, CPU, memoria y desde cuándo), con el uso
  total de CPU y memoria, búsqueda y orden por columna; se actualiza cada 5 s mientras está abierta. No hace
  falta conectarse a la pantalla: lo responde el servicio, sin que el cliente vea nada.
- **Terminar un proceso** (solo administradores): pide confirmación y queda en la auditoría
  (`process_killed`, o `process_kill_failed` si no se pudo). El agente no termina los procesos críticos de
  Windows (terminarlos apaga el equipo con pantalla azul) ni a sí mismo, y comprueba que el PID siga siendo
  del mismo proceso que se vio en la lista.
- **Terminal remota**: tercera pestaña de la ficha. Abre PowerShell o CMD en la PC, como administrador de
  Windows (SYSTEM), sin que el cliente vea nada. Un comando por línea, con la carpeta en el prompt, historial
  con ↑ y ↓, «Detener (Ctrl+C)» para cortar lo que corre (abre una terminal nueva) y «Limpiar». La pueden
  usar administradores y técnicos; **cada comando queda en la auditoría** (`terminal_command`, sin la
  salida), igual que la apertura y el cierre. Se cierra sola si el equipo se desconecta o tras 30 min sin
  uso. No sirve para programas de pantalla completa (editores como `vim`).
- **Teléfonos Android** (12 o más nuevo): app aparte, solo para **ver la pantalla** o, si el cliente lo
  permite, **tocarla**. Si la página de ayuda se abre en un Android, pide el código y ofrece «Descargar la
  app» (la primera vez) y «Abrir la app»; en la app el cliente elige «Solo ver» o «Ver y tocar» (para tocar,
  Android pide activar el control en Accesibilidad una vez: la app guía). En la consola la sesión lleva un
  ícono de teléfono y el visor tiene Atrás, Inicio y Recientes (clic = tocar, arrastrar = deslizar, la rueda
  desplaza, clic derecho = Atrás, el teclado escribe en el campo con foco). Sin acceso desatendido: Android
  pide permiso para compartir la pantalla en cada sesión.
- **La app lleva tu marca**: cada servidor arma el APK con el nombre y el logo de **Marca** y lo firma con su
  propia clave (se crea sola y se guarda en la base, cifrada). Sin herramientas de Android en el servidor.
- Procesos y terminal necesitan el agente 0.15.0: en las PCs con uno anterior, la pestaña pide actualizarlo
  («Actualizar» en la consola).

## 0.13.1

- **Agente**: `serde_json` 1.0.157, que corrige tres fallas publicadas el 2026-12-06 en la 1.0.154
  (RUSTSEC-2026-0649, -0650 y -0659). El agente solo lee JSON de tu servidor, por una conexión
  verificada, así que el riesgo era bajo; igual conviene actualizar las PCs desde la consola.
- También se actualizan `serde`, `sha2` y `pin-project-lite`, cuyas versiones anteriores sus autores
  retiraron.

## 0.13.0

- **Varias pantallas**: si la PC tiene más de una, el visor muestra un selector «1, 2… / Todas».
  La sesión empieza en la principal; al enchufar o desenchufar un monitor, la lista se actualiza
  sola. Los clics caen en su lugar también en pantallas a la izquierda o arriba de la principal.
- La barra del visor ya no parte los botones en dos líneas (y si no entran, pasan a una segunda fila).
- **Empresas como grupos** (al estilo de MeshCentral): «Nueva empresa» crea una vacía; **Equipos** muestra
  cada empresa como un grupo plegable con sus PCs y, en cada grupo, «Nueva sesión» y «Asignar equipos».
  Cada PC está en una sola empresa; «Mover a otra empresa» (en la PC o con varias seleccionadas) corrige una
  asignación. Una empresa se puede renombrar, y borrar solo si no tiene PCs.
- **Nueva sesión** pide primero la empresa (con un botón para crearla ahí mismo): la PC que se instale con
  el código queda en esa empresa con su nombre de Windows, y la sesión, en su historial.
- Se quitó «Agregar PC» (crear una PC a mano sin agente): las PCs aparecen al instalarse.
- La pantalla de entrar y la de «Configura tu cuenta» se desplazan si no entran en la ventana (antes
  el botón de abajo quedaba fuera de alcance con el QR en una ventana baja).
- **Ventanas angostas** (laptop o zoom alto): la columna de botones de las tablas queda fija a la derecha;
  en Sesiones el usuario va debajo del equipo y se esconden Duración y Técnico (siguen en el detalle); la barra
  de arriba ya no corta el título.
- **Controlar mouse y teclado**: casilla en el visor. Desmarcada, solo miras: tu mouse y tu teclado no llegan
  a la PC (tampoco las teclas especiales ni pegar). Se recuerda en el navegador.

## 0.12.0

- **Portapapeles** de texto en ambos sentidos durante una sesión: lo que copias se pega en la PC
  con Ctrl+V y lo que copia el usuario de la PC llega a tu portapapeles. Botón «Portapapeles» en
  el visor para apagarlo. La auditoría registra la dirección y el tamaño, nunca el contenido.
  Lo que estaba copiado antes de la sesión no se envía. Hasta 64 KB por copia.

## 0.11.3

- **Íconos** en la consola (menú, botones, panel, línea de tiempo) y en el explorador de archivos,
  con color por tipo de archivo.
- Los archivos de la consola llevan una huella de su contenido (`?v=`): después de actualizar, el
  navegador o Cloudflare ya no pueden mezclar versiones viejas y nuevas.
- **Marca**: el logo y el fondo admiten hasta 5 MB (Caddy cortaba en 64 KB) y también WebP; la
  página muestra los límites junto a «Subir».

## 0.11.2

- El CI y las versiones se compilan con el último parche de Go 1.27 (`toolchain go1.27.4` como
  mínimo): la 0.11.1 se armó con Go 1.27.0, que tiene fallas conocidas en la biblioteca estándar.

## 0.11.1

- `admin reset-password`: recupera una cuenta desde el servidor aunque no quede otro
  administrador (contraseña temporal de 72 h; borra el segundo factor y cierra las sesiones).
- Primera versión en GitHub: instalación en una línea con o sin Docker, CI y Releases.
