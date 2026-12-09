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
  waiting: "esperando al cliente",
  pending: "esperando código",
  redeemed: "programa descargado",
  agent_connected: "esperando permiso",
  consented: "permiso dado",
  active: "activa",
  ended: "terminada",
  expired: "vencida",
};
const stateLabel = (s) => STATE_LABELS[s] || s;
const LIVE = new Set(["pending", "redeemed", "agent_connected", "consented", "active"]);
const CONNECTED = new Set(["agent_connected", "consented", "active"]);

const EVENT_LABELS = {
  code_created: "Código creado",
  code_redeemed: "El cliente descargó el programa",
  agent_handshake: "El programa se identificó",
  agent_connected: "El programa se conectó",
  consent_granted: "El cliente dio permiso",
  consent_denied: "El cliente rechazó el permiso",
  console_connected: "Visor abierto",
  console_disconnected: "Visor cerrado",
  session_active: "Sesión activa",
  session_ended: "Sesión terminada",
  device_connect: "El técnico pidió conectar al equipo",
  device_sas: "Ctrl+Alt+Supr",
  clipboard_to_device: "El técnico pegó texto en el equipo",
  clipboard_from_device: "Texto copiado en el equipo (le llegó al técnico)",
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
  operator: "la terminó el técnico",
  agent_ended: "la cortó el cliente",
  agent_disconnected: "se desconectó el equipo",
  consent_denied: "el cliente rechazó el permiso",
  code_expired: "el código venció",
  agent_never_connected: "el programa nunca se conectó",
  server_restart: "se reinició el servidor",
  server_shutdown: "se reinició el servidor",
  timeout: "el equipo dejó de responder",
  slow_peer: "conexión demasiado lenta",
  protocol_error: "error de protocolo",
  device_offline: "el equipo no estaba en línea",
  device_no_user: "nadie tenía la sesión de Windows iniciada",
  device_launch_failed: "el equipo no pudo abrir la sesión",
  device_uninstalled: "se desinstaló " + document.body.dataset.brand + " del equipo",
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
    throw new Error("Tu sesión venció. Vuelve a entrar.");
  }
  if (!res.ok) throw new Error((data && data.error) || ("error " + res.status));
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
  if (h) return `${h} h ${m} min`;
  if (m) return `${m} min ${r} s`;
  return `${r} s`;
}

function fmtSeen(iso) {
  if (!iso) return "—";
  const d = new Date(iso);
  const today = new Date();
  const hm = d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  if (d.toDateString() === today.toDateString()) return "hoy " + hm;
  return d.toLocaleDateString([], { day: "2-digit", month: "2-digit", year: "2-digit" }) + " " + hm;
}

const clientLabel = (s) => [s.client_company, s.client_name].filter(Boolean).join(" · ");
/** Nombre de la PC de una sesión («(eliminada)» si se eliminó; el historial queda). */
const pcName = (s) => (s.client_name ? s.client_name + (s.client_deleted ? " (eliminada)" : "") : "Sin PC");

function badge(state, s) {
  // Una sesión de un equipo instalado no tiene código: "redeemed" es "conectando".
  const text = s && s.device_id && state === "redeemed" ? "conectando" : stateLabel(state);
  return el("span", { class: "badge " + state, text });
}

function deviceStatus(d) {
  if (!d) return ["", "Sin agente"];
  if (d.revoked_at) return ["revoked", "Revocado"];
  if (d.live_session_id) return ["busy", "Conectado"];
  if (d.online) return ["online", "En línea"];
  return ["", "Desconectado"];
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
  for (const c of companies()) opts.push(el("option", { text: c || "Sin empresa", attrs: { value: c } }));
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
    showLoginNote("Se cerró la sesión por inactividad. Vuelve a entrar.");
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
      if (f.password.value !== f.password2.value) throw new Error("Las contraseñas no coinciden.");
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
    showLoginNote("Administrador creado. Entra con tu contraseña y un código nuevo de la app.");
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
  $("side-toggle").setAttribute("aria-label", on ? "Expandir el menú" : "Contraer el menú");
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
  $("side-version").textContent = st.latest ? "Agente publicado: " + st.latest : "";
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
        else { state.sort = c.key; state.dir = c.key === "created" || c.key === "seen" ? -1 : 1; }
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
    class: "ghost sm more", icon: "dots", title: "Más acciones", attrs: { type: "button", "aria-haspopup": "true", "aria-label": "Más acciones" },
    on: { click: (ev) => { ev.stopPropagation(); openRowMenu(ev.currentTarget, items()); } },
  });
}

