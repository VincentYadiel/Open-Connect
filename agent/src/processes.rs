//! Procesos del equipo (pestaña «Procesos» de la consola). Los lista y los termina el
//! servicio, que corre como SYSTEM, a pedido del servidor por la presencia:
//!
//! - `{"type":"processes","req":n}` → `{"type":"processes_result","req":n,"processes":[…],"summary":{…}}`
//!   (o `"error"` si no se pudo);
//! - `{"type":"kill","req":n,"pid":p,"started":ms}` → `{"type":"kill_result","req":n,"ok",…}`.
//!
//! `started` (inicio del proceso en ms Unix) evita terminar otro proceso que haya
//! tomado el mismo PID desde que el técnico vio la lista.

use serde::Serialize;

/// Límites (el servidor rechaza la lista entera si se pasan).
pub const MAX_PROCESSES: usize = 4096;
const MAX_NAME: usize = 260;
const MAX_PATH: usize = 1024;
const MAX_USER: usize = 256;

#[derive(Serialize, Clone, Debug, PartialEq)]
pub struct ProcessInfo {
    pub pid: u32,
    pub ppid: u32,
    pub name: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub path: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub user: String,
    /// Sesión de Windows (0 = servicios); -1 si no se sabe.
    pub session: i64,
    /// Bytes (conjunto de trabajo privado, como el Administrador de tareas).
    pub memory: u64,
    /// % del total del equipo (todas las CPU), con un decimal.
    pub cpu: f64,
    /// Inicio en ms Unix; 0 si no se sabe.
    pub started: i64,
}

#[derive(Serialize, Clone, Debug, Default, PartialEq)]
pub struct Summary {
    pub cpu: f64,
    pub mem_used: u64,
    pub mem_total: u64,
    pub cpus: u32,
}

#[derive(Debug, Default)]
pub struct Snapshot {
    pub processes: Vec<ProcessInfo>,
    pub summary: Summary,
}

/// Por qué no se terminó un proceso.
#[derive(Debug, PartialEq, Eq)]
pub enum KillError {
    /// No existe (o el PID ya es de otro proceso).
    NotFound,
    /// Windows no lo permite (proceso protegido, o el propio servicio).
    Denied,
    /// Proceso crítico: terminarlo apaga el equipo con pantalla azul.
    Critical,
    Failed(String),
}

impl KillError {
    fn reason(&self) -> &'static str {
        match self {
            KillError::NotFound => "not_found",
            KillError::Denied => "denied",
            KillError::Critical => "critical",
            KillError::Failed(_) => "failed",
        }
    }
}

/// Lo que se terminó (o se intentó terminar), para la auditoría.
#[derive(Debug, Default, PartialEq, Eq)]
pub struct Target {
    pub name: String,
    pub path: String,
}

/// Corta un texto a `max` bytes sin partir un carácter y quita los de control.
pub fn clip(s: &str, max: usize) -> String {
    let mut out = String::with_capacity(s.len().min(max));
    for c in s.chars().filter(|c| !c.is_control()) {
        if out.len() + c.len_utf8() > max {
            break;
        }
        out.push(c);
    }
    out
}

/// % de CPU a partir del tiempo de CPU usado (`used`) en un intervalo (`elapsed`, en
/// las mismas unidades) con `cpus` procesadores. Un decimal, entre 0 y 100.
pub fn cpu_percent(used: u64, elapsed: u64, cpus: u32) -> f64 {
    if elapsed == 0 || cpus == 0 {
        return 0.0;
    }
    let p = used as f64 * 100.0 / (elapsed as f64 * f64::from(cpus));
    (p.clamp(0.0, 100.0) * 10.0).round() / 10.0
}

