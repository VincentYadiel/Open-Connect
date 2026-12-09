//! Mensajes del WebSocket (deben coincidir con `server/internal/relay`).

use serde::{Deserialize, Serialize};

/// Portapapeles: tamaño máximo del texto (bytes UTF-8) y del mensaje JSON, como en
/// `server/internal/relay/clipboard.go`.
pub const MAX_CLIPBOARD_TEXT: usize = 64 << 10;
pub const MAX_CLIPBOARD_MSG: usize = 200 << 10;

/// Mensajes de texto que el servidor envía al agente.
#[derive(Debug, Clone, PartialEq, Deserialize)]
#[serde(tag = "type", rename_all = "lowercase")]
pub enum ServerMsg {
    State {
        state: String,
        #[serde(default)]
        console: Option<bool>,
        #[serde(default)]
        agent: Option<bool>,
        /// Nombre del técnico conectado (cuando hay consola).
        #[serde(default)]
        operator: Option<String>,
    },
    Input(Input),
    Ended {
        reason: String,
    },
    /// Texto que pegó el técnico.
    Clipboard {
        text: String,
    },
    /// La consola enciende o apaga el envío de lo que copia el usuario.
    #[serde(rename = "clipboard_sync")]
    ClipboardSync {
        enabled: bool,
    },
    /// Qué pantalla mostrar (-1 = todas).
    #[serde(rename = "select_screen")]
    SelectScreen {
        index: i32,
    },
    // Archivos (docs/protocolo.md). El servidor ya validó el esquema.
    #[serde(rename = "fs_list")]
    FsList {
        req: u32,
        path: String,
    },
    #[serde(rename = "fs_download")]
    FsDownload {
        id: u32,
        path: String,
        offset: u64,
    },
    #[serde(rename = "fs_upload")]
    FsUpload {
        id: u32,
        dir: String,
        name: String,
        size: u64,
        overwrite: bool,
    },
    #[serde(rename = "fs_upload_done")]
    FsUploadDone {
        id: u32,
        sha256: String,
    },
    #[serde(rename = "fs_cancel")]
    FsCancel {
        id: u32,
    },
    #[serde(rename = "fs_ack")]
    FsAck {
        id: u32,
        offset: u64,
    },
}

/// Evento de entrada con coordenadas normalizadas 0..1.
#[derive(Debug, Clone, PartialEq, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Input {
    pub kind: String,
    pub x: Option<f64>,
    pub y: Option<f64>,
    pub button: Option<u8>,
    pub dx: Option<f64>,
    pub dy: Option<f64>,
    #[serde(default)]
    pub code: String,
    #[serde(default)]
    pub key: String,
}

/// Entrada ya validada, lista para inyectar.
#[derive(Debug, Clone, PartialEq)]
pub enum Action {
    MouseMove {
        x: f64,
        y: f64,
    },
    MouseButton {
        x: f64,
        y: f64,
        button: u8,
        down: bool,
    },
    Wheel {
        dx: f64,
        dy: f64,
    },
    Key {
        code: String,
        key: String,
        down: bool,
    },
}

impl Input {
    /// Vuelve a validar lo que ya validó el servidor (defensa en profundidad).
    pub fn action(&self) -> Option<Action> {
        let unit = |v: Option<f64>| v.filter(|v| v.is_finite() && (0.0..=1.0).contains(v));
        match self.kind.as_str() {
            "mousemove" => Some(Action::MouseMove {
                x: unit(self.x)?,
                y: unit(self.y)?,
            }),
            "mousedown" | "mouseup" => {
                let button = self.button.filter(|b| *b <= 2)?;
                Some(Action::MouseButton {
                    x: unit(self.x)?,
                    y: unit(self.y)?,
                    button,
                    down: self.kind == "mousedown",
                })
            }
            "wheel" => {
                let ok = |v: Option<f64>| v.unwrap_or(0.0).clamp(-10000.0, 10000.0);
                if self.dx.is_none() && self.dy.is_none() {
                    return None;
                }
                Some(Action::Wheel {
                    dx: ok(self.dx),
                    dy: ok(self.dy),
                })
            }
            "keydown" | "keyup" => {
                let code_ok = !self.code.is_empty()
                    && self.code.len() <= 32
                    && self.code.chars().all(|c| c.is_ascii_alphanumeric());
                if !code_ok || self.key.is_empty() || self.key.chars().count() > 32 {
                    return None;
                }
                Some(Action::Key {
                    code: self.code.clone(),
                    key: self.key.clone(),
                    down: self.kind == "keydown",
                })
            }
            _ => None,
        }
    }
}

/// Limpia el nombre del técnico antes de mostrarlo: sin caracteres de control,
/// hasta 40 caracteres.
pub fn clean_name(s: &str) -> String {
    s.chars()
        .filter(|c| !c.is_control())
        .take(40)
        .collect::<String>()
        .trim()
        .to_string()
}

/// Mensajes de texto que el agente envía.
#[derive(Debug, Serialize)]
#[serde(tag = "type", rename_all = "lowercase")]
pub enum AgentMsg<'a> {
    Consent {
        granted: bool,
    },
    Screen {
        width: u32,
        height: u32,
    },
    End {
        reason: &'a str,
    },
    /// Texto que copió el usuario del equipo.
    Clipboard {
        text: &'a str,
    },
    /// Pantallas del equipo y cuál se muestra (-1 = todas).
    Screens {
        screens: &'a [crate::screens::Screen],
        selected: i32,
    },
}

