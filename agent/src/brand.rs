//! Marca propia: el nombre y el ícono que ve el cliente (aviso de instalación, ícono
//! junto al reloj, barra del técnico, Aplicaciones). Los nombres internos (servicio,
//! carpetas, OpenConnect.exe) no cambian.
//!
//! - El programa del código la recibe en el overlay (`brand`).
//! - El servicio la recibe por la presencia (`{"type":"brand","name","icon_sha256"}`)
//!   y la guarda en la carpeta de datos (`brand.json` y `brand.ico`); el proceso
//!   auxiliar la lee de ahí.

use std::io::Read;
use std::path::{Path, PathBuf};
use std::sync::OnceLock;
use std::time::Duration;

use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};

pub const DEFAULT_NAME: &str = "Open Connect";
const BRAND_FILE: &str = "brand.json";
const ICON_FILE: &str = "brand.ico";
const MAX_ICON: u64 = 1 << 20;

static NAME: OnceLock<String> = OnceLock::new();
static ICON: OnceLock<PathBuf> = OnceLock::new();

/// Nombre válido: 1 a 40 caracteres, sin controles ni < >, sin espacios al borde.
pub fn valid_name(s: &str) -> bool {
    let n = s.chars().count();
    (1..=40).contains(&n)
        && s.trim() == s
        && !s.chars().any(|c| c.is_control() || c == '<' || c == '>')
}

/// Fija el nombre de este proceso (una sola vez; los inválidos se ignoran).
pub fn init(name: Option<&str>) {
    if let Some(n) = name.filter(|n| valid_name(n)) {
        let _ = NAME.set(n.to_string());
    }
}

/// Carga la marca guardada en `dir` (servicio y proceso auxiliar).
pub fn init_from_dir(dir: &Path) {
    if let Some(b) = load(dir) {
        init(Some(&b.name));
        if !b.icon_sha256.is_empty()
            && let Some(p) = icon_path(dir)
        {
            let _ = ICON.set(p);
        }
    }
}

/// Nombre que ve el cliente.
pub fn name() -> &'static str {
    NAME.get().map(String::as_str).unwrap_or(DEFAULT_NAME)
}

/// Ícono propio (archivo .ico), si hay.
pub fn icon() -> Option<&'static Path> {
    ICON.get().map(PathBuf::as_path)
}

/// Marca guardada en la carpeta de datos.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Brand {
    pub name: String,
    #[serde(default)]
    pub icon_sha256: String,
}

impl Brand {
    /// Valida el mensaje del servidor.
    pub fn from_msg(name: &str, icon_sha256: &str) -> Result<Self, &'static str> {
        if !valid_name(name) {
            return Err("nombre inválido");
        }
        let hex_ok = icon_sha256.len() == 64
            && icon_sha256
                .bytes()
                .all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f'));
        if !icon_sha256.is_empty() && !hex_ok {
            return Err("hash del ícono inválido");
        }
        Ok(Brand {
            name: name.into(),
            icon_sha256: icon_sha256.into(),
        })
    }
}

pub fn load(dir: &Path) -> Option<Brand> {
    let b: Brand = serde_json::from_slice(&std::fs::read(dir.join(BRAND_FILE)).ok()?).ok()?;
    valid_name(&b.name).then_some(b)
}

pub fn icon_path(dir: &Path) -> Option<PathBuf> {
    let p = dir.join(ICON_FILE);
    p.is_file().then_some(p)
}

fn sha_hex(data: &[u8]) -> String {
    Sha256::digest(data)
        .iter()
        .map(|b| format!("{b:02x}"))
        .collect()
}

/// Indica si hay que bajar el ícono (no existe o no coincide con el hash).
fn needs_icon(dir: &Path, b: &Brand) -> bool {
    if b.icon_sha256.is_empty() {
        return false;
    }
    match std::fs::read(dir.join(ICON_FILE)) {
        Ok(d) => sha_hex(&d) != b.icon_sha256,
        Err(_) => true,
    }
}

/// Comprueba que el ícono bajado sea el anunciado y un .ico.
pub fn check_icon(data: &[u8], sha: &str) -> Result<(), String> {
    if data.len() < 6 || data[..4] != [0, 0, 1, 0] {
        return Err("el ícono no es un .ico".into());
    }
    if sha_hex(data) != sha {
        return Err("el ícono bajado no coincide con el anunciado".into());
    }
    Ok(())
}

