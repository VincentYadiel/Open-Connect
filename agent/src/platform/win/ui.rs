//! Interfaz: ventana de permiso, avisos y barra de "sesión activa".

use std::sync::{Mutex, OnceLock};

use tokio::sync::mpsc;
use windows::Win32::Foundation::{COLORREF, HWND, LPARAM, LRESULT, RECT, WPARAM};
use windows::Win32::Graphics::Gdi::*;
use windows::Win32::System::LibraryLoader::GetModuleHandleW;
use windows::Win32::UI::HiDpi::GetDpiForSystem;
use windows::Win32::UI::WindowsAndMessaging::*;
use windows::core::{HSTRING, w};

use crate::logf;

/// Ventana de permiso. Bloquea hasta que el usuario elija (sin límite de tiempo).
/// El botón por defecto es "No".
pub fn ask_consent(hostname: &str) -> bool {
    let text = tr!(
        format!(
            "Un técnico de soporte quiere VER y CONTROLAR la pantalla de este equipo ({hostname}).\n\n\
             Acepta solo si tú pediste esta ayuda.\n\n\
             Mientras dure la sesión verás una barra arriba de la pantalla con un botón \
             «Cortar» para terminarla cuando quieras.\n\n\
             ¿Permites el acceso?"
        ),
        format!(
            "A support technician wants to SEE and CONTROL this computer's screen ({hostname}).\n\n\
             Accept only if you asked for this help.\n\n\
             During the session you will see a bar at the top of the screen with an \
             \"End\" button to stop it whenever you want.\n\n\
             Do you allow access?"
        )
    );
    let r = unsafe {
        MessageBoxW(
            None,
            &HSTRING::from(text),
            &HSTRING::from(crate::brand::name()),
            MB_YESNO | MB_ICONQUESTION | MB_DEFBUTTON2 | MB_TOPMOST | MB_SETFOREGROUND,
        )
    };
    r == IDYES
}

/// Aviso informativo.
pub fn info(msg: &str) {
    unsafe {
        MessageBoxW(
            None,
            &HSTRING::from(msg),
            &HSTRING::from(crate::brand::name()),
            MB_OK | MB_ICONINFORMATION | MB_TOPMOST | MB_SETFOREGROUND,
        );
    }
}

// ---------- Barra ----------
//
// Barra blanca con texto y borde azul, arriba al centro del monitor principal.
// Dice qué técnico está conectado y tiene el botón «Cortar». Está excluida de la
// captura: el técnico no la ve.

const ID_CUT: usize = 1;
const BAR_W: i32 = 620; // a 96 DPI; se escala
const BAR_H: i32 = 40;
const BLUE: COLORREF = COLORREF(0x00EB_6F1F); // #1F6FEB (en BGR)
const WHITE: COLORREF = COLORREF(0x00FF_FFFF);

static CUT_TX: OnceLock<Mutex<Option<mpsc::UnboundedSender<()>>>> = OnceLock::new();
static LABEL: OnceLock<Mutex<isize>> = OnceLock::new();
static WHITE_BRUSH: OnceLock<isize> = OnceLock::new();
static BLUE_BRUSH: OnceLock<isize> = OnceLock::new();

fn bar_text(present: bool, operator: Option<&str>) -> String {
    match (present, operator) {
        (true, Some(name)) => tr!(
            format!("{}  ·  {name} está conectado a tu equipo", crate::brand::name()),
            format!("{}  ·  {name} is connected to your computer", crate::brand::name())
        ),
        (true, None) => tr!(
            format!("{}  ·  Un técnico está conectado a tu equipo", crate::brand::name()),
            format!("{}  ·  A technician is connected to your computer", crate::brand::name())
        ),
        (false, _) => tr!(
            format!("{}  ·  Sesión de soporte activa", crate::brand::name()),
            format!("{}  ·  Support session active", crate::brand::name())
        ),
    }
}

#[derive(Default)]
pub struct Bar {
    hwnd: Mutex<Option<isize>>,
    /// Último estado conocido, por si llega antes de que exista la ventana.
    pending: Mutex<Option<String>>,
}

impl Bar {
    pub fn show(&self, cut: mpsc::UnboundedSender<()>) {
        *CUT_TX.get_or_init(|| Mutex::new(None)).lock().unwrap() = Some(cut);
        let initial = self
            .pending
            .lock()
            .unwrap()
            .take()
            .unwrap_or_else(|| bar_text(false, None));
        let (tx, rx) = std::sync::mpsc::channel::<isize>();
        std::thread::spawn(move || unsafe { bar_thread(tx, initial) });
        if let Ok(h) = rx.recv() {
            *self.hwnd.lock().unwrap() = Some(h);
        }
    }

