//! Acceso desatendido, parte independiente del sistema operativo:
//!
//! - identidad del equipo (clave Ed25519) y su archivo de configuración;
//! - inscripción con el token del instalador;
//! - conexión permanente con el servidor (presencia) y la orden "conectar", que
//!   lanza el proceso auxiliar en la sesión del usuario (ver `ServiceHost`).
//!
//! El protocolo está en docs/protocolo.md y en server/internal/presence.

use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::{Duration, Instant};

use futures_util::{SinkExt, StreamExt};
use ring::rand::{SecureRandom, SystemRandom};
use ring::signature::{Ed25519KeyPair, KeyPair};
use serde::{Deserialize, Serialize};
use tokio::sync::watch;
use tokio_tungstenite::tungstenite::Message;

use crate::logf;
use crate::overlay;
use crate::session::host_of;

pub const VERSION: &str = env!("CARGO_PKG_VERSION");
const AUTH_REJECTED: &str = "autenticación rechazada";
/// Hay una actualización instalada o instalándose en este proceso.
static UPDATING: std::sync::atomic::AtomicBool = std::sync::atomic::AtomicBool::new(false);
const CONFIG_FILE: &str = "device.json";
const KEY_FILE: &str = "device.key";

// ---------- Identidad ----------

/// Clave privada Ed25519 del equipo (semilla de 32 bytes). Nunca sale del equipo.
pub struct Identity {
    seed: [u8; 32],
    pair: Ed25519KeyPair,
}

impl Identity {
    pub fn generate() -> Result<Self, String> {
        let mut seed = [0u8; 32];
        SystemRandom::new()
            .fill(&mut seed)
            .map_err(|_| "no hay generador aleatorio".to_string())?;
        Self::from_seed(seed)
    }

    pub fn from_seed(seed: [u8; 32]) -> Result<Self, String> {
        let pair = Ed25519KeyPair::from_seed_unchecked(&seed).map_err(|_| "clave inválida")?;
        Ok(Identity { seed, pair })
    }

    pub fn public_key_b64(&self) -> String {
        b64url(self.pair.public_key().as_ref())
    }

    pub fn sign_b64(&self, msg: &[u8]) -> String {
        b64url(self.pair.sign(msg).as_ref())
    }
}

/// Lo que firma el equipo para autenticarse (igual que presence.AuthMessage en Go).
pub fn auth_message(host: &str, nonce: &str) -> Vec<u8> {
    format!("OpenConnect-device-auth-v1\n{host}\n{nonce}").into_bytes()
}

/// base64url sin relleno.
pub fn b64url(data: &[u8]) -> String {
    const A: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";
    let mut out = String::with_capacity(data.len().div_ceil(3) * 4);
    for chunk in data.chunks(3) {
        let b = [
            chunk[0],
            *chunk.get(1).unwrap_or(&0),
            *chunk.get(2).unwrap_or(&0),
        ];
        let n = (u32::from(b[0]) << 16) | (u32::from(b[1]) << 8) | u32::from(b[2]);
        let chars = chunk.len() + 1;
        for i in 0..chars {
            out.push(A[((n >> (18 - 6 * i)) & 63) as usize] as char);
        }
    }
    out
}

// ---------- Configuración ----------

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct DeviceConfig {
    pub server: String,
    pub device_id: String,
    /// Clave pública (hex) de las actualizaciones de este servidor (viene en el
    /// instalador). Las instalaciones viejas no la tienen.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub update_key: Option<String>,
}

/// Guarda la configuración y la clave en `dir`. En Windows, `dir` ya tiene permisos
/// solo para SYSTEM y Administradores (lo prepara el instalador).
pub fn save(dir: &Path, cfg: &DeviceConfig, id: &Identity) -> Result<(), String> {
    std::fs::create_dir_all(dir).map_err(|e| format!("crear {}: {e}", dir.display()))?;
    let json = serde_json::to_vec_pretty(cfg).map_err(|e| e.to_string())?;
    write_private(&dir.join(CONFIG_FILE), &json)?;
    write_private(&dir.join(KEY_FILE), &id.seed)
}

fn write_private(path: &Path, data: &[u8]) -> Result<(), String> {
    let mut opts = std::fs::OpenOptions::new();
    opts.create(true).write(true).truncate(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        opts.mode(0o600);
    }
    use std::io::Write;
    let mut f = opts
        .open(path)
        .map_err(|e| format!("escribir {}: {e}", path.display()))?;
    f.write_all(data)
        .and_then(|_| f.sync_all())
        .map_err(|e| format!("escribir {}: {e}", path.display()))
}

