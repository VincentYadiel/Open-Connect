//! Seguir el escritorio de entrada (Default ↔ Winlogon).
//!
//! La pantalla de inicio de sesión, la de bloqueo y el UAC viven en el escritorio
//! `Winlogon`; el del usuario es `Default`. Un hilo solo ve y controla el escritorio al
//! que está enganchado, así que los hilos de captura y de entrada llaman a `follow()`
//! antes de trabajar. Solo funciona con los permisos de SYSTEM (el auxiliar que lanza
//! el servicio cuando nadie inició sesión); como usuario, abrir `Winlogon` falla y no
//! pasa nada.

use windows::Win32::Foundation::HANDLE;
use windows::Win32::System::StationsAndDesktops::{
    CloseDesktop, DESKTOP_ACCESS_FLAGS, DESKTOP_CONTROL_FLAGS, GetThreadDesktop,
    GetUserObjectInformationW, HDESK, OpenInputDesktop, SetThreadDesktop, UOI_NAME,
};
use windows::Win32::System::Threading::GetCurrentThreadId;

/// GENERIC_ALL sobre el escritorio (leer, escribir, enganchar y mandar entrada).
const DESKTOP_ALL: DESKTOP_ACCESS_FLAGS = DESKTOP_ACCESS_FLAGS(0x1000_0000);

fn name_of(h: HANDLE) -> Option<String> {
    let mut buf = [0u16; 64];
    let mut needed = 0u32;
    unsafe {
        GetUserObjectInformationW(
            h,
            UOI_NAME,
            Some(buf.as_mut_ptr().cast()),
            (buf.len() * 2) as u32,
            Some(&mut needed),
        )
        .ok()?;
    }
    let end = buf.iter().position(|&c| c == 0).unwrap_or(buf.len());
    Some(String::from_utf16_lossy(&buf[..end]))
}

/// Engancha este hilo al escritorio que hoy recibe la entrada, si es otro.
/// Devuelve `Some(nombre)` si cambió de escritorio.
pub fn follow() -> Option<String> {
    unsafe {
        let input = OpenInputDesktop(DESKTOP_CONTROL_FLAGS(0), false, DESKTOP_ALL).ok()?;
        let new_name = name_of(HANDLE(input.0));
        let cur = GetThreadDesktop(GetCurrentThreadId()).ok();
        let cur_name = cur.and_then(|c| name_of(HANDLE(c.0)));
        if new_name.is_none() || new_name == cur_name {
            let _ = CloseDesktop(input);
            return None;
        }
        if SetThreadDesktop(input).is_err() {
            let _ = CloseDesktop(input);
            return None;
        }
        // El identificador queda abierto mientras el hilo lo use; se libera el anterior
        // solo si lo abrimos nosotros (no el que Windows asignó al crear el hilo).
        release_previous(input);
        new_name
    }
}

thread_local! {
    static OWNED: std::cell::Cell<Option<isize>> = const { std::cell::Cell::new(None) };
}

fn release_previous(now: HDESK) {
    OWNED.with(|o| {
        if let Some(prev) = o.replace(Some(now.0 as isize)) {
            unsafe {
                let _ = CloseDesktop(HDESK(prev as *mut _));
            }
        }
    });
}
