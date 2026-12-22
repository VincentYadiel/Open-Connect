//! Terminal remota: el servicio abre PowerShell o CMD (como SYSTEM, sin ventana) con
//! tuberías y lo une a un WebSocket propio con el servidor:
//!
//! - servidor → equipo: `{"type":"input","data"}` (se escribe en la entrada del shell) e
//!   `{"type":"interrupt"}` (se cierra el shell con todo lo que lanzó y se abre otro);
//! - equipo → servidor: `{"type":"output","data"}`, `{"type":"prompt","cwd"}` cuando
//!   terminó un comando, `{"type":"exit","code"}` y `{"type":"error","message"}`.
//!
//! Para saber cuándo terminó un comando, después de cada entrada se escribe un comando
//! que imprime una marca (`\x1eOC <carpeta>`); la marca no se muestra, se manda como
//! `prompt`.

use std::io::{Read, Write};
use std::sync::Arc;

use futures_util::{SinkExt, StreamExt};
use serde::Deserialize;
use tokio::sync::mpsc;
use tokio_tungstenite::tungstenite::{Message, client::IntoClientRequest, http::HeaderValue};

use crate::device::{ServiceHost, valid_uuid};
use crate::logf;
use crate::session::host_of;

/// Comienzo de la marca de fin de comando.
pub const MARK: u8 = 0x1e;
const MARK_PREFIX: &str = "OC ";
/// Tamaño máximo de un mensaje de salida (el servidor acepta hasta 256 KiB).
const CHUNK: usize = 32 * 1024;
const MAX_INPUT: usize = 16 * 1024;

/// Orden «terminal» del servidor (ver app.TerminalMsg en Go).
#[derive(Debug, Clone, Deserialize)]
pub struct TerminalMsg {
    pub id: String,
    pub ws_url: String,
    pub ws_token: String,
    pub shell: String,
    #[serde(default)]
    pub operator: String,
}

/// Valida la orden: el WebSocket tiene que ir al mismo servidor y con TLS.
pub fn validate(server: &str, m: &TerminalMsg) -> Result<(), &'static str> {
    let wss_ok = m.ws_url.starts_with("wss://") || (cfg!(debug_assertions) && m.ws_url.starts_with("ws://"));
    if !wss_ok || host_of(&m.ws_url) != host_of(server) || !m.ws_url.ends_with("/ws/device/terminal") {
        return Err("ws_url ajena");
    }
    if !valid_uuid(&m.id) || m.ws_token.len() != 43 {
        return Err("orden mal formada");
    }
    if m.shell != "powershell" && m.shell != "cmd" {
        return Err("terminal desconocida");
    }
    Ok(())
}

/// Un shell en marcha, como lo da la plataforma.
pub struct Shell {
    pub child: std::process::Child,
    /// Salida y errores juntos (una sola tubería: llegan en el orden en que se escriben).
    pub output: std::io::PipeReader,
    /// Al soltarlo se cierra el shell con todo lo que lanzó (en Windows, el job).
    pub guard: Box<dyn Send>,
    /// Lo que se escribe al empezar (codificación UTF-8, etc.).
    pub init: String,
    /// Comando que imprime la marca con la carpeta actual.
    pub mark_cmd: String,
}

/// Lo que se manda a la consola, en orden.
#[derive(Debug, PartialEq, Eq)]
pub enum Event {
    Output(String),
    Prompt(String),
}

/// Separa la salida del shell en texto y marcas de fin de comando. Guarda lo que
/// queda a medias (una marca sin su fin de línea o un carácter UTF-8 partido).
#[derive(Default)]
pub struct Decoder {
    pending: Vec<u8>,
}

