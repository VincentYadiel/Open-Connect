// Íconos de la consola: el sprite /static/icons.svg (Tabler Icons, MIT; lo arma
// scripts/gen-icons.sh). Se dibujan con <use>, sin HTML armado a mano; el color y el
// trazo salen del CSS (.ic).
"use strict";

const SVG_NS = "http://www.w3.org/2000/svg";
// Dirección del sprite con su huella de contenido (la pone el servidor en <body>).
const ICON_SPRITE = document.body.dataset.icons || "/static/icons.svg";

/** Devuelve <svg class="ic"> con el ícono `name` (sin el prefijo «i-»). */
function icon(name, cls) {
  const s = document.createElementNS(SVG_NS, "svg");
  s.setAttribute("class", cls ? "ic " + cls : "ic");
  s.setAttribute("aria-hidden", "true");
  s.setAttribute("focusable", "false");
  const u = document.createElementNS(SVG_NS, "use");
  u.setAttribute("href", ICON_SPRITE + "#i-" + name);
  s.append(u);
  return s;
}

/** Cambia el texto de un botón con ícono (y, si se pasa, también el ícono). */
function setLabel(btn, text, name) {
  const old = btn.querySelector(":scope > svg.ic");
  const ic = name ? icon(name) : old;
  btn.replaceChildren(...(ic ? [ic] : []), document.createTextNode(text));
}

/** Ícono y clase de color de una entrada del explorador de archivos. */
function fileIcon(entry, atRoot) {
  if (atRoot) {
    const special = { "Escritorio": "device-desktop", "Documentos": "file-text", "Descargas": "download", "Carpeta personal": "home" };
    if (special[entry.name]) return [special[entry.name], "ft-folder"];
    if (/^[A-Za-z]:$|^\/$/.test(entry.name)) return ["server-2", "ft-drive"];
  }
  if (entry.dir) return ["folder", "ft-folder"];
  const ext = (entry.name.match(/\.([^.]+)$/) || [, ""])[1].toLowerCase();
  for (const [exts, name, cls] of FILE_TYPES) if (exts.includes(ext)) return [name, cls];
  return ["file", "ft-other"];
}

const FILE_TYPES = [
  [["jpg", "jpeg", "png", "gif", "bmp", "webp", "heic", "svg", "ico", "tif", "tiff"], "photo", "ft-image"],
  [["pdf"], "file-type-pdf", "ft-pdf"],
  [["zip", "rar", "7z", "tar", "gz", "tgz", "bz2", "xz", "cab", "iso"], "file-zip", "ft-archive"],
  [["doc", "docx", "odt", "rtf"], "file-word", "ft-doc"],
  [["xls", "xlsx", "ods", "csv"], "file-spreadsheet", "ft-sheet"],
  [["ppt", "pptx", "odp"], "file-type-ppt", "ft-slides"],
  [["mp3", "wav", "flac", "m4a", "ogg", "wma", "aac"], "file-music", "ft-media"],
  [["mp4", "mkv", "avi", "mov", "wmv", "webm", "m4v"], "movie", "ft-media"],
  [["exe", "msi", "msix", "appx", "bat", "cmd", "ps1", "lnk", "com", "scr"], "app-window", "ft-app"],
  [["txt", "log", "md", "ini", "cfg", "conf", "json", "xml", "yml", "yaml"], "file-text", "ft-text"],
  [["js", "ts", "py", "go", "rs", "c", "cpp", "h", "cs", "java", "php", "html", "htm", "css", "sh", "sql", "vbs"], "file-code", "ft-code"],
];
