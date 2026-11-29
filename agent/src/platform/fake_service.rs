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

pub fn install(payload: &Payload) -> Result<(), String> {
    let p = super::Native::new();
    let cfg = device::enroll_and_save(payload, &p.hostname(), &p.username(), &data_dir())?;
    logf!("instalado: equipo {}", cfg.device_id);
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
