// Consola del técnico de Open Connect. Sin framework ni build.
// Regla: los datos que vienen del servidor (nombres, hostname, notas…) se muestran
// siempre como texto (textContent o nodos de texto), nunca como HTML.
"use strict";

const $ = (id) => document.getElementById(id);

/** Crea un elemento. props: {class, text, icon, title, on: {click: fn}, attrs: {}}. */
function el(tag, props = {}, ...kids) {
  const e = document.createElement(tag);
  if (props.class) e.className = props.class;
  if (props.text !== undefined) e.textContent = props.text;
  if (props.icon) {
    e.prepend(icon(props.icon));
    e.classList.add("has-ic");
    if (!props.text) e.classList.add("icon-only");
  }
  if (props.title) e.title = props.title;
  for (const [k, v] of Object.entries(props.attrs || {})) e.setAttribute(k, v);
  for (const [k, fn] of Object.entries(props.on || {})) e.addEventListener(k, fn);
  for (const k of kids) if (k !== null && k !== undefined) e.append(k);
  return e;
}

const STATE_LABELS = {
  waiting: t("esperando al cliente"),
  pending: t("esperando código"),
  redeemed: t("programa descargado"),
  agent_connected: t("esperando permiso"),
  consented: t("permiso dado"),
  active: t("activa"),
  ended: t("terminada"),
  expired: t("vencida"),
};
const stateLabel = (s) => STATE_LABELS[s] || s;
const LIVE = new Set(["pending", "redeemed", "agent_connected", "consented", "active"]);
const CONNECTED = new Set(["agent_connected", "consented", "active"]);

const EVENT_LABELS = {
  code_created: t("Código creado"),
  code_redeemed: t("El cliente descargó el programa"),
  agent_handshake: t("El programa se identificó"),
  agent_connected: t("El programa se conectó"),
  consent_granted: t("El cliente dio permiso"),
  consent_denied: t("El cliente rechazó el permiso"),
  console_connected: t("Visor abierto"),
  console_disconnected: t("Visor cerrado"),
  session_active: t("Sesión activa"),
  session_ended: t("Sesión terminada"),
  device_connect: t("El técnico pidió conectar al equipo"),
  device_sas: "Ctrl+Alt+Supr",
  clipboard_to_device: t("El técnico pegó texto en el equipo"),
  clipboard_from_device: t("Texto copiado en el equipo (le llegó al técnico)"),
};

const EVENT_ICONS = {
  code_created: "hash",
  code_redeemed: "download",
  agent_handshake: "device-desktop",
  agent_connected: "plug-connected",
  consent_granted: "circle-check",
  consent_denied: "circle-x",
  console_connected: "eye",
  console_disconnected: "eye-off",
  session_active: "plug-connected",
  session_ended: "player-stop",
  device_connect: "plug-connected",
  device_sas: "keyboard",
  clipboard_to_device: "clipboard",
  clipboard_from_device: "clipboard",
};

const END_REASONS = {
  operator: t("la terminó el técnico"),
  agent_ended: t("la cortó el cliente"),
  agent_disconnected: t("se desconectó el equipo"),
  consent_denied: t("el cliente rechazó el permiso"),
  code_expired: t("el código venció"),
  agent_never_connected: t("el programa nunca se conectó"),
  server_restart: t("se reinició el servidor"),
  server_shutdown: t("se reinició el servidor"),
  timeout: t("el equipo dejó de responder"),
  slow_peer: t("conexión demasiado lenta"),
  protocol_error: t("error de protocolo"),
  device_offline: t("el equipo no estaba en línea"),
  device_no_user: t("nadie tenía la sesión de Windows iniciada"),
  device_launch_failed: t("el equipo no pudo abrir la sesión"),
  device_uninstalled: t("se desinstaló ") + document.body.dataset.brand + t(" del equipo"),
};

// ---------- Estado ----------

const st = {
  me: null,
  clients: [],
  companies: [], // [{id, name, pcs}]
  sessions: [],
  devices: [],
  latest: null,
  page: "panel", // panel | equipos | sesiones | empresas | pc | usuarios | cuenta | marca
  pcId: null,
  hash: "#/",
  newCode: null, // {id, code, until}
  detailId: null,
  // Filtros y orden de cada lista (se conservan al cambiar de página).
  // company: "*" todas, "" sin empresa, o el nombre de una.
  dev: { q: "", company: "*", status: "active", sort: "name", dir: 1, sel: new Set() },
  ses: { q: "", company: "*", state: "all", sort: "created", dir: -1 },
  emp: { q: "", sort: "name", dir: 1 },
  usr: { q: "", sort: "name", dir: 1 },
  pcTab: "sesiones", // pestaña de la página de una PC: sesiones | procesos | servicios | terminal
};
let pollTimer = null;
let countdownTimer = null;

// ---------- API ----------

async function api(method, path, body) {
  const opts = { method, headers: {}, credentials: "same-origin" };
  if (body !== undefined) {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  const res = await fetch(path, opts);
  let data = null;
  if (res.status !== 204) {
    try { data = await res.json(); } catch { data = null; }
  }
  if (res.status === 401 && !path.startsWith("/api/auth/") && !path.startsWith("/api/setup")) {
    showLogin();
    throw new Error(t("Tu sesión venció. Vuelve a entrar."));
  }
  if (!res.ok) {
    const err = new Error(tServer(data && data.error) || ("error " + res.status));
    err.data = data; // p. ej. la huella SFTP de los respaldos
    throw err;
  }
  return data;
}

// ---------- Utilidades de formato ----------

const fold = (s) => (s || "").normalize("NFD").replace(/[̀-ͯ]/g, "").toLowerCase();
const cmp = (a, b) => (a < b ? -1 : a > b ? 1 : 0);

function fmtStart(iso) {
  const d = new Date(iso);
  const today = new Date();
  const hm = d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  if (d.toDateString() === today.toDateString()) return hm;
  return d.toLocaleDateString([], { day: "2-digit", month: "2-digit" }) + " " + hm;
}

function fmtDuration(s) {
  if (!s.agent_connected_at) return "—";
  const from = new Date(s.agent_connected_at);
  const to = s.ended_at ? new Date(s.ended_at) : new Date();
  const sec = Math.max(0, Math.round((to - from) / 1000));
  const h = Math.floor(sec / 3600), m = Math.floor((sec % 3600) / 60), r = sec % 60;
  if (h) return t("{0} h {1} min", h, m);
  if (m) return t("{0} min {1} s", m, r);
  return t("{0} s", r);
}

function fmtSeen(iso) {
  if (!iso) return "—";
  const d = new Date(iso);
  const today = new Date();
  const hm = d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  if (d.toDateString() === today.toDateString()) return t("hoy ") + hm;
  return d.toLocaleDateString([], { day: "2-digit", month: "2-digit", year: "2-digit" }) + " " + hm;
}

const clientLabel = (s) => [s.client_company, s.client_name].filter(Boolean).join(" · ");
/** Nombre de la PC de una sesión («(eliminada)» si se eliminó; el historial queda). */
const pcName = (s) => (s.client_name ? s.client_name + (s.client_deleted ? t(" (eliminada)") : "") : t("Sin PC"));

function badge(state, s) {
  // Una sesión de un equipo instalado no tiene código: "redeemed" es "conectando".
  const text = s && s.device_id && state === "redeemed" ? t("conectando") : stateLabel(state);
  return el("span", { class: "badge " + state, text });
}

function deviceStatus(d) {
  if (!d) return ["", t("Sin agente")];
  if (d.revoked_at) return ["revoked", t("Revocado")];
  if (d.live_session_id) return ["busy", t("Conectado")];
  if (d.online) return ["online", t("En línea")];
  return ["", t("Desconectado")];
}

/** Compara versiones a.b.c (negativo si a < b). */
function cmpVersion(a, b) {
  const pa = String(a || "0").split(".").map(Number), pb = String(b || "0").split(".").map(Number);
  for (let i = 0; i < 3; i++) if ((pa[i] || 0) !== (pb[i] || 0)) return (pa[i] || 0) - (pb[i] || 0);
  return 0;
}
// Primera versión del agente que se muda sola de dominio.
const MOVE_MIN_VERSION = "0.11.0";

const outdated = (d) => Boolean(st.latest && d && !d.revoked_at && d.agent_version && d.agent_version !== st.latest);

/** El equipo vigente de una PC (el no revocado más reciente; si no hay, el último revocado). */
function deviceOf(clientId) {
  const list = st.devices.filter((d) => d.client_id === clientId);
  return list.find((d) => !d.revoked_at) || list.sort((a, b) => cmp(b.enrolled_at, a.enrolled_at))[0] || null;
}

/** Nombres de las empresas (en orden) y "" al final si hay PCs sin empresa. */
function companies() {
  const names = st.companies.map((c) => c.name);
  if (st.clients.some((c) => !c.company)) names.push("");
  return names;
}

const companyByName = (name) => st.companies.find((c) => c.name === name) || null;

/** Llena el filtro de empresa ("*" = todas) y devuelve el valor que quedó elegido. */
function companyOptions(selectEl, value, allLabel) {
  const opts = [el("option", { text: allLabel, attrs: { value: "*" } })];
  for (const c of companies()) opts.push(el("option", { text: c || t("Sin empresa"), attrs: { value: c } }));
  selectEl.replaceChildren(...opts);
  selectEl.value = value;
  if (selectEl.value !== value) selectEl.value = "*";
  return selectEl.value;
}

// ---------- Login ----------

function showLogin() {
  stopPolling();
  // (idle se declara más abajo, pero showLogin solo corre después de cargar todo.)
  if (idle.expired || (st.me && Date.now() - idle.last >= idleLimit() - 5000)) {
    showLoginNote(t("Se cerró la sesión por inactividad. Vuelve a entrar."));
  }
  idle.expired = false;
  idleHideWarning();
  closeViewer(true);
  $("view-app").classList.add("hidden");
  $("view-viewer").classList.add("hidden");
  $("view-setup").classList.add("hidden");
  $("view-account-setup").classList.add("hidden");
  st.me = null;
  $("view-login").classList.remove("hidden");
}

// ---------- Primer arranque ----------

function showSetup() {
  $("view-login").classList.add("hidden");
  $("view-setup").classList.remove("hidden");
}

$("setup-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const f = ev.target;
  $("setup-error").textContent = "";
  const step2 = !$("setup-step2").classList.contains("hidden");
  const base = { code: f.code.value.trim(), username: f.username.value.trim().toLowerCase() };
  try {
    if (!step2) {
      if (f.password.value !== f.password2.value) throw new Error(t("Las contraseñas no coinciden."));
      const r = await api("POST", "/api/setup/begin", base);
      showTOTPSecret("setup", r);
      $("setup-account").textContent = base.username;
      $("setup-uri").href = r.uri;
      $("setup-step1").classList.add("hidden");
      $("setup-step2").classList.remove("hidden");
      f.totp.required = true;
      f.totp.focus();
      return;
    }
    await api("POST", "/api/setup", { ...base, name: f.name.value.trim(), password: f.password.value, totp: f.totp.value.trim() });
    const user = base.username;
    f.reset();
    showLogin();
    $("login-form").username.value = user;
    $("login-error").textContent = "";
    $("login-form").password.focus();
    showLoginNote(t("Administrador creado. Entra con tu contraseña y un código nuevo de la app."));
  } catch (e) {
    $("setup-error").textContent = e.message;
  }
});

function showLoginNote(text) {
  let p = $("login-note");
  if (!p) {
    p = el("p", { class: "muted small", attrs: { id: "login-note" } });
    $("login-form").insertBefore(p, $("login-form").querySelector("label"));
  }
  p.textContent = text;
}

$("login-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const f = ev.target;
  $("login-error").textContent = "";
  try {
    const me = await api("POST", "/api/auth/login", {
      username: f.username.value.trim().toLowerCase(),
      password: f.password.value,
      totp: f.totp.value.trim(),
    });
    f.reset();
    loggedIn(me);
  } catch (e) {
    $("login-error").textContent = e.message;
  }
});

$("logout").addEventListener("click", async () => {
  try { await api("POST", "/api/auth/logout"); } catch { /* igual se sale */ }
  showLogin();
});

$("user-btn").addEventListener("click", (ev) => {
  ev.stopPropagation();
  $("user-menu").classList.toggle("hidden");
});

async function loggedIn(me) {
  if (!me.role) {
    try { me = await api("GET", "/api/me"); } catch { /* se usa lo que haya */ }
  }
  if (me.setup_required) {
    showAccountSetup(me);
    return;
  }
  st.me = me;
  idle.last = idle.lastPing = Date.now();
  $("nav-usuarios").classList.toggle("hidden", me.role !== "admin");
  $("nav-marca").classList.toggle("hidden", me.role !== "admin");
  $("nav-avisos").classList.toggle("hidden", me.role !== "admin");
  $("nav-seguridad").classList.toggle("hidden", me.role !== "admin");
  $("nav-respaldos").classList.toggle("hidden", me.role !== "admin");
  const name = me.display_name || me.username;
  $("who").textContent = name;
  $("avatar").textContent = name.trim().slice(0, 1);
  $("view-login").classList.add("hidden");
  $("view-app").classList.remove("hidden");
  route();
}

// Barra lateral contraíble (se recuerda en este navegador).
function setSideCollapsed(on) {
  $("view-app").classList.toggle("side-collapsed", on);
  $("side-toggle").setAttribute("aria-label", on ? t("Expandir el menú") : t("Contraer el menú"));
  try { localStorage.setItem("oc.side", on ? "1" : "0"); } catch { /* sin almacenamiento */ }
}
$("side-toggle").addEventListener("click", () => setSideCollapsed(!$("view-app").classList.contains("side-collapsed")));
try { setSideCollapsed(localStorage.getItem("oc.side") === "1"); } catch { /* sin almacenamiento */ }

// ---------- Rutas (#/…) ----------