function sessionActions(s) {
  const td = el("td", { class: "actions" });
  if (LIVE.has(s.state)) {
    td.append(el("button", {
      class: "primary sm", text: "Ver", icon: "eye", attrs: { type: "button" },
      on: { click: (ev) => { ev.stopPropagation(); location.hash = "#/ver/" + s.id; } },
    }));
    td.append(el("button", {
      class: "ghost sm", text: "Terminar", icon: "player-stop", attrs: { type: "button" },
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
    el("td", {}, el("span", { text: s.agent_hostname || "—" }),
      s.agent_username ? el("span", { class: "sub", text: s.agent_username }) : null),
    el("td", { class: "note", text: s.note || (s.device_id ? "Acceso desatendido" : "") }),
    el("td", { class: "col-op", text: s.operator_name || "" }),
    sessionActions(s));
  return el("tr", { class: "clickable" + (st.detailId === s.id ? " selected" : ""), on: { click: () => openDetail(s.id) } }, ...cells);
}

const SESSION_COLS = (hidePc) => [
  { key: "state", label: "Estado", sort: true },
  { key: "created", label: "Inicio", sort: true },
  { key: "duration", label: "Duración", cls: "col-dur" },
  ...(hidePc ? [] : [{ key: "pc", label: "PC", sort: true }]),
  { key: "host", label: "Equipo y usuario", sort: true },
  { key: "note", label: "Nota" },
  { key: "op", label: "Técnico", sort: true, cls: "col-op" },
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
    setTitle("Panel", "Resumen de equipos y sesiones");
    $("page").replaceChildren(
      el("div", { class: "stats", attrs: { id: "panel-stats" } }),
      el("div", { class: "panel-cols" },
        el("section", {},
          el("h2", { class: "section-title" }, el("span", { text: "Sesiones recientes" }), el("a", { text: "Ver todas", attrs: { href: "#/sesiones" } })),
          el("div", { class: "table-wrap" }, el("table", { class: "grid" },
            el("thead", {}, el("tr", {}, ...["Estado", "Inicio", "PC", ""].map((t) => el("th", { text: t })))),
            el("tbody", { attrs: { id: "recent-body" } })))),
        el("section", {},
          el("h2", { class: "section-title" }, el("span", { text: "Equipos" }), el("a", { text: "Ver todos", attrs: { href: "#/equipos" } })),
          el("div", { class: "table-wrap" }, el("table", { class: "grid" },
            el("thead", {}, el("tr", {}, ...["Estado", "PC", "Última conexión", ""].map((t) => el("th", { text: t })))),
            el("tbody", { attrs: { id: "panel-devices" } }))))));
  },
  update() {
    const active = st.devices.filter((d) => !d.revoked_at);
    const online = active.filter((d) => d.online).length;
    const live = st.sessions.filter((s) => LIVE.has(s.state)).length;
    const old = active.filter(outdated).length;
    $("panel-stats").replaceChildren(
      statCard("Equipos en línea", String(online), "de " + active.length, "#/equipos", "device-desktop"),
      statCard("Sesiones en curso", String(live), "", "#/sesiones", "plug-connected"),
      statCard("Empresas", String(st.companies.length), "", "#/empresas", "building"),
      statCard("Agente publicado", st.latest || "—", !st.latest ? "sin publicar" : old ? old + " por actualizar" : active.length ? "todos al día" : "", "#/equipos", "rocket"));
    const recent = st.sessions.slice(0, 7).map((s) => el("tr", { class: "clickable", on: { click: () => openDetail(s.id) } },
      el("td", {}, badge(s.state, s)), el("td", { text: fmtStart(s.created_at) }),
      el("td", {}, el("span", { class: "name", text: pcName(s) }), el("span", { class: "sub", text: s.client_company || "" })),
      sessionActions(s)));
    $("recent-body").replaceChildren(...(recent.length ? recent : [emptyRow(4, "Todavía no hay sesiones.")]));
    const devs = active.slice().sort((a, b) => (b.online - a.online) || cmp(b.last_seen_at || "", a.last_seen_at || "")).slice(0, 7)
      .map((d) => {
        const [cls, label] = deviceStatus(d);
        return el("tr", { class: "clickable", on: { click: () => { location.hash = "#/pc/" + d.client_id; } } },
          el("td", {}, el("span", { class: "dot " + cls }), label),
          el("td", {}, el("span", { class: "name", text: d.client_name }), el("span", { class: "sub", text: d.client_company || "" })),
          el("td", { text: d.online ? "ahora" : fmtSeen(d.last_seen_at) }),
          el("td", { class: "actions" }, connectButton(d)));
      });
    $("panel-devices").replaceChildren(...(devs.length ? devs : [emptyRow(4, "Todavía no hay equipos instalados.")]));
  },
};

// ---------- Página: Equipos ----------

function connectButton(d) {
  const b = el("button", {
    class: "primary sm", text: "Conectar", icon: "plug-connected", attrs: { type: "button" },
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
  items.push(["Mover a otra empresa", () => openMoveDialog([d.client_id], d.client_name, d.client_company || "")]);
  items.push(["Ver ficha", () => { location.hash = "#/pc/" + d.client_id; }]);
  if (!d.revoked_at) items.push(["Revocar acceso", () => revokeDevice(d), "danger-text"]);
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
    ["Nueva sesión para esta empresa", () => openSessionDialog({ company: k.name })],
    ["Asignar equipos", () => openAssignDialog(k)],
    ["Renombrar", () => openCompanyDialog(k)],
    ["Borrar empresa", () => deleteCompany(k), "danger-text"],
  ];
}

/** Fila de título de una empresa en Equipos: se pliega con un clic. */
function groupRow(name, devs, colspan) {
  const k = companyByName(name);
  const closed = collapsed.has(name);
  const online = devs.filter((d) => d.online).length;
  const label = name || "Sin empresa";
  const actions = el("span", { class: "group-actions" },
    el("button", {
      class: "link", text: "Nueva sesión", attrs: { type: "button" },
      on: { click: (ev) => { ev.stopPropagation(); openSessionDialog({ company: name }); } },
    }));
  if (k) {
    actions.append(
      el("button", { class: "link", text: "Asignar equipos", attrs: { type: "button" }, on: { click: (ev) => { ev.stopPropagation(); openAssignDialog(k); } } }),
      moreButton(() => companyMenu(k)));
  }
  return el("tr", { class: "group-row", attrs: { "data-company": name }, on: { click: () => toggleGroup(name) } },
    el("td", { attrs: { colspan: String(colspan) } },
      el("div", { class: "group-head" },
        el("button", {
          class: "group-toggle", icon: closed ? "chevron-right" : "chevron-down",
          attrs: { type: "button", "aria-expanded": String(!closed), "aria-label": (closed ? "Mostrar" : "Ocultar") + " los equipos de " + label },
          on: { click: (ev) => { ev.stopPropagation(); toggleGroup(name); } },
        }),
        icon("building"),
        el("span", { class: "group-name", text: label }),
        el("span", { class: "group-count", text: devs.length ? `${devs.length} equipo${devs.length === 1 ? "" : "s"} · ${online} en línea` : "sin equipos" }),
        actions)));
}

function deviceRow(d) {
  const f = st.dev;
  const [cls, label] = deviceStatus(d);
  const check = el("input", { attrs: { type: "checkbox", "aria-label": "Seleccionar " + d.client_name } });
  check.checked = f.sel.has(d.id);
  check.disabled = Boolean(d.revoked_at);
  check.addEventListener("click", (ev) => ev.stopPropagation());
  check.addEventListener("change", () => { if (check.checked) f.sel.add(d.id); else f.sel.delete(d.id); pageEquipos.update(); });
  const ver = el("td", { text: d.agent_version || "—" });
  if (d.updating) ver.append(el("span", { class: "tag", text: "actualizando…" }));
  else if (outdated(d)) ver.append(el("span", { class: "tag", text: "hay " + st.latest }));
  const actions = el("td", { class: "actions" });
  if (!d.revoked_at) actions.append(connectButton(d), moreButton(() => deviceMenu(d)));
  return el("tr", { class: "clickable device-row" + (d.revoked_at ? " revoked" : ""), on: { click: () => { location.hash = "#/pc/" + d.client_id; } } },
    el("td", { class: "check" }, check),
    el("td", {}, el("span", { class: "name", text: d.client_name }),
      d.hostname !== d.client_name ? el("span", { class: "sub", text: d.hostname }) : null),
    el("td", {}, el("span", { class: "dot " + cls }), label),
    el("td", { text: d.win_user || "—" }),
    el("td", { text: d.online ? "ahora" : fmtSeen(d.last_seen_at) }),
    ver,
    actions);
}

const pageEquipos = {
  mount() {
    setTitle("Equipos", "PCs con " + document.body.dataset.brand + " instalado, por empresa");
    const f = st.dev;
    f.sel.clear();
    const search = el("input", { class: "search", attrs: { type: "search", placeholder: "Buscar por PC, equipo, empresa o usuario", value: f.q } });
    search.value = f.q;
    search.addEventListener("input", () => { f.q = search.value; pageEquipos.update(); });
    const company = el("select", { attrs: { id: "dev-company", "aria-label": "Empresa" } });
    company.addEventListener("change", () => { f.company = company.value; pageEquipos.update(); });
    const status = el("select", { attrs: { "aria-label": "Estado" } },
      ...[["active", "Todos (sin revocados)"], ["online", "En línea"], ["offline", "Desconectados"], ["outdated", "Por actualizar"], ["revoked", "Revocados"]]
        .map(([v, t]) => el("option", { text: t, attrs: { value: v } })));
    status.value = f.status;
    status.addEventListener("change", () => { f.status = status.value; f.sel.clear(); pageEquipos.update(); });
    const all = el("input", { attrs: { type: "checkbox", "aria-label": "Seleccionar todos", id: "dev-all" } });
    all.addEventListener("change", () => {
      f.sel.clear();
      if (all.checked) for (const d of filteredDevices()) if (!d.revoked_at) f.sel.add(d.id);
      pageEquipos.update();
    });
    const wrap = makeTable("devices-body", [
      { key: "check", cls: "check", check: all },
      { key: "name", label: "PC", sort: true },
      { key: "status", label: "Estado", sort: true },
      { key: "user", label: "Usuario", sort: true },
      { key: "seen", label: "Última conexión", sort: true },
      { key: "version", label: "Versión", sort: true },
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
      note.textContent = (moving.length === 1 ? "1 equipo todavía se conecta" : moving.length + " equipos todavía se conectan") +
        " por el nombre viejo del servidor (" + old + "). Se mudan solos al conectarse" +
        (stuck ? "; " + stuck + " tiene(n) un agente anterior a la " + MOVE_MIN_VERSION + ": actualízalo(s) para que se muden" : "") +
        ". Cuando no quede ninguno, puedes quitar el nombre viejo (OC_DROP_ALIASES=1 al reinstalar).";
    }
    f.company = companyOptions($("dev-company"), f.company, "Todas las empresas");
    const list = filteredDevices();
    for (const id of [...f.sel]) if (!list.some((d) => d.id === id && !d.revoked_at)) f.sel.delete(id);
    markSort($("devices-wrap"), f);
    $("dev-count").textContent = list.length === 1 ? "1 equipo" : list.length + " equipos";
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
      ? "Ningún equipo coincide con el filtro."
      : "Todavía no hay empresas ni equipos. Crea una empresa y después una sesión con código para ella: al abrir el programa, la PC queda instalada en esa empresa.")]));
    // Acciones sobre los seleccionados.
    const sel = list.filter((d) => f.sel.has(d.id));
    const bulk = $("dev-bulk");
    bulk.classList.toggle("hidden", sel.length === 0);
    if (sel.length) {
      const upd = sel.filter((d) => outdated(d) && d.online && !d.updating);
      const b1 = el("button", { class: "ghost sm", icon: "refresh", text: `Actualizar (${upd.length})`, attrs: { type: "button" },
        on: { click: () => bulkUpdate(upd) } });
      b1.disabled = upd.length === 0;
      const pcs = [...new Set(sel.map((d) => d.client_id))];
      const from = [...new Set(sel.map((d) => d.client_company || ""))];
      bulk.replaceChildren(el("strong", { text: sel.length === 1 ? "1 seleccionado" : sel.length + " seleccionados" }),
        b1,
        el("button", { class: "ghost sm", text: "Mover a otra empresa", icon: "arrows-exchange", attrs: { type: "button", id: "bulk-move" },
          on: { click: () => openMoveDialog(pcs, pcs.length === 1 ? sel[0].client_name : pcs.length + " PCs", from.length === 1 ? from[0] : null) } }),
        el("button", { class: "ghost sm", text: "Revocar", icon: "ban", attrs: { type: "button" }, on: { click: () => bulkRevoke(sel) } }),
        el("button", { class: "ghost sm danger-text", text: "Eliminar", icon: "trash", attrs: { type: "button", id: "bulk-delete" }, on: { click: () => bulkDelete(sel) } }),
        el("button", { class: "link", text: "Quitar selección", attrs: { type: "button" }, on: { click: () => { f.sel.clear(); pageEquipos.update(); } } }));
    }
  },
};