/// Lee la configuración y la clave del equipo.
pub fn load(dir: &Path) -> Result<(DeviceConfig, Identity), String> {
    let cfg: DeviceConfig = serde_json::from_slice(
        &std::fs::read(dir.join(CONFIG_FILE)).map_err(|e| format!("leer configuración: {e}"))?,
    )
    .map_err(|_| "configuración inválida".to_string())?;
    overlay::validate_server(&cfg.server).map_err(|e| e.to_string())?;
    if !valid_uuid(&cfg.device_id) {
        return Err("identificador de equipo inválido".into());
    }
    let seed: [u8; 32] = std::fs::read(dir.join(KEY_FILE))
        .map_err(|e| format!("leer clave: {e}"))?
        .try_into()
        .map_err(|_| "clave con largo inválido".to_string())?;
    Ok((cfg, Identity::from_seed(seed)?))
}

pub fn valid_uuid(s: &str) -> bool {
    s.len() == 36
        && s.chars().enumerate().all(|(i, c)| match i {
            8 | 13 | 18 | 23 => c == '-',
            _ => c.is_ascii_hexdigit(),
        })
}

// ---------- Inscripción ----------

#[derive(Deserialize)]
struct EnrollResp {
    device_id: String,
}

/// Lo que firma el equipo con su clave anterior al reinstalar, para demostrar que es la
/// misma máquina (igual que app.ReinstallMessage en Go). Con un instalador de empresa,
/// que puede circular, el nombre de Windows no alcanza para ocupar el lugar de una PC.
pub fn reinstall_message(token: &str, new_public_key: &str) -> Vec<u8> {
    format!("OpenConnect-device-reinstall-v1\n{token}\n{new_public_key}").into_bytes()
}

/// El instalador ya no sirve: se usó, venció, se anuló o llegó a su límite.
pub fn installer_rejected() -> &'static str {
    tr!(
        "Este instalador ya se usó, venció o se anuló. Pídele al técnico uno nuevo.",
        "This installer was already used, has expired or was canceled. Ask the technician for a new one."
    )
}

/// Inscribe el equipo con el token del instalador. `prev`: la instalación anterior de
/// esta máquina, si la hay. Devuelve el id del equipo.
fn enroll(
    server: &str,
    token: &str,
    id: &Identity,
    prev: Option<&(DeviceConfig, Identity)>,
    hostname: &str,
    username: &str,
) -> Result<String, String> {
    let url = format!("{}/api/device/enroll", server.trim_end_matches('/'));
    let agent = ureq::AgentBuilder::new()
        .timeout(Duration::from_secs(30))
        .redirects(0)
        .build();
    let public_key = id.public_key_b64();
    let mut body = serde_json::json!({
        "token": token, "public_key": public_key,
        "hostname": hostname, "username": username, "version": VERSION,
    });
    if let Some((cfg, old)) = prev {
        body["prev_device"] = cfg.device_id.clone().into();
        body["prev_sig"] = old.sign_b64(&reinstall_message(token, &public_key)).into();
    }
    let resp = agent.post(&url).send_json(body);
    let r: EnrollResp = match resp {
        Ok(r) => r
            .into_json()
            .map_err(|_| "respuesta inválida del servidor".to_string())?,
        Err(ureq::Error::Status(401, _)) => {
            return Err(installer_rejected().into());
        }
        Err(ureq::Error::Status(code, _)) => {
            return Err(format!("El servidor respondió con el error {code}."));
        }
        Err(e) => return Err(crate::session::connect_error(&e)),
    };
    if !valid_uuid(&r.device_id) {
        return Err("respuesta del servidor no confiable".into());
    }
    Ok(r.device_id)
}

// ---------- Presencia ----------

/// Orden "conectar" del servidor (ver app.ConnectMsg en Go).
#[derive(Debug, Clone, Deserialize)]
pub struct ConnectMsg {
    pub session_id: String,
    pub ws_url: String,
    pub ws_token: String,
    #[serde(default)]
    pub operator: String,
}

/// Lo que el servicio le pasa al proceso auxiliar por su entrada estándar.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct HelperJob {
    pub session_id: String,
    pub ws_url: String,
    pub ws_token: String,
    pub operator: String,
}

impl HelperJob {
    /// Valida la orden: el WebSocket tiene que ir al mismo servidor y con TLS.
    pub fn from_connect(server: &str, m: ConnectMsg) -> Result<Self, &'static str> {
        let wss_ok = m.ws_url.starts_with("wss://")
            || (cfg!(debug_assertions) && m.ws_url.starts_with("ws://"));
        if !wss_ok || host_of(&m.ws_url) != host_of(server) || !m.ws_url.ends_with("/ws/agent") {
            return Err("ws_url ajena");
        }
        if !valid_uuid(&m.session_id) || m.ws_token.len() != 43 {
            return Err("orden mal formada");
        }
        Ok(HelperJob {
            session_id: m.session_id,
            ws_url: m.ws_url,
            ws_token: m.ws_token,
            operator: crate::protocol::clean_name(&m.operator),
        })
    }
}

