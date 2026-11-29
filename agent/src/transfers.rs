//! Transferencias de archivos (ver docs/protocolo.md).
//!
//! - Descargas (equipo → técnico): un hilo por transferencia lee el archivo (o arma
//!   un .zip en streaming si es una carpeta), lo parte en bloques de 256 KiB y no
//!   deja más de 4 MiB sin confirmar. Reanudables desde un offset (archivos).
//! - Subidas (técnico → equipo): los bloques se escriben en `<nombre>.<tamaño>.hqpart`;
//!   al final se verifica el SHA-256 del archivo completo y solo entonces se renombra.
//!   Si se corta, la misma subida continúa desde lo que ya está en disco.
//!
//! Nada de esto avisa al usuario (decisión de producto); queda en la auditoría del servidor.

use std::collections::HashMap;
use std::fs::{File, OpenOptions};
use std::io::{self, Read, Seek, SeekFrom, Write};
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Condvar, Mutex};
use std::time::Duration;

use serde_json::json;
use sha2::{Digest, Sha256};
use tokio::sync::mpsc;
use tokio_tungstenite::tungstenite::Message;

use crate::files;
use crate::logf;

pub const CHAN_FILE: u8 = 0x02;
pub const HEADER: usize = 1 + 4 + 8;
pub const CHUNK: usize = 256 * 1024;
pub const WINDOW: u64 = 4 << 20;
pub const ACK_EVERY: u64 = 1 << 20;
/// Si el técnico deja de confirmar durante este tiempo, la descarga se aborta.
const ACK_TIMEOUT: Duration = Duration::from_secs(90);

pub fn frame(id: u32, offset: u64, data: &[u8]) -> Vec<u8> {
    let mut b = Vec::with_capacity(HEADER + data.len());
    b.push(CHAN_FILE);
    b.extend_from_slice(&id.to_le_bytes());
    b.extend_from_slice(&offset.to_le_bytes());
    b.extend_from_slice(data);
    b
}

/// Devuelve (id, offset, datos) de un frame de archivo.
pub fn parse_frame(b: &[u8]) -> Option<(u32, u64, &[u8])> {
    if b.len() < HEADER || b[0] != CHAN_FILE || b.len() - HEADER > CHUNK {
        return None;
    }
    let id = u32::from_le_bytes(b[1..5].try_into().ok()?);
    let off = u64::from_le_bytes(b[5..13].try_into().ok()?);
    Some((id, off, &b[HEADER..]))
}

fn hex(b: &[u8]) -> String {
    b.iter().map(|x| format!("{x:02x}")).collect()
}

struct DownloadCtl {
    cancel: AtomicBool,
    acked: Mutex<u64>,
    cv: Condvar,
}

struct Upload {
    file: File,
    part: PathBuf,
    target: PathBuf,
    size: u64,
    written: u64,
    last_ack: u64,
    overwrite: bool,
}

pub struct Transfers {
    /// Datos y mensajes de las descargas, en orden (canal acotado: contrapresión).
    data: mpsc::Sender<Message>,
    /// Respuestas cortas (listados, acks, resultados).
    ctrl: mpsc::UnboundedSender<Message>,
    downloads: Mutex<HashMap<u32, Arc<DownloadCtl>>>,
    uploads: Mutex<HashMap<u32, Upload>>,
}

impl Transfers {
    pub fn new(data: mpsc::Sender<Message>, ctrl: mpsc::UnboundedSender<Message>) -> Arc<Self> {
        Arc::new(Transfers {
            data,
            ctrl,
            downloads: Mutex::default(),
            uploads: Mutex::default(),
        })
    }

    fn reply(&self, v: serde_json::Value) {
        let _ = self.ctrl.send(Message::text(v.to_string()));
    }

    fn error(&self, id: u32, msg: &str, code: Option<&str>) {
        let mut v = json!({"type": "fs_error", "id": id, "error": msg});
        if let Some(c) = code {
            v["code"] = json!(c);
        }
        self.reply(v);
    }

    // ---------- Listados ----------