async function bulkUpdate(list) {
  let ok = 0, fail = [];
  for (const d of list) {
    try { await api("POST", "/api/devices/" + encodeURIComponent(d.id) + "/update"); ok++; }
    catch (e) { fail.push(d.client_name + ": " + e.message); }
  }
  showMsg(`Actualizando ${ok} equipo(s) a la versión ${st.latest}.` + (fail.length ? " Fallaron: " + fail.join("; ") : ""), "info");
  st.dev.sel.clear();
  refresh();
}

/** Elimina una PC: corta su acceso y la saca de las listas (el historial queda). */
async function deleteClient(c, installed) {
  const what = installed
    ? "Se corta su acceso: el programa queda instalado en esa PC pero ya no puede conectarse (el cliente puede desinstalarlo desde Aplicaciones). "
    : "";
  if (!confirm(`¿Eliminar la PC «${c.name}»? ${what}Desaparece de las listas; su historial de sesiones y la auditoría se conservan.`)) return;
  try {
    await api("DELETE", "/api/clients/" + c.id);
    showMsg(`PC «${c.name}» eliminada.`, "info");
    if (st.page === "pc" && st.pcId === c.id) location.hash = "#/equipos";
  } catch (e) {
    showMsg(e.message);
  }
  refresh();
}

async function bulkDelete(list) {
  const pcs = [...new Map(list.map((d) => [d.client_id, d])).values()];
  if (!confirm(`¿Eliminar ${pcs.length} PC(s)? Se corta su acceso y desaparecen de las listas; el historial se conserva.`)) return;
  const fail = [];
  for (const d of pcs) {
    try { await api("DELETE", "/api/clients/" + d.client_id); } catch (e) { fail.push(d.client_name + ": " + e.message); }
  }
  st.dev.sel.clear();
  showMsg(fail.length ? fail.join(" · ") : `${pcs.length} PC(s) eliminada(s).`, fail.length ? "" : "info");
  refresh();
}

async function bulkRevoke(list) {
  if (!confirm(`¿Revocar ${list.length} equipo(s)? Ya no podrás conectarte hasta reinstalarlos.`)) return;
  for (const d of list) {
    try { await api("POST", "/api/devices/" + encodeURIComponent(d.id) + "/revoke"); } catch (e) { showMsg(e.message); }
  }
  st.dev.sel.clear();
  refresh();
}

// ---------- Página: Sesiones ----------

const pageSesiones = {
  mount() {
    setTitle("Sesiones", "Sesiones con código y de equipos instalados");
    const f = st.ses;
    const search = el("input", { class: "search", attrs: { type: "search", placeholder: "Buscar por PC, equipo, usuario, nota o técnico" } });
    search.value = f.q;
    search.addEventListener("input", () => { f.q = search.value; pageSesiones.update(); });
    const company = el("select", { attrs: { id: "ses-company", "aria-label": "Empresa" } });
    company.addEventListener("change", () => { f.company = company.value; pageSesiones.update(); });
    const state = el("select", { attrs: { "aria-label": "Estado" } },
      ...[["all", "Todas"], ["live", "En curso"], ["ended", "Terminadas"]].map(([v, t]) => el("option", { text: t, attrs: { value: v } })));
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
    f.company = companyOptions($("ses-company"), f.company, "Todas las empresas");
    const list = sortSessions(st.sessions.filter((s) => {
      if (f.state === "live" && !LIVE.has(s.state)) return false;
      if (f.state === "ended" && LIVE.has(s.state)) return false;
      if (f.company !== "*" && (s.client_company || "") !== f.company) return false;
      if (q && ![s.client_name, s.client_company, s.agent_hostname, s.agent_username, s.note, s.operator_name].some((v) => fold(v).includes(q))) return false;
      return true;
    }), f);
    markSort($("sessions-wrap"), f);
    $("ses-count").textContent = list.length === 1 ? "1 sesión" : list.length + " sesiones";
    const rows = list.map((s) => sessionRow(s));
    $("sessions-body").replaceChildren(...(rows.length ? rows : [emptyRow(8, "No hay sesiones con este filtro.")]));
  },
};

// ---------- Página: Empresas ----------

const pageEmpresas = {
  mount() {
    setTitle("Empresas", "Cada empresa agrupa sus PCs; una PC está en una sola empresa");
    const f = st.emp;
    const search = el("input", { class: "search", attrs: { type: "search", placeholder: "Buscar empresa" } });
    search.value = f.q;
    search.addEventListener("input", () => { f.q = search.value; pageEmpresas.update(); });
    const wrap = makeTable("companies-body", [
      { key: "name", label: "Empresa", sort: true },
      { key: "pcs", label: "PCs", sort: true },
      { key: "online", label: "En línea", sort: true },
      { key: "sessions", label: "Sesiones", sort: true },
      { key: "live", label: "En curso", sort: true },
      { key: "act", label: "" },
    ], f, () => pageEmpresas.update());
    wrap.id = "companies-wrap";
    $("page").replaceChildren(el("div", { class: "toolbar" }, search), wrap);
  },
  update() {
    const f = st.emp, q = fold(f.q);
    const rows = companies().filter((c) => !q || fold(c || "Sin empresa").includes(q)).map((c) => {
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
      el("td", { class: "name", text: r.name || "Sin empresa" }),
      el("td", { text: String(r.pcs) }),
      el("td", {}, el("span", { class: "dot" + (r.online ? " online" : "") }), String(r.online)),
      el("td", { text: String(r.sessions) }),
      el("td", { text: r.live ? String(r.live) : "—" }),
      el("td", { class: "actions" }, k ? moreButton(() => companyMenu(k)) : null));
    }) : [emptyRow(6, "Todavía no hay empresas. Crea la primera con «Nueva empresa».")]));
  },
};

// ---------- Página: ficha de una PC ----------

