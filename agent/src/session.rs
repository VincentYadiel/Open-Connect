//! Conexión con el servidor: handshake, WebSocket y máquina de estados del agente.
//! Es independiente del sistema operativo: lo específico de Windows está detrás de
//! `Platform`.

use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::time::Duration;

use futures_util::{SinkExt, StreamExt};
use serde::Deserialize;
use tokio::sync::{mpsc, watch};
use tokio_tungstenite::tungstenite::{Message, client::IntoClientRequest, http::HeaderValue};

use crate::logf;
use crate::overlay::Payload;
use crate::protocol::{self, Action, AgentMsg, ServerMsg};
use crate::transfers::{self, Transfers};

/// Último cuadro JPEG disponible (gana el último: el canal `watch` guarda uno solo).
pub type FrameTx = watch::Sender<Arc<Vec<u8>>>;

/// Avisos de la captura a la sesión.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum CaptureEvent {
    /// Cambió el tamaño de lo que se muestra (otra pantalla, otra resolución).
    Size(u32, u32),
    /// Cambió la lista de pantallas (se enchufó o desenchufó un monitor).
    Screens,
}

/// Lo que depende del sistema operativo.
pub trait Platform: Send + Sync + 'static {
    fn hostname(&self) -> String;
    fn username(&self) -> String;
    /// Muestra la ventana de permiso y bloquea hasta que el usuario elija.
    fn ask_consent(&self) -> bool;
    /// Arranca la captura en su propio hilo y devuelve el tamaño de lo que muestra
    /// (la pantalla principal). Los cambios llegan por `events`.
    fn start_capture(
        &self,
        tx: FrameTx,
        stop: Arc<AtomicBool>,
        events: mpsc::UnboundedSender<CaptureEvent>,
    ) -> (u32, u32);
    /// Pantallas del equipo y cuál se muestra (después de `start_capture`).
    fn screens(&self) -> Option<crate::screens::Screens> {
        None
    }
    /// Elige qué pantalla mostrar (-1 = todas). False si no existe.
    fn select_screen(&self, _index: i32) -> bool {
        false
    }
    fn inject(&self, action: &Action);
    /// Suelta teclas y botones que hayan quedado apretados.
    fn release_all(&self);
    /// Muestra la barra de "sesión activa". Al pulsar "Cortar", envía por `cut`.
    fn show_bar(&self, cut: mpsc::UnboundedSender<()>);
    /// Hay (o no) un técnico mirando; `operator` es su nombre.
    fn set_console(&self, _present: bool, _operator: Option<String>) {}
    fn hide_bar(&self);
    /// Acceso desatendido: ícono discreto junto al reloj mientras hay técnico.
    fn show_indicator(&self, _operator: Option<String>) {}
    fn hide_indicator(&self) {}
    /// Mensaje informativo bloqueante.
    fn notify(&self, msg: &str);
    /// Portapapeles: vigila en su propio hilo y manda por `tx` cada texto nuevo que
    /// copie el usuario (no lo que había antes ni lo que puso `clipboard_set`), hasta `stop`.
    fn clipboard_watch(&self, _tx: mpsc::UnboundedSender<String>, _stop: Arc<AtomicBool>) {}
    /// Pone en el portapapeles el texto que pegó el técnico.
    fn clipboard_set(&self, _text: &str) {}
}

/// Sesión con código (el usuario da permiso cada vez y ve la barra) o acceso
/// desatendido (el permiso se dio al instalar; solo se muestra un ícono).
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Mode {
    Attended,
    Unattended { operator: Option<String> },
}

/// Cómo terminó la sesión.
#[derive(Debug, PartialEq, Eq)]
pub enum Outcome {
    /// El servidor la terminó (operador, rechazo del permiso, etc.).
    Ended(String),
    /// El usuario pulsó "Cortar".
    UserCut,
    Disconnected,
}

#[derive(Debug, Deserialize)]
struct HandshakeResp {
    session_id: String,
    ws_url: String,
    ws_token: String,
}

pub fn host_of(url: &str) -> Option<&str> {
    let rest = url.split_once("://")?.1;
    Some(rest.split('/').next().unwrap_or(rest))
}