impl AgentMsg<'_> {
    pub fn to_json(&self) -> String {
        serde_json::to_string(self).expect("serialización")
    }
}

/// Si el texto copiado se puede enviar: no vacío, sin NUL y dentro de los límites.
pub fn clipboard_msg(text: &str) -> Option<String> {
    if text.is_empty() || text.len() > MAX_CLIPBOARD_TEXT || text.contains('\0') {
        return None;
    }
    let json = AgentMsg::Clipboard { text }.to_json();
    (json.len() <= MAX_CLIPBOARD_MSG).then_some(json)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn screens_messages() {
        let m: ServerMsg = serde_json::from_str(r#"{"type":"select_screen","index":-1}"#).unwrap();
        assert_eq!(m, ServerMsg::SelectScreen { index: -1 });
        let list = [crate::screens::Screen {
            x: -1280,
            y: 0,
            width: 1280,
            height: 1024,
            primary: false,
        }];
        assert_eq!(
            AgentMsg::Screens {
                screens: &list,
                selected: 0
            }
            .to_json(),
            r#"{"type":"screens","screens":[{"x":-1280,"y":0,"width":1280,"height":1024,"primary":false}],"selected":0}"#
        );
    }

    #[test]
    fn clipboard_messages() {
        let m: ServerMsg =
            serde_json::from_str(r#"{"type":"clipboard","text":"hola\nchau"}"#).unwrap();
        assert_eq!(
            m,
            ServerMsg::Clipboard {
                text: "hola\nchau".into()
            }
        );
        let m: ServerMsg =
            serde_json::from_str(r#"{"type":"clipboard_sync","enabled":true}"#).unwrap();
        assert_eq!(m, ServerMsg::ClipboardSync { enabled: true });
        assert_eq!(
            clipboard_msg("ñ").as_deref(),
            Some(r#"{"type":"clipboard","text":"ñ"}"#)
        );
        assert!(clipboard_msg("").is_none());
        assert!(clipboard_msg("a\0b").is_none());
        assert!(clipboard_msg(&"a".repeat(MAX_CLIPBOARD_TEXT + 1)).is_none());
        assert!(clipboard_msg(&"a".repeat(MAX_CLIPBOARD_TEXT)).is_some());
        // Muchos caracteres de control: el JSON escapado pasaría del máximo.
        assert!(clipboard_msg(&"\u{1}".repeat(MAX_CLIPBOARD_TEXT)).is_none());
    }

    #[test]
    fn parses_server_messages() {
        let m: ServerMsg =
            serde_json::from_str(r#"{"type":"state","state":"agent_connected","console":false}"#)
                .unwrap();
        assert_eq!(
            m,
            ServerMsg::State {
                state: "agent_connected".into(),
                console: Some(false),
                agent: None,
                operator: None,
            }
        );
        let m: ServerMsg = serde_json::from_str(
            r#"{"type":"state","state":"active","console":true,"operator":"Vincent G."}"#,
        )
        .unwrap();
        assert!(matches!(m, ServerMsg::State { operator: Some(ref o), .. } if o == "Vincent G."));
        assert_eq!(clean_name("  Ana\u{7}\nPérez "), "AnaPérez");
        let m: ServerMsg = serde_json::from_str(r#"{"type":"ended","reason":"operator"}"#).unwrap();
        assert_eq!(
            m,
            ServerMsg::Ended {
                reason: "operator".into()
            }
        );
        let m: ServerMsg =
            serde_json::from_str(r#"{"type":"input","kind":"mousemove","x":0.5,"y":0.25}"#)
                .unwrap();
        match m {
            ServerMsg::Input(i) => {
                assert_eq!(i.action(), Some(Action::MouseMove { x: 0.5, y: 0.25 }))
            }
            _ => panic!(),
        }
        assert!(serde_json::from_str::<ServerMsg>(r#"{"type":"exec","cmd":"x"}"#).is_err());
    }

    #[test]
    fn input_validation() {
        let i = |s: &str| serde_json::from_str::<Input>(s).unwrap().action();
        assert!(i(r#"{"kind":"mousemove","x":1.5,"y":0}"#).is_none());
        assert!(i(r#"{"kind":"mousedown","x":0.1,"y":0.1,"button":3}"#).is_none());
        assert!(i(r#"{"kind":"wheel"}"#).is_none());
        assert!(i(r#"{"kind":"keydown","code":"Key<A>","key":"a"}"#).is_none());
        assert_eq!(
            i(r#"{"kind":"mouseup","x":0,"y":1,"button":2}"#),
            Some(Action::MouseButton {
                x: 0.0,
                y: 1.0,
                button: 2,
                down: false
            })
        );
        assert_eq!(
            i(r#"{"kind":"wheel","dy":-120}"#),
            Some(Action::Wheel {
                dx: 0.0,
                dy: -120.0
            })
        );
        assert!(
            serde_json::from_str::<Input>(r#"{"kind":"mousemove","x":0,"y":0,"evil":1}"#).is_err()
        );
    }

    #[test]
    fn agent_messages_match_server_schema() {
        assert_eq!(
            AgentMsg::Consent { granted: true }.to_json(),
            r#"{"type":"consent","granted":true}"#
        );
        assert_eq!(
            AgentMsg::Screen {
                width: 1920,
                height: 1080
            }
            .to_json(),
            r#"{"type":"screen","width":1920,"height":1080}"#
        );
        assert_eq!(
            AgentMsg::End { reason: "user" }.to_json(),
            r#"{"type":"end","reason":"user"}"#
        );
    }
}
