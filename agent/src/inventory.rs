//! Inventario del equipo y servicios de Windows, a pedido del servidor por la presencia:
//!
//! - `{"type":"inventory","req"}` → `{"type":"inventory_result","req","inventory":{…}}`;
//! - `{"type":"services","req"}` → `{"type":"services_result","req","services":[…]}`;
//! - `{"type":"service","req","name","action":"start"|"stop"|"restart"}` →
//!   `{"type":"service_result","req","ok","reason"?,"state"?}`.
//!
//! Errores: `{"type":"…_result","req","error"}`.

use serde::Serialize;

use crate::processes::clip;

const MAX_TEXT: usize = 256;
pub const MAX_SERVICES: usize = 2048;
pub const MAX_DISKS: usize = 32;

#[derive(Serialize, Clone, Debug, Default, PartialEq)]
pub struct Disk {
    /// «C:».
    pub drive: String,
    pub total: u64,
    pub free: u64,
}

#[derive(Serialize, Clone, Debug, Default, PartialEq)]
pub struct Antivirus {
    pub name: String,
    pub enabled: bool,
    pub up_to_date: bool,
}

#[derive(Serialize, Clone, Debug, Default, PartialEq)]
pub struct Inventory {
    /// «Windows 11 Pro».
    pub os: String,
    /// «23H2».
    pub os_version: String,
    /// «22631.4602».
    pub os_build: String,
    pub model: String,
    pub cpu: String,
    pub cores: u32,
    /// Bytes.
    pub ram: u64,
    pub disks: Vec<Disk>,
    pub antivirus: Vec<Antivirus>,
    /// Último arranque, ms Unix (0 si no se sabe).
    pub boot: i64,
    /// IP local con la que sale hacia el servidor.
    pub local_ip: String,
}

impl Inventory {
    /// Deja los textos y las listas dentro de lo que acepta el servidor.
    pub fn sanitize(mut self) -> Self {
        for s in [&mut self.os, &mut self.os_version, &mut self.os_build, &mut self.model, &mut self.cpu, &mut self.local_ip] {
            *s = clip(s, MAX_TEXT);
        }
        self.disks.truncate(MAX_DISKS);
        for d in &mut self.disks {
            d.drive = clip(&d.drive, 8);
            d.free = d.free.min(d.total);
        }
        self.antivirus.truncate(8);
        for a in &mut self.antivirus {
            a.name = clip(&a.name, MAX_TEXT);
        }
        self.boot = self.boot.clamp(0, 1 << 53);
        self
    }
}

/// Estado de un servicio.
#[derive(Serialize, Clone, Copy, Debug, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum State {
    Running,
    Stopped,
    Starting,
    Stopping,
    Paused,
    Other,
}

/// Cómo arranca un servicio.
#[derive(Serialize, Clone, Copy, Debug, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum StartType {
    Auto,
    Delayed,
    Manual,
    Disabled,
    Other,
}

#[derive(Serialize, Clone, Debug, PartialEq)]
pub struct ServiceInfo {
    /// Nombre interno (el de `sc`), p. ej. «Spooler».
    pub name: String,
    /// Nombre visible, p. ej. «Cola de impresión».
    pub display: String,
    pub state: State,
    pub start: StartType,
    /// PID del proceso (0 si está detenido).
    pub pid: u32,
}

/// Acción sobre un servicio.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Action {
    Start,
    Stop,
    Restart,
}

impl Action {
    pub fn parse(s: &str) -> Option<Self> {
        match s {
            "start" => Some(Action::Start),
            "stop" => Some(Action::Stop),
            "restart" => Some(Action::Restart),
            _ => None,
        }
    }
}

/// Por qué no se pudo.
#[derive(Debug, PartialEq, Eq)]
pub enum ServiceError {
    NotFound,
    /// Windows no lo permite (o el servicio no acepta detenerse).
    Denied,
    /// Es el servicio de Open Connect: detenerlo cortaría la conexión.
    Protected,
    /// Otros servicios en marcha dependen de él.
    Dependents,
    /// Está deshabilitado (no se puede iniciar).
    Disabled,
    /// No llegó al estado pedido a tiempo.
    Timeout,
    Failed(String),
}

impl ServiceError {
    fn reason(&self) -> &'static str {
        match self {
            ServiceError::NotFound => "not_found",
            ServiceError::Denied => "denied",
            ServiceError::Protected => "protected",
            ServiceError::Dependents => "dependents",
            ServiceError::Disabled => "disabled",
            ServiceError::Timeout => "timeout",
            ServiceError::Failed(_) => "failed",
        }
    }
}

/// Nombre de servicio válido (lo que acepta Windows: hasta 256, sin / ni \ ni controles).
pub fn valid_service_name(s: &str) -> bool {
    !s.is_empty() && s.len() <= 256 && !s.chars().any(|c| c.is_control() || c == '/' || c == '\\')
}

