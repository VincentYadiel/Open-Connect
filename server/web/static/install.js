// Página de un instalador (/instalar#token): el token viene después del «#», que el
// navegador no manda a ningún servidor; se pone en el formulario al abrir la página.
"use strict";
(() => {
  const tok = location.hash.slice(1);
  const ok = /^[A-Za-z0-9_-]{43}$/.test(tok);
  document.getElementById("inst-token").value = ok ? tok : "";
  document.getElementById("inst-button").disabled = !ok;
  document.getElementById("inst-missing").classList.toggle("hidden", ok);
  // El cambio de idioma no tiene que perder el token.
  for (const a of document.querySelectorAll("a.lang-switch")) a.hash = location.hash;
  // Otro enlace pegado en la misma pestaña.
  addEventListener("hashchange", () => location.reload());
})();
