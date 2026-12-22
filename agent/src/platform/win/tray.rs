//! Ícono discreto junto al reloj mientras un técnico está conectado por el acceso
//! desatendido. Sin menú ni ventanas: solo el ícono y su texto al pasar el mouse.

use std::sync::Mutex;

use windows::Win32::Foundation::{HWND, LPARAM, LRESULT, WPARAM};
use windows::Win32::System::LibraryLoader::GetModuleHandleW;
use windows::Win32::UI::Shell::*;
use windows::Win32::UI::WindowsAndMessaging::*;
use windows::core::{HSTRING, PCWSTR, w};

use crate::logf;

const ICON_ID: u32 = 1;

#[derive(Default)]
pub struct Tray {
    hwnd: Mutex<Option<isize>>,
}

pub fn tip_text(operator: Option<&str>) -> String {
    match operator {
        Some(name) => tr!(
            format!("{} · {name} está conectado a este equipo", crate::brand::name()),
            format!("{} · {name} is connected to this computer", crate::brand::name())
        ),
        None => tr!(
            format!("{} · Un técnico está conectado a este equipo", crate::brand::name()),
            format!("{} · A technician is connected to this computer", crate::brand::name())
        ),
    }
}

fn fill_tip(nid: &mut NOTIFYICONDATAW, text: &str) {
    let n = nid.szTip.len() - 1;
    for (i, c) in text.encode_utf16().take(n).enumerate() {
        nid.szTip[i] = c;
    }
}

impl Tray {
    pub fn show(&self, text: String) {
        if self.hwnd.lock().unwrap().is_some() {
            self.set_text(&text);
            return;
        }
        let (tx, rx) = std::sync::mpsc::channel::<isize>();
        std::thread::spawn(move || unsafe { tray_thread(tx, text) });
        if let Ok(h) = rx.recv()
            && h != 0
        {
            *self.hwnd.lock().unwrap() = Some(h);
        }
    }

    pub fn set_text(&self, text: &str) {
        let Some(h) = *self.hwnd.lock().unwrap() else {
            return;
        };
        let mut nid = NOTIFYICONDATAW {
            cbSize: size_of::<NOTIFYICONDATAW>() as u32,
            hWnd: HWND(h as *mut _),
            uID: ICON_ID,
            uFlags: NIF_TIP | NIF_SHOWTIP,
            ..Default::default()
        };
        fill_tip(&mut nid, text);
        unsafe {
            let _ = Shell_NotifyIconW(NIM_MODIFY, &nid);
        }
    }

    pub fn hide(&self) {
        if let Some(h) = self.hwnd.lock().unwrap().take() {
            unsafe {
                let _ = PostMessageW(Some(HWND(h as *mut _)), WM_CLOSE, WPARAM(0), LPARAM(0));
            }
        }
    }
}

unsafe fn tray_thread(tx: std::sync::mpsc::Sender<isize>, text: String) {
    unsafe {
        let hinst = GetModuleHandleW(None).unwrap_or_default();
        let class = w!("OpenConnectTray");
        let wc = WNDCLASSW {
            lpfnWndProc: Some(tray_proc),
            hInstance: hinst.into(),
            lpszClassName: class,
            ..Default::default()
        };
        RegisterClassW(&wc);
        // Ventana oculta: solo recibe los mensajes del ícono.
        let hwnd = match CreateWindowExW(
            WINDOW_EX_STYLE(0),
            class,
            &HSTRING::from(crate::brand::name()),
            WINDOW_STYLE(0),
            0,
            0,
            0,
            0,
            None,
            None,
            Some(hinst.into()),
            None,
        ) {
            Ok(h) => h,
            Err(e) => {
                logf!("no se pudo crear la ventana del ícono: {e}");
                let _ = tx.send(0);
                return;
            }
        };
        // Ícono de la marca propia (lo bajó el servicio), o el del programa.
        let icon = crate::brand::icon()
            .and_then(|p| {
                LoadImageW(
                    None,
                    &HSTRING::from(p.as_os_str()),
                    IMAGE_ICON,
                    GetSystemMetrics(SM_CXSMICON),
                    GetSystemMetrics(SM_CYSMICON),
                    LR_LOADFROMFILE,
                )
                .ok()
            })
            .map(|h| HICON(h.0))
            .map(Ok)
            .unwrap_or_else(|| LoadIconW(Some(hinst.into()), PCWSTR(1 as _)))
            .or_else(|_| LoadIconW(None, IDI_APPLICATION))
            .unwrap_or_default();
        let mut nid = NOTIFYICONDATAW {
            cbSize: size_of::<NOTIFYICONDATAW>() as u32,
            hWnd: hwnd,
            uID: ICON_ID,
            uFlags: NIF_ICON | NIF_TIP | NIF_SHOWTIP,
            hIcon: icon,
            ..Default::default()
        };
        fill_tip(&mut nid, &text);
        if !Shell_NotifyIconW(NIM_ADD, &nid).as_bool() {
            logf!("no se pudo mostrar el ícono junto al reloj");
        }
        let _ = tx.send(hwnd.0 as isize);

        let mut msg = MSG::default();
        while GetMessageW(&mut msg, None, 0, 0).into() {
            let _ = TranslateMessage(&msg);
            DispatchMessageW(&msg);
        }
    }
}

unsafe extern "system" fn tray_proc(
    hwnd: HWND,
    msg: u32,
    wparam: WPARAM,
    lparam: LPARAM,
) -> LRESULT {
    unsafe {
        match msg {
            WM_CLOSE => {
                let _ = DestroyWindow(hwnd);
                LRESULT(0)
            }
            WM_DESTROY => {
                let nid = NOTIFYICONDATAW {
                    cbSize: size_of::<NOTIFYICONDATAW>() as u32,
                    hWnd: hwnd,
                    uID: ICON_ID,
                    ..Default::default()
                };
                let _ = Shell_NotifyIconW(NIM_DELETE, &nid);
                PostQuitMessage(0);
                LRESULT(0)
            }
            _ => DefWindowProcW(hwnd, msg, wparam, lparam),
        }
    }
}
