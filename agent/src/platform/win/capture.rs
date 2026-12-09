//! Captura de pantalla: la pantalla elegida con DXGI Desktop Duplication (sobre la
//! salida de video que la muestra) y, si falla (VMs sin GPU, escritorio seguro,
//! sesiones remotas, pantallas giradas), GDI BitBlt del rectángulo. «Todas» se captura
//! con GDI sobre todo el escritorio virtual. SOPORTE_CAPTURE=gdi fuerza GDI.
//! SOPORTE_FPS (1-30, por defecto 10) y SOPORTE_JPEG_QUALITY (por defecto 60)
//! ajustan el video.

use std::ffi::c_void;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use tokio::sync::mpsc;
use windows::Win32::Foundation::{HMODULE, POINT};
use windows::Win32::Graphics::Direct3D::D3D_DRIVER_TYPE_UNKNOWN;
use windows::Win32::Graphics::Direct3D11::*;
use windows::Win32::Graphics::Dxgi::Common::{
    DXGI_MODE_ROTATION_IDENTITY, DXGI_MODE_ROTATION_UNSPECIFIED,
};
use windows::Win32::Graphics::Dxgi::*;
use windows::Win32::Graphics::Gdi::*;
use windows::Win32::UI::WindowsAndMessaging::{
    GetCursorPos, GetSystemMetrics, SM_CXSCREEN, SM_CYSCREEN,
};
use windows::core::Interface;

use super::{desktop, monitors};
use crate::frame::Frame;
use crate::logf;
use crate::screens::{ALL, Rect, Screens};
use crate::session::{CaptureEvent, FrameTx};

trait Capturer {
    /// Ok(None) = la pantalla no cambió.
    fn grab(&mut self) -> Result<Option<Frame>, String>;
    fn name(&self) -> &'static str;
}

/// Qué se captura: una pantalla o todas juntas.
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
struct Target {
    rect: Rect,
    all: bool,
}

/// La pantalla principal, por si no se pudieron enumerar.
fn primary_rect() -> Rect {
    unsafe {
        Rect {
            x: 0,
            y: 0,
            w: GetSystemMetrics(SM_CXSCREEN).max(1),
            h: GetSystemMetrics(SM_CYSCREEN).max(1),
        }
    }
}

fn target_of(s: &Screens) -> Target {
    Target {
        rect: s.view().unwrap_or_else(primary_rect),
        all: s.selected == ALL && s.list.len() > 1,
    }
}

fn env_num(name: &str, def: u32, min: u32, max: u32) -> u32 {
    std::env::var(name)
        .ok()
        .and_then(|v| v.parse().ok())
        .unwrap_or(def)
        .clamp(min, max)
}

fn new_capturer(t: Target) -> Box<dyn Capturer> {
    let forced_gdi = std::env::var("SOPORTE_CAPTURE")
        .map(|v| v.eq_ignore_ascii_case("gdi"))
        .unwrap_or(false);
    if forced_gdi {
        logf!("captura: GDI forzado");
    } else if !t.all {
        match Dxgi::new(t.rect) {
            Ok(d) => {
                logf!("captura: DXGI {}x{}", t.rect.w, t.rect.h);
                return Box::new(d);
            }
            Err(e) => logf!("DXGI no disponible ({e}); se usa GDI"),
        }
    }
    match Gdi::new(t.rect) {
        Ok(g) => Box::new(g),
        Err(e) => {
            logf!("GDI falló: {e}");
            Box::new(Black::new(t.rect))
        }
    }
}

/// Arranca el hilo de captura y devuelve el tamaño de lo que muestra al empezar (la
/// pantalla principal). Los cambios de tamaño y de pantallas llegan por `events`.
pub fn start(
    tx: FrameTx,
    stop: Arc<AtomicBool>,
    events: mpsc::UnboundedSender<CaptureEvent>,
    screens: Arc<Mutex<Screens>>,
) -> (u32, u32) {
    let t = {
        let mut s = screens.lock().unwrap();
        s.update(Screens::new(monitors::list()));
        target_of(&s)
    };
    std::thread::spawn(move || run(tx, stop, events, screens));
    (t.rect.w as u32, t.rect.h as u32)
}

