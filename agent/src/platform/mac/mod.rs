//! Plataforma macOS: captura (ScreenCaptureKit), entrada (Core Graphics) e interfaz
//! (aviso de permiso y barra de sesión activa). Por ahora solo la sesión con código: el
//! acceso desatendido no está (ver `service`).

mod capture;
pub mod ffi;
mod input;
mod keys;
mod panes;
pub mod service;

use std::sync::atomic::{AtomicBool, AtomicI64, Ordering};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use tokio::sync::mpsc;

use crate::logf;
use crate::protocol::{Action, MAX_CLIPBOARD_TEXT};
use crate::screens::Screens;
use crate::session::{CaptureEvent, FrameTx, Platform};

static CUT_TX: Mutex<Option<mpsc::UnboundedSender<()>>> = Mutex::new(None);

pub struct MacPlatform {
    input: input::Injector,
    screens: Arc<Mutex<Screens>>,
    bar: Mutex<Bar>,
    /// Contador del portapapeles ya visto (lo que puso el técnico no se devuelve).
    clip: Arc<AtomicI64>,
}

#[derive(Default)]
struct Bar {
    shown: bool,
    text: Option<String>,
}

/// macOS exige que las ventanas estén en el hilo principal: ahí queda la interfaz, y el
/// agente corre en otro.
pub fn run_app(body: extern "C" fn()) {
    unsafe { ffi::oc_run_app(body) }
}

impl MacPlatform {
    pub fn new() -> Self {
        let screens = Arc::new(Mutex::new(Screens::default()));
        MacPlatform {
            input: input::Injector::new(screens.clone()),
            screens,
            bar: Mutex::default(),
            clip: Arc::new(AtomicI64::new(0)),
        }
    }
}

extern "C" fn cut() {
    logf!("el usuario pulsó Cortar");
    if let Some(tx) = CUT_TX.lock().unwrap().as_ref() {
        let _ = tx.send(());
    }
}

/// Comprueba los permisos de macOS **antes** de usar el código (sirve una sola vez, y
/// macOS obliga a abrir de nuevo el programa para que valga el de la pantalla). Si falta
/// alguno, guía al usuario y vuelve a abrir el programa. False = canceló.
pub fn ensure_permissions() -> bool {
    let screen = ffi::oc_screen_allowed(false);
    let input = ffi::oc_input_allowed(false);
    logf!("permisos: pantalla {screen}, accesibilidad {input}");
    if screen && input {
        return true;
    }
    // Estos pedidos agregan el programa a las listas de Ajustes.
    if !screen {
        ffi::oc_screen_allowed(true);
    }
    if !input {
        ffi::oc_input_allowed(true);
    }
    let names = panes::names(
        ffi::oc_os_version(),
        ffi::oc_lang_es(),
        ffi::oc_lang_spain(),
    );
    let settings = names.settings;
    let mut missing = Vec::new();
    if !screen {
        missing.push(format!("•  {}", names.screen));
    }
    if !input {
        missing.push(format!("•  {}", names.input));
    }
    let name = crate::brand::name();
    let text = tr!(
        format!(
            "macOS pide que actives estos permisos en {settings}:\n\n\
             {}\n\n\
             Activa el interruptor de {name} en cada uno, vuelve acá y pulsa «Ya los activé». \
             Si macOS ofrece «Salir y volver a abrir», elige «Más tarde».",
            missing.join("\n")
        ),
        format!(
            "macOS needs you to turn on these permissions in {settings}:\n\n\
             {}\n\n\
             Turn on the {name} switch in each one, come back here and click \"I turned them on\". \
             If macOS offers \"Quit & Reopen\", choose \"Later\".",
            missing.join("\n")
        )
    );
    let text = match names.warning {
        Some(w) if !input => format!("{text}\n\n{w}"),
        _ => text,
    };
    let title = tr!("Faltan permisos de macOS", "macOS permissions needed");
    let buttons = tr!(
        ["Abrir Ajustes", "Ya los activé", "Cancelar"],
        ["Open Settings", "I turned them on", "Cancel"]
    );
    // Accesibilidad vale enseguida: si solo falta esa, al activarla el aviso se cierra
    // solo y la sesión sigue. La de la pantalla recién vale al abrir de nuevo.
    let waiting = Arc::new(AtomicBool::new(true));
    if screen {
        let w = waiting.clone();
        std::thread::spawn(move || {
            while w.load(Ordering::SeqCst) {
                std::thread::sleep(Duration::from_secs(1));
                if ffi::oc_input_allowed(false) {
                    ffi::oc_alert_close();
                }
            }
        });
    }
    let ok = loop {
        let pressed = ffi::alert(title, &text, &buttons);
        if screen && ffi::oc_input_allowed(false) {
            logf!("permisos: accesibilidad activada");
            break true;
        }
        match pressed {
            None => {}
            Some(0) => {
                let pane = if !ffi::oc_screen_allowed(false) {
                    "Privacy_ScreenCapture"
                } else {
                    "Privacy_Accessibility"
                };
                ffi::open_url(&format!(
                    "x-apple.systempreferences:com.apple.preference.security?{pane}"
                ));
                std::thread::sleep(Duration::from_secs(1));
            }
            Some(1) => {
                logf!("permisos: se vuelve a abrir");
                relaunch();
                break false;
            }
            Some(_) => {
                logf!("permisos: el usuario canceló");
                break false;
            }
        }
    };
    waiting.store(false, Ordering::SeqCst);
    ok
}

