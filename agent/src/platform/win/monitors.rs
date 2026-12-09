//! Pantallas conectadas (posición en el escritorio virtual y cuál es la principal).

use windows::Win32::Foundation::{LPARAM, RECT};
use windows::Win32::Graphics::Gdi::{
    EnumDisplayMonitors, GetMonitorInfoW, HDC, HMONITOR, MONITORINFO,
};
use windows::Win32::UI::WindowsAndMessaging::MONITORINFOF_PRIMARY;
use windows::core::BOOL;

use crate::screens::Screen;

/// Pantallas tal como las ve Windows (en píxeles físicos: el proceso es «per monitor
/// DPI aware»). Vacía si no se pudo preguntar.
pub fn list() -> Vec<Screen> {
    let mut out: Vec<Screen> = Vec::new();
    unsafe {
        let _ = EnumDisplayMonitors(
            None,
            None,
            Some(add),
            LPARAM(&mut out as *mut Vec<Screen> as isize),
        );
    }
    out
}

unsafe extern "system" fn add(m: HMONITOR, _: HDC, _: *mut RECT, data: LPARAM) -> BOOL {
    unsafe {
        let out = &mut *(data.0 as *mut Vec<Screen>);
        let mut mi = MONITORINFO {
            cbSize: std::mem::size_of::<MONITORINFO>() as u32,
            ..Default::default()
        };
        if GetMonitorInfoW(m, &mut mi).as_bool() {
            let r = mi.rcMonitor;
            out.push(Screen {
                x: r.left,
                y: r.top,
                width: r.right - r.left,
                height: r.bottom - r.top,
                primary: mi.dwFlags & MONITORINFOF_PRIMARY != 0,
            });
        }
    }
    true.into()
}