impl Decoder {
    pub fn push(&mut self, data: &[u8]) -> Vec<Event> {
        self.pending.extend_from_slice(data);
        let mut out = Vec::new();
        loop {
            match self.pending.iter().position(|&b| b == MARK) {
                Some(i) => {
                    if i > 0 {
                        let text: Vec<u8> = self.pending.drain(..i).collect();
                        push_text(&mut out, &String::from_utf8_lossy(&text));
                    }
                    let Some(nl) = self.pending.iter().position(|&b| b == b'\n') else {
                        // Marca a medias: se espera el resto (salvo que sea enorme).
                        if self.pending.len() > 4096 {
                            let text: Vec<u8> = std::mem::take(&mut self.pending);
                            push_text(&mut out, &String::from_utf8_lossy(&text));
                        }
                        break;
                    };
                    let line: Vec<u8> = self.pending.drain(..=nl).collect();
                    let line = String::from_utf8_lossy(&line[1..]);
                    let line = line.trim_end_matches(['\r', '\n']);
                    match line.strip_prefix(MARK_PREFIX) {
                        Some(cwd) => out.push(Event::Prompt(cwd.trim().to_string())),
                        None => push_text(&mut out, line),
                    }
                }
                None => {
                    // Todo es texto, salvo un carácter UTF-8 que haya quedado partido al final.
                    let keep = incomplete_utf8_tail(&self.pending);
                    let n = self.pending.len() - keep;
                    if n > 0 {
                        let text: Vec<u8> = self.pending.drain(..n).collect();
                        push_text(&mut out, &String::from_utf8_lossy(&text));
                    }
                    break;
                }
            }
        }
        out
    }
}

/// Cuántos bytes del final son el comienzo de un carácter UTF-8 que todavía no llegó.
fn incomplete_utf8_tail(b: &[u8]) -> usize {
    for back in 1..=3.min(b.len()) {
        let c = b[b.len() - back];
        if c & 0xC0 == 0x80 {
            continue; // byte de continuación: seguir buscando el inicio
        }
        let need = if c & 0xE0 == 0xC0 {
            2
        } else if c & 0xF0 == 0xE0 {
            3
        } else if c & 0xF8 == 0xF0 {
            4
        } else {
            1
        };
        return if need > back { back } else { 0 };
    }
    0
}

/// Agrega texto en trozos de hasta CHUNK bytes (sin partir caracteres).
fn push_text(out: &mut Vec<Event>, s: &str) {
    let mut rest = s;
    while !rest.is_empty() {
        let mut n = rest.len().min(CHUNK);
        while !rest.is_char_boundary(n) {
            n -= 1;
        }
        out.push(Event::Output(rest[..n].to_string()));
        rest = &rest[n..];
    }
}

fn event_json(e: &Event) -> String {
    match e {
        Event::Output(s) => serde_json::json!({"type": "output", "data": s}),
        Event::Prompt(c) => serde_json::json!({"type": "prompt", "cwd": crate::processes::clip(c, 1024)}),
    }
    .to_string()
}

#[derive(Deserialize)]
#[serde(tag = "type", rename_all = "snake_case")]
enum ServerMsg {
    Input { data: String },
    Interrupt,
}

/// Lo que llega de los hilos del shell. `round` distingue el shell actual de uno que se
/// cerró con «interrumpir».
enum FromShell {
    Event(u64, Event),
    Eof(u64),
}

/// Un shell abierto: su entrada (por un hilo) y su guardia.
struct Running {
    round: u64,
    stdin: std::sync::mpsc::Sender<String>,
    child: Arc<std::sync::Mutex<std::process::Child>>,
    guard: Option<Box<dyn Send>>,
    mark_cmd: String,
}

impl Running {
    fn kill(&mut self) {
        self.guard.take();
        let _ = self.child.lock().map(|mut c| c.kill());
    }
}

