//! Explorador de archivos del equipo: listados, validación de nombres y rutas.
//! El agente corre como el usuario: ve y escribe lo mismo que el usuario.

use std::path::{Path, PathBuf};
use std::time::UNIX_EPOCH;

use serde::Serialize;

/// Límites (deben coincidir con server/internal/relay/files.go).
pub const MAX_ENTRIES: usize = 20_000;
/// Tamaño aproximado máximo de un listado serializado (el servidor admite 4 MiB).
const MAX_LIST_BYTES: usize = 3 << 20;

#[derive(Debug, Clone, Serialize, PartialEq)]
pub struct Entry {
    pub name: String,
    pub dir: bool,
    pub size: i64,
    pub mtime: i64,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub path: Option<String>,
}

/// Nombre de archivo de un solo componente, válido en Windows.
pub fn valid_name(s: &str) -> bool {
    if s.is_empty() || s == "." || s == ".." || s.chars().count() > 255 {
        return false;
    }
    if s.chars()
        .any(|c| c.is_control() || r#"/\:*?"<>|"#.contains(c))
    {
        return false;
    }
    if s.ends_with('.') || s.ends_with(' ') {
        return false;
    }
    // Nombres reservados de Windows, con o sin extensión.
    let stem = s
        .split('.')
        .next()
        .unwrap_or("")
        .trim_end()
        .to_ascii_uppercase();
    let reserved = matches!(stem.as_str(), "CON" | "PRN" | "AUX" | "NUL")
        || (stem.len() == 4
            && (stem.starts_with("COM") || stem.starts_with("LPT"))
            && stem.as_bytes()[3].is_ascii_digit()
            && stem.as_bytes()[3] != b'0');
    !reserved
}

/// Reglas del servidor para nombres en un listado (más permisivas que `valid_name`:
/// un archivo existente puede llamarse "CON.txt" o terminar en punto).
fn listable_name(s: &str) -> bool {
    !s.is_empty()
        && s != "."
        && s != ".."
        && s.chars().count() <= 255
        && !s
            .chars()
            .any(|c| c.is_control() || r#"/\:*?"<>|"#.contains(c))
}

/// Ruta absoluta, sin caracteres de control ni espacios de nombres de dispositivo
/// (`\\?\`, `\\.\`).
pub fn check_abs_path(s: &str) -> Result<PathBuf, String> {
    if s.is_empty() || s.chars().count() > 1024 || s.chars().any(|c| c.is_control()) {
        return Err("ruta inválida".into());
    }
    if s.starts_with(r"\\?\")
        || s.starts_with(r"\\.\")
        || s.starts_with("//?/")
        || s.starts_with("//./")
    {
        return Err("ruta de dispositivo no permitida".into());
    }
    let p = PathBuf::from(s);
    if !p.is_absolute() {
        return Err("la ruta debe ser absoluta".into());
    }
    Ok(p)
}

fn mtime(md: &std::fs::Metadata) -> i64 {
    md.modified()
        .ok()
        .and_then(|t| t.duration_since(UNIX_EPOCH).ok())
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0)
}

fn root_entry(name: &str, path: &Path) -> Option<Entry> {
    if !path.is_dir() {
        return None;
    }
    Some(Entry {
        name: name.into(),
        dir: true,
        size: 0,
        mtime: 0,
        path: Some(path.to_string_lossy().into_owned()),
    })
}

/// Raíz del explorador: carpetas conocidas del usuario y unidades.
pub fn roots() -> Vec<Entry> {
    let mut out = Vec::new();
    let home =
        std::env::var_os(if cfg!(windows) { "USERPROFILE" } else { "HOME" }).map(PathBuf::from);
    if let Some(h) = &home {
        // Con los nombres que muestra Windows en el idioma del equipo.
        for (label, sub) in [
            (tr!("Escritorio", "Desktop"), "Desktop"),
            (tr!("Documentos", "Documents"), "Documents"),
            (tr!("Descargas", "Downloads"), "Downloads"),
        ] {
            out.extend(root_entry(label, &h.join(sub)));
        }
        out.extend(root_entry(tr!("Carpeta personal", "Home folder"), h));
    }
    if cfg!(windows) {
        for letter in b'A'..=b'Z' {
            let d = format!("{}:\\", letter as char);
            out.extend(root_entry(&format!("{}:", letter as char), Path::new(&d)));
        }
    } else {
        out.extend(root_entry("/", Path::new("/")));
    }
    out
}

/// Lista una carpeta: primero carpetas, después archivos, por nombre. Se omiten
/// las entradas con nombres que el servidor no aceptaría.
pub fn list(path: &str) -> Result<Vec<Entry>, String> {
    if path.is_empty() {
        return Ok(roots());
    }
    let p = check_abs_path(path)?;
    let rd = std::fs::read_dir(&p).map_err(|e| format!("no se pudo abrir la carpeta: {e}"))?;
    let mut out = Vec::new();
    for item in rd.flatten() {
        let name = item.file_name().to_string_lossy().into_owned();
        if !listable_name(&name) {
            continue;
        }
        // Sigue enlaces (como el Explorador); si no se puede leer, se muestra igual.
        let md = std::fs::metadata(item.path()).ok();
        let dir = md.as_ref().map(|m| m.is_dir()).unwrap_or(false);
        let size = md
            .as_ref()
            .filter(|m| !m.is_dir())
            .map(|m| m.len() as i64)
            .unwrap_or(0);
        let mt = md.as_ref().map(mtime).unwrap_or(0);
        out.push(Entry {
            name,
            dir,
            size,
            mtime: mt,
            path: None,
        });
    }
    out.sort_by(|a, b| {
        b.dir
            .cmp(&a.dir)
            .then_with(|| a.name.to_lowercase().cmp(&b.name.to_lowercase()))
    });
    // Recorte por cantidad y por tamaño aproximado del JSON.
    out.truncate(MAX_ENTRIES);
    let mut bytes = 0;
    let mut keep = 0;
    for e in &out {
        bytes += e.name.len() * 2 + 64;
        if bytes > MAX_LIST_BYTES {
            break;
        }
        keep += 1;
    }
    out.truncate(keep);
    Ok(out)
}

/// Espacio libre (bytes) para el usuario en la unidad de `dir`.
#[cfg(windows)]
pub fn free_space(dir: &Path) -> Option<u64> {
    use windows::Win32::Storage::FileSystem::GetDiskFreeSpaceExW;
    use windows::core::HSTRING;
    let mut free = 0u64;
    unsafe {
        GetDiskFreeSpaceExW(&HSTRING::from(dir.as_os_str()), Some(&mut free), None, None).ok()?
    };
    Some(free)
}

#[cfg(target_os = "macos")]
pub fn free_space(dir: &Path) -> Option<u64> {
    crate::platform::mac::ffi::free_space(dir.to_str()?)
}

#[cfg(not(any(windows, target_os = "macos")))]
pub fn free_space(_dir: &Path) -> Option<u64> {
    None
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn names() {
        for ok in [
            "informe.pdf",
            "a",
            "Año 2026 (copia).xlsx",
            ".gitignore",
            "CONSOLA.txt",
            "COM0",
            "LPT10",
        ] {
            assert!(valid_name(ok), "{ok}");
        }
        for bad in [
            "",
            ".",
            "..",
            "a/b",
            r"a\b",
            "C:",
            "a*",
            "a?",
            "a<b",
            "a|b",
            "punto.",
            "espacio ",
            "CON",
            "con.txt",
            "Nul",
            "COM1",
            "lpt9.log",
            "aux.tar.gz",
            "\u{7}",
        ] {
            assert!(!valid_name(bad), "{bad:?}");
        }
        assert!(!valid_name(&"x".repeat(256)));
    }

    #[test]
    fn paths() {
        assert!(check_abs_path("relativa/x").is_err());
        assert!(check_abs_path("").is_err());
        assert!(check_abs_path(r"\\?\C:\x").is_err());
        assert!(check_abs_path(r"\\.\PhysicalDrive0").is_err());
        assert!(check_abs_path("/tmp/a\nb").is_err());
        if cfg!(windows) {
            assert!(check_abs_path(r"C:\Users").is_ok());
        } else {
            assert!(check_abs_path("/tmp").is_ok());
        }
    }

    #[test]
    fn listing() {
        let d = tempfile::tempdir().unwrap();
        std::fs::create_dir(d.path().join("zeta")).unwrap();
        std::fs::create_dir(d.path().join("Alfa")).unwrap();
        std::fs::write(d.path().join("b.txt"), b"hola").unwrap();
        std::fs::write(d.path().join("A.txt"), b"").unwrap();
        std::fs::write(d.path().join("raro:nombre"), b"").unwrap(); // válido en Linux, no en Windows
        let l = list(d.path().to_str().unwrap()).unwrap();
        let names: Vec<_> = l.iter().map(|e| e.name.as_str()).collect();
        assert_eq!(names, ["Alfa", "zeta", "A.txt", "b.txt"]);
        assert_eq!(l[3].size, 4);
        assert!(l[0].dir && l[0].path.is_none());
        assert!(list(d.path().join("no-existe").to_str().unwrap()).is_err());
        assert!(list("relativa").is_err());
        let r = list("").unwrap();
        assert!(r.iter().all(|e| e.dir && e.path.is_some()));
    }
}
