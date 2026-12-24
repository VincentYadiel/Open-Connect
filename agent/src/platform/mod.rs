//! Implementación de `Platform` (y del acceso desatendido) según el sistema operativo.

#[cfg(not(windows))]
mod fake;
#[cfg(not(windows))]
mod fake_service;
#[cfg(windows)]
mod win;

#[cfg(not(windows))]
pub use fake::FakePlatform as Native;
#[cfg(not(windows))]
pub use fake_service::{EXIT_REJECTED, data_dir, install, is_installed, run_service, uninstall};
#[cfg(windows)]
pub use win::WinPlatform as Native;
#[cfg(windows)]
pub use win::service::{EXIT_REJECTED, data_dir, install, is_installed, run_service, uninstall};