fn run(
    tx: FrameTx,
    stop: Arc<AtomicBool>,
    events: mpsc::UnboundedSender<CaptureEvent>,
    screens: Arc<Mutex<Screens>>,
) {
    let fps = env_num("SOPORTE_FPS", 10, 1, 30);
    let quality = env_num("SOPORTE_JPEG_QUALITY", 60, 10, 95) as u8;
    let interval = Duration::from_millis(1000 / fps as u64);
    if let Some(name) = desktop::follow() {
        logf!("captura: escritorio {name}");
    }
    let (mut generation, mut target) = {
        let s = screens.lock().unwrap();
        (s.generation, target_of(&s))
    };
    let mut cap = new_capturer(target);
    let mut last: Option<Frame> = None;
    let mut last_sent = Instant::now() - Duration::from_secs(10);
    let mut last_cursor = POINT::default();
    let mut last_enum = Instant::now();
    let mut errors = 0u32;

    while !stop.load(Ordering::SeqCst) {
        let t0 = Instant::now();
        let mut changed = false;
        // Monitores enchufados o desenchufados.
        if last_enum.elapsed() >= Duration::from_secs(3) {
            last_enum = Instant::now();
            if screens
                .lock()
                .unwrap()
                .update(Screens::new(monitors::list()))
            {
                logf!("pantallas: cambió la lista");
                let _ = events.send(CaptureEvent::Screens);
            }
        }
        // Otra pantalla elegida (o la lista cambió): la captura empieza de nuevo.
        {
            let s = screens.lock().unwrap();
            if s.generation != generation {
                generation = s.generation;
                let t = target_of(&s);
                drop(s);
                if t != target {
                    target = t;
                    cap = new_capturer(target);
                    last = None;
                    errors = 0;
                    let _ = events.send(CaptureEvent::Size(t.rect.w as u32, t.rect.h as u32));
                }
            }
        }
        // Inicio de sesión, bloqueo o UAC: la captura se pasa al escritorio nuevo.
        if let Some(name) = desktop::follow() {
            logf!("captura: escritorio {name}");
            cap = new_capturer(target);
            errors = 0;
        }
        match cap.grab() {
            Ok(Some(f)) => {
                last = Some(f);
                changed = true;
                errors = 0;
            }
            Ok(None) => errors = 0,
            Err(e) => {
                errors += 1;
                logf!("captura {} falló ({errors}): {e}", cap.name());
                // Se recrea (p. ej. DXGI_ERROR_ACCESS_LOST al cambiar de escritorio);
                // tras varios fallos seguidos, se pasa a GDI.
                cap = if errors >= 5 {
                    match Gdi::new(target.rect) {
                        Ok(g) => Box::new(g),
                        Err(_) => Box::new(Black::new(target.rect)),
                    }
                } else {
                    new_capturer(target)
                };
                std::thread::sleep(Duration::from_millis(200));
                continue;
            }
        }
        let mut cursor = POINT::default();
        unsafe {
            let _ = GetCursorPos(&mut cursor);
        }
        if cursor.x != last_cursor.x || cursor.y != last_cursor.y {
            changed = true;
            last_cursor = cursor;
        }
        // Reenvía el último cuadro cada segundo aunque nada cambie: así una consola
        // que se reconecta recibe imagen enseguida.
        if let Some(f) = &last
            && (changed || last_sent.elapsed() >= Duration::from_secs(1))
        {
            let mut out = Frame {
                width: f.width,
                height: f.height,
                bgra: f.bgra.clone(),
            };
            // El puntero, relativo a lo que se muestra.
            out.draw_cursor(cursor.x - target.rect.x, cursor.y - target.rect.y);
            match out.to_jpeg(quality) {
                Ok(j) => {
                    let _ = tx.send(Arc::new(j));
                    last_sent = Instant::now();
                }
                Err(e) => logf!("jpeg: {e}"),
            }
        }
        if let Some(rest) = interval.checked_sub(t0.elapsed()) {
            std::thread::sleep(rest);
        }
    }
    logf!("captura detenida");
}

// ---------- DXGI ----------

struct Dxgi {
    device: ID3D11Device,
    context: ID3D11DeviceContext,
    dup: IDXGIOutputDuplication,
    staging: Option<ID3D11Texture2D>,
}