/// Por qué no se pudo lanzar el proceso auxiliar.
#[derive(Debug, PartialEq, Eq)]
pub enum LaunchError {
    /// Nadie inició sesión en Windows (pantalla de inicio de sesión).
    NoUser,
    Failed(String),
}

/// Lo que el servicio necesita del sistema operativo.
pub trait ServiceHost: Send + Sync + 'static {
    /// Usuario con sesión en la consola del equipo, si hay.
    fn console_user(&self) -> Option<String>;
    /// Lanza el proceso auxiliar en la sesión del usuario con estos datos.
    fn launch_helper(&self, job: &HelperJob) -> Result<(), LaunchError>;
    /// Ctrl+Alt+Supr (solo lo puede hacer el servicio).
    fn send_sas(&self) -> Result<(), String>;
    /// Reemplaza el programa instalado por `exe` (ya verificado) y reinicia el servicio.
    fn apply_update(&self, exe: &[u8], version: &str) -> Result<(), String>;
    /// Muestra la marca nueva donde Windows la usa (Aplicaciones). `icon`: el .ico
    /// propio ya guardado en la carpeta de datos, o None para el de Open Connect.
    fn apply_brand(&self, b: &crate::brand::Brand, icon: Option<&Path>) -> Result<(), String>;
    /// Procesos del equipo con su uso de CPU (mide durante ~0,5 s).
    fn list_processes(&self) -> Result<crate::processes::Snapshot, String>;
    /// Termina el proceso `pid` si sigue siendo el que empezó en `started` (ms Unix).
    fn kill_process(
        &self,
        pid: u32,
        started: i64,
    ) -> Result<crate::processes::Target, (crate::processes::KillError, crate::processes::Target)>;
    /// Abre un shell (powershell o cmd) para la terminal remota.
    fn spawn_shell(&self, kind: &str) -> Result<crate::terminal::Shell, String>;
    /// Inventario del equipo (`server`: para saber la IP local con la que sale).
    fn inventory(&self, server: &str) -> Result<crate::inventory::Inventory, String>;
    /// Servicios de Windows.
    fn list_services(&self) -> Result<Vec<crate::inventory::ServiceInfo>, String>;
    /// Iniciar, detener o reiniciar un servicio; devuelve su estado final.
    fn service_action(
        &self,
        name: &str,
        action: crate::inventory::Action,
    ) -> Result<crate::inventory::State, crate::inventory::ServiceError>;
}

#[derive(Deserialize)]
#[serde(tag = "type", rename_all = "snake_case")]
enum ServerMsg {
    Challenge {
        nonce: String,
    },
    Ok,
    Connect(ConnectMsg),
    Sas,
    Update(crate::update::UpdateMsg),
    Brand {
        name: String,
        #[serde(default)]
        icon_sha256: String,
    },
    /// El equipo se conectó por un nombre viejo del servidor: el nombre nuevo.
    Move {
        server: String,
    },
    /// Pedido de la lista de procesos (se responde con el mismo req).
    Processes {
        req: u64,
    },
    /// Abrir una terminal remota.
    Terminal(crate::terminal::TerminalMsg),
    /// Inventario del equipo.
    Inventory {
        req: u64,
    },
    /// Lista de servicios.
    Services {
        req: u64,
    },
    /// Acción sobre un servicio.
    Service {
        req: u64,
        name: String,
        action: String,
    },
    /// Terminar un proceso.
    Kill {
        req: u64,
        pid: u32,
        started: i64,
    },
    #[serde(other)]
    Unknown,
}

/// Pruebas con datos aleatorios: interpreta un mensaje de presencia como lo hace el
/// servicio (sin red ni sistema).
#[cfg(test)]
pub fn fuzz_presence_message(data: &[u8]) {
    let Ok(text) = std::str::from_utf8(data) else {
        return;
    };
    match serde_json::from_str::<ServerMsg>(text) {
        Ok(ServerMsg::Connect(c)) => {
            if let Ok(job) = HelperJob::from_connect("https://a", c) {
                assert!(job.ws_url.ends_with("/ws/agent"));
            }
        }
        Ok(ServerMsg::Move { server }) => {
            let _ = overlay::validate_server(&server);
        }
        Ok(ServerMsg::Brand { name, icon_sha256 }) => {
            let _ = crate::brand::Brand::from_msg(&name, &icon_sha256);
        }
        _ => {}
    }
}