function route() {
  if (!st.me) return;
  const h = location.hash || "#/";
  let m;
  if ((m = h.match(/^#\/ver\/([0-9a-f-]{36})$/))) {
    openViewer(m[1]);
    return;
  }
  closeViewer(false);
  let page = "panel", pcId = null;
  if ((m = h.match(/^#\/(?:pc|cliente)\/(\d+)$/))) { page = "pc"; pcId = Number(m[1]); }
  else if (h === "#/equipos") page = "equipos";
  else if (h === "#/sesiones" || h === "#/sin-cliente") page = "sesiones";
  else if (h === "#/empresas") page = "empresas";
  else if (h === "#/usuarios") page = "usuarios";
  else if (h === "#/marca") page = "marca";
  else if (h === "#/avisos") page = "avisos";
  else if (h === "#/seguridad") page = "seguridad";
  else if (h === "#/respaldos") page = "respaldos";
  else if (h === "#/cuenta") page = "cuenta";
  const changed = page !== st.page || pcId !== st.pcId || !$("page").firstChild;
  st.page = page;
  st.pcId = pcId;
  st.hash = h;
  for (const a of document.querySelectorAll(".side-item")) {
    a.classList.toggle("selected", a.dataset.nav === page || (page === "pc" && a.dataset.nav === "equipos"));
  }
  $("view-viewer").classList.add("hidden");
  $("view-app").classList.remove("hidden");
  if (changed) {
    closeRowMenu();
    stopProcesses();
    closeTerminal();
    PAGES[page].mount();
  }
  refresh();
  startPolling();
}
window.addEventListener("hashchange", route);

function listHash() { return st.hash || "#/"; }

function startPolling() {
  stopPolling();
  pollTimer = setInterval(() => { if (!document.hidden) refresh(); }, 4000);
}
function stopPolling() {
  if (pollTimer) clearInterval(pollTimer);
  pollTimer = null;
}

// ---------- Carga ----------

async function refresh() {
  try {
    const q = st.page === "pc" ? "?client=" + st.pcId : "";
    const [clients, companyList, sessions, devices, latest] = await Promise.all([
      api("GET", "/api/clients"),
      api("GET", "/api/companies"),
      api("GET", "/api/sessions" + q),
      api("GET", "/api/devices"),
      api("GET", "/api/agent/latest").catch(() => null),
    ]);
    st.latest = latest ? latest.version : null;
    st.clients = clients;
    st.companies = companyList;
    st.sessions = sessions;
    st.devices = devices;
    if ($("list-error").dataset.kind !== "info") $("list-error").textContent = "";
  } catch (e) {
    showMsg(e.message);
    return;
  }
  const active = st.devices.filter((d) => !d.revoked_at);
  $("nav-count-equipos").textContent = active.length ? String(active.filter((d) => d.online).length) + "/" + active.length : "";
  const live = st.clients.reduce((n, c) => n + c.live_sessions, 0);
  $("nav-count-sesiones").textContent = live ? String(live) : "";
  $("side-version").textContent = st.latest ? t("Agente publicado: ") + st.latest : "";
  PAGES[st.page].update();
  checkNewCode();
  if (st.detailId) renderDetail(st.detailId);
}

/** Mensaje arriba de la página: kind "info" se queda hasta el próximo mensaje. */
function showMsg(text, kind) {
  const p = $("list-error");
  p.textContent = text || "";
  p.dataset.kind = kind || "";
  p.classList.toggle("info", kind === "info");
}

function setTitle(title, sub) {
  $("list-title").textContent = title;
  $("list-subtitle").textContent = sub || "";
}

// ---------- Tablas ----------

/**
 * Tabla con encabezados ordenables. cols: [{key, label, sort?: bool, cls?}].
 * state: objeto con sort/dir; onSort se llama al cambiar el orden.
 */
function makeTable(bodyId, cols, state, onSort) {
  const head = el("tr", {}, ...cols.map((c) => {
    const cls = (c.cls || (c.key === "act" ? "actions" : "")) + (c.sort ? " sortable" : "");
    const th = el("th", { class: cls.trim(), text: c.label || "" });
    if (c.check) th.append(c.check);
    if (c.sort) {
      th.dataset.key = c.key;
      th.addEventListener("click", () => {
        if (state.sort === c.key) state.dir = -state.dir;
        else { state.sort = c.key; state.dir = c.desc || c.key === "created" || c.key === "seen" ? -1 : 1; }
        onSort();
      });
    }
    return th;
  }));
  const table = el("table", { class: "grid" }, el("thead", {}, head), el("tbody", { attrs: { id: bodyId } }));
  return el("div", { class: "table-wrap" }, table);
}

function markSort(wrap, state) {
  for (const th of wrap.querySelectorAll("th.sortable")) {
    th.classList.toggle("sort-asc", th.dataset.key === state.sort && state.dir > 0);
    th.classList.toggle("sort-desc", th.dataset.key === state.sort && state.dir < 0);
  }
}

function emptyRow(colspan, text) {
  return el("tr", {}, el("td", { class: "empty", text, attrs: { colspan: String(colspan) } }));
}

// Menú de acciones de una fila (⋯).
function openRowMenu(btn, items) {
  const menu = $("row-menu");
  menu.replaceChildren(...items.map(([label, fn, cls]) => el("button", {
    class: cls || "", text: label, attrs: { type: "button", role: "menuitem" },
    on: { click: (ev) => { ev.stopPropagation(); closeRowMenu(); fn(); } },
  })));
  menu.classList.remove("hidden");
  const r = btn.getBoundingClientRect();
  const w = menu.offsetWidth, h = menu.offsetHeight;
  menu.style.left = Math.max(8, Math.min(window.innerWidth - w - 8, r.right - w)) + "px";
  menu.style.top = (r.bottom + h + 8 > window.innerHeight ? r.top - h - 4 : r.bottom + 4) + "px";
}
function closeRowMenu() { $("row-menu").classList.add("hidden"); }
$("main").addEventListener("scroll", closeRowMenu);

function moreButton(items) {
  return el("button", {
    class: "ghost sm more", icon: "dots", title: t("Más acciones"), attrs: { type: "button", "aria-haspopup": "true", "aria-label": t("Más acciones") },
    on: { click: (ev) => { ev.stopPropagation(); openRowMenu(ev.currentTarget, items()); } },
  });
}

function sessionActions(s) {
  const td = el("td", { class: "actions" });
  if (LIVE.has(s.state)) {
    td.append(el("button", {
      class: "primary sm", text: t("Ver"), icon: "eye", attrs: { type: "button" },
      on: { click: (ev) => { ev.stopPropagation(); location.hash = "#/ver/" + s.id; } },
    }));
    td.append(el("button", {
      class: "ghost sm", text: t("Terminar"), icon: "player-stop", attrs: { type: "button" },
      on: { click: (ev) => { ev.stopPropagation(); endSession(s.id); } },
    }));
  }
  return td;
}

function sessionRow(s, opts) {
  const cells = [
    el("td", {}, badge(s.state, s)),
    el("td", { text: fmtStart(s.created_at) }),
    el("td", { class: "col-dur", text: fmtDuration(s) }),
  ];
  if (!opts || !opts.hidePc) {
    cells.push(el("td", {}, el("span", { class: "name", text: pcName(s) }),
      el("span", { class: "sub", text: s.client_company || "" })));
  }
  cells.push(
    el("td", {}, s.platform === "android" ? el("span", { class: "plat", icon: "device-mobile", title: t("Teléfono Android") }) : null,
      s.platform === "macos" ? el("span", { class: "plat plat-mac", title: t("Mac") }, "Mac") : null,
      el("span", { text: s.agent_hostname || "—" }),
      s.agent_username ? el("span", { class: "sub", text: s.agent_username }) : null),
    el("td", { class: "note", text: s.note || (s.device_id ? t("Acceso desatendido") : "") }),
    el("td", { class: "col-op", text: s.operator_name || "" }),
    sessionActions(s));
  return el("tr", { class: "clickable" + (st.detailId === s.id ? " selected" : ""), on: { click: () => openDetail(s.id) } }, ...cells);
}

const SESSION_COLS = (hidePc) => [
  { key: "state", label: t("Estado"), sort: true },
  { key: "created", label: t("Inicio"), sort: true },
  { key: "duration", label: t("Duración"), cls: "col-dur" },
  ...(hidePc ? [] : [{ key: "pc", label: "PC", sort: true }]),
  { key: "host", label: t("Equipo y usuario"), sort: true },
  { key: "note", label: t("Nota") },
  { key: "op", label: t("Técnico"), sort: true, cls: "col-op" },
  { key: "act", label: "" },
];

function sortSessions(list, state) {
  const key = {
    state: (s) => (LIVE.has(s.state) ? 0 : 1) + s.state,
    created: (s) => s.created_at,
    pc: (s) => fold(clientLabel(s)),
    host: (s) => fold(s.agent_hostname),
    op: (s) => fold(s.operator_name),
  }[state.sort] || ((s) => s.created_at);
  return list.slice().sort((a, b) => state.dir * cmp(key(a), key(b)));
}

// ---------- Página: Panel ----------

function statCard(label, value, sub, href, ic) {
  const v = el("div", { class: "v", text: value });
  if (sub) v.append(" ", el("small", { text: sub }));
  const k = el("div", { class: "k", text: label });
  if (ic) k.prepend(icon(ic));
  return el(href ? "a" : "div", { class: "stat", attrs: href ? { href } : {} }, k, v);
}

const pagePanel = {
  mount() {
    setTitle(t("Panel"), t("Resumen de equipos y sesiones"));
    $("page").replaceChildren(
      el("div", { class: "stats", attrs: { id: "panel-stats" } }),
      el("div", { class: "panel-cols" },
        el("section", {},
          el("h2", { class: "section-title" }, el("span", { text: t("Sesiones recientes") }), el("a", { text: t("Ver todas"), attrs: { href: "#/sesiones" } })),
          el("div", { class: "table-wrap" }, el("table", { class: "grid" },
            el("thead", {}, el("tr", {}, ...[t("Estado"), t("Inicio"), "PC", ""].map((h) => el("th", { text: h })))),
            el("tbody", { attrs: { id: "recent-body" } })))),
        el("section", {},
          el("h2", { class: "section-title" }, el("span", { text: t("Equipos") }), el("a", { text: t("Ver todos"), attrs: { href: "#/equipos" } })),
          el("div", { class: "table-wrap" }, el("table", { class: "grid" },
            el("thead", {}, el("tr", {}, ...[t("Estado"), "PC", t("Última conexión"), ""].map((h) => el("th", { text: h })))),
            el("tbody", { attrs: { id: "panel-devices" } }))))));
  },
  update() {
    const active = st.devices.filter((d) => !d.revoked_at);
    const online = active.filter((d) => d.online).length;
    const live = st.sessions.filter((s) => LIVE.has(s.state)).length;
    const old = active.filter(outdated).length;
    $("panel-stats").replaceChildren(
      statCard(t("Equipos en línea"), String(online), t("de ") + active.length, "#/equipos", "device-desktop"),
      statCard(t("Sesiones en curso"), String(live), "", "#/sesiones", "plug-connected"),
      statCard(t("Empresas"), String(st.companies.length), "", "#/empresas", "building"),
      statCard(t("Agente publicado"), st.latest || "—", !st.latest ? t("sin publicar") : old ? old + t(" por actualizar") : active.length ? t("todos al día") : "", "#/equipos", "rocket"));
    const recent = st.sessions.slice(0, 7).map((s) => el("tr", { class: "clickable", on: { click: () => openDetail(s.id) } },
      el("td", {}, badge(s.state, s)), el("td", { text: fmtStart(s.created_at) }),
      el("td", {}, el("span", { class: "name", text: pcName(s) }), el("span", { class: "sub", text: s.client_company || "" })),
      sessionActions(s)));
    $("recent-body").replaceChildren(...(recent.length ? recent : [emptyRow(4, t("Todavía no hay sesiones."))]));
    const devs = active.slice().sort((a, b) => (b.online - a.online) || cmp(b.last_seen_at || "", a.last_seen_at || "")).slice(0, 7)
      .map((d) => {
        const [cls, label] = deviceStatus(d);
        return el("tr", { class: "clickable", on: { click: () => { location.hash = "#/pc/" + d.client_id; } } },
          el("td", {}, el("span", { class: "dot " + cls }), label),
          el("td", {}, el("span", { class: "name", text: d.client_name }), el("span", { class: "sub", text: d.client_company || "" })),
          el("td", { text: d.online ? t("ahora") : fmtSeen(d.last_seen_at) }),
          el("td", { class: "actions" }, connectButton(d)));
      });
    $("panel-devices").replaceChildren(...(devs.length ? devs : [emptyRow(4, t("Todavía no hay equipos instalados."))]));
  },
};

// ---------- Página: Equipos ----------

function connectButton(d) {
  const b = el("button", {
    class: "primary sm", text: t("Conectar"), icon: "plug-connected", attrs: { type: "button" },
    on: { click: (ev) => { ev.stopPropagation(); connectDevice(d); } },
  });
  b.disabled = !d.online && !d.live_session_id;
  return b;
}

function deviceMenu(d) {
  const items = [];
  const c = st.clients.find((x) => x.id === d.client_id);
  if (outdated(d) && d.online && !d.updating) items.push(["Actualizar a " + st.latest, () => updateDevice(d)]);
  if (c) items.push(["Editar PC y notas", () => openClientDialog(c)]);
  items.push([t("Mover a otra empresa"), () => openMoveDialog([d.client_id], d.client_name, d.client_company || "")]);
  items.push([t("Ver ficha"), () => { location.hash = "#/pc/" + d.client_id; }]);
  if (!d.revoked_at) items.push([t("Revocar acceso"), () => revokeDevice(d), "danger-text"]);
  items.push(["Eliminar PC", () => deleteClient({ id: d.client_id, name: d.client_name }, Boolean(!d.revoked_at)), "danger-text"]);
  return items;
}

function filteredDevices() {
  const f = st.dev, q = fold(f.q);
  let list = st.devices.filter((d) => {
    if (f.status === "revoked" ? !d.revoked_at : d.revoked_at) return false;
    if (f.status === "online" && !d.online) return false;
    if (f.status === "offline" && d.online) return false;
    if (f.status === "outdated" && !outdated(d)) return false;
    if (f.company !== "*" && (d.client_company || "") !== f.company) return false;
    if (q && ![d.client_name, d.hostname, d.client_company, d.win_user].some((v) => fold(v).includes(q))) return false;
    return true;
  });
  const key = {
    name: (d) => fold(d.client_name),
    status: (d) => (d.live_session_id ? 0 : d.online ? 1 : 2),
    user: (d) => fold(d.win_user),
    seen: (d) => (d.online ? "9" : d.last_seen_at || ""),
    version: (d) => d.agent_version || "",
  }[f.sort] || ((d) => fold(d.client_name));
  return list.sort((a, b) => f.dir * cmp(key(a), key(b)) || cmp(fold(a.client_name), fold(b.client_name)));
}

// Empresas plegadas en Equipos (se recuerdan en este navegador; "" = sin empresa).
const collapsed = new Set();
try { for (const k of JSON.parse(localStorage.getItem("oc.groups") || "[]")) if (typeof k === "string") collapsed.add(k); } catch { /* sin almacenamiento */ }

function toggleGroup(name) {
  if (collapsed.has(name)) collapsed.delete(name); else collapsed.add(name);
  try { localStorage.setItem("oc.groups", JSON.stringify([...collapsed])); } catch { /* sin almacenamiento */ }
  pageEquipos.update();
}

/** Acciones de una empresa (menú ⋯ en Equipos y Empresas). */
function companyMenu(k) {
  return [
    [t("Nueva sesión para esta empresa"), () => openSessionDialog({ company: k.name })],
    [t("Instaladores"), () => openInstallersDialog(k)],
    [t("Asignar equipos"), () => openAssignDialog(k)],
    [t("Renombrar"), () => openCompanyDialog(k)],
    [t("Borrar empresa"), () => deleteCompany(k), "danger-text"],
  ];
}

/** Fila de título de una empresa en Equipos: se pliega con un clic. */
function groupRow(name, devs, colspan) {
  const k = companyByName(name);
  const closed = collapsed.has(name);
  const online = devs.filter((d) => d.online).length;
  const label = name || t("Sin empresa");
  const actions = el("span", { class: "group-actions" },
    el("button", {
      class: "link", text: t("Nueva sesión"), attrs: { type: "button" },
      on: { click: (ev) => { ev.stopPropagation(); openSessionDialog({ company: name }); } },
    }));
  if (k) {
    actions.append(
      el("button", { class: "link", text: t("Instalador"), attrs: { type: "button" }, on: { click: (ev) => { ev.stopPropagation(); openInstallersDialog(k); } } }),
      el("button", { class: "link", text: t("Asignar equipos"), attrs: { type: "button" }, on: { click: (ev) => { ev.stopPropagation(); openAssignDialog(k); } } }),
      moreButton(() => companyMenu(k)));
  }
  return el("tr", { class: "group-row", attrs: { "data-company": name }, on: { click: () => toggleGroup(name) } },
    el("td", { attrs: { colspan: String(colspan) } },
      el("div", { class: "group-head" },
        el("button", {
          class: "group-toggle", icon: closed ? "chevron-right" : "chevron-down",
          attrs: { type: "button", "aria-expanded": String(!closed), "aria-label": (closed ? t("Mostrar") : t("Ocultar")) + t(" los equipos de ") + label },
          on: { click: (ev) => { ev.stopPropagation(); toggleGroup(name); } },
        }),
        icon("building"),
        el("span", { class: "group-name", text: label }),
        el("span", { class: "group-count", text: devs.length ? t("{0} equipo{1} · {2} en línea", devs.length, devs.length === 1 ? "" : "s", online) : t("sin equipos") }),
        actions)));
}

function deviceRow(d) {
  const f = st.dev;
  const [cls, label] = deviceStatus(d);
  const check = el("input", { attrs: { type: "checkbox", "aria-label": t("Seleccionar ") + d.client_name } });
  check.checked = f.sel.has(d.id);
  check.disabled = Boolean(d.revoked_at);
  check.addEventListener("click", (ev) => ev.stopPropagation());
  check.addEventListener("change", () => { if (check.checked) f.sel.add(d.id); else f.sel.delete(d.id); pageEquipos.update(); });
  const ver = el("td", { text: d.agent_version || "—" });
  if (d.updating) ver.append(el("span", { class: "tag", text: t("actualizando…") }));
  else if (outdated(d)) ver.append(el("span", { class: "tag", text: t("hay ") + st.latest }));
  const actions = el("td", { class: "actions" });
  if (!d.revoked_at) actions.append(connectButton(d), moreButton(() => deviceMenu(d)));
  return el("tr", { class: "clickable device-row" + (d.revoked_at ? " revoked" : ""), on: { click: () => { location.hash = "#/pc/" + d.client_id; } } },
    el("td", { class: "check" }, check),
    el("td", {}, el("span", { class: "name", text: d.client_name }),
      d.hostname !== d.client_name ? el("span", { class: "sub", text: d.hostname }) : null),
    el("td", {}, el("span", { class: "dot " + cls }), label),
    el("td", { text: d.win_user || "—" }),
    el("td", { text: d.online ? t("ahora") : fmtSeen(d.last_seen_at) }),
    ver,
    actions);
}

const pageEquipos = {
  mount() {
    setTitle(t("Equipos"), t("PCs con ") + document.body.dataset.brand + t(" instalado, por empresa"));
    const f = st.dev;
    f.sel.clear();
    const search = el("input", { class: "search", attrs: { type: "search", placeholder: t("Buscar por PC, equipo, empresa o usuario"), value: f.q } });
    search.value = f.q;
    search.addEventListener("input", () => { f.q = search.value; pageEquipos.update(); });
    const company = el("select", { attrs: { id: "dev-company", "aria-label": t("Empresa") } });
    company.addEventListener("change", () => { f.company = company.value; pageEquipos.update(); });
    const status = el("select", { attrs: { "aria-label": t("Estado") } },
      ...[["active", t("Todos (sin revocados)")], ["online", t("En línea")], ["offline", t("Desconectados")], ["outdated", t("Por actualizar")], ["revoked", t("Revocados")]]
        .map(([v, t]) => el("option", { text: t, attrs: { value: v } })));
    status.value = f.status;
    status.addEventListener("change", () => { f.status = status.value; f.sel.clear(); pageEquipos.update(); });
    const all = el("input", { attrs: { type: "checkbox", "aria-label": t("Seleccionar todos"), id: "dev-all" } });
    all.addEventListener("change", () => {
      f.sel.clear();
      if (all.checked) for (const d of filteredDevices()) if (!d.revoked_at) f.sel.add(d.id);
      pageEquipos.update();
    });
    const wrap = makeTable("devices-body", [
      { key: "check", cls: "check", check: all },
      { key: "name", label: "PC", sort: true },
      { key: "status", label: t("Estado"), sort: true },
      { key: "user", label: t("Usuario"), sort: true },
      { key: "seen", label: t("Última conexión"), sort: true },
      { key: "version", label: t("Versión"), sort: true },
      { key: "act", label: "" },
    ], f, () => pageEquipos.update());
    wrap.id = "devices-wrap";
    wrap.classList.add("grouped");
    $("page").replaceChildren(
      el("p", { class: "move-note hidden", attrs: { id: "move-note", role: "status" } }),
      el("div", { class: "toolbar" }, search, company, status, el("span", { class: "count-note", attrs: { id: "dev-count" } })),
      el("div", { class: "bulk hidden", attrs: { id: "dev-bulk" } }),
      wrap);
  },
  update() {
    const f = st.dev;
    // Mudanza de dominio: equipos que todavía se conectan por un nombre viejo.
    const moving = st.devices.filter((d) => !d.revoked_at && d.moving);
    const note = $("move-note");
    note.classList.toggle("hidden", moving.length === 0);
    if (moving.length) {
      const old = [...new Set(moving.map((d) => d.last_host))].join(", ");
      const stuck = moving.filter((d) => cmpVersion(d.agent_version, MOVE_MIN_VERSION) < 0).length;
      note.textContent = (moving.length === 1 ? t("1 equipo todavía se conecta") : moving.length + t(" equipos todavía se conectan")) +
        t(" por el nombre viejo del servidor (") + old + t("). Se mudan solos al conectarse") +
        (stuck ? "; " + stuck + t(" tiene(n) un agente anterior a la ") + MOVE_MIN_VERSION + t(": actualízalo(s) para que se muden") : "") +
        t(". Cuando no quede ninguno, puedes quitar el nombre viejo (OC_DROP_ALIASES=1 al reinstalar).");
    }
    f.company = companyOptions($("dev-company"), f.company, t("Todas las empresas"));
    const list = filteredDevices();
    for (const id of [...f.sel]) if (!list.some((d) => d.id === id && !d.revoked_at)) f.sel.delete(id);
    markSort($("devices-wrap"), f);
    $("dev-count").textContent = list.length === 1 ? t("1 equipo") : list.length + t(" equipos");
    $("dev-all").checked = list.length > 0 && list.every((d) => d.revoked_at || f.sel.has(d.id));
    // Un grupo por empresa (también las vacías, salvo que se esté buscando o filtrando
    // por estado) y «Sin empresa» al final si tiene equipos.
    const names = st.companies.map((c) => c.name);
    for (const d of list) if (d.client_company && !names.includes(d.client_company)) names.push(d.client_company);
    if (list.some((d) => !d.client_company)) names.push("");
    const showEmpty = !f.q && f.status === "active";
    const rows = [];
    for (const name of names) {
      if (f.company !== "*" && name !== f.company) continue;
      const devs = list.filter((d) => (d.client_company || "") === name);
      if (!devs.length && !showEmpty) continue;
      rows.push(groupRow(name, devs, 7));
      if (!collapsed.has(name)) rows.push(...devs.map(deviceRow));
    }
    $("devices-body").replaceChildren(...(rows.length ? rows : [emptyRow(7, st.devices.length || st.companies.length
      ? t("Ningún equipo coincide con el filtro.")
      : t("Todavía no hay empresas ni equipos. Crea una empresa y después una sesión con código para ella: al abrir el programa, la PC queda instalada en esa empresa."))]));
    // Acciones sobre los seleccionados.
    const sel = list.filter((d) => f.sel.has(d.id));
    const bulk = $("dev-bulk");
    bulk.classList.toggle("hidden", sel.length === 0);
    if (sel.length) {
      const upd = sel.filter((d) => outdated(d) && d.online && !d.updating);
      const b1 = el("button", { class: "ghost sm", icon: "refresh", text: t("Actualizar ({0})", upd.length), attrs: { type: "button" },
        on: { click: () => bulkUpdate(upd) } });
      b1.disabled = upd.length === 0;
      const pcs = [...new Set(sel.map((d) => d.client_id))];
      const from = [...new Set(sel.map((d) => d.client_company || ""))];
      bulk.replaceChildren(el("strong", { text: sel.length === 1 ? t("1 seleccionado") : sel.length + t(" seleccionados") }),
        b1,
        el("button", { class: "ghost sm", text: t("Mover a otra empresa"), icon: "arrows-exchange", attrs: { type: "button", id: "bulk-move" },
          on: { click: () => openMoveDialog(pcs, pcs.length === 1 ? sel[0].client_name : pcs.length + t(" PCs"), from.length === 1 ? from[0] : null) } }),
        el("button", { class: "ghost sm", text: t("Revocar"), icon: "ban", attrs: { type: "button" }, on: { click: () => bulkRevoke(sel) } }),
        el("button", { class: "ghost sm danger-text", text: t("Eliminar"), icon: "trash", attrs: { type: "button", id: "bulk-delete" }, on: { click: () => bulkDelete(sel) } }),
        el("button", { class: "link", text: t("Quitar selección"), attrs: { type: "button" }, on: { click: () => { f.sel.clear(); pageEquipos.update(); } } }));
    }
  },
};

async function bulkUpdate(list) {
  let ok = 0, fail = [];
  for (const d of list) {
    try { await api("POST", "/api/devices/" + encodeURIComponent(d.id) + "/update"); ok++; }
    catch (e) { fail.push(d.client_name + ": " + e.message); }
  }
  showMsg(t("Actualizando {0} equipo(s) a la versión {1}.", ok, st.latest) + (fail.length ? t(" Fallaron: ") + fail.join("; ") : ""), "info");
  st.dev.sel.clear();
  refresh();
}

/** Elimina una PC: corta su acceso y la saca de las listas (el historial queda). */
async function deleteClient(c, installed) {
  const what = installed
    ? t("Se corta su acceso: el programa queda instalado en esa PC pero ya no puede conectarse (el cliente puede desinstalarlo desde Aplicaciones). ")
    : "";
  if (!confirm(t("¿Eliminar la PC «{0}»? {1}Desaparece de las listas; su historial de sesiones y la auditoría se conservan.", c.name, what))) return;
  try {
    await api("DELETE", "/api/clients/" + c.id);
    showMsg(t("PC «{0}» eliminada.", c.name), "info");
    if (st.page === "pc" && st.pcId === c.id) location.hash = "#/equipos";
  } catch (e) {
    showMsg(e.message);
  }
  refresh();
}

async function bulkDelete(list) {
  const pcs = [...new Map(list.map((d) => [d.client_id, d])).values()];
  if (!confirm(t("¿Eliminar {0} PC(s)? Se corta su acceso y desaparecen de las listas; el historial se conserva.", pcs.length))) return;
  const fail = [];
  for (const d of pcs) {
    try { await api("DELETE", "/api/clients/" + d.client_id); } catch (e) { fail.push(d.client_name + ": " + e.message); }
  }
  st.dev.sel.clear();
  showMsg(fail.length ? fail.join(" · ") : t("{0} PC(s) eliminada(s).", pcs.length), fail.length ? "" : "info");
  refresh();
}

async function bulkRevoke(list) {
  if (!confirm(t("¿Revocar {0} equipo(s)? Ya no podrás conectarte hasta reinstalarlos.", list.length))) return;
  for (const d of list) {
    try { await api("POST", "/api/devices/" + encodeURIComponent(d.id) + "/revoke"); } catch (e) { showMsg(e.message); }
  }
  st.dev.sel.clear();
  refresh();
}

// ---------- Página: Sesiones ----------

const pageSesiones = {
  mount() {
    setTitle(t("Sesiones"), t("Sesiones con código y de equipos instalados"));
    const f = st.ses;
    const search = el("input", { class: "search", attrs: { type: "search", placeholder: t("Buscar por PC, equipo, usuario, nota o técnico") } });
    search.value = f.q;
    search.addEventListener("input", () => { f.q = search.value; pageSesiones.update(); });
    const company = el("select", { attrs: { id: "ses-company", "aria-label": t("Empresa") } });
    company.addEventListener("change", () => { f.company = company.value; pageSesiones.update(); });
    const state = el("select", { attrs: { "aria-label": t("Estado") } },
      ...[["all", t("Todas")], ["live", t("En curso")], ["ended", t("Terminadas")]].map(([v, t]) => el("option", { text: t, attrs: { value: v } })));
    state.value = f.state;
    state.addEventListener("change", () => { f.state = state.value; pageSesiones.update(); });
    const wrap = makeTable("sessions-body", SESSION_COLS(false), f, () => pageSesiones.update());
    wrap.id = "sessions-wrap";
    $("page").replaceChildren(
      el("div", { class: "toolbar" }, search, company, state, el("span", { class: "count-note", attrs: { id: "ses-count" } })),
      wrap);
  },
  update() {
    const f = st.ses, q = fold(f.q);
    f.company = companyOptions($("ses-company"), f.company, t("Todas las empresas"));
    const list = sortSessions(st.sessions.filter((s) => {
      if (f.state === "live" && !LIVE.has(s.state)) return false;
      if (f.state === "ended" && LIVE.has(s.state)) return false;
      if (f.company !== "*" && (s.client_company || "") !== f.company) return false;
      if (q && ![s.client_name, s.client_company, s.agent_hostname, s.agent_username, s.note, s.operator_name].some((v) => fold(v).includes(q))) return false;
      return true;
    }), f);
    markSort($("sessions-wrap"), f);
    $("ses-count").textContent = list.length === 1 ? t("1 sesión") : list.length + t(" sesiones");
    const rows = list.map((s) => sessionRow(s));
    $("sessions-body").replaceChildren(...(rows.length ? rows : [emptyRow(8, t("No hay sesiones con este filtro."))]));
  },
};

// ---------- Página: Empresas ----------

const pageEmpresas = {
  mount() {
    setTitle(t("Empresas"), t("Cada empresa agrupa sus PCs; una PC está en una sola empresa"));
    const f = st.emp;
    const search = el("input", { class: "search", attrs: { type: "search", placeholder: t("Buscar empresa") } });
    search.value = f.q;
    search.addEventListener("input", () => { f.q = search.value; pageEmpresas.update(); });
    const wrap = makeTable("companies-body", [
      { key: "name", label: t("Empresa"), sort: true },
      { key: "pcs", label: t("PCs"), sort: true },
      { key: "online", label: t("En línea"), sort: true },
      { key: "sessions", label: t("Sesiones"), sort: true },
      { key: "live", label: t("En curso"), sort: true },
      { key: "act", label: "" },
    ], f, () => pageEmpresas.update());
    wrap.id = "companies-wrap";
    $("page").replaceChildren(el("div", { class: "toolbar" }, search), wrap);
  },
  update() {
    const f = st.emp, q = fold(f.q);
    const rows = companies().filter((c) => !q || fold(c || t("Sin empresa")).includes(q)).map((c) => {
      const pcs = st.clients.filter((x) => (x.company || "") === c);
      const devs = st.devices.filter((d) => !d.revoked_at && (d.client_company || "") === c);
      return { name: c, pcs: pcs.length, online: devs.filter((d) => d.online).length,
        sessions: pcs.reduce((n, x) => n + x.sessions, 0), live: pcs.reduce((n, x) => n + x.live_sessions, 0) };
    });
    const key = f.sort === "name" ? (r) => fold(r.name || "~") : (r) => r[f.sort];
    rows.sort((a, b) => (a.name === "") - (b.name === "") || f.dir * cmp(key(a), key(b)));
    markSort($("companies-wrap"), f);
    $("companies-body").replaceChildren(...(rows.length ? rows.map((r) => {
      const k = companyByName(r.name);
      return el("tr", {
        class: "clickable",
        on: { click: () => { st.dev.company = r.name; st.dev.status = "active"; collapsed.delete(r.name); location.hash = "#/equipos"; } },
      },
      el("td", { class: "name", text: r.name || t("Sin empresa") }),
      el("td", { text: String(r.pcs) }),
      el("td", {}, el("span", { class: "dot" + (r.online ? " online" : "") }), String(r.online)),
      el("td", { text: String(r.sessions) }),
      el("td", { text: r.live ? String(r.live) : "—" }),
      el("td", { class: "actions" }, k ? moreButton(() => companyMenu(k)) : null));
    }) : [emptyRow(6, t("Todavía no hay empresas. Crea la primera con «Nueva empresa»."))]));
  },
};

// ---------- Página: ficha de una PC ----------

const PC_TABS = ["sesiones", "procesos", "servicios", "terminal"];

const pagePC = {
  mount() {
    setTitle("PC", "");
    const wrap = makeTable("sessions-body", SESSION_COLS(true), st.ses, () => pagePC.update());
    wrap.id = "sessions-wrap";
    const tab = (key, label, ic) => el("button", { class: st.pcTab === key ? "selected" : "", text: label, icon: ic,
      attrs: { type: "button", role: "tab", id: "pc-tab-" + key, "aria-selected": String(st.pcTab === key) },
      on: { click: () => pagePC.showTab(key) } });
    svc.list = null;
    svc.err = "";
    svc.dev = null;
    $("page").replaceChildren(
      el("div", { class: "card pc-card", attrs: { id: "pc-card" } }),
      el("div", { class: "card inv-card hidden", attrs: { id: "inv-card" } }),
      el("div", { class: "tabs", attrs: { role: "tablist" } }, tab("sesiones", t("Sesiones"), "history"),
        tab("procesos", t("Procesos"), "list-details"), tab("servicios", t("Servicios"), "server-2"),
        tab("terminal", t("Terminal"), "terminal-2")),
      el("section", { class: st.pcTab === "sesiones" ? "" : "hidden", attrs: { id: "pc-sessions" } }, wrap),
      processesSection(),
      servicesSection(),
      terminalSection());
    if (st.pcTab === "procesos") startProcesses();
  },
  showTab(key) {
    st.pcTab = key;
    for (const k of PC_TABS) {
      $("pc-tab-" + k).classList.toggle("selected", k === key);
      $("pc-tab-" + k).setAttribute("aria-selected", String(k === key));
    }
    $("pc-sessions").classList.toggle("hidden", key !== "sesiones");
    $("pc-procs").classList.toggle("hidden", key !== "procesos");
    $("pc-svcs").classList.toggle("hidden", key !== "servicios");
    $("pc-term").classList.toggle("hidden", key !== "terminal");
    if (key === "procesos") startProcesses();
    else stopProcesses();
    if (key === "servicios") loadServices();
    if (key === "terminal") renderTerminal();
  },
  update() {
    const c = st.clients.find((x) => x.id === st.pcId);
    if (!c) {
      setTitle(t("PC no encontrada"), "");
      $("pc-card").replaceChildren(el("p", { class: "pc-hint", text: t("Esta PC no existe o fue eliminada.") }));
      $("sessions-body").replaceChildren();
      return;
    }
    setTitle(c.name, c.company || t("Sin empresa"));
    const d = deviceOf(c.id);
    const [cls, label] = deviceStatus(d);
    const info = [
      [t("Estado"), el("span", {}, el("span", { class: "dot " + cls }), label)],
      [t("Empresa"), c.company || "—"],
    ];
    if (d) {
      info.push([t("Equipo"), d.hostname], [t("Usuario"), d.win_user || "—"],
        [t("Última conexión"), d.online ? "ahora" : fmtSeen(d.last_seen_at)],
        [t("Versión"), (d.agent_version || "—") + (outdated(d) ? " (hay " + st.latest + ")" : "")],
        [t("Instalado"), fmtSeen(d.enrolled_at)]);
      if (d.last_host) info.push([t("Servidor"), d.last_host + (d.moving ? t(" (nombre viejo: se muda al conectarse)") : "")]);
      if (d.last_ip) info.push(["Última IP", d.last_ip]);
    }
    info.push([t("Sesiones"), String(c.sessions)]);
    const actions = el("div", { class: "pc-actions" });
    if (d && !d.revoked_at) {
      actions.append(connectButton(d));
      if (outdated(d) && d.online && !d.updating) {
        actions.append(el("button", { class: "ghost", text: t("Actualizar a ") + st.latest, icon: "refresh", attrs: { type: "button" }, on: { click: () => updateDevice(d) } }));
      }
    }
    actions.append(el("button", { class: "ghost", text: t("Editar PC y notas"), icon: "pencil", attrs: { type: "button", id: "edit-client" }, on: { click: () => openClientDialog(c) } }));
    actions.append(el("button", { class: "ghost", text: t("Mover a otra empresa"), icon: "arrows-exchange", attrs: { type: "button", id: "move-client" },
      on: { click: () => openMoveDialog([c.id], c.name, c.company || "") } }));
    if (d && !d.revoked_at) {
      actions.append(el("button", { class: "ghost", text: t("Revocar acceso"), icon: "ban", attrs: { type: "button" }, on: { click: () => revokeDevice(d) } }));
    }
    actions.append(el("button", { class: "ghost danger-text", text: t("Eliminar PC"), icon: "trash", attrs: { type: "button", id: "delete-client" },
      on: { click: () => deleteClient(c, Boolean(d && !d.revoked_at)) } }));
    const card = [
      el("dl", { class: "pc-info" }, ...info.flatMap(([k, v]) => [el("div", {}, el("dt", { text: k }), el("dd", {}, v))])),
      actions,
    ];
    if (c.notes) card.push(el("p", { class: "pc-notes", text: c.notes, attrs: { id: "client-notes" } }));
    if (!d || d.revoked_at) {
      card.push(el("p", { class: "pc-hint", text: t("Para conectarte cuando quieras, crea una sesión con código para esta PC: al abrir el programa queda instalado.") }));
    }
    $("pc-card").replaceChildren(...card);
    if (st.pcTab === "procesos" && !proc.loading && (proc.dev !== (d && d.id) || (!proc.list && !proc.err))) loadProcesses();
    if (st.pcTab === "terminal") renderTerminal();
    if (st.pcTab === "servicios" && !svc.loading && svc.dev !== (d && d.id)) loadServices();
    renderInventory(d);
    markSort($("sessions-wrap"), st.ses);
    const rows = sortSessions(st.sessions, st.ses).map((s) => sessionRow(s, { hidePc: true }));
    $("sessions-body").replaceChildren(...(rows.length ? rows : [emptyRow(7, t("Todavía no hay sesiones con esta PC."))]));
  },
};

// ---------- Procesos de una PC (pestaña) ----------

// Primera versión del agente que lista y termina procesos.
const PROCESSES_MIN_VERSION = "0.15.0";
const PROC_REFRESH_MS = 5000;
// list: la última respuesta; dev: de qué equipo es; err: por qué no hay lista.
const proc = { q: "", sort: "cpu", dir: -1, list: null, dev: null, err: "", loading: false, auto: true, timer: null };

function fmtBytes(n) {
  if (!n) return "0 MB";
  if (n < 1048576) return Math.max(1, Math.round(n / 1024)) + " KB";
  if (n >= 1 << 30) return (n / (1 << 30)).toLocaleString(undefined, { maximumFractionDigits: 1 }) + " GB";
  return (n / 1048576).toLocaleString(undefined, { maximumFractionDigits: n < 10485760 ? 1 : 0 }) + " MB";
}
const fmtPct = (n) => n.toLocaleString(undefined, { minimumFractionDigits: n < 10 ? 1 : 0, maximumFractionDigits: 1 }) + " %";

function processesSection() {
  const search = el("input", { class: "search", attrs: { type: "search", id: "proc-search", placeholder: t("Buscar por nombre, ruta, usuario o PID") } });
  search.value = proc.q;
  search.addEventListener("input", () => { proc.q = search.value; renderProcesses(); });
  const auto = el("input", { attrs: { type: "checkbox", id: "proc-auto" } });
  auto.checked = proc.auto;
  auto.addEventListener("change", () => { proc.auto = auto.checked; });
  const wrap = makeTable("proc-body", [
    { key: "name", label: t("Proceso"), sort: true },
    { key: "pid", label: "PID", sort: true, cls: "num" },
    { key: "user", label: t("Usuario"), sort: true },
    { key: "cpu", label: "CPU", sort: true, desc: true, cls: "num" },
    { key: "mem", label: t("Memoria"), sort: true, desc: true, cls: "num" },
    { key: "started", label: t("Inició"), sort: true, desc: true },
    { key: "act", label: "" },
  ], proc, () => renderProcesses());
  wrap.id = "proc-wrap";
  return el("section", { class: st.pcTab === "procesos" ? "" : "hidden", attrs: { id: "pc-procs" } },
    el("div", { class: "toolbar" }, search,
      el("button", { class: "ghost", text: t("Actualizar"), icon: "refresh", attrs: { type: "button", id: "proc-refresh" }, on: { click: () => loadProcesses() } }),
      el("label", { class: "proc-auto" }, auto, t("Actualizar cada 5 s")),
      el("span", { class: "count-note", attrs: { id: "proc-count" } })),
    el("p", { class: "proc-status", attrs: { id: "proc-status", role: "status" } }),
    el("p", { class: "error", attrs: { id: "proc-msg", role: "alert" } }),
    wrap);
}

function startProcesses() {
  stopProcesses();
  loadProcesses();
  proc.timer = setInterval(() => {
    if (proc.auto && !document.hidden && st.page === "pc" && st.pcTab === "procesos") loadProcesses();
  }, PROC_REFRESH_MS);
}

function stopProcesses() {
  if (proc.timer) clearInterval(proc.timer);
  proc.timer = null;
}

/** Por qué no se pueden pedir los procesos de este equipo ("" = se puede). */
function processesUnavailable(d) {
  if (!d || d.revoked_at) return t("Esta PC no tiene ") + document.body.dataset.brand + t(" instalado: los procesos se ven en las PCs con el agente.");
  if (!d.online) return t("La PC no está en línea. Los procesos se ven cuando el equipo está encendido y conectado.");
  if (cmpVersion(d.agent_version, PROCESSES_MIN_VERSION) < 0) {
    return t("Actualiza el agente de esta PC a ") + PROCESSES_MIN_VERSION + t(" o mayor para ver los procesos (tiene ") + (d.agent_version || t("una versión vieja")) + ").";
  }
  return "";
}

async function loadProcesses() {
  if (!$("pc-procs")) return;
  const d = deviceOf(st.pcId);
  if (!d && !st.devices.length) return; // todavía no llegó la lista de equipos
  if (proc.dev !== (d && d.id)) { proc.list = null; proc.dev = d && d.id; }
  const why = processesUnavailable(d);
  if (why) {
    proc.err = why;
    proc.list = null;
    renderProcesses();
    return;
  }
  if (proc.loading) return;
  proc.loading = true;
  renderProcesses();
  try {
    const r = await api("GET", "/api/devices/" + d.id + "/processes");
    if (proc.dev === d.id) { proc.list = r; proc.err = ""; }
  } catch (e) {
    if (proc.dev === d.id) proc.err = e.message;
  } finally {
    proc.loading = false;
  }
  renderProcesses();
}

function sortProcesses(list) {
  const k = proc.sort, dir = proc.dir;
  const val = (p) => (k === "name" ? fold(p.name) : k === "user" ? fold(p.user) : k === "mem" ? p.memory : p[k]);
  return list.slice().sort((a, b) => dir * cmp(val(a), val(b)) || cmp(a.pid, b.pid));
}

function processRow(p, d) {
  const user = p.user || "";
  const short = user.includes("\\") ? user.slice(user.lastIndexOf("\\") + 1) : user;
  const act = el("td", { class: "actions" });
  if (isAdmin()) {
    act.append(el("button", { class: "ghost sm danger-text", text: t("Terminar"), icon: "x",
      title: t("Terminar el proceso en la PC"), attrs: { type: "button" }, on: { click: () => killProcess(p, d) } }));
  }
  return el("tr", { attrs: { "data-pid": String(p.pid) } },
    el("td", { class: "proc-name" }, el("span", { class: "name", text: p.name }),
      p.path ? el("span", { class: "sub", text: p.path, title: p.path }) : null),
    el("td", { class: "num", text: String(p.pid) }),
    el("td", { text: short || "—", title: user }),
    el("td", { class: "num" + (p.cpu >= 50 ? " hot" : ""), text: fmtPct(p.cpu) }),
    el("td", { class: "num", text: fmtBytes(p.memory) }),
    el("td", { text: p.started ? fmtSeen(new Date(p.started).toISOString()) : "—" }),
    act);
}

function renderProcesses() {
  if (!$("proc-body")) return;
  const d = deviceOf(st.pcId);
  markSort($("proc-wrap"), proc);
  const status = $("proc-status");
  const list = proc.list;
  if (!list) {
    status.textContent = proc.err || t("Pidiendo la lista al equipo…");
    status.classList.toggle("error", Boolean(proc.err));
    $("proc-count").textContent = "";
    $("proc-body").replaceChildren(emptyRow(7, proc.err ? t("Sin lista de procesos.") : t("Cargando…")));
    return;
  }
  const sm = list.summary;
  status.classList.toggle("error", Boolean(proc.err));
  status.textContent = proc.err
    ? t("No se pudo actualizar: ") + proc.err + t(" (se muestra la última lista).")
    : t("CPU {0} · Memoria {1} de {2} · ", fmtPct(sm.cpu), fmtBytes(sm.mem_used), fmtBytes(sm.mem_total)) +
      t("{0} procesos · actualizada {1}", list.processes.length, new Date(list.at).toLocaleTimeString()) + (proc.loading ? t(" · actualizando…") : "");
  const q = fold(proc.q.trim());
  const shown = list.processes.filter((p) => !q || fold(p.name).includes(q) || fold(p.path).includes(q) ||
    fold(p.user).includes(q) || String(p.pid) === q);
  $("proc-count").textContent = q ? t("{0} de {1}", shown.length, list.processes.length) : "";
  const rows = sortProcesses(shown).map((p) => processRow(p, d));
  $("proc-body").replaceChildren(...(rows.length ? rows : [emptyRow(7, t("Ningún proceso coincide con la búsqueda."))]));
}

async function killProcess(p, d) {
  const where = d ? t(" en ") + d.hostname : "";
  if (!confirm(t("¿Terminar «{0}» (PID {1}){2}?\n\nSe cierra sin guardar: lo que no se haya guardado en ese programa se pierde.", p.name, p.pid, where))) return;
  const msg = $("proc-msg");
  msg.textContent = "";
  msg.classList.remove("info");
  try {
    await api("POST", "/api/devices/" + d.id + "/processes/kill", { pid: p.pid, started: p.started });
    msg.textContent = t("Se terminó «{0}» (PID {1}).", p.name, p.pid);
    msg.classList.add("info");
  } catch (e) {
    msg.textContent = t("No se terminó «{0}»: {1}", p.name, e.message);
  }
  loadProcesses();
}

// ---------- Inventario de una PC (tarjeta) ----------

const INVENTORY_MIN_VERSION = "0.16.0";
const inv = { busy: false, msg: "" };

const pct = (part, total) => (total ? Math.round((part * 100) / total) : 0);
function fmtAgo(ms) {
  const d = Math.floor((Date.now() - ms) / 86400000);
  if (d < 1) return "hoy";
  return d === 1 ? t("hace 1 día") : t("hace {0} días", d);
}

function renderInventory(d) {
  const card = $("inv-card");
  if (!card) return;
  if (!d || d.revoked_at) { card.classList.add("hidden"); return; }
  card.classList.remove("hidden");
  const tooOld = cmpVersion(d.agent_version, INVENTORY_MIN_VERSION) < 0;
  const i = d.inventory;
  const head = el("h2", { class: "section-title" }, el("span", { text: t("Inventario") }),
    el("span", { class: "inv-actions" },
      el("span", { class: "muted small", text: d.inventory_at ? t("Actualizado ") + fmtSeen(d.inventory_at) : "" }),
      el("button", { class: "ghost sm", text: inv.busy ? t("Actualizando…") : t("Actualizar"), icon: "refresh",
        attrs: { type: "button", id: "inv-refresh" }, on: { click: () => refreshInventory(d) } })));
  head.querySelector("#inv-refresh").disabled = inv.busy || !d.online || tooOld;
  const rows = [];
  if (i) {
    rows.push(["Windows", [i.os, i.os_version, i.os_build ? t("(compilación ") + i.os_build + ")" : ""].filter(Boolean).join(" ")]);
    if (i.model) rows.push([t("Equipo"), i.model]);
    rows.push([t("Procesador"), i.cpu + (i.cores ? " · " + i.cores + t(" núcleos") : "")]);
    rows.push([t("Memoria"), fmtBytes(i.ram)]);
    rows.push([t("Disco libre"), el("span", {}, ...i.disks.map((k) => el("span", {
      class: "inv-line" + (pct(k.free, k.total) < 10 ? " warn" : ""),
      text: t("{0} {1} libres de {2} ({3} %)", k.drive, fmtBytes(k.free), fmtBytes(k.total), pct(k.free, k.total)) })))]);
    rows.push([t("Antivirus"), i.antivirus.length ? el("span", {}, ...i.antivirus.map((a) => el("span", {
      class: "inv-line" + (a.enabled && a.up_to_date ? "" : " warn"),
      text: a.name + " (" + (a.enabled ? t("activo") : t("apagado")) + ", " + (a.up_to_date ? t("al día") : t("desactualizado")) + ")" })))
      : t("Ninguno registrado (o es Windows Server)")]);
    rows.push([t("Último reinicio"), i.boot ? fmtSeen(new Date(i.boot).toISOString()) + " (" + fmtAgo(i.boot) + ")" : "—"]);
    rows.push(["IP local", i.local_ip || "—"]);
  }
  rows.push([t("IP pública"), d.last_ip || "—"]);
  const note = tooOld ? t("Actualiza el agente a ") + INVENTORY_MIN_VERSION + t(" o mayor para ver el inventario.")
    : !i ? (d.online ? t("Todavía no hay inventario: tócalo en «Actualizar».") : t("Todavía no hay inventario: llega cuando la PC se conecte."))
    : "";
  const parts = [head,
    el("dl", { class: "pc-info" }, ...rows.flatMap(([k, v]) => [el("div", {}, el("dt", { text: k }), el("dd", {}, v))]))];
  if (note || inv.msg) parts.push(el("p", { class: "muted small inv-note", text: inv.msg || note }));
  card.replaceChildren(...parts);
}

async function refreshInventory(d) {
  inv.busy = true;
  inv.msg = "";
  renderInventory(d);
  try {
    const nd = await api("POST", "/api/devices/" + d.id + "/inventory");
    const k = st.devices.findIndex((x) => x.id === nd.id);
    if (k >= 0) st.devices[k] = Object.assign({}, st.devices[k], nd);
  } catch (e) {
    inv.msg = t("No se pudo actualizar: ") + e.message;
  } finally {
    inv.busy = false;
  }
  renderInventory(deviceOf(st.pcId));
}

// ---------- Servicios de Windows de una PC (pestaña) ----------

const SVC_STATES = { running: t("En ejecución"), stopped: t("Detenido"), starting: t("Iniciando"), stopping: t("Deteniéndose"), paused: t("En pausa"), other: "—" };
const SVC_STARTS = { auto: t("Automático"), delayed: t("Automático (retrasado)"), manual: t("Manual"), disabled: t("Deshabilitado"), other: "—" };
// list: la última lista; dev: de qué equipo; busy: servicios con una acción en curso.
const svc = { q: "", show: "all", sort: "display", dir: 1, list: null, dev: null, err: "", loading: false, busy: new Set() };

function servicesSection() {
  const search = el("input", { class: "search", attrs: { type: "search", id: "svc-search", placeholder: t("Buscar servicio") } });
  search.value = svc.q;
  search.addEventListener("input", () => { svc.q = search.value; renderServices(); });
  const show = el("select", { attrs: { id: "svc-show", "aria-label": t("Mostrar") } },
    ...[["all", t("Todos")], ["running", t("En ejecución")], ["stopped", t("Detenidos")]].map(([v, t]) => el("option", { text: t, attrs: { value: v } })));
  show.value = svc.show;
  show.addEventListener("change", () => { svc.show = show.value; renderServices(); });
  const wrap = makeTable("svc-body", [
    { key: "display", label: t("Servicio"), sort: true },
    { key: "state", label: t("Estado"), sort: true },
    { key: "start", label: t("Inicio"), sort: true },
    { key: "act", label: "" },
  ], svc, () => renderServices());
  wrap.id = "svc-wrap";
  return el("section", { class: st.pcTab === "servicios" ? "" : "hidden", attrs: { id: "pc-svcs" } },
    el("div", { class: "toolbar" }, search, show,
      el("button", { class: "ghost", text: t("Actualizar"), icon: "refresh", attrs: { type: "button", id: "svc-refresh" }, on: { click: () => loadServices() } }),
      el("span", { class: "count-note", attrs: { id: "svc-count" } })),
    el("p", { class: "proc-status", attrs: { id: "svc-status", role: "status" } }),
    el("p", { class: "error", attrs: { id: "svc-msg", role: "alert" } }),
    wrap);
}

function servicesUnavailable(d) {
  if (!d || d.revoked_at) return t("Esta PC no tiene ") + document.body.dataset.brand + t(" instalado.");
  if (!d.online) return t("La PC no está en línea.");
  if (cmpVersion(d.agent_version, INVENTORY_MIN_VERSION) < 0) {
    return t("Actualiza el agente de esta PC a ") + INVENTORY_MIN_VERSION + t(" o mayor para ver los servicios (tiene ") + (d.agent_version || t("una versión vieja")) + ").";
  }
  return "";
}

async function loadServices() {
  if (!$("pc-svcs")) return;
  const d = deviceOf(st.pcId);
  if (!d && !st.devices.length) return;
  if (svc.dev !== (d && d.id)) { svc.list = null; svc.dev = d && d.id; svc.busy.clear(); }
  const why = servicesUnavailable(d);
  if (why) { svc.err = why; svc.list = null; renderServices(); return; }
  if (svc.loading) return;
  svc.loading = true;
  renderServices();
  try {
    const list = await api("GET", "/api/devices/" + d.id + "/services");
    if (svc.dev === d.id) { svc.list = list; svc.err = ""; }
  } catch (e) {
    if (svc.dev === d.id) svc.err = e.message;
  } finally {
    svc.loading = false;
  }
  renderServices();
}

function serviceRow(x, d) {
  const busy = svc.busy.has(x.name);
  const btn = (label, action, ic) => el("button", { class: "ghost sm", text: label, icon: ic, attrs: { type: "button", "data-action": action },
    on: { click: () => serviceAction(x, action, d) } });
  const act = el("td", { class: "actions" });
  if (busy) act.append(el("span", { class: "muted small", text: t("En curso…") }));
  else if (x.name.toLowerCase() === "openconnect") act.append(el("span", { class: "muted small", text: t("Es este programa") }));
  else if (x.state === "running") act.append(btn(t("Reiniciar"), "restart", "refresh"), btn(t("Detener"), "stop", "player-stop"));
  else if (x.state === "stopped" && x.start !== "disabled") act.append(btn(t("Iniciar"), "start", "plug-connected"));
  return el("tr", { attrs: { "data-service": x.name } },
    el("td", {}, el("span", { class: "name", text: x.display || x.name }), el("span", { class: "sub", text: x.name })),
    el("td", {}, el("span", { class: "dot " + (x.state === "running" ? "online" : "") }), SVC_STATES[x.state] || x.state),
    el("td", { text: SVC_STARTS[x.start] || x.start }),
    act);
}

function renderServices() {
  if (!$("svc-body")) return;
  markSort($("svc-wrap"), svc);
  const status = $("svc-status");
  const list = svc.list;
  status.classList.toggle("error", Boolean(svc.err));
  if (!list) {
    status.textContent = svc.err || (svc.loading ? t("Pidiendo la lista al equipo…") : "");
    $("svc-count").textContent = "";
    $("svc-body").replaceChildren(emptyRow(4, svc.err ? t("Sin lista de servicios.") : t("Cargando…")));
    return;
  }
  const running = list.filter((x) => x.state === "running").length;
  status.textContent = svc.err ? t("No se pudo actualizar: ") + svc.err : t("{0} servicios · {1} en ejecución", list.length, running) + (svc.loading ? t(" · actualizando…") : "");
  const q = fold(svc.q.trim());
  const shown = list.filter((x) => (svc.show === "all" || (svc.show === "running" ? x.state === "running" : x.state !== "running")) &&
    (!q || fold(x.display).includes(q) || fold(x.name).includes(q)));
  $("svc-count").textContent = shown.length !== list.length ? t("{0} de {1}", shown.length, list.length) : "";
  const val = (x) => (svc.sort === "display" ? fold(x.display || x.name) : x[svc.sort]);
  const d = deviceOf(st.pcId);
  const rows = shown.slice().sort((a, b) => svc.dir * cmp(val(a), val(b)) || cmp(fold(a.display), fold(b.display))).map((x) => serviceRow(x, d));
  $("svc-body").replaceChildren(...(rows.length ? rows : [emptyRow(4, t("Ningún servicio coincide."))]));
}

async function serviceAction(x, action, d) {
  const verbs = { start: t("Iniciar"), stop: t("Detener"), restart: t("Reiniciar") };
  if (action !== "start" && !confirm(t("¿{0} «{1}» en {2}?", verbs[action], x.display || x.name, d.hostname))) return;
  const msg = $("svc-msg");
  msg.textContent = "";
  msg.classList.remove("info");
  svc.busy.add(x.name);
  renderServices();
  try {
    const r = await api("POST", "/api/devices/" + d.id + "/services", { name: x.name, action });
    msg.textContent = t("«{0}»: {1}.", x.display || x.name, SVC_STATES[r.state] || r.state);
    msg.classList.add("info");
  } catch (e) {
    msg.textContent = t("No se pudo {0} «{1}»: {2}", verbs[action].toLowerCase(), x.display || x.name, e.message);
  } finally {
    svc.busy.delete(x.name);
  }
  loadServices();
}

// ---------- Terminal remota de una PC (pestaña) ----------

const TERMINAL_MIN_VERSION = "0.15.0";
const TERM_MAX_CHARS = 1000000; // lo que se guarda en pantalla (lo viejo se descarta)
const TERM_REASONS = {
  console_closed: t("Terminal cerrada."),
  exit: t("La terminal terminó."),
  timeout: t("El equipo no respondió a tiempo."),
  idle: t("Se cerró por inactividad (30 min sin uso)."),
  device_offline: t("El equipo se desconectó."),
  protocol_error: t("Se cerró por un error de comunicación."),
  agent_error: t("El equipo no pudo abrir la terminal."),
  server_shutdown: t("Se reinició el servidor."),
};
// ws: conexión abierta; dev: equipo; state: idle | connecting | ready | busy | closed.
const term = { ws: null, dev: null, shell: "powershell", state: "idle", cwd: "", hist: [], hpos: 0, status: "" };

function terminalSection() {
  const shell = el("select", { attrs: { id: "term-shell", "aria-label": t("Terminal") } },
    el("option", { text: "PowerShell", attrs: { value: "powershell" } }), el("option", { text: "CMD", attrs: { value: "cmd" } }));
  shell.value = term.shell;
  shell.addEventListener("change", () => { term.shell = shell.value; });
  const input = el("input", { class: "term-input", attrs: { id: "term-input", type: "text", autocomplete: "off", spellcheck: "false",
    "aria-label": t("Comando"), autocapitalize: "off" } });
  input.addEventListener("keydown", termKey);
  const screen = el("div", { class: "term-screen", attrs: { id: "term-screen", tabindex: "-1" } },
    el("div", { class: "term-out", attrs: { id: "term-out", role: "log", "aria-live": "off" } }),
    el("div", { class: "term-line" }, el("span", { class: "term-prompt", attrs: { id: "term-prompt" } }), input));
  // Un clic en la pantalla (sin seleccionar texto) lleva al renglón de escribir.
  screen.addEventListener("mouseup", () => { if (!String(window.getSelection())) input.focus(); });
  return el("section", { class: st.pcTab === "terminal" ? "" : "hidden", attrs: { id: "pc-term" } },
    el("div", { class: "toolbar" }, shell,
      el("button", { class: "primary", text: t("Abrir terminal"), icon: "terminal-2", attrs: { type: "button", id: "term-open" }, on: { click: openTerminal } }),
      el("button", { class: "ghost", text: t("Detener (Ctrl+C)"), icon: "player-stop", attrs: { type: "button", id: "term-stop" },
        on: { click: () => termSend({ type: "interrupt" }) } }),
      el("button", { class: "ghost", text: t("Limpiar"), attrs: { type: "button", id: "term-clear" }, on: { click: () => { $("term-out").replaceChildren(); $("term-input").focus(); } } }),
      el("button", { class: "ghost", text: t("Cerrar"), icon: "x", attrs: { type: "button", id: "term-close" }, on: { click: () => closeTerminal() } }),
      el("span", { class: "count-note", attrs: { id: "term-status", role: "status" } })),
    el("p", { class: "muted small term-note", text: t("Corre en la PC como administrador de Windows (SYSTEM), sin que el cliente vea nada. ") +
      t("Cada comando queda en la auditoría (la salida no). Un comando por línea; ↑ y ↓ repiten los anteriores.") }),
    screen);
}

/** Por qué no se puede abrir la terminal en este equipo ("" = se puede). */
function terminalUnavailable(d) {
  if (!d || d.revoked_at) return t("Esta PC no tiene ") + document.body.dataset.brand + t(" instalado.");
  if (!d.online) return t("La PC no está en línea.");
  if (cmpVersion(d.agent_version, TERMINAL_MIN_VERSION) < 0) {
    return t("Actualiza el agente de esta PC a ") + TERMINAL_MIN_VERSION + t(" o mayor para usar la terminal (tiene ") + (d.agent_version || t("una versión vieja")) + ").";
  }
  return "";
}

function termPrompt() {
  if (!term.cwd) return "";
  return term.shell === "cmd" ? term.cwd + ">" : "PS " + term.cwd + "> ";
}

/** Agrega texto a la pantalla (cls: clase del tramo) y baja hasta el final. */
function termWrite(text, cls) {
  const out = $("term-out");
  if (!out || !text) return;
  const screen = $("term-screen");
  const atEnd = screen.scrollHeight - screen.scrollTop - screen.clientHeight < 40;
  // CR solo (barras de progreso) no se dibuja; CRLF es un salto.
  const clean = text.replace(/\r\n/g, "\n").replace(/\r/g, "");
  const last = out.lastChild;
  if (last && !cls && !last.className) last.textContent += clean;
  else out.append(el("span", { class: cls || "", text: clean }));
  let total = out.textContent.length;
  while (total > TERM_MAX_CHARS && out.firstChild) {
    total -= out.firstChild.textContent.length;
    out.firstChild.remove();
  }
  if (atEnd) screen.scrollTop = screen.scrollHeight;
}

function renderTerminal() {
  if (!$("pc-term")) return;
  const d = deviceOf(st.pcId);
  const open = term.ws !== null;
  const why = open ? "" : terminalUnavailable(d);
  $("term-open").classList.toggle("hidden", open);
  $("term-open").disabled = Boolean(why);
  $("term-shell").disabled = open;
  $("term-stop").classList.toggle("hidden", !open);
  $("term-stop").disabled = term.state !== "busy" && term.state !== "ready";
  $("term-close").classList.toggle("hidden", !open);
  $("term-input").disabled = !(term.state === "ready" || term.state === "busy");
  $("term-prompt").textContent = term.state === "ready" ? termPrompt() : "";
  $("term-status").textContent = why || term.status;
}

async function openTerminal() {
  const d = deviceOf(st.pcId);
  if (!d || terminalUnavailable(d) || term.ws) return;
  term.dev = d.id;
  term.cwd = "";
  term.state = "connecting";
  term.status = t("Abriendo la terminal en ") + d.hostname + "…";
  term.ws = "pending";
  renderTerminal();
  let id;
  try {
    id = (await api("POST", "/api/devices/" + d.id + "/terminal", { shell: term.shell })).id;
  } catch (e) {
    term.ws = null;
    term.state = "idle";
    term.status = t("No se pudo abrir: ") + e.message;
    renderTerminal();
    return;
  }
  const ws = new WebSocket((location.protocol === "https:" ? "wss://" : "ws://") + location.host + "/ws/terminal/" + encodeURIComponent(id));
  term.ws = ws;
  ws.onmessage = (ev) => {
    let m;
    try { m = JSON.parse(ev.data); } catch { return; }
    if (term.ws !== ws) return;
    switch (m.type) {
      case "ready":
        term.status = t("Conectada a ") + m.hostname + " (" + (m.shell === "cmd" ? "CMD" : "PowerShell") + ").";
        termWrite(term.status + "\n", "term-info");
        break;
      case "output":
        termWrite(m.data);
        break;
      case "prompt":
        term.cwd = m.cwd;
        term.state = "ready";
        break;
      case "exit":
        termWrite(t("\n[La terminal terminó (código ") + m.code + t(").]\n"), "term-info");
        break;
      case "error":
        termWrite("\n[" + tServer(m.message) + "]\n", "term-error");
        break;
      case "closed":
        term.status = TERM_REASONS[m.reason] || t("Terminal cerrada.");
        break;
    }
    renderTerminal();
    if (m.type === "prompt" && document.activeElement !== $("term-input") && !String(window.getSelection())) $("term-input").focus();
  };
  ws.onclose = () => {
    if (term.ws !== ws) return;
    term.ws = null;
    term.state = "closed";
    if (!term.status || term.status.startsWith(t("Conectada a ")) || term.status.startsWith(t("Abriendo la terminal en "))) term.status = t("Terminal cerrada.");
    termWrite("[" + term.status + "]\n", "term-info");
    renderTerminal();
  };
}

function termSend(m) {
  if (term.ws && term.ws !== "pending" && term.ws.readyState === WebSocket.OPEN) term.ws.send(JSON.stringify(m));
}

function closeTerminal() {
  const ws = term.ws;
  if (!ws) return;
  term.ws = null;
  term.state = "closed";
  term.status = t("Terminal cerrada.");
  if (ws !== "pending") ws.close();
  if ($("term-out")) termWrite(t("[Terminal cerrada.]\n"), "term-info");
  renderTerminal();
}

function termKey(ev) {
  const input = ev.target;
  if (ev.key === "Enter") {
    ev.preventDefault();
    const cmd = input.value;
    termWrite(termPrompt() + cmd + "\n", "term-cmd");
    if (cmd.trim()) {
      if (term.hist[term.hist.length - 1] !== cmd) term.hist.push(cmd);
      if (term.hist.length > 200) term.hist.shift();
    }
    term.hpos = term.hist.length;
    input.value = "";
    term.state = "busy";
    termSend({ type: "input", data: cmd });
    renderTerminal();
    input.focus();
  } else if (ev.key === "ArrowUp" || ev.key === "ArrowDown") {
    ev.preventDefault();
    term.hpos = Math.max(0, Math.min(term.hist.length, term.hpos + (ev.key === "ArrowUp" ? -1 : 1)));
    input.value = term.hist[term.hpos] || "";
  } else if (ev.key === "c" && ev.ctrlKey && input.selectionStart === input.selectionEnd) {
    ev.preventDefault();
    termWrite(termPrompt() + input.value + "^C\n", "term-cmd");
    input.value = "";
    termSend({ type: "interrupt" });
  } else if (ev.key === "l" && ev.ctrlKey) {
    ev.preventDefault();
    $("term-out").replaceChildren();
  }
}

// ---------- Página: usuarios (solo administradores) ----------

const ROLE_LABELS = { admin: t("Administrador"), technician: t("Técnico") };
const isAdmin = () => Boolean(st.me && st.me.role === "admin");

function userStatus(u) {
  if (u.disabled) return ["revoked", t("Desactivado")];
  if (u.temp_password) {
    if (new Date(u.temp_until) <= new Date()) return ["", t("Contraseña temporal vencida")];
    return ["busy", t("Pendiente: primer ingreso")];
  }
  return ["online", t("Activo")];
}

const pageUsuarios = {
  list: [],
  mount() {
    setTitle(t("Usuarios"), t("Quién entra a la consola y con qué rol"));
    if (!isAdmin()) {
      $("page").replaceChildren(el("p", { class: "pc-hint", text: t("Solo un administrador puede ver esta página.") }));
      return;
    }
    const f = st.usr;
    const search = el("input", { class: "search", attrs: { type: "search", placeholder: t("Buscar usuario") } });
    search.value = f.q;
    search.addEventListener("input", () => { f.q = search.value; pageUsuarios.render(); });
    const add = el("button", { class: "primary", text: t("Nuevo usuario"), icon: "user-plus", attrs: { type: "button", id: "new-user" }, on: { click: () => openUserDialog(null) } });
    const wrap = makeTable("users-body", [
      { key: "name", label: t("Usuario"), sort: true },
      { key: "role", label: t("Rol"), sort: true },
      { key: "status", label: t("Estado"), sort: true },
      { key: "seen", label: t("Último ingreso"), sort: true },
      { key: "", label: "", cls: "actions" },
    ], f, () => pageUsuarios.render());
    wrap.id = "users-wrap";
    $("page").replaceChildren(el("div", { class: "toolbar" }, search, el("span", { class: "topbar-sep" }), add), wrap);
  },
  async update() {
    if (!isAdmin()) return;
    try {
      pageUsuarios.list = await api("GET", "/api/users");
    } catch (e) {
      showMsg(e.message);
      return;
    }
    pageUsuarios.render();
  },
  render() {
    if (!$("users-body")) return;
    const f = st.usr, q = fold(f.q);
    const rows = pageUsuarios.list.filter((u) => !q || fold(u.username + " " + u.display_name).includes(q));
    const key = {
      name: (u) => fold(u.display_name || u.username),
      role: (u) => u.role,
      status: (u) => userStatus(u)[1],
      seen: (u) => u.last_login_at || "",
    }[f.sort] || ((u) => u.username);
    rows.sort((a, b) => f.dir * cmp(key(a), key(b)));
    markSort($("users-wrap"), f);
    $("users-body").replaceChildren(...(rows.length ? rows.map((u) => {
      const self = st.me && u.username === st.me.username;
      const [cls, label] = userStatus(u);
      const actions = el("td", { class: "actions" });
      if (!self) {
        actions.append(moreButton(() => [
          [t("Editar"), () => openUserDialog(u)],
          [t("Restablecer acceso"), () => resetUser(u)],
          u.disabled ? [t("Reactivar"), () => setUserDisabled(u, false)] : [t("Desactivar"), () => setUserDisabled(u, true), "danger-text"],
        ]));
      }
      return el("tr", { class: u.disabled ? "revoked" : "", attrs: { "data-user": u.username } },
        el("td", {}, el("div", { class: "name", text: (u.display_name || u.username) + (self ? t(" (tú)") : "") }),
          el("div", { class: "sub", text: u.username })),
        el("td", { text: ROLE_LABELS[u.role] || u.role }),
        el("td", {}, el("span", { class: "dot " + cls }), label),
        el("td", { text: u.last_login_at ? fmtSeen(u.last_login_at) : t("nunca") }),
        actions);
    }) : [emptyRow(5, t("No hay usuarios que coincidan."))]));
  },
};

let editingUser = null;

function openUserDialog(u) {
  editingUser = u;
  const f = $("user-form");
  f.reset();
  $("user-form-title").textContent = u ? t("Editar usuario") : t("Nuevo usuario");
  f.username.value = u ? u.username : "";
  f.username.disabled = Boolean(u);
  f.display_name.value = u ? u.display_name : "";
  f.role.value = u ? u.role : "technician";
  $("user-error").textContent = "";
  $("dlg-user").showModal();
}

function showTempPassword(r, title) {
  $("temp-title").textContent = title;
  $("temp-user").textContent = r.username;
  $("temp-password").textContent = r.temp_password;
  $("temp-until").textContent = new Date(r.temp_until).toLocaleString(LANG, { dateStyle: "medium", timeStyle: "short" });
  $("dlg-temp").showModal();
}

$("temp-copy").addEventListener("click", async () => {
  const text = t("Consola: {0}\nUsuario: {1}\nContraseña temporal: {2}", location.origin, $("temp-user").textContent, $("temp-password").textContent);
  try {
    await navigator.clipboard.writeText(text);
    setLabel($("temp-copy"), t("Copiado"), "check");
    setTimeout(() => setLabel($("temp-copy"), t("Copiar"), "copy"), 1500);
  } catch { /* sin portapapeles: se copia a mano */ }
});
$("dlg-temp").addEventListener("close", () => { $("temp-password").textContent = ""; });

$("user-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const f = ev.target;
  const body = { display_name: f.display_name.value.trim(), role: f.role.value };
  try {
    if (editingUser) {
      await api("PUT", "/api/users/" + editingUser.id, body);
      $("dlg-user").close();
    } else {
      const r = await api("POST", "/api/users", { ...body, username: f.username.value.trim().toLowerCase() });
      $("dlg-user").close();
      showTempPassword(r, t("Usuario creado"));
    }
    pageUsuarios.update();
  } catch (e) {
    $("user-error").textContent = e.message;
  }
});

async function resetUser(u) {
  if (!confirm(t("¿Restablecer el acceso de {0}? Se cierran sus sesiones, se borra su app de autenticación y recibe una contraseña temporal nueva.", u.display_name || u.username))) return;
  try {
    showTempPassword(await api("POST", "/api/users/" + u.id + "/reset"), t("Acceso restablecido"));
  } catch (e) {
    showMsg(e.message);
  }
  pageUsuarios.update();
}

async function setUserDisabled(u, disabled) {
  if (disabled && !confirm(t("¿Desactivar a {0}? Se cierran sus sesiones y no podrá entrar hasta que lo reactives.", u.display_name || u.username))) return;
  try {
    await api("POST", "/api/users/" + u.id + (disabled ? "/disable" : "/enable"));
  } catch (e) {
    showMsg(e.message);
  }
  pageUsuarios.update();
}

// ---------- Passkeys (WebAuthn) ----------

const b64uToBuf = (s) => {
  const b = atob(s.replace(/-/g, "+").replace(/_/g, "/") + "===".slice((s.length + 3) % 4));
  return Uint8Array.from(b, (c) => c.charCodeAt(0)).buffer;
};
const bufToB64u = (buf) => btoa(String.fromCharCode(...new Uint8Array(buf))).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
const hasWebAuthn = () => Boolean(window.PublicKeyCredential && navigator.credentials);

/** Convierte las opciones del servidor (binarios en base64url) al formato del navegador. */
function webauthnOptions(o) {
  const pk = { ...o.publicKey, challenge: b64uToBuf(o.publicKey.challenge) };
  if (pk.user) pk.user = { ...pk.user, id: b64uToBuf(pk.user.id) };
  for (const k of ["excludeCredentials", "allowCredentials"]) {
    if (pk[k]) pk[k] = pk[k].map((c) => ({ ...c, id: b64uToBuf(c.id) }));
  }
  return { publicKey: pk };
}

/** Serializa la credencial que devuelve el navegador (como PublicKeyCredential.toJSON). */
function credentialJSON(c) {
  const r = c.response, out = {};
  for (const k of ["clientDataJSON", "attestationObject", "authenticatorData", "signature", "userHandle"]) {
    if (r[k]) out[k] = bufToB64u(r[k]);
  }
  if (r.getTransports) out.transports = r.getTransports();
  return {
    id: c.id, rawId: bufToB64u(c.rawId), type: c.type, response: out,
    clientExtensionResults: c.getClientExtensionResults ? c.getClientExtensionResults() : {},
    authenticatorAttachment: c.authenticatorAttachment || undefined,
  };
}

/** Mensaje entendible cuando el navegador cancela o rechaza la passkey. */
function passkeyError(e) {
  if (e && e.name === "NotAllowedError") return t("Se canceló o venció la passkey. Vuelve a intentarlo.");
  if (e && e.name === "InvalidStateError") return t("Esa passkey ya está registrada en tu cuenta.");
  if (e && e.name === "SecurityError") return t("Este navegador no permite passkeys en esta dirección (hace falta HTTPS).");
  return e && e.message ? e.message : String(e);
}

/** Registra una passkey nueva en la cuenta. password: la actual (vacía al configurar la cuenta). */
async function registerPasskey(name, password) {
  if (!hasWebAuthn()) throw new Error(t("Este navegador no admite passkeys."));
  const opts = await api("POST", "/api/account/passkeys/begin");
  let cred;
  try {
    cred = await navigator.credentials.create(webauthnOptions(opts));
  } catch (e) {
    throw new Error(passkeyError(e));
  }
  return api("POST", "/api/account/passkeys", { name, password, credential: credentialJSON(cred) });
}

$("login-passkey").addEventListener("click", async () => {
  const f = $("login-form");
  $("login-error").textContent = "";
  if (!f.username.reportValidity() || !f.password.reportValidity()) return;
  try {
    if (!hasWebAuthn()) throw new Error(t("Este navegador no admite passkeys."));
    const ch = await api("POST", "/api/auth/passkey/begin", {
      username: f.username.value.trim().toLowerCase(), password: f.password.value,
    });
    let cred;
    try {
      cred = await navigator.credentials.get(webauthnOptions(ch.options));
    } catch (e) {
      throw new Error(passkeyError(e));
    }
    const me = await api("POST", "/api/auth/passkey/finish", { ticket: ch.ticket, credential: credentialJSON(cred) });
    f.reset();
    loggedIn(me);
  } catch (e) {
    $("login-error").textContent = e.message;
  }
});

// ---------- Página: mi cuenta ----------

function field(label, attrs) {
  return el("label", {}, label, el("input", { attrs }));
}

function showTOTPSecret(prefix, r) {
  $(prefix + "-secret").textContent = r.secret.replace(/(.{4})/g, "$1 ").trim();
  $(prefix + "-uri").href = r.uri;
  const qr = $(prefix + "-qr");
  if (qr) {
    qr.classList.toggle("hidden", !r.qr);
    if (r.qr) qr.src = r.qr;
  }
}

/** Muestra un resultado en el párrafo de mensajes de una tarjeta. */
function cardMsg(id, text, ok) {
  const p = $(id);
  p.textContent = text;
  p.classList.toggle("info", Boolean(ok));
}

const pageCuenta = {
  mount() {
    setTitle(t("Mi cuenta"), "");
    const me = st.me;
    const info = el("dl", { class: "pc-info" }, ...[
      [t("Usuario"), me.username], [t("Nombre visible"), me.display_name || me.username], [t("Rol"), ROLE_LABELS[me.role] || me.role],
    ].flatMap(([k, v]) => [el("div", {}, el("dt", { text: k }), el("dd", { text: v }))]));
    // Idioma de la consola (se guarda en este navegador).
    const langSel = el("select", { attrs: { id: "lang-select", "aria-label": t("Idioma") } },
      el("option", { text: "Español", attrs: { value: "es", lang: "es" } }),
      el("option", { text: "English", attrs: { value: "en", lang: "en" } }));
    langSel.value = LANG;
    langSel.addEventListener("change", () => setLang(langSel.value));
    info.append(el("div", {}, el("dt", { text: t("Idioma") }), el("dd", {}, langSel)));

    // Contraseña.
    const pw = el("form", { class: "account-form", attrs: { id: "password-form" } },
      el("h2", { class: "section-title", text: t("Contraseña") }),
      field(t("Contraseña actual"), { name: "current", type: "password", autocomplete: "current-password", required: "" }),
      field(t("Contraseña nueva (12 caracteres o más)"), { name: "new", type: "password", autocomplete: "new-password", minlength: "12", required: "" }),
      field(t("Repetir la contraseña nueva"), { name: "new2", type: "password", autocomplete: "new-password", minlength: "12", required: "" }),
      el("p", { class: "muted small", text: t("Al cambiarla se cierran tus sesiones abiertas en otros navegadores.") }),
      el("button", { class: "primary", text: t("Cambiar contraseña"), icon: "lock", attrs: { type: "submit" } }),
      el("p", { class: "error", attrs: { id: "password-msg", role: "alert" } }));
    pw.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      try {
        if (pw.new.value !== pw.new2.value) throw new Error(t("Las contraseñas nuevas no coinciden."));
        await api("POST", "/api/account/password", { current: pw.current.value, new: pw.new.value });
        pw.reset();
        cardMsg("password-msg", t("Contraseña cambiada."), true);
      } catch (e) {
        cardMsg("password-msg", e.message);
      }
    });

    // App de autenticación (TOTP).
    const tf = el("form", { class: "account-form", attrs: { id: "totp-form" } },
      el("h2", { class: "section-title", text: t("App de autenticación") }),
      el("p", { class: "muted small", attrs: { id: "totp-state" } }),
      el("div", { class: "card-actions" },
        el("button", { class: "ghost", text: t("Cambiar de app"), icon: "device-mobile", attrs: { type: "button", id: "totp-begin" } }),
        el("button", { class: "ghost danger-text", text: t("Quitar app"), icon: "trash", attrs: { type: "button", id: "totp-remove" } })),
      el("div", { class: "hidden", attrs: { id: "totp-fields" } },
        el("p", { class: "small", text: t("Escanea este código con la app nueva:") }),
        el("img", { class: "totp-qr hidden", attrs: { id: "totp-qr", alt: t("Código QR para la app de autenticación") } }),
        el("p", { class: "muted small", text: t("Si no puedes escanearlo, usa «Ingresar una clave de configuración» con esta clave:") }),
        el("p", { class: "setup-secret" }, el("code", { attrs: { id: "totp-secret" } })),
        el("p", { class: "muted small" }, t("Tipo: basada en tiempo. "), el("a", { text: t("Abrir en la app"), attrs: { id: "totp-uri", href: "#" } })),
        field(t("Código de 6 dígitos de la app nueva"), { name: "totp", inputmode: "numeric", autocomplete: "one-time-code", pattern: "[0-9]{6}", maxlength: "6" })),
      el("div", { class: "hidden", attrs: { id: "totp-confirm" } },
        field(t("Tu contraseña"), { name: "password", type: "password", autocomplete: "current-password" }),
        el("button", { class: "primary", text: t("Confirmar"), attrs: { type: "submit", id: "totp-submit" } })),
      el("p", { class: "error", attrs: { id: "totp-msg", role: "alert" } }));
    let totpMode = "";
    const totpReset = () => {
      totpMode = "";
      tf.reset();
      for (const id of ["totp-fields", "totp-confirm"]) $(id).classList.add("hidden");
      pageCuenta.factors();
    };
    tf.querySelector("#totp-begin").addEventListener("click", async () => {
      try {
        showTOTPSecret("totp", await api("POST", "/api/account/totp/begin"));
        totpMode = "replace";
        $("totp-fields").classList.remove("hidden");
        $("totp-confirm").classList.remove("hidden");
        $("totp-submit").textContent = t("Guardar app nueva");
        tf.totp.required = true;
        tf.password.required = true;
        tf.totp.focus();
      } catch (e) {
        cardMsg("totp-msg", e.message);
      }
    });
    tf.querySelector("#totp-remove").addEventListener("click", () => {
      totpMode = "remove";
      $("totp-fields").classList.add("hidden");
      $("totp-confirm").classList.remove("hidden");
      $("totp-submit").textContent = t("Quitar la app");
      tf.totp.required = false;
      tf.password.required = true;
      tf.password.focus();
    });
    tf.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      try {
        if (totpMode === "remove") {
          await api("POST", "/api/account/totp/remove", { password: tf.password.value });
          cardMsg("totp-msg", t("App de autenticación quitada: entras con tu passkey."), true);
        } else {
          await api("POST", "/api/account/totp", { password: tf.password.value, totp: tf.totp.value.trim() });
          cardMsg("totp-msg", t("App de autenticación guardada."), true);
        }
        st.me = await api("GET", "/api/me");
        totpReset();
      } catch (e) {
        cardMsg("totp-msg", e.message);
      }
    });

    // Passkeys.
    const pf = el("form", { class: "account-form", attrs: { id: "passkey-form" } },
      el("h2", { class: "section-title", text: "Passkeys" }),
      el("p", { class: "muted small", text: t("Windows Hello, Touch ID o una llave de seguridad. Sirven en lugar del código de la app: entras con tu contraseña y la passkey.") }),
      el("ul", { class: "passkey-list", attrs: { id: "passkey-list" } }),
      field(t("Nombre de la passkey nueva"), { name: "name", maxlength: "40", placeholder: t("Ej.: YubiKey azul, Hello de la notebook") }),
      field(t("Tu contraseña"), { name: "password", type: "password", autocomplete: "current-password", required: "" }),
      el("button", { class: "primary", text: t("Agregar passkey"), icon: "key", attrs: { type: "submit" } }),
      el("p", { class: "error", attrs: { id: "passkey-msg", role: "alert" } }));
    pf.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      try {
        await registerPasskey(pf.name.value.trim(), pf.password.value);
        pf.reset();
        cardMsg("passkey-msg", t("Passkey agregada."), true);
        st.me = await api("GET", "/api/me");
        pageCuenta.factors();
      } catch (e) {
        cardMsg("passkey-msg", e.message);
      }
    });

    $("page").replaceChildren(el("div", { class: "card pc-card" }, info),
      el("div", { class: "account-cols" },
        el("div", { class: "card" }, pw),
        el("div", { class: "card" }, tf),
        el("div", { class: "card" }, pf),
        myWebhookCard()));
    pageCuenta.factors();
  },
  /** Actualiza el estado del TOTP y la lista de passkeys. */
  async factors() {
    const me = st.me;
    $("totp-state").textContent = me.has_totp
      ? t("Tienes una app de autenticación. Si cambias de teléfono o de app, registra la nueva: la anterior deja de servir.")
      : t("No tienes app de autenticación: entras con tu passkey. Puedes agregar una app como respaldo.");
    $("totp-begin").textContent = me.has_totp ? t("Cambiar de app") : t("Agregar app");
    // Solo se puede quitar el TOTP si queda una passkey.
    $("totp-remove").classList.toggle("hidden", !me.has_totp || !me.passkeys);
    let list = [];
    try {
      list = await api("GET", "/api/account/passkeys");
    } catch (e) {
      cardMsg("passkey-msg", e.message);
      return;
    }
    const last = !me.has_totp && list.length === 1;
    $("passkey-list").replaceChildren(...(list.length ? list.map((p) => el("li", {},
      el("div", {}, el("div", { class: "name", text: p.name }),
        el("div", { class: "sub", text: t("Agregada ") + fmtSeen(p.created_at) + " · " + (p.last_used_at ? t("usada ") + fmtSeen(p.last_used_at) : t("sin usar")) })),
      el("button", {
        class: "ghost sm", text: t("Quitar"), title: last ? t("Es tu único segundo factor") : "",
        attrs: Object.assign({ type: "button" }, last ? { disabled: "" } : {}),
        on: { click: () => pageCuenta.removePasskey(p) },
      }))) : [el("li", { class: "muted small", text: t("Todavía no tienes passkeys.") })]));
  },
  async removePasskey(p) {
    if (!confirm(t("¿Quitar la passkey «{0}»? Ya no podrás entrar con ella.", p.name))) return;
    try {
      await api("DELETE", "/api/account/passkeys/" + p.id);
      st.me = await api("GET", "/api/me");
      cardMsg("passkey-msg", t("Passkey quitada."), true);
    } catch (e) {
      cardMsg("passkey-msg", e.message);
    }
    pageCuenta.factors();
  },
  update() { /* formularios: no se redibujan con el sondeo */ },
};

