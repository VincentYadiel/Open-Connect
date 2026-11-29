// Explorador y transferencias de archivos del visor (ver docs/protocolo.md).
// Los nombres y rutas que vienen del equipo se muestran siempre como texto.
"use strict";

const HQFiles = (() => {
  const CHUNK = 256 * 1024;
  const WINDOW = 4 * 1024 * 1024;
  const ACK_EVERY = 1024 * 1024;
  const FALLBACK_LIMIT = 1024 * 1024 * 1024; // sin showSaveFilePicker, la descarga va a memoria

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
    if (n < 1024) return n + " B";
    const u = ["KB", "MB", "GB", "TB"];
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
    if (!io || !io.ready()) { setStatus("Esperando el permiso del cliente…"); return; }
    cwd = path;
    selected = null;
    lastReq++;
    $("files-path").value = path;
    setStatus("Cargando…");
    io.sendText({ type: "fs_list", req: lastReq, path });
  }

  function setStatus(text) { $("files-status").textContent = text || ""; }

  function renderList(m) {
    if (m.error) {
      setStatus(m.error);
      $("files-body").replaceChildren();
      return;
    }
    if (m.path === "") rootEntries = m.entries;
    setStatus(m.entries.length ? "" : "Carpeta vacía.");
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

  function addTransfer(t) {
    t.started = Date.now();
    t.rateBytes = 0;
    t.rateAt = Date.now();
    t.rate = 0;
    transfers.set(t.id, t);
    t.row = el("li", { class: "t-row" });
    $("transfers").prepend(t.row);
    $("transfers-box").classList.remove("hidden");
    renderTransfer(t);
  }

  function renderTransfer(t) {
    const now = Date.now();
    if (now - t.rateAt >= 1000) {
      t.rate = (t.done - t.rateBytes) / ((now - t.rateAt) / 1000);
      t.rateBytes = t.done;
      t.rateAt = now;
    }
    const arrow = t.dir === "down" ? "arrow-down" : "arrow-up";
    const states = {
      wait: "esperando…", run: "", paused: "en pausa (reconectando)", done: "completo",
      error: "error: " + (t.error || ""), cancel: "cancelado",
    };
    const total = t.size >= 0 ? fmtSize(t.size) : "?";
    let detail = `${fmtSize(t.done)} de ${total}`;
    if (t.state === "run" && t.rate > 0) detail += ` · ${fmtSize(t.rate)}/s`;
    if (states[t.state]) detail += " · " + states[t.state];
    const bar = el("progress", { attrs: { max: t.size > 0 ? String(t.size) : "1", value: String(t.size > 0 ? t.done : t.state === "done" ? 1 : 0) } });
    const actions = el("span", { class: "t-actions" });
    if (t.state === "run" || t.state === "wait" || t.state === "paused") {
      actions.append(el("button", { class: "ghost", icon: "x", title: "Cancelar", attrs: { type: "button", "aria-label": "Cancelar" }, on: { click: () => cancel(t) } }));
    } else if (t.state === "error") {
      actions.append(el("button", { class: "ghost", text: "Reintentar", icon: "refresh", attrs: { type: "button" }, on: { click: () => retry(t) } }));
    }
    t.row.className = "t-row " + t.state;
    t.row.replaceChildren(
      el("div", { class: "t-head" }, el("span", { class: "t-arrow" }, icon(arrow)), el("span", { class: "t-name", text: t.name, title: t.target || "" }), actions),
      bar,
      el("div", { class: "t-detail", text: detail }));
  }

  function fail(t, msg) {
    t.state = "error";
    t.error = msg;
    if (t.writable) { t.writable.abort().catch(() => {}); t.writable = null; }
    renderTransfer(t);
  }

  function cancel(t) {
    if (io && io.ready()) io.sendText({ type: "fs_cancel", id: t.id });
    t.state = "cancel";
    if (t.writable) { t.writable.abort().catch(() => {}); t.writable = null; }
    renderTransfer(t);
  }

  async function retry(t) {
    if (!io || !io.ready()) return;
    t.error = "";
    if (t.dir === "down") {
      if (t.zip || !t.handle) { t.done = 0; t.hasher = new Sha256(); t.chunks = []; }
      if (t.handle) {
        try {
          t.writable = await t.handle.createWritable({ keepExistingData: t.done > 0 });
          if (t.done > 0) await t.writable.seek(t.done);
        } catch (e) { fail(t, "no se pudo reabrir el archivo local"); return; }
      }
      t.state = "wait";
      t.queue = Promise.resolve();
      io.sendText({ type: "fs_download", id: t.id, path: t.path, offset: t.done });
    } else {
      t.state = "wait";
      io.sendText({ type: "fs_upload", id: t.id, dir: t.destDir, name: t.name, size: t.size, overwrite: Boolean(t.overwrite) });
    }
    renderTransfer(t);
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
      alert("Este navegador guarda las descargas en memoria. Para archivos de más de 1 GB usa Chrome o Edge.");
      return;
    }
    const t = {
      id: nextId++, dir: "down", path: entry.full, name, size: entry.dir ? -1 : entry.size, done: 0,
      state: "wait", hasher: new Sha256(), handle, writable, chunks: handle ? null : [], queue: Promise.resolve(),
      lastAck: 0, zip: entry.dir,
    };
    addTransfer(t);
    io.sendText({ type: "fs_download", id: t.id, path: t.path, offset: 0 });
  }

  function onChunk(u8) {
    const dv = new DataView(u8.buffer, u8.byteOffset, u8.byteLength);
    const id = dv.getUint32(1, true);
    const off = Number(dv.getBigUint64(5, true));
    const t = transfers.get(id);
    if (!t || t.dir !== "down" || (t.state !== "run" && t.state !== "wait")) return;
    if (off !== t.received) return; // duplicado tras reconexión
    const data = u8.slice(13); // copia: el buffer del mensaje se reutiliza
    t.received += data.length;
    // Escritura en orden; el hash y el ack se actualizan después de escribir.
    t.queue = t.queue.then(async () => {
      if (t.state === "cancel" || t.state === "error") return;
      if (t.writable) await t.writable.write(data);
      else t.chunks.push(data);
      t.hasher.update(data);
      t.done += data.length;
      if (t.done - t.lastAck >= ACK_EVERY) {
        t.lastAck = t.done;
        if (io.ready()) io.sendText({ type: "fs_ack", id: t.id, offset: t.done });
      }
      renderThrottled(t);
    }).catch((e) => fail(t, "no se pudo escribir en tu disco: " + e.message));
  }

  async function downloadDone(t, sha) {
    await t.queue;
    if (t.state === "error" || t.state === "cancel") return;
    if (io.ready()) io.sendText({ type: "fs_ack", id: t.id, offset: t.done });
    const got = t.hasher.hex();
    if (got !== sha) { fail(t, "el archivo llegó dañado (SHA-256 distinto)"); return; }
    if (t.writable) { await t.writable.close(); t.writable = null; }
    else {
      const url = URL.createObjectURL(new Blob(t.chunks));
      const a = el("a", { attrs: { href: url, download: t.name } });
      document.body.append(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 60_000);
      t.chunks = [];
    }
    if (t.size < 0) t.size = t.done;
    t.state = "done";
    renderTransfer(t);
  }

  // --- Subidas (técnico → equipo) ---

  function upload(files, destDir) {
    if (!io || !io.ready()) return;
    if (!destDir) { alert("Abre primero la carpeta del equipo donde quieres dejar los archivos."); return; }
    for (const file of files) {
      const t = {
        id: nextId++, dir: "up", file, name: file.name, size: file.size, destDir, done: 0, sent: 0, acked: 0,
        state: "wait", overwrite: false,
      };
      addTransfer(t);
      io.sendText({ type: "fs_upload", id: t.id, dir: destDir, name: t.name, size: t.size, overwrite: false });
    }
  }

  async function uploadReady(t, offset) {
    t.state = "run";
    t.hasher = new Sha256();
    // Reanudación: se recalcula el hash de lo que el equipo ya tiene.
    for (let p = 0; p < offset; p += 8 * CHUNK) {
      const b = new Uint8Array(await t.file.slice(p, Math.min(offset, p + 8 * CHUNK)).arrayBuffer());
      t.hasher.update(b);
    }
    t.sent = t.acked = t.done = offset;
    t.doneSent = false;
    renderTransfer(t);
    pump(t);
  }

  async function pump(t) {
    if (t.pumping) return;
    t.pumping = true;
    try {
      while (t.state === "run" && t.sent < t.size && io.ready()) {
        if (t.sent - t.acked >= WINDOW) break; // se sigue al llegar un fs_ack
        const end = Math.min(t.size, t.sent + CHUNK);
        const data = new Uint8Array(await t.file.slice(t.sent, end).arrayBuffer());
        if (t.state !== "run") break;
        const frame = new Uint8Array(13 + data.length);
        const dv = new DataView(frame.buffer);
        frame[0] = 2;
        dv.setUint32(1, t.id, true);
        dv.setBigUint64(5, BigInt(t.sent), true);
        frame.set(data, 13);
        t.hasher.update(data);
        io.sendBin(frame);
        t.sent = end;
      }
      if (t.state === "run" && t.sent === t.size && !t.doneSent && io.ready()) {
        t.doneSent = true;
        io.sendText({ type: "fs_upload_done", id: t.id, sha256: t.hasher.hex() });
      }
    } catch (e) {
      fail(t, "no se pudo leer el archivo: " + e.message);
    } finally {
      t.pumping = false;
    }
  }

  // ---------- Mensajes ----------

  let renderTimers = new Map();
  function renderThrottled(t) {
    if (renderTimers.has(t.id)) return;
    renderTimers.set(t.id, setTimeout(() => { renderTimers.delete(t.id); renderTransfer(t); }, 250));
  }

  function onMessage(m) {
    if (m.type === "fs_list_result") {
      if (m.req === lastReq) renderList(m);
      return;
    }
    const t = transfers.get(m.id);
    if (!t) return;
    switch (m.type) {
      case "fs_download_start":
        if (m.offset !== t.done) { fail(t, "desfase al reanudar"); cancel(t); return; }
        t.name = m.name;
        t.size = m.size;
        t.zip = m.zip;
        t.received = t.done;
        t.state = "run";
        renderTransfer(t);
        break;
      case "fs_download_done":
        downloadDone(t, m.sha256);
        break;
      case "fs_upload_ready":
        uploadReady(t, m.offset);
        break;
      case "fs_ack":
        if (t.dir === "up") {
          t.acked = Math.max(t.acked, m.offset);
          t.done = t.acked;
          renderThrottled(t);
          pump(t);
        }
        break;
      case "fs_upload_result":
        if (m.ok) {
          t.state = "done";
          t.done = t.size;
          t.target = m.path;
          renderTransfer(t);
          if (parent(m.path) === cwd) list(cwd); // refrescar la carpeta abierta
        } else {
          fail(t, m.error);
        }
        break;
      case "fs_error":
        if (m.code === "exists" && t.dir === "up" && !t.overwrite) {
          if (confirm(`Ya existe «${t.name}» en el equipo. ¿Reemplazarlo?`)) {
            t.overwrite = true;
            io.sendText({ type: "fs_upload", id: t.id, dir: t.destDir, name: t.name, size: t.size, overwrite: true });
          } else {
            t.state = "cancel";
            renderTransfer(t);
          }
          return;
        }
        fail(t, m.error);
        break;
    }
  }

  // El visor reconectó y la sesión sigue con permiso: se reanuda lo pausado.
  function onAvailable() {
    if (cwd !== null && $("files-panel") && !$("files-panel").classList.contains("hidden") && !$("files-body").children.length) list(cwd);
    for (const t of transfers.values()) {
      if (t.state !== "paused") continue;
      if (t.dir === "down" && t.zip) { fail(t, "la conexión se cortó; una carpeta no se puede reanudar"); continue; }
      retry(t);
    }
  }

  function onDisconnected() {
    for (const t of transfers.values()) {
      if (t.state === "run" || t.state === "wait") {
        t.state = "paused";
        renderTransfer(t);
      }
    }
  }

  function onEnded() {
    for (const t of transfers.values()) {
      if (t.state === "run" || t.state === "wait" || t.state === "paused") fail(t, "la sesión terminó");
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
      for (const [id, t] of transfers) {
        if (t.state === "done" || t.state === "cancel" || t.state === "error") { t.row.remove(); transfers.delete(id); }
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
          const dl = rootEntries.find((e) => e.name === "Descargas");
          if (dl && confirm(`¿Subir ${files.length} archivo(s) a la carpeta Descargas del equipo?`)) { upload(files, dl.path); return; }
          alert("Abre primero en el panel Archivos la carpeta donde quieres dejarlos.");
          return;
        }
        upload(files, cwd);
      });
    }
  }

  return {
    init(api) { io = api; wireUI(); },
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
    busy: () => [...transfers.values()].some((t) => t.state === "run" || t.state === "wait"),
  };
})();
