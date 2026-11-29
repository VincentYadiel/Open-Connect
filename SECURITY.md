# Seguridad

Open Connect da acceso remoto a PCs: un fallo de seguridad puede ser grave. Gracias por
reportarlo con cuidado.

## Cómo reportar una vulnerabilidad

**No abras un issue público.** Usa el reporte privado de GitHub:
pestaña **Security › Report a vulnerability** de este repositorio. Incluye:

- qué componente (servidor, consola, agente de Windows, instaladores);
- la versión (`agent/Cargo.toml`, o la que muestra la consola);
- cómo reproducirlo y qué impacto tiene.

Respondo en cuanto pueda, normalmente en pocos días. Cuando haya una corrección se
publica una versión nueva y un aviso de seguridad, con crédito para quien lo reportó si
lo desea.

## Versiones con soporte

Solo la última versión publicada en Releases. Para actualizar, vuelve a correr el
instalador de una línea (conserva la configuración y los secretos).

## Alcance

Dentro: el servidor, la consola, la página de ayuda, el agente y los instaladores de
este repositorio. Fuera: problemas del servidor donde lo instalas (sistema operativo,
Cloudflare, DNS) y ataques que ya requieren ser administrador de ese servidor o de la PC
del cliente.