$("menu-account").addEventListener("click", () => {
  $("user-menu").classList.add("hidden");
  location.hash = "#/cuenta";
});

// ---------- Primer ingreso con contraseña temporal ----------

async function showAccountSetup(me) {
  stopPolling();
  st.me = null;
  for (const v of ["view-login", "view-app", "view-viewer", "view-setup"]) $(v).classList.add("hidden");
  $("view-account-setup").classList.remove("hidden");
  $("as-user").textContent = me.display_name || me.username;
  $("as-error").textContent = "";
  const withPasskey = Boolean(me.passkeys);
  $("as-totp").classList.toggle("hidden", withPasskey);
  $("as-passkey-ok").classList.toggle("hidden", !withPasskey);
  $("account-setup-form").totp.required = !withPasskey;
  try {
    showTOTPSecret("as", await api("POST", "/api/account/totp/begin"));
  } catch (e) {
    $("as-error").textContent = e.message;
  }
  $("account-setup-form").password.focus();
}

$("account-setup-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const f = ev.target;
  $("as-error").textContent = "";
  try {
    if (f.password.value !== f.password2.value) throw new Error(t("Las contraseñas no coinciden."));
    await api("POST", "/api/account/setup", { password: f.password.value, totp: f.totp.value.trim() });
    f.reset();
    $("view-account-setup").classList.add("hidden");
    loggedIn(await api("GET", "/api/me"));
  } catch (e) {
    $("as-error").textContent = e.message;
  }
});