/// URL del WebSocket de presencia a partir del servidor (https://host → wss://host/ws/device).
pub fn presence_url(server: &str) -> String {
    let s = server.trim_end_matches('/');
    match s.strip_prefix("https://") {
        Some(h) => format!("wss://{h}/ws/device"),
        None => format!("ws://{}/ws/device", s.trim_start_matches("http://")),
    }
}

/// Mantiene la conexión con el servidor hasta que `stop` pase a true. Reintenta con
/// espera creciente (2 s → 60 s) si se corta.
pub async fn presence_loop(
    dir: PathBuf,
    mut cfg: DeviceConfig,
    id: Arc<Identity>,
    host: Arc<dyn ServiceHost>,
    mut stop: watch::Receiver<bool>,
) {
    let mut backoff = Duration::from_secs(2);
    loop {
        if *stop.borrow() {
            return;
        }
        let started = Instant::now();
        let rejected = match presence_once(&dir, &cfg, &id, &host, &mut stop).await {
            Ok(None) => return,
            Ok(Some(server)) => {
                // Mudanza: ya probada y guardada; se reconecta enseguida al nombre nuevo.
                logf!("presencia: mudado a {server}");
                cfg.server = server;
                backoff = Duration::from_secs(2);
                continue;
            }
            Err(e) => {
                logf!("presencia: {e}");
                e == AUTH_REJECTED
            }
        };
        // El servidor no reconoce este equipo (revocado o de otra instalación): no
        // tiene sentido insistir cada minuto.
        if rejected {
            tokio::select! {
                _ = tokio::time::sleep(Duration::from_secs(600)) => {}
                _ = stop.changed() => {}
            }
            continue;
        }
        if started.elapsed() > Duration::from_secs(60) {
            backoff = Duration::from_secs(2);
        }
        // Un poco de variación para que muchos equipos no reconecten a la vez.
        let nanos = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.subsec_nanos())
            .unwrap_or(0);
        let jitter = Duration::from_millis(u64::from(nanos % 1000));
        tokio::select! {
            _ = tokio::time::sleep(backoff + jitter) => {}
            _ = stop.changed() => {}
        }
        backoff = (backoff * 2).min(Duration::from_secs(60));
    }
}

type WsStream =
    tokio_tungstenite::WebSocketStream<tokio_tungstenite::MaybeTlsStream<tokio::net::TcpStream>>;

/// Abre la presencia y responde el desafío. Devuelve la conexión ya autenticada.
async fn connect_and_auth(
    cfg: &DeviceConfig,
    id: &Identity,
    user: &str,
) -> Result<
    (
        futures_util::stream::SplitSink<WsStream, Message>,
        futures_util::stream::SplitStream<WsStream>,
    ),
    String,
> {
    let url = presence_url(&cfg.server);
    let (ws, _) = tokio::time::timeout(
        Duration::from_secs(20),
        tokio_tungstenite::connect_async(&url),
    )
    .await
    .map_err(|_| "tiempo de conexión agotado".to_string())?
    .map_err(|e| format!("conectar: {e}"))?;
    let (mut sink, mut stream) = ws.split();
    let server_host = host_of(&cfg.server).unwrap_or("").to_string();

    // Desafío → firma.
    let nonce = match next_msg(&mut stream, Duration::from_secs(15)).await? {
        ServerMsg::Challenge { nonce } if !nonce.is_empty() && nonce.len() <= 64 => nonce,
        _ => return Err("se esperaba el desafío".into()),
    };
    let auth = serde_json::json!({
        "type": "auth", "device_id": cfg.device_id,
        "sig": id.sign_b64(&auth_message(&server_host, &nonce)),
        "user": user, "version": VERSION,
    });
    sink.send(Message::text(auth.to_string()))
        .await
        .map_err(|e| e.to_string())?;
    // Después de mandar la firma, cualquier respuesta que no sea "ok" (incluido el
    // cierre 1008) es un rechazo.
    match next_msg(&mut stream, Duration::from_secs(15)).await {
        Ok(ServerMsg::Ok) => Ok((sink, stream)),
        _ => Err(AUTH_REJECTED.into()),
    }
}