const pagePC = {
  mount() {
    setTitle("PC", "");
    const wrap = makeTable("sessions-body", SESSION_COLS(true), st.ses, () => pagePC.update());
    wrap.id = "sessions-wrap";
    $("page").replaceChildren(
      el("div", { class: "card pc-card", attrs: { id: "pc-card" } }),
      el("h2", { class: "section-title" }, el("span", { text: "Sesiones de esta PC" })),
      wrap);
  },
  update() {
    const c = st.clients.find((x) => x.id === st.pcId);
    if (!c) {
      setTitle("PC no encontrada", "");
      $("pc-card").replaceChildren(el("p", { class: "pc-hint", text: "Esta PC no existe o fue eliminada." }));
      $("sessions-body").replaceChildren();
      return;
    }
    setTitle(c.name, c.company || "Sin empresa");
    const d = deviceOf(c.id);
    const [cls, label] = deviceStatus(d);
    const info = [
      ["Estado", el("span", {}, el("span", { class: "dot " + cls }), label)],
      ["Empresa", c.company || "—"],
    ];
    if (d) {
      info.push(["Equipo", d.hostname], ["Usuario", d.win_user || "—"],
        ["Última conexión", d.online ? "ahora" : fmtSeen(d.last_seen_at)],
        ["Versión", (d.agent_version || "—") + (outdated(d) ? " (hay " + st.latest + ")" : "")],
        ["Instalado", fmtSeen(d.enrolled_at)]);
      if (d.last_host) info.push(["Servidor", d.last_host + (d.moving ? " (nombre viejo: se muda al conectarse)" : "")]);
      if (d.last_ip) info.push(["Última IP", d.last_ip]);
    }
    info.push(["Sesiones", String(c.sessions)]);
    const actions = el("div", { class: "pc-actions" });
    if (d && !d.revoked_at) {
      actions.append(connectButton(d));
      if (outdated(d) && d.online && !d.updating) {
        actions.append(el("button", { class: "ghost", text: "Actualizar a " + st.latest, icon: "refresh", attrs: { type: "button" }, on: { click: () => updateDevice(d) } }));
      }
    }
    actions.append(el("button", { class: "ghost", text: "Editar PC y notas", icon: "pencil", attrs: { type: "button", id: "edit-client" }, on: { click: () => openClientDialog(c) } }));
    actions.append(el("button", { class: "ghost", text: "Mover a otra empresa", icon: "arrows-exchange", attrs: { type: "button", id: "move-client" },
      on: { click: () => openMoveDialog([c.id], c.name, c.company || "") } }));
    if (d && !d.revoked_at) {
      actions.append(el("button", { class: "ghost", text: "Revocar acceso", icon: "ban", attrs: { type: "button" }, on: { click: () => revokeDevice(d) } }));
    }
    actions.append(el("button", { class: "ghost danger-text", text: "Eliminar PC", icon: "trash", attrs: { type: "button", id: "delete-client" },
      on: { click: () => deleteClient(c, Boolean(d && !d.revoked_at)) } }));
    const card = [
      el("dl", { class: "pc-info" }, ...info.flatMap(([k, v]) => [el("div", {}, el("dt", { text: k }), el("dd", {}, v))])),
      actions,
    ];
    if (c.notes) card.push(el("p", { class: "pc-notes", text: c.notes, attrs: { id: "client-notes" } }));
    if (!d || d.revoked_at) {
      card.push(el("p", { class: "pc-hint", text: "Para conectarte cuando quieras, crea una sesión con código para esta PC: al abrir el programa queda instalado." }));
    }
    $("pc-card").replaceChildren(...card);
    markSort($("sessions-wrap"), st.ses);
    const rows = sortSessions(st.sessions, st.ses).map((s) => sessionRow(s, { hidePc: true }));
    $("sessions-body").replaceChildren(...(rows.length ? rows : [emptyRow(7, "Todavía no hay sesiones con esta PC.")]));
  },
};

// ---------- Página: usuarios (solo administradores) ----------

const ROLE_LABELS = { admin: "Administrador", technician: "Técnico" };
const isAdmin = () => Boolean(st.me && st.me.role === "admin");

function userStatus(u) {
  if (u.disabled) return ["revoked", "Desactivado"];
  if (u.temp_password) {
    if (new Date(u.temp_until) <= new Date()) return ["", "Contraseña temporal vencida"];
    return ["busy", "Pendiente: primer ingreso"];
  }
  return ["online", "Activo"];
}

const pageUsuarios = {
  list: [],
  mount() {
    setTitle("Usuarios", "Quién entra a la consola y con qué rol");
    if (!isAdmin()) {
      $("page").replaceChildren(el("p", { class: "pc-hint", text: "Solo un administrador puede ver esta página." }));
      return;
    }
    const f = st.usr;
    const search = el("input", { class: "search", attrs: { type: "search", placeholder: "Buscar usuario" } });
    search.value = f.q;
    search.addEventListener("input", () => { f.q = search.value; pageUsuarios.render(); });
    const add = el("button", { class: "primary", text: "Nuevo usuario", icon: "user-plus", attrs: { type: "button", id: "new-user" }, on: { click: () => openUserDialog(null) } });
    const wrap = makeTable("users-body", [
      { key: "name", label: "Usuario", sort: true },
      { key: "role", label: "Rol", sort: true },
      { key: "status", label: "Estado", sort: true },
      { key: "seen", label: "Último ingreso", sort: true },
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
          ["Editar", () => openUserDialog(u)],
          ["Restablecer acceso", () => resetUser(u)],
          u.disabled ? ["Reactivar", () => setUserDisabled(u, false)] : ["Desactivar", () => setUserDisabled(u, true), "danger-text"],
        ]));
      }
      return el("tr", { class: u.disabled ? "revoked" : "", attrs: { "data-user": u.username } },
        el("td", {}, el("div", { class: "name", text: (u.display_name || u.username) + (self ? " (tú)" : "") }),
          el("div", { class: "sub", text: u.username })),
        el("td", { text: ROLE_LABELS[u.role] || u.role }),
        el("td", {}, el("span", { class: "dot " + cls }), label),
        el("td", { text: u.last_login_at ? fmtSeen(u.last_login_at) : "nunca" }),
        actions);
    }) : [emptyRow(5, "No hay usuarios que coincidan.")]));
  },
};

let editingUser = null;

function openUserDialog(u) {
  editingUser = u;
  const f = $("user-form");
  f.reset();
  $("user-form-title").textContent = u ? "Editar usuario" : "Nuevo usuario";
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
  $("temp-until").textContent = new Date(r.temp_until).toLocaleString("es", { dateStyle: "medium", timeStyle: "short" });
  $("dlg-temp").showModal();
}

$("temp-copy").addEventListener("click", async () => {
  const text = `Consola: ${location.origin}\nUsuario: ${$("temp-user").textContent}\nContraseña temporal: ${$("temp-password").textContent}`;
  try {
    await navigator.clipboard.writeText(text);
    setLabel($("temp-copy"), "Copiado", "check");
    setTimeout(() => setLabel($("temp-copy"), "Copiar", "copy"), 1500);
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
      showTempPassword(r, "Usuario creado");
    }
    pageUsuarios.update();
  } catch (e) {
    $("user-error").textContent = e.message;
  }
});

async function resetUser(u) {
  if (!confirm(`¿Restablecer el acceso de ${u.display_name || u.username}? Se cierran sus sesiones, se borra su app de autenticación y recibe una contraseña temporal nueva.`)) return;
  try {
    showTempPassword(await api("POST", "/api/users/" + u.id + "/reset"), "Acceso restablecido");
  } catch (e) {
    showMsg(e.message);
  }
  pageUsuarios.update();
}

async function setUserDisabled(u, disabled) {
  if (disabled && !confirm(`¿Desactivar a ${u.display_name || u.username}? Se cierran sus sesiones y no podrá entrar hasta que lo reactives.`)) return;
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
  if (e && e.name === "NotAllowedError") return "Se canceló o venció la passkey. Vuelve a intentarlo.";
  if (e && e.name === "InvalidStateError") return "Esa passkey ya está registrada en tu cuenta.";
  if (e && e.name === "SecurityError") return "Este navegador no permite passkeys en esta dirección (hace falta HTTPS).";
  return e && e.message ? e.message : String(e);
}