$("as-passkey").addEventListener("click", async () => {
  $("as-error").textContent = "";
  try {
    await registerPasskey(t("Passkey"), "");
    $("as-totp").classList.add("hidden");
    $("as-passkey-ok").classList.remove("hidden");
    $("account-setup-form").totp.required = false;
    $("account-setup-form").totp.value = "";
    $("account-setup-form").password.focus();
  } catch (e) {
    $("as-error").textContent = e.message;
  }
});

$("as-logout").addEventListener("click", async () => {
  try { await api("POST", "/api/auth/logout"); } catch { /* igual se sale */ }
  $("account-setup-form").reset();
  showLogin();
});

// ---------- Página: marca (solo administradores) ----------

const IMAGE_TYPES = ["image/png", "image/jpeg", "image/webp"];
const fmtMB = (n) => (n / 1048576).toLocaleString(undefined, { maximumFractionDigits: 1 }) + " MB";

/** Revisa la imagen antes de subirla (los mismos límites que aplica el servidor). */
async function checkBrandImage(file, lim) {
  if (!IMAGE_TYPES.includes(file.type)) throw new Error(t("La imagen debe ser PNG, JPG o WebP."));
  if (file.size > lim.max_bytes) {
    throw new Error(t("La imagen pesa {0} y el máximo es {1}. Redúcela o guárdala como JPG o WebP.", fmtMB(file.size), fmtMB(lim.max_bytes)));
  }
  let bmp = null;
  try { bmp = await createImageBitmap(file); } catch { return; } // el servidor la revisa igual
  const w = bmp.width, h = bmp.height;
  bmp.close();
  if (w > lim.max_side || h > lim.max_side) {
    throw new Error(t("La imagen mide {0} × {1} píxeles y el máximo es {2} por lado.", w, h, lim.max_side));
  }
}

