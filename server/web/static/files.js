// Explorador y transferencias de archivos del visor (ver docs/protocolo.md).
// Los nombres y rutas que vienen del equipo se muestran siempre como texto.
"use strict";

const HQFiles = (() => {
  const CHUNK = 256 * 1024;
  const WINDOW = 4 * 1024 * 1024;
  const ACK_EVERY = 1024 * 1024;
  const FALLBACK_LIMIT = 1024 * 1024 * 1024; // sin showSaveFilePicker, la descarga va a memoria

  let slowTimer = null, mac = false;
  let io = null; // {sendText(obj), sendBin(u8), ready(): bool}
  let sessionId = null;
  let cwd = "";
  let lastReq = 0;
  let selected = null;
  let rootEntries = [];
  let nextId = 1 + Math.floor(Math.random() * 1e6);
  const transfers = new Map();

  const $ = (id) => document.getElementById(id);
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

  // ---------- Formato y rutas ----------

  function fmtSize(n) {
    if (n < 0) return "—";
    if (n < 1024) return n + t(" B");
    const u = ["KB", t("MB"), t("GB"), t("TB")];
    let i = -1;
    do { n /= 1024; i++; } while (n >= 1024 && i < u.length - 1);
    return n.toLocaleString(undefined, { maximumFractionDigits: n < 10 ? 1 : 0 }) + " " + u[i];
  }
  const fmtDate = (s) => (s ? new Date(s * 1000).toLocaleString([], { dateStyle: "short", timeStyle: "short" }) : "");
  const sep = (p) => (p.includes("\\") || /^[A-Za-z]:$/.test(p) ? "\\" : "/");
  function join(dir, name) {
    const s = sep(dir);
    return dir.endsWith(s) ? dir + name : dir + s + name;
  }
  function parent(p) {
    const s = sep(p);
    const trimmed = p.length > 1 && p.endsWith(s) && !/^[A-Za-z]:\\$/.test(p) ? p.slice(0, -1) : p;
    if (/^[A-Za-z]:\\?$/.test(trimmed) || trimmed === "/") return "";
    const i = trimmed.lastIndexOf(s);
    if (i < 0) return "";
    const up = trimmed.slice(0, i);
    if (/^[A-Za-z]:$/.test(up)) return up + "\\";
    return up || "/";
  }

  // ---------- Explorador ----------

  function list(path) {
    if (!io || !io.ready()) { setStatus(t("Esperando el permiso del cliente…")); return; }
    cwd = path;
    selected = null;
    lastReq++;
    $("files-path").value = path;
    setStatus(t("Cargando…"));
    io.sendText({ type: "fs_list", req: lastReq, path });
    // macOS pregunta al usuario la primera vez que se abre Descargas, Documentos, etc.
    clearTimeout(slowTimer);
    if (mac) slowTimer = setTimeout(() => setStatus(t("Cargando… Si en la Mac apareció un aviso para acceder a esta carpeta, hay que aceptarlo.")), 2500);
  }

  function setStatus(text) { clearTimeout(slowTimer); $("files-status").textContent = text || ""; }

  function renderList(m) {
    if (m.error) {
      setStatus(tServer(m.error));
      $("files-body").replaceChildren();
      return;
    }
    if (m.path === "") rootEntries = m.entries;
    setStatus(m.entries.length ? "" : t("Carpeta vacía."));
    const rows = m.entries.map((e) => {
      const full = m.path === "" ? e.path : join(m.path, e.name);
      const tr = el("tr", {
        class: "f-row",
        on: {
          click: () => {
            selected = { ...e, full };
            for (const r of $("files-body").children) r.classList.remove("selected");
            tr.classList.add("selected");
            $("files-download").disabled = false;
          },
          dblclick: () => (e.dir ? list(full) : download({ ...e, full })),
        },
      },
        el("td", { class: "f-icon" }, icon(...fileIcon(e, m.path === ""))),
        el("td", { class: "f-name", text: e.name, title: full }),
        el("td", { class: "f-size", text: e.dir ? "" : fmtSize(e.size) }),
        el("td", { class: "f-date", text: fmtDate(e.mtime) }));
      return tr;
    });
    $("files-body").replaceChildren(...rows);
    $("files-download").disabled = true;
    $("files-upload-btn").disabled = cwd === "";
    $("files-up").disabled = cwd === "";
  }

  // ---------- Transferencias ----------

  function addTransfer(xf) {
    xf.started = Date.now();
    xf.rateBytes = 0;
    xf.rateAt = Date.now();
    xf.rate = 0;
    transfers.set(xf.id, xf);
    xf.row = el("li", { class: "t-row" });
    $("transfers").prepend(xf.row);
    $("transfers-box").classList.remove("hidden");
    renderTransfer(xf);
  }

  function renderTransfer(xf) {
    const now = Date.now();
    if (now - xf.rateAt >= 1000) {
      xf.rate = (xf.done - xf.rateBytes) / ((now - xf.rateAt) / 1000);
      xf.rateBytes = xf.done;
      xf.rateAt = now;
    }
    const arrow = xf.dir === "down" ? "arrow-down" : "arrow-up";
    const states = {
      wait: t("esperando…"), run: "", paused: t("en pausa (reconectando)"), done: t("completo"),
      error: t("error: ") + (xf.error || ""), cancel: t("cancelado"),
    };
    const total = xf.size >= 0 ? fmtSize(xf.size) : "?";
    let detail = t("{0} de {1}", fmtSize(xf.done), total);
    if (xf.state === "run" && xf.rate > 0) detail += t(" · {0}/s", fmtSize(xf.rate));
    if (states[xf.state]) detail += " · " + states[xf.state];
    const bar = el("progress", { attrs: { max: xf.size > 0 ? String(xf.size) : "1", value: String(xf.size > 0 ? xf.done : xf.state === "done" ? 1 : 0) } });
    const actions = el("span", { class: "t-actions" });
    if (xf.state === "run" || xf.state === "wait" || xf.state === "paused") {
      actions.append(el("button", { class: "ghost", icon: "x", title: t("Cancelar"), attrs: { type: "button", "aria-label": t("Cancelar") }, on: { click: () => cancel(xf) } }));
    } else if (xf.state === "error") {
      actions.append(el("button", { class: "ghost", text: t("Reintentar"), icon: "refresh", attrs: { type: "button" }, on: { click: () => retry(xf) } }));
    }
    xf.row.className = "t-row " + xf.state;
    xf.row.replaceChildren(
      el("div", { class: "t-head" }, el("span", { class: "t-arrow" }, icon(arrow)), el("span", { class: "t-name", text: xf.name, title: xf.target || "" }), actions),
      bar,
      el("div", { class: "t-detail", text: detail }));
  }

  function fail(xf, msg) {
    xf.state = "error";
    xf.error = msg;
    if (xf.writable) { xf.writable.abort().catch(() => {}); xf.writable = null; }
    renderTransfer(xf);
  }

  function cancel(xf) {
    if (io && io.ready()) io.sendText({ type: "fs_cancel", id: xf.id });
    xf.state = "cancel";
    if (xf.writable) { xf.writable.abort().catch(() => {}); xf.writable = null; }
    renderTransfer(xf);
  }

  async function retry(xf) {
    if (!io || !io.ready()) return;
    xf.error = "";
    if (xf.dir === "down") {
      if (xf.zip || !xf.handle) { xf.done = 0; xf.hasher = new Sha256(); xf.chunks = []; }
      if (xf.handle) {
        try {
          xf.writable = await xf.handle.createWritable({ keepExistingData: xf.done > 0 });
          if (xf.done > 0) await xf.writable.seek(xf.done);
        } catch (e) { fail(xf, t("no se pudo reabrir el archivo local")); return; }
      }
      xf.state = "wait";
      xf.queue = Promise.resolve();
      io.sendText({ type: "fs_download", id: xf.id, path: xf.path, offset: xf.done });
    } else {
      xf.state = "wait";
      io.sendText({ type: "fs_upload", id: xf.id, dir: xf.destDir, name: xf.name, size: xf.size, overwrite: Boolean(xf.overwrite) });
    }
    renderTransfer(xf);
  }

  // --- Descargas (equipo → técnico) ---

  async function download(entry) {
    if (!io || !io.ready()) return;
    const name = entry.dir ? entry.name.replace(/[\\/:]+$/, "").replace(/:/g, "") + ".zip" : entry.name;
    let handle = null, writable = null;
    if (window.showSaveFilePicker) {
      try {
        handle = await window.showSaveFilePicker({ suggestedName: name });
        writable = await handle.createWritable();
      } catch (e) {
        if (e.name === "AbortError") return;
        handle = null;
      }
    } else if (!entry.dir && entry.size > FALLBACK_LIMIT) {
      alert(t("Este navegador guarda las descargas en memoria. Para archivos de más de 1 GB usa Chrome o Edge."));
      return;
    }
    const xf = {
      id: nextId++, dir: "down", path: entry.full, name, size: entry.dir ? -1 : entry.size, done: 0,
      state: "wait", hasher: new Sha256(), handle, writable, chunks: handle ? null : [], queue: Promise.resolve(),
      lastAck: 0, zip: entry.dir,
    };
    addTransfer(xf);
    io.sendText({ type: "fs_download", id: xf.id, path: xf.path, offset: 0 });
  }

  function onChunk(u8) {
    const dv = new DataView(u8.buffer, u8.byteOffset, u8.byteLength);
    const id = dv.getUint32(1, true);
    const off = Number(dv.getBigUint64(5, true));
    const xf = transfers.get(id);
    if (!xf || xf.dir !== "down" || (xf.state !== "run" && xf.state !== "wait")) return;
    if (off !== xf.received) return; // duplicado tras reconexión
    const data = u8.slice(13); // copia: el buffer del mensaje se reutiliza
    xf.received += data.length;
    // Escritura en orden; el hash y el ack se actualizan después de escribir.
    xf.queue = xf.queue.then(async () => {
      if (xf.state === "cancel" || xf.state === "error") return;
      if (xf.writable) await xf.writable.write(data);
      else xf.chunks.push(data);
      xf.hasher.update(data);
      xf.done += data.length;
      if (xf.done - xf.lastAck >= ACK_EVERY) {
        xf.lastAck = xf.done;
        if (io.ready()) io.sendText({ type: "fs_ack", id: xf.id, offset: xf.done });
      }
      renderThrottled(xf);
    }).catch((e) => fail(xf, t("no se pudo escribir en tu disco: ") + e.message));
  }

  async function downloadDone(xf, sha) {
    await xf.queue;
    if (xf.state === "error" || xf.state === "cancel") return;
    if (io.ready()) io.sendText({ type: "fs_ack", id: xf.id, offset: xf.done });
    const got = xf.hasher.hex();
    if (got !== sha) { fail(xf, t("el archivo llegó dañado (SHA-256 distinto)")); return; }
    if (xf.writable) { await xf.writable.close(); xf.writable = null; }
    else {
      const url = URL.createObjectURL(new Blob(xf.chunks));
      const a = el("a", { attrs: { href: url, download: xf.name } });
      document.body.append(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 60_000);
      xf.chunks = [];
    }
    if (xf.size < 0) xf.size = xf.done;
    xf.state = "done";
    renderTransfer(xf);
  }

  // --- Subidas (técnico → equipo) ---

  function upload(files, destDir) {
    if (!io || !io.ready()) return;
    if (!destDir) { alert(t("Abre primero la carpeta del equipo donde quieres dejar los archivos.")); return; }
    for (const file of files) {
      const xf = {
        id: nextId++, dir: "up", file, name: file.name, size: file.size, destDir, done: 0, sent: 0, acked: 0,
        state: "wait", overwrite: false,
      };
      addTransfer(xf);
      io.sendText({ type: "fs_upload", id: xf.id, dir: destDir, name: xf.name, size: xf.size, overwrite: false });
    }
  }

  async function uploadReady(xf, offset) {
    xf.state = "run";
    xf.hasher = new Sha256();
    // Reanudación: se recalcula el hash de lo que el equipo ya tiene.
    for (let p = 0; p < offset; p += 8 * CHUNK) {
      const b = new Uint8Array(await xf.file.slice(p, Math.min(offset, p + 8 * CHUNK)).arrayBuffer());
      xf.hasher.update(b);
    }
    xf.sent = xf.acked = xf.done = offset;
    xf.doneSent = false;
    renderTransfer(xf);
    pump(xf);
  }

  async function pump(xf) {
    if (xf.pumping) return;
    xf.pumping = true;
    try {
      while (xf.state === "run" && xf.sent < xf.size && io.ready()) {
        if (xf.sent - xf.acked >= WINDOW) break; // se sigue al llegar un fs_ack
        const end = Math.min(xf.size, xf.sent + CHUNK);
        const data = new Uint8Array(await xf.file.slice(xf.sent, end).arrayBuffer());
        if (xf.state !== "run") break;
        const frame = new Uint8Array(13 + data.length);
        const dv = new DataView(frame.buffer);
        frame[0] = 2;
        dv.setUint32(1, xf.id, true);
        dv.setBigUint64(5, BigInt(xf.sent), true);
        frame.set(data, 13);
        xf.hasher.update(data);
        io.sendBin(frame);
        xf.sent = end;
      }
      if (xf.state === "run" && xf.sent === xf.size && !xf.doneSent && io.ready()) {
        xf.doneSent = true;
        io.sendText({ type: "fs_upload_done", id: xf.id, sha256: xf.hasher.hex() });
      }
    } catch (e) {
      fail(xf, t("no se pudo leer el archivo: ") + e.message);
    } finally {
      xf.pumping = false;
    }
  }

  // ---------- Mensajes ----------

  let renderTimers = new Map();
  function renderThrottled(xf) {
    if (renderTimers.has(xf.id)) return;
    renderTimers.set(xf.id, setTimeout(() => { renderTimers.delete(xf.id); renderTransfer(xf); }, 250));
  }

  function onMessage(m) {
    if (m.type === "fs_list_result") {
      if (m.req === lastReq) renderList(m);
      return;
    }
    const xf = transfers.get(m.id);
    if (!xf) return;
    switch (m.type) {
      case "fs_download_start":
        if (m.offset !== xf.done) { fail(xf, t("desfase al reanudar")); cancel(xf); return; }
        xf.name = m.name;
        xf.size = m.size;
        xf.zip = m.zip;
        xf.received = xf.done;
        xf.state = "run";
        renderTransfer(xf);
        break;
      case "fs_download_done":
        downloadDone(xf, m.sha256);
        break;
      case "fs_upload_ready":
        uploadReady(xf, m.offset);
        break;
      case "fs_ack":
        if (xf.dir === "up") {
          xf.acked = Math.max(xf.acked, m.offset);
          xf.done = xf.acked;
          renderThrottled(xf);
          pump(xf);
        }
        break;
      case "fs_upload_result":
        if (m.ok) {
          xf.state = "done";
          xf.done = xf.size;
          xf.target = m.path;
          renderTransfer(xf);
          if (parent(m.path) === cwd) list(cwd); // refrescar la carpeta abierta
        } else {
          fail(xf, tServer(m.error));
        }
        break;
      case "fs_error":
        if (m.code === "exists" && xf.dir === "up" && !xf.overwrite) {
          if (confirm(t("Ya existe «{0}» en el equipo. ¿Reemplazarlo?", xf.name))) {
            xf.overwrite = true;
            io.sendText({ type: "fs_upload", id: xf.id, dir: xf.destDir, name: xf.name, size: xf.size, overwrite: true });
          } else {
            xf.state = "cancel";
            renderTransfer(xf);
          }
          return;
        }
        fail(xf, tServer(m.error));
        break;
    }
  }

  // El visor reconectó y la sesión sigue con permiso: se reanuda lo pausado.
  function onAvailable() {
    if (cwd !== null && $("files-panel") && !$("files-panel").classList.contains("hidden") && !$("files-body").children.length) list(cwd);
    for (const xf of transfers.values()) {
      if (xf.state !== "paused") continue;
      if (xf.dir === "down" && xf.zip) { fail(xf, t("la conexión se cortó; una carpeta no se puede reanudar")); continue; }
      retry(xf);
    }
  }

  function onDisconnected() {
    for (const xf of transfers.values()) {
      if (xf.state === "run" || xf.state === "wait") {
        xf.state = "paused";
        renderTransfer(xf);
      }
    }
  }

  function onEnded() {
    for (const xf of transfers.values()) {
      if (xf.state === "run" || xf.state === "wait" || xf.state === "paused") fail(xf, t("la sesión terminó"));
    }
  }

  // ---------- Interfaz ----------

  function open() {
    $("files-panel").classList.remove("hidden");
    $("viewer-files").classList.add("on");
    if (!$("files-body").children.length) list(cwd);
  }
  function close() {
    $("files-panel").classList.add("hidden");
    $("viewer-files").classList.remove("on");
  }

  function wireUI() {
    $("viewer-files").addEventListener("click", () => ($("files-panel").classList.contains("hidden") ? open() : close()));
    $("files-close").addEventListener("click", close);
    $("files-home").addEventListener("click", () => list(""));
    $("files-up").addEventListener("click", () => list(parent(cwd)));
    $("files-refresh").addEventListener("click", () => list(cwd));
    $("files-path").addEventListener("keydown", (ev) => { if (ev.key === "Enter") list(ev.target.value.trim()); });
    $("files-download").addEventListener("click", () => { if (selected) download(selected); });
    $("files-upload-btn").addEventListener("click", () => $("files-input").click());
    $("files-input").addEventListener("change", (ev) => {
      upload([...ev.target.files], cwd);
      ev.target.value = "";
    });
    $("transfers-clear").addEventListener("click", () => {
      for (const [id, xf] of transfers) {
        if (xf.state === "done" || xf.state === "cancel" || xf.state === "error") { xf.row.remove(); transfers.delete(id); }
      }
      if (!transfers.size) $("transfers-box").classList.add("hidden");
    });
    // Arrastrar archivos al panel o a la pantalla: se suben a la carpeta abierta.
    for (const target of [$("files-panel"), $("viewer-stage")]) {
      target.addEventListener("dragover", (ev) => { ev.preventDefault(); target.classList.add("drop"); });
      target.addEventListener("dragleave", () => target.classList.remove("drop"));
      target.addEventListener("drop", (ev) => {
        ev.preventDefault();
        target.classList.remove("drop");
        const files = [...(ev.dataTransfer?.files || [])];
        if (!files.length) return;
        if (!cwd) {
          const dl = rootEntries.find((e) => e.name === "Descargas" || e.name === "Downloads");
          if (dl && confirm(t("¿Subir {0} archivo(s) a la carpeta Descargas del equipo?", files.length))) { upload(files, dl.path); return; }
          alert(t("Abre primero en el panel Archivos la carpeta donde quieres dejarlos."));
          return;
        }
        upload(files, cwd);
      });
    }
  }

  return {
    init(api) { io = api; wireUI(); },
    setMac(on) { mac = on; },
    /** Se llama al abrir el visor de una sesión. */
    reset(id) {
      if (id === sessionId) return;
      sessionId = id;
      cwd = "";
      selected = null;
      rootEntries = [];
      transfers.clear();
      $("files-body").replaceChildren();
      $("transfers").replaceChildren();
      $("transfers-box").classList.add("hidden");
      setStatus("");
    },
    onMessage, onChunk, onAvailable, onDisconnected, onEnded,
    busy: () => [...transfers.values()].some((xf) => xf.state === "run" || xf.state === "wait"),
  };
})();