/// Los datos de conexión que el servidor dejó en la app. La ruta es la de
/// server/internal/macapp: la firma de Apple la deja afuera, así que no la rompe.
pub fn data_file() -> Option<std::path::PathBuf> {
    let app = ffi::bundle_path();
    let p = std::path::Path::new(&app).join("Contents/Resources/en.lproj/locversion.plist");
    (!app.is_empty() && p.exists()).then_some(p)
}

/// Abre otra copia del programa con los mismos datos.
fn relaunch() {
    let app = ffi::bundle_path();
    let args: Vec<_> = std::env::args_os().skip(1).collect();
    let r = if app.is_empty() {
        std::env::current_exe()
            .and_then(|exe| std::process::Command::new(exe).args(&args).spawn())
            .map(|_| ())
    } else {
        std::process::Command::new("/usr/bin/open")
            .arg("-n")
            .arg(&app)
            .arg("--args")
            .args(&args)
            .status()
            .map(|_| ())
    };
    if let Err(e) = r {
        logf!("no se pudo volver a abrir: {e}");
    }
}

fn bar_text(present: bool, operator: Option<&str>) -> String {
    let brand = crate::brand::name();
    match (present, operator) {
        (true, Some(name)) => tr!(
            format!("{brand}  ·  {name} está conectado a tu equipo"),
            format!("{brand}  ·  {name} is connected to your computer")
        ),
        (true, None) => tr!(
            format!("{brand}  ·  Un técnico está conectado a tu equipo"),
            format!("{brand}  ·  A technician is connected to your computer")
        ),
        (false, _) => tr!(
            format!("{brand}  ·  Sesión de soporte activa"),
            format!("{brand}  ·  Support session active")
        ),
    }
}

