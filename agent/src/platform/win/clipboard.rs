//! Portapapeles de Windows (solo texto): pone lo que pega el técnico y avisa lo que
//! copia el usuario. Un hilo propio con una ventana oculta de solo mensajes es el
//! dueño del portapapeles y atiende sus mensajes enseguida: si no, un programa que
//! vacía el portapapeles se quedaría esperándolo.
//!
//! Nunca se registra el contenido, solo el tamaño.

use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::mpsc as smpsc;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use tokio::sync::mpsc;
use windows::Win32::Foundation::{GlobalFree, HANDLE, HGLOBAL, HWND, LPARAM, WPARAM};
use windows::Win32::System::DataExchange::{
    CloseClipboard, EmptyClipboard, GetClipboardData, GetClipboardSequenceNumber,
    IsClipboardFormatAvailable, OpenClipboard, SetClipboardData,
};
use windows::Win32::System::Memory::{
    GMEM_MOVEABLE, GlobalAlloc, GlobalLock, GlobalSize, GlobalUnlock,
};
use windows::Win32::UI::WindowsAndMessaging::{
    CreateWindowExW, DestroyWindow, DispatchMessageW, HWND_MESSAGE, MSG, MsgWaitForMultipleObjects,
    PM_REMOVE, PeekMessageW, PostMessageW, QS_ALLINPUT, TranslateMessage, WINDOW_EX_STYLE,
    WINDOW_STYLE, WM_APP,
};
use windows::core::w;

use crate::logf;
use crate::protocol::MAX_CLIPBOARD_TEXT;

/// Formato estándar de texto Unicode (CF_UNICODETEXT).
const CF_UNICODETEXT: u32 = 13;

/// Texto para poner y por dónde avisar que ya quedó puesto.
type SetCmd = (String, smpsc::Sender<()>);

#[derive(Default)]
pub struct Clipboard {
    /// Pedidos al hilo dueño de la ventana, y la ventana (para despertarlo).
    cmd: Mutex<Option<(smpsc::Sender<SetCmd>, isize)>>,
}

impl Clipboard {
    /// Arranca el hilo: manda por `tx` cada texto nuevo que copie el usuario (lo que
    /// había antes de la sesión, y lo que pone `set`, no se manda).
    pub fn watch(&self, tx: mpsc::UnboundedSender<String>, stop: Arc<AtomicBool>) {
        let (ctx, crx) = smpsc::channel::<SetCmd>();
        let (htx, hrx) = smpsc::channel::<isize>();
        std::thread::spawn(move || unsafe { run(tx, crx, htx, stop) });
        if let Ok(hwnd) = hrx.recv_timeout(Duration::from_secs(2)) {
            *self.cmd.lock().unwrap() = Some((ctx, hwnd));
        }
    }

    /// Pone `text` en el portapapeles (lo que pegó el técnico) y espera a que quede
    /// puesto: el Ctrl+V del técnico viene justo detrás y tiene que pegar esto.
    pub fn set(&self, text: &str) {
        let guard = self.cmd.lock().unwrap();
        let Some((c, hwnd)) = guard.as_ref() else {
            logf!("portapapeles: todavía no está activo");
            return;
        };
        let (done_tx, done_rx) = smpsc::channel();
        if c.send((text.to_string(), done_tx)).is_err() {
            return;
        }
        unsafe {
            let _ = PostMessageW(Some(HWND(*hwnd as _)), WM_APP, WPARAM(0), LPARAM(0));
        }
        if done_rx.recv_timeout(Duration::from_millis(500)).is_err() {
            logf!("portapapeles: el texto tardó en quedar puesto");
        }
    }
}

