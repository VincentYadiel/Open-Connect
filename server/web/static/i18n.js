// Idioma de la consola: el servidor lo pone en <html lang> (cookie oc_lang o el idioma
// del navegador). El texto de origen está en español en el código; t() lo cambia por el
// del diccionario (i18n-en.js) si la consola está en inglés. {0}, {1}… se reemplazan
// por los argumentos.
"use strict";
const LANG = document.documentElement.lang === "en" ? "en" : "es";
const I18N = LANG === "en" && window.OC_EN ? window.OC_EN : null;

function tFill(s, args) {
  return args.length ? s.replace(/\{(\d+)\}/g, (m, i) => (i < args.length ? String(args[i]) : m)) : s;
}

function t(s, ...args) {
  return tFill(I18N && Object.hasOwn(I18N, s) ? I18N[s] : s, args);
}

// Claves con {n}, como expresiones regulares, para los mensajes del servidor que
// traen datos adentro («la empresa «X» ya existe»).
let tPatterns = null;
function tPatternList() {
  if (tPatterns) return tPatterns;
  const esc = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  // Del más específico al más general; los que son casi solo datos («{0} de {1}») no
  // sirven para mensajes del servidor.
  const literal = (k) => k.replace(/\{\d+\}/g, "").length;
  tPatterns = Object.keys(I18N).filter((k) => /\{\d+\}/.test(k) && literal(k) >= 12)
    .sort((a, b) => literal(b) - literal(a)).map((k) => {
    const order = [];
    const re = new RegExp("^" + k.split(/(\{\d+\})/).map((p) => {
      const m = /^\{(\d+)\}$/.exec(p);
      if (!m) return esc(p);
      order.push(Number(m[1]));
      return "(.+?)";
    }).join("") + "$", "s");
    return { re, order, en: I18N[k] };
  });
  return tPatterns;
}

// tServer traduce un mensaje de error del servidor: exacto, por partes («motivo: detalle»,
// cada parte por separado) o con datos adentro (claves con {n}).
function tServer(msg) {
  if (!I18N || typeof msg !== "string" || !msg) return msg;
  if (Object.hasOwn(I18N, msg)) return I18N[msg];
  const i = msg.indexOf(": ");
  if (i > 0) {
    const head = msg.slice(0, i);
    if (Object.hasOwn(I18N, head)) return I18N[head] + ": " + tServer(msg.slice(i + 2));
  }
  for (const p of tPatternList()) {
    const m = p.re.exec(msg);
    if (m) {
      const args = [];
      p.order.forEach((n, j) => { args[n] = tServer(m[j + 1]); });
      return tFill(p.en, args);
    }
  }
  return msg;
}

// setLang guarda el idioma elegido (un año) y recarga la consola en ese idioma.
function setLang(lang) {
  document.cookie = "oc_lang=" + (lang === "en" ? "en" : "es") + "; path=/; max-age=31536000; samesite=lax" +
    (location.protocol === "https:" ? "; secure" : "");
  location.reload();
}
