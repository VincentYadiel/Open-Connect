//! Varias pantallas (decisión del usuario, 2026-11-29): la lista de pantallas del
//! equipo, cuál se está mostrando (-1 = todas juntas) y la conversión de lo que hace
//! el técnico (coordenadas 0..1 sobre lo que ve) a coordenadas del escritorio de
//! Windows. Es independiente del sistema operativo: así se prueba en Linux.

use serde::Serialize;

/// Todas las pantallas juntas, como el escritorio del usuario.
pub const ALL: i32 = -1;
/// Como `MaxScreens` del servidor.
pub const MAX_SCREENS: usize = 16;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub struct Rect {
    pub x: i32,
    pub y: i32,
    pub w: i32,
    pub h: i32,
}

impl Rect {
    pub fn union(self, o: Rect) -> Rect {
        let (x0, y0) = (self.x.min(o.x), self.y.min(o.y));
        let (x1, y1) = (
            (self.x + self.w).max(o.x + o.w),
            (self.y + self.h).max(o.y + o.h),
        );
        Rect {
            x: x0,
            y: y0,
            w: x1 - x0,
            h: y1 - y0,
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
pub struct Screen {
    pub x: i32,
    pub y: i32,
    pub width: i32,
    pub height: i32,
    pub primary: bool,
}

impl Screen {
    pub fn rect(&self) -> Rect {
        Rect {
            x: self.x,
            y: self.y,
            w: self.width,
            h: self.height,
        }
    }
}

/// Pantallas del equipo y cuál se muestra. `generation` cambia con cada cambio
/// (la captura la mira para saber que tiene que empezar de nuevo).
#[derive(Debug, Clone, Default)]
pub struct Screens {
    pub list: Vec<Screen>,
    pub selected: i32,
    pub generation: u32,
}

impl Screens {
    /// Pantallas ordenadas de izquierda a derecha (y de arriba abajo), hasta 16, sin
    /// tamaños vacíos. Empieza mostrando la principal.
    pub fn new(mut list: Vec<Screen>) -> Screens {
        list.retain(|s| s.width > 0 && s.height > 0);
        list.sort_by_key(|s| (s.x, s.y));
        list.truncate(MAX_SCREENS);
        // Una sola principal (si Windows no marca ninguna, la primera).
        let p = list.iter().position(|s| s.primary).unwrap_or(0);
        for (i, s) in list.iter_mut().enumerate() {
            s.primary = i == p;
        }
        let selected = if list.is_empty() { ALL } else { p as i32 };
        Screens {
            list,
            selected,
            generation: 0,
        }
    }

    /// Cambia la lista (se enchufó o desenchufó un monitor). Si la pantalla elegida
    /// ya no está, vuelve a la principal. Devuelve si cambió algo.
    pub fn update(&mut self, fresh: Screens) -> bool {
        if fresh.list == self.list {
            return false;
        }
        let new_sel = if self.selected == ALL {
            ALL
        } else {
            self.list
                .get(self.selected as usize)
                .and_then(|cur| fresh.list.iter().position(|s| s == cur))
                .map(|i| i as i32)
                .unwrap_or(fresh.selected)
        };
        self.list = fresh.list;
        self.selected = new_sel;
        self.generation = self.generation.wrapping_add(1);
        true
    }

    /// Elige qué mostrar. Devuelve false si el índice no existe.
    pub fn select(&mut self, index: i32) -> bool {
        if index != ALL && (index < 0 || index as usize >= self.list.len()) {
            return false;
        }
        if index != self.selected {
            self.selected = index;
            self.generation = self.generation.wrapping_add(1);
        }
        true
    }

    /// Todo el escritorio (la unión de las pantallas).
    pub fn desktop(&self) -> Option<Rect> {
        self.list.iter().map(Screen::rect).reduce(Rect::union)
    }

    /// Lo que se está mostrando.
    pub fn view(&self) -> Option<Rect> {
        if self.selected == ALL {
            self.desktop()
        } else {
            self.list.get(self.selected as usize).map(Screen::rect)
        }
    }
}

/// Coordenada 0..1 sobre lo que ve el técnico → píxel del escritorio de Windows.
pub fn to_pixel(nx: f64, ny: f64, view: Rect) -> (i32, i32) {
    let f = |n: f64, base: i32, len: i32| {
        let n = if n.is_finite() {
            n.clamp(0.0, 1.0)
        } else {
            0.0
        };
        base + (n * (len - 1).max(0) as f64).round() as i32
    };
    (f(nx, view.x, view.w), f(ny, view.y, view.h))
}

/// Píxel del escritorio → coordenada absoluta 0..65535 de SendInput sobre todo el
/// escritorio virtual (MOUSEEVENTF_VIRTUALDESK).
pub fn to_virtual_abs(px: i32, py: i32, desktop: Rect) -> (i32, i32) {
    let f = |p: i32, base: i32, len: i32| {
        let span = (len - 1).max(1) as f64;
        (((p - base) as f64) * 65535.0 / span)
            .round()
            .clamp(0.0, 65535.0) as i32
    };
    (f(px, desktop.x, desktop.w), f(py, desktop.y, desktop.h))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn scr(x: i32, y: i32, w: i32, h: i32, primary: bool) -> Screen {
        Screen {
            x,
            y,
            width: w,
            height: h,
            primary,
        }
    }

    #[test]
    fn order_primary_and_view() {
        // Windows: la principal en 0,0 y otra a la izquierda, más alta.
        let s = Screens::new(vec![
            scr(0, 0, 1920, 1080, true),
            scr(-1280, -200, 1280, 1024, false),
        ]);
        assert_eq!(s.list[0].x, -1280, "de izquierda a derecha");
        assert_eq!(s.selected, 1, "empieza en la principal");
        assert_eq!(
            s.view(),
            Some(Rect {
                x: 0,
                y: 0,
                w: 1920,
                h: 1080
            })
        );
        assert_eq!(
            s.desktop(),
            Some(Rect {
                x: -1280,
                y: -200,
                w: 3200,
                h: 1280
            })
        );
        let mut s = s;
        assert!(s.select(ALL));
        assert_eq!(s.view(), s.desktop());
        assert!(!s.select(2) && !s.select(-2));
        // Sin principal marcada: la primera.
        let s = Screens::new(vec![
            scr(0, 0, 800, 600, false),
            scr(800, 0, 800, 600, false),
        ]);
        assert_eq!(s.list.iter().filter(|x| x.primary).count(), 1);
        assert_eq!(s.selected, 0);
        // Más de 16 y tamaños vacíos.
        let many: Vec<_> = (0..20)
            .map(|i| scr(i * 10, 0, 10, 10, false))
            .chain([scr(0, 0, 0, 5, false)])
            .collect();
        assert_eq!(Screens::new(many).list.len(), MAX_SCREENS);
    }

    #[test]
    fn generation_and_hotplug() {
        let a = scr(0, 0, 1920, 1080, true);
        let b = scr(1920, 0, 1280, 1024, false);
        let mut s = Screens::new(vec![a, b]);
        let g = s.generation;
        assert!(s.select(1) && s.generation != g);
        let g = s.generation;
        assert!(
            s.select(1) && s.generation == g,
            "elegir lo mismo no reinicia la captura"
        );
        // Se desenchufa la pantalla elegida: vuelve a la principal.
        assert!(s.update(Screens::new(vec![a])));
        assert_eq!(s.selected, 0);
        assert!(!s.update(Screens::new(vec![a])), "misma lista: nada cambia");
        // Se enchufa otra a la izquierda: la elegida sigue siendo la misma pantalla.
        assert!(s.update(Screens::new(vec![a, scr(-800, 0, 800, 600, false)])));
        assert_eq!(s.list[s.selected as usize], a);
    }

    #[test]
    fn coordinates() {
        let view = Rect {
            x: 1920,
            y: -200,
            w: 1280,
            h: 1024,
        };
        assert_eq!(to_pixel(0.0, 0.0, view), (1920, -200));
        assert_eq!(to_pixel(1.0, 1.0, view), (3199, 823));
        assert_eq!(to_pixel(0.5, f64::NAN, view), (2560, -200));
        let desk = Rect {
            x: 0,
            y: -200,
            w: 3200,
            h: 1280,
        };
        assert_eq!(to_virtual_abs(0, -200, desk), (0, 0));
        assert_eq!(to_virtual_abs(3199, 1079, desk), (65535, 65535));
        assert_eq!(
            to_virtual_abs(-50, 5000, desk),
            (0, 65535),
            "fuera del escritorio: al borde"
        );
        let (ax, _) = to_virtual_abs(1920, 0, desk);
        assert_eq!(ax, (1920.0 * 65535.0 / 3199.0_f64).round() as i32);
    }
}