/// Mensaje para el cliente cuando no se pudo hablar con el servidor. Si el certificado
/// "todavía no vale" o "venció", casi siempre es la fecha del equipo (por ejemplo, una
/// VM restaurada de un snapshot viejo): se dice eso en vez de culpar a Internet.
pub(crate) fn connect_error(e: &ureq::Error) -> String {
    let raw = e.to_string();
    let low = raw.to_lowercase();
    crate::logf!("conexión con el servidor: {raw}");
    if low.contains("not valid yet") || low.contains("expired") {
        return tr!(
            "No se pudo conectar de forma segura con el servidor de soporte: la fecha y \
             hora de este equipo no son correctas. Corrígelas (Configuración › Hora e \
             idioma › Ajustar la hora automáticamente) y vuelve a abrir el programa.",
            "Could not connect securely to the support server: this computer's date and \
             time are wrong. Fix them (Settings › Time & language › Set time \
             automatically) and open the program again."
        )
        .into();
    }
    tr!(
        "No se pudo conectar con el servidor de soporte. Revisa tu conexión a Internet.",
        "Could not connect to the support server. Check your Internet connection."
    )
    .into()
}

fn handshake(p: &Payload, hostname: &str, username: &str) -> Result<HandshakeResp, String> {
    let url = format!("{}/api/agent/handshake", p.server.trim_end_matches('/'));
    let agent = ureq::AgentBuilder::new()
        .timeout(Duration::from_secs(20))
        .redirects(0)
        .build();
    #[cfg_attr(not(target_os = "macos"), allow(unused_mut))]
    let mut body = serde_json::json!({
        "ticket": p.ticket(), "hostname": hostname, "username": username,
    });
    #[cfg(target_os = "macos")]
    {
        body["platform"] = "macos".into();
    }
    let resp = agent.post(&url).send_json(body);
    let hs: HandshakeResp = match resp {
        Ok(r) => r
            .into_json()
            .map_err(|_| "respuesta inválida del servidor".to_string())?,
        Err(ureq::Error::Status(401, _)) => {
            return Err(tr!(
                "Este programa ya se usó o venció. Pídele al técnico un código nuevo y vuelve a descargarlo.",
                "This program was already used or has expired. Ask the technician for a new code and download it again."
            )
            .into());
        }
        Err(ureq::Error::Status(code, _)) => {
            return Err(tr!(
                format!("El servidor respondió con el error {code}."),
                format!("The server answered with error {code}.")
            ));
        }
        Err(e) => return Err(connect_error(&e)),
    };
    // El WebSocket tiene que ir al mismo servidor y con TLS.
    let wss_ok = hs.ws_url.starts_with("wss://")
        || (cfg!(debug_assertions) && hs.ws_url.starts_with("ws://"));
    if !wss_ok || host_of(&hs.ws_url) != host_of(&p.server) || hs.ws_token.is_empty() {
        return Err("respuesta del servidor no confiable".into());
    }
    Ok(hs)
}

/// Ejecuta una sesión completa con código: handshake y después el WebSocket.
/// `mode` es Unattended si el programa ya quedó instalado (el permiso se dio al
/// instalar) y Attended si no (pide permiso con la ventana).
pub async fn run<P: Platform>(
    platform: Arc<P>,
    payload: Payload,
    mode: Mode,
) -> Result<Outcome, String> {
    let (hostname, username) = (platform.hostname(), platform.username());
    let hs = {
        let p = payload.clone();
        tokio::task::spawn_blocking(move || handshake(&p, &hostname, &username))
            .await
            .map_err(|e| e.to_string())??
    };
    logf!("handshake ok, sesión {}", hs.session_id);
    run_ws(platform, &hs.ws_url, &hs.ws_token, mode).await
}

