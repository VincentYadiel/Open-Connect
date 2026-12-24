//! Acceso desatendido en Linux (pruebas): sin servicio ni permisos de administrador.
//! La carpeta de datos sale de HQ_DATA_DIR y el proceso auxiliar se lanza como un
//! proceso hijo normal con la orden en su entrada estándar.

use std::io::Write;
use std::path::PathBuf;
use std::process::{Command, Stdio};
use std::sync::Arc;

use tokio::sync::watch;

use crate::device::{self, HelperJob, LaunchError, ServiceHost};
use crate::logf;
use crate::overlay::Payload;
use crate::session::Platform;

pub fn data_dir() -> PathBuf {
    std::env::var_os("HQ_DATA_DIR")
        .map(PathBuf::from)
        .unwrap_or_else(|| PathBuf::from("openconnect-data"))
}

/// Igual que en Windows.
pub const EXIT_REJECTED: u32 = 4;

pub fn install(payload: &Payload) -> Result<(), String> {
    let p = super::Native::new();
    let new = device::enroll_new(payload, &p.hostname(), &p.username(), &data_dir())?;
    device::save_enrolled(&data_dir(), &new)?;
    logf!("instalado: equipo {}", new.cfg.device_id);
    Ok(())
}

pub fn is_installed() -> bool {
    data_dir().join("device.json").exists()
}

pub fn uninstall() -> Result<(), String> {
    if let Err(e) = device::notify_uninstall(&data_dir()) {
        logf!("desinstalación: no se pudo avisar al servidor: {e}");
    }
    std::fs::remove_dir_all(data_dir()).map_err(|e| e.to_string())
}

struct Host;

impl ServiceHost for Host {
    fn apply_update(&self, exe: &[u8], version: &str) -> Result<(), String> {
        std::fs::write(data_dir().join("OpenConnect.updated"), exe).map_err(|e| e.to_string())?;
        logf!("actualizado a {version} (simulado)");
        Ok(())
    }
    fn apply_brand(
        &self,
        b: &crate::brand::Brand,
        icon: Option<&std::path::Path>,
    ) -> Result<(), String> {
        logf!(
            "marca aplicada: {} (ícono: {})",
            b.name,
            icon.map(|p| p.display().to_string())
                .unwrap_or("el de siempre".into())
        );
        Ok(())
    }
    fn send_sas(&self) -> Result<(), String> {
        logf!("Ctrl+Alt+Supr (simulado)");
        Ok(())
    }
    fn console_user(&self) -> Option<String> {
        std::env::var("USER").ok()
    }
    fn list_processes(&self) -> Result<crate::processes::Snapshot, String> {
        proc_list()
    }
    fn kill_process(
        &self,
        pid: u32,
        started: i64,
    ) -> Result<crate::processes::Target, (crate::processes::KillError, crate::processes::Target)> {
        proc_kill(pid, started)
    }
    fn inventory(&self, server: &str) -> Result<crate::inventory::Inventory, String> {
        fake_inventory(server)
    }
    fn list_services(&self) -> Result<Vec<crate::inventory::ServiceInfo>, String> {
        Ok(fake_services().lock().map_err(|e| e.to_string())?.clone())
    }
    fn service_action(
        &self,
        name: &str,
        action: crate::inventory::Action,
    ) -> Result<crate::inventory::State, crate::inventory::ServiceError> {
        fake_service_action(name, action)
    }
    fn spawn_shell(&self, _kind: &str) -> Result<crate::terminal::Shell, String> {
        // En las pruebas, «powershell» y «cmd» son sh.
        let (output, out_w) = std::io::pipe().map_err(|e| e.to_string())?;
        let err_w = out_w.try_clone().map_err(|e| e.to_string())?;
        let mut cmd = Command::new("sh");
        let child = cmd
            .stdin(Stdio::piped())
            .stdout(out_w)
            .stderr(err_w)
            .spawn()
            .map_err(|e| e.to_string())?;
        drop(cmd);
        Ok(crate::terminal::Shell {
            child,
            output,
            guard: Box::new(()),
            init: String::new(),
            mark_cmd: r#"printf '\036OC %s\n' "$PWD""#.to_string(),
        })
    }
    fn launch_helper(&self, job: &HelperJob) -> Result<(), LaunchError> {
        if std::env::var("HQ_FAKE_NO_USER").as_deref() == Ok("1") {
            return Err(LaunchError::NoUser);
        }
        let exe = std::env::current_exe().map_err(|e| LaunchError::Failed(e.to_string()))?;
        let mut child = Command::new(exe)
            .arg("--helper")
            .stdin(Stdio::piped())
            .spawn()
            .map_err(|e| LaunchError::Failed(e.to_string()))?;
        let json = serde_json::to_vec(job).map_err(|e| LaunchError::Failed(e.to_string()))?;
        let mut stdin = child
            .stdin
            .take()
            .ok_or(LaunchError::Failed("sin stdin".into()))?;
        stdin
            .write_all(&json)
            .map_err(|e| LaunchError::Failed(e.to_string()))?;
        drop(stdin);
        // El hijo sigue solo; se recoge en un hilo para no dejar zombis.
        std::thread::spawn(move || {
            let _ = child.wait();
        });
        Ok(())
    }
}

