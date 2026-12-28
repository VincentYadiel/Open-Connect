//! Funciones de `shim.m` (ver ahí qué hace cada una).

use std::ffi::{CString, c_char, c_int, c_void};

#[repr(C)]
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
pub struct Display {
    pub id: u32,
    /// En puntos, con el origen arriba a la izquierda.
    pub x: i32,
    pub y: i32,
    pub w: i32,
    pub h: i32,
    /// En píxeles (el doble en una pantalla Retina).
    pub pw: i32,
    pub ph: i32,
    pub primary: bool,
}

unsafe extern "C" {
    pub fn oc_run_app(body: extern "C" fn());
    pub safe fn oc_lang_es() -> bool;
    pub safe fn oc_lang_spain() -> bool;
    pub safe fn oc_os_version() -> c_int;
    fn oc_hostname(out: *mut c_char, cap: usize);
    fn oc_bundle_path(out: *mut c_char, cap: usize);
    fn oc_free_space(path: *const c_char) -> u64;
    pub safe fn oc_screen_allowed(request: bool) -> bool;
    pub safe fn oc_input_allowed(request: bool) -> bool;
    fn oc_open_url(url: *const c_char);
    fn oc_alert(
        title: *const c_char,
        text: *const c_char,
        buttons: *const *const c_char,
        n: c_int,
    ) -> c_int;
    pub safe fn oc_alert_close();
    fn oc_bar_show(text: *const c_char, button: *const c_char, cut: extern "C" fn());
    fn oc_bar_text(text: *const c_char);
    pub safe fn oc_bar_hide();
    fn oc_displays(out: *mut Display, max: c_int) -> c_int;
    pub safe fn oc_can_exclude() -> bool;
    pub fn oc_capture_start(
        display: u32,
        w: c_int,
        h: c_int,
        fps: c_int,
        err: *mut c_char,
        errcap: usize,
    ) -> *mut c_void;
    pub fn oc_capture_copy(handle: *mut c_void, seq: *mut u64, out: *mut u8, len: usize) -> c_int;
    pub fn oc_capture_stop(handle: *mut c_void);
    pub safe fn oc_mouse(kind: u32, x: f64, y: f64, button: u32, clicks: i64, mods: u64);
    pub safe fn oc_wheel(dy: i32, dx: i32, mods: u64);
    pub safe fn oc_key(code: u16, down: bool, mods: u64);
    fn oc_text(utf16: *const u16, n: usize);
    pub safe fn oc_clip_count() -> i64;
    fn oc_clip_get(max: usize, len: *mut usize) -> *mut c_char;
    fn oc_clip_set(utf8: *const c_char, len: usize) -> i64;
    fn free(p: *mut c_void);
}

fn c(s: &str) -> CString {
    CString::new(s.replace('\0', "")).unwrap_or_default()
}

/// Texto que una función en C dejó en `buf`.
pub fn text(buf: &[u8]) -> String {
    let n = buf.iter().position(|&b| b == 0).unwrap_or(buf.len());
    String::from_utf8_lossy(&buf[..n]).into_owned()
}

fn read(f: unsafe extern "C" fn(*mut c_char, usize)) -> String {
    let mut b = [0u8; 1024];
    unsafe { f(b.as_mut_ptr().cast(), b.len()) };
    text(&b)
}

pub fn hostname() -> String {
    read(oc_hostname)
}

/// Carpeta .app de este programa ("" si corre suelto).
pub fn bundle_path() -> String {
    read(oc_bundle_path)
}

pub fn free_space(path: &str) -> Option<u64> {
    let v = unsafe { oc_free_space(c(path).as_ptr()) };
    (v != u64::MAX).then_some(v)
}

pub fn open_url(url: &str) {
    unsafe { oc_open_url(c(url).as_ptr()) }
}

/// Aviso modal; devuelve qué botón se pulsó (el primero es el de Intro) o None si lo
/// cerró `oc_alert_close`.
pub fn alert(title: &str, body: &str, buttons: &[&str]) -> Option<usize> {
    let own: Vec<CString> = buttons.iter().map(|b| c(b)).collect();
    let ptrs: Vec<*const c_char> = own.iter().map(|b| b.as_ptr()).collect();
    let r = unsafe {
        oc_alert(
            c(title).as_ptr(),
            c(body).as_ptr(),
            ptrs.as_ptr(),
            ptrs.len() as c_int,
        )
    };
    usize::try_from(r).ok()
}

pub fn bar_show(label: &str, button: &str, cut: extern "C" fn()) {
    unsafe { oc_bar_show(c(label).as_ptr(), c(button).as_ptr(), cut) }
}

pub fn bar_text(label: &str) {
    unsafe { oc_bar_text(c(label).as_ptr()) }
}

pub fn displays() -> Vec<Display> {
    let mut v = [Display::default(); 32];
    let n = unsafe { oc_displays(v.as_mut_ptr(), v.len() as c_int) };
    v[..n.max(0) as usize].to_vec()
}

pub fn type_text(s: &str) {
    let u: Vec<u16> = s.encode_utf16().collect();
    unsafe { oc_text(u.as_ptr(), u.len()) }
}

/// Texto del portapapeles, o su tamaño si pasa de `max` (0 = no hay texto).
pub fn clip_get(max: usize) -> Result<String, usize> {
    let mut len = 0;
    unsafe {
        let p = oc_clip_get(max, &mut len);
        if p.is_null() {
            return Err(len);
        }
        let s = String::from_utf8_lossy(std::slice::from_raw_parts(p.cast(), len)).into_owned();
        free(p.cast());
        Ok(s)
    }
}

pub fn clip_set(s: &str) -> Option<i64> {
    let n = unsafe { oc_clip_set(s.as_ptr().cast(), s.len()) };
    (n >= 0).then_some(n)
}