pub fn inventory_json(req: u64, r: Result<Inventory, String>) -> String {
    match r {
        Ok(i) => serde_json::json!({"type": "inventory_result", "req": req, "inventory": i.sanitize()}),
        Err(e) => serde_json::json!({"type": "inventory_result", "req": req, "error": clip(&e, 200)}),
    }
    .to_string()
}

pub fn services_json(req: u64, r: Result<Vec<ServiceInfo>, String>) -> String {
    match r {
        Ok(mut list) => {
            list.truncate(MAX_SERVICES);
            for s in &mut list {
                s.name = clip(&s.name, MAX_TEXT);
                s.display = clip(&s.display, MAX_TEXT);
            }
            serde_json::json!({"type": "services_result", "req": req, "services": list})
        }
        Err(e) => serde_json::json!({"type": "services_result", "req": req, "error": clip(&e, 200)}),
    }
    .to_string()
}

pub fn service_json(req: u64, r: Result<State, ServiceError>) -> String {
    match r {
        Ok(st) => serde_json::json!({"type": "service_result", "req": req, "ok": true, "state": st}),
        Err(e) => serde_json::json!({"type": "service_result", "req": req, "ok": false, "reason": e.reason()}),
    }
    .to_string()
}

/// IP local con la que el equipo sale hacia `server` (sin mandar nada: UDP «conectado»).
pub fn local_ip(server: &str) -> String {
    let host = crate::session::host_of(server).unwrap_or("");
    let target = if host.contains(':') { host.to_string() } else { format!("{host}:443") };
    std::net::UdpSocket::bind("0.0.0.0:0")
        .and_then(|s| {
            use std::net::ToSocketAddrs;
            let addr = target
                .to_socket_addrs()?
                .find(|a| a.is_ipv4())
                .ok_or_else(|| std::io::Error::other("sin IPv4"))?;
            s.connect(addr)?;
            s.local_addr()
        })
        .map(|a| a.ip().to_string())
        .unwrap_or_default()
}

/// Nombre de Windows: el registro dice «Windows 10» también en Windows 11; se corrige
/// por la compilación (22000 o mayor es Windows 11).
pub fn windows_name(product: &str, build: u32) -> String {
    if build >= 22000 && product.contains("Windows 10") {
        product.replacen("Windows 10", "Windows 11", 1)
    } else {
        product.to_string()
    }
}

/// Estado del antivirus a partir de `productState` del Centro de seguridad.
pub fn antivirus_state(product_state: u32) -> (bool, bool) {
    // 0x1000: protección activa; 0x10: firmas desactualizadas.
    let enabled = product_state & 0x1000 != 0;
    let up_to_date = product_state & 0x10 == 0;
    (enabled, up_to_date)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn names() {
        assert_eq!(windows_name("Windows 10 Pro", 22631), "Windows 11 Pro");
        assert_eq!(windows_name("Windows 10 Pro", 19045), "Windows 10 Pro");
        assert_eq!(windows_name("Windows Server 2022 Standard", 20348), "Windows Server 2022 Standard");
        assert!(valid_service_name("Spooler"));
        assert!(!valid_service_name("a\\b"));
        assert!(!valid_service_name(""));
        assert_eq!(Action::parse("restart"), Some(Action::Restart));
        assert_eq!(Action::parse("delete"), None);
    }

    #[test]
    fn antivirus() {
        // Defender activo y al día: 0x61100 (397568).
        assert_eq!(antivirus_state(397568), (true, true));
        // Apagado y desactualizado: 0x60010.
        assert_eq!(antivirus_state(0x60010), (false, false));
    }

    #[test]
    fn messages() {
        let inv = Inventory {
            os: "Windows 11 Pro".into(),
            disks: vec![Disk { drive: "C:".into(), total: 10, free: 99 }],
            ..Default::default()
        };
        let v: serde_json::Value = serde_json::from_str(&inventory_json(3, Ok(inv))).unwrap();
        assert_eq!(v["inventory"]["disks"][0]["free"], 10);
        let v: serde_json::Value = serde_json::from_str(&service_json(4, Err(ServiceError::Protected))).unwrap();
        assert_eq!(v, serde_json::json!({"type": "service_result", "req": 4, "ok": false, "reason": "protected"}));
        let v: serde_json::Value = serde_json::from_str(&service_json(5, Ok(State::Running))).unwrap();
        assert_eq!(v["state"], "running");
        let s = ServiceInfo { name: "Spooler".into(), display: "Cola".into(), state: State::Stopped, start: StartType::Delayed, pid: 0 };
        let v: serde_json::Value = serde_json::from_str(&services_json(6, Ok(vec![s]))).unwrap();
        assert_eq!(v["services"][0]["start"], "delayed");
    }

    #[test]
    fn local_ip_to_loopback() {
        assert_eq!(local_ip("https://127.0.0.1:9"), "127.0.0.1");
    }
}