/** Sube una imagen de la marca (cuerpo crudo con su tipo). */
async function uploadBrandImage(kind, file, lim) {
  await checkBrandImage(file, lim);
  const res = await fetch("/api/brand/" + kind, {
    method: "PUT", credentials: "same-origin", headers: { "Content-Type": file.type }, body: file,
  });
  let data = null;
  try { data = await res.json(); } catch { data = null; }
  if (res.status === 401) { showLogin(); throw new Error(t("Tu sesión venció. Vuelve a entrar.")); }
  if (res.status === 413) throw new Error(t("La imagen es demasiado grande: el máximo es {0}.", fmtMB(lim.max_bytes)));
  if (!res.ok) throw new Error(tServer(data && data.error) || ("error " + res.status));
  return data;
}

/** Campo de color: selector + texto #rrggbb + «por defecto» (vacío). */
function colorField(label, name, value, placeholder) {
  const text = el("input", { attrs: { name, maxlength: "7", placeholder, spellcheck: "false", autocomplete: "off", class: "color-text" } });
  const pick = el("input", { attrs: { type: "color", "aria-label": label } });
  text.value = value || "";
  pick.value = value || placeholder || "#ffffff";
  pick.addEventListener("input", () => { text.value = pick.value; });
  text.addEventListener("input", () => { if (/^#[0-9a-fA-F]{6}$/.test(text.value)) pick.value = text.value; });
  const reset = el("button", { class: "link", text: t("Por defecto"), attrs: { type: "button" },
    on: { click: () => { text.value = ""; pick.value = placeholder || "#ffffff"; } } });
  return el("label", {}, label, el("span", { class: "color-field" }, pick, text, reset));
}

/** Tarjeta de una imagen (logo o fondo) con vista previa, subir y quitar. */
function imageCard(kind, title, hint, url, lim) {
  const input = el("input", { attrs: { type: "file", accept: IMAGE_TYPES.join(","), hidden: "", id: kind + "-file" } });
  const preview = url
    ? el("img", { class: "brand-preview " + kind, attrs: { src: url, alt: "" } })
    : el("p", { class: "muted small", text: kind === "logo" ? t("Sin logo: se usa el de Open Connect o, con otro nombre, sus iniciales.") : t("Sin imagen de fondo.") });
  const msg = el("p", { class: "error", attrs: { id: kind + "-msg", role: "alert" } });
  input.addEventListener("change", async () => {
    if (!input.files.length) return;
    try {
      msg.textContent = "";
      await uploadBrandImage(kind, input.files[0], lim);
      brandSaved(kind === "logo" ? t("Logo guardado.") : t("Fondo guardado."));
    } catch (e) {
      msg.textContent = e.message;
    }
    input.value = "";
  });
  const actions = el("div", { class: "card-actions" },
    el("button", { class: "ghost", text: url ? t("Cambiar…") : t("Subir…"), icon: "upload", attrs: { type: "button", id: kind + "-upload" }, on: { click: () => input.click() } }));
  if (url) {
    actions.append(el("button", { class: "ghost danger-text", text: t("Quitar"), icon: "trash", attrs: { type: "button", id: kind + "-remove" },
      on: { click: async () => {
        try {
          await api("DELETE", "/api/brand/" + kind);
          brandSaved(kind === "logo" ? t("Logo quitado.") : t("Fondo quitado."));
        } catch (e) { msg.textContent = e.message; }
      } } }));
  }
  const side = kind === "logo" ? lim.logo_side : lim.background_side;
  const limits = el("p", { class: "limits-note", attrs: { id: kind + "-limits" } }, icon("info-circle"),
    el("span", { text: t("PNG, JPG o WebP de hasta {0} y {1} × {2} píxeles. ", fmtMB(lim.max_bytes), lim.max_side, lim.max_side) +
      t("Se reduce a {0} píxeles por lado como máximo.", side) }));
  return el("div", { class: "card brand-card" }, el("h2", { class: "section-title", text: title }),
    el("p", { class: "muted small", text: hint }), limits, preview, actions, input, msg);
}

/** Recarga la consola para aplicar la marca nueva en todos lados, con un aviso. */
function brandSaved(text) {
  try { sessionStorage.setItem("oc.brandMsg", text); } catch { /* sin almacenamiento */ }
  location.reload();
}

const pageMarca = {
  async mount() {
    setTitle(t("Marca"), t("Nombre, logo y colores que ven tus clientes y tus técnicos"));
    if (!isAdmin()) {
      $("page").replaceChildren(el("p", { class: "pc-hint", text: t("Solo un administrador puede ver esta página.") }));
      return;
    }
    let b;
    try {
      b = await api("GET", "/api/brand");
    } catch (e) {
      showMsg(e.message);
      return;
    }
    const d = b.defaults;
    const textField = (label, name, value, ph, max) => {
      const i = el("input", { attrs: { name, maxlength: String(max), placeholder: ph } });
      i.value = value || "";
      return el("label", {}, label, i);
    };
    const intro = el("textarea", { attrs: { name: "help_intro", maxlength: "300", rows: "3", placeholder: d.help_intro } });
    intro.value = b.help_intro || "";
    const credit = el("input", { attrs: { type: "checkbox", name: "credit" } });
    credit.checked = !b.hide_credit;

    const form = el("form", { class: "card brand-form", attrs: { id: "brand-form" } },
      el("h2", { class: "section-title", text: t("Nombre y colores") }),
      textField(t("Nombre del producto"), "name", b.name, d.name, 40),
      el("p", { class: "muted small", attrs: { id: "brand-exe" } }),
      colorField(t("Color principal (botones y enlaces)"), "color", b.color, d.color),
      el("label", { class: "check" }, credit, t(" Mostrar «con tecnología de Open Connect» (solo con marca propia)")),
      el("h2", { class: "section-title", text: t("Página de ayuda") }),
      textField(t("Título"), "help_title", b.help_title, d.help_title, 60),
      el("label", {}, t("Texto de bienvenida"), intro),
      textField(t("Pie de página"), "help_footer", b.help_footer, d.help_footer, 120),
      colorField(t("Color de fondo"), "bg_color", b.bg_color, "#f5f7f9"),
      el("div", { class: "card-actions" },
        el("button", { class: "primary", text: t("Guardar"), attrs: { type: "submit" } }),
        el("a", { class: "ghost button-link", text: t("Ver la página de ayuda ↗"), attrs: { href: b.public_url + "/", target: "_blank", rel: "noopener" } })),
      el("p", { class: "error", attrs: { id: "brand-msg", role: "alert" } }));
    const exeNote = () => {
      $("brand-exe").textContent = t("Lo ven tus clientes en la ayuda, junto al reloj y en Aplicaciones. Programa que descargan: ") +
        b.exe_name + (form.name.value.trim() !== (b.name || "") ? t(" (cambia al guardar).") : ".");
    };
    form.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      const body = {
        name: form.name.value.trim(), color: form.color.value.trim(), bg_color: form.bg_color.value.trim(),
        help_title: form.help_title.value.trim(), help_intro: form.help_intro.value.trim(),
        help_footer: form.help_footer.value.trim(), hide_credit: !form.credit.checked,
      };
      try {
        await api("PUT", "/api/brand", body);
        brandSaved(t("Marca guardada. Las PCs instaladas reciben el nombre nuevo al conectarse."));
      } catch (e) {
        $("brand-msg").textContent = e.message;
      }
    });

    $("page").replaceChildren(el("div", { class: "brand-cols" },
      form,
      el("div", { class: "brand-side" },
        imageCard("logo", t("Logo"), t("Idealmente cuadrado o apaisado y con fondo transparente. También es el ícono del programa en las PCs de tus clientes (junto al reloj y en Aplicaciones)."), b.logo_url, b.limits),
        imageCard("background", t("Imagen de fondo de la ayuda"), t("Se ajusta a la ventana. Si hay imagen, tapa el color de fondo."), b.background_url, b.limits))));
    form.name.addEventListener("input", exeNote);
    exeNote();
  },
  update() { /* formulario: no se redibuja con el sondeo */ },
};

// Aviso que deja brandSaved antes de recargar.
try {
  const m = sessionStorage.getItem("oc.brandMsg");
  if (m) {
    sessionStorage.removeItem("oc.brandMsg");
    window.addEventListener("load", () => setTimeout(() => showMsg(m, "info"), 300));
  }
} catch { /* sin almacenamiento */ }

// ---------- Avisos por webhook ----------

const WEBHOOK_KINDS = [
  ["slack", "Slack"],
  ["teams", "Microsoft Teams"],
  ["discord", "Discord"],
  ["json", t("JSON genérico")],
];
const kindLabel = (k) => (WEBHOOK_KINDS.find(([v]) => v === k) || [k, k])[1];

function kindSelect(name, value) {
  const s = el("select", { attrs: { name } }, ...WEBHOOK_KINDS.map(([v, l]) => el("option", { text: l, attrs: { value: v } })));
  s.value = value || "slack";
  return s;
}

/** Estado del último envío de un webhook. */
function webhookStatus(w) {
  if (w.last_error) {
    const msg = t("Falló ") + fmtSeen(w.last_error_at) + ": " + tServer(w.last_error);
    return el("span", { class: "danger-text webhook-error", text: msg, title: msg });
  }
  if (w.last_ok_at) return el("span", {}, el("span", { class: "dot online" }), t("Entregado ") + fmtSeen(w.last_ok_at));
  return el("span", { class: "muted", text: t("Todavía sin envíos") });
}

const WEBHOOK_HELP = t("Slack: Aplicaciones › Incoming Webhooks. Teams: en el canal, Flujos de trabajo › «Publicar en un canal cuando se recibe una solicitud de webhook». Discord: Configuración del canal › Integraciones › Webhooks. JSON genérico: un POST con {event, product, title, text, at, data}.");

/** Selector del idioma de los avisos de un webhook (los nombres van en su idioma). */
function noticeLangSelect(value, onChange, name = "notice_lang") {
  const s = el("select", { attrs: { name, "aria-label": t("Idioma de los avisos") } },
    el("option", { text: "Español", attrs: { value: "es", lang: "es" } }),
    el("option", { text: "English", attrs: { value: "en", lang: "en" } }));
  s.value = value === "en" ? "en" : "es";
  if (onChange) s.addEventListener("change", () => onChange(s.value));
  return s;
}

const pageAvisos = {
  mount() {
    setTitle(t("Avisos"), t("Webhooks que reciben los avisos de seguridad"));
    if (!isAdmin()) {
      $("page").replaceChildren(el("p", { class: "pc-hint", text: t("Solo un administrador puede ver esta página.") }));
      return;
    }
    const form = el("form", { class: "card account-form", attrs: { id: "webhook-form" } },
      el("h2", { class: "section-title", text: t("Agregar un webhook") }),
      el("label", {}, t("Nombre"), el("input", { attrs: { name: "name", maxlength: "60", required: "", placeholder: t("Ej.: Canal de seguridad") } })),
      el("label", {}, t("Tipo"), kindSelect("kind")),
      el("label", {}, t("Dirección del webhook"), el("input", { attrs: { name: "url", type: "url", required: "", placeholder: "https://…", autocomplete: "off", spellcheck: "false" } })),
      el("label", {}, t("Idioma de los avisos"), noticeLangSelect(LANG)),
      el("p", { class: "muted small", text: WEBHOOK_HELP }),
      el("button", { class: "primary", text: t("Agregar"), icon: "plus", attrs: { type: "submit" } }),
      el("p", { class: "error", attrs: { id: "webhook-msg", role: "alert" } }));
    form.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      try {
        await api("POST", "/api/webhooks", { name: form.name.value.trim(), kind: form.kind.value, url: form.url.value.trim(),
          lang: form.notice_lang.value });
        form.reset();
        form.notice_lang.value = LANG;
        cardMsg("webhook-msg", t("Webhook agregado. Usa «Probar» para ver que llegue."), true);
        pageAvisos.update();
      } catch (e) {
        cardMsg("webhook-msg", e.message);
      }
    });
    const wrap = makeTable("webhooks-body", [
      { key: "name", label: t("Nombre") }, { key: "kind", label: t("Tipo") }, { key: "dest", label: t("Destino") },
      { key: "lang", label: t("Idioma") }, { key: "status", label: t("Último envío") }, { key: "", label: "", cls: "actions" },
    ], {}, () => {});
    wrap.id = "webhooks-wrap";
    const events = el("div", { class: "card" },
      el("h2", { class: "section-title", text: t("Qué se avisa") }),
      el("ul", { class: "plain-list" },
        el("li", { text: t("Inicio de sesión nuevo: un usuario entra con un navegador o desde una red que no había usado (también le llega a su propio webhook, si cargó uno en Mi cuenta).") }),
        el("li", { text: t("Equipo inscrito, equipo revocado y PC eliminada.") }),
        el("li", { text: t("Usuarios: alta, cambio de rol o nombre, desactivar, reactivar y restablecer acceso.") }),
        el("li", { text: t("Respaldos: uno que falla y una restauración.") })),
      el("p", { class: "muted small", text: t("Cada webhook recibe los avisos en su idioma: se elige al agregarlo y se cambia en la lista.") }));
    $("page").replaceChildren(wrap, el("div", { class: "account-cols avisos-cols" }, form, events));
    pageAvisos.update();
  },
  async update(force) {
    if (!isAdmin() || !$("webhooks-body")) return;
    let list;
    try {
      list = await api("GET", "/api/webhooks");
    } catch (e) {
      showMsg(e.message);
      return;
    }
    // El sondeo pasa por acá cada pocos segundos: sin cambios no se redibuja, para no
    // cerrar un selector de idioma abierto.
    const body = $("webhooks-body");
    const key = JSON.stringify(list);
    if (!body || (!force && body.drawnKey === key)) return;
    body.drawnKey = key;
    body.replaceChildren(...(list.length ? list.map((w) => el("tr", { attrs: { "data-webhook": w.name } },
      el("td", { class: "name", text: w.name }),
      el("td", { text: kindLabel(w.kind) }),
      el("td", { class: "muted", text: w.url_hint }),
      el("td", {}, noticeLangSelect(w.lang, (lang) => pageAvisos.setLang(w, lang))),
      el("td", {}, webhookStatus(w)),
      el("td", { class: "actions" },
        el("button", { class: "ghost sm", text: t("Probar"), icon: "send", attrs: { type: "button" }, on: { click: () => pageAvisos.test(w) } }),
        el("button", { class: "ghost sm danger-text", text: t("Quitar"), icon: "trash", attrs: { type: "button" }, on: { click: () => pageAvisos.remove(w) } })))) :
      [emptyRow(6, t("Todavía no hay webhooks: los avisos no se mandan a ningún lado."))]));
  },
  async setLang(w, lang) {
    try {
      await api("PUT", "/api/webhooks/" + w.id + "/lang", { lang });
      showMsg(t("«{0}» recibe los avisos en {1}.", w.name, lang === "en" ? t("inglés") : t("español")), "info");
    } catch (e) {
      showMsg(e.message);
    }
    pageAvisos.update(true);
  },
  async test(w) {
    try {
      await api("POST", "/api/webhooks/" + w.id + "/test");
      showMsg(t("Aviso de prueba entregado a «{0}».", w.name), "info");
    } catch (e) {
      showMsg(e.message);
    }
    pageAvisos.update();
  },
  async remove(w) {
    if (!confirm(t("¿Quitar el webhook «{0}»? Dejará de recibir avisos.", w.name))) return;
    try {
      await api("DELETE", "/api/webhooks/" + w.id);
    } catch (e) {
      showMsg(e.message);
    }
    pageAvisos.update();
  },
};

