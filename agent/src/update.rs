//! Actualización del agente desde la consola.
//!
//! El servidor manda la orden con versión, SHA-256 y firma Ed25519 del binario
//! publicado. Antes de instalar nada, el agente comprueba con la clave pública que
//! lleva adentro que la firma sea válida, que la versión sea MAYOR que la suya (no se
//! aceptan versiones viejas aunque estén firmadas) y que el binario descargado tenga
//! ese hash. La clave privada no está en el servidor (ver server/cmd/signagent).

use std::io::Read;
use std::time::Duration;

use ring::signature::{ED25519, UnparsedPublicKey};
use serde::Deserialize;
use sha2::{Digest, Sha256};

use crate::session::host_of;

/// Clave de respaldo para instalaciones que no recibieron la suya en el instalador:
/// se fija al compilar con OC_UPDATE_PUBKEY (hex). Sin ella, esas instalaciones no
/// aceptan actualizaciones desde la consola (se reinstalan con un código).
const BUILD_PUBLIC_KEY: Option<&str> = option_env!("OC_UPDATE_PUBKEY");

/// Tamaño máximo del binario descargado.
const MAX_EXE: u64 = 64 << 20;

/// Orden "update" del servidor (ver app.UpdateMsg en Go).
#[derive(Debug, Clone, Deserialize)]
pub struct UpdateMsg {
    pub version: String,
    pub sha256: String,
    pub sig: String,
    pub url: String,
    pub token: String,
}

/// Lo que se firma (igual que update.Message en Go).
pub fn message(version: &str, sha256hex: &str) -> Vec<u8> {
    format!("OpenConnect-update-v1\n{version}\n{sha256hex}").into_bytes()
}

/// "x.y.z" con números.
pub fn parse_version(v: &str) -> Option<(u64, u64, u64)> {
    let mut it = v.split('.');
    let a = it.next()?.parse().ok()?;
    let b = it.next()?.parse().ok()?;
    let c = it.next()?.parse().ok()?;
    if it.next().is_some() {
        return None;
    }
    Some((a, b, c))
}

fn hex_decode(s: &str) -> Option<Vec<u8>> {
    if !s.len().is_multiple_of(2) {
        return None;
    }
    (0..s.len())
        .step_by(2)
        .map(|i| u8::from_str_radix(s.get(i..i + 2)?, 16).ok())
        .collect()
}

fn hex_encode(b: &[u8]) -> String {
    b.iter().map(|x| format!("{x:02x}")).collect()
}

/// Clave pública a usar: la que el servidor mandó en el instalador (guardada en la
/// configuración del equipo) o, si no hay, la de compilación. Solo en compilaciones de
/// prueba (debug) HQ_UPDATE_PUBKEY tiene prioridad, para las pruebas de punta a punta.
pub fn public_key(stored: Option<&str>) -> Vec<u8> {
    if cfg!(debug_assertions)
        && let Ok(k) = std::env::var("HQ_UPDATE_PUBKEY")
        && let Some(b) = hex_decode(&k)
    {
        return b;
    }
    stored
        .or(BUILD_PUBLIC_KEY)
        .and_then(hex_decode)
        .filter(|k| k.len() == 32)
        .unwrap_or_default()
}

/// Comprueba la orden: versión mayor que `current` y firma válida con `pubkey`.
pub fn verify(pubkey: &[u8], current: &str, m: &UpdateMsg) -> Result<(), String> {
    let (Some(new), Some(cur)) = (parse_version(&m.version), parse_version(current)) else {
        return Err("versión inválida".into());
    };
    if new <= cur {
        return Err(format!(
            "la versión {} no es mayor que la instalada ({current})",
            m.version
        ));
    }
    if m.sha256.len() != 64 || hex_decode(&m.sha256).is_none() {
        return Err("hash inválido".into());
    }
    let sig = hex_decode(&m.sig).ok_or("firma mal formada")?;
    UnparsedPublicKey::new(&ED25519, pubkey)
        .verify(&message(&m.version, &m.sha256), &sig)
        .map_err(|_| "firma inválida".to_string())
}