    pub fn list(&self, req: u32, path: String) {
        let ctrl = self.ctrl.clone();
        std::thread::spawn(move || {
            let v = match files::list(&path) {
                Ok(entries) => {
                    json!({"type": "fs_list_result", "req": req, "path": path, "entries": entries})
                }
                Err(e) => {
                    json!({"type": "fs_list_result", "req": req, "path": path, "entries": [], "error": e})
                }
            };
            let _ = ctrl.send(Message::text(v.to_string()));
        });
    }

    // ---------- Descargas ----------

    pub fn download(self: &Arc<Self>, id: u32, path: String, offset: u64) {
        let ctl = Arc::new(DownloadCtl {
            cancel: AtomicBool::new(false),
            acked: Mutex::new(offset),
            cv: Condvar::new(),
        });
        if let Some(old) = self.downloads.lock().unwrap().insert(id, ctl.clone()) {
            // Reanudación del mismo id: se detiene el envío anterior.
            old.cancel.store(true, Ordering::SeqCst);
            old.cv.notify_all();
        }
        let me = self.clone();
        std::thread::spawn(move || {
            let res = me.run_download(id, &path, offset, &ctl);
            if let Err(e) = res
                && !ctl.cancel.load(Ordering::SeqCst)
            {
                logf!("descarga {id} falló: {e}");
                let v = json!({"type": "fs_error", "id": id, "error": e});
                let _ = me.data.blocking_send(Message::text(v.to_string()));
            }
            let mut d = me.downloads.lock().unwrap();
            if d.get(&id).is_some_and(|c| Arc::ptr_eq(c, &ctl)) {
                d.remove(&id);
            }
        });
    }

    fn run_download(
        &self,
        id: u32,
        path: &str,
        offset: u64,
        ctl: &Arc<DownloadCtl>,
    ) -> Result<(), String> {
        let p = files::check_abs_path(path)?;
        let md = std::fs::metadata(&p).map_err(|e| format!("no se puede leer: {e}"))?;
        let base = p
            .file_name()
            .map(|n| n.to_string_lossy().into_owned())
            .unwrap_or_else(|| "archivo".into());
        let send = |v: serde_json::Value| {
            self.data
                .blocking_send(Message::text(v.to_string()))
                .map_err(|_| "conexión cerrada".to_string())
        };
        let mut w = ChunkWriter::new(id, offset, ctl.clone(), self.data.clone());
        if md.is_dir() {
            if offset != 0 {
                return Err("una carpeta no se puede reanudar; vuelve a descargarla".into());
            }
            send(
                json!({"type": "fs_download_start", "id": id, "name": format!("{base}.zip"), "size": -1, "offset": 0, "zip": true}),
            )?;
            zip_dir(&p, &mut w).map_err(|e| e.to_string())?;
        } else {
            let mut f = File::open(&p).map_err(|e| format!("no se puede abrir: {e}"))?;
            let size = md.len();
            if offset > size {
                return Err("el archivo cambió de tamaño; vuelve a descargarlo".into());
            }
            // Para el hash del archivo completo se procesa también lo ya enviado.
            if offset > 0 {
                let mut prefix = (&mut f).take(offset);
                io::copy(&mut prefix, &mut HashOnly(&mut w.hasher)).map_err(|e| e.to_string())?;
            }
            f.seek(SeekFrom::Start(offset)).map_err(|e| e.to_string())?;
            send(
                json!({"type": "fs_download_start", "id": id, "name": base, "size": size, "offset": offset, "zip": false}),
            )?;
            io::copy(&mut f, &mut w).map_err(|e| e.to_string())?;
        }
        w.flush().map_err(|e| e.to_string())?;
        let sha = hex(&w.hasher.finalize_reset());
        send(json!({"type": "fs_download_done", "id": id, "sha256": sha}))?;
        logf!("descarga {id} completa ({} bytes)", w.offset);
        Ok(())
    }

    pub fn ack(&self, id: u32, offset: u64) {
        if let Some(ctl) = self.downloads.lock().unwrap().get(&id) {
            let mut a = ctl.acked.lock().unwrap();
            if offset > *a {
                *a = offset;
            }
            ctl.cv.notify_all();
        }
    }

