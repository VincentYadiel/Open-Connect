//! Conversiones puras para la inyección de entrada.

/// Coordenada normalizada 0..1 → coordenada absoluta 0..65535 de SendInput
/// (MOUSEEVENTF_ABSOLUTE, relativa al monitor principal).
pub fn to_absolute(v: f64) -> i32 {
    (v.clamp(0.0, 1.0) * 65535.0).round() as i32
}

/// `deltaY` del navegador (píxeles; positivo = hacia abajo) → `mouseData` de Windows
/// (múltiplos de 120 = una muesca; positivo = hacia arriba). Un paso típico de rueda
/// en el navegador son 100 px.
pub fn wheel_delta(browser: f64) -> i32 {
    if browser == 0.0 || !browser.is_finite() {
        return 0;
    }
    let d = (-browser * 1.2).round() as i32;
    d.clamp(-120 * 20, 120 * 20)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn absolute() {
        assert_eq!(to_absolute(0.0), 0);
        assert_eq!(to_absolute(1.0), 65535);
        assert_eq!(to_absolute(0.5), 32768);
        assert_eq!(to_absolute(-3.0), 0);
        assert_eq!(to_absolute(7.0), 65535);
    }

    #[test]
    fn wheel() {
        assert_eq!(wheel_delta(100.0), -120);
        assert_eq!(wheel_delta(-100.0), 120);
        assert_eq!(wheel_delta(0.0), 0);
        assert_eq!(wheel_delta(1e9), -2400);
        assert_eq!(wheel_delta(f64::NAN), 0);
    }
}
