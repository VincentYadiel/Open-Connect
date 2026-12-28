# Atender una Mac

Guía para el técnico. Lo que hay que saber del servidor está en [instalacion.md](instalacion.md#app-de-mac).

## Qué se puede hacer

| | |
|---|---|
| Equipos | Intel y Apple Silicon (M1 y posteriores), con macOS 12.3 o posterior |
| En la sesión | Ver una o todas las pantallas, mouse, teclado, portapapeles de texto y archivos |
| Todavía no | Acceso permanente: cada ayuda necesita un código nuevo y que el cliente acepte. Tampoco hay inventario, servicios, procesos ni terminal |

La app no se instala: al terminar, el cliente puede borrarla.

## Paso a paso

1. En la consola, crea una **Nueva sesión** y dale el código al cliente.
2. El cliente abre tu página de ayuda **en la Mac**. La página la reconoce sola; si no, el enlace es
   `https://ayuda.<tu dominio>/?p=mac`.
3. Escribe el código y descarga la app. Desde ese momento tiene **30 minutos** para abrirla y dar los permisos.
4. La abre desde **Descargas**. La primera vez macOS avisa que no puede verificarla:
   1. Pulsa **Aceptar** o **Listo** (*Done*). No la mueve a la papelera.
   2. Abre **Ajustes (o Configuración) del Sistema › Privacidad y seguridad** y baja hasta «Seguridad».
   3. Pulsa **Abrir igualmente** o **Abrir de todos modos** (*Open Anyway*) y escribe la contraseña de la Mac.
5. La app le dice qué dos permisos activar (abajo están los nombres). Después pulsa **Ya los activé**.
6. Pulsa **Permitir**. macOS puede preguntar otra vez si la app puede ver la pantalla: también lo acepta.

Mientras dura la ayuda, el cliente ve una barra arriba con un botón para cortarla.

Reserva unos minutos para la primera vez y ten al cliente al teléfono: los permisos **solo los puede dar quien está
frente a la Mac**, y hasta que los dé no ves nada.

## Nombres de los permisos

Apple los cambió varias veces. La app muestra el que corresponde a esa Mac.

**Ver la pantalla**

| macOS | Inglés | Español (Latinoamérica) | Español (España) |
|---|---|---|---|
| 12.3 a 14 | Screen Recording | Grabación de pantalla | Grabación de pantalla |
| 15 o posterior | Screen & System Audio Recording | Grabación de audio del sistema y pantalla | Grabación de pantalla y del audio del sistema |

**Controlar la Mac**

| macOS | Inglés | Español (Latinoamérica) | Español (España) |
|---|---|---|---|
| 12.3 a 26 | Accessibility | Accesibilidad | Accesibilidad |
| 27.0 a 27.2 | Device Control and Data Access | Control de dispositivos y acceso a los datos | Control de dispositivos y acceso a datos |
| 27.3 o posterior | System & App Protection Override | Anular la protección del sistema y de las apps | Anulación de las protecciones del sistema y las apps |

En macOS 27.3 o posterior aparecen varias advertencias antes de activar el segundo. macOS las muestra con cualquier
programa de asistencia remota.

La app publicada no lleva una firma de Apple, así que es probable que macOS vuelva a pedir los permisos **con cada
versión nueva**.

## El teclado

- Tu **Ctrl izquierdo actúa como Comando**: Ctrl+C copia y Ctrl+V pega. El Ctrl derecho es Control.
- El menú **Teclas** del visor tiene Buscar (Comando + Espacio), Comando + Tab, Cerrar la app (Comando + Q) y Forzar la
  salida de apps.

## Si algo no sale

| Qué pasa | Qué hacer |
|---|---|
| «Este programa ya se usó o venció» | Pasaron los 30 minutos o ya se abrió con ese código. Crea una sesión nueva, y que borre la app anterior y descargue otra |
| No aparece «Abrir igualmente» | Tiene que intentar abrir la app primero; el botón aparece después de ese aviso |
| La app sigue diciendo que faltan permisos | Revisar que los dos estén activados para **esta** app. Si ya lo estaban de una versión anterior, quitarla de la lista con «−» y volver a activarla |
| Una carpeta queda en «Cargando…» | macOS le está preguntando al cliente si la app puede entrar a esa carpeta (Descargas, Documentos, Escritorio): tiene que aceptarlo |
| La página dice que el programa no está disponible | Falta `OpenConnect-mac.zip` en el servidor: actualízalo a la 0.19.0 o posterior. El código no se gasta |
| Otra cosa | El registro está en la Mac del cliente, en `~/Library/Logs/OpenConnect.log` |

## Qué está probado

- **Sesión completa**: Mac con Intel y macOS 26.
- **La app arranca** (en las pruebas automáticas de cada cambio): macOS 15, 26 y 27 con chip Apple, y macOS 26 con Intel.
- **Sin probar**: una sesión completa en chip Apple, macOS 12 a 14, varias pantallas y pantallas Retina.

## Quitar el aviso de Apple

Hace falta una cuenta del Apple Developer Program (de pago, anual) para firmar la app con un certificado **Developer ID** y
notarizarla. `agent/build-macos.sh` firma con la identidad de `OC_SIGN_IDENTITY` (y el llavero de `OC_SIGN_KEYCHAIN`); la
notarización todavía no está automatizada. El servidor agrega el código de cada cliente en un archivo que la firma no
cubre, así que no la rompe.