    /// El técnico cerró el visor: se detienen las descargas (se reanudan a pedido).
    /// Las subidas parciales quedan en disco para reanudarse.
    pub fn pause_all(&self) {
        for ctl in self.downloads.lock().unwrap().drain().map(|(_, c)| c) {
            ctl.cancel.store(true, Ordering::SeqCst);
            ctl.cv.notify_all();
        }
        self.uploads.lock().unwrap().clear();
    }

    /// Cancelación explícita: en una subida se borra lo recibido.
    pub fn cancel(&self, id: u32) {
        if let Some(ctl) = self.downloads.lock().unwrap().remove(&id) {
            ctl.cancel.store(true, Ordering::SeqCst);
            ctl.cv.notify_all();
        }
        if let Some(u) = self.uploads.lock().unwrap().remove(&id) {
            drop(u.file);
            let _ = std::fs::remove_file(&u.part);
        }
    }

    // ---------- Subidas ----------

    pub fn upload_start(&self, id: u32, dir: &str, name: &str, size: u64, overwrite: bool) {
        match self.prepare_upload(dir, name, size, overwrite) {
            Ok(u) => {
                let offset = u.written;
                self.uploads.lock().unwrap().insert(id, u);
                self.reply(json!({"type": "fs_upload_ready", "id": id, "offset": offset}));
            }
            Err((msg, code)) => self.error(id, &msg, code),
        }
    }

    fn prepare_upload(
        &self,
        dir: &str,
        name: &str,
        size: u64,
        overwrite: bool,
    ) -> Result<Upload, (String, Option<&'static str>)> {
        let d = files::check_abs_path(dir).map_err(|e| (e, None))?;
        if !d.is_dir() {
            return Err(("la carpeta de destino no existe".into(), None));
        }
        if !files::valid_name(name) {
            return Err(("nombre de archivo no válido en Windows".into(), None));
        }
        let target = d.join(name);
        if target.exists() && !overwrite {
            return Err((format!("ya existe «{name}» en esa carpeta"), Some("exists")));
        }
        if target.is_dir() {
            return Err(("ya existe una carpeta con ese nombre".into(), None));
        }
        let part = d.join(format!("{name}.{size}.hqpart"));
        let mut have = std::fs::metadata(&part).map(|m| m.len()).unwrap_or(0);
        if have > size {
            have = 0;
        }
        if let Some(free) = files::free_space(&d)
            && free < size - have
        {
            return Err((
                "no hay espacio suficiente en el disco del equipo".into(),
                Some("no_space"),
            ));
        }
        let file = OpenOptions::new()
            .create(true)
            .write(true)
            .truncate(false)
            .open(&part)
            .map_err(|e| (format!("no se puede escribir en esa carpeta: {e}"), None))?;
        file.set_len(have).map_err(|e| (e.to_string(), None))?;
        let mut file = file;
        file.seek(SeekFrom::Start(have))
            .map_err(|e| (e.to_string(), None))?;
        Ok(Upload {
            file,
            part,
            target,
            size,
            written: have,
            last_ack: have,
            overwrite,
        })
    }

    pub fn upload_chunk(&self, id: u32, offset: u64, data: &[u8]) {
        let mut ups = self.uploads.lock().unwrap();
        let Some(u) = ups.get_mut(&id) else { return };
        let end = offset + data.len() as u64;
        if end <= u.written {
            return; // duplicado tras una reconexión
        }
        if offset != u.written || end > u.size {
            ups.remove(&id);
            drop(ups);
            self.error(
                id,
                "los datos llegaron fuera de orden; vuelve a intentarlo",
                None,
            );
            return;
        }
        if let Err(e) = u.file.write_all(data) {
            ups.remove(&id);
            drop(ups);
            self.error(id, &format!("error al escribir: {e}"), None);
            return;
        }
        u.written = end;
        if u.written - u.last_ack >= ACK_EVERY || u.written == u.size {
            u.last_ack = u.written;
            self.reply(json!({"type": "fs_ack", "id": id, "offset": u.written}));
        }
    }