/** Registra una passkey nueva en la cuenta. password: la actual (vacía al configurar la cuenta). */
async function registerPasskey(name, password) {
  if (!hasWebAuthn()) throw new Error("Este navegador no admite passkeys.");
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
    if (!hasWebAuthn()) throw new Error("Este navegador no admite passkeys.");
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
    setTitle("Mi cuenta", "");
    const me = st.me;
    const info = el("dl", { class: "pc-info" }, ...[
      ["Usuario", me.username], ["Nombre visible", me.display_name || me.username], ["Rol", ROLE_LABELS[me.role] || me.role],
    ].flatMap(([k, v]) => [el("div", {}, el("dt", { text: k }), el("dd", { text: v }))]));

    // Contraseña.
    const pw = el("form", { class: "account-form", attrs: { id: "password-form" } },
      el("h2", { class: "section-title", text: "Contraseña" }),
      field("Contraseña actual", { name: "current", type: "password", autocomplete: "current-password", required: "" }),
      field("Contraseña nueva (12 caracteres o más)", { name: "new", type: "password", autocomplete: "new-password", minlength: "12", required: "" }),
      field("Repetir la contraseña nueva", { name: "new2", type: "password", autocomplete: "new-password", minlength: "12", required: "" }),
      el("p", { class: "muted small", text: "Al cambiarla se cierran tus sesiones abiertas en otros navegadores." }),
      el("button", { class: "primary", text: "Cambiar contraseña", icon: "lock", attrs: { type: "submit" } }),
      el("p", { class: "error", attrs: { id: "password-msg", role: "alert" } }));
    pw.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      try {
        if (pw.new.value !== pw.new2.value) throw new Error("Las contraseñas nuevas no coinciden.");
        await api("POST", "/api/account/password", { current: pw.current.value, new: pw.new.value });
        pw.reset();
        cardMsg("password-msg", "Contraseña cambiada.", true);
      } catch (e) {
        cardMsg("password-msg", e.message);
      }
    });

    // App de autenticación (TOTP).
    const tf = el("form", { class: "account-form", attrs: { id: "totp-form" } },
      el("h2", { class: "section-title", text: "App de autenticación" }),
      el("p", { class: "muted small", attrs: { id: "totp-state" } }),
      el("div", { class: "card-actions" },
        el("button", { class: "ghost", text: "Cambiar de app", icon: "device-mobile", attrs: { type: "button", id: "totp-begin" } }),
        el("button", { class: "ghost danger-text", text: "Quitar app", icon: "trash", attrs: { type: "button", id: "totp-remove" } })),
      el("div", { class: "hidden", attrs: { id: "totp-fields" } },
        el("p", { class: "small", text: "Escanea este código con la app nueva:" }),
        el("img", { class: "totp-qr hidden", attrs: { id: "totp-qr", alt: "Código QR para la app de autenticación" } }),
        el("p", { class: "muted small", text: "Si no puedes escanearlo, usa «Ingresar una clave de configuración» con esta clave:" }),
        el("p", { class: "setup-secret" }, el("code", { attrs: { id: "totp-secret" } })),
        el("p", { class: "muted small" }, "Tipo: basada en tiempo. ", el("a", { text: "Abrir en la app", attrs: { id: "totp-uri", href: "#" } })),
        field("Código de 6 dígitos de la app nueva", { name: "totp", inputmode: "numeric", autocomplete: "one-time-code", pattern: "[0-9]{6}", maxlength: "6" })),
      el("div", { class: "hidden", attrs: { id: "totp-confirm" } },
        field("Tu contraseña", { name: "password", type: "password", autocomplete: "current-password" }),
        el("button", { class: "primary", text: "Confirmar", attrs: { type: "submit", id: "totp-submit" } })),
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
        $("totp-submit").textContent = "Guardar app nueva";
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
      $("totp-submit").textContent = "Quitar la app";
      tf.totp.required = false;
      tf.password.required = true;
      tf.password.focus();
    });
    tf.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      try {
        if (totpMode === "remove") {
          await api("POST", "/api/account/totp/remove", { password: tf.password.value });
          cardMsg("totp-msg", "App de autenticación quitada: entras con tu passkey.", true);
        } else {
          await api("POST", "/api/account/totp", { password: tf.password.value, totp: tf.totp.value.trim() });
          cardMsg("totp-msg", "App de autenticación guardada.", true);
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
      el("p", { class: "muted small", text: "Windows Hello, Touch ID o una llave de seguridad. Sirven en lugar del código de la app: entras con tu contraseña y la passkey." }),
      el("ul", { class: "passkey-list", attrs: { id: "passkey-list" } }),
      field("Nombre de la passkey nueva", { name: "name", maxlength: "40", placeholder: "Ej.: YubiKey azul, Hello de la notebook" }),
      field("Tu contraseña", { name: "password", type: "password", autocomplete: "current-password", required: "" }),
      el("button", { class: "primary", text: "Agregar passkey", icon: "key", attrs: { type: "submit" } }),
      el("p", { class: "error", attrs: { id: "passkey-msg", role: "alert" } }));
    pf.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      try {
        await registerPasskey(pf.name.value.trim(), pf.password.value);
        pf.reset();
        cardMsg("passkey-msg", "Passkey agregada.", true);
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
      ? "Tienes una app de autenticación. Si cambias de teléfono o de app, registra la nueva: la anterior deja de servir."
      : "No tienes app de autenticación: entras con tu passkey. Puedes agregar una app como respaldo.";
    $("totp-begin").textContent = me.has_totp ? "Cambiar de app" : "Agregar app";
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
        el("div", { class: "sub", text: "Agregada " + fmtSeen(p.created_at) + " · " + (p.last_used_at ? "usada " + fmtSeen(p.last_used_at) : "sin usar") })),
      el("button", {
        class: "ghost sm", text: "Quitar", title: last ? "Es tu único segundo factor" : "",
        attrs: Object.assign({ type: "button" }, last ? { disabled: "" } : {}),
        on: { click: () => pageCuenta.removePasskey(p) },
      }))) : [el("li", { class: "muted small", text: "Todavía no tienes passkeys." })]));
  },
  async removePasskey(p) {
    if (!confirm(`¿Quitar la passkey «${p.name}»? Ya no podrás entrar con ella.`)) return;
    try {
      await api("DELETE", "/api/account/passkeys/" + p.id);
      st.me = await api("GET", "/api/me");
      cardMsg("passkey-msg", "Passkey quitada.", true);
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
    if (f.password.value !== f.password2.value) throw new Error("Las contraseñas no coinciden.");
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
    await registerPasskey("Passkey", "");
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
  if (!IMAGE_TYPES.includes(file.type)) throw new Error("La imagen debe ser PNG, JPG o WebP.");
  if (file.size > lim.max_bytes) {
    throw new Error(`La imagen pesa ${fmtMB(file.size)} y el máximo es ${fmtMB(lim.max_bytes)}. Redúcela o guárdala como JPG o WebP.`);
  }
  let bmp = null;
  try { bmp = await createImageBitmap(file); } catch { return; } // el servidor la revisa igual
  const w = bmp.width, h = bmp.height;
  bmp.close();
  if (w > lim.max_side || h > lim.max_side) {
    throw new Error(`La imagen mide ${w} × ${h} píxeles y el máximo es ${lim.max_side} por lado.`);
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
  if (res.status === 401) { showLogin(); throw new Error("Tu sesión venció. Vuelve a entrar."); }
  if (res.status === 413) throw new Error(`La imagen es demasiado grande: el máximo es ${fmtMB(lim.max_bytes)}.`);
  if (!res.ok) throw new Error((data && data.error) || ("error " + res.status));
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
  const reset = el("button", { class: "link", text: "Por defecto", attrs: { type: "button" },
    on: { click: () => { text.value = ""; pick.value = placeholder || "#ffffff"; } } });
  return el("label", {}, label, el("span", { class: "color-field" }, pick, text, reset));
}

/** Tarjeta de una imagen (logo o fondo) con vista previa, subir y quitar. */
function imageCard(kind, title, hint, url, lim) {
  const input = el("input", { attrs: { type: "file", accept: IMAGE_TYPES.join(","), hidden: "", id: kind + "-file" } });
  const preview = url
    ? el("img", { class: "brand-preview " + kind, attrs: { src: url, alt: "" } })
    : el("p", { class: "muted small", text: kind === "logo" ? "Sin logo: se usan las iniciales del nombre." : "Sin imagen de fondo." });
  const msg = el("p", { class: "error", attrs: { id: kind + "-msg", role: "alert" } });
  input.addEventListener("change", async () => {
    if (!input.files.length) return;
    try {
      msg.textContent = "";
      await uploadBrandImage(kind, input.files[0], lim);
      brandSaved(kind === "logo" ? "Logo guardado." : "Fondo guardado.");
    } catch (e) {
      msg.textContent = e.message;
    }
    input.value = "";
  });
  const actions = el("div", { class: "card-actions" },
    el("button", { class: "ghost", text: url ? "Cambiar…" : "Subir…", icon: "upload", attrs: { type: "button", id: kind + "-upload" }, on: { click: () => input.click() } }));
  if (url) {
    actions.append(el("button", { class: "ghost danger-text", text: "Quitar", icon: "trash", attrs: { type: "button", id: kind + "-remove" },
      on: { click: async () => {
        try {
          await api("DELETE", "/api/brand/" + kind);
          brandSaved(kind === "logo" ? "Logo quitado." : "Fondo quitado.");
        } catch (e) { msg.textContent = e.message; }
      } } }));
  }
  const side = kind === "logo" ? lim.logo_side : lim.background_side;
  const limits = el("p", { class: "limits-note", attrs: { id: kind + "-limits" } }, icon("info-circle"),
    el("span", { text: `PNG, JPG o WebP de hasta ${fmtMB(lim.max_bytes)} y ${lim.max_side} × ${lim.max_side} píxeles. ` +
      `Se reduce a ${side} píxeles por lado como máximo.` }));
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
    setTitle("Marca", "Nombre, logo y colores que ven tus clientes y tus técnicos");
    if (!isAdmin()) {
      $("page").replaceChildren(el("p", { class: "pc-hint", text: "Solo un administrador puede ver esta página." }));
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
      el("h2", { class: "section-title", text: "Nombre y colores" }),
      textField("Nombre del producto", "name", b.name, d.name, 40),
      el("p", { class: "muted small", attrs: { id: "brand-exe" } }),
      colorField("Color principal (botones y enlaces)", "color", b.color, d.color),
      el("label", { class: "check" }, credit, " Mostrar «con tecnología de Open Connect» (solo con marca propia)"),
      el("h2", { class: "section-title", text: "Página de ayuda" }),
      textField("Título", "help_title", b.help_title, d.help_title, 60),
      el("label", {}, "Texto de bienvenida", intro),
      textField("Pie de página", "help_footer", b.help_footer, d.help_footer, 120),
      colorField("Color de fondo", "bg_color", b.bg_color, "#f5f7f9"),
      el("div", { class: "card-actions" },
        el("button", { class: "primary", text: "Guardar", attrs: { type: "submit" } }),
        el("a", { class: "ghost button-link", text: "Ver la página de ayuda ↗", attrs: { href: b.public_url + "/", target: "_blank", rel: "noopener" } })),
      el("p", { class: "error", attrs: { id: "brand-msg", role: "alert" } }));
    const exeNote = () => {
      $("brand-exe").textContent = "Lo ven tus clientes en la ayuda, junto al reloj y en Aplicaciones. Programa que descargan: " +
        b.exe_name + (form.name.value.trim() !== (b.name || "") ? " (cambia al guardar)." : ".");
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
        brandSaved("Marca guardada. Las PCs instaladas reciben el nombre nuevo al conectarse.");
      } catch (e) {
        $("brand-msg").textContent = e.message;
      }
    });

    $("page").replaceChildren(el("div", { class: "brand-cols" },
      form,
      el("div", { class: "brand-side" },
        imageCard("logo", "Logo", "Idealmente cuadrado o apaisado y con fondo transparente. También es el ícono del programa en las PCs de tus clientes (junto al reloj y en Aplicaciones).", b.logo_url, b.limits),
        imageCard("background", "Imagen de fondo de la ayuda", "Se ajusta a la ventana. Si hay imagen, tapa el color de fondo.", b.background_url, b.limits))));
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
  ["json", "JSON genérico"],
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
    const t = "Falló " + fmtSeen(w.last_error_at) + ": " + w.last_error;
    return el("span", { class: "danger-text webhook-error", text: t, title: t });
  }
  if (w.last_ok_at) return el("span", {}, el("span", { class: "dot online" }), "Entregado " + fmtSeen(w.last_ok_at));
  return el("span", { class: "muted", text: "Todavía sin envíos" });
}

