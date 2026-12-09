//! Inyección de mouse y teclado con SendInput (en la sesión del usuario).
//!
//! SendInput va desde un hilo propio que sigue el escritorio de entrada (ver
//! `desktop`): así también se escribe en la pantalla de inicio de sesión.

use std::collections::HashSet;
use std::sync::mpsc::{Sender, channel};
use std::sync::{Arc, Mutex, OnceLock};

use windows::Win32::UI::Input::KeyboardAndMouse::*;

use crate::convert::{to_absolute, wheel_delta};
use crate::keymap::scancode;
use crate::protocol::Action;
use crate::screens::{Screens, to_pixel, to_virtual_abs};

pub struct Injector {
    /// Teclas (scan code, extendida) y botones apretados, para soltarlos al final.
    keys: Mutex<HashSet<(u16, bool)>>,
    buttons: Mutex<[bool; 3]>,
    /// Qué pantalla está viendo el técnico (las coordenadas son sobre esa).
    screens: Arc<Mutex<Screens>>,
}

fn mouse(flags: MOUSE_EVENT_FLAGS, dx: i32, dy: i32, data: i32) -> INPUT {
    INPUT {
        r#type: INPUT_MOUSE,
        Anonymous: INPUT_0 {
            mi: MOUSEINPUT {
                dx,
                dy,
                mouseData: data as u32,
                dwFlags: flags,
                time: 0,
                dwExtraInfo: 0,
            },
        },
    }
}

fn key(scan: u16, flags: KEYBD_EVENT_FLAGS) -> INPUT {
    INPUT {
        r#type: INPUT_KEYBOARD,
        Anonymous: INPUT_0 {
            ki: KEYBDINPUT {
                wVk: VIRTUAL_KEY(0),
                wScan: scan,
                dwFlags: flags,
                time: 0,
                dwExtraInfo: 0,
            },
        },
    }
}

/// Lote de eventos para el hilo de entrada.
struct Batch(Vec<INPUT>);
// INPUT solo tiene números: se puede mandar a otro hilo.
unsafe impl Send for Batch {}

static INPUT_TX: OnceLock<Mutex<Sender<Batch>>> = OnceLock::new();

fn sender() -> &'static Mutex<Sender<Batch>> {
    INPUT_TX.get_or_init(|| {
        let (tx, rx) = channel::<Batch>();
        std::thread::spawn(move || {
            for Batch(inputs) in rx {
                if let Some(name) = super::desktop::follow() {
                    crate::logf!("entrada: escritorio {name}");
                }
                unsafe {
                    SendInput(&inputs, std::mem::size_of::<INPUT>() as i32);
                }
            }
        });
        Mutex::new(tx)
    })
}

fn send(inputs: &[INPUT]) {
    let _ = sender().lock().unwrap().send(Batch(inputs.to_vec()));
}

const BUTTON_FLAGS: [(MOUSE_EVENT_FLAGS, MOUSE_EVENT_FLAGS); 3] = [
    (MOUSEEVENTF_LEFTDOWN, MOUSEEVENTF_LEFTUP),
    (MOUSEEVENTF_MIDDLEDOWN, MOUSEEVENTF_MIDDLEUP),
    (MOUSEEVENTF_RIGHTDOWN, MOUSEEVENTF_RIGHTUP),
];

impl Injector {
    pub fn new(screens: Arc<Mutex<Screens>>) -> Self {
        Injector {
            keys: Mutex::default(),
            buttons: Mutex::default(),
            screens,
        }
    }

    /// Movimiento absoluto al punto (0..1) de lo que ve el técnico. Con la lista de
    /// pantallas, sobre todo el escritorio virtual; sin ella, sobre la principal.
    fn move_to(&self, x: f64, y: f64) -> INPUT {
        let s = self.screens.lock().unwrap();
        if let (Some(view), Some(desk)) = (s.view(), s.desktop()) {
            let (px, py) = to_pixel(x, y, view);
            let (ax, ay) = to_virtual_abs(px, py, desk);
            return mouse(
                MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK,
                ax,
                ay,
                0,
            );
        }
        mouse(
            MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE,
            to_absolute(x),
            to_absolute(y),
            0,
        )
    }

    pub fn inject(&self, a: &Action) {
        match a {
            Action::MouseMove { x, y } => send(&[self.move_to(*x, *y)]),
            Action::MouseButton { x, y, button, down } => {
                let b = (*button as usize).min(2);
                let (d, u) = BUTTON_FLAGS[b];
                self.buttons.lock().unwrap()[b] = *down;
                send(&[
                    self.move_to(*x, *y),
                    mouse(if *down { d } else { u }, 0, 0, 0),
                ]);
            }
            Action::Wheel { dx, dy } => {
                let mut v = Vec::new();
                let wy = wheel_delta(*dy);
                if wy != 0 {
                    v.push(mouse(MOUSEEVENTF_WHEEL, 0, 0, wy));
                }
                let wx = -wheel_delta(*dx); // horizontal: positivo = derecha en ambos lados
                if wx != 0 {
                    v.push(mouse(MOUSEEVENTF_HWHEEL, 0, 0, wx));
                }
                send(&v);
            }
            Action::Key {
                code,
                key: text,
                down,
            } => {
                if let Some((sc, ext)) = scancode(code) {
                    let mut flags = KEYEVENTF_SCANCODE;
                    if ext {
                        flags |= KEYEVENTF_EXTENDEDKEY;
                    }
                    if !down {
                        flags |= KEYEVENTF_KEYUP;
                    }
                    {
                        let mut k = self.keys.lock().unwrap();
                        if *down {
                            k.insert((sc, ext));
                        } else {
                            k.remove(&(sc, ext));
                        }
                    }
                    send(&[key(sc, flags)]);
                } else if *down && text.chars().count() == 1 {
                    // Tecla sin código físico conocido: se escribe el carácter.
                    let mut v = Vec::new();
                    for u in text.encode_utf16() {
                        v.push(key(u, KEYEVENTF_UNICODE));
                        v.push(key(u, KEYEVENTF_UNICODE | KEYEVENTF_KEYUP));
                    }
                    send(&v);
                }
            }
        }
    }

    /// Suelta todo lo que haya quedado apretado (evita Ctrl o Shift "pegados").
    pub fn release_all(&self) {
        let mut v = Vec::new();
        for (sc, ext) in self.keys.lock().unwrap().drain() {
            let mut flags = KEYEVENTF_SCANCODE | KEYEVENTF_KEYUP;
            if ext {
                flags |= KEYEVENTF_EXTENDEDKEY;
            }
            v.push(key(sc, flags));
        }
        let mut b = self.buttons.lock().unwrap();
        for (i, down) in b.iter_mut().enumerate() {
            if *down {
                v.push(mouse(BUTTON_FLAGS[i].1, 0, 0, 0));
                *down = false;
            }
        }
        if !v.is_empty() {
            send(&v);
        }
    }
}