pub fn service_host() -> Arc<dyn ServiceHost> {
    Arc::new(Host)
}

pub fn run_service() -> Result<(), String> {
    let (_tx, rx) = watch::channel(false);
    device::service_loop(data_dir(), service_host(), rx)
}

// ---------- Procesos (simulados con /proc, para las pruebas) ----------

use crate::processes::{KillError, ProcessInfo, Snapshot, Summary, Target, cpu_percent};

/// Ticks del reloj del núcleo por segundo (casi siempre 100 en Linux).
const CLK_TCK: u64 = 100;

struct ProcStat {
    ppid: u32,
    name: String,
    cpu_ticks: u64,
    start_ticks: u64,
}

fn proc_stat(pid: u32) -> Option<ProcStat> {
    let s = std::fs::read_to_string(format!("/proc/{pid}/stat")).ok()?;
    let (head, rest) = s.rsplit_once(')')?;
    let name = head.split_once('(')?.1.to_string();
    let f: Vec<&str> = rest.split_whitespace().collect();
    // f[0] es el estado (campo 3): ppid=4, utime=14, stime=15, starttime=22.
    Some(ProcStat {
        ppid: f.get(1)?.parse().ok()?,
        name,
        cpu_ticks: f.get(11)?.parse::<u64>().ok()? + f.get(12)?.parse::<u64>().ok()?,
        start_ticks: f.get(19)?.parse().ok()?,
    })
}

fn boot_ms() -> i64 {
    std::fs::read_to_string("/proc/stat")
        .ok()
        .and_then(|s| s.lines().find_map(|l| l.strip_prefix("btime ").and_then(|v| v.trim().parse::<i64>().ok())))
        .map(|b| b * 1000)
        .unwrap_or(0)
}

fn started_ms(start_ticks: u64) -> i64 {
    boot_ms() + (start_ticks * 1000 / CLK_TCK) as i64
}

fn pids() -> Vec<u32> {
    std::fs::read_dir("/proc")
        .map(|d| d.flatten().filter_map(|e| e.file_name().to_str()?.parse().ok()).collect())
        .unwrap_or_default()
}

fn meminfo(key: &str) -> u64 {
    std::fs::read_to_string("/proc/meminfo")
        .ok()
        .and_then(|s| {
            s.lines().find_map(|l| {
                l.strip_prefix(key)?.trim().trim_end_matches("kB").trim().parse::<u64>().ok()
            })
        })
        .unwrap_or(0)
        * 1024
}

fn proc_list() -> Result<Snapshot, String> {
    let first: std::collections::HashMap<u32, (u64, u64)> = pids()
        .into_iter()
        .filter_map(|p| proc_stat(p).map(|s| (p, (s.start_ticks, s.cpu_ticks))))
        .collect();
    let t0 = std::time::Instant::now();
    std::thread::sleep(std::time::Duration::from_millis(500));
    let elapsed = t0.elapsed().as_millis() as u64 * CLK_TCK / 1000;
    let cpus = std::thread::available_parallelism().map(|n| n.get() as u32).unwrap_or(1);
    let mut processes = Vec::new();
    let mut total = 0;
    for pid in pids() {
        let Some(st) = proc_stat(pid) else { continue };
        let used = match first.get(&pid) {
            Some(&(start, ticks)) if start == st.start_ticks => st.cpu_ticks.saturating_sub(ticks),
            _ => 0,
        };
        total += used;
        let rss = std::fs::read_to_string(format!("/proc/{pid}/statm"))
            .ok()
            .and_then(|s| s.split_whitespace().nth(1)?.parse::<u64>().ok())
            .unwrap_or(0)
            * 4096;
        let uid = std::fs::read_to_string(format!("/proc/{pid}/status"))
            .ok()
            .and_then(|s| s.lines().find_map(|l| Some(l.strip_prefix("Uid:")?.split_whitespace().next()?.to_string())))
            .unwrap_or_default();
        processes.push(ProcessInfo {
            pid,
            ppid: st.ppid,
            name: st.name,
            path: std::fs::read_link(format!("/proc/{pid}/exe"))
                .map(|p| p.display().to_string())
                .unwrap_or_default(),
            user: if uid.is_empty() { uid } else { format!("uid {uid}") },
            session: -1,
            memory: rss,
            cpu: cpu_percent(used, elapsed, cpus),
            started: started_ms(st.start_ticks),
        });
    }
    let mem_total = meminfo("MemTotal:");
    Ok(Snapshot {
        processes,
        summary: Summary {
            cpu: cpu_percent(total, elapsed, cpus),
            mem_used: mem_total.saturating_sub(meminfo("MemAvailable:")),
            mem_total,
            cpus,
        },
    })
}

