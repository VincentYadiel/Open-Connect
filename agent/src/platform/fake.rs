//! Plataforma de prueba para Linux: acepta el permiso sola (salvo con
//! SOPORTE_DENY=1), envía imágenes sintéticas e imprime la entrada recibida.
//! Sirve para probar la red del agente Rust contra el servidor real sin Windows.
//! El portapapeles es un archivo (SOPORTE_CLIPBOARD_FILE): lo que el técnico pega se
//! escribe ahí y lo que se escribe ahí es «lo que copió el usuario».
//! SOPORTE_FAKE_SCREENS=N (1-4) simula N pantallas lado a lado (640×360, 480×360…).

use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use tokio::sync::mpsc;

use crate::frame::Frame;
use crate::logf;
use crate::protocol::Action;
use crate::screens::{Screen, Screens, to_pixel};
use crate::session::{CaptureEvent, FrameTx, Platform};

pub struct FakePlatform {
    /// Último texto del portapapeles (lo puesto por el técnico no se devuelve).
    clip: Arc<Mutex<String>>,
    screens: Arc<Mutex<Screens>>,
}

impl FakePlatform {
    pub fn new() -> Self {
        let n: i32 = std::env::var("SOPORTE_FAKE_SCREENS")
            .ok()
            .and_then(|v| v.parse().ok())
            .unwrap_or(1)
            .clamp(1, 4);
        let mut list = Vec::new();
        let mut x = 0;
        for i in 0..n {
            let w = if i % 2 == 0 { 640 } else { 480 };
            list.push(Screen {
                x,
                y: 0,
                width: w,
                height: 360,
                primary: i == 0,
            });
            x += w;
        }
        FakePlatform {
            clip: Arc::new(Mutex::new(String::new())),
            screens: Arc::new(Mutex::new(Screens::new(list))),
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
    fn start_capture(
        &self,
        tx: FrameTx,
        stop: Arc<AtomicBool>,
        events: mpsc::UnboundedSender<CaptureEvent>,
    ) -> (u32, u32) {
        let screens = self.screens.clone();
        let view = |s: &Screens| s.view().unwrap_or_default();
        let first = view(&screens.lock().unwrap());
        std::thread::spawn(move || {
            let mut n = 0u32;
            let mut generation = screens.lock().unwrap().generation;
            let (mut w, mut h) = (first.w as u32, first.h as u32);
            while !stop.load(Ordering::SeqCst) {
                {
                    let s = screens.lock().unwrap();
                    if s.generation != generation {
                        generation = s.generation;
                        let v = view(&s);
                        (w, h) = (v.w as u32, v.h as u32);
                        let _ = events.send(CaptureEvent::Size(w, h));
                    }
                }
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
        (first.w as u32, first.h as u32)
    }
    fn screens(&self) -> Option<Screens> {
        Some(self.screens.lock().unwrap().clone())
    }
    fn select_screen(&self, index: i32) -> bool {
        self.screens.lock().unwrap().select(index)
    }
    fn inject(&self, a: &Action) {
        match a {
            Action::Key { code, down, .. } => logf!(
                "entrada: tecla {code} {}",
                if *down { "abajo" } else { "arriba" }
            ),
            Action::MouseMove { x, y } | Action::MouseButton { x, y, .. } => {
                let view = self.screens.lock().unwrap().view().unwrap_or_default();
                let (px, py) = to_pixel(*x, *y, view);
                logf!("entrada: {a:?} → píxel ({px}, {py})");
            }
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
