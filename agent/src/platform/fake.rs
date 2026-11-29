//! Plataforma de prueba para Linux: acepta el permiso sola (salvo con
//! SOPORTE_DENY=1), envía imágenes sintéticas e imprime la entrada recibida.
//! Sirve para probar la red del agente Rust contra el servidor real sin Windows.
//! El portapapeles es un archivo (SOPORTE_CLIPBOARD_FILE): lo que el técnico pega se
//! escribe ahí y lo que se escribe ahí es «lo que copió el usuario».

use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use tokio::sync::mpsc;

use crate::frame::Frame;
use crate::logf;
use crate::protocol::Action;
use crate::session::{FrameTx, Platform};

pub struct FakePlatform {
    /// Último texto del portapapeles (lo puesto por el técnico no se devuelve).
    clip: Arc<Mutex<String>>,
}

impl FakePlatform {
    pub fn new() -> Self {
        FakePlatform {
            clip: Arc::new(Mutex::new(String::new())),
        }
    }
}

fn clip_file() -> Option<std::path::PathBuf> {
    std::env::var_os("SOPORTE_CLIPBOARD_FILE").map(Into::into)
}

impl Platform for FakePlatform {
    fn hostname(&self) -> String {
        "RUST-FAKE".into()
    }
    fn username(&self) -> String {
        std::env::var("USER").unwrap_or_else(|_| "prueba".into())
    }
    fn ask_consent(&self) -> bool {
        std::env::var("SOPORTE_DENY").as_deref() != Ok("1")
    }
    fn start_capture(&self, tx: FrameTx, stop: Arc<AtomicBool>) -> (u32, u32) {
        let (w, h) = (640u32, 360u32);
        std::thread::spawn(move || {
            let mut n = 0u32;
            while !stop.load(Ordering::SeqCst) {
                let mut f = Frame::new(w, h);
                for y in 0..h {
                    for x in 0..w {
                        let i = ((y * w + x) * 4) as usize;
                        f.bgra[i] = 120;
                        f.bgra[i + 1] = (y * 255 / h) as u8;
                        f.bgra[i + 2] = (x * 255 / w) as u8;
                    }
                }
                f.draw_cursor(((n * 8) % w) as i32, (h / 2) as i32);
                if let Ok(j) = f.to_jpeg(70) {
                    let _ = tx.send(Arc::new(j));
                }
                n += 1;
                std::thread::sleep(Duration::from_millis(200));
            }
        });
        (w, h)
    }
    fn inject(&self, a: &Action) {
        match a {
            Action::Key { code, down, .. } => logf!(
                "entrada: tecla {code} {}",
                if *down { "abajo" } else { "arriba" }
            ),
            other => logf!("entrada: {other:?}"),
        }
    }
    fn release_all(&self) {}
    fn show_bar(&self, _cut: mpsc::UnboundedSender<()>) {
        logf!("barra de sesión activa (simulada)");
    }
    fn hide_bar(&self) {}
    fn show_indicator(&self, operator: Option<String>) {
        logf!("ícono de acceso desatendido (simulado): {operator:?}");
    }
    fn notify(&self, msg: &str) {
        logf!("aviso: {msg}");
    }
    fn clipboard_watch(&self, tx: mpsc::UnboundedSender<String>, stop: Arc<AtomicBool>) {
        let Some(path) = clip_file() else { return };
        let clip = self.clip.clone();
        // Lo que había antes de la sesión no se envía.
        *clip.lock().unwrap() = std::fs::read_to_string(&path).unwrap_or_default();
        std::thread::spawn(move || {
            while !stop.load(Ordering::SeqCst) {
                std::thread::sleep(Duration::from_millis(100));
                let Ok(now) = std::fs::read_to_string(&path) else {
                    continue;
                };
                let mut last = clip.lock().unwrap();
                if *last != now {
                    *last = now.clone();
                    let _ = tx.send(now);
                }
            }
        });
    }
    fn clipboard_set(&self, text: &str) {
        logf!("portapapeles: recibido del técnico ({} bytes)", text.len());
        if let Some(path) = clip_file() {
            *self.clip.lock().unwrap() = text.to_string();
            let _ = std::fs::write(path, text);
        }
    }
}
