//! Mouse y teclado con eventos de Core Graphics (requiere el permiso Accesibilidad).

use std::collections::BTreeSet;
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use super::ffi;
use super::keys::{key_flags, keycode, modifier};
use crate::protocol::Action;
use crate::screens::{Screens, to_pixel};

// CGEventType
const LEFT_DOWN: u32 = 1;
const LEFT_UP: u32 = 2;
const RIGHT_DOWN: u32 = 3;
const RIGHT_UP: u32 = 4;
const MOVED: u32 = 5;
const LEFT_DRAGGED: u32 = 6;
const RIGHT_DRAGGED: u32 = 7;
const OTHER_DOWN: u32 = 25;
const OTHER_UP: u32 = 26;
const OTHER_DRAGGED: u32 = 27;

/// Por botón del navegador (0 izquierdo, 1 medio, 2 derecho): botón de macOS y
/// eventos de apretar, soltar y arrastrar.
const BUTTONS: [(u32, u32, u32, u32); 3] = [
    (0, LEFT_DOWN, LEFT_UP, LEFT_DRAGGED),
    (2, OTHER_DOWN, OTHER_UP, OTHER_DRAGGED),
    (1, RIGHT_DOWN, RIGHT_UP, RIGHT_DRAGGED),
];

const DOUBLE_CLICK: Duration = Duration::from_millis(500);

#[derive(Default)]
struct State {
    keys: BTreeSet<u16>,
    buttons: [bool; 3],
    pos: (f64, f64),
    /// Último clic: macOS no cuenta los dobles clics de los eventos sintéticos.
    click: Option<(usize, (f64, f64), Instant, i64)>,
}

impl State {
    fn mods(&self) -> u64 {
        self.keys.iter().fold(0, |m, &k| m | modifier(k))
    }

    /// Cuántos clics seguidos van con este (1, 2, 3).
    fn count_click(&mut self, b: usize, p: (f64, f64), now: Instant) -> i64 {
        let n = match self.click {
            Some((lb, lp, t, n))
                if lb == b
                    && now.duration_since(t) <= DOUBLE_CLICK
                    && (lp.0 - p.0).abs() <= 4.0
                    && (lp.1 - p.1).abs() <= 4.0 =>
            {
                n % 3 + 1
            }
            _ => 1,
        };
        self.click = Some((b, p, now, n));
        n
    }
}

pub struct Injector {
    state: Mutex<State>,
    screens: Arc<Mutex<Screens>>,
}

impl Injector {
    pub fn new(screens: Arc<Mutex<Screens>>) -> Self {
        Injector {
            state: Mutex::default(),
            screens,
        }
    }

    fn point(&self, x: f64, y: f64) -> (f64, f64) {
        let view = self.screens.lock().unwrap().view().unwrap_or_default();
        let (px, py) = to_pixel(x, y, view);
        (px as f64, py as f64)
    }

    pub fn inject(&self, a: &Action) {
        let mut s = self.state.lock().unwrap();
        match a {
            Action::MouseMove { x, y } => {
                s.pos = self.point(*x, *y);
                // Con un botón apretado macOS espera «arrastrar», no «mover».
                let held = s.buttons.iter().position(|d| *d);
                let (button, kind) = held.map_or((0, MOVED), |b| (BUTTONS[b].0, BUTTONS[b].3));
                ffi::oc_mouse(kind, s.pos.0, s.pos.1, button, 0, s.mods());
            }
            Action::MouseButton { x, y, button, down } => {
                let b = (*button as usize).min(2);
                let p = self.point(*x, *y);
                s.pos = p;
                let n = if *down {
                    s.count_click(b, p, Instant::now())
                } else {
                    s.click.filter(|c| c.0 == b).map_or(1, |c| c.3)
                };
                s.buttons[b] = *down;
                let (button, d, u, _) = BUTTONS[b];
                ffi::oc_mouse(if *down { d } else { u }, p.0, p.1, button, n, s.mods());
            }
            Action::Wheel { dx, dy } => {
                // El navegador: positivo = hacia abajo y a la derecha; macOS, al revés.
                let f = |v: f64| {
                    if v.is_finite() {
                        (-v).round().clamp(-2000.0, 2000.0) as i32
                    } else {
                        0
                    }
                };
                ffi::oc_wheel(f(*dy), f(*dx), s.mods());
            }
            Action::Key {
                code,
                key: text,
                down,
            } => {
                if let Some(k) = keycode(code) {
                    // AltGr en Windows llega como Ctrl izquierdo + Alt derecho: acá es
                    // solo Opción.
                    if code == "AltRight" && *down && s.keys.remove(&55) {
                        ffi::oc_key(55, false, s.mods());
                    }
                    if *down {
                        s.keys.insert(k);
                    } else {
                        s.keys.remove(&k);
                    }
                    ffi::oc_key(k, *down, s.mods() | key_flags(k));
                } else if *down && text.chars().count() == 1 {
                    ffi::type_text(text);
                }
            }
        }
    }

    /// Suelta todo lo que haya quedado apretado.
    pub fn release_all(&self) {
        let mut s = self.state.lock().unwrap();
        while let Some(k) = s.keys.pop_last() {
            ffi::oc_key(k, false, s.mods() | key_flags(k));
        }
        for (b, (button, _, up, _)) in BUTTONS.iter().enumerate() {
            if std::mem::take(&mut s.buttons[b]) {
                ffi::oc_mouse(*up, s.pos.0, s.pos.1, *button, 1, 0);
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::platform::mac::keys::{COMMAND, SHIFT};

    #[test]
    fn clicks_and_modifiers() {
        let mut s = State::default();
        let t = Instant::now();
        assert_eq!(s.count_click(0, (10.0, 10.0), t), 1);
        assert_eq!(s.count_click(0, (12.0, 10.0), t), 2);
        assert_eq!(s.count_click(0, (12.0, 10.0), t), 3);
        assert_eq!(s.count_click(0, (90.0, 10.0), t), 1, "en otro lugar");
        assert_eq!(s.count_click(2, (90.0, 10.0), t), 1, "otro botón");
        let late = t + Duration::from_secs(1);
        assert_eq!(s.count_click(2, (90.0, 10.0), late), 1, "muy tarde");
        s.keys.extend([55, 56, 8]);
        assert_eq!(s.mods(), COMMAND | SHIFT);
    }
}