/// Conecta el WebSocket del agente con un token de un solo uso y atiende la sesión.
pub async fn run_ws<P: Platform>(
    platform: Arc<P>,
    ws_url: &str,
    ws_token: &str,
    mode: Mode,
) -> Result<Outcome, String> {
    let unattended = matches!(mode, Mode::Unattended { .. });
    let mut req = ws_url.into_client_request().map_err(|e| e.to_string())?;
    let auth = HeaderValue::from_str(&format!("Bearer {ws_token}")).map_err(|e| e.to_string())?;
    req.headers_mut().insert("Authorization", auth);
    let (ws, _) = tokio_tungstenite::connect_async(req).await.map_err(|_| {
        tr!(
            "No se pudo abrir la conexión de soporte.",
            "Could not open the support connection."
        )
        .to_string()
    })?;
    logf!("websocket conectado");
    let (mut sink, mut stream) = ws.split();

    let (frame_tx, mut frame_rx) = watch::channel(Arc::new(Vec::new()));
    let (consent_tx, mut consent_rx) = mpsc::unbounded_channel::<bool>();
    let (cut_tx, mut cut_rx) = mpsc::unbounded_channel::<()>();
    let stop = Arc::new(AtomicBool::new(false));
    let mut asked = false;
    let mut consented = false;
    // Archivos: los datos de descargas van por un canal acotado (contrapresión hacia
    // el hilo que lee el disco); las respuestas cortas, por otro sin límite.
    let (fdata_tx, mut fdata_rx) = mpsc::channel::<Message>(16);
    let (fctrl_tx, mut fctrl_rx) = mpsc::unbounded_channel::<Message>();
    let files = Transfers::new(fdata_tx, fctrl_tx);
    // Portapapeles: lo que copia el usuario solo sale si la consola lo pidió
    // (clipboard_sync) y sigue conectada.
    let (clip_tx, mut clip_rx) = mpsc::unbounded_channel::<String>();
    let (cap_tx, mut cap_rx) = mpsc::unbounded_channel::<CaptureEvent>();
    let mut clip_on = false;
    let mut console_here = false;

    let outcome = loop {
        tokio::select! {
            msg = stream.next() => {
                let msg = match msg {
                    Some(Ok(m)) => m,
                    Some(Err(e)) => { logf!("error de lectura: {e}"); break Outcome::Disconnected; }
                    None => break Outcome::Disconnected,
                };
                let text = match msg {
                    Message::Text(t) => t,
                    Message::Close(_) => break Outcome::Disconnected,
                    Message::Binary(b) => {
                        // Bloques de subidas. Sin consentimiento local, nada se escribe.
                        if consented
                            && let Some((id, off, data)) = transfers::parse_frame(&b) {
                                files.upload_chunk(id, off, data);
                            }
                        continue;
                    }
                    _ => continue, // ping/pong los maneja tungstenite
                };
                let parsed: ServerMsg = match serde_json::from_str(text.as_str()) {
                    Ok(m) => m,
                    Err(_) => { logf!("mensaje desconocido ignorado"); continue; }
                };
                match parsed {
                    ServerMsg::State { state, console, operator, .. } => {
                        logf!("estado {state}, consola {console:?}");
                        if state == "agent_connected" && !asked {
                            asked = true;
                            if unattended {
                                // El permiso se dio al instalar: no hay ventana.
                                let _ = consent_tx.send(true);
                            } else {
                                let (pl, tx) = (platform.clone(), consent_tx.clone());
                                // La ventana bloquea; puede quedar abierta indefinidamente.
                                tokio::task::spawn_blocking(move || { let _ = tx.send(pl.ask_consent()); });
                            }
                        }
                        if let Some(c) = console {
                            let name = operator.map(|o| crate::protocol::clean_name(&o)).filter(|o| !o.is_empty());
                            platform.set_console(c, name);
                            console_here = c;
                            if c && consented
                                && let Some(m) = screens_msg(&*platform)
                                && sink.send(Message::text(m)).await.is_err() {
                                break Outcome::Disconnected;
                            }
                            if !c {
                                files.pause_all();
                                // Una consola nueva tiene que volver a pedirlo.
                                clip_on = false;
                            }
                        }
                    }
                    ServerMsg::Input(input) => {
                        // Sin consentimiento local, ninguna entrada se aplica.
                        if consented {
                            match input.action() {
                                Some(a) => platform.inject(&a),
                                None => logf!("entrada inválida ignorada"),
                            }
                        }
                    }
                    ServerMsg::Ended { reason } => break Outcome::Ended(reason),
                    ServerMsg::Clipboard { text } => {
                        if consented {
                            platform.clipboard_set(&text);
                        }
                    }
                    ServerMsg::SelectScreen { index } => {
                        if consented {
                            if platform.select_screen(index) {
                                logf!("pantalla: {}", if index < 0 { "todas".to_string() } else { (index + 1).to_string() });
                                if let Some(m) = screens_msg(&*platform)
                                    && sink.send(Message::text(m)).await.is_err() {
                                    break Outcome::Disconnected;
                                }
                            } else {
                                logf!("pantalla {index} no existe: ignorado");
                            }
                        }
                    }
                    ServerMsg::ClipboardSync { enabled } => {
                        logf!("portapapeles: sincronización {}", if enabled { "encendida" } else { "apagada" });
                        clip_on = enabled;
                    }
                    // Archivos: solo con consentimiento local.
                    _ if !consented => logf!("archivos antes del consentimiento: ignorado"),
                    ServerMsg::FsList { req, path } => files.list(req, path),
                    ServerMsg::FsDownload { id, path, offset } => files.download(id, path, offset),
                    ServerMsg::FsUpload { id, dir, name, size, overwrite } => files.upload_start(id, &dir, &name, size, overwrite),
                    ServerMsg::FsUploadDone { id, sha256 } => files.upload_done(id, sha256),
                    ServerMsg::FsCancel { id } => files.cancel(id),
                    ServerMsg::FsAck { id, offset } => files.ack(id, offset),
                }
            }
            Some(granted) = consent_rx.recv() => {
                logf!("consentimiento: {granted}");
                let msg = AgentMsg::Consent { granted }.to_json();
                if sink.send(Message::text(msg)).await.is_err() { break Outcome::Disconnected; }
                if granted {
                    consented = true;
                    let (w, h) = platform.start_capture(frame_tx.clone(), stop.clone(), cap_tx.clone());
                    platform.clipboard_watch(clip_tx.clone(), stop.clone());
                    let scr = AgentMsg::Screen { width: w, height: h }.to_json();
                    if sink.send(Message::text(scr)).await.is_err() { break Outcome::Disconnected; }
                    if let Some(m) = screens_msg(&*platform)
                        && sink.send(Message::text(m)).await.is_err() {
                        break Outcome::Disconnected;
                    }
                    match &mode {
                        Mode::Attended => platform.show_bar(cut_tx.clone()),
                        Mode::Unattended { operator } => platform.show_indicator(operator.clone()),
                    }
                }
                // Si se rechaza, el servidor termina la sesión y llega `ended`.
            }
            Some(ev) = cap_rx.recv() => {
                let m = match ev {
                    CaptureEvent::Size(width, height) => Some(AgentMsg::Screen { width, height }.to_json()),
                    CaptureEvent::Screens => screens_msg(&*platform),
                };
                if consented && let Some(m) = m && sink.send(Message::text(m)).await.is_err() {
                    break Outcome::Disconnected;
                }
            }
            Some(text) = clip_rx.recv() => {
                if !(consented && clip_on && console_here) {
                    continue;
                }
                match protocol::clipboard_msg(&text) {
                    Some(json) => {
                        logf!("portapapeles: enviado al técnico ({} bytes)", text.len());
                        if sink.send(Message::text(json)).await.is_err() { break Outcome::Disconnected; }
                    }
                    None => logf!("portapapeles: texto de {} bytes no enviado (vacío, con NUL o demasiado largo)", text.len()),
                }
            }
            Some(m) = fctrl_rx.recv() => {
                if sink.send(m).await.is_err() { break Outcome::Disconnected; }
            }
            Some(m) = fdata_rx.recv() => {
                if sink.send(m).await.is_err() { break Outcome::Disconnected; }
            }
            Ok(()) = frame_rx.changed() => {
                let jpeg = frame_rx.borrow_and_update().clone();
                if consented && !jpeg.is_empty() {
                    // Canal de video: 0x01 + JPEG.
                    let mut b = Vec::with_capacity(jpeg.len() + 1);
                    b.push(0x01);
                    b.extend_from_slice(&jpeg);
                    if sink.send(Message::binary(b)).await.is_err() {
                        break Outcome::Disconnected;
                    }
                }
            }
            Some(()) = cut_rx.recv() => {
                let msg = AgentMsg::End { reason: "user" }.to_json();
                let _ = sink.send(Message::text(msg)).await;
                break Outcome::UserCut;
            }
        }
    };

    stop.store(true, Ordering::SeqCst);
    files.shutdown();
    platform.release_all();
    if unattended {
        platform.hide_indicator();
    } else {
        platform.hide_bar();
    }
    let _ = tokio::time::timeout(Duration::from_secs(2), sink.close()).await;
    logf!("fin: {outcome:?}");
    Ok(outcome)
}

