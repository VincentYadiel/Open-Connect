// Página de ayuda: avisa si la fecha y la hora del equipo están mal. Con el reloj
// muy corrido el certificado del sitio «todavía no vale» (o «ya venció»): el
// formulario y el programa de soporte no pueden conectarse.
"use strict";
(() => {
  const server = Number(document.body.dataset.now);
  if (!server) return;
  const diff = Date.now() - server;
  // Más de 12 horas de diferencia: no es una zona horaria ni un reloj algo atrasado.
  if (Math.abs(diff) < 12 * 3600 * 1000) return;
  const p = document.getElementById("clock-warn");
  if (!p) return;
  // El texto viene de la página, ya en su idioma: {0} la fecha del equipo, {1} la de hoy.
  const fmt = (ms) => new Date(ms).toLocaleDateString(document.documentElement.lang, { day: "numeric", month: "long", year: "numeric" });
  p.textContent = p.dataset.msg.replace("{0}", fmt(Date.now())).replace("{1}", fmt(server));
  p.classList.remove("hidden");
})();