    pub fn upload_done(&self, id: u32, sha256: String) {
        let Some(mut u) = self.uploads.lock().unwrap().remove(&id) else {
            self.error(id, "la subida no está en curso", None);
            return;
        };
        let ctrl = self.ctrl.clone();
        std::thread::spawn(move || {
            let result = (|| -> Result<PathBuf, String> {
                if u.written != u.size {
                    return Err(format!("faltan datos ({} de {} bytes)", u.written, u.size));
                }
                u.file.flush().map_err(|e| e.to_string())?;
                drop(u.file);
                let got = hash_file(&u.part).map_err(|e| e.to_string())?;
                if !got.eq_ignore_ascii_case(&sha256) {
                    let _ = std::fs::remove_file(&u.part);
                    return Err("el archivo llegó dañado (el SHA-256 no coincide)".into());
                }
                if u.overwrite && u.target.exists() {
                    std::fs::remove_file(&u.target)
                        .map_err(|e| format!("no se pudo reemplazar: {e}"))?;
                }
                std::fs::rename(&u.part, &u.target)
                    .map_err(|e| format!("no se pudo guardar: {e}"))?;
                Ok(u.target.clone())
            })();
            let v = match result {
                Ok(p) => {
                    logf!("subida {id} completa ({} bytes)", u.size);
                    json!({"type": "fs_upload_result", "id": id, "ok": true, "path": p.to_string_lossy()})
                }
                Err(e) => json!({"type": "fs_upload_result", "id": id, "ok": false, "error": e}),
            };
            let _ = ctrl.send(Message::text(v.to_string()));
        });
    }

    /// Fin de la sesión.
    pub fn shutdown(&self) {
        self.pause_all();
    }
}

fn hash_file(p: &Path) -> io::Result<String> {
    let mut f = File::open(p)?;
    let mut h = Sha256::new();
    io::copy(&mut f, &mut HashOnly(&mut h))?;
    Ok(hex(&h.finalize()))
}

/// Writer que solo alimenta un hash.
struct HashOnly<'a>(&'a mut Sha256);

impl Write for HashOnly<'_> {
    fn write(&mut self, b: &[u8]) -> io::Result<usize> {
        self.0.update(b);
        Ok(b.len())
    }
    fn flush(&mut self) -> io::Result<()> {
        Ok(())
    }
}

/// Parte lo que se escribe en bloques, respeta la ventana y calcula el SHA-256.
struct ChunkWriter {
    id: u32,
    offset: u64,
    buf: Vec<u8>,
    hasher: Sha256,
    ctl: Arc<DownloadCtl>,
    out: mpsc::Sender<Message>,
}

impl ChunkWriter {
    fn new(id: u32, offset: u64, ctl: Arc<DownloadCtl>, out: mpsc::Sender<Message>) -> Self {
        ChunkWriter {
            id,
            offset,
            buf: Vec::with_capacity(CHUNK),
            hasher: Sha256::new(),
            ctl,
            out,
        }
    }

    fn send_buf(&mut self) -> io::Result<()> {
        if self.buf.is_empty() {
            return Ok(());
        }
        // Control de flujo: no más de WINDOW bytes sin confirmar.
        {
            let mut acked = self.ctl.acked.lock().unwrap();
            while self.offset + self.buf.len() as u64 > *acked + WINDOW {
                if self.ctl.cancel.load(Ordering::SeqCst) {
                    return Err(io::Error::other("cancelada"));
                }
                let (g, t) = self.ctl.cv.wait_timeout(acked, ACK_TIMEOUT).unwrap();
                acked = g;
                if t.timed_out() && self.offset + self.buf.len() as u64 > *acked + WINDOW {
                    return Err(io::Error::other("el técnico dejó de responder"));
                }
            }
        }
        if self.ctl.cancel.load(Ordering::SeqCst) {
            return Err(io::Error::other("cancelada"));
        }
        self.hasher.update(&self.buf);
        let f = frame(self.id, self.offset, &self.buf);
        self.out
            .blocking_send(Message::binary(f))
            .map_err(|_| io::Error::other("conexión cerrada"))?;
        self.offset += self.buf.len() as u64;
        self.buf.clear();
        Ok(())
    }
}

