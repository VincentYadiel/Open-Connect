//! Plataforma Windows: captura (DXGI con respaldo GDI), entrada (SendInput) e
//! interfaz (ventana de permiso y barra de sesión activa).

mod capture;
mod clipboard;
mod desktop;
mod input;
pub mod service;
mod tray;
mod ui;

use std::sync::Arc;
use std::sync::atomic::AtomicBool;

use tokio::sync::mpsc;
use windows::Win32::UI::HiDpi::{
    DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2, SetProcessDpiAwarenessContext,
};

use crate::protocol::Action;
use crate::session::{FrameTx, Platform};

pub struct WinPlatform {
    input: input::Injector,
    bar: ui::Bar,
    tray: tray::Tray,
    clipboard: clipboard::Clipboard,
    /// Técnico conectado (para el texto del ícono del acceso desatendido).
    operator: std::sync::Mutex<Option<String>>,
}

impl WinPlatform {
    pub fn new() -> Self {
        // Coordenadas en píxeles físicos, aunque el cliente use escalado (125 %, 150 %…).
        unsafe {
            let _ = SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
        }
        WinPlatform {
            input: input::Injector::default(),
            bar: ui::Bar::default(),
            tray: tray::Tray::default(),
            clipboard: clipboard::Clipboard::default(),
            operator: std::sync::Mutex::new(None),
        }
    }
}

/// Deja solo los caracteres que el servidor acepta.
fn clean(s: &str, extra: &[char]) -> String {
    s.chars()
        .filter(|c| c.is_ascii_alphanumeric() || matches!(c, '-' | '_' | '.') || extra.contains(c))
        .take(60)
        .collect()
}

/// Nombre del equipo, con solo los caracteres que el servidor acepta.
pub(crate) fn hostname() -> String {
    let h = clean(&std::env::var("COMPUTERNAME").unwrap_or_default(), &[]);
    if h.is_empty() { "PC".into() } else { h }
}

/// Usuario de Windows, sin los símbolos que Windows prohíbe.
pub(crate) fn username() -> String {
    let u = std::env::var("USERNAME").unwrap_or_default();
    let u: String = u
        .chars()
        .filter(|c| !c.is_control() && !"\"/[]:|<>+=;,?*@".contains(*c))
        .take(60)
        .collect();
    if u.is_empty() { "usuario".into() } else { u }
}

impl Platform for WinPlatform {
    fn hostname(&self) -> String {
        hostname()
    }
    fn username(&self) -> String {
        username()
    }
    fn ask_consent(&self) -> bool {
        ui::ask_consent(&self.hostname())
    }
    fn start_capture(&self, tx: FrameTx, stop: Arc<AtomicBool>) -> (u32, u32) {
        capture::start(tx, stop)
    }
    fn inject(&self, a: &Action) {
        self.input.inject(a);
    }
    fn release_all(&self) {
        self.input.release_all();
    }
    fn show_bar(&self, cut: mpsc::UnboundedSender<()>) {
        self.bar.show(cut);
    }
    fn set_console(&self, present: bool, operator: Option<String>) {
        if operator.is_some() {
            *self.operator.lock().unwrap() = operator.clone();
            self.tray.set_text(&tray::tip_text(operator.as_deref()));
        }
        self.bar.set_console(present, operator);
    }
    fn show_indicator(&self, operator: Option<String>) {
        let mut cur = self.operator.lock().unwrap();
        if operator.is_some() {
            *cur = operator;
        }
        self.tray.show(tray::tip_text(cur.as_deref()));
    }
    fn hide_indicator(&self) {
        self.tray.hide();
    }
    fn hide_bar(&self) {
        self.bar.hide();
    }
    fn notify(&self, msg: &str) {
        ui::info(msg);
    }
    fn clipboard_watch(&self, tx: mpsc::UnboundedSender<String>, stop: Arc<AtomicBool>) {
        self.clipboard.watch(tx, stop);
    }
    fn clipboard_set(&self, text: &str) {
        self.clipboard.set(text);
    }
}
