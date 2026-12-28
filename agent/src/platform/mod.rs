//! Implementación de `Platform` (y del acceso desatendido) según el sistema operativo.

#[cfg(not(any(windows, target_os = "macos")))]
mod fake;
#[cfg(not(any(windows, target_os = "macos")))]
mod fake_service;
#[cfg(target_os = "macos")]
pub mod mac;
#[cfg(windows)]
mod win;

#[cfg(not(any(windows, target_os = "macos")))]
pub use fake::FakePlatform as Native;
#[cfg(not(any(windows, target_os = "macos")))]
pub use fake_service::{EXIT_REJECTED, data_dir, install, is_installed, run_service, uninstall};
#[cfg(target_os = "macos")]
pub use mac::MacPlatform as Native;
#[cfg(target_os = "macos")]
pub use mac::service::{EXIT_REJECTED, data_dir, install, is_installed, run_service, uninstall};
#[cfg(windows)]
pub use win::WinPlatform as Native;
#[cfg(windows)]
pub use win::service::{EXIT_REJECTED, data_dir, install, is_installed, run_service, uninstall};