/// Descarga el binario del mismo servidor y comprueba su hash.
pub fn fetch(server: &str, m: &UpdateMsg) -> Result<Vec<u8>, String> {
    let https =
        m.url.starts_with("https://") || (cfg!(debug_assertions) && m.url.starts_with("http://"));
    if !https || host_of(&m.url) != host_of(server) || !m.url.ends_with("/api/device/agent") {
        return Err("url de descarga ajena".into());
    }
    if m.token.len() != 43 {
        return Err("permiso de descarga mal formado".into());
    }
    let agent = ureq::AgentBuilder::new()
        .timeout(Duration::from_secs(300))
        .redirects(0)
        .build();
    let resp = agent
        .get(&m.url)
        .set("Authorization", &format!("Bearer {}", m.token))
        .call()
        .map_err(|e| format!("descarga: {e}"))?;
    let mut exe = Vec::new();
    resp.into_reader()
        .take(MAX_EXE + 1)
        .read_to_end(&mut exe)
        .map_err(|e| format!("descarga: {e}"))?;
    if exe.len() as u64 > MAX_EXE {
        return Err("binario demasiado grande".into());
    }
    if hex_encode(&Sha256::digest(&exe)) != m.sha256 {
        return Err("el binario descargado no coincide con el firmado".into());
    }
    Ok(exe)
}

#[cfg(test)]
mod tests {
    use super::*;
    use ring::signature::{Ed25519KeyPair, KeyPair};

    fn signed(version: &str, exe: &[u8]) -> (Vec<u8>, UpdateMsg) {
        let pair = Ed25519KeyPair::from_seed_unchecked(&[7u8; 32]).unwrap();
        let sha = hex_encode(&Sha256::digest(exe));
        let sig = hex_encode(pair.sign(&message(version, &sha)).as_ref());
        let m = UpdateMsg {
            version: version.into(),
            sha256: sha,
            sig,
            url: "https://ayuda.test/api/device/agent".into(),
            token: "A".repeat(43),
        };
        (pair.public_key().as_ref().to_vec(), m)
    }

    #[test]
    fn versions() {
        assert_eq!(parse_version("1.20.3"), Some((1, 20, 3)));
        assert_eq!(parse_version("1.2"), None);
        assert_eq!(parse_version("1.2.3.4"), None);
        assert_eq!(parse_version("1.x.3"), None);
        assert!((0, 10, 0) > (0, 9, 9));
    }

    #[test]
    fn verify_signature_and_version() {
        let (pk, m) = signed("0.7.0", b"MZ nuevo");
        assert!(verify(&pk, "0.6.0", &m).is_ok());
        // No se baja ni se repite la versión.
        assert!(verify(&pk, "0.7.0", &m).is_err());
        assert!(verify(&pk, "0.8.0", &m).is_err());
        // Otra clave, otra versión u otro hash: firma inválida.
        let (other, _) = {
            let p = Ed25519KeyPair::from_seed_unchecked(&[9u8; 32]).unwrap();
            (p.public_key().as_ref().to_vec(), ())
        };
        assert!(verify(&other, "0.6.0", &m).is_err());
        let mut bad = m.clone();
        bad.version = "0.7.1".into();
        assert!(verify(&pk, "0.6.0", &bad).is_err());
        let mut bad = m.clone();
        bad.sha256 = "0".repeat(64);
        assert!(verify(&pk, "0.6.0", &bad).is_err());
    }

    #[test]
    fn fetch_rejects_foreign_url() {
        let (_, mut m) = signed("0.7.0", b"x");
        m.url = "https://evil.test/api/device/agent".into();
        assert!(fetch("https://ayuda.test", &m).is_err());
        m.url = "https://ayuda.test/otra".into();
        assert!(fetch("https://ayuda.test", &m).is_err());
    }

    #[test]
    fn stored_key_wins() {
        let k = "ab".repeat(32);
        if std::env::var("HQ_UPDATE_PUBKEY").is_err() {
            assert_eq!(public_key(Some(&k)), vec![0xab; 32]);
            assert!(public_key(Some("corta")).is_empty() || BUILD_PUBLIC_KEY.is_some());
        }
    }
}