const WEBHOOK_HELP = "Slack: Aplicaciones › Incoming Webhooks. Teams: en el canal, Flujos de trabajo › «Publicar en un canal cuando se recibe una solicitud de webhook». Discord: Configuración del canal › Integraciones › Webhooks. JSON genérico: un POST con {event, product, title, text, at, data}.";

const pageAvisos = {
  mount() {
    setTitle("Avisos", "Webhooks que reciben los avisos de seguridad");
    if (!isAdmin()) {
      $("page").replaceChildren(el("p", { class: "pc-hint", text: "Solo un administrador puede ver esta página." }));
      return;
    }
    const form = el("form", { class: "card account-form", attrs: { id: "webhook-form" } },
      el("h2", { class: "section-title", text: "Agregar un webhook" }),
      el("label", {}, "Nombre", el("input", { attrs: { name: "name", maxlength: "60", required: "", placeholder: "Ej.: Canal de seguridad" } })),
      el("label", {}, "Tipo", kindSelect("kind")),
      el("label", {}, "Dirección del webhook", el("input", { attrs: { name: "url", type: "url", required: "", placeholder: "https://…", autocomplete: "off", spellcheck: "false" } })),
      el("p", { class: "muted small", text: WEBHOOK_HELP }),
      el("button", { class: "primary", text: "Agregar", icon: "plus", attrs: { type: "submit" } }),
      el("p", { class: "error", attrs: { id: "webhook-msg", role: "alert" } }));
    form.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      try {
        await api("POST", "/api/webhooks", { name: form.name.value.trim(), kind: form.kind.value, url: form.url.value.trim() });
        form.reset();
        cardMsg("webhook-msg", "Webhook agregado. Usa «Probar» para ver que llegue.", true);
        pageAvisos.update();
      } catch (e) {
        cardMsg("webhook-msg", e.message);
      }
    });
    const wrap = makeTable("webhooks-body", [
      { key: "name", label: "Nombre" }, { key: "kind", label: "Tipo" }, { key: "dest", label: "Destino" },
      { key: "status", label: "Último envío" }, { key: "", label: "", cls: "actions" },
    ], {}, () => {});
    wrap.id = "webhooks-wrap";
    const events = el("div", { class: "card" },
      el("h2", { class: "section-title", text: "Qué se avisa" }),
      el("ul", { class: "plain-list" },
        el("li", { text: "Inicio de sesión nuevo: un usuario entra con un navegador o desde una red que no había usado (también le llega a su propio webhook, si cargó uno en Mi cuenta)." }),
        el("li", { text: "Equipo inscrito, equipo revocado y PC eliminada." }),
        el("li", { text: "Usuarios: alta, cambio de rol o nombre, desactivar, reactivar y restablecer acceso." })));
    $("page").replaceChildren(wrap, el("div", { class: "account-cols avisos-cols" }, form, events));
    pageAvisos.update();
  },
  async update() {
    if (!isAdmin() || !$("webhooks-body")) return;
    let list;
    try {
      list = await api("GET", "/api/webhooks");
    } catch (e) {
      showMsg(e.message);
      return;
    }
    $("webhooks-body").replaceChildren(...(list.length ? list.map((w) => el("tr", { attrs: { "data-webhook": w.name } },
      el("td", { class: "name", text: w.name }),
      el("td", { text: kindLabel(w.kind) }),
      el("td", { class: "muted", text: w.url_hint }),
      el("td", {}, webhookStatus(w)),
      el("td", { class: "actions" },
        el("button", { class: "ghost sm", text: "Probar", icon: "send", attrs: { type: "button" }, on: { click: () => pageAvisos.test(w) } }),
        el("button", { class: "ghost sm danger-text", text: "Quitar", icon: "trash", attrs: { type: "button" }, on: { click: () => pageAvisos.remove(w) } })))) :
      [emptyRow(5, "Todavía no hay webhooks: los avisos no se mandan a ningún lado.")]));
  },
  async test(w) {
    try {
      await api("POST", "/api/webhooks/" + w.id + "/test");
      showMsg(`Aviso de prueba entregado a «${w.name}».`, "info");
    } catch (e) {
      showMsg(e.message);
    }
    pageAvisos.update();
  },
  async remove(w) {
    if (!confirm(`¿Quitar el webhook «${w.name}»? Dejará de recibir avisos.`)) return;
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
    el("h2", { class: "section-title", text: "Mis avisos" }),
    el("p", { class: "muted small", text: "Si alguien entra con tu cuenta desde un navegador o una red que no usaste, te avisamos a este webhook (por ejemplo, un canal tuyo de Slack o Discord)." }),
    el("div", { attrs: { id: "mywebhook-current" } }),
    el("label", {}, "Tipo", kindSelect("kind")),
    el("label", {}, "Dirección del webhook", el("input", { attrs: { name: "url", type: "url", required: "", placeholder: "https://…", autocomplete: "off", spellcheck: "false" } })),
    el("button", { class: "primary", text: "Guardar", attrs: { type: "submit" } }),
    el("p", { class: "error", attrs: { id: "mywebhook-msg", role: "alert" } }));
  const load = async () => {
    let w = null;
    try { w = await api("GET", "/api/account/webhook"); } catch { /* se muestra vacío */ }
    const cur = $("mywebhook-current");
    if (!cur) return;
    if (!w) {
      cur.replaceChildren(el("p", { class: "small", text: "No tienes un webhook propio." }));
      return;
    }
    cur.replaceChildren(el("p", { class: "small" }, el("strong", { text: kindLabel(w.kind) }), " · ", w.url_hint),
      el("p", { class: "small" }, webhookStatus(w)),
      el("div", { class: "card-actions" },
        el("button", { class: "ghost sm", text: "Probar", icon: "send", attrs: { type: "button", id: "mywebhook-test" }, on: { click: async () => {
          try { await api("POST", "/api/account/webhook/test"); cardMsg("mywebhook-msg", "Aviso de prueba entregado.", true); }
          catch (e) { cardMsg("mywebhook-msg", e.message); }
          load();
        } } }),
        el("button", { class: "ghost sm danger-text", text: "Quitar", icon: "trash", attrs: { type: "button" }, on: { click: async () => {
          try { await api("DELETE", "/api/account/webhook"); cardMsg("mywebhook-msg", "Webhook quitado.", true); }
          catch (e) { cardMsg("mywebhook-msg", e.message); }
          load();
        } } })));
  };
  f.addEventListener("submit", async (ev) => {
    ev.preventDefault();
    try {
      await api("PUT", "/api/account/webhook", { kind: f.kind.value, url: f.url.value.trim() });
      f.url.value = "";
      cardMsg("mywebhook-msg", "Webhook guardado. Usa «Probar» para ver que llegue.", true);
      load();
    } catch (e) {
      cardMsg("mywebhook-msg", e.message);
    }
  });
  load();
  return el("div", { class: "card" }, f);
}

