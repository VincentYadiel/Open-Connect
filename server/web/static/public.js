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
  const fmt = (ms) => new Date(ms).toLocaleDateString("es", { day: "numeric", month: "long", year: "numeric" });
  p.textContent = "La fecha de este equipo no es correcta (dice " + fmt(Date.now()) + "; hoy es " + fmt(server) +
    "). Corrígela en la configuración de fecha y hora de Windows y vuelve a abrir esta página: " +
    "si no, la descarga y la conexión van a fallar.";
  p.classList.remove("hidden");
})();
