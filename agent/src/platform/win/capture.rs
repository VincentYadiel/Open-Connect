//! Captura del monitor principal: DXGI Desktop Duplication y, si falla (VMs sin
//! GPU, escritorio seguro, sesiones remotas), GDI BitBlt. SOPORTE_CAPTURE=gdi
//! fuerza GDI. SOPORTE_FPS (1-30, por defecto 10) y SOPORTE_JPEG_QUALITY (por
//! defecto 60) ajustan el video.

use std::ffi::c_void;
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::time::{Duration, Instant};

use windows::Win32::Foundation::{HMODULE, POINT};
use windows::Win32::Graphics::Direct3D::D3D_DRIVER_TYPE_HARDWARE;
use windows::Win32::Graphics::Direct3D11::*;
use windows::Win32::Graphics::Dxgi::*;
use windows::Win32::Graphics::Gdi::*;
use windows::Win32::UI::WindowsAndMessaging::{
    GetCursorPos, GetSystemMetrics, SM_CXSCREEN, SM_CYSCREEN,
};
use windows::core::Interface;

use super::desktop;
use crate::frame::Frame;
use crate::logf;
use crate::session::FrameTx;

trait Capturer {
    /// Ok(None) = la pantalla no cambió.
    fn grab(&mut self) -> Result<Option<Frame>, String>;
    fn name(&self) -> &'static str;
}

fn screen_size() -> (u32, u32) {
    unsafe {
        (
            GetSystemMetrics(SM_CXSCREEN).max(1) as u32,
            GetSystemMetrics(SM_CYSCREEN).max(1) as u32,
        )
    }
}

fn env_num(name: &str, def: u32, min: u32, max: u32) -> u32 {
    std::env::var(name)
        .ok()
        .and_then(|v| v.parse().ok())
        .unwrap_or(def)
        .clamp(min, max)
}

fn new_capturer() -> Box<dyn Capturer> {
    if std::env::var("SOPORTE_CAPTURE")
        .map(|v| v.eq_ignore_ascii_case("gdi"))
        .unwrap_or(false)
    {
        logf!("captura: GDI forzado");
    } else {
        match Dxgi::new() {
            Ok(d) => {
                logf!("captura: DXGI");
                return Box::new(d);
            }
            Err(e) => logf!("DXGI no disponible ({e}); se usa GDI"),
        }
    }
    match Gdi::new() {
        Ok(g) => Box::new(g),
        Err(e) => {
            logf!("GDI falló: {e}");
            Box::new(Black::default())
        }
    }
}

/// Arranca el hilo de captura y devuelve el tamaño de la pantalla principal.
pub fn start(tx: FrameTx, stop: Arc<AtomicBool>) -> (u32, u32) {
    let size = screen_size();
    std::thread::spawn(move || run(tx, stop));
    size
}

fn run(tx: FrameTx, stop: Arc<AtomicBool>) {
    let fps = env_num("SOPORTE_FPS", 10, 1, 30);
    let quality = env_num("SOPORTE_JPEG_QUALITY", 60, 10, 95) as u8;
    let interval = Duration::from_millis(1000 / fps as u64);
    if let Some(name) = desktop::follow() {
        logf!("captura: escritorio {name}");
    }
    let mut cap = new_capturer();
    let mut last: Option<Frame> = None;
    let mut last_sent = Instant::now() - Duration::from_secs(10);
    let mut last_cursor = POINT::default();
    let mut errors = 0u32;

    while !stop.load(Ordering::SeqCst) {
        let t0 = Instant::now();
        let mut changed = false;
        // Inicio de sesión, bloqueo o UAC: la captura se pasa al escritorio nuevo.
        if let Some(name) = desktop::follow() {
            logf!("captura: escritorio {name}");
            cap = new_capturer();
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
                    match Gdi::new() {
                        Ok(g) => Box::new(g),
                        Err(_) => Box::new(Black::default()),
                    }
                } else {
                    new_capturer()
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
            out.draw_cursor(cursor.x, cursor.y);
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
    fn new() -> Result<Self, String> {
        unsafe {
            let mut device: Option<ID3D11Device> = None;
            let mut context: Option<ID3D11DeviceContext> = None;
            D3D11CreateDevice(
                None,
                D3D_DRIVER_TYPE_HARDWARE,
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
            let dxgi_device: IDXGIDevice = device.cast().map_err(|e| e.to_string())?;
            let adapter = dxgi_device.GetAdapter().map_err(|e| e.to_string())?;
            let output = adapter
                .EnumOutputs(0)
                .map_err(|e| format!("EnumOutputs: {e}"))?;
            let output1: IDXGIOutput1 = output.cast().map_err(|e| e.to_string())?;
            let dup = output1
                .DuplicateOutput(&device)
                .map_err(|e| format!("DuplicateOutput: {e}"))?;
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
    width: u32,
    height: u32,
    screen: HDC,
    mem: HDC,
    bitmap: HBITMAP,
    old: HGDIOBJ,
    bits: *mut c_void,
    prev: Vec<u8>,
}

impl Gdi {
    fn new() -> Result<Self, String> {
        let (width, height) = screen_size();
        unsafe {
            let screen = GetDC(None);
            if screen.is_invalid() {
                return Err("GetDC".into());
            }
            let mem = CreateCompatibleDC(Some(screen));
            let bmi = BITMAPINFO {
                bmiHeader: BITMAPINFOHEADER {
                    biSize: std::mem::size_of::<BITMAPINFOHEADER>() as u32,
                    biWidth: width as i32,
                    biHeight: -(height as i32), // filas de arriba hacia abajo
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
            logf!("captura: GDI {width}x{height}");
            Ok(Gdi {
                width,
                height,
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
                self.width as i32,
                self.height as i32,
                Some(self.screen),
                0,
                0,
                SRCCOPY | CAPTUREBLT,
            )
            .map_err(|e| format!("BitBlt: {e}"))?;
            let len = (self.width * self.height * 4) as usize;
            let src = std::slice::from_raw_parts(self.bits as *const u8, len);
            if self.prev.as_slice() == src {
                return Ok(None);
            }
            self.prev.clear();
            self.prev.extend_from_slice(src);
            Ok(Some(Frame {
                width: self.width,
                height: self.height,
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
#[derive(Default)]
struct Black {
    sent: bool,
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
        let (w, h) = screen_size();
        Ok(Some(Frame::new(w, h)))
    }
}
