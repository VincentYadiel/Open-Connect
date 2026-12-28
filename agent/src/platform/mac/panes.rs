//! Nombres de los permisos en Ajustes: Apple los cambió varias veces, y en español son
//! distintos en España y en Latinoamérica. Salen de los textos de macOS 26.7 y de la guía
//! de Apple para macOS 27. El de macOS 27.0 a 27.2 en español es traducción nuestra: la guía
//! ya no lo nombra.

pub struct Names {
    pub settings: &'static str,
    pub screen: &'static str,
    pub input: &'static str,
    /// Aviso extra para el permiso de control (macOS 27.3 muestra varias advertencias).
    pub warning: Option<&'static str>,
}

/// `os`: versión mayor * 100 + menor. `spain`: español de España.
pub fn names(os: i32, es: bool, spain: bool) -> Names {
    let pick = |en, latam, eu| match (es, spain) {
        (false, _) => en,
        (true, false) => latam,
        (true, true) => eu,
    };
    Names {
        settings: if os < 1300 {
            pick(
                "System Preferences › Security & Privacy › Privacy",
                "Preferencias del Sistema › Seguridad y privacidad › Privacidad",
                "Preferencias del Sistema › Seguridad y privacidad › Privacidad",
            )
        } else {
            pick(
                "System Settings › Privacy & Security",
                "Configuración del Sistema › Privacidad y seguridad",
                "Ajustes del Sistema › Privacidad y seguridad",
            )
        },
        screen: if os < 1500 {
            pick(
                "Screen Recording",
                "Grabación de pantalla",
                "Grabación de pantalla",
            )
        } else {
            pick(
                "Screen & System Audio Recording",
                "Grabación de audio del sistema y pantalla",
                "Grabación de pantalla y del audio del sistema",
            )
        },
        input: if os < 2700 {
            pick("Accessibility", "Accesibilidad", "Accesibilidad")
        } else if os < 2703 {
            pick(
                "Device Control and Data Access",
                "Controlar el dispositivo y acceder a los datos (antes «Accesibilidad»)",
                "Controlar el dispositivo y acceder a los datos (antes «Accesibilidad»)",
            )
        } else {
            pick(
                "System & App Protection Override",
                "Anular la protección del sistema y de las apps",
                "Anulación de las protecciones del sistema y las apps",
            )
        },
        warning: (os >= 2703).then(|| {
            pick(
                "macOS will show several warnings before turning on the control permission: it shows them for any remote support app. Continue only if you asked for this help.",
                "macOS mostrará varias advertencias antes de activar el permiso de control: las muestra con cualquier programa de asistencia remota. Continúa solo si tú pediste esta ayuda.",
                "macOS mostrará varias advertencias antes de activar el permiso de control: las muestra con cualquier programa de asistencia remota. Continúa solo si tú pediste esta ayuda.",
            )
        }),
    }
}

#[cfg(test)]
mod tests {
    use super::names;

    #[test]
    fn by_version() {
        assert!(
            names(1203, false, false)
                .settings
                .starts_with("System Preferences")
        );
        assert_eq!(names(1406, false, false).screen, "Screen Recording");
        let tahoe = names(2607, true, false);
        assert_eq!(tahoe.input, "Accesibilidad");
        assert_eq!(tahoe.screen, "Grabación de audio del sistema y pantalla");
        assert!(tahoe.warning.is_none());
        assert_eq!(
            names(2701, false, false).input,
            "Device Control and Data Access"
        );
        let now = names(2703, false, false);
        assert_eq!(now.input, "System & App Protection Override");
        assert!(now.warning.is_some());
        // Las que vengan después siguen como la última conocida.
        assert_eq!(names(2800, false, false).input, now.input);
    }
}
