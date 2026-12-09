# Cambios

Cada versión se publica en [Releases](https://github.com/VincentYadiel/open-connect/releases) con
el instalador de una línea, los paquetes Docker y Linux y el agente de Windows. Para actualizar un
servidor, vuelve a correr el instalador de una línea; las PCs instaladas se actualizan desde la
consola («Actualizar»).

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