impl Dxgi {
    /// Duplica la salida de video que muestra `rect` (la busca en todas las placas).
    fn new(rect: Rect) -> Result<Self, String> {
        unsafe {
            let factory: IDXGIFactory1 =
                CreateDXGIFactory1().map_err(|e| format!("CreateDXGIFactory1: {e}"))?;
            let mut a = 0;
            while let Ok(adapter) = factory.EnumAdapters1(a) {
                a += 1;
                let mut o = 0;
                while let Ok(output) = adapter.EnumOutputs(o) {
                    o += 1;
                    let Ok(desc) = output.GetDesc() else { continue };
                    let r = desc.DesktopCoordinates;
                    let here = Rect {
                        x: r.left,
                        y: r.top,
                        w: r.right - r.left,
                        h: r.bottom - r.top,
                    };
                    if here == rect {
                        let adapter: IDXGIAdapter = adapter.cast().map_err(|e| e.to_string())?;
                        return Self::duplicate(&adapter, &output);
                    }
                }
            }
            Err("ninguna salida de video muestra esa pantalla".into())
        }
    }

    unsafe fn duplicate(adapter: &IDXGIAdapter, output: &IDXGIOutput) -> Result<Self, String> {
        unsafe {
            let mut device: Option<ID3D11Device> = None;
            let mut context: Option<ID3D11DeviceContext> = None;
            // Con una placa dada, el tipo de driver tiene que ser UNKNOWN.
            D3D11CreateDevice(
                adapter,
                D3D_DRIVER_TYPE_UNKNOWN,
                HMODULE::default(),
                D3D11_CREATE_DEVICE_BGRA_SUPPORT,
                None,
                D3D11_SDK_VERSION,
                Some(&mut device),
                None,
                Some(&mut context),
            )
            .map_err(|e| format!("D3D11CreateDevice: {e}"))?;
            let device = device.ok_or("sin dispositivo D3D11")?;
            let context = context.ok_or("sin contexto D3D11")?;
            let output1: IDXGIOutput1 = output.cast().map_err(|e| e.to_string())?;
            let dup = output1
                .DuplicateOutput(&device)
                .map_err(|e| format!("DuplicateOutput: {e}"))?;
            // Una pantalla girada llega sin girar: mejor GDI, que la da como se ve.
            let rot = dup.GetDesc().Rotation;
            if rot != DXGI_MODE_ROTATION_IDENTITY && rot != DXGI_MODE_ROTATION_UNSPECIFIED {
                return Err("pantalla girada".into());
            }
            Ok(Dxgi {
                device,
                context,
                dup,
                staging: None,
            })
        }
    }
}

impl Capturer for Dxgi {
    fn name(&self) -> &'static str {
        "DXGI"
    }

    fn grab(&mut self) -> Result<Option<Frame>, String> {
        unsafe {
            let mut info = DXGI_OUTDUPL_FRAME_INFO::default();
            let mut resource: Option<IDXGIResource> = None;
            if let Err(e) = self.dup.AcquireNextFrame(50, &mut info, &mut resource) {
                if e.code() == DXGI_ERROR_WAIT_TIMEOUT {
                    return Ok(None);
                }
                return Err(format!("AcquireNextFrame: {e}"));
            }
            let result = (|| {
                if info.AccumulatedFrames == 0 {
                    return Ok(None); // solo se movió el puntero
                }
                let tex: ID3D11Texture2D = resource
                    .ok_or("sin recurso")?
                    .cast()
                    .map_err(|e| e.to_string())?;
                let mut desc = D3D11_TEXTURE2D_DESC::default();
                tex.GetDesc(&mut desc);
                if self.staging.is_none() {
                    let mut sd = desc;
                    sd.Usage = D3D11_USAGE_STAGING;
                    sd.BindFlags = 0;
                    sd.CPUAccessFlags = D3D11_CPU_ACCESS_READ.0 as u32;
                    sd.MiscFlags = 0;
                    sd.MipLevels = 1;
                    sd.ArraySize = 1;
                    let mut staging = None;
                    self.device
                        .CreateTexture2D(&sd, None, Some(&mut staging))
                        .map_err(|e| format!("CreateTexture2D: {e}"))?;
                    self.staging = staging;
                }
                let staging = self.staging.as_ref().ok_or("sin textura")?;
                self.context.CopyResource(staging, &tex);
                let mut mapped = D3D11_MAPPED_SUBRESOURCE::default();
                self.context
                    .Map(staging, 0, D3D11_MAP_READ, 0, Some(&mut mapped))
                    .map_err(|e| format!("Map: {e}"))?;
                let pitch = mapped.RowPitch as usize;
                let src = std::slice::from_raw_parts(
                    mapped.pData as *const u8,
                    pitch * desc.Height as usize,
                );
                let f = Frame::from_pitched(desc.Width, desc.Height, src, pitch);
                self.context.Unmap(staging, 0);
                Ok(Some(f))
            })();
            let _ = self.dup.ReleaseFrame();
            result
        }
    }
}

