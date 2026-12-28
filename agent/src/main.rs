// Agente de soporte remoto Open Connect para Windows.
//
// Modos (el mismo .exe):
// - sin argumentos, con ticket en el overlay: sesión con código (pide permiso cada vez);
// - sin argumentos, con token de inscripción: instalador del acceso desatendido;
// - `--service`: servicio de Windows (presencia permanente, como SYSTEM);
// - `--helper`: proceso auxiliar que lanza el servicio en la sesión del usuario;
// - `--uninstall`: desinstalación (desde Aplicaciones).
//
// En macOS atiende la sesión con código (platform/mac). En Linux compila con una plataforma de prueba (ver platform/fake.rs).
#![cfg_attr(all(windows, not(debug_assertions)), windows_subsystem = "windows")]
// Conversiones, mapa de teclas y copia con pitch solo se usan en Windows.
#![cfg_attr(not(windows), allow(dead_code))]

#[macro_use]
mod lang;
mod brand;
mod convert;
mod device;
mod files;
mod frame;
mod inventory;
mod keymap;
mod log;
mod overlay;
mod platform;
mod processes;
mod protocol;
mod screens;
mod session;
mod terminal;
mod transfers;
mod update;

#[cfg(test)]
mod fuzz_tests;

use std::sync::Arc;

use session::Platform;

#[cfg(target_os = "macos")]
fn main() {
    extern "C" fn body() {
        agent_main();
    }
    platform::mac::run_app(body);
}

#[cfg(not(target_os = "macos"))]
fn main() {
    agent_main();
}

fn agent_main() {
    let _ = rustls::crypto::ring::default_provider().install_default();
    match std::env::args().nth(1).as_deref() {
        Some("--service") => {
            log::init_service();
            let r = platform::run_service();
            if let Err(e) = &r {
                logf!("servicio: {e}");
            }
            std::process::exit(if r.is_ok() { 0 } else { 1 });
        }
        Some("--helper") => {
            log::init();
            helper_main();
        }
        Some("--uninstall") => {
            log::init();
            let r = platform::uninstall();
            if let Err(e) = &r {
                logf!("desinstalación: {e}");
            }
            std::process::exit(if r.is_ok() { 0 } else { 1 });
        }
        _ => {}
    }
    log::init();
    let platform = Arc::new(platform::Native::new());

    // En Windows los datos van al final del propio .exe. En Linux (pruebas) se puede
    // pasar la ruta de un .exe descargado como primer argumento.
    // `--install`: copia con permisos de administrador que lanza el propio programa;
    // solo instala y termina.
    let install_only = std::env::args().nth(1).as_deref() == Some("--install");
    let path = std::env::args_os()
        .nth(if install_only { 2 } else { 1 })
        .filter(|_| !cfg!(windows))
        .map(std::path::PathBuf::from);
    // En Mac van en un archivo dentro de la app (server/internal/macapp).
    #[cfg(target_os = "macos")]
    let path = path.or_else(platform::mac::data_file);
    let path = path.or_else(|| std::env::current_exe().ok());
    let payload = match path.map(std::fs::read) {
        Some(Ok(bytes)) => overlay::parse(&bytes),
        _ => Err(overlay::Error::NotFound),
    };
    let payload = match payload {
        Ok(p) => p,
        Err(e) => {
            logf!("overlay: {e}");
            // `--install` puede correr sin nadie delante (directiva de grupo, RMM).
            if !install_only {
                platform.notify(&e.to_string());
            }
            std::process::exit(1);
        }
    };
    logf!("servidor {}", payload.server);
    brand::init(payload.brand.as_deref());
    if install_only {
        let r = platform::install(&payload);
        if let Err(e) = &r {
            logf!("instalación: {e}");
        }
        std::process::exit(match r {
            Ok(()) => 0,
            Err(e) if e == device::installer_rejected() => platform::EXIT_REJECTED as i32,
            Err(_) => 1,
        });
    }

    // Un solo programa: si trae token de inscripción, se instala como servicio (aviso
    // de Windows y nada más). Recién instalado, la sesión del código la atiende el
    // servicio (como SYSTEM: ve la pantalla de bloqueo y el UAC); el servidor se la
    // entrega en cuanto el servicio se conecta, así que este proceso solo avisa y
    // termina. Si ya estaba instalado se reinstala igual (decisión del usuario,
    // 2026-11-29): desde acá no se sabe si el servidor revocó ese equipo (la carpeta
    // de datos es solo de SYSTEM), y reinstalar arregla un equipo revocado o roto.
    // Si no se pudo instalar (UAC rechazado), atiende la sesión pidiendo permiso.
    let mode = session::Mode::Attended;
    if payload.enroll.is_some() {
        if platform::is_installed() {
            logf!(
                "ya estaba instalado (versión {}): se reinstala",
                device::VERSION
            );
        }
        match platform::install(&payload) {
            Ok(()) => {
                logf!("instalado; la sesión la atiende el servicio");
                platform.notify(&tr!(
                    format!("{} se instaló correctamente.", brand::name()),
                    format!("{} was installed successfully.", brand::name())
                ));
                std::process::exit(0);
            }
            Err(e) => {
                logf!("instalación: {e}");
                // Sin código no hay sesión que atender: se dice por qué no se instaló.
                if payload.ticket.is_none() {
                    platform.notify(&if e == device::installer_rejected() {
                        e
                    } else {
                        tr!(
                            format!("{} no se instaló: {e}", brand::name()),
                            format!("{} was not installed: {e}", brand::name())
                        )
                    });
                    std::process::exit(1);
                }
            }
        }
    }

    #[cfg(target_os = "macos")]
    if !platform::mac::ensure_permissions() {
        std::process::exit(1);
    }

    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .expect("runtime");
    let result = rt.block_on(session::run(platform.clone(), payload, mode));
    // Al terminar una sesión no se muestra ningún cuadro: la barra simplemente
    // desaparece. Solo se avisa si la sesión no pudo empezar (programa ya usado,
    // sin conexión…), porque si no el cliente no sabría qué pasó.
    match &result {
        Ok(o) => logf!("{}", session::outcome_message(o)),
        Err(e) => platform.notify(e),
    }
    // Cierra hilos de captura e interfaz que pudieran seguir vivos.
    std::process::exit(if result.is_ok() { 0 } else { 1 });
}

/// Proceso auxiliar del acceso desatendido: lee la orden del servicio por la entrada
/// estándar y atiende la sesión sin ventana de permiso (se dio al instalar).
fn helper_main() -> ! {
    use std::io::Read;
    let mut buf = Vec::new();
    let read = std::io::stdin().take(4096).read_to_end(&mut buf);
    let job: device::HelperJob = match read.ok().and_then(|_| serde_json::from_slice(&buf).ok()) {
        Some(j) => j,
        None => {
            logf!("auxiliar: orden inválida");
            std::process::exit(2);
        }
    };
    logf!("auxiliar: sesión {}", job.session_id);
    // Corre como SYSTEM: lee la marca guardada por el servicio.
    brand::init_from_dir(&platform::data_dir());
    let platform = Arc::new(platform::Native::new());
    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .expect("runtime");
    let operator = Some(job.operator.clone()).filter(|o| !o.is_empty());
    let r = rt.block_on(session::run_ws(
        platform,
        &job.ws_url,
        &job.ws_token,
        session::Mode::Unattended { operator },
    ));
    match &r {
        Ok(o) => logf!("auxiliar: fin {o:?}"),
        Err(e) => logf!("auxiliar: {e}"),
    }
    std::process::exit(if r.is_ok() { 0 } else { 1 });
}