fn start(host: &Arc<dyn ServiceHost>, kind: &str, round: u64, tx: &mpsc::Sender<FromShell>) -> Result<Running, String> {
    let mut sh = host.spawn_shell(kind)?;
    let mut stdin = sh.child.stdin.take().ok_or("sin entrada")?;
    let (in_tx, in_rx) = std::sync::mpsc::channel::<String>();
    std::thread::spawn(move || {
        while let Ok(s) = in_rx.recv() {
            if stdin.write_all(s.as_bytes()).and_then(|_| stdin.flush()).is_err() {
                break;
            }
        }
    });
    spawn_reader(sh.output, round, tx.clone());
    let r = Running {
        round,
        stdin: in_tx,
        child: Arc::new(std::sync::Mutex::new(sh.child)),
        guard: Some(sh.guard),
        mark_cmd: sh.mark_cmd,
    };
    // Preparación y la primera marca: la consola recibe la carpeta inicial.
    let _ = r.stdin.send(format!("{}{}\n", sh.init, r.mark_cmd));
    Ok(r)
}

fn spawn_reader<R: Read + Send + 'static>(mut r: R, round: u64, tx: mpsc::Sender<FromShell>) {
    std::thread::spawn(move || {
        let mut dec = Decoder::default();
        let mut buf = vec![0u8; 16 * 1024];
        loop {
            match r.read(&mut buf) {
                Ok(0) | Err(_) => break,
                Ok(n) => {
                    for e in dec.push(&buf[..n]) {
                        if tx.blocking_send(FromShell::Event(round, e)).is_err() {
                            return;
                        }
                    }
                }
            }
        }
        let _ = tx.blocking_send(FromShell::Eof(round));
    });
}

/// Abre la terminal pedida y la atiende hasta que se cierre. No devuelve errores: los
/// anota y, si puede, se los manda a la consola.
pub async fn run(server: String, m: TerminalMsg, host: Arc<dyn ServiceHost>) {
    if let Err(e) = validate(&server, &m) {
        logf!("terminal: orden rechazada: {e}");
        return;
    }
    let mut req = match m.ws_url.as_str().into_client_request() {
        Ok(r) => r,
        Err(e) => return logf!("terminal: {e}"),
    };
    match HeaderValue::from_str(&format!("Bearer {}", m.ws_token)) {
        Ok(h) => {
            req.headers_mut().insert("Authorization", h);
        }
        Err(e) => return logf!("terminal: {e}"),
    }
    let ws = match tokio::time::timeout(std::time::Duration::from_secs(20), tokio_tungstenite::connect_async(req)).await
    {
        Ok(Ok((ws, _))) => ws,
        _ => return logf!("terminal: no se pudo conectar"),
    };
    logf!("terminal {} abierta ({}, técnico {})", m.id, m.shell, crate::protocol::clean_name(&m.operator));
    let (mut sink, mut stream) = ws.split();
    let (tx, mut rx) = mpsc::channel::<FromShell>(64);
    let mut round = 1;
    let mut sh = match start(&host, &m.shell, round, &tx) {
        Ok(s) => s,
        Err(e) => {
            logf!("terminal: no se pudo abrir {}: {e}", m.shell);
            let msg = serde_json::json!({"type": "error", "message": crate::processes::clip(&e, 400)});
            let _ = sink.send(Message::text(msg.to_string())).await;
            let _ = sink.close().await;
            return;
        }
    };
    loop {
        tokio::select! {
            from = rx.recv() => {
                let Some(from) = from else { break };
                match from {
                    FromShell::Event(g, e) if g == sh.round => {
                        if sink.send(Message::text(event_json(&e))).await.is_err() {
                            break;
                        }
                    }
                    FromShell::Eof(g) if g == sh.round => {
                        // El shell terminó (por ejemplo, el técnico escribió «exit»).
                        let child = sh.child.clone();
                        let code = tokio::task::spawn_blocking(move || {
                            child.lock().ok().and_then(|mut c| c.wait().ok()).and_then(|s| s.code()).unwrap_or(-1)
                        })
                        .await
                        .unwrap_or(-1);
                        let _ = sink.send(Message::text(serde_json::json!({"type": "exit", "code": code}).to_string())).await;
                        break;
                    }
                    _ => {} // de un shell anterior
                }
            }
            msg = stream.next() => {
                let text = match msg {
                    Some(Ok(Message::Text(t))) => t,
                    Some(Ok(Message::Close(_))) | None | Some(Err(_)) => break,
                    Some(Ok(_)) => continue,
                };
                match serde_json::from_str::<ServerMsg>(text.as_str()) {
                    Ok(ServerMsg::Input { data }) if data.len() <= MAX_INPUT => {
                        // Una línea o un bloque; después, la marca de fin.
                        let data = data.replace("\r\n", "\n");
                        let _ = sh.stdin.send(format!("{data}\n{}\n", sh.mark_cmd));
                    }
                    Ok(ServerMsg::Interrupt) => {
                        // Con tuberías no hay Ctrl+C: se cierra el shell con todo lo que
                        // lanzó y se abre otro.
                        sh.kill();
                        round += 1;
                        let note = Event::Output(
                            tr!(
                                "^C\r\n(se detuvo lo que corría: terminal nueva)\r\n",
                                "^C\r\n(what was running was stopped: new terminal)\r\n"
                            )
                            .into(),
                        );
                        if sink.send(Message::text(event_json(&note))).await.is_err() {
                            break;
                        }
                        match start(&host, &m.shell, round, &tx) {
                            Ok(s) => sh = s,
                            Err(e) => {
                                let msg = serde_json::json!({"type": "error", "message": crate::processes::clip(&e, 400)});
                                let _ = sink.send(Message::text(msg.to_string())).await;
                                break;
                            }
                        }
                    }
                    _ => {
                        logf!("terminal: mensaje inválido");
                        break;
                    }
                }
            }
        }
    }
    sh.kill();
    let _ = sink.close().await;
    logf!("terminal {} cerrada", m.id);
}

