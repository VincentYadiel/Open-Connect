//! Lee los datos de conexión que el servidor añade al final del .exe.
//!
//! Formato: `[.exe][payload JSON][u32 LE: largo][8 bytes: "SOPTKT01"]`
//! (debe coincidir con `server/internal/overlay`).
//!
//! Lleva un ticket (sesión con código), un token de inscripción (acceso
//! desatendido) o los dos: el programa del código también se instala.

use serde::Deserialize;

pub const MAGIC: &[u8; 8] = b"SOPTKT01";
pub const MAX_PAYLOAD: usize = 4096;
const TRAILER: usize = 4 + MAGIC.len();

#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Payload {
    pub v: u32,
    pub server: String,
    #[serde(default)]
    pub ticket: Option<String>,
    #[serde(default)]
    pub enroll: Option<String>,
    /// Clave pública (hex) con la que este servidor firma las actualizaciones.
    #[serde(default)]
    pub update_key: Option<String>,
    /// Nombre de la marca propia (servidores con agentes 0.10.0 o mayores).
    #[serde(default)]
    pub brand: Option<String>,
}

impl Payload {
    /// Ticket de la sesión con código ("" si es un instalador).
    pub fn ticket(&self) -> &str {
        self.ticket.as_deref().unwrap_or("")
    }
}

#[derive(Debug, PartialEq, Eq)]
pub enum Error {
    NotFound,
    Invalid(&'static str),
}

impl std::fmt::Display for Error {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            Error::NotFound => f.write_str(tr!(
                "El programa no tiene datos de conexión (descárgalo de nuevo).",
                "The program has no connection data (download it again)."
            )),
            Error::Invalid(m) => write!(
                f,
                "{}: {m}",
                tr!("Datos de conexión inválidos", "Invalid connection data")
            ),
        }
    }
}

/// Lee el overlay del contenido completo del archivo.
pub fn parse(file: &[u8]) -> Result<Payload, Error> {
    if file.len() < TRAILER || &file[file.len() - MAGIC.len()..] != MAGIC {
        return Err(Error::NotFound);
    }
    let len_at = file.len() - TRAILER;
    let n = u32::from_le_bytes(file[len_at..len_at + 4].try_into().unwrap()) as usize;
    if n == 0 || n > MAX_PAYLOAD || n > len_at {
        return Err(Error::Invalid("largo"));
    }
    let body = &file[len_at - n..len_at];
    let p: Payload = serde_json::from_slice(body).map_err(|_| Error::Invalid("json"))?;
    let has = |o: &Option<String>| o.as_deref().is_some_and(|t| !t.is_empty());
    if p.v != 1 || (!has(&p.ticket) && !has(&p.enroll)) {
        return Err(Error::Invalid("versión o ticket"));
    }
    validate_server(&p.server)?;
    Ok(p)
}

/// Largo del .exe sin el overlay (el archivo entero si no tiene).
pub fn exe_len(file: &[u8]) -> usize {
    if file.len() < TRAILER || &file[file.len() - MAGIC.len()..] != MAGIC {
        return file.len();
    }
    let len_at = file.len() - TRAILER;
    let n = u32::from_le_bytes(file[len_at..len_at + 4].try_into().unwrap()) as usize;
    if n > MAX_PAYLOAD || n > len_at {
        return file.len();
    }
    len_at - n
}

/// El servidor tiene que ser https://host (sin ruta, usuario ni consulta).
/// En compilaciones de depuración se acepta también http:// para pruebas locales.
pub fn validate_server(s: &str) -> Result<(), Error> {
    let rest = if let Some(r) = s.strip_prefix("https://") {
        r
    } else if cfg!(debug_assertions) && s.starts_with("http://") {
        &s[7..]
    } else {
        return Err(Error::Invalid("el servidor debe usar https"));
    };
    let ok = !rest.is_empty()
        && rest.len() <= 253
        && rest
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || matches!(c, '.' | '-' | ':'));
    if !ok {
        return Err(Error::Invalid("host del servidor"));
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn build(json: &str) -> Vec<u8> {
        let mut v = b"MZ-exe-falso".to_vec();
        v.extend_from_slice(json.as_bytes());
        v.extend_from_slice(&(json.len() as u32).to_le_bytes());
        v.extend_from_slice(MAGIC);
        v
    }

    #[test]
    fn roundtrip_go_format() {
        // Mismo formato que produce server/internal/overlay (json.Marshal de Go).
        let f = build(r#"{"v":1,"server":"https://ayuda.example.com","ticket":"abc_-123"}"#);
        let p = parse(&f).unwrap();
        assert_eq!(p.server, "https://ayuda.example.com");
        assert_eq!(p.ticket(), "abc_-123");
        assert_eq!(p.enroll, None);
        assert_eq!(exe_len(&f), b"MZ-exe-falso".len());
        assert_eq!(exe_len(b"MZ sin overlay"), 14);
    }

    #[test]
    fn enroll_payload() {
        let p = parse(&build(r#"{"v":1,"server":"https://a.b","enroll":"tok"}"#)).unwrap();
        assert_eq!(p.enroll.as_deref(), Some("tok"));
        assert_eq!(p.ticket(), "");
        // Al menos uno; los dos juntos es el programa del código, que también se instala.
        assert!(parse(&build(r#"{"v":1,"server":"https://a.b"}"#)).is_err());
        let both = parse(&build(
            r#"{"v":1,"server":"https://a.b","ticket":"t","enroll":"e"}"#,
        ))
        .unwrap();
        assert_eq!((both.ticket(), both.enroll.as_deref()), ("t", Some("e")));
        assert!(parse(&build(r#"{"v":1,"server":"https://a.b","enroll":""}"#)).is_err());
    }

    #[test]
    fn rejects_bad_input() {
        assert_eq!(parse(b"MZ sin overlay"), Err(Error::NotFound));
        assert!(parse(&build(r#"{"v":2,"server":"https://a.b","ticket":"t"}"#)).is_err());
        assert!(
            parse(&build(
                r#"{"v":1,"server":"https://a.b","ticket":"t","x":1}"#
            ))
            .is_err()
        );
        assert!(parse(&build(r#"{"v":1,"server":"ftp://a.b","ticket":"t"}"#)).is_err());
        assert!(
            parse(&build(
                r#"{"v":1,"server":"https://evil.test/@x","ticket":"t"}"#
            ))
            .is_err()
        );
        let mut f = build(r#"{"v":1,"server":"https://a.b","ticket":"t"}"#);
        let at = f.len() - 12;
        f[at..at + 4].copy_from_slice(&u32::MAX.to_le_bytes());
        assert!(parse(&f).is_err());
    }
}