/** Tarjeta «Mis avisos» de Mi cuenta: el webhook propio (inicios de sesión nuevos). */
function myWebhookCard() {
  const f = el("form", { class: "account-form", attrs: { id: "mywebhook-form" } },
    el("h2", { class: "section-title", text: t("Mis avisos") }),
    el("p", { class: "muted small", text: t("Si alguien entra con tu cuenta desde un navegador o una red que no usaste, te avisamos a este webhook (por ejemplo, un canal tuyo de Slack o Discord).") }),
    el("div", { attrs: { id: "mywebhook-current" } }),
    el("label", {}, t("Tipo"), kindSelect("kind")),
    el("label", {}, t("Dirección del webhook"), el("input", { attrs: { name: "url", type: "url", required: "", placeholder: "https://…", autocomplete: "off", spellcheck: "false" } })),
    el("label", {}, t("Idioma de los avisos"), noticeLangSelect(LANG)),
    el("button", { class: "primary", text: t("Guardar"), attrs: { type: "submit" } }),
    el("p", { class: "error", attrs: { id: "mywebhook-msg", role: "alert" } }));
  const load = async () => {
    let w = null;
    try { w = await api("GET", "/api/account/webhook"); } catch { /* se muestra vacío */ }
    const cur = $("mywebhook-current");
    if (!cur) return;
    if (!w) {
      cur.replaceChildren(el("p", { class: "small", text: t("No tienes un webhook propio.") }));
      return;
    }
    f.notice_lang.value = w.lang === "en" ? "en" : "es";
    cur.replaceChildren(el("p", { class: "small" }, el("strong", { text: kindLabel(w.kind) }), " · ", w.url_hint),
      el("label", {}, t("Idioma de los avisos"), noticeLangSelect(w.lang, async (lang) => {
        try { await api("PUT", "/api/account/webhook/lang", { lang }); cardMsg("mywebhook-msg", t("Guardado."), true); }
        catch (e) { cardMsg("mywebhook-msg", e.message); }
        load();
      }, "current_lang")),
      el("p", { class: "small" }, webhookStatus(w)),
      el("div", { class: "card-actions" },
        el("button", { class: "ghost sm", text: t("Probar"), icon: "send", attrs: { type: "button", id: "mywebhook-test" }, on: { click: async () => {
          try { await api("POST", "/api/account/webhook/test"); cardMsg("mywebhook-msg", t("Aviso de prueba entregado."), true); }
          catch (e) { cardMsg("mywebhook-msg", e.message); }
          load();
        } } }),
        el("button", { class: "ghost sm danger-text", text: t("Quitar"), icon: "trash", attrs: { type: "button" }, on: { click: async () => {
          try { await api("DELETE", "/api/account/webhook"); cardMsg("mywebhook-msg", t("Webhook quitado."), true); }
          catch (e) { cardMsg("mywebhook-msg", e.message); }
          load();
        } } })));
  };
  f.addEventListener("submit", async (ev) => {
    ev.preventDefault();
    try {
      await api("PUT", "/api/account/webhook", { kind: f.kind.value, url: f.url.value.trim(), lang: f.notice_lang.value });
      f.url.value = "";
      cardMsg("mywebhook-msg", t("Webhook guardado. Usa «Probar» para ver que llegue."), true);
      load();
    } catch (e) {
      cardMsg("mywebhook-msg", e.message);
    }
  });
  load();
  return el("div", { class: "card" }, f);
}

// ---------- Página: respaldos (solo administradores) ----------

const BK_KINDS = [["local", t("Carpeta del servidor")], ["smb", t("Carpeta de red (Windows / Samba)")], ["ftp", t("FTP o FTPS")],
  ["sftp", "SFTP"], ["s3", t("S3 (Amazon, Backblaze, Wasabi, MinIO…)")]];
// Campos de cada destino: [nombre, etiqueta, tipo, ayuda].
const BK_FIELDS = {
  local: [],
  smb: [["host", t("Servidor"), "text", t("Nombre o IP del equipo con la carpeta compartida")], ["port", t("Puerto"), "number", "445"],
    ["share", t("Recurso compartido"), "text", t("Ej.: Respaldos")], ["dir", t("Carpeta dentro del recurso"), "text", t("Ej.: open-connect")],
    ["domain", t("Dominio (opcional)"), "text", ""], ["user", t("Usuario"), "text", ""], ["password", t("Contraseña"), "password", ""]],
  ftp: [["host", t("Servidor"), "text", ""], ["port", t("Puerto"), "number", "21"], ["tls", t("Usar TLS (FTPS explícito)"), "checkbox", ""],
    ["user", t("Usuario"), "text", ""], ["password", t("Contraseña"), "password", ""], ["dir", t("Carpeta"), "text", t("Ej.: respaldos/open-connect")]],
  sftp: [["host", t("Servidor"), "text", ""], ["port", t("Puerto"), "number", "22"], ["user", t("Usuario"), "text", ""],
    ["password", t("Contraseña"), "password", ""], ["dir", t("Carpeta"), "text", t("Ej.: respaldos/open-connect")],
    ["host_key", t("Clave del servidor (se confirma al probar)"), "readonly", ""]],
  s3: [["endpoint", "Endpoint", "text", t("Ej.: https://s3.us-east-1.amazonaws.com")], ["region", t("Región"), "text", t("Ej.: us-east-1")],
    ["bucket", "Bucket", "text", ""], ["prefix", t("Prefijo (carpeta)"), "text", t("Ej.: open-connect")],
    ["access_key", t("Access key"), "text", ""], ["secret_key", t("Secret key"), "password", ""],
    ["path_style", t("Direcciones con el bucket en la ruta (MinIO y otros)"), "checkbox", ""]],
};
const utcOffsetHours = () => -new Date().getTimezoneOffset() / 60;
const localHour = (utc) => (((utc + utcOffsetHours()) % 24) + 24) % 24;
const utcHour = (local) => (((local - utcOffsetHours()) % 24) + 24) % 24;

const pageRespaldos = {
  cfg: null,
  async mount() {
    setTitle(t("Respaldos"), t("Copias cifradas de la base y las claves del servidor, y cómo restaurarlas"));
    if (!isAdmin()) {
      $("page").replaceChildren(el("p", { class: "pc-hint", text: t("Solo un administrador puede ver esta página.") }));
      return;
    }
    try {
      this.cfg = await api("GET", "/api/backups/settings");
    } catch (e) {
      showMsg(e.message);
      return;
    }
    const c = this.cfg;
    const kind = el("select", { attrs: { name: "kind", id: "bk-kind" } }, ...BK_KINDS.map(([v, t]) => {
      const o = el("option", { text: t, attrs: { value: v } });
      if (v === "local" && !c.local_dir) o.disabled = true;
      return o;
    }));
    kind.value = c.dest.kind || "local";
    const fields = el("div", { class: "bk-fields", attrs: { id: "bk-fields" } });
    const drawFields = () => {
      const k = kind.value;
      fields.replaceChildren(...BK_FIELDS[k].map(([name, label, type, help]) => {
        if (type === "checkbox") {
          const cb = el("input", { attrs: { type: "checkbox", name } });
          cb.checked = Boolean(c.dest.kind === k && c.dest[name]);
          return el("label", { class: "check-row" }, cb, label);
        }
        const inp = el("input", { attrs: { name, type: type === "readonly" ? "text" : type, autocomplete: "off" } });
        if (type === "readonly") inp.readOnly = true;
        if (type === "password") inp.placeholder = c.dest.kind === k && c.has_dest_password ? t("(sin cambios)") : "";
        else if (c.dest.kind === k && c.dest[name]) inp.value = String(c.dest[name]);
        if (help && type !== "password") inp.placeholder = inp.placeholder || help;
        return el("label", {}, label, inp);
      }));
      if (k === "local") fields.append(el("p", { class: "muted small", text: t("Se guardan en la carpeta de respaldos del servidor. Conviene además copiarlos a otro lugar: si se pierde el servidor, se pierden con él.") }));
    };
    kind.addEventListener("change", drawFields);
    drawFields();
    const enabled = el("input", { attrs: { type: "checkbox", name: "enabled" } });
    enabled.checked = c.enabled;
    const hour = el("select", { attrs: { name: "hour" } }, ...Array.from({ length: 24 }, (_, h) =>
      el("option", { text: String(h).padStart(2, "0") + ":00", attrs: { value: String(h) } })));
    hour.value = String(localHour(c.hour));
    const keep = el("input", { attrs: { type: "number", name: "keep", min: "1", max: "365", required: "" } });
    keep.value = String(c.keep);
    const pw = el("input", { attrs: { type: "password", name: "backup_password", autocomplete: "new-password", minlength: "12",
      placeholder: c.has_password ? t("(sin cambios)") : t("12 caracteres o más") } });
    const form = el("form", { class: "card account-form bk-form", attrs: { id: "bk-form" } },
      el("h2", { class: "section-title", text: t("Dónde se guardan") }),
      el("label", {}, t("Destino"), kind), fields,
      el("h2", { class: "section-title", text: t("Cuándo y cuántos") }),
      el("label", { class: "check-row" }, enabled, t("Respaldo automático todos los días")),
      el("label", {}, t("Hora (la de tu equipo)"), hour),
      el("label", {}, t("Respaldos que se guardan (los más viejos se borran)"), keep),
      el("h2", { class: "section-title", text: t("Contraseña de los respaldos") }),
      el("label", {}, t("Contraseña"), pw),
      el("p", { class: "muted small", text: t("Cifra cada respaldo. Guárdala fuera de este servidor: sin ella no se puede restaurar.") }),
      el("div", { class: "card-actions" },
        el("button", { class: "primary", text: t("Guardar"), attrs: { type: "submit" } }),
        el("button", { class: "ghost", text: t("Probar conexión"), attrs: { type: "button", id: "bk-test" }, on: { click: () => this.test() } })),
      el("p", { class: "error", attrs: { id: "bk-msg", role: "alert" } }));
    form.addEventListener("submit", (ev) => { ev.preventDefault(); this.save(); });

    const list = el("div", { class: "card", attrs: { id: "bk-list" } });
    const upFile = el("input", { attrs: { type: "file", id: "bk-file", accept: ".ocbak" } });
    const restore = el("form", { class: "card account-form", attrs: { id: "bk-restore" } },
      el("h2", { class: "section-title", text: t("Restaurar") }),
      el("p", { class: "small", text: t("Reemplaza todo lo de este servidor (PCs, sesiones, usuarios, auditoría, ajustes) por lo del respaldo y lo reinicia. Las sesiones abiertas se cortan.") }),
      el("label", {}, t("Respaldo"), el("select", { attrs: { id: "bk-pick" } })),
      el("label", {}, t("…o un archivo .ocbak de tu equipo"), upFile),
      el("label", {}, t("Contraseña del respaldo"), el("input", { attrs: { type: "password", id: "bk-rpw", autocomplete: "off", required: "" } })),
      el("label", { class: "check-row" }, el("input", { attrs: { type: "checkbox", id: "bk-sure", required: "" } }),
        t("Entiendo que se reemplaza todo lo que hay ahora")),
      el("button", { class: "danger", text: t("Restaurar"), attrs: { type: "submit" } }),
      el("p", { class: "muted small", text: t("Desde aquí solo se restauran respaldos de este mismo servidor. Para pasar a un servidor nuevo, usa el comando del servidor (ver la documentación de instalación).") }),
      el("p", { class: "error", attrs: { id: "bk-rmsg", role: "alert" } }));
    restore.addEventListener("submit", (ev) => { ev.preventDefault(); this.restore(); });
    $("page").replaceChildren(el("div", { class: "account-cols" }, form, el("div", {}, list, restore)));
    this.drawList();
  },
  update() { /* formulario: no se redibuja con el sondeo */ },

  formData() {
    const f = $("bk-form");
    const k = f.kind.value;
    const dest = { kind: k };
    for (const [name, , type] of BK_FIELDS[k]) {
      const inp = f.querySelector(`[name="${name}"]`);
      if (type === "checkbox") dest[name] = inp.checked;
      else if (type === "number") dest[name] = inp.value ? Number(inp.value) : 0;
      else if (inp.value) dest[name] = inp.value;
    }
    return { enabled: f.enabled.checked, hour: utcHour(Number(f.hour.value)), keep: Number(f.keep.value), dest,
      password: f.backup_password.value || undefined };
  },

  async test() {
    const data = this.formData();
    try {
      const r = await api("POST", "/api/backups/test", data);
      cardMsg("bk-msg", t("Conexión correcta: hay {0} respaldo(s) en el destino.", r.count), true);
    } catch (e) {
      // SFTP: la primera vez hay que confirmar la clave del servidor.
      const fp = e.data && e.data.fingerprint;
      if (fp && confirm(t("La clave del servidor SFTP es:\n\n{0}\n\n¿Es la de tu servidor? (compárala con la que muestra el administrador del servidor)", fp))) {
        $("bk-form").querySelector('[name="host_key"]').value = fp;
        return this.test();
      }
      cardMsg("bk-msg", e.message);
    }
  },

  async save() {
    try {
      this.cfg = await api("PUT", "/api/backups/settings", this.formData());
      $("bk-form").backup_password.value = "";
      $("bk-form").backup_password.placeholder = this.cfg.has_password ? t("(sin cambios)") : t("12 caracteres o más");
      cardMsg("bk-msg", t("Guardado."), true);
      this.drawList();
    } catch (e) {
      cardMsg("bk-msg", e.message);
    }
  },

  async drawList() {
    const box = $("bk-list");
    if (!box) return;
    const s = this.cfg.state;
    const head = el("h2", { class: "section-title" }, el("span", { text: t("Respaldos guardados") }),
      el("button", { class: "ghost sm", text: t("Respaldar ahora"), icon: "database", attrs: { type: "button", id: "bk-run" }, on: { click: () => this.run() } }));
    const last = s ? el("p", { class: "small " + (s.ok ? "" : "error"), attrs: { id: "bk-last" },
      text: t("Último: ") + fmtSeen(s.last_run) + (s.automatic ? t(" (automático)") : "") + " — " +
        (s.ok ? t("bien, ") + fmtBytes(s.size) : t("falló: ") + tServer(s.error)) }) : el("p", { class: "muted small", text: t("Todavía no se hizo ninguno.") });
    const body = el("tbody", { attrs: { id: "bk-body" } });
    box.replaceChildren(head, last, el("div", { class: "table-wrap" }, el("table", { class: "grid" },
      el("thead", {}, el("tr", {}, el("th", { text: t("Fecha") }), el("th", { text: t("Tamaño") }), el("th", { class: "actions" }))), body)));
    const pick = $("bk-pick");
    if (!this.cfg.configured) {
      body.replaceChildren(emptyRow(3, t("Configura y guarda el destino para ver los respaldos.")));
      return;
    }
    let items = [];
    try {
      items = await api("GET", "/api/backups");
    } catch (e) {
      body.replaceChildren(emptyRow(3, e.message));
      return;
    }
    body.replaceChildren(...(items.length ? items.map((b) => el("tr", { attrs: { "data-name": b.name } },
      el("td", {}, el("span", { text: fmtSeen(b.time) }), el("span", { class: "sub", text: b.name })),
      el("td", { text: fmtBytes(b.size) }),
      el("td", { class: "actions" }, el("a", { class: "button ghost sm", text: t("Descargar"), attrs: { href: "/api/backups/file/" + encodeURIComponent(b.name), download: b.name } }))))
      : [emptyRow(3, t("No hay respaldos en el destino."))]));
    if (pick) pick.replaceChildren(el("option", { text: t("— elige uno —"), attrs: { value: "" } }),
      ...items.map((b) => el("option", { text: fmtSeen(b.time) + " · " + fmtBytes(b.size), attrs: { value: b.name } })));
  },

  async run() {
    const btn = $("bk-run");
    btn.disabled = true;
    btn.textContent = t("Respaldando…");
    try {
      const r = await api("POST", "/api/backups/run");
      this.cfg.state = r;
    } catch (e) {
      this.cfg = await api("GET", "/api/backups/settings").catch(() => this.cfg);
      showMsg(t("El respaldo falló: ") + e.message);
    }
    this.drawList();
  },

  async restore() {
    const name = $("bk-pick").value, file = $("bk-file").files[0], password = $("bk-rpw").value;
    if (!name && !file) { cardMsg("bk-rmsg", t("Elige un respaldo o un archivo.")); return; }
    if (!confirm(t("¿Restaurar? Se reemplaza todo lo de este servidor y se reinicia."))) return;
    cardMsg("bk-rmsg", t("Restaurando…"), true);
    try {
      if (file) {
        const fd = new FormData();
        fd.append("file", file);
        fd.append("password", password);
        const res = await fetch("/api/backups/restore", { method: "POST", body: fd, credentials: "same-origin" });
        const data = await res.json().catch(() => ({}));
        if (!res.ok) throw new Error(tServer(data.error) || "error " + res.status);
      } else {
        await api("POST", "/api/backups/restore", { name, password });
      }
      cardMsg("bk-rmsg", t("Restaurado. El servidor se está reiniciando: vuelve a entrar en unos segundos."), true);
      setTimeout(() => location.reload(), 6000);
    } catch (e) {
      cardMsg("bk-rmsg", e.message);
    }
  },
};

// ---------- Página: seguridad (solo administradores) ----------