/// Baja el ícono del servidor del equipo (el mismo de la presencia).
fn fetch_icon(server: &str, sha: &str) -> Result<Vec<u8>, String> {
    let https =
        server.starts_with("https://") || (cfg!(debug_assertions) && server.starts_with("http://"));
    if !https {
        return Err("servidor sin TLS".into());
    }
    let url = format!(
        "{}/api/device/brand-icon?v={sha}",
        server.trim_end_matches('/')
    );
    let agent = ureq::AgentBuilder::new()
        .timeout(Duration::from_secs(60))
        .redirects(0)
        .build();
    let resp = agent.get(&url).call().map_err(|e| format!("ícono: {e}"))?;
    let mut data = Vec::new();
    resp.into_reader()
        .take(MAX_ICON + 1)
        .read_to_end(&mut data)
        .map_err(|e| format!("ícono: {e}"))?;
    if data.len() as u64 > MAX_ICON {
        return Err("ícono demasiado grande".into());
    }
    check_icon(&data, sha)?;
    Ok(data)
}

fn write_atomic(path: &Path, data: &[u8]) -> Result<(), String> {
    let tmp = path.with_extension("tmp");
    std::fs::write(&tmp, data).map_err(|e| format!("escribir {}: {e}", path.display()))?;
    std::fs::rename(&tmp, path).map_err(|e| format!("escribir {}: {e}", path.display()))
}

/// Guarda la marca (y el ícono, si viene; sin ícono anunciado se borra el anterior).
pub fn save(dir: &Path, b: &Brand, icon: Option<&[u8]>) -> Result<(), String> {
    if let Some(data) = icon {
        write_atomic(&dir.join(ICON_FILE), data)?;
    } else if b.icon_sha256.is_empty() {
        let _ = std::fs::remove_file(dir.join(ICON_FILE));
    }
    let json = serde_json::to_vec_pretty(b).map_err(|e| e.to_string())?;
    write_atomic(&dir.join(BRAND_FILE), &json)
}

/// Aplica la marca que mandó el servidor. Devuelve true si cambió algo (y entonces la
/// plataforma actualiza lo que muestra Windows, ver `ServiceHost::apply_brand`).
pub fn apply(
    dir: &Path,
    server: &str,
    name: &str,
    icon_sha256: &str,
) -> Result<Option<Brand>, String> {
    let b = Brand::from_msg(name, icon_sha256)?;
    let fetch = needs_icon(dir, &b);
    if load(dir).as_ref() == Some(&b) && !fetch {
        return Ok(None);
    }
    let icon = if fetch {
        Some(fetch_icon(server, &b.icon_sha256)?)
    } else {
        None
    };
    save(dir, &b, icon.as_deref())?;
    Ok(Some(b))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn names() {
        assert!(valid_name("Soporte Acme"));
        assert!(valid_name("Técnica Ñandú"));
        for bad in ["", " x", "x ", "a<b", "a\nb", &"x".repeat(41)] {
            assert!(!valid_name(bad), "{bad:?}");
        }
        assert!(Brand::from_msg("Acme", "").is_ok());
        assert!(Brand::from_msg("Acme", &"a".repeat(64)).is_ok());
        assert!(Brand::from_msg("Acme", &"A".repeat(64)).is_err());
        assert!(Brand::from_msg("Acme", "abc").is_err());
        assert!(Brand::from_msg("<x>", "").is_err());
    }

    #[test]
    fn save_load_and_icon_check() {
        let dir = std::env::temp_dir().join(format!("oc-brand-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        assert_eq!(load(&dir), None);
        let ico = [0u8, 0, 1, 0, 1, 0, 9, 9];
        let sha = sha_hex(&ico);
        assert!(check_icon(&ico, &sha).is_ok());
        assert!(check_icon(&ico, &"0".repeat(64)).is_err());
        assert!(check_icon(b"\x89PNG....", &sha_hex(b"\x89PNG....")).is_err());

        let b = Brand::from_msg("Soporte Acme", &sha).unwrap();
        assert!(needs_icon(&dir, &b));
        save(&dir, &b, Some(&ico)).unwrap();
        assert_eq!(load(&dir), Some(b.clone()));
        assert!(!needs_icon(&dir, &b));
        // Mismo mensaje: no hay nada que hacer (no baja nada: el servidor es inválido).
        assert_eq!(apply(&dir, "ftp://x", "Soporte Acme", &sha), Ok(None));
        // Solo cambia el nombre y se quita el ícono.
        let r = apply(&dir, "ftp://x", "Otro", "").unwrap();
        assert_eq!(
            r,
            Some(Brand {
                name: "Otro".into(),
                icon_sha256: String::new()
            })
        );
        assert!(icon_path(&dir).is_none());
        // Un ícono nuevo exige descargarlo: con un servidor sin TLS falla y no guarda nada.
        assert!(apply(&dir, "ftp://x", "Otro", &sha).is_err());
        assert_eq!(load(&dir).unwrap().name, "Otro");
        std::fs::remove_dir_all(&dir).unwrap();
    }
}