fn proc_kill(pid: u32, started: i64) -> Result<Target, (KillError, Target)> {
    let Some(st) = proc_stat(pid) else {
        return Err((KillError::NotFound, Target::default()));
    };
    let t = Target {
        name: st.name.clone(),
        path: std::fs::read_link(format!("/proc/{pid}/exe"))
            .map(|p| p.display().to_string())
            .unwrap_or_default(),
    };
    // Tolerancia de un tick: started se calcula con btime, que tiene resolución de 1 s.
    if started != 0 && (started_ms(st.start_ticks) - started).abs() > 1000 {
        return Err((KillError::NotFound, t));
    }
    if pid == 1 {
        return Err((KillError::Critical, t));
    }
    if pid == std::process::id() {
        return Err((KillError::Denied, t));
    }
    match Command::new("kill").arg("-KILL").arg(pid.to_string()).status() {
        Ok(s) if s.success() => Ok(t),
        Ok(_) => Err((KillError::Denied, t)),
        Err(e) => Err((KillError::Failed(e.to_string()), t)),
    }
}

// ---------- Inventario y servicios (simulados, para las pruebas) ----------

fn fake_inventory(server: &str) -> Result<crate::inventory::Inventory, String> {
    use crate::inventory::{Antivirus, Disk, Inventory};
    let uptime_ms = std::fs::read_to_string("/proc/uptime")
        .ok()
        .and_then(|s| s.split_whitespace().next()?.parse::<f64>().ok())
        .map(|s| (s * 1000.0) as i64)
        .unwrap_or(0);
    let now = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0);
    let cpu = std::fs::read_to_string("/proc/cpuinfo")
        .ok()
        .and_then(|s| s.lines().find_map(|l| Some(l.strip_prefix("model name")?.split_once(':')?.1.trim().to_string())))
        .unwrap_or_default();
    Ok(Inventory {
        os: "Windows 11 Pro (simulado)".into(),
        os_version: "24H2".into(),
        os_build: "26100.1".into(),
        model: "Equipo de prueba".into(),
        cpu,
        cores: std::thread::available_parallelism().map(|n| n.get() as u32).unwrap_or(1),
        ram: meminfo("MemTotal:"),
        disks: vec![Disk { drive: "C:".into(), total: 256 << 30, free: 100 << 30 }],
        antivirus: vec![Antivirus { name: "Windows Defender".into(), enabled: true, up_to_date: true }],
        boot: now - uptime_ms,
        local_ip: crate::inventory::local_ip(server),
    })
}

fn fake_services() -> &'static std::sync::Mutex<Vec<crate::inventory::ServiceInfo>> {
    use crate::inventory::{ServiceInfo, StartType, State};
    static S: std::sync::OnceLock<std::sync::Mutex<Vec<ServiceInfo>>> = std::sync::OnceLock::new();
    S.get_or_init(|| {
        let s = |name: &str, display: &str, state, start| ServiceInfo {
            name: name.into(),
            display: display.into(),
            state,
            start,
            pid: if state == State::Running { 100 } else { 0 },
        };
        std::sync::Mutex::new(vec![
            s("OpenConnect", "Open Connect", State::Running, StartType::Auto),
            s("Spooler", "Cola de impresión", State::Running, StartType::Auto),
            s("wuauserv", "Windows Update", State::Stopped, StartType::Manual),
            s("Fax", "Fax", State::Stopped, StartType::Disabled),
        ])
    })
}

fn fake_service_action(
    name: &str,
    action: crate::inventory::Action,
) -> Result<crate::inventory::State, crate::inventory::ServiceError> {
    use crate::inventory::{Action, ServiceError, StartType, State};
    if name.eq_ignore_ascii_case("OpenConnect") && action != Action::Start {
        return Err(ServiceError::Protected);
    }
    let mut list = fake_services().lock().map_err(|e| ServiceError::Failed(e.to_string()))?;
    let s = list.iter_mut().find(|s| s.name.eq_ignore_ascii_case(name)).ok_or(ServiceError::NotFound)?;
    if action != Action::Stop && s.start == StartType::Disabled {
        return Err(ServiceError::Disabled);
    }
    s.state = if action == Action::Stop { State::Stopped } else { State::Running };
    s.pid = if s.state == State::Running { 200 } else { 0 };
    Ok(s.state)
}