const pageSeguridad = {
  async mount() {
    setTitle(t("Seguridad"), t("Cierre por inactividad y redes que pueden abrir la consola"));
    if (!isAdmin()) {
      $("page").replaceChildren(el("p", { class: "pc-hint", text: t("Solo un administrador puede ver esta página.") }));
      return;
    }
    let s;
    try {
      s = await api("GET", "/api/security");
    } catch (e) {
      showMsg(e.message);
      return;
    }
    const idleIn = el("input", { attrs: { name: "idle_minutes", type: "number", min: "1", max: "720", required: "" } });
    idleIn.value = String(s.idle_minutes);
    const nets = el("textarea", { attrs: { name: "console_networks", rows: "6", spellcheck: "false",
      placeholder: t("Una por línea, por ejemplo:\n203.0.113.10\n198.51.100.0/24\n10.0.0.0/8") } });
    nets.value = s.console_networks.join("\n");
    const form = el("form", { class: "card account-form security-form", attrs: { id: "security-form" } },
      el("h2", { class: "section-title", text: t("Cierre por inactividad") }),
      el("label", {}, t("Minutos sin actividad hasta cerrar la sesión"), idleIn),
      el("p", { class: "muted small", text: t("Cuenta como actividad usar la consola o tener una sesión de control abierta. Un minuto antes se avisa.") }),
      el("h2", { class: "section-title", text: t("Redes que pueden abrir la consola") }),
      el("label", {}, t("Redes o IPs permitidas (vacío = cualquier red)"), nets),
      el("p", { class: "small" }, t("Tu IP actual: "), el("code", { text: s.your_ip, attrs: { id: "your-ip" } }),
        t(". No se puede guardar una lista que la deje afuera.")),
      s.server_networks.length
        ? el("p", { class: "muted small", text: t("Además, el servidor solo permite (CONSOLE_ALLOWED_CIDRS): ") + s.server_networks.join(", ") + "." })
        : null,
      el("p", { class: "muted small", text: t("La página de ayuda y los equipos no se ven afectados. Si alguien queda afuera, en el servidor: open-connect-admin clear-console-networks (o server admin clear-console-networks en Docker).") }),
      el("button", { class: "primary", text: t("Guardar"), attrs: { type: "submit" } }),
      el("p", { class: "error", attrs: { id: "security-msg", role: "alert" } }));
    form.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      try {
        const r = await api("PUT", "/api/security", {
          idle_minutes: Number(idleIn.value),
          console_networks: nets.value.split(/[\s,]+/).filter(Boolean),
        });
        nets.value = r.console_networks.join("\n");
        st.me.idle_minutes = r.idle_minutes;
        cardMsg("security-msg", t("Guardado."), true);
      } catch (e) {
        cardMsg("security-msg", e.message);
      }
    });
    $("page").replaceChildren(form);
  },
  update() { /* formulario: no se redibuja con el sondeo */ },
};

const PAGES = { panel: pagePanel, equipos: pageEquipos, sesiones: pageSesiones, empresas: pageEmpresas, pc: pagePC,
  usuarios: pageUsuarios, cuenta: pageCuenta, marca: pageMarca, avisos: pageAvisos, seguridad: pageSeguridad,
  respaldos: pageRespaldos };

// ---------- Acciones sobre equipos ----------

async function connectDevice(d) {
  try {
    const s = await api("POST", "/api/devices/" + encodeURIComponent(d.id) + "/connect");
    location.hash = "#/ver/" + s.id;
  } catch (e) {
    showMsg(e.message);
    refresh();
  }
}

async function updateDevice(d) {
  try {
    await api("POST", "/api/devices/" + encodeURIComponent(d.id) + "/update");
    showMsg(t("Actualizando {0} a la versión {1}: vuelve en línea en unos segundos.", d.client_name, st.latest), "info");
  } catch (e) {
    showMsg(e.message);
  }
  refresh();
}

async function revokeDevice(d) {
  if (!confirm(t("¿Revocar {0}? Ya no podrás conectarte hasta reinstalarlo.", d.client_name))) return;
  try {
    await api("POST", "/api/devices/" + encodeURIComponent(d.id) + "/revoke");
  } catch (e) {
    showMsg(e.message);
  }
  refresh();
}

async function endSession(id) {
  if (!confirm(t("¿Terminar la sesión?"))) return;
  try { await api("POST", "/api/sessions/" + encodeURIComponent(id) + "/end"); } catch (e) { alert(e.message); }
  refresh();
}

document.addEventListener("click", (ev) => {
  if (!ev.target.closest("#row-menu")) closeRowMenu();
  if (!ev.target.closest(".menu")) $("user-menu").classList.add("hidden");
});
document.addEventListener("keydown", (ev) => { if (ev.key === "Escape") closeRowMenu(); });

// ---------- Código nuevo ----------

function showNewCode(s, forWho) {
  st.newCode = { id: s.id, code: s.code, until: new Date(s.code_expires_at) };
  $("code-client").textContent = forWho;
  $("code-url").textContent = s.public_url.replace(/^https:\/\//, "");
  $("code").textContent = s.code.slice(0, 3) + " " + s.code.slice(3);
  $("code-card").classList.remove("hidden");
  if (countdownTimer) clearInterval(countdownTimer);
  const tick = () => {
    const left = Math.max(0, Math.round((st.newCode.until - Date.now()) / 1000));
    $("countdown").textContent = Math.floor(left / 60) + ":" + String(left % 60).padStart(2, "0");
    if (left === 0) { hideNewCode(); refresh(); }
  };
  tick();
  countdownTimer = setInterval(tick, 1000);
}

function hideNewCode() {
  if (countdownTimer) clearInterval(countdownTimer);
  countdownTimer = null;
  st.newCode = null;
  $("code-card").classList.add("hidden");
}

// El código solo se muestra mientras la sesión espera que el cliente lo use.
async function checkNewCode() {
  if (!st.newCode) return;
  let s = st.sessions.find((x) => x.id === st.newCode.id);
  if (!s) {
    try { s = await api("GET", "/api/sessions/" + st.newCode.id); } catch { return; }
  }
  if (s.state !== "pending") hideNewCode();
}

$("code-copy").addEventListener("click", async () => {
  if (!st.newCode) return;
  try {
    await navigator.clipboard.writeText(st.newCode.code);
    setLabel($("code-copy"), t("Copiado"), "check");
    setTimeout(() => setLabel($("code-copy"), t("Copiar"), "copy"), 1500);
  } catch { /* sin portapapeles */ }
});

// ---------- Diálogo: nueva sesión ----------
// Primero la empresa (con un botón para crearla ahí mismo) y después, si se quiere,
// una PC que ya tenga. Sin PC, la que se instale con el código queda en esa empresa
// con su nombre de Windows.

function fillSessionCompany(name) {
  const sel = $("session-company");
  sel.replaceChildren(el("option", { text: t("— Sin empresa —"), attrs: { value: "" } }),
    ...st.companies.map((c) => el("option", { text: c.name, attrs: { value: String(c.id) } })));
  const k = companyByName(name);
  sel.value = k ? String(k.id) : "";
}

function fillClientSelect(selectedId) {
  const k = st.companies.find((c) => String(c.id) === $("session-company").value);
  const name = k ? k.name : "";
  const sel = $("session-client");
  sel.replaceChildren(el("option", { text: t("— PC nueva (al instalar, con su nombre de Windows) —"), attrs: { value: "" } }),
    ...st.clients.filter((c) => (c.company || "") === name).sort((a, b) => fold(a.name).localeCompare(fold(b.name)))
      .map((c) => el("option", { text: c.name, attrs: { value: String(c.id) } })));
  sel.value = selectedId ? String(selectedId) : "";
  if (sel.value !== (selectedId ? String(selectedId) : "")) sel.value = "";
}

/** opts: {company: nombre (o "" sin empresa), clientId}. */
function openSessionDialog(opts = {}) {
  $("session-form").reset();
  fillSessionCompany(opts.company || "");
  fillClientSelect(opts.clientId);
  $("session-error").textContent = "";
  if (!$("dlg-session").open) $("dlg-session").showModal();
}

$("new-session").addEventListener("click", () => {
  if (st.page === "pc") {
    const c = st.clients.find((x) => x.id === st.pcId);
    openSessionDialog({ company: c ? c.company || "" : "", clientId: c ? c.id : null });
  } else {
    openSessionDialog({ company: st.page === "equipos" && st.dev.company !== "*" ? st.dev.company : "" });
  }
});

$("session-company").addEventListener("change", () => fillClientSelect(null));

$("session-new-company").addEventListener("click", () => openCompanyDialog(null, (k) => {
  fillSessionCompany(k.name);
  fillClientSelect(null);
}));

$("session-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const f = ev.target;
  const body = { note: f.note.value.trim() };
  if (f.client.value) body.client_id = Number(f.client.value);
  else if (f.company.value) body.company_id = Number(f.company.value);
  const pc = body.client_id ? st.clients.find((c) => c.id === body.client_id) : null;
  const k = st.companies.find((c) => c.id === body.company_id);
  try {
    const s = await api("POST", "/api/sessions", body);
    $("dlg-session").close();
    showNewCode(s, pc ? pc.name : k ? k.name : t("tu cliente"));
    // Ir a la PC de la sesión (o a Sesiones) para verla en la lista.
    location.hash = body.client_id ? "#/pc/" + body.client_id : "#/sesiones";
    refresh();
  } catch (e) {
    $("session-error").textContent = e.message;
  }
});

// ---------- Diálogo: empresa (nueva o renombrar) ----------

let editingCompany = null;
let companyDone = null;

/** company: la empresa a renombrar, o null para crear. onDone(empresa) al guardar. */
function openCompanyDialog(company, onDone) {
  editingCompany = company;
  companyDone = onDone || null;
  const f = $("company-form");
  f.reset();
  $("company-form-title").textContent = company ? t("Renombrar empresa") : t("Nueva empresa");
  f.name.value = company ? company.name : "";
  $("company-error").textContent = "";
  $("dlg-company").showModal();
}

$("new-company").addEventListener("click", () => openCompanyDialog(null));

$("company-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const name = ev.target.name.value.trim();
  try {
    const k = editingCompany
      ? await api("PUT", "/api/companies/" + editingCompany.id, { name })
      : await api("POST", "/api/companies", { name });
    $("dlg-company").close();
    if (editingCompany) {
      const old = editingCompany.name;
      if (st.dev.company === old) st.dev.company = k.name;
      if (st.ses.company === old) st.ses.company = k.name;
      if (collapsed.delete(old)) collapsed.add(k.name);
    }
    st.companies = await api("GET", "/api/companies");
    if (companyDone) companyDone(k);
    else if (!editingCompany) showMsg(t("Empresa «{0}» creada. Para sumarle equipos usa «Instalador», «Nueva sesión» o «Asignar equipos».", k.name), "info");
    refresh();
  } catch (e) {
    $("company-error").textContent = e.message;
  }
});

async function deleteCompany(k) {
  const pcs = st.clients.filter((c) => c.company === k.name).length;
  if (pcs) {
    showMsg(t("«{0}» todavía tiene {1}: muévelas a otra empresa o elimínalas antes de borrarla.", k.name, pcs === 1 ? "1 PC" : pcs + " PCs"));
    return;
  }
  if (!confirm(t("¿Borrar la empresa «{0}»? No tiene PCs; su historial de sesiones se conserva.", k.name))) return;
  try {
    await api("DELETE", "/api/companies/" + k.id);
    if (st.dev.company === k.name) st.dev.company = "*";
    if (st.ses.company === k.name) st.ses.company = "*";
    showMsg(t("Empresa «{0}» borrada.", k.name), "info");
  } catch (e) {
    showMsg(e.message);
  }
  refresh();
}

// ---------- Diálogo: instaladores de una empresa ----------
// Reutilizables: el mismo programa sirve para muchas PCs y todas quedan en la empresa.

let installersOf = null;

async function openInstallersDialog(k) {
  installersOf = k;
  $("installer-form").reset();
  $("installers-title").textContent = t("Instaladores de «{0}»", k.name);
  $("installers-list").replaceChildren(el("li", { class: "muted small", text: t("Cargando…") }));
  cardMsg("installers-msg", "");
  $("dlg-installers").showModal();
  await loadInstallers();
}

async function loadInstallers() {
  const k = installersOf;
  if (!k) return;
  try {
    const list = await api("GET", "/api/companies/" + k.id + "/installers");
    if (installersOf !== k) return; // se abrió el de otra empresa
    $("installers-list").replaceChildren(...(list.length ? list.map(installerItem)
      : [el("li", { class: "muted small", text: t("Todavía no hay instaladores para esta empresa.") })]));
  } catch (e) {
    cardMsg("installers-msg", e.message);
  }
}

function copyButton(label, text, hint) {
  const b = el("button", { class: "ghost sm", text: label, icon: "copy", title: hint, attrs: { type: "button" } });
  b.addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText(text);
      setLabel(b, t("Copiado"), "check");
      setTimeout(() => setLabel(b, label, "copy"), 1500);
    } catch {
      cardMsg("installers-msg", t("El navegador no dejó copiar el texto."));
    }
  });
  return b;
}

function installerItem(i) {
  const until = i.expires_at ? new Date(i.expires_at) : null;
  const when = !until ? t("Sin vencimiento")
    : (until <= new Date() ? t("Venció el {0}", until.toLocaleString(LANG, { dateStyle: "medium", timeStyle: "short" }))
      : t("Vence el {0}", until.toLocaleString(LANG, { dateStyle: "medium", timeStyle: "short" })));
  const uses = i.max_uses ? t("PCs instaladas: {0} de {1}", i.uses, i.max_uses) : t("PCs instaladas: {0}", i.uses);
  const actions = el("div", { class: "installer-actions" });
  if (i.open) {
    actions.append(
      el("a", { class: "button primary sm", text: t("Descargar"), attrs: { href: "/api/installers/" + i.id + "/file", download: "" } }),
      copyButton(t("Copiar enlace"), i.link, t("Para mandárselo a alguien: abre la página y descarga el instalador")),
      copyButton(t("Copiar comando"), i.command, t("Instala sin cuadros: pégalo en un PowerShell abierto como administrador, o úsalo en una directiva de grupo")));
  }
  actions.append(el("button", { class: "ghost sm danger-text", text: i.open ? t("Anular") : t("Quitar"), icon: "trash", attrs: { type: "button" }, on: { click: () => removeInstaller(i) } }));
  return el("li", { class: i.open ? "" : "closed", attrs: { "data-installer": String(i.id) } },
    el("div", {}, el("strong", { text: when }), " · ", uses),
    el("div", { class: "muted small", text: t("Creado {0} por {1}", fmtSeen(i.created_at), i.created_by) +
      (i.last_used_at ? t(" · última PC {0}", fmtSeen(i.last_used_at)) : "") }),
    actions);
}

async function removeInstaller(i) {
  if (i.open && !confirm(t("¿Anular este instalador? Ya no se podrán agregar PCs con él; las que ya se instalaron siguen igual."))) return;
  try {
    await api("DELETE", "/api/installers/" + i.id);
    cardMsg("installers-msg", "");
  } catch (e) {
    cardMsg("installers-msg", e.message);
  }
  loadInstallers();
}

$("installer-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const f = ev.target;
  try {
    await api("POST", "/api/companies/" + installersOf.id + "/installers", { days: Number(f.days.value), max_uses: Number(f.max_uses.value) || 0 });
    f.reset();
    cardMsg("installers-msg", t("Instalador creado."), true);
    loadInstallers();
  } catch (e) {
    cardMsg("installers-msg", e.message);
  }
});
// Al cerrar, las PCs que se hayan sumado mientras tanto ya aparecen en la lista.
$("dlg-installers").addEventListener("close", () => { installersOf = null; });

// ---------- Diálogo: mover PCs a otra empresa ----------

let movingIds = [];

/** ids: PCs a mover; what: cómo nombrarlas; from: su empresa actual ("" sin empresa, null varias). */
function openMoveDialog(ids, what, from) {
  movingIds = ids;
  $("move-what").textContent = (ids.length === 1 ? t("PC: ") : "") + what + (from === null ? "" : t(" · ahora en ") + (from || t("Sin empresa")));
  const sel = $("move-company");
  sel.replaceChildren(el("option", { text: t("— Sin empresa —"), attrs: { value: "" } }),
    ...st.companies.map((c) => el("option", { text: c.name, attrs: { value: String(c.id) } })));
  const k = from ? companyByName(from) : null;
  sel.value = k ? String(k.id) : "";
  $("move-error").textContent = "";
  $("dlg-move").showModal();
}

$("move-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const v = $("move-company").value;
  const k = st.companies.find((c) => String(c.id) === v);
  try {
    await api("POST", "/api/clients/move", { client_ids: movingIds, company_id: v ? Number(v) : null });
    $("dlg-move").close();
    st.dev.sel.clear();
    showMsg((movingIds.length === 1 ? t("PC movida") : movingIds.length + t(" PCs movidas")) + t(" a ") + (k ? "«" + k.name + "»" : t("Sin empresa")) + ".", "info");
    refresh();
  } catch (e) {
    $("move-error").textContent = e.message;
  }
});

// ---------- Diálogo: asignar equipos sin empresa ----------

let assigningTo = null;

function openAssignDialog(k) {
  assigningTo = k;
  $("assign-title").textContent = t("Asignar equipos a «") + k.name + "»";
  const free = st.clients.filter((c) => !c.company).sort((a, b) => fold(a.name).localeCompare(fold(b.name)));
  $("assign-list").replaceChildren(...(free.length ? free.map((c) => {
    const d = deviceOf(c.id);
    const [cls, label] = deviceStatus(d);
    const box = el("input", { attrs: { type: "checkbox", name: "pc", value: String(c.id) } });
    return el("label", { class: "check assign-item" }, box,
      el("span", { class: "name", text: c.name }),
      el("span", { class: "sub" }, el("span", { class: "dot " + cls }), label + (d && d.hostname !== c.name ? " · " + d.hostname : "")));
  }) : [el("p", { class: "muted", text: t("No hay equipos sin empresa.") })]));
  $("assign-submit").disabled = free.length === 0;
  $("assign-error").textContent = "";
  $("dlg-assign").showModal();
}

$("assign-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const ids = [...$("assign-list").querySelectorAll("input:checked")].map((b) => Number(b.value));
  if (!ids.length) {
    $("assign-error").textContent = t("Elige al menos un equipo.");
    return;
  }
  try {
    await api("POST", "/api/clients/move", { client_ids: ids, company_id: assigningTo.id });
    $("dlg-assign").close();
    showMsg((ids.length === 1 ? t("1 equipo asignado") : ids.length + t(" equipos asignados")) + t(" a «") + assigningTo.name + "».", "info");
    refresh();
  } catch (e) {
    $("assign-error").textContent = e.message;
  }
});

// ---------- Diálogo: editar PC ----------

let editingClient = null;

function openClientDialog(client) {
  editingClient = client;
  const f = $("client-form");
  f.reset();
  const sel = $("client-company");
  sel.replaceChildren(el("option", { text: t("— Sin empresa —"), attrs: { value: "" } }),
    ...st.companies.map((c) => el("option", { text: c.name, attrs: { value: c.name } })));
  sel.value = client.company || "";
  f.name.value = client.name;
  f.notes.value = client.notes || "";
  $("client-error").textContent = "";
  $("dlg-client").showModal();
}

$("client-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const f = ev.target;
  const body = { company: f.company.value, name: f.name.value.trim(), notes: f.notes.value.trim() };
  try {
    await api("PUT", "/api/clients/" + editingClient.id, body);
    $("dlg-client").close();
    refresh();
  } catch (e) {
    $("client-error").textContent = e.message;
  }
});

for (const b of document.querySelectorAll("dialog [data-close]")) {
  b.addEventListener("click", () => b.closest("dialog").close());
}

// ---------- Detalle ----------

function openDetail(id) {
  st.detailId = id;
  $("detail").classList.remove("hidden");
  PAGES[st.page].update();
  renderDetail(id);
}

$("detail-close").addEventListener("click", () => {
  st.detailId = null;
  $("detail").classList.add("hidden");
  PAGES[st.page].update();
});

async function renderDetail(id) {
  let s, events;
  try {
    [s, events] = await Promise.all([
      api("GET", "/api/sessions/" + id),
      api("GET", "/api/audit?limit=100&session=" + encodeURIComponent(id)),
    ]);
  } catch (e) {
    $("detail-info").replaceChildren(el("dd", { text: e.message }));
    return;
  }
  if (st.detailId !== id) return;
  const rows = [
    [t("Estado"), badge(s.state, s)],
    [t("Tipo"), s.device_id ? t("Acceso desatendido") : t("Con código")],
    ["PC", s.client_name ? pcName(s) : "—"],
    [t("Empresa"), s.client_company || "—"],
    [t("Nota"), s.note || "—"],
    [t("Equipo"), s.agent_hostname || "—"],
    [t("Usuario"), s.agent_username || "—"],
    [t("Técnico"), s.operator_name || "—"],
    [t("Creada"), new Date(s.created_at).toLocaleString()],
    [t("Duración"), fmtDuration(s)],
  ];
  if (s.end_reason) rows.push([t("Fin"), END_REASONS[s.end_reason] || s.end_reason]);
  $("detail-info").replaceChildren(...rows.flatMap(([k, v]) => [el("dt", { text: k }), el("dd", {}, v)]));
  const items = events.slice().reverse().map((e) => el("li", {},
    el("div", { class: "ev" }, icon(EVENT_ICONS[e.type] || "info-circle"), e.type === "consent_granted" && e.meta && e.meta.via === "install"
      ? t("Permiso dado al instalar") : (EVENT_LABELS[e.type] || e.type)),
    el("div", { class: "t", text: new Date(e.at).toLocaleTimeString() + (e.ip ? " · " + e.ip : "") }),
  ));
  $("detail-events").replaceChildren(...items);
}

// ---------- Visor ----------

const canvas = $("screen");
const ctx2d = canvas.getContext("2d");
const viewer = {
  id: null, device: false, ws: null, state: "", ended: false, retry: 0, retryTimer: null,
  frames: 0, bytes: 0, statsTimer: null, pressed: new Set(),
  android: false, clientViewOnly: false, // teléfono; el cliente eligió solo ver
};
let drawing = false, pendingBlob = null, pendingMove = null;

function overlay(text) { $("viewer-overlay").textContent = text || ""; }

function setViewerState(state) {
  if (viewer.state === "waiting" && LIVE.has(state) && state !== "waiting" && !viewer.device) refreshPlatform();
  viewer.state = state;
  const b = $("viewer-state");
  b.textContent = stateLabel(state);
  b.className = "badge " + state;
  const hints = {
    waiting: viewer.device ? t("Conectando con el equipo…") : t("Esperando a que el cliente abra el programa…"),
    agent_connected: t("Esperando que el cliente acepte el permiso…"),
    consented: "",
    active: "",
  };
  if (state in hints) overlay(hints[state]);
}