// ---------- Página: seguridad (solo administradores) ----------

const pageSeguridad = {
  async mount() {
    setTitle("Seguridad", "Cierre por inactividad y redes que pueden abrir la consola");
    if (!isAdmin()) {
      $("page").replaceChildren(el("p", { class: "pc-hint", text: "Solo un administrador puede ver esta página." }));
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
      placeholder: "Una por línea, por ejemplo:\n203.0.113.10\n198.51.100.0/24\n10.0.0.0/8" } });
    nets.value = s.console_networks.join("\n");
    const form = el("form", { class: "card account-form security-form", attrs: { id: "security-form" } },
      el("h2", { class: "section-title", text: "Cierre por inactividad" }),
      el("label", {}, "Minutos sin actividad hasta cerrar la sesión", idleIn),
      el("p", { class: "muted small", text: "Cuenta como actividad usar la consola o tener una sesión de control abierta. Un minuto antes se avisa." }),
      el("h2", { class: "section-title", text: "Redes que pueden abrir la consola" }),
      el("label", {}, "Redes o IPs permitidas (vacío = cualquier red)", nets),
      el("p", { class: "small" }, "Tu IP actual: ", el("code", { text: s.your_ip, attrs: { id: "your-ip" } }),
        ". No se puede guardar una lista que la deje afuera."),
      s.server_networks.length
        ? el("p", { class: "muted small", text: "Además, el servidor solo permite (CONSOLE_ALLOWED_CIDRS): " + s.server_networks.join(", ") + "." })
        : null,
      el("p", { class: "muted small", text: "La página de ayuda y los equipos no se ven afectados. Si alguien queda afuera, en el servidor: open-connect-admin clear-console-networks (o server admin clear-console-networks en Docker)." }),
      el("button", { class: "primary", text: "Guardar", attrs: { type: "submit" } }),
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
        cardMsg("security-msg", "Guardado.", true);
      } catch (e) {
        cardMsg("security-msg", e.message);
      }
    });
    $("page").replaceChildren(form);
  },
  update() { /* formulario: no se redibuja con el sondeo */ },
};

const PAGES = { panel: pagePanel, equipos: pageEquipos, sesiones: pageSesiones, empresas: pageEmpresas, pc: pagePC,
  usuarios: pageUsuarios, cuenta: pageCuenta, marca: pageMarca, avisos: pageAvisos, seguridad: pageSeguridad };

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
    showMsg(`Actualizando ${d.client_name} a la versión ${st.latest}: vuelve en línea en unos segundos.`, "info");
  } catch (e) {
    showMsg(e.message);
  }
  refresh();
}

async function revokeDevice(d) {
  if (!confirm(`¿Revocar ${d.client_name}? Ya no podrás conectarte hasta reinstalarlo.`)) return;
  try {
    await api("POST", "/api/devices/" + encodeURIComponent(d.id) + "/revoke");
  } catch (e) {
    showMsg(e.message);
  }
  refresh();
}

async function endSession(id) {
  if (!confirm("¿Terminar la sesión?")) return;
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
    setLabel($("code-copy"), "Copiado", "check");
    setTimeout(() => setLabel($("code-copy"), "Copiar", "copy"), 1500);
  } catch { /* sin portapapeles */ }
});

// ---------- Diálogo: nueva sesión ----------
// Primero la empresa (con un botón para crearla ahí mismo) y después, si se quiere,
// una PC que ya tenga. Sin PC, la que se instale con el código queda en esa empresa
// con su nombre de Windows.

function fillSessionCompany(name) {
  const sel = $("session-company");
  sel.replaceChildren(el("option", { text: "— Sin empresa —", attrs: { value: "" } }),
    ...st.companies.map((c) => el("option", { text: c.name, attrs: { value: String(c.id) } })));
  const k = companyByName(name);
  sel.value = k ? String(k.id) : "";
}

function fillClientSelect(selectedId) {
  const k = st.companies.find((c) => String(c.id) === $("session-company").value);
  const name = k ? k.name : "";
  const sel = $("session-client");
  sel.replaceChildren(el("option", { text: "— PC nueva (al instalar, con su nombre de Windows) —", attrs: { value: "" } }),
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
    showNewCode(s, pc ? pc.name : k ? k.name : "tu cliente");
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
  $("company-form-title").textContent = company ? "Renombrar empresa" : "Nueva empresa";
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
    else if (!editingCompany) showMsg(`Empresa «${k.name}» creada. Para sumarle equipos usa «Nueva sesión» o «Asignar equipos».`, "info");
    refresh();
  } catch (e) {
    $("company-error").textContent = e.message;
  }
});

async function deleteCompany(k) {
  const pcs = st.clients.filter((c) => c.company === k.name).length;
  if (pcs) {
    showMsg(`«${k.name}» todavía tiene ${pcs === 1 ? "1 PC" : pcs + " PCs"}: muévelas a otra empresa o elimínalas antes de borrarla.`);
    return;
  }
  if (!confirm(`¿Borrar la empresa «${k.name}»? No tiene PCs; su historial de sesiones se conserva.`)) return;
  try {
    await api("DELETE", "/api/companies/" + k.id);
    if (st.dev.company === k.name) st.dev.company = "*";
    if (st.ses.company === k.name) st.ses.company = "*";
    showMsg(`Empresa «${k.name}» borrada.`, "info");
  } catch (e) {
    showMsg(e.message);
  }
  refresh();
}

// ---------- Diálogo: mover PCs a otra empresa ----------

let movingIds = [];

/** ids: PCs a mover; what: cómo nombrarlas; from: su empresa actual ("" sin empresa, null varias). */
function openMoveDialog(ids, what, from) {
  movingIds = ids;
  $("move-what").textContent = (ids.length === 1 ? "PC: " : "") + what + (from === null ? "" : " · ahora en " + (from || "Sin empresa"));
  const sel = $("move-company");
  sel.replaceChildren(el("option", { text: "— Sin empresa —", attrs: { value: "" } }),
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
    showMsg((movingIds.length === 1 ? "PC movida" : movingIds.length + " PCs movidas") + " a " + (k ? "«" + k.name + "»" : "Sin empresa") + ".", "info");
    refresh();
  } catch (e) {
    $("move-error").textContent = e.message;
  }
});

// ---------- Diálogo: asignar equipos sin empresa ----------

let assigningTo = null;