impl Platform for MacPlatform {
    fn hostname(&self) -> String {
        let h: String = ffi::hostname()
            .chars()
            .filter(|c| c.is_ascii_alphanumeric() || matches!(c, '-' | '_' | '.'))
            .take(60)
            .collect();
        if h.is_empty() { "Mac".into() } else { h }
    }
    fn username(&self) -> String {
        let u: String = std::env::var("USER")
            .unwrap_or_default()
            .chars()
            .filter(|c| !c.is_control() && !"\"/[]:|<>+=;,?*@".contains(*c))
            .take(60)
            .collect();
        if u.is_empty() { "usuario".into() } else { u }
    }
    fn ask_consent(&self) -> bool {
        // Pruebas sin nadie delante; no existe en las versiones publicadas.
        #[cfg(debug_assertions)]
        if std::env::var("SOPORTE_CONSENT").as_deref() == Ok("1") {
            return true;
        }
        let host = self.hostname();
        let title = tr!(
            "¿Permites el acceso a tu equipo?",
            "Do you allow access to your computer?"
        );
        let text = tr!(
            format!(
                "Un técnico de soporte quiere VER y CONTROLAR la pantalla de este equipo ({host}).\n\n\
                 Acepta solo si tú pediste esta ayuda.\n\n\
                 Mientras dure la sesión verás una barra arriba de la pantalla con un botón \
                 «Cortar» para terminarla cuando quieras."
            ),
            format!(
                "A support technician wants to SEE and CONTROL this computer's screen ({host}).\n\n\
                 Accept only if you asked for this help.\n\n\
                 During the session you will see a bar at the top of the screen with an \
                 \"End\" button to stop it whenever you want."
            )
        );
        // El primer botón es el de Intro: «No permitir».
        let buttons = tr!(["No permitir", "Permitir"], ["Don't Allow", "Allow"]);
        ffi::alert(title, &text, &buttons) == Some(1)
    }
    fn start_capture(
        &self,
        tx: FrameTx,
        stop: Arc<AtomicBool>,
        events: mpsc::UnboundedSender<CaptureEvent>,
    ) -> (u32, u32) {
        capture::start(tx, stop, events, self.screens.clone())
    }
    fn screens(&self) -> Option<Screens> {
        Some(self.screens.lock().unwrap().clone())
    }
    fn select_screen(&self, index: i32) -> bool {
        self.screens.lock().unwrap().select(index)
    }
    fn inject(&self, a: &Action) {
        self.input.inject(a);
    }
    fn release_all(&self) {
        self.input.release_all();
    }
    fn show_bar(&self, tx: mpsc::UnboundedSender<()>) {
        *CUT_TX.lock().unwrap() = Some(tx);
        let mut b = self.bar.lock().unwrap();
        let text = b.text.take().unwrap_or_else(|| bar_text(false, None));
        ffi::bar_show(&text, tr!("Cortar", "End"), cut);
        b.shown = true;
        // La captura empieza de nuevo para no mostrar la barra.
        if ffi::oc_can_exclude() {
            capture::WINDOWS.fetch_add(1, Ordering::SeqCst);
        }
    }
    fn set_console(&self, present: bool, operator: Option<String>) {
        let text = bar_text(present, operator.as_deref());
        let mut b = self.bar.lock().unwrap();
        if b.shown {
            ffi::bar_text(&text);
        } else {
            b.text = Some(text);
        }
    }
    fn hide_bar(&self) {
        self.bar.lock().unwrap().shown = false;
        ffi::oc_bar_hide();
    }
    fn notify(&self, msg: &str) {
        ffi::alert(crate::brand::name(), msg, &[tr!("Aceptar", "OK")]);
    }
    fn clipboard_watch(&self, tx: mpsc::UnboundedSender<String>, stop: Arc<AtomicBool>) {
        let seen = self.clip.clone();
        // Lo que había antes de la sesión no se envía.
        seen.store(ffi::oc_clip_count(), Ordering::SeqCst);
        std::thread::spawn(move || {
            while !stop.load(Ordering::SeqCst) {
                std::thread::sleep(Duration::from_millis(250));
                let n = ffi::oc_clip_count();
                if seen.swap(n, Ordering::SeqCst) == n {
                    continue;
                }
                match ffi::clip_get(MAX_CLIPBOARD_TEXT) {
                    Ok(t) if !t.is_empty() => {
                        let _ = tx.send(t);
                    }
                    Err(n) if n > 0 => {
                        logf!("portapapeles: texto de {n} bytes, más que el máximo: no se envía")
                    }
                    _ => {}
                }
            }
        });
    }
    fn clipboard_set(&self, text: &str) {
        match ffi::clip_set(text) {
            Some(n) => {
                self.clip.store(n, Ordering::SeqCst);
                logf!("portapapeles: recibido del técnico ({} bytes)", text.len());
            }
            None => logf!("portapapeles: no se pudo escribir"),
        }
    }
}
