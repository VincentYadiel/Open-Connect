//! Idioma de lo que ve el usuario del equipo (aviso de permiso, barra, ícono junto al
//! reloj, avisos y la entrada en Aplicaciones): español si Windows está en español; si
//! no, inglés. Lo que le llega al técnico (errores de archivos, por ejemplo) sigue en
//! español: la consola lo traduce a su propio idioma.

use std::sync::OnceLock;

static ES: OnceLock<bool> = OnceLock::new();

pub fn es() -> bool {
    *ES.get_or_init(detect)
}

#[cfg(windows)]
fn detect() -> bool {
    // LANGID: los 10 bits bajos son el idioma principal (0x0a = español).
    let id = unsafe { windows::Win32::Globalization::GetUserDefaultUILanguage() };
    id & 0x3ff == 0x0a
}

#[cfg(target_os = "macos")]
fn detect() -> bool {
    crate::platform::mac::ffi::oc_lang_es()
}

// En Linux (pruebas): LC_ALL, LC_MESSAGES o LANG; sin ninguna (o C/POSIX),
// español.
#[cfg(not(any(windows, target_os = "macos")))]
fn detect() -> bool {
    let neutral = |v: &str| v.is_empty() || v == "C" || v.starts_with("C.") || v == "POSIX";
    ["LC_ALL", "LC_MESSAGES", "LANG"]
        .iter()
        .find_map(|k| std::env::var(k).ok().filter(|v| !neutral(v)))
        .is_none_or(|v| v.starts_with("es"))
}

/// tr!("texto en español", "English text"): el del idioma del equipo.
#[macro_export]
macro_rules! tr {
    ($es:expr, $en:expr $(,)?) => {
        if $crate::lang::es() { $es } else { $en }
    };
}