    pub fn set_console(&self, present: bool, operator: Option<String>) {
        let text = bar_text(present, operator.as_deref());
        let label = LABEL.get().map(|l| *l.lock().unwrap()).unwrap_or(0);
        if label == 0 {
            *self.pending.lock().unwrap() = Some(text);
            return;
        }
        unsafe {
            let _ = SetWindowTextW(HWND(label as *mut _), &HSTRING::from(text));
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

unsafe fn bar_thread(tx: std::sync::mpsc::Sender<isize>, initial: String) {
    unsafe {
        let dpi = GetDpiForSystem().max(96) as i32;
        let px = |v: i32| v * dpi / 96;
        let (w, h) = (px(BAR_W), px(BAR_H));

        let hinst = GetModuleHandleW(None).unwrap_or_default();
        let white = CreateSolidBrush(WHITE);
        let blue = CreateSolidBrush(BLUE);
        let _ = WHITE_BRUSH.set(white.0 as isize);
        let _ = BLUE_BRUSH.set(blue.0 as isize);
        let class = w!("OpenConnectBar");
        let wc = WNDCLASSW {
            lpfnWndProc: Some(bar_proc),
            hInstance: hinst.into(),
            lpszClassName: class,
            hbrBackground: white,
            hCursor: LoadCursorW(None, IDC_ARROW).unwrap_or_default(),
            ..Default::default()
        };
        RegisterClassW(&wc);
        let sw = GetSystemMetrics(SM_CXSCREEN);
        let hwnd = match CreateWindowExW(
            WS_EX_TOPMOST | WS_EX_TOOLWINDOW | WS_EX_NOACTIVATE,
            class,
            &HSTRING::from(crate::brand::name()),
            WS_POPUP | WS_VISIBLE | WS_BORDER,
            (sw - w) / 2,
            0,
            w,
            h,
            None,
            None,
            Some(hinst.into()),
            None,
        ) {
            Ok(hwnd) => hwnd,
            Err(e) => {
                logf!("no se pudo crear la barra: {e}");
                let _ = tx.send(0);
                return;
            }
        };
        let font = CreateFontW(
            -px(15),
            0,
            0,
            0,
            FW_SEMIBOLD.0 as i32,
            0,
            0,
            0,
            DEFAULT_CHARSET,
            OUT_DEFAULT_PRECIS,
            CLIP_DEFAULT_PRECIS,
            CLEARTYPE_QUALITY,
            0,
            w!("Segoe UI"),
        );
        let button_w = px(84);
        let label = CreateWindowExW(
            WINDOW_EX_STYLE(0),
            w!("STATIC"),
            &HSTRING::from(initial),
            WS_CHILD | WS_VISIBLE | WINDOW_STYLE(0x0200), // SS_CENTERIMAGE: centrado vertical
            px(14),
            0,
            w - button_w - px(30),
            h - px(4),
            Some(hwnd),
            None,
            Some(hinst.into()),
            None,
        )
        .unwrap_or_default();
        let button = CreateWindowExW(
            WINDOW_EX_STYLE(0),
            w!("BUTTON"),
            tr!(w!("Cortar"), w!("End")),
            WS_CHILD | WS_VISIBLE | WINDOW_STYLE(BS_PUSHBUTTON as u32),
            w - button_w - px(10),
            px(6),
            button_w,
            h - px(16),
            Some(hwnd),
            Some(HMENU(ID_CUT as *mut _)),
            Some(hinst.into()),
            None,
        )
        .unwrap_or_default();
        for c in [label, button] {
            SendMessageW(
                c,
                WM_SETFONT,
                Some(WPARAM(font.0 as usize)),
                Some(LPARAM(1)),
            );
        }
        *LABEL.get_or_init(|| Mutex::new(0)).lock().unwrap() = label.0 as isize;
        let _ = SetWindowDisplayAffinity(hwnd, WDA_EXCLUDEFROMCAPTURE);
        let _ = tx.send(hwnd.0 as isize);

        let mut msg = MSG::default();
        while GetMessageW(&mut msg, None, 0, 0).into() {
            let _ = TranslateMessage(&msg);
            DispatchMessageW(&msg);
        }
        *LABEL.get_or_init(|| Mutex::new(0)).lock().unwrap() = 0;
        let _ = DeleteObject(font.into());
    }
}

unsafe extern "system" fn bar_proc(
    hwnd: HWND,
    msg: u32,
    wparam: WPARAM,
    lparam: LPARAM,
) -> LRESULT {
    unsafe {
        match msg {
            WM_COMMAND if (wparam.0 & 0xFFFF) == ID_CUT => {
                logf!("el usuario pulsó Cortar");
                if let Some(m) = CUT_TX.get()
                    && let Some(tx) = m.lock().unwrap().as_ref()
                {
                    let _ = tx.send(());
                }
                let _ = DestroyWindow(hwnd);
                LRESULT(0)
            }
            WM_CTLCOLORSTATIC => {
                let hdc = HDC(wparam.0 as *mut _);
                SetTextColor(hdc, BLUE);
                SetBkMode(hdc, TRANSPARENT);
                LRESULT(*WHITE_BRUSH.get().unwrap_or(&0))
            }
            WM_PAINT => {
                // Franja azul en el borde inferior.
                let mut ps = PAINTSTRUCT::default();
                let hdc = BeginPaint(hwnd, &mut ps);
                let mut rc = RECT::default();
                let _ = GetClientRect(hwnd, &mut rc);
                let strip = (rc.bottom * 4 / 40).max(3);
                let band = RECT {
                    top: rc.bottom - strip,
                    ..rc
                };
                if let Some(b) = BLUE_BRUSH.get() {
                    FillRect(hdc, &band, HBRUSH(*b as *mut _));
                }
                let _ = EndPaint(hwnd, &ps);
                LRESULT(0)
            }
            WM_CLOSE => {
                let _ = DestroyWindow(hwnd);
                LRESULT(0)
            }
            WM_DESTROY => {
                PostQuitMessage(0);
                LRESULT(0)
            }
            _ => DefWindowProcW(hwnd, msg, wparam, lparam),
        }
    }
}