#[cfg(test)]
mod tests {
    use super::*;

    fn out(s: &str) -> Event {
        Event::Output(s.into())
    }

    #[test]
    fn decoder_splits_output_and_marks() {
        let mut d = Decoder::default();
        assert_eq!(d.push(b"hola\r\n\x1eOC C:\\Win"), vec![out("hola\r\n")]);
        assert_eq!(d.push(b"dows\r\nchau"), vec![Event::Prompt("C:\\Windows".into()), out("chau")]);
        // Un carácter partido entre dos lecturas.
        let n = "ñ".as_bytes();
        assert_eq!(d.push(&n[..1]), vec![]);
        assert_eq!(d.push(&n[1..]), vec![out("ñ")]);
        // Una línea que empieza con la marca pero no es nuestra: se muestra.
        assert_eq!(d.push(b"\x1eotra cosa\n"), vec![out("otra cosa")]);
    }

    #[test]
    fn utf8_tail() {
        assert_eq!(incomplete_utf8_tail(b"abc"), 0);
        assert_eq!(incomplete_utf8_tail(&"añ".as_bytes()[..2]), 1);
        assert_eq!(incomplete_utf8_tail("añ".as_bytes()), 0);
        assert_eq!(incomplete_utf8_tail(&"€".as_bytes()[..2]), 2);
    }

    #[test]
    fn chunks() {
        let mut v = Vec::new();
        push_text(&mut v, &"é".repeat(CHUNK));
        assert!(v.len() >= 2);
        assert!(v.iter().all(|e| matches!(e, Event::Output(s) if s.len() <= CHUNK)));
    }

    #[test]
    fn validation() {
        let mut m = TerminalMsg {
            id: "0f8fad5b-d9cb-469f-a165-70867728950e".into(),
            ws_url: "wss://ayuda.ejemplo.com/ws/device/terminal".into(),
            ws_token: "a".repeat(43),
            shell: "powershell".into(),
            operator: String::new(),
        };
        assert!(validate("https://ayuda.ejemplo.com", &m).is_ok());
        assert!(validate("https://otro.ejemplo.com", &m).is_err());
        m.shell = "bash".into();
        assert!(validate("https://ayuda.ejemplo.com", &m).is_err());
        m.shell = "cmd".into();
        m.ws_url = "wss://ayuda.ejemplo.com/ws/agent".into();
        assert!(validate("https://ayuda.ejemplo.com", &m).is_err());
    }
}