/// Lista de pantallas para la consola (solo si hay alguna).
fn screens_msg<P: Platform>(platform: &P) -> Option<String> {
    let s = platform.screens()?;
    if s.list.is_empty() {
        return None;
    }
    Some(
        AgentMsg::Screens {
            screens: &s.list,
            selected: s.selected,
        }
        .to_json(),
    )
}

/// Texto para el usuario según cómo terminó.
pub fn outcome_message(o: &Outcome) -> String {
    match o {
        Outcome::Ended(r) if r == "consent_denied" => {
            "Rechazaste el acceso. El técnico no vio tu pantalla.".into()
        }
        Outcome::Ended(r) if r == "operator" => "El técnico terminó la sesión de soporte.".into(),
        Outcome::Ended(_) => "La sesión de soporte terminó.".into(),
        Outcome::UserCut => "Cortaste la sesión de soporte.".into(),
        Outcome::Disconnected => "Se perdió la conexión con el técnico. La sesión terminó.".into(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn host_extraction() {
        assert_eq!(host_of("wss://ayuda.x.net/ws/agent"), Some("ayuda.x.net"));
        assert_eq!(host_of("https://ayuda.x.net"), Some("ayuda.x.net"));
        assert_eq!(host_of("sin-esquema"), None);
    }

    #[test]
    fn messages() {
        assert!(outcome_message(&Outcome::Ended("consent_denied".into())).contains("Rechazaste"));
        assert!(outcome_message(&Outcome::UserCut).contains("Cortaste"));
    }
}
