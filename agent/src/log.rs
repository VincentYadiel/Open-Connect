//! Log mínimo a archivo (en Windows, %TEMP%\OpenConnect.log) o a stderr.
//! Nunca se registran el ticket, el token ni el contenido de la entrada de teclado.

use std::io::Write;
use std::sync::Mutex;
use std::time::{SystemTime, UNIX_EPOCH};

static SINK: Mutex<Option<std::fs::File>> = Mutex::new(None);

pub fn init() {
    if cfg!(windows)
        && let Ok(tmp) = std::env::var("TEMP")
    {
        let path = std::path::Path::new(&tmp).join("OpenConnect.log");
        if let Ok(f) = std::fs::OpenOptions::new()
            .create(true)
            .append(true)
            .open(path)
        {
            *SINK.lock().unwrap() = Some(f);
        }
    }
}

/// Log del servicio: ProgramData\Open Connect\service.log (solo SYSTEM y
/// Administradores pueden leerlo). Se recorta si pasa de 5 MB.
pub fn init_service() {
    if !cfg!(windows) {
        return;
    }
    let dir = std::path::PathBuf::from(
        std::env::var("ProgramData").unwrap_or_else(|_| r"C:\ProgramData".into()),
    )
    .join("Open Connect");
    let path = dir.join("service.log");
    if std::fs::metadata(&path).is_ok_and(|m| m.len() > 5 << 20) {
        let _ = std::fs::rename(&path, dir.join("service.old.log"));
    }
    if let Ok(f) = std::fs::OpenOptions::new()
        .create(true)
        .append(true)
        .open(path)
    {
        *SINK.lock().unwrap() = Some(f);
    }
}

pub fn line(msg: &str) {
    let t = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs())
        .unwrap_or(0);
    let text = format!("{t} {msg}\n");
    let mut g = SINK.lock().unwrap();
    match g.as_mut() {
        Some(f) => {
            let _ = f.write_all(text.as_bytes());
        }
        None => eprint!("{text}"),
    }
}

#[macro_export]
macro_rules! logf {
    ($($t:tt)*) => { $crate::log::line(&format!($($t)*)) };
}