unsafe fn run(
    tx: mpsc::UnboundedSender<String>,
    crx: smpsc::Receiver<SetCmd>,
    htx: smpsc::Sender<isize>,
    stop: Arc<AtomicBool>,
) {
    unsafe {
        let hwnd = match CreateWindowExW(
            WINDOW_EX_STYLE(0),
            w!("STATIC"),
            w!(""),
            WINDOW_STYLE(0),
            0,
            0,
            0,
            0,
            Some(HWND_MESSAGE),
            None,
            None,
            None,
        ) {
            Ok(h) => h,
            Err(e) => {
                logf!("portapapeles: no se pudo crear la ventana: {e}");
                return;
            }
        };
        let _ = htx.send(hwnd.0 as isize);
        let mut last = GetClipboardSequenceNumber();
        while !stop.load(Ordering::SeqCst) {
            // Despierta enseguida si llega un mensaje; si no, cada 250 ms.
            let _ = MsgWaitForMultipleObjects(None, false, 250, QS_ALLINPUT);
            let mut msg = MSG::default();
            while PeekMessageW(&mut msg, None, 0, 0, PM_REMOVE).as_bool() {
                let _ = TranslateMessage(&msg);
                DispatchMessageW(&msg);
            }
            while let Ok((text, done)) = crx.try_recv() {
                if set_text(hwnd, &text) {
                    last = GetClipboardSequenceNumber();
                    logf!("portapapeles: recibido del técnico ({} bytes)", text.len());
                }
                let _ = done.send(());
            }
            let seq = GetClipboardSequenceNumber();
            if seq != last {
                last = seq;
                if let Some(t) = get_text(hwnd)
                    && !t.is_empty()
                {
                    let _ = tx.send(t);
                }
            }
        }
        let _ = DestroyWindow(hwnd);
    }
}

/// Abre el portapapeles; si otro programa lo tiene, reintenta un momento.
unsafe fn open(hwnd: HWND) -> bool {
    for _ in 0..10 {
        if unsafe { OpenClipboard(Some(hwnd)) }.is_ok() {
            return true;
        }
        std::thread::sleep(Duration::from_millis(20));
    }
    logf!("portapapeles: ocupado por otro programa");
    false
}

unsafe fn set_text(hwnd: HWND, text: &str) -> bool {
    // Windows usa CRLF; el navegador, LF.
    let crlf = text.replace("\r\n", "\n").replace('\n', "\r\n");
    let wide: Vec<u16> = crlf.encode_utf16().chain(std::iter::once(0)).collect();
    unsafe {
        if !open(hwnd) {
            return false;
        }
        let ok = put(&wide);
        let _ = CloseClipboard();
        ok
    }
}

unsafe fn put(wide: &[u16]) -> bool {
    unsafe {
        if EmptyClipboard().is_err() {
            return false;
        }
        let Ok(h) = GlobalAlloc(GMEM_MOVEABLE, wide.len() * 2) else {
            return false;
        };
        let p = GlobalLock(h) as *mut u16;
        if p.is_null() {
            let _ = GlobalFree(Some(h));
            return false;
        }
        std::ptr::copy_nonoverlapping(wide.as_ptr(), p, wide.len());
        let _ = GlobalUnlock(h);
        // Si sale bien, la memoria pasa a ser del sistema.
        if SetClipboardData(CF_UNICODETEXT, Some(HANDLE(h.0))).is_err() {
            let _ = GlobalFree(Some(h));
            logf!("portapapeles: no se pudo escribir");
            return false;
        }
        true
    }
}

unsafe fn get_text(hwnd: HWND) -> Option<String> {
    unsafe {
        if IsClipboardFormatAvailable(CF_UNICODETEXT).is_err() || !open(hwnd) {
            return None;
        }
        let out = read();
        let _ = CloseClipboard();
        match out {
            Some(t) if t.len() > MAX_CLIPBOARD_TEXT => {
                logf!(
                    "portapapeles: texto de {} bytes, más que el máximo: no se envía",
                    t.len()
                );
                None
            }
            other => other,
        }
    }
}

unsafe fn read() -> Option<String> {
    unsafe {
        let h = GetClipboardData(CF_UNICODETEXT).ok()?;
        let g = HGLOBAL(h.0);
        let size = GlobalSize(g);
        // UTF-16: hasta 2 bytes por cada byte UTF-8 permitido (y el NUL final).
        if size > MAX_CLIPBOARD_TEXT * 2 + 2 {
            logf!("portapapeles: texto de {size} bytes, más que el máximo: no se envía");
            return None;
        }
        let p = GlobalLock(g) as *const u16;
        if p.is_null() {
            return None;
        }
        let n = size / 2;
        let s = std::slice::from_raw_parts(p, n);
        let len = s.iter().position(|&c| c == 0).unwrap_or(n);
        let t = String::from_utf16_lossy(&s[..len]).replace("\r\n", "\n");
        let _ = GlobalUnlock(g);
        Some(t)
    }
}