// ---------- GDI ----------

struct Gdi {
    rect: Rect,
    screen: HDC,
    mem: HDC,
    bitmap: HBITMAP,
    old: HGDIOBJ,
    bits: *mut c_void,
    prev: Vec<u8>,
}

impl Gdi {
    /// Copia `rect` del escritorio virtual (una pantalla o todas).
    fn new(rect: Rect) -> Result<Self, String> {
        let (width, height) = (rect.w.max(1), rect.h.max(1));
        unsafe {
            let screen = GetDC(None);
            if screen.is_invalid() {
                return Err("GetDC".into());
            }
            let mem = CreateCompatibleDC(Some(screen));
            let bmi = BITMAPINFO {
                bmiHeader: BITMAPINFOHEADER {
                    biSize: std::mem::size_of::<BITMAPINFOHEADER>() as u32,
                    biWidth: width,
                    biHeight: -height, // filas de arriba hacia abajo
                    biPlanes: 1,
                    biBitCount: 32,
                    biCompression: BI_RGB.0,
                    ..Default::default()
                },
                ..Default::default()
            };
            let mut bits: *mut c_void = std::ptr::null_mut();
            let bitmap = CreateDIBSection(Some(screen), &bmi, DIB_RGB_COLORS, &mut bits, None, 0)
                .map_err(|e| format!("CreateDIBSection: {e}"))?;
            let old = SelectObject(mem, bitmap.into());
            logf!("captura: GDI {width}x{height} en ({}, {})", rect.x, rect.y);
            Ok(Gdi {
                rect: Rect {
                    x: rect.x,
                    y: rect.y,
                    w: width,
                    h: height,
                },
                screen,
                mem,
                bitmap,
                old,
                bits,
                prev: Vec::new(),
            })
        }
    }
}

impl Capturer for Gdi {
    fn name(&self) -> &'static str {
        "GDI"
    }

    fn grab(&mut self) -> Result<Option<Frame>, String> {
        unsafe {
            BitBlt(
                self.mem,
                0,
                0,
                self.rect.w,
                self.rect.h,
                Some(self.screen),
                self.rect.x,
                self.rect.y,
                SRCCOPY | CAPTUREBLT,
            )
            .map_err(|e| format!("BitBlt: {e}"))?;
            let len = (self.rect.w * self.rect.h * 4) as usize;
            let src = std::slice::from_raw_parts(self.bits as *const u8, len);
            if self.prev.as_slice() == src {
                return Ok(None);
            }
            self.prev.clear();
            self.prev.extend_from_slice(src);
            Ok(Some(Frame {
                width: self.rect.w as u32,
                height: self.rect.h as u32,
                bgra: src.to_vec(),
            }))
        }
    }
}

impl Drop for Gdi {
    fn drop(&mut self) {
        unsafe {
            SelectObject(self.mem, self.old);
            let _ = DeleteObject(self.bitmap.into());
            let _ = DeleteDC(self.mem);
            ReleaseDC(None, self.screen);
        }
    }
}

/// Último recurso: imagen negra, para que la sesión no se caiga si no hay captura.
struct Black {
    rect: Rect,
    sent: bool,
}

impl Black {
    fn new(rect: Rect) -> Self {
        Black { rect, sent: false }
    }
}

impl Capturer for Black {
    fn name(&self) -> &'static str {
        "negro"
    }
    fn grab(&mut self) -> Result<Option<Frame>, String> {
        if self.sent {
            return Ok(None);
        }
        self.sent = true;
        Ok(Some(Frame::new(
            self.rect.w.max(1) as u32,
            self.rect.h.max(1) as u32,
        )))
    }
}