function openAssignDialog(k) {
  assigningTo = k;
  $("assign-title").textContent = "Asignar equipos a «" + k.name + "»";
  const free = st.clients.filter((c) => !c.company).sort((a, b) => fold(a.name).localeCompare(fold(b.name)));
  $("assign-list").replaceChildren(...(free.length ? free.map((c) => {
    const d = deviceOf(c.id);
    const [cls, label] = deviceStatus(d);
    const box = el("input", { attrs: { type: "checkbox", name: "pc", value: String(c.id) } });
    return el("label", { class: "check assign-item" }, box,
      el("span", { class: "name", text: c.name }),
      el("span", { class: "sub" }, el("span", { class: "dot " + cls }), label + (d && d.hostname !== c.name ? " · " + d.hostname : "")));
  }) : [el("p", { class: "muted", text: "No hay equipos sin empresa." })]));
  $("assign-submit").disabled = free.length === 0;
  $("assign-error").textContent = "";
  $("dlg-assign").showModal();
}

$("assign-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const ids = [...$("assign-list").querySelectorAll("input:checked")].map((b) => Number(b.value));
  if (!ids.length) {
    $("assign-error").textContent = "Elige al menos un equipo.";
    return;
  }
  try {
    await api("POST", "/api/clients/move", { client_ids: ids, company_id: assigningTo.id });
    $("dlg-assign").close();
    showMsg((ids.length === 1 ? "1 equipo asignado" : ids.length + " equipos asignados") + " a «" + assigningTo.name + "».", "info");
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
  sel.replaceChildren(el("option", { text: "— Sin empresa —", attrs: { value: "" } }),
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
    ["Estado", badge(s.state, s)],
    ["Tipo", s.device_id ? "Acceso desatendido" : "Con código"],
    ["PC", s.client_name ? pcName(s) : "—"],
    ["Empresa", s.client_company || "—"],
    ["Nota", s.note || "—"],
    ["Equipo", s.agent_hostname || "—"],
    ["Usuario", s.agent_username || "—"],
    ["Técnico", s.operator_name || "—"],
    ["Creada", new Date(s.created_at).toLocaleString()],
    ["Duración", fmtDuration(s)],
  ];
  if (s.end_reason) rows.push(["Fin", END_REASONS[s.end_reason] || s.end_reason]);
  $("detail-info").replaceChildren(...rows.flatMap(([k, v]) => [el("dt", { text: k }), el("dd", {}, v)]));
  const items = events.slice().reverse().map((e) => el("li", {},
    el("div", { class: "ev" }, icon(EVENT_ICONS[e.type] || "info-circle"), e.type === "consent_granted" && e.meta && e.meta.via === "install"
      ? "Permiso dado al instalar" : (EVENT_LABELS[e.type] || e.type)),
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
};
let drawing = false, pendingBlob = null, pendingMove = null;

function overlay(text) { $("viewer-overlay").textContent = text || ""; }

function setViewerState(state) {
  viewer.state = state;
  const b = $("viewer-state");
  b.textContent = stateLabel(state);
  b.className = "badge " + state;
  const hints = {
    waiting: viewer.device ? "Conectando con el equipo…" : "Esperando a que el cliente abra el programa…",
    agent_connected: "Esperando que el cliente acepte el permiso…",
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
    $("viewer-info").textContent = [...new Set([s.client_company, s.client_name, s.agent_hostname, s.agent_username].filter(Boolean))].join(" · ");
    viewer.device = Boolean(s.device_id);
    $("keys-sas").classList.toggle("hidden", !viewer.device);
    $("keys-sas-note").classList.toggle("hidden", viewer.device);
    if (viewer.state === "waiting") setViewerState("waiting");
    if (!LIVE.has(s.state)) {
      setViewerState(s.state);
      overlay("Esta sesión ya terminó.");
      viewer.ended = true;
      return;
    }
  } catch (e) {
    overlay(e.message);
    return;
  }
  connect();
  viewer.statsTimer = setInterval(() => {
    $("viewer-stats").textContent = `${viewer.frames} fps · ${Math.round(viewer.bytes / 1024)} KB/s`;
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
      overlay("La sesión terminó: " + (END_REASONS[m.reason] || m.reason) + ".");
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
        overlay("La sesión terminó: " + (END_REASONS[s.end_reason] || s.end_reason || "") + ".");
        return;
      }
    } catch { /* sin red: se reintenta igual */ }
    const wait = Math.min(10000, 1000 * 2 ** viewer.retry++);
    overlay(`Conexión perdida. Reconectando en ${Math.round(wait / 1000)} s…`);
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

function renderControl() {
  $("viewer-control").checked = control.on;
  $("view-viewer").classList.toggle("view-only", !control.on);
  $("viewer-keys").disabled = !control.on;
  if (!control.on) $("keys-menu").classList.add("hidden");
}

$("viewer-control").addEventListener("change", () => {
  const on = $("viewer-control").checked;
  if (!on) releaseKeys(); // antes de apagar: que no quede ninguna tecla apretada allá
  control.on = on;
  try { localStorage.setItem("oc.control", on ? "on" : "off"); } catch { /* sin almacenamiento */ }
  renderControl();
  clipNote(on ? "Controlas el mouse y el teclado del equipo." : "Solo ver: tu mouse y tu teclado no llegan al equipo.");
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
  Tab: "Tab", Escape: "Escape", KeyR: "r", KeyE: "e", KeyD: "d", KeyL: "l",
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
    overlay("Ctrl+Alt+Supr: " + e.message);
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
  setLabel($("viewer-scale"), stage.classList.contains("fit") ? "Tamaño real" : "Ajustar a la ventana");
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
  setLabel($("viewer-full"), full ? "Salir de pantalla completa" : "Pantalla completa", full ? "minimize" : "maximize");
  if (navigator.keyboard && navigator.keyboard.lock) {
    if (full) navigator.keyboard.lock().catch(() => {});
    else navigator.keyboard.unlock();
  }
  canvas.focus();
});

$("viewer-end").addEventListener("click", () => {
  if (!confirm("¿Terminar la sesión?")) return;
  if (viewer.ws && viewer.ws.readyState === WebSocket.OPEN) viewer.ws.send(JSON.stringify({ type: "end" }));
  else if (viewer.id) api("POST", "/api/sessions/" + viewer.id + "/end").catch(() => {});
});
$("viewer-back").addEventListener("click", () => {
  if (HQFiles.busy() && !confirm("Hay transferencias en curso. Si sales del visor quedarán en pausa. ¿Salir?")) return;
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
    el("span", { class: "screens-ic", title: "Pantallas del equipo" }, icon("device-desktop")),
    ...m.screens.map((s, i) => pick(i, String(i + 1),
      `Pantalla ${i + 1}: ${s.width} × ${s.height}${s.primary ? " (principal)" : ""}`)),
    pick(-1, "Todas", "Todas las pantallas juntas, como el escritorio del equipo"));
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
  setLabel(b, clip.on ? "Portapapeles" : "Portapapeles apagado", clip.on ? "clipboard" : "clipboard-off");
  b.title = "Copiar y pegar entre tu equipo y el remoto: " + (clip.on ? "encendido" : "apagado");
}
renderClipButton();
renderControl();

$("viewer-clip").addEventListener("click", () => {
  clip.on = !clip.on;
  try { localStorage.setItem("oc.clipboard", clip.on ? "on" : "off"); } catch { /* sin almacenamiento */ }
  renderClipButton();
  clipSync();
  clipNote(clip.on ? "Portapapeles encendido." : "Portapapeles apagado: el equipo no te manda lo que copia.");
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
    clipNote("Copiado a tu portapapeles.");
  } catch { clipNote("El navegador no dejó copiar el texto."); }
  clip.incoming = null;
  canvas.focus();
});

async function clipReceived(text) {
  if (!clip.on || typeof text !== "string") return;
  try {
    await navigator.clipboard.writeText(text);
    clipNote(`Copiado del equipo (${text.length} caracteres).`);
  } catch {
    clip.incoming = text;
    clipNote("El equipo copió texto: haz clic aquí para pasarlo a tu portapapeles.", true);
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
  const t = (text || "").replace(/\0/g, "");
  if (t) {
    const msg = JSON.stringify({ type: "clipboard", text: t });
    if (utf8Len(t) > CLIP_MAX || utf8Len(msg) > CLIP_MAX_MSG) {
      clipNote("El texto es demasiado largo para pegarlo en el equipo (máximo 64 KB).");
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