async function openViewer(id) {
  stopPolling();
  closeViewer(true);
  viewer.id = id;
  viewer.device = false;
  viewer.ended = false;
  viewer.retry = 0;
  HQFiles.reset(id);
  renderScreens(null);
  $("view-app").classList.add("hidden");
  $("view-viewer").classList.remove("hidden");
  $("viewer-info").textContent = "";
  setViewerState("waiting");
  try {
    const s = await api("GET", "/api/sessions/" + id);
    showViewerInfo(s);
    viewer.device = Boolean(s.device_id);
    setPlatform(s.platform);
    if (viewer.state === "waiting") setViewerState("waiting");
    if (!LIVE.has(s.state)) {
      setViewerState(s.state);
      overlay(t("Esta sesión ya terminó."));
      viewer.ended = true;
      return;
    }
  } catch (e) {
    overlay(e.message);
    return;
  }
  connect();
  viewer.statsTimer = setInterval(() => {
    $("viewer-stats").textContent = t("{0} fps · {1} KB/s", viewer.frames, Math.round(viewer.bytes / 1024));
    viewer.frames = 0;
    viewer.bytes = 0;
  }, 1000);
  canvas.focus();
}

function connect() {
  const id = viewer.id;
  const ws = new WebSocket((location.protocol === "https:" ? "wss://" : "ws://") + location.host + "/ws/console/" + encodeURIComponent(id));
  viewer.ws = ws;
  ws.binaryType = "arraybuffer";
  ws.onopen = () => { viewer.retry = 0; };
  ws.onmessage = (ev) => {
    if (typeof ev.data !== "string") {
      // Canales binarios: 0x01 video, 0x02 archivos (docs/protocolo.md).
      const u8 = new Uint8Array(ev.data);
      viewer.bytes += u8.length;
      if (u8[0] === 1) {
        viewer.frames++;
        drawFrame(new Blob([u8.subarray(1)], { type: "image/jpeg" }));
      } else if (u8[0] === 2) {
        HQFiles.onChunk(u8);
      }
      return;
    }
    let m;
    try { m = JSON.parse(ev.data); } catch { return; }
    if (m.type.startsWith("fs_")) { HQFiles.onMessage(m); return; }
    if (m.type === "clipboard") { clipReceived(m.text); return; }
    if (m.type === "screens") { renderScreens(m); return; }
    if (m.type === "state") {
      if (m.view_only) setClientViewOnly();
      setViewerState(m.state);
      if (canControl()) {
        HQFiles.onAvailable();
        clipSync();
      }
    }
    else if (m.type === "screen") { canvas.width = m.width; canvas.height = m.height; }
    else if (m.type === "ended") {
      viewer.ended = true;
      HQFiles.onEnded();
      setViewerState("ended");
      overlay(t("La sesión terminó: ") + (END_REASONS[m.reason] || m.reason) + ".");
    }
  };
  ws.onclose = async () => {
    if (viewer.ws !== ws || viewer.ended || viewer.id !== id) return;
    HQFiles.onDisconnected();
    // ¿Terminó mientras no estábamos? Si no, reconectar con espera creciente.
    try {
      const s = await api("GET", "/api/sessions/" + id);
      if (!LIVE.has(s.state)) {
        viewer.ended = true;
        setViewerState(s.state);
        overlay(t("La sesión terminó: ") + (END_REASONS[s.end_reason] || s.end_reason || "") + ".");
        return;
      }
    } catch { /* sin red: se reintenta igual */ }
    const wait = Math.min(10000, 1000 * 2 ** viewer.retry++);
    overlay(t("Conexión perdida. Reconectando en {0} s…", Math.round(wait / 1000)));
    viewer.retryTimer = setTimeout(() => { if (viewer.id === id && !viewer.ended) connect(); }, wait);
  };
}

function closeViewer(silent) {
  if (viewer.retryTimer) clearTimeout(viewer.retryTimer);
  if (viewer.statsTimer) clearInterval(viewer.statsTimer);
  releaseKeys();
  const ws = viewer.ws;
  viewer.ws = null;
  viewer.id = null;
  if (ws) { ws.onclose = null; ws.close(); }
  if (document.fullscreenElement) document.exitFullscreen().catch(() => {});
  if (!silent) $("view-viewer").classList.add("hidden");
  overlay("");
  $("keys-menu").classList.add("hidden");
}

// Si llega un cuadro mientras se dibuja otro, solo se guarda el último.
async function drawFrame(blob) {
  if (drawing) { pendingBlob = blob; return; }
  drawing = true;
  try {
    const bmp = await createImageBitmap(blob);
    if (canvas.width !== bmp.width || canvas.height !== bmp.height) {
      canvas.width = bmp.width;
      canvas.height = bmp.height;
    }
    ctx2d.drawImage(bmp, 0, 0);
    bmp.close();
  } catch { /* cuadro inválido */ }
  drawing = false;
  if (pendingBlob) { const b = pendingBlob; pendingBlob = null; drawFrame(b); }
}

const canControl = () => viewer.ws && viewer.ws.readyState === WebSocket.OPEN &&
  (viewer.state === "active" || viewer.state === "consented");

// «Controlar mouse y teclado» (como en MeshCentral): desmarcada, el técnico solo mira;
// su mouse y su teclado no llegan al equipo (tampoco las teclas especiales ni pegar).
// Se recuerda en este navegador.
const control = { on: true };
try { control.on = localStorage.getItem("oc.control") !== "off"; } catch { /* sin almacenamiento */ }

// ---------- Teléfonos Android ----------

/** Visor de un teléfono: botones Atrás/Inicio/Recientes; sin archivos, portapapeles ni teclas de Windows. */
function setAndroid(on) {
  viewer.android = on;
  viewer.clientViewOnly = false;
  $("viewer-nav").classList.toggle("hidden", !on);
  for (const id of ["viewer-clip", "viewer-files", "viewer-keys-wrap"]) $(id).classList.toggle("hidden", on);
  $("viewer-control-text").textContent = on ? t("Controlar el teléfono") : t("Controlar mouse y teclado");
  $("viewer-control").disabled = false;
  renderControl();
}

/** Lo que cambia en el visor según el equipo: teléfono, Mac o Windows. */
function setPlatform(platform) {
  const mac = platform === "macos";
  setAndroid(platform === "android");
  HQFiles.setMac(mac);
  for (const b of document.querySelectorAll("#keys-menu .win-key")) b.classList.toggle("hidden", mac);
  for (const b of document.querySelectorAll("#keys-menu .mac-key")) b.classList.toggle("hidden", !mac);
  $("keys-sas").classList.toggle("hidden", !viewer.device);
  $("keys-sas-note").classList.toggle("hidden", viewer.device || mac);
}

function showViewerInfo(s) {
  $("viewer-info").textContent = [...new Set([s.client_company, s.client_name, s.agent_hostname, s.agent_username].filter(Boolean))].join(" · ");
}

/** El visor se puede abrir antes que el programa: recién al conectarse se sabe qué equipo es. */
async function refreshPlatform() {
  const id = viewer.id;
  try {
    const s = await api("GET", "/api/sessions/" + id);
    if (viewer.id !== id) return;
    showViewerInfo(s);
    setPlatform(s.platform);
  } catch { /* sigue como estaba */ }
}

/** El cliente aceptó solo ver: el técnico no puede tocar (el servidor tampoco deja pasar nada). */
function setClientViewOnly() {
  if (viewer.clientViewOnly) return;
  viewer.clientViewOnly = true;
  $("viewer-control").disabled = true;
  renderControl();
  clipNote(t("El cliente eligió «Solo ver»: puedes ver la pantalla, pero no tocarla."));
}

for (const [id, code] of [["nav-back", "back"], ["nav-home", "home"], ["nav-recents", "recents"]]) {
  $(id).addEventListener("click", () => { send({ type: "input", kind: "nav", code }); canvas.focus(); });
}

function renderControl() {
  const on = control.on && !viewer.clientViewOnly;
  $("viewer-control").checked = on;
  for (const b of document.querySelectorAll("#viewer-nav button")) b.disabled = !on;
  $("view-viewer").classList.toggle("view-only", !on);
  $("viewer-keys").disabled = !on;
  if (!on) $("keys-menu").classList.add("hidden");
}

$("viewer-control").addEventListener("change", () => {
  const on = $("viewer-control").checked;
  if (!on) releaseKeys(); // antes de apagar: que no quede ninguna tecla apretada allá
  control.on = on;
  try { localStorage.setItem("oc.control", on ? "on" : "off"); } catch { /* sin almacenamiento */ }
  renderControl();
  clipNote(on ? t("Controlas el mouse y el teclado del equipo.") : t("Solo ver: tu mouse y tu teclado no llegan al equipo."));
  canvas.focus();
});

function send(obj) {
  if (obj.type === "input" && !control.on) return;
  if (canControl()) viewer.ws.send(JSON.stringify(obj));
}

function norm(ev) {
  const r = canvas.getBoundingClientRect();
  const clamp = (v) => Math.min(1, Math.max(0, v));
  return { x: clamp((ev.clientX - r.left) / r.width), y: clamp((ev.clientY - r.top) / r.height) };
}

canvas.addEventListener("mousemove", (ev) => {
  const first = pendingMove === null;
  pendingMove = norm(ev);
  if (first) requestAnimationFrame(() => {
    send({ type: "input", kind: "mousemove", x: pendingMove.x, y: pendingMove.y });
    pendingMove = null;
  });
});
canvas.addEventListener("mousedown", (ev) => {
  canvas.focus();
  if (ev.button > 2) return;
  ev.preventDefault();
  const p = norm(ev);
  send({ type: "input", kind: "mousedown", x: p.x, y: p.y, button: ev.button });
});
canvas.addEventListener("mouseup", (ev) => {
  if (ev.button > 2) return;
  ev.preventDefault();
  const p = norm(ev);
  send({ type: "input", kind: "mouseup", x: p.x, y: p.y, button: ev.button });
});
canvas.addEventListener("contextmenu", (ev) => ev.preventDefault());
canvas.addEventListener("wheel", (ev) => {
  ev.preventDefault();
  const clamp = (v) => Math.max(-10000, Math.min(10000, v));
  send({ type: "input", kind: "wheel", dx: clamp(ev.deltaX), dy: clamp(ev.deltaY) });
}, { passive: false });

const validCode = (c) => /^[A-Za-z0-9]{1,32}$/.test(c);
canvas.addEventListener("keydown", (ev) => {
  if (!validCode(ev.code) || !ev.key || !control.on) return;
  if (clip.on && ev.code === "KeyV" && (ev.ctrlKey || ev.metaKey) && !ev.altKey && canControl()) {
    // Sin preventDefault: el navegador dispara «paste» con tu texto, que viaja al
    // equipo antes que la V (ver pasteDone).
    if (!clip.paste) {
      viewer.pressed.add(ev.code);
      clip.paste = { key: ev.key.slice(0, 32), timer: setTimeout(() => pasteDone(""), 300) };
    }
    return;
  }
  ev.preventDefault();
  viewer.pressed.add(ev.code);
  send({ type: "input", kind: "keydown", code: ev.code, key: ev.key.slice(0, 32) });
});
canvas.addEventListener("keyup", (ev) => {
  if (!validCode(ev.code) || !ev.key || !control.on) return;
  if (ev.code === "KeyV" && clip.paste) pasteDone(""); // la V no puede subir antes de bajar
  ev.preventDefault();
  viewer.pressed.delete(ev.code);
  send({ type: "input", kind: "keyup", code: ev.code, key: ev.key.slice(0, 32) });
});
// Si el visor pierde el foco con teclas apretadas, se sueltan en el equipo remoto.
canvas.addEventListener("blur", releaseKeys);

function releaseKeys() {
  for (const code of viewer.pressed) send({ type: "input", kind: "keyup", code, key: KEY_NAMES[code] || code });
  viewer.pressed.clear();
}

// Combinaciones del menú "Teclas".
const KEY_NAMES = {
  MetaLeft: "Meta", AltLeft: "Alt", ControlLeft: "Control", ShiftLeft: "Shift",
  Tab: "Tab", Escape: "Escape", KeyR: "r", KeyE: "e", KeyD: "d", KeyL: "l", KeyQ: "q", Space: " ",
};
function sendCombo(combo) {
  const codes = combo.split("+");
  for (const c of codes) send({ type: "input", kind: "keydown", code: c, key: KEY_NAMES[c] || c });
  for (const c of codes.slice().reverse()) send({ type: "input", kind: "keyup", code: c, key: KEY_NAMES[c] || c });
}

// Ctrl+Alt+Supr no se puede mandar como teclas: lo hace el servicio del equipo.
$("keys-sas").addEventListener("click", async () => {
  $("keys-menu").classList.add("hidden");
  if (!control.on) return;
  try {
    await api("POST", "/api/sessions/" + encodeURIComponent(viewer.id) + "/sas");
  } catch (e) {
    overlay(t("Ctrl+Alt+Supr: ") + e.message);
    setTimeout(() => overlay(""), 4000);
  }
  canvas.focus();
});

$("viewer-keys").addEventListener("click", (ev) => {
  ev.stopPropagation();
  $("keys-menu").classList.toggle("hidden");
});
for (const b of document.querySelectorAll("#keys-menu [data-combo]")) {
  b.addEventListener("click", () => {
    sendCombo(b.dataset.combo);
    $("keys-menu").classList.add("hidden");
    canvas.focus();
  });
}
document.addEventListener("click", (ev) => {
  if (!ev.target.closest(".menu")) $("keys-menu").classList.add("hidden");
});

$("viewer-scale").addEventListener("click", () => {
  const stage = $("viewer-stage");
  stage.classList.toggle("fit");
  setLabel($("viewer-scale"), stage.classList.contains("fit") ? t("Tamaño real") : t("Ajustar a la ventana"));
});

$("viewer-full").addEventListener("click", async () => {
  try {
    if (document.fullscreenElement) await document.exitFullscreen();
    else await $("view-viewer").requestFullscreen();
  } catch { /* el navegador no lo permite */ }
});
// En pantalla completa, Chrome/Edge permiten capturar teclas como Win o Alt+Tab.
document.addEventListener("fullscreenchange", () => {
  const full = Boolean(document.fullscreenElement);
  setLabel($("viewer-full"), full ? t("Salir de pantalla completa") : t("Pantalla completa"), full ? "minimize" : "maximize");
  if (navigator.keyboard && navigator.keyboard.lock) {
    if (full) navigator.keyboard.lock().catch(() => {});
    else navigator.keyboard.unlock();
  }
  canvas.focus();
});

$("viewer-end").addEventListener("click", () => {
  if (!confirm(t("¿Terminar la sesión?"))) return;
  if (viewer.ws && viewer.ws.readyState === WebSocket.OPEN) viewer.ws.send(JSON.stringify({ type: "end" }));
  else if (viewer.id) api("POST", "/api/sessions/" + viewer.id + "/end").catch(() => {});
});
$("viewer-back").addEventListener("click", () => {
  if (HQFiles.busy() && !confirm(t("Hay transferencias en curso. Si sales del visor quedarán en pausa. ¿Salir?"))) return;
  location.hash = listHash();
});

// ---------- Varias pantallas (docs/protocolo.md) ----------
// El equipo manda sus pantallas y cuál muestra (-1 = todas); con más de una aparece
// el selector. La sesión empieza en la principal.

function renderScreens(m) {
  const box = $("viewer-screens");
  if (!m || !Array.isArray(m.screens) || m.screens.length < 2) {
    box.replaceChildren();
    box.classList.add("hidden");
    return;
  }
  const pick = (index, label, title) => el("button", {
    class: m.selected === index ? "on" : "", text: label, title,
    attrs: { type: "button", "aria-pressed": String(m.selected === index), "data-screen": String(index) },
    on: { click: () => { send({ type: "select_screen", index }); canvas.focus(); } },
  });
  box.replaceChildren(
    el("span", { class: "screens-ic", title: t("Pantallas del equipo") }, icon("device-desktop")),
    ...m.screens.map((s, i) => pick(i, String(i + 1),
      t("Pantalla {0}: {1} × {2}{3}", i + 1, s.width, s.height, s.primary ? t(" (principal)") : ""))),
    pick(-1, t("Todas"), t("Todas las pantallas juntas, como el escritorio del equipo")));
  box.classList.remove("hidden");
}

// ---------- Portapapeles (docs/protocolo.md) ----------
// Lo que copias tú se pega en el equipo con Ctrl+V, y lo que copia el usuario del
// equipo llega a tu portapapeles. Se apaga con el botón del visor (este navegador lo
// recuerda); apagado, el equipo no manda nada.

const CLIP_MAX = 64 * 1024; // bytes UTF-8 del texto, como el servidor
const CLIP_MAX_MSG = 200 * 1024; // mensaje JSON completo
const utf8Len = (s) => new TextEncoder().encode(s).length;
const clip = { on: true, paste: null, incoming: null, noteTimer: null };
try { clip.on = localStorage.getItem("oc.clipboard") !== "off"; } catch { /* sin almacenamiento */ }

function clipSync() { send({ type: "clipboard_sync", enabled: clip.on }); }

function renderClipButton() {
  const b = $("viewer-clip");
  b.classList.toggle("on", clip.on);
  b.setAttribute("aria-pressed", String(clip.on));
  setLabel(b, clip.on ? t("Portapapeles") : t("Portapapeles apagado"), clip.on ? "clipboard" : "clipboard-off");
  b.title = t("Copiar y pegar entre tu equipo y el remoto: ") + (clip.on ? t("encendido") : t("apagado"));
}
renderClipButton();
renderControl();

$("viewer-clip").addEventListener("click", () => {
  clip.on = !clip.on;
  try { localStorage.setItem("oc.clipboard", clip.on ? "on" : "off"); } catch { /* sin almacenamiento */ }
  renderClipButton();
  clipSync();
  clipNote(clip.on ? t("Portapapeles encendido.") : t("Portapapeles apagado: el equipo no te manda lo que copia."));
  canvas.focus();
});

function clipNote(text, ask) {
  const n = $("viewer-clip-note");
  clearTimeout(clip.noteTimer);
  n.textContent = text;
  n.classList.toggle("ask", Boolean(ask));
  n.classList.toggle("hidden", !text);
  if (text) clip.noteTimer = setTimeout(() => { n.classList.add("hidden"); clip.incoming = null; }, ask ? 15000 : 3500);
}

// Si el navegador no deja escribir el portapapeles sin un clic, el aviso pide ese clic.
$("viewer-clip-note").addEventListener("click", async () => {
  if (!clip.incoming) return;
  try {
    await navigator.clipboard.writeText(clip.incoming);
    clipNote(t("Copiado a tu portapapeles."));
  } catch { clipNote(t("El navegador no dejó copiar el texto.")); }
  clip.incoming = null;
  canvas.focus();
});

async function clipReceived(text) {
  if (!clip.on || typeof text !== "string") return;
  try {
    await navigator.clipboard.writeText(text);
    clipNote(t("Copiado del equipo ({0} caracteres).", text.length));
  } catch {
    clip.incoming = text;
    clipNote(t("El equipo copió texto: haz clic aquí para pasarlo a tu portapapeles."), true);
  }
}

// El navegador entrega tu portapapeles en «paste» (sin pedir permiso).
document.addEventListener("paste", (ev) => {
  if (!clip.paste) return;
  ev.preventDefault();
  pasteDone(ev.clipboardData ? ev.clipboardData.getData("text/plain") : "");
});

/** Manda el texto pegado (si hay) y después la V, para que el equipo pegue eso. */
function pasteDone(text) {
  const p = clip.paste;
  if (!p) return;
  clip.paste = null;
  clearTimeout(p.timer);
  const txt = (text || "").replace(/\0/g, "");
  if (txt) {
    const msg = JSON.stringify({ type: "clipboard", text: txt });
    if (utf8Len(txt) > CLIP_MAX || utf8Len(msg) > CLIP_MAX_MSG) {
      clipNote(t("El texto es demasiado largo para pegarlo en el equipo (máximo 64 KB)."));
    } else if (canControl()) {
      viewer.ws.send(msg);
    }
  }
  send({ type: "input", kind: "keydown", code: "KeyV", key: p.key });
}

HQFiles.init({
  sendText: (obj) => viewer.ws.send(JSON.stringify(obj)),
  sendBin: (u8) => viewer.ws.send(u8),
  ready: canControl,
});

// ---------- Cierre por inactividad ----------
// El servidor cierra la sesión tras N minutos sin actividad real (st.me.idle_minutes).
// Acá: clics, teclas y scroll, o un visor abierto, mandan una señal (como mucho una
// cada 30 s); el refresco automático de las listas no cuenta. Un minuto antes se
// pregunta al servidor cuánto falta (otra pestaña pudo tener actividad) y se avisa.

const idle = { last: Date.now(), lastPing: Date.now(), deadline: 0, checking: false, expired: false };

for (const ev of ["pointerdown", "keydown", "wheel", "touchstart"]) {
  window.addEventListener(ev, () => { idle.last = Date.now(); }, { capture: true, passive: true });
}

function idleLimit() { return ((st.me && st.me.idle_minutes) || 10) * 60000; }
const viewerOpen = () => Boolean(viewer.ws && viewer.ws.readyState === WebSocket.OPEN);

async function idlePing() {
  idle.lastPing = Date.now();
  try { await api("POST", "/api/activity"); } catch { /* si venció, api() ya muestra el login */ }
}

function idleHideWarning() {
  idle.deadline = 0;
  if ($("dlg-idle").open) $("dlg-idle").close();
}

async function idleTick() {
  if (!st.me) return;
  const now = Date.now();
  if (viewerOpen()) idle.last = now; // una sesión de control abierta cuenta como actividad
  if (idle.last > idle.lastPing && now - idle.lastPing >= 30000) idlePing();
  if (idle.deadline) {
    const left = Math.max(0, Math.round((idle.deadline - now) / 1000));
    $("idle-left").textContent = String(left);
    if (left === 0) idleCheck();
    return;
  }
  const limit = idleLimit();
  const warnAt = limit - Math.min(60000, limit / 2);
  if (now - idle.last >= warnAt) idleCheck();
}

/** Pregunta al servidor cuánto falta: si otra pestaña tuvo actividad, no avisa. */
async function idleCheck() {
  if (idle.checking) return;
  idle.checking = true;
  try {
    const s = await api("GET", "/api/session");
    const left = s.idle_seconds * 1000;
    const limit = s.idle_minutes * 60000;
    if (st.me) st.me.idle_minutes = s.idle_minutes;
    if (left > Math.min(60000, limit / 2) + 5000) {
      idle.last = Date.now() - (limit - left); // actividad en otra pestaña
      idleHideWarning();
    } else if (!idle.deadline) {
      idle.deadline = Date.now() + left;
      $("idle-left").textContent = String(Math.round(left / 1000));
      if (!$("dlg-idle").open) $("dlg-idle").showModal();
    }
  } catch {
    // 401: la sesión ya se cerró (api() muestra el login).
    idle.expired = true;
  } finally {
    idle.checking = false;
  }
}

$("idle-stay").addEventListener("click", () => {
  idle.last = Date.now();
  idleHideWarning();
  idlePing();
});
setInterval(idleTick, 5000);

// ---------- Inicio ----------

(async () => {
  try {
    loggedIn(await api("GET", "/api/me"));
  } catch {
    showLogin();
    try {
      const s = await api("GET", "/api/setup");
      if (s && s.needed) showSetup();
    } catch { /* sin asistente */ }
  }
})();
