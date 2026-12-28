//! Acceso desatendido en macOS: todavía no existe. El programa del código sigue de largo
//! y atiende la sesión pidiendo permiso.

use std::path::PathBuf;

use crate::overlay::Payload;

/// Igual que en Windows.
pub const EXIT_REJECTED: u32 = 4;

pub fn data_dir() -> PathBuf {
    PathBuf::from("/Library/Application Support/Open Connect")
}

fn unsupported() -> String {
    tr!(
        "el acceso permanente todavía no está disponible en Mac",
        "permanent access is not available on Mac yet"
    )
    .into()
}

pub fn install(_: &Payload) -> Result<(), String> {
    Err(unsupported())
}

pub fn is_installed() -> bool {
    false
}

pub fn uninstall() -> Result<(), String> {
    Err(unsupported())
}

pub fn run_service() -> Result<(), String> {
    Err(unsupported())
}