/// Avisa al servidor que el equipo se desinstala: el servidor lo revoca y corta
/// cualquier sesión. Si no hay red, no pasa nada grave: la clave se borra igual y,
/// sin el servicio en línea, el servidor no deja conectar.
pub fn notify_uninstall(dir: &Path) -> Result<(), String> {
    let (cfg, id) = load(dir)?;
    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .map_err(|e| e.to_string())?;
    rt.block_on(async {
        tokio::time::timeout(Duration::from_secs(20), async {
            let (mut sink, mut stream) = connect_and_auth(&cfg, &id, "").await?;
            sink.send(Message::text(r#"{"type":"uninstall"}"#))
                .await
                .map_err(|e| e.to_string())?;
            // El servidor cierra la conexión cuando terminó de revocar.
            while let Some(Ok(m)) = stream.next().await {
                if matches!(m, Message::Close(_)) {
                    break;
                }
            }
            Ok::<(), String>(())
        })
        .await
        .map_err(|_| "tiempo agotado".to_string())?
    })
}

/// Una conexión: desafío, autenticación y órdenes. Ok(()) solo si se pidió parar.
async fn presence_once(
    dir: &Path,
    cfg: &DeviceConfig,
    id: &Identity,
    host: &Arc<dyn ServiceHost>,
    stop: &mut watch::Receiver<bool>,
) -> Result<Option<String>, String> {
    let mut user = host.console_user().unwrap_or_default();
    let (mut sink, mut stream) = connect_and_auth(cfg, id, &user).await?;
    logf!("presencia: en línea");

    let mut status = tokio::time::interval(Duration::from_secs(15));
    status.tick().await;
    // Respuestas de tareas que corren aparte (inventario, servicios).
    let (out_tx, mut out_rx) = tokio::sync::mpsc::unbounded_channel::<String>();
    loop {
        tokio::select! {
            Some(m) = out_rx.recv() => {
                sink.send(Message::text(m)).await.map_err(|e| e.to_string())?;
            }
            // El servidor manda ping cada 30 s; sin nada en 90 s, la conexión está muerta.
            r = tokio::time::timeout(Duration::from_secs(90), stream.next()) => {
                let msg = match r {
                    Err(_) => return Err("el servidor dejó de responder".into()),
                    Ok(None) => return Err("conexión cerrada".into()),
                    Ok(Some(Err(e))) => return Err(e.to_string()),
                    Ok(Some(Ok(m))) => m,
                };
                let text = match msg {
                    Message::Text(t) => t,
                    Message::Close(f) => return Err(format!("cerrada por el servidor: {f:?}")),
                    _ => continue,
                };
                let parsed: ServerMsg = match serde_json::from_str(text.as_str()) {
                    Ok(m) => m,
                    Err(_) => { logf!("presencia: mensaje inválido ignorado"); continue; }
                };
                if let ServerMsg::Update(m) = parsed {
                    // Una sola por proceso: tras instalarla, el servicio se reinicia.
                    if UPDATING.swap(true, std::sync::atomic::Ordering::SeqCst) {
                        logf!("presencia: actualización ignorada (ya hay una en curso)");
                        continue;
                    }
                    logf!("presencia: actualizar a {}", m.version);
                    let (h, server, key) = (host.clone(), cfg.server.clone(), cfg.update_key.clone());
                    let r = tokio::task::spawn_blocking(move || {
                        crate::update::verify(&crate::update::public_key(key.as_deref()), VERSION, &m)
                            .map_err(|e| ("rejected", e))?;
                        let exe = crate::update::fetch(&server, &m).map_err(|e| ("download", e))?;
                        h.apply_update(&exe, &m.version).map_err(|e| ("install", e))
                    })
                    .await
                    .unwrap_or_else(|e| Err(("install", e.to_string())));
                    match r {
                        Ok(()) => logf!("presencia: actualización instalada; el servicio se reinicia"),
                        Err((reason, e)) => {
                            logf!("presencia: actualización rechazada: {e}");
                            UPDATING.store(false, std::sync::atomic::Ordering::SeqCst);
                            let m = serde_json::json!({"type": "update_failed", "reason": reason});
                            sink.send(Message::text(m.to_string())).await.map_err(|e| e.to_string())?;
                        }
                    }
                    continue;
                }
                if let ServerMsg::Move { server } = parsed {
                    match try_move(dir, cfg, id, &user, &server).await {
                        Ok(true) => return Ok(Some(server)),
                        Ok(false) => {}
                        Err(e) => logf!("presencia: mudanza a {server} rechazada: {e}"),
                    }
                    continue;
                }
                if let ServerMsg::Brand { name, icon_sha256 } = parsed {
                    let (d, server, h) = (dir.to_path_buf(), cfg.server.clone(), host.clone());
                    let r = tokio::task::spawn_blocking(move || {
                        match crate::brand::apply(&d, &server, &name, &icon_sha256)? {
                            Some(b) => h.apply_brand(&b, crate::brand::icon_path(&d).as_deref()).map(|_| Some(b)),
                            None => Ok(None),
                        }
                    })
                    .await
                    .unwrap_or_else(|e| Err(e.to_string()));
                    match r {
                        Ok(Some(b)) => logf!("presencia: marca «{}»{}", b.name, if b.icon_sha256.is_empty() { "" } else { " con ícono propio" }),
                        Ok(None) => {}
                        Err(e) => logf!("presencia: marca rechazada: {e}"),
                    }
                    continue;
                }
                // Inventario y servicios pueden tardar (PowerShell, reiniciar un servicio):
                // corren aparte y la respuesta vuelve por `out`, así la presencia sigue
                // contestando los pings del servidor.
                if let ServerMsg::Inventory { req } = parsed {
                    let (h, server, out) = (host.clone(), cfg.server.clone(), out_tx.clone());
                    tokio::spawn(async move {
                        let r = tokio::task::spawn_blocking(move || h.inventory(&server))
                            .await
                            .unwrap_or_else(|e| Err(e.to_string()));
                        let _ = out.send(crate::inventory::inventory_json(req, r));
                    });
                    continue;
                }
                if let ServerMsg::Services { req } = parsed {
                    let (h, out) = (host.clone(), out_tx.clone());
                    tokio::spawn(async move {
                        let r = tokio::task::spawn_blocking(move || h.list_services())
                            .await
                            .unwrap_or_else(|e| Err(e.to_string()));
                        let _ = out.send(crate::inventory::services_json(req, r));
                    });
                    continue;
                }
                if let ServerMsg::Service { req, name, action } = parsed {
                    use crate::inventory::{Action, ServiceError, valid_service_name};
                    let (h, out) = (host.clone(), out_tx.clone());
                    tokio::spawn(async move {
                        let r = match (Action::parse(&action), valid_service_name(&name)) {
                            (Some(a), true) => {
                                logf!("presencia: servicio {name}: {action}");
                                let n = name.clone();
                                tokio::task::spawn_blocking(move || h.service_action(&n, a))
                                    .await
                                    .unwrap_or_else(|e| Err(ServiceError::Failed(e.to_string())))
                            }
                            _ => Err(ServiceError::NotFound),
                        };
                        if let Err(e) = &r {
                            logf!("presencia: servicio {name}: {e:?}");
                        }
                        let _ = out.send(crate::inventory::service_json(req, r));
                    });
                    continue;
                }
                if let ServerMsg::Terminal(m) = parsed {
                    // En su propia tarea: la presencia sigue atendiendo órdenes.
                    tokio::spawn(crate::terminal::run(cfg.server.clone(), m, host.clone()));
                    continue;
                }
                if let ServerMsg::Processes { req } = parsed {
                    let h = host.clone();
                    let r = tokio::task::spawn_blocking(move || h.list_processes())
                        .await
                        .unwrap_or_else(|e| Err(e.to_string()));
                    if let Err(e) = &r {
                        logf!("presencia: no se pudieron listar los procesos: {e}");
                    }
                    let m = crate::processes::result_json(req, r);
                    sink.send(Message::text(m)).await.map_err(|e| e.to_string())?;
                    continue;
                }
                if let ServerMsg::Kill { req, pid, started } = parsed {
                    let h = host.clone();
                    let r = tokio::task::spawn_blocking(move || h.kill_process(pid, started))
                        .await
                        .unwrap_or_else(|e| Err((crate::processes::KillError::Failed(e.to_string()), Default::default())));
                    match &r {
                        Ok(t) => logf!("presencia: proceso {pid} terminado ({})", t.name),
                        Err((e, t)) => logf!("presencia: no se terminó el proceso {pid} ({}): {e:?}", t.name),
                    }
                    let m = crate::processes::kill_json(req, r);
                    sink.send(Message::text(m)).await.map_err(|e| e.to_string())?;
                    continue;
                }
                if let ServerMsg::Sas = parsed {
                    let h = host.clone();
                    match tokio::task::spawn_blocking(move || h.send_sas()).await {
                        Ok(Ok(())) => logf!("presencia: Ctrl+Alt+Supr"),
                        Ok(Err(e)) => logf!("presencia: Ctrl+Alt+Supr falló: {e}"),
                        Err(e) => logf!("presencia: Ctrl+Alt+Supr falló: {e}"),
                    }
                    continue;
                }
                if let ServerMsg::Connect(c) = parsed {
                    let session_id = c.session_id.clone();
                    let job = match HelperJob::from_connect(&cfg.server, c) {
                        Ok(j) => j,
                        Err(e) => { logf!("presencia: orden rechazada: {e}"); continue; }
                    };
                    logf!("presencia: conectar, sesión {session_id}");
                    let h = host.clone();
                    let res = tokio::task::spawn_blocking(move || h.launch_helper(&job))
                        .await
                        .unwrap_or_else(|e| Err(LaunchError::Failed(e.to_string())));
                    if let Err(e) = res {
                        logf!("presencia: no se pudo abrir la sesión: {e:?}");
                        let reason = if e == LaunchError::NoUser { "no_user" } else { "launch_failed" };
                        let m = serde_json::json!({"type": "connect_failed", "session_id": session_id, "reason": reason});
                        sink.send(Message::text(m.to_string())).await.map_err(|e| e.to_string())?;
                    }
                }
            }
            _ = status.tick() => {
                let now = host.console_user().unwrap_or_default();
                if now != user {
                    user = now;
                    let m = serde_json::json!({"type": "status", "user": user, "version": VERSION});
                    sink.send(Message::text(m.to_string())).await.map_err(|e| e.to_string())?;
                }
            }
            _ = stop.changed() => {
                let _ = tokio::time::timeout(Duration::from_secs(2), sink.close()).await;
                return Ok(None);
            }
        }
    }
}

/// Mudanza: antes de guardar el nombre nuevo, prueba autenticarse ahí. Solo si ese
/// servidor reconoce la clave del equipo (es el mismo servidor) se guarda; así un
/// mensaje «move» no puede llevarse la PC a otro servidor. Ok(false): no hay que
/// mudarse (mismo nombre).
async fn try_move(
    dir: &Path,
    cfg: &DeviceConfig,
    id: &Identity,
    user: &str,
    server: &str,
) -> Result<bool, String> {
    let server = server.trim_end_matches('/');
    overlay::validate_server(server).map_err(|e| e.to_string())?;
    if server == cfg.server.trim_end_matches('/') {
        return Ok(false);
    }
    let mut next = cfg.clone();
    next.server = server.to_string();
    let (mut sink, _stream) = connect_and_auth(&next, id, user).await?;
    let _ = tokio::time::timeout(Duration::from_secs(2), sink.close()).await;
    save(dir, &next, id)?;
    Ok(true)
}

async fn next_msg<S>(stream: &mut S, wait: Duration) -> Result<ServerMsg, String>
where
    S: futures_util::Stream<Item = Result<Message, tokio_tungstenite::tungstenite::Error>> + Unpin,
{
    let deadline = tokio::time::Instant::now() + wait;
    loop {
        let m = tokio::time::timeout_at(deadline, stream.next())
            .await
            .map_err(|_| "tiempo agotado".to_string())?
            .ok_or("conexión cerrada")?
            .map_err(|e| e.to_string())?;
        match m {
            Message::Text(t) => {
                return serde_json::from_str(t.as_str()).map_err(|_| "mensaje inválido".into());
            }
            Message::Close(f) => return Err(format!("cerrada por el servidor: {f:?}")),
            _ => continue,
        }
    }
}

/// Inscribe el equipo y guarda su configuración y su clave en `dir`.
/// Equipo ya inscrito en el servidor, todavía sin guardar en el disco.
pub struct Enrolled {
    pub cfg: DeviceConfig,
    id: Identity,
    brand: Option<String>,
}

/// Inscribe el equipo sin tocar el disco: si el instalador ya no sirve o no hay red,
/// la instalación anterior (en `dir`) sigue funcionando.
pub fn enroll_new(
    payload: &overlay::Payload,
    hostname: &str,
    username: &str,
    dir: &Path,
) -> Result<Enrolled, String> {
    let token = payload
        .enroll
        .as_deref()
        .ok_or("el programa no es un instalador")?;
    let id = Identity::generate()?;
    let prev = load(dir).ok();
    let device_id = enroll(
        &payload.server,
        token,
        &id,
        prev.as_ref(),
        hostname,
        username,
    )?;
    let update_key = payload
        .update_key
        .clone()
        .filter(|k| k.len() == 64 && k.chars().all(|c| c.is_ascii_hexdigit()));
    let cfg = DeviceConfig {
        server: payload.server.clone(),
        device_id,
        update_key,
    };
    let brand = payload
        .brand
        .clone()
        .filter(|n| crate::brand::valid_name(n));
    Ok(Enrolled { cfg, id, brand })
}

/// Guarda la inscripción en `dir` (ya protegida por el instalador).
pub fn save_enrolled(dir: &Path, e: &Enrolled) -> Result<(), String> {
    save(dir, &e.cfg, &e.id)?;
    if let Some(name) = &e.brand {
        let b = crate::brand::Brand {
            name: name.clone(),
            icon_sha256: String::new(),
        };
        if let Err(e) = crate::brand::save(dir, &b, None) {
            logf!("marca: {e}");
        }
    }
    Ok(())
}

/// Cuerpo del servicio: lee la configuración y mantiene la presencia hasta `stop`.
pub fn service_loop(
    dir: PathBuf,
    host: Arc<dyn ServiceHost>,
    stop: watch::Receiver<bool>,
) -> Result<(), String> {
    let (cfg, id) = load(&dir)?;
    logf!("servicio: equipo {} en {}", cfg.device_id, cfg.server);
    crate::brand::init_from_dir(&dir);
    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .map_err(|e| e.to_string())?;
    rt.block_on(presence_loop(dir, cfg, Arc::new(id), host, stop));
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn base64url() {
        assert_eq!(b64url(b""), "");
        assert_eq!(b64url(b"f"), "Zg");
        assert_eq!(b64url(b"fo"), "Zm8");
        assert_eq!(b64url(b"foo"), "Zm9v");
        assert_eq!(b64url(&[0xfb, 0xff]), "-_8");
        assert_eq!(b64url(&[0u8; 32]).len(), 43);
    }

    #[test]
    fn reinstall_message_matches_server() {
        // Igual que app.ReinstallMessage (TestReinstallMessage en Go).
        assert_eq!(
            reinstall_message("TOK", "CLAVE"),
            b"OpenConnect-device-reinstall-v1\nTOK\nCLAVE"
        );
    }

    #[test]
    fn identity_roundtrip_and_signature() {
        let dir = tempfile::tempdir().unwrap();
        let id = Identity::generate().unwrap();
        let cfg = DeviceConfig {
            server: "https://ayuda.test".into(),
            device_id: "0b3c6c1e-5d2a-4f7e-9a1b-2c3d4e5f6a7b".into(),
            update_key: Some("ab".repeat(32)),
        };
        save(dir.path(), &cfg, &id).unwrap();
        let (cfg2, id2) = load(dir.path()).unwrap();
        assert_eq!(cfg, cfg2);
        assert_eq!(id.public_key_b64(), id2.public_key_b64());
        // Ed25519 es determinista: misma clave y mensaje, misma firma.
        let m = auth_message("ayuda.test", "abc");
        assert_eq!(id.sign_b64(&m), id2.sign_b64(&m));
        let pk = ring::signature::UnparsedPublicKey::new(
            &ring::signature::ED25519,
            id.pair.public_key().as_ref().to_vec(),
        );
        let sig = id.pair.sign(&m);
        assert!(pk.verify(&m, sig.as_ref()).is_ok());
        assert!(
            pk.verify(&auth_message("otro", "abc"), sig.as_ref())
                .is_err()
        );
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let mode = std::fs::metadata(dir.path().join(KEY_FILE))
                .unwrap()
                .permissions()
                .mode();
            assert_eq!(mode & 0o777, 0o600);
        }
    }

    #[test]
    fn load_rejects_bad_files() {
        let dir = tempfile::tempdir().unwrap();
        assert!(load(dir.path()).is_err());
        std::fs::write(
            dir.path().join(CONFIG_FILE),
            r#"{"server":"http://x","device_id":"y"}"#,
        )
        .unwrap();
        std::fs::write(dir.path().join(KEY_FILE), [0u8; 32]).unwrap();
        assert!(load(dir.path()).is_err());
    }

    fn connect(url: &str) -> ConnectMsg {
        ConnectMsg {
            session_id: "0b3c6c1e-5d2a-4f7e-9a1b-2c3d4e5f6a7b".into(),
            ws_url: url.into(),
            ws_token: "A".repeat(43),
            operator: "Vincent\u{7}".into(),
        }
    }

    #[test]
    fn connect_validation() {
        let job =
            HelperJob::from_connect("https://ayuda.test", connect("wss://ayuda.test/ws/agent"))
                .unwrap();
        assert_eq!(job.operator, "Vincent");
        for bad in [
            "wss://evil.test/ws/agent",
            "wss://ayuda.test/otra",
            "https://ayuda.test/ws/agent",
        ] {
            assert!(
                HelperJob::from_connect("https://ayuda.test", connect(bad)).is_err(),
                "{bad}"
            );
        }
        let mut m = connect("wss://ayuda.test/ws/agent");
        m.ws_token = "corto".into();
        assert!(HelperJob::from_connect("https://ayuda.test", m).is_err());
    }

    #[test]
    fn urls() {
        assert_eq!(
            presence_url("https://ayuda.test"),
            "wss://ayuda.test/ws/device"
        );
        assert_eq!(
            presence_url("http://127.0.0.1:8080/"),
            "ws://127.0.0.1:8080/ws/device"
        );
    }
}
