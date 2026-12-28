//! Captura con ScreenCaptureKit: un flujo por pantalla mostrada. «Todas» arma una sola
//! imagen con el cuadro de cada una. El puntero ya viene en la imagen, y las ventanas de
//! este programa (la barra) no. SOPORTE_FPS y SOPORTE_JPEG_QUALITY, como en Windows.

use std::ffi::c_void;
use std::sync::atomic::{AtomicBool, AtomicU32, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use tokio::sync::mpsc;

use super::ffi::{self, Display};
use crate::frame::Frame;
use crate::logf;
use crate::screens::{ALL, Screen, Screens};
use crate::session::{CaptureEvent, FrameTx};

/// Lado mayor de la imagen: una pantalla 5K entera sería demasiado para la red.
const MAX_SIDE: i32 = 2560;

/// Cambia al aparecer una ventana propia: la captura empieza de nuevo para excluirla.
pub static WINDOWS: AtomicU32 = AtomicU32::new(0);

pub fn screen_list() -> Vec<Screen> {
    ffi::displays()
        .iter()
        .map(|d| Screen {
            x: d.x,
            y: d.y,
            width: d.w,
            height: d.h,
            primary: d.primary,
        })
        .collect()
}

/// Un flujo y dónde va su cuadro en la imagen.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
struct Part {
    id: u32,
    x: usize,
    y: usize,
    w: usize,
    h: usize,
}

/// Qué se captura y de qué tamaño sale.
#[derive(Debug, Clone, PartialEq, Eq, Default)]
struct Plan {
    w: usize,
    h: usize,
    parts: Vec<Part>,
}

/// Reduce (w, h) para que el lado mayor no pase del máximo.
fn fit(w: i32, h: i32) -> f64 {
    (MAX_SIDE as f64 / w.max(h).max(1) as f64).min(1.0)
}

fn plan(s: &Screens, displays: &[Display]) -> Plan {
    let find = |r: &Screen| {
        displays
            .iter()
            .find(|d| (d.x, d.y, d.w, d.h) == (r.x, r.y, r.width, r.height))
    };
    let size = |v: i32, k: f64| ((v as f64 * k).round() as usize).max(1);
    if s.selected != ALL {
        let Some(d) = s.list.get(s.selected as usize).and_then(find) else {
            return Plan::default();
        };
        let k = fit(d.pw, d.ph);
        let (w, h) = (size(d.pw, k), size(d.ph, k));
        let parts = vec![Part {
            id: d.id,
            x: 0,
            y: 0,
            w,
            h,
        }];
        return Plan { w, h, parts };
    }
    let Some(desk) = s.desktop() else {
        return Plan::default();
    };
    let k = fit(desk.w, desk.h);
    let (w, h) = (size(desk.w, k), size(desk.h, k));
    let parts = s
        .list
        .iter()
        .filter_map(find)
        .map(|d| {
            let x = ((d.x - desk.x) as f64 * k) as usize;
            let y = ((d.y - desk.y) as f64 * k) as usize;
            Part {
                id: d.id,
                x,
                y,
                w: size(d.w, k).min(w - x),
                h: size(d.h, k).min(h - y),
            }
        })
        .collect();
    Plan { w, h, parts }
}

struct Stream {
    handle: *mut c_void,
    part: Part,
    seq: u64,
    buf: Vec<u8>,
}

impl Stream {
    fn new(part: Part, fps: u32) -> Result<Self, String> {
        let mut err = [0u8; 512];
        let handle = unsafe {
            ffi::oc_capture_start(
                part.id,
                part.w as i32,
                part.h as i32,
                fps as i32,
                err.as_mut_ptr().cast(),
                err.len(),
            )
        };
        if handle.is_null() {
            return Err(ffi::text(&err));
        }
        Ok(Stream {
            handle,
            part,
            seq: 0,
            buf: vec![0; part.w * part.h * 4],
        })
    }

    /// Copia a `out` el cuadro nuevo, si hay.
    fn grab(&mut self, out: &mut Frame) -> Result<bool, String> {
        let r = unsafe {
            ffi::oc_capture_copy(
                self.handle,
                &mut self.seq,
                self.buf.as_mut_ptr(),
                self.buf.len(),
            )
        };
        if r < 0 {
            return Err("macOS cortó la captura".into());
        }
        if r > 0 {
            let row = self.part.w * 4;
            for (y, line) in self.buf.chunks_exact(row).enumerate() {
                let at = ((self.part.y + y) * out.width as usize + self.part.x) * 4;
                out.bgra[at..at + row].copy_from_slice(line);
            }
        }
        Ok(r > 0)
    }
}

impl Drop for Stream {
    fn drop(&mut self) {
        unsafe { ffi::oc_capture_stop(self.handle) }
    }
}

fn env_num(name: &str, def: u32, min: u32, max: u32) -> u32 {
    std::env::var(name)
        .ok()
        .and_then(|v| v.parse().ok())
        .unwrap_or(def)
        .clamp(min, max)
}

fn open(p: &Plan, fps: u32) -> Result<Vec<Stream>, String> {
    if p.parts.is_empty() {
        return Err("no hay pantallas".into());
    }
    p.parts.iter().map(|x| Stream::new(*x, fps)).collect()
}

pub fn start(
    tx: FrameTx,
    stop: Arc<AtomicBool>,
    events: mpsc::UnboundedSender<CaptureEvent>,
    screens: Arc<Mutex<Screens>>,
) -> (u32, u32) {
    let p = {
        let mut s = screens.lock().unwrap();
        s.update(Screens::new(screen_list()));
        plan(&s, &ffi::displays())
    };
    let size = (p.w.max(1) as u32, p.h.max(1) as u32);
    std::thread::spawn(move || run(tx, stop, events, screens, p));
    size
}

fn run(
    tx: FrameTx,
    stop: Arc<AtomicBool>,
    events: mpsc::UnboundedSender<CaptureEvent>,
    screens: Arc<Mutex<Screens>>,
    mut current: Plan,
) {
    let fps = env_num("SOPORTE_FPS", 10, 1, 30);
    let quality = env_num("SOPORTE_JPEG_QUALITY", 60, 10, 95) as u8;
    let interval = Duration::from_millis(1000 / fps as u64);
    let mut streams: Vec<Stream> = Vec::new();
    let mut retry_at = Instant::now();
    let mut windows = WINDOWS.load(Ordering::SeqCst);
    let mut frame = Frame::new(current.w.max(1) as u32, current.h.max(1) as u32);
    let mut last_sent: Option<Instant> = None;
    let mut last_enum = Instant::now();
    let mut generation = screens.lock().unwrap().generation;
    let mut first = true;

    while !stop.load(Ordering::SeqCst) {
        let t0 = Instant::now();
        // Pantallas enchufadas, desenchufadas o con otra resolución.
        let mut replan = false;
        if last_enum.elapsed() >= Duration::from_secs(3) {
            last_enum = t0;
            replan = true;
            if screens.lock().unwrap().update(Screens::new(screen_list())) {
                logf!("pantallas: cambió la lista");
                let _ = events.send(CaptureEvent::Screens);
            }
        }
        {
            let s = screens.lock().unwrap();
            replan |= s.generation != generation;
            if replan {
                generation = s.generation;
                let p = plan(&s, &ffi::displays());
                drop(s);
                if p != current {
                    current = p;
                    streams.clear();
                    retry_at = t0;
                    frame = Frame::new(current.w.max(1) as u32, current.h.max(1) as u32);
                    let _ = events.send(CaptureEvent::Size(frame.width, frame.height));
                }
            }
        }
        let w = WINDOWS.load(Ordering::SeqCst);
        if w != windows {
            windows = w;
            streams.clear();
            retry_at = t0;
        }
        if streams.is_empty() && t0 >= retry_at {
            match open(&current, fps) {
                Ok(s) => {
                    logf!("captura: {}x{} ({} pantallas)", current.w, current.h, s.len());
                    streams = s;
                }
                Err(e) => {
                    // La sesión sigue, con la última imagen (o negro), y se reintenta.
                    logf!("captura: {e}");
                    retry_at = t0 + Duration::from_secs(3);
                }
            }
        }
        let mut changed = false;
        let mut broken = None;
        for s in &mut streams {
            match s.grab(&mut frame) {
                Ok(c) => changed |= c,
                Err(e) => broken = Some(e),
            }
        }
        if let Some(e) = broken {
            logf!("captura: {e}");
            streams.clear();
            retry_at = t0 + Duration::from_secs(1);
        }
        if changed && first {
            first = false;
            logf!("captura: primer cuadro");
        }
        // Como en Windows: se repite cada segundo para una consola que se reconecta.
        if changed || last_sent.is_none_or(|t| t.elapsed() >= Duration::from_secs(1)) {
            match frame.to_jpeg(quality) {
                Ok(j) => {
                    let _ = tx.send(Arc::new(j));
                    last_sent = Some(Instant::now());
                }
                Err(e) => logf!("jpeg: {e}"),
            }
        }
        if let Some(rest) = interval.checked_sub(t0.elapsed()) {
            std::thread::sleep(rest);
        }
    }
    drop(streams);
    logf!("captura detenida");
}

#[cfg(test)]
mod tests {
    use super::*;

    fn d(id: u32, x: i32, y: i32, w: i32, h: i32, scale: i32) -> Display {
        Display {
            id,
            x,
            y,
            w,
            h,
            pw: w * scale,
            ph: h * scale,
            primary: x == 0 && y == 0,
        }
    }

    fn screens(ds: &[Display]) -> Screens {
        Screens::new(
            ds.iter()
                .map(|d| Screen {
                    x: d.x,
                    y: d.y,
                    width: d.w,
                    height: d.h,
                    primary: d.primary,
                })
                .collect(),
        )
    }

    #[test]
    fn one_retina_screen_is_capped() {
        let ds = [d(1, 0, 0, 2560, 1440, 2)];
        let p = plan(&screens(&ds), &ds);
        assert_eq!((p.w, p.h), (2560, 1440), "5K se reduce");
        let ds = [d(1, 0, 0, 1024, 768, 2)];
        assert_eq!(plan(&screens(&ds), &ds).w, 2048, "Retina en píxeles");
    }

    #[test]
    fn all_screens_fit_in_the_image() {
        let ds = [
            d(1, 0, 0, 1920, 1080, 1),
            d(2, -1281, -200, 1281, 1023, 2),
            d(3, 1920, 37, 1366, 768, 1),
        ];
        let mut s = screens(&ds);
        assert!(s.select(ALL));
        let p = plan(&s, &ds);
        assert_eq!(p.parts.len(), 3);
        assert!(p.w <= MAX_SIDE as usize);
        for x in &p.parts {
            assert!(x.x + x.w <= p.w && x.y + x.h <= p.h, "{x:?} en {p:?}");
        }
        assert_eq!(plan(&Screens::default(), &[]), Plan::default());
    }
}