/// Deja la lista dentro de los límites que acepta el servidor.
pub fn sanitize(mut snap: Snapshot) -> Snapshot {
    snap.processes.truncate(MAX_PROCESSES);
    for p in &mut snap.processes {
        p.name = clip(&p.name, MAX_NAME);
        if p.name.is_empty() {
            p.name = format!("PID {}", p.pid);
        }
        p.path = clip(&p.path, MAX_PATH);
        p.user = clip(&p.user, MAX_USER);
        p.cpu = if p.cpu.is_finite() { p.cpu.clamp(0.0, 100.0) } else { 0.0 };
        p.started = p.started.clamp(0, 1 << 53);
        p.session = p.session.clamp(-1, 1 << 32);
    }
    let s = &mut snap.summary;
    s.cpu = if s.cpu.is_finite() { s.cpu.clamp(0.0, 100.0) } else { 0.0 };
    s.mem_used = s.mem_used.min(s.mem_total);
    s.cpus = s.cpus.clamp(1, 4096);
    snap
}

/// Respuesta a `processes`.
pub fn result_json(req: u64, r: Result<Snapshot, String>) -> String {
    match r {
        Ok(snap) => {
            let snap = sanitize(snap);
            serde_json::json!({"type": "processes_result", "req": req,
                "processes": snap.processes, "summary": snap.summary})
        }
        Err(e) => serde_json::json!({"type": "processes_result", "req": req, "error": clip(&e, 200)}),
    }
    .to_string()
}

/// Respuesta a `kill`.
pub fn kill_json(req: u64, r: Result<Target, (KillError, Target)>) -> String {
    let (ok, reason, t) = match r {
        Ok(t) => (true, "", t),
        Err((e, t)) => (false, e.reason(), t),
    };
    let mut m = serde_json::json!({"type": "kill_result", "req": req, "ok": ok});
    if !reason.is_empty() {
        m["reason"] = reason.into();
    }
    let (name, path) = (clip(&t.name, MAX_NAME), clip(&t.path, MAX_PATH));
    if !name.is_empty() {
        m["name"] = name.into();
    }
    if !path.is_empty() {
        m["path"] = path.into();
    }
    m.to_string()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn clip_respects_bytes_and_controls() {
        assert_eq!(clip("note\u{7}pad.exe", 100), "notepad.exe");
        assert_eq!(clip("ñññ", 5), "ññ");
        assert_eq!(clip("abc", 0), "");
    }

    #[test]
    fn cpu() {
        assert_eq!(cpu_percent(50, 100, 1), 50.0);
        assert_eq!(cpu_percent(50, 100, 4), 12.5);
        assert_eq!(cpu_percent(1, 3, 1), 33.3);
        assert_eq!(cpu_percent(500, 100, 1), 100.0);
        assert_eq!(cpu_percent(5, 0, 1), 0.0);
    }

    #[test]
    fn messages() {
        let p = ProcessInfo {
            pid: 9,
            ppid: 1,
            name: "".into(),
            path: "".into(),
            user: "PC\\ana".into(),
            session: 1,
            memory: 10,
            cpu: f64::NAN,
            started: -5,
        };
        let snap = Snapshot {
            processes: vec![p],
            summary: Summary { cpu: 3.0, mem_used: 9, mem_total: 4, cpus: 0 },
        };
        let v: serde_json::Value = serde_json::from_str(&result_json(7, Ok(snap))).unwrap();
        assert_eq!(v["type"], "processes_result");
        assert_eq!(v["req"], 7);
        assert_eq!(v["processes"][0]["name"], "PID 9");
        assert_eq!(v["processes"][0]["cpu"], 0.0);
        assert_eq!(v["processes"][0]["started"], 0);
        assert!(v["processes"][0].get("path").is_none());
        assert_eq!(v["summary"]["mem_used"], 4);
        assert_eq!(v["summary"]["cpus"], 1);

        let v: serde_json::Value = serde_json::from_str(&result_json(8, Err("sin permiso".into()))).unwrap();
        assert_eq!(v["error"], "sin permiso");
        assert!(v.get("processes").is_none());

        let t = Target { name: "csrss.exe".into(), path: String::new() };
        let v: serde_json::Value = serde_json::from_str(&kill_json(3, Err((KillError::Critical, t)))).unwrap();
        assert_eq!(v, serde_json::json!({"type": "kill_result", "req": 3, "ok": false, "reason": "critical", "name": "csrss.exe"}));
        let v: serde_json::Value = serde_json::from_str(&kill_json(4, Ok(Target::default()))).unwrap();
        assert_eq!(v, serde_json::json!({"type": "kill_result", "req": 4, "ok": true}));
    }
}
