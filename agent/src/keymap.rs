//! Traduce `KeyboardEvent.code` (tecla física) a scan codes del set 1 de Windows.
//! Al inyectar la tecla física, Windows aplica la distribución de teclado del
//! cliente, igual que si la pulsara él.

/// Devuelve (scan code, es extendida).
pub fn scancode(code: &str) -> Option<(u16, bool)> {
    let letters = "QWERTYUIOP";
    let home = "ASDFGHJKL";
    let bottom = "ZXCVBNM";
    if let Some(l) = code.strip_prefix("Key") {
        let c = l.chars().next()?;
        if l.len() != 1 {
            return None;
        }
        if let Some(i) = letters.find(c) {
            return Some((0x10 + i as u16, false));
        }
        if let Some(i) = home.find(c) {
            return Some((0x1E + i as u16, false));
        }
        if let Some(i) = bottom.find(c) {
            return Some((0x2C + i as u16, false));
        }
        return None;
    }
    if let Some(d) = code.strip_prefix("Digit") {
        return match d {
            "1" | "2" | "3" | "4" | "5" | "6" | "7" | "8" | "9" => {
                Some((0x02 + d.parse::<u16>().ok()? - 1, false))
            }
            "0" => Some((0x0B, false)),
            _ => None,
        };
    }
    if let Some(n) = code.strip_prefix('F')
        && let Ok(n) = n.parse::<u16>()
    {
        return match n {
            1..=10 => Some((0x3B + n - 1, false)),
            11 => Some((0x57, false)),
            12 => Some((0x58, false)),
            _ => None,
        };
    }
    let sc = match code {
        "Escape" => (0x01, false),
        "Minus" => (0x0C, false),
        "Equal" => (0x0D, false),
        "Backspace" => (0x0E, false),
        "Tab" => (0x0F, false),
        "BracketLeft" => (0x1A, false),
        "BracketRight" => (0x1B, false),
        "Enter" => (0x1C, false),
        "ControlLeft" => (0x1D, false),
        "Semicolon" => (0x27, false),
        "Quote" => (0x28, false),
        "Backquote" => (0x29, false),
        "ShiftLeft" => (0x2A, false),
        "Backslash" => (0x2B, false),
        "Comma" => (0x33, false),
        "Period" => (0x34, false),
        "Slash" => (0x35, false),
        "ShiftRight" => (0x36, false),
        "NumpadMultiply" => (0x37, false),
        "AltLeft" => (0x38, false),
        "Space" => (0x39, false),
        "CapsLock" => (0x3A, false),
        "NumLock" => (0x45, false),
        "ScrollLock" => (0x46, false),
        "Numpad7" => (0x47, false),
        "Numpad8" => (0x48, false),
        "Numpad9" => (0x49, false),
        "NumpadSubtract" => (0x4A, false),
        "Numpad4" => (0x4B, false),
        "Numpad5" => (0x4C, false),
        "Numpad6" => (0x4D, false),
        "NumpadAdd" => (0x4E, false),
        "Numpad1" => (0x4F, false),
        "Numpad2" => (0x50, false),
        "Numpad3" => (0x51, false),
        "Numpad0" => (0x52, false),
        "NumpadDecimal" => (0x53, false),
        "IntlBackslash" => (0x56, false),
        "NumpadEnter" => (0x1C, true),
        "ControlRight" => (0x1D, true),
        "NumpadDivide" => (0x35, true),
        "PrintScreen" => (0x37, true),
        "AltRight" => (0x38, true),
        "Home" => (0x47, true),
        "ArrowUp" => (0x48, true),
        "PageUp" => (0x49, true),
        "ArrowLeft" => (0x4B, true),
        "ArrowRight" => (0x4D, true),
        "End" => (0x4F, true),
        "ArrowDown" => (0x50, true),
        "PageDown" => (0x51, true),
        "Insert" => (0x52, true),
        "Delete" => (0x53, true),
        "MetaLeft" => (0x5B, true),
        "MetaRight" => (0x5C, true),
        "ContextMenu" => (0x5D, true),
        _ => return None,
    };
    Some(sc)
}

#[cfg(test)]
mod tests {
    use super::scancode;

    #[test]
    fn common_keys() {
        assert_eq!(scancode("KeyQ"), Some((0x10, false)));
        assert_eq!(scancode("KeyA"), Some((0x1E, false)));
        assert_eq!(scancode("KeyL"), Some((0x26, false)));
        assert_eq!(scancode("KeyZ"), Some((0x2C, false)));
        assert_eq!(scancode("KeyM"), Some((0x32, false)));
        assert_eq!(scancode("Digit1"), Some((0x02, false)));
        assert_eq!(scancode("Digit9"), Some((0x0A, false)));
        assert_eq!(scancode("Digit0"), Some((0x0B, false)));
        assert_eq!(scancode("F1"), Some((0x3B, false)));
        assert_eq!(scancode("F10"), Some((0x44, false)));
        assert_eq!(scancode("F12"), Some((0x58, false)));
        assert_eq!(scancode("ArrowUp"), Some((0x48, true)));
        assert_eq!(scancode("Enter"), Some((0x1C, false)));
        assert_eq!(scancode("NumpadEnter"), Some((0x1C, true)));
    }

    #[test]
    fn unknown_keys() {
        for c in ["", "Key", "KeyAA", "Digit10", "F13", "Fn", "MediaPlayPause"] {
            assert_eq!(scancode(c), None, "{c}");
        }
    }
}
