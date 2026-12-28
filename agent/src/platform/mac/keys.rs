//! `KeyboardEvent.code` (tecla física) → código de tecla de macOS, y modificadores.
//!
//! El técnico suele estar en Windows: Ctrl izquierdo actúa como Comando (Ctrl+C copia).
//! La tecla Windows, o Comando si el técnico usa una Mac, también es Comando. El Control
//! de macOS queda en el Ctrl derecho.

pub const SHIFT: u64 = 1 << 17;
pub const CONTROL: u64 = 1 << 18;
pub const OPTION: u64 = 1 << 19;
pub const COMMAND: u64 = 1 << 20;

/// Modificador que representa un código de tecla de macOS (0 = ninguno).
pub fn modifier(key: u16) -> u64 {
    match key {
        56 | 60 => SHIFT,
        59 | 62 => CONTROL,
        58 | 61 => OPTION,
        55 | 54 => COMMAND,
        _ => 0,
    }
}

/// Marcas que macOS espera en las teclas de función, las flechas y el teclado numérico.
pub fn key_flags(key: u16) -> u64 {
    const NUMERIC_PAD: u64 = 1 << 21;
    const FN: u64 = 1 << 23;
    match key {
        123..=126 => NUMERIC_PAD | FN,
        65..=92 => NUMERIC_PAD,
        96..=122 => FN,
        _ => 0,
    }
}

pub fn keycode(code: &str) -> Option<u16> {
    Some(match code {
        "KeyA" => 0,
        "KeyS" => 1,
        "KeyD" => 2,
        "KeyF" => 3,
        "KeyH" => 4,
        "KeyG" => 5,
        "KeyZ" => 6,
        "KeyX" => 7,
        "KeyC" => 8,
        "KeyV" => 9,
        "IntlBackslash" => 10,
        "KeyB" => 11,
        "KeyQ" => 12,
        "KeyW" => 13,
        "KeyE" => 14,
        "KeyR" => 15,
        "KeyY" => 16,
        "KeyT" => 17,
        "Digit1" => 18,
        "Digit2" => 19,
        "Digit3" => 20,
        "Digit4" => 21,
        "Digit6" => 22,
        "Digit5" => 23,
        "Equal" => 24,
        "Digit9" => 25,
        "Digit7" => 26,
        "Minus" => 27,
        "Digit8" => 28,
        "Digit0" => 29,
        "BracketRight" => 30,
        "KeyO" => 31,
        "KeyU" => 32,
        "BracketLeft" => 33,
        "KeyI" => 34,
        "KeyP" => 35,
        "Enter" => 36,
        "KeyL" => 37,
        "KeyJ" => 38,
        "Quote" => 39,
        "KeyK" => 40,
        "Semicolon" => 41,
        "Backslash" => 42,
        "Comma" => 43,
        "Slash" => 44,
        "KeyN" => 45,
        "KeyM" => 46,
        "Period" => 47,
        "Tab" => 48,
        "Space" => 49,
        "Backquote" => 50,
        "Backspace" => 51,
        "Escape" => 53,
        "MetaRight" => 54,
        "ControlLeft" | "MetaLeft" => 55,
        "ShiftLeft" => 56,
        "CapsLock" => 57,
        "AltLeft" => 58,
        "ShiftRight" => 60,
        "AltRight" => 61,
        "ControlRight" => 62,
        "NumpadDecimal" => 65,
        "NumpadMultiply" => 67,
        "NumpadAdd" => 69,
        "NumLock" => 71,
        "NumpadDivide" => 75,
        "NumpadEnter" => 76,
        "NumpadSubtract" => 78,
        "Numpad0" => 82,
        "Numpad1" => 83,
        "Numpad2" => 84,
        "Numpad3" => 85,
        "Numpad4" => 86,
        "Numpad5" => 87,
        "Numpad6" => 88,
        "Numpad7" => 89,
        "Numpad8" => 91,
        "Numpad9" => 92,
        "F5" => 96,
        "F6" => 97,
        "F7" => 98,
        "F3" => 99,
        "F8" => 100,
        "F9" => 101,
        "F11" => 103,
        "F10" => 109,
        "F12" => 111,
        "Insert" => 114,
        "Home" => 115,
        "PageUp" => 116,
        "Delete" => 117,
        "F4" => 118,
        "End" => 119,
        "F2" => 120,
        "PageDown" => 121,
        "F1" => 122,
        "ArrowLeft" => 123,
        "ArrowRight" => 124,
        "ArrowDown" => 125,
        "ArrowUp" => 126,
        _ => return None,
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn letters_digits_and_modifiers() {
        let mut seen = std::collections::HashSet::new();
        for c in 'A'..='Z' {
            let k = keycode(&format!("Key{c}")).unwrap();
            assert!(seen.insert(k) && modifier(k) == 0, "{c}");
        }
        for n in 0..=9 {
            assert!(seen.insert(keycode(&format!("Digit{n}")).unwrap()));
            assert!(seen.insert(keycode(&format!("Numpad{n}")).unwrap()));
        }
        for n in 1..=12 {
            assert!(seen.insert(keycode(&format!("F{n}")).unwrap()));
        }
        let m = |c| modifier(keycode(c).unwrap());
        assert_eq!(m("ControlLeft"), COMMAND);
        assert_eq!(m("MetaLeft"), COMMAND);
        assert_eq!(m("ControlRight"), CONTROL);
        assert_eq!(m("AltLeft"), OPTION);
        assert_eq!(m("ShiftRight"), SHIFT);
        assert_eq!(keycode("MediaPlayPause"), None);
        let f = |c| key_flags(keycode(c).unwrap());
        assert_eq!(f("KeyV") | f("Space") | f("MetaLeft") | f("Backspace"), 0);
        assert!(f("ArrowUp") != 0 && f("F5") != 0 && f("Delete") != 0 && f("Numpad5") != 0);
    }
}