impl Write for ChunkWriter {
    fn write(&mut self, b: &[u8]) -> io::Result<usize> {
        let n = b.len().min(CHUNK - self.buf.len());
        self.buf.extend_from_slice(&b[..n]);
        if self.buf.len() == CHUNK {
            self.send_buf()?;
        }
        Ok(n)
    }
    fn flush(&mut self) -> io::Result<()> {
        self.send_buf()
    }
}

/// Comprime una carpeta como .zip en streaming. Se omiten enlaces simbólicos y
/// uniones (evita ciclos) y los archivos que no se pueden leer.
fn zip_dir(root: &Path, w: &mut ChunkWriter) -> io::Result<()> {
    use zip::write::{SimpleFileOptions, ZipWriter};
    let mut zw = ZipWriter::new_stream(w);
    let mut stack = vec![(root.to_path_buf(), String::new())];
    while let Some((dir, rel)) = stack.pop() {
        let rd = match std::fs::read_dir(&dir) {
            Ok(rd) => rd,
            Err(e) => {
                logf!("zip: se omite una carpeta: {e}");
                continue;
            }
        };
        let mut items: Vec<_> = rd.flatten().collect();
        items.sort_by_key(|e| e.file_name());
        for item in items {
            let Ok(ft) = item.file_type() else { continue };
            if ft.is_symlink() {
                continue;
            }
            let name = item.file_name().to_string_lossy().into_owned();
            let rel_name = if rel.is_empty() {
                name
            } else {
                format!("{rel}/{name}")
            };
            if ft.is_dir() {
                zw.add_directory(format!("{rel_name}/"), SimpleFileOptions::default())
                    .map_err(io::Error::other)?;
                stack.push((item.path(), rel_name));
            } else {
                let Ok(mut f) = File::open(item.path()) else {
                    logf!("zip: se omite un archivo que no se puede abrir");
                    continue;
                };
                let big = f.metadata().map(|m| m.len() >= 0xFFFF_0000).unwrap_or(true);
                let opts = SimpleFileOptions::default()
                    .compression_method(zip::CompressionMethod::Deflated)
                    .large_file(big);
                zw.start_file(rel_name, opts).map_err(io::Error::other)?;
                io::copy(&mut f, &mut zw)?;
            }
        }
    }
    zw.finish().map_err(io::Error::other)?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn text(m: &Message) -> serde_json::Value {
        serde_json::from_str(m.to_text().unwrap()).unwrap()
    }

    struct Harness {
        t: Arc<Transfers>,
        data: mpsc::Receiver<Message>,
        ctrl: mpsc::UnboundedReceiver<Message>,
    }

    fn harness() -> Harness {
        let (dtx, drx) = mpsc::channel(64);
        let (ctx, crx) = mpsc::unbounded_channel();
        Harness {
            t: Transfers::new(dtx, ctx),
            data: drx,
            ctrl: crx,
        }
    }

    /// Recibe una descarga completa confirmando como lo haría la consola.
    fn receive(h: &mut Harness, id: u32) -> (serde_json::Value, Vec<u8>, String) {
        let start = text(&h.data.blocking_recv().unwrap());
        assert_eq!(start["type"], "fs_download_start", "{start}");
        let mut body = Vec::new();
        loop {
            let m = h.data.blocking_recv().unwrap();
            if m.is_binary() {
                let b = m.into_data();
                let (fid, off, data) = parse_frame(&b).unwrap();
                assert_eq!(fid, id);
                assert_eq!(off, start["offset"].as_u64().unwrap() + body.len() as u64);
                body.extend_from_slice(data);
                h.t.ack(id, off + data.len() as u64);
            } else {
                let v = text(&m);
                assert_eq!(v["type"], "fs_download_done", "{v}");
                return (start, body, v["sha256"].as_str().unwrap().to_string());
            }
        }
    }

    #[test]
    fn download_file_with_window_and_resume() {
        let d = tempfile::tempdir().unwrap();
        let content: Vec<u8> = (0..(9 * CHUNK + 123)).map(|i| (i % 251) as u8).collect();
        let p = d.path().join("grande.bin");
        std::fs::write(&p, &content).unwrap();
        let want = hex(&Sha256::digest(&content));

        let mut h = harness();
        h.t.download(1, p.to_string_lossy().into(), 0);
        let (start, body, sha) = receive(&mut h, 1);
        assert_eq!(start["size"], content.len() as u64);
        assert_eq!(body, content);
        assert_eq!(sha, want);

        // Reanudación: desde la mitad, el hash sigue siendo el del archivo completo.
        let half = 4 * CHUNK as u64 + 7;
        h.t.download(2, p.to_string_lossy().into(), half);
        let (start, body, sha) = receive(&mut h, 2);
        assert_eq!(start["offset"], half);
        assert_eq!(body, content[half as usize..]);
        assert_eq!(sha, want);
    }

    #[test]
    fn download_waits_for_acks() {
        let d = tempfile::tempdir().unwrap();
        let p = d.path().join("x.bin");
        std::fs::write(&p, vec![1u8; 8 * CHUNK * 4]).unwrap(); // 8 MiB
        let mut h = harness();
        h.t.download(5, p.to_string_lossy().into(), 0);
        let _start = h.data.blocking_recv().unwrap();
        // Sin confirmar, no deben llegar más de WINDOW bytes.
        let mut got = 0u64;
        loop {
            match h.data.try_recv() {
                Ok(m) => got += (m.into_data().len() - HEADER) as u64,
                Err(_) => {
                    std::thread::sleep(Duration::from_millis(300));
                    if h.data.is_empty() {
                        break;
                    }
                }
            }
        }
        assert!(got <= WINDOW, "se enviaron {got} bytes sin confirmar");
        assert!(got >= WINDOW - CHUNK as u64);
        h.t.cancel(5);
    }

    #[test]
    fn download_folder_as_zip() {
        let d = tempfile::tempdir().unwrap();
        let root = d.path().join("Proyecto");
        std::fs::create_dir_all(root.join("sub/vacia")).unwrap();
        std::fs::write(root.join("a.txt"), b"hola").unwrap();
        std::fs::write(root.join("sub/b.txt"), vec![7u8; 300_000]).unwrap();
        let mut h = harness();
        h.t.download(9, root.to_string_lossy().into(), 0);
        let (start, body, sha) = receive(&mut h, 9);
        assert_eq!(start["name"], "Proyecto.zip");
        assert_eq!(start["zip"], true);
        assert_eq!(sha, hex(&Sha256::digest(&body)));
        let mut z = zip::ZipArchive::new(std::io::Cursor::new(body)).unwrap();
        let mut names: Vec<String> = z.file_names().map(|n| n.unwrap().to_string()).collect();
        names.sort();
        assert_eq!(names, ["a.txt", "sub/", "sub/b.txt", "sub/vacia/"]);
        let mut s = String::new();
        z.by_name("a.txt").unwrap().read_to_string(&mut s).unwrap();
        assert_eq!(s, "hola");
        assert_eq!(z.by_name("sub/b.txt").unwrap().size(), 300_000);
    }

    #[test]
    fn download_errors() {
        let mut h = harness();
        h.t.download(1, "/no/existe/x".into(), 0);
        let v = text(&h.data.blocking_recv().unwrap());
        assert_eq!(v["type"], "fs_error");
        h.t.download(2, "relativa".into(), 0);
        assert_eq!(text(&h.data.blocking_recv().unwrap())["type"], "fs_error");
    }

    fn upload_all(h: &mut Harness, id: u32, data: &[u8], from: usize) {
        let mut off = from;
        while off < data.len() {
            let end = (off + CHUNK).min(data.len());
            h.t.upload_chunk(id, off as u64, &data[off..end]);
            off = end;
        }
    }

    fn next_ctrl(h: &mut Harness, ty: &str) -> serde_json::Value {
        loop {
            let v = text(&h.ctrl.blocking_recv().unwrap());
            if v["type"] == ty {
                return v;
            }
            assert!(v["type"] == "fs_ack", "inesperado: {v}");
        }
    }

    #[test]
    fn upload_with_resume_and_hash() {
        let d = tempfile::tempdir().unwrap();
        let dir = d.path().to_string_lossy().into_owned();
        let data: Vec<u8> = (0..(5 * CHUNK + 99)).map(|i| (i % 13) as u8).collect();
        let sha = hex(&Sha256::digest(&data));
        let mut h = harness();

        h.t.upload_start(1, &dir, "parche.exe", data.len() as u64, false);
        assert_eq!(next_ctrl(&mut h, "fs_upload_ready")["offset"], 0);
        // Se corta a la mitad (el técnico cerró el visor).
        upload_all(&mut h, 1, &data[..2 * CHUNK + 10], 0);
        h.t.pause_all();
        // Mismo archivo otra vez: continúa desde lo que hay en disco.
        h.t.upload_start(2, &dir, "parche.exe", data.len() as u64, false);
        let ready = next_ctrl(&mut h, "fs_upload_ready");
        let from = ready["offset"].as_u64().unwrap() as usize;
        assert_eq!(from, 2 * CHUNK + 10);
        upload_all(&mut h, 2, &data, from);
        h.t.upload_done(2, sha.clone());
        let r = next_ctrl(&mut h, "fs_upload_result");
        assert_eq!(r["ok"], true, "{r}");
        assert_eq!(std::fs::read(d.path().join("parche.exe")).unwrap(), data);
        assert!(
            !d.path()
                .join(format!("parche.exe.{}.hqpart", data.len()))
                .exists()
        );

        // Ya existe: sin overwrite, error "exists"; con overwrite, se reemplaza.
        h.t.upload_start(3, &dir, "parche.exe", 3, false);
        assert_eq!(next_ctrl(&mut h, "fs_error")["code"], "exists");
        h.t.upload_start(4, &dir, "parche.exe", 3, true);
        next_ctrl(&mut h, "fs_upload_ready");
        h.t.upload_chunk(4, 0, b"abc");
        h.t.upload_done(4, hex(&Sha256::digest(b"abc")));
        assert_eq!(next_ctrl(&mut h, "fs_upload_result")["ok"], true);
        assert_eq!(std::fs::read(d.path().join("parche.exe")).unwrap(), b"abc");
    }

    #[test]
    fn upload_rejects_bad_input_and_corruption() {
        let d = tempfile::tempdir().unwrap();
        let dir = d.path().to_string_lossy().into_owned();
        let mut h = harness();
        for (i, name) in ["../escape.txt", "CON", "a:b", ""].iter().enumerate() {
            h.t.upload_start(i as u32, &dir, name, 1, false);
            assert_eq!(next_ctrl(&mut h, "fs_error")["type"], "fs_error", "{name}");
        }
        h.t.upload_start(10, "/no/existe", "a.txt", 1, false);
        next_ctrl(&mut h, "fs_error");

        // Hash que no coincide: no queda ni el archivo ni la parte.
        h.t.upload_start(11, &dir, "dañado.bin", 4, false);
        next_ctrl(&mut h, "fs_upload_ready");
        h.t.upload_chunk(11, 0, b"1234");
        h.t.upload_done(11, "0".repeat(64));
        let r = next_ctrl(&mut h, "fs_upload_result");
        assert_eq!(r["ok"], false);
        assert!(!d.path().join("dañado.bin").exists());
        assert!(!d.path().join("dañado.bin.4.hqpart").exists());

        // Fuera de orden.
        h.t.upload_start(12, &dir, "orden.bin", 10, false);
        next_ctrl(&mut h, "fs_upload_ready");
        h.t.upload_chunk(12, 5, b"xxxxx");
        next_ctrl(&mut h, "fs_error");

        // Cancelar borra lo recibido.
        h.t.upload_start(13, &dir, "cancelada.bin", 10, false);
        next_ctrl(&mut h, "fs_upload_ready");
        h.t.upload_chunk(13, 0, b"12345");
        h.t.cancel(13);
        assert!(!d.path().join("cancelada.bin.10.hqpart").exists());
    }

    #[test]
    fn frames() {
        let f = frame(7, 1 << 40, b"hola");
        assert_eq!(parse_frame(&f), Some((7, 1 << 40, &b"hola"[..])));
        assert!(parse_frame(&f[..5]).is_none());
        assert!(parse_frame(&frame(1, 0, &vec![0; CHUNK + 1])).is_none());
    }
}
