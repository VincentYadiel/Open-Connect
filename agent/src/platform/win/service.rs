//! Acceso desatendido en Windows:
//!
//! - instalación (con UAC y el consentimiento del usuario): copia a Program Files,
//!   carpeta de datos con permisos solo para SYSTEM y Administradores, inscripción,
//!   servicio `OpenConnect` (automático, como LocalSystem) y entrada en Aplicaciones;
//! - el servicio: presencia permanente y, ante "conectar", lanza `OpenConnect.exe
//!   --helper` en la sesión del usuario con la orden por su entrada estándar;
//! - desinstalación desde Aplicaciones.

use std::ffi::c_void;
use std::io::Write;
use std::os::windows::io::FromRawHandle;
use std::path::PathBuf;
use std::sync::{Arc, Mutex, OnceLock};
use std::time::{Duration, Instant};

use tokio::sync::watch;
use windows::Win32::Foundation::*;
use windows::Win32::Security::Authorization::{
    ConvertStringSecurityDescriptorToSecurityDescriptorW, SDDL_REVISION_1,
};
use windows::Win32::Security::{
    DACL_SECURITY_INFORMATION, PROTECTED_DACL_SECURITY_INFORMATION, PSECURITY_DESCRIPTOR,
    SECURITY_ATTRIBUTES, SetFileSecurityW,
};
use windows::Win32::System::Environment::{CreateEnvironmentBlock, DestroyEnvironmentBlock};
use windows::Win32::System::Pipes::CreatePipe;
use windows::Win32::System::Registry::*;
use windows::Win32::System::RemoteDesktop::*;
use windows::Win32::System::Services::*;
use windows::Win32::System::Threading::*;
use windows::Win32::UI::Shell::{
    IsUserAnAdmin, SEE_MASK_NOASYNC, SEE_MASK_NOCLOSEPROCESS, SHELLEXECUTEINFOW, ShellExecuteExW,
};
use windows::Win32::UI::WindowsAndMessaging::SW_SHOWNORMAL;
use windows::core::{HSTRING, PCWSTR, PWSTR, w};

use crate::device::{self, HelperJob, LaunchError, ServiceHost};
use crate::logf;
use crate::overlay::{self, Payload};

const SERVICE_NAME: PCWSTR = w!("OpenConnect");
const UNINSTALL_KEY: &str = r"SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\OpenConnect";
/// Solo SYSTEM y Administradores, heredable, sin herencia del padre.
const DATA_DIR_SDDL: &str = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)";

pub fn data_dir() -> PathBuf {
    PathBuf::from(std::env::var("ProgramData").unwrap_or_else(|_| r"C:\ProgramData".into()))
        .join("Open Connect")
}

fn install_dir() -> PathBuf {
    PathBuf::from(std::env::var("ProgramFiles").unwrap_or_else(|_| r"C:\Program Files".into()))
        .join("Open Connect")
}

fn installed_exe() -> PathBuf {
    install_dir().join("OpenConnect.exe")
}

fn wide(s: &str) -> Vec<u16> {
    s.encode_utf16().chain(std::iter::once(0)).collect()
}

// ---------- Elevación ----------

fn is_elevated() -> bool {
    unsafe { IsUserAnAdmin().as_bool() }
}

/// Vuelve a abrir este mismo .exe con permisos de administrador (aviso de UAC) y
/// espera a que termine. Devuelve su código de salida.
fn relaunch_elevated(params: &str) -> Result<u32, String> {
    let exe = std::env::current_exe().map_err(|e| e.to_string())?;
    let file = HSTRING::from(exe.as_path());
    let params = HSTRING::from(params);
    let mut info = SHELLEXECUTEINFOW {
        cbSize: size_of::<SHELLEXECUTEINFOW>() as u32,
        fMask: SEE_MASK_NOCLOSEPROCESS | SEE_MASK_NOASYNC,
        lpVerb: w!("runas"),
        lpFile: PCWSTR(file.as_ptr()),
        lpParameters: PCWSTR(params.as_ptr()),
        nShow: SW_SHOWNORMAL.0,
        ..Default::default()
    };
    unsafe {
        if let Err(e) = ShellExecuteExW(&mut info) {
            if e.code() == ERROR_CANCELLED.to_hresult() {
                return Err(tr!(
                    "no se aceptó el aviso de permisos de administrador",
                    "the administrator permission prompt was not accepted"
                )
                .into());
            }
            return Err(format!("no se pudo pedir permisos de administrador: {e}"));
        }
        let mut code = 1u32;
        if !info.hProcess.is_invalid() {
            WaitForSingleObject(info.hProcess, INFINITE);
            let _ = GetExitCodeProcess(info.hProcess, &mut code);
            let _ = CloseHandle(info.hProcess);
        }
        Ok(code)
    }
}

// ---------- Instalación ----------

/// ¿Está instalado el servicio? (no hace falta ser administrador para saberlo)
/// ¿Está instalada esta misma versión? Si el servicio no existe o es de otra versión,
/// hay que (re)instalar: así el programa del código también actualiza el agente.
pub fn is_installed() -> bool {
    service_exists() && installed_version().as_deref() == Some(device::VERSION)
}

/// Versión registrada en Aplicaciones (se puede leer sin ser administrador).
fn installed_version() -> Option<String> {
    let mut buf = [0u16; 64];
    let mut len = (buf.len() * 2) as u32;
    unsafe {
        RegGetValueW(
            HKEY_LOCAL_MACHINE,
            &HSTRING::from(UNINSTALL_KEY),
            w!("DisplayVersion"),
            RRF_RT_REG_SZ,
            None,
            Some(buf.as_mut_ptr().cast()),
            Some(&mut len),
        )
        .ok()
        .ok()?;
    }
    let end = buf.iter().position(|&c| c == 0).unwrap_or(buf.len());
    Some(String::from_utf16_lossy(&buf[..end]))
}

fn service_exists() -> bool {
    unsafe {
        let Ok(m) = OpenSCManagerW(PCWSTR::null(), PCWSTR::null(), SC_MANAGER_CONNECT) else {
            return false;
        };
        let m = Sc(m);
        match OpenServiceW(m.0, SERVICE_NAME, SERVICE_QUERY_STATUS) {
            Ok(s) => {
                drop(Sc(s));
                true
            }
            Err(_) => false,
        }
    }
}

/// Código de salida de `--install` si el servidor no aceptó el instalador.
pub const EXIT_REJECTED: u32 = 4;

/// Instala el acceso desatendido. Sin cuadros: aceptar el aviso de Windows (UAC)
/// es el consentimiento. Los mensajes los decide quien llama.
pub fn install(payload: &Payload) -> Result<(), String> {
    if !is_elevated() {
        // Otra copia de este mismo .exe, con permisos, solo instala (no abre la sesión).
        return match relaunch_elevated("--install") {
            Ok(0) => Ok(()),
            Ok(EXIT_REJECTED) => Err(device::installer_rejected().into()),
            Ok(code) => Err(tr!(
                format!("el instalador terminó con el código {code}"),
                format!("the installer ended with code {code}")
            )),
            Err(e) => Err(e),
        };
    }
    install_elevated(payload)
}

fn install_elevated(payload: &Payload) -> Result<(), String> {
    // 0. Inscripción en el servidor, antes de tocar nada: si el instalador venció o no
    //    hay red, la instalación anterior sigue como estaba. La clave nueva queda en
    //    memoria (una instalación = una clave); la anterior prueba que es esta máquina.
    let data = data_dir();
    let new = device::enroll_new(payload, &super::hostname(), &super::username(), &data)?;

    // 1. Si había una instalación anterior, se detienen su servicio y sus auxiliares
    //    (el .exe de Program Files no se puede reemplazar mientras corre).
    remove_legacy_install();
    stop_service();
    kill_installed_instances();

    // 2. Programa en Program Files (sin el overlay: el token ya no sirve después).
    let me = std::env::current_exe().map_err(|e| e.to_string())?;
    let bytes = std::fs::read(&me).map_err(|e| format!("leer el instalador: {e}"))?;
    let exe = &bytes[..overlay::exe_len(&bytes)];
    let dir = install_dir();
    std::fs::create_dir_all(&dir).map_err(|e| format!("crear {}: {e}", dir.display()))?;
    let target = installed_exe();
    if me != target {
        let tmp = dir.join("OpenConnect.exe.new");
        std::fs::write(&tmp, exe).map_err(|e| format!("copiar el programa: {e}"))?;
        let mut tries = 0;
        while let Err(e) = std::fs::rename(&tmp, &target) {
            tries += 1;
            if tries >= 10 {
                return Err(format!("copiar el programa: {e}"));
            }
            std::thread::sleep(Duration::from_millis(500));
        }
    }

    // 3. Carpeta de datos protegida, con la identidad nueva.
    let _ = std::fs::remove_dir_all(&data);
    std::fs::create_dir_all(&data).map_err(|e| format!("crear {}: {e}", data.display()))?;
    protect_dir(&data)?;
    device::save_enrolled(&data, &new)?;
    logf!("instalado: equipo {}", new.cfg.device_id);

    // 4. Servicio y entrada en Aplicaciones.
    create_service(&target)?;
    write_uninstall_entry(&target, exe.len())?;
    start_service()
}

/// Deja la carpeta accesible solo para SYSTEM y Administradores.
fn protect_dir(dir: &std::path::Path) -> Result<(), String> {
    unsafe {
        let mut sd = PSECURITY_DESCRIPTOR::default();
        ConvertStringSecurityDescriptorToSecurityDescriptorW(
            &HSTRING::from(DATA_DIR_SDDL),
            SDDL_REVISION_1,
            &mut sd,
            None,
        )
        .map_err(|e| format!("permisos: {e}"))?;
        let ok = SetFileSecurityW(
            &HSTRING::from(dir),
            DACL_SECURITY_INFORMATION | PROTECTED_DACL_SECURITY_INFORMATION,
            sd,
        );
        let _ = LocalFree(Some(HLOCAL(sd.0)));
        if !ok.as_bool() {
            return Err(format!(
                "permisos de {}: {}",
                dir.display(),
                windows::core::Error::from_thread()
            ));
        }
    }
    Ok(())
}

struct Sc(SC_HANDLE);

impl Drop for Sc {
    fn drop(&mut self) {
        unsafe {
            let _ = CloseServiceHandle(self.0);
        }
    }
}

fn scm() -> Result<Sc, String> {
    unsafe { OpenSCManagerW(PCWSTR::null(), PCWSTR::null(), SC_MANAGER_ALL_ACCESS) }
        .map(Sc)
        .map_err(|e| format!("administrador de servicios: {e}"))
}

fn open_service() -> Option<Sc> {
    let m = scm().ok()?;
    unsafe { OpenServiceW(m.0, SERVICE_NAME, SERVICE_ALL_ACCESS) }
        .ok()
        .map(Sc)
}

fn create_service(exe: &std::path::Path) -> Result<(), String> {
    let m = scm()?;
    let bin = HSTRING::from(format!("\"{}\" --service", exe.display()));
    let svc = match unsafe { OpenServiceW(m.0, SERVICE_NAME, SERVICE_ALL_ACCESS) } {
        Ok(s) => Sc(s), // reinstalación: misma ruta y configuración
        Err(_) => Sc(unsafe {
            CreateServiceW(
                m.0,
                SERVICE_NAME,
                w!("Open Connect"),
                SERVICE_ALL_ACCESS,
                SERVICE_WIN32_OWN_PROCESS,
                SERVICE_AUTO_START,
                SERVICE_ERROR_NORMAL,
                &bin,
                PCWSTR::null(),
                None,
                PCWSTR::null(),
                PCWSTR::null(), // LocalSystem
                PCWSTR::null(),
            )
        }
        .map_err(|e| format!("crear el servicio: {e}"))?),
    };
    unsafe {
        let mut text = wide(tr!(
            "Acceso remoto de soporte de Open Connect. Se desinstala desde Aplicaciones.",
            "Open Connect remote support access. Uninstall it from Apps."
        ));
        let desc = SERVICE_DESCRIPTIONW {
            lpDescription: PWSTR(text.as_mut_ptr()),
        };
        let _ = ChangeServiceConfig2W(
            svc.0,
            SERVICE_CONFIG_DESCRIPTION,
            Some(&desc as *const _ as *const c_void),
        );
        // Si el proceso se cae, Windows lo vuelve a arrancar.
        let mut actions = [
            SC_ACTION {
                Type: SC_ACTION_RESTART,
                Delay: 5_000,
            },
            SC_ACTION {
                Type: SC_ACTION_RESTART,
                Delay: 5_000,
            },
            SC_ACTION {
                Type: SC_ACTION_RESTART,
                Delay: 30_000,
            },
        ];
        let fa = SERVICE_FAILURE_ACTIONSW {
            dwResetPeriod: 86_400,
            cActions: actions.len() as u32,
            lpsaActions: actions.as_mut_ptr(),
            ..Default::default()
        };
        let _ = ChangeServiceConfig2W(
            svc.0,
            SERVICE_CONFIG_FAILURE_ACTIONS,
            Some(&fa as *const _ as *const c_void),
        );
    }
    Ok(())
}

fn start_service() -> Result<(), String> {
    let svc = open_service().ok_or("el servicio no existe")?;
    match unsafe { StartServiceW(svc.0, None) } {
        Ok(()) => Ok(()),
        Err(e) if e.code() == ERROR_SERVICE_ALREADY_RUNNING.to_hresult() => Ok(()),
        Err(e) => Err(format!("arrancar el servicio: {e}")),
    }
}

/// Detiene el servicio si existe y espera hasta 15 s a que pare.
fn stop_service() {
    let Some(svc) = open_service() else {
        return;
    };
    unsafe {
        let mut st = SERVICE_STATUS::default();
        let _ = ControlService(svc.0, SERVICE_CONTROL_STOP, &mut st);
        let until = Instant::now() + Duration::from_secs(15);
        while Instant::now() < until {
            if QueryServiceStatus(svc.0, &mut st).is_err() || st.dwCurrentState == SERVICE_STOPPED {
                break;
            }
            std::thread::sleep(Duration::from_millis(300));
        }
    }
}

/// Quita una instalación con el nombre anterior del proyecto (HQ Connect): su servicio
/// seguiría intentando conectarse con una firma que el servidor ya no acepta, y esos
/// fallos cuentan en el límite de intentos de la IP del equipo.
fn remove_legacy_install() {
    let Ok(m) = scm() else {
        return;
    };
    unsafe {
        if let Ok(h) = OpenServiceW(m.0, w!("HQConnect"), SERVICE_ALL_ACCESS) {
            let svc = Sc(h);
            let mut st = SERVICE_STATUS::default();
            let _ = ControlService(svc.0, SERVICE_CONTROL_STOP, &mut st);
            let until = Instant::now() + Duration::from_secs(15);
            while Instant::now() < until {
                if QueryServiceStatus(svc.0, &mut st).is_err()
                    || st.dwCurrentState == SERVICE_STOPPED
                {
                    break;
                }
                std::thread::sleep(Duration::from_millis(300));
            }
            let _ = DeleteService(svc.0);
            logf!("instalación anterior (HQ Connect): servicio quitado");
        } else {
            return;
        }
    }
    use std::os::windows::process::CommandExt;
    let _ = std::process::Command::new("taskkill.exe")
        .args(["/F", "/IM", "HQConnect.exe"])
        .creation_flags(CREATE_NO_WINDOW.0)
        .status();
    let pd = std::env::var("ProgramData").unwrap_or_else(|_| r"C:\ProgramData".into());
    let pf = std::env::var("ProgramFiles").unwrap_or_else(|_| r"C:\Program Files".into());
    for dir in [
        PathBuf::from(pd).join("HQ Connect"),
        PathBuf::from(pf).join("HQ Connect"),
    ] {
        for _ in 0..5 {
            if std::fs::remove_dir_all(&dir).is_ok() || !dir.exists() {
                break;
            }
            std::thread::sleep(Duration::from_millis(500));
        }
    }
    unsafe {
        let _ = RegDeleteTreeW(
            HKEY_LOCAL_MACHINE,
            &HSTRING::from(r"SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\HQConnect"),
        );
    }
}

fn reg_set_str(key: HKEY, name: &str, value: &str) {
    let v = wide(value);
    let bytes = unsafe { std::slice::from_raw_parts(v.as_ptr() as *const u8, v.len() * 2) };
    unsafe {
        let _ = RegSetValueExW(key, &HSTRING::from(name), None, REG_SZ, Some(bytes));
    }
}

fn reg_set_dword(key: HKEY, name: &str, value: u32) {
    unsafe {
        let _ = RegSetValueExW(
            key,
            &HSTRING::from(name),
            None,
            REG_DWORD,
            Some(&value.to_le_bytes()),
        );
    }
}

/// Nombre, editor e ícono de la entrada en Aplicaciones (marca propia).
fn set_brand_values(key: HKEY, name: &str, icon: Option<&std::path::Path>) {
    reg_set_str(
        key,
        "DisplayName",
        &tr!(
            format!("{name} (acceso remoto de soporte)"),
            format!("{name} (remote support access)")
        ),
    );
    reg_set_str(key, "Publisher", name);
    let icon = icon.map(|p| p.to_path_buf()).unwrap_or_else(installed_exe);
    reg_set_str(key, "DisplayIcon", &icon.display().to_string());
}

/// Actualiza la entrada en Aplicaciones cuando el servidor manda otra marca.
fn apply_brand_registry(name: &str, icon: Option<&std::path::Path>) -> Result<(), String> {
    unsafe {
        let mut key = HKEY::default();
        let r = RegOpenKeyExW(
            HKEY_LOCAL_MACHINE,
            &HSTRING::from(UNINSTALL_KEY),
            None,
            KEY_WRITE,
            &mut key,
        );
        if r.is_err() {
            return Err(format!("registro de Aplicaciones: {r:?}"));
        }
        set_brand_values(key, name, icon);
        let _ = RegCloseKey(key);
    }
    Ok(())
}

/// Entrada en Configuración › Aplicaciones, con su desinstalador.
fn write_uninstall_entry(exe: &std::path::Path, size: usize) -> Result<(), String> {
    unsafe {
        let mut key = HKEY::default();
        let r = RegCreateKeyExW(
            HKEY_LOCAL_MACHINE,
            &HSTRING::from(UNINSTALL_KEY),
            None,
            PCWSTR::null(),
            REG_OPTION_NON_VOLATILE,
            KEY_WRITE,
            None,
            &mut key,
            None,
        );
        if r.is_err() {
            return Err(format!("registro de Aplicaciones: {r:?}"));
        }
        let exe_s = exe.display().to_string();
        set_brand_values(key, crate::brand::name(), None);
        reg_set_str(key, "DisplayVersion", device::VERSION);
        reg_set_str(key, "InstallLocation", &install_dir().display().to_string());
        reg_set_str(key, "UninstallString", &format!("\"{exe_s}\" --uninstall"));
        reg_set_dword(key, "NoModify", 1);
        reg_set_dword(key, "NoRepair", 1);
        reg_set_dword(key, "EstimatedSize", (size / 1024) as u32);
        let _ = RegCloseKey(key);
    }
    Ok(())
}

// ---------- Desinstalación ----------

pub fn uninstall() -> Result<(), String> {
    if !is_elevated() {
        return match relaunch_elevated("--uninstall") {
            Ok(0) => Ok(()),
            Ok(code) => Err(format!("el desinstalador terminó con el código {code}")),
            Err(e) => Err(e),
        };
    }
    // 1. Avisar al servidor (revoca el equipo y corta la sesión). Sin red, se sigue igual.
    match device::notify_uninstall(&data_dir()) {
        Ok(()) => logf!("desinstalación: el servidor revocó el equipo"),
        Err(e) => logf!("desinstalación: no se pudo avisar al servidor: {e}"),
    }
    // 2. Servicio fuera (deja de reconectar) y la política de Ctrl+Alt+Supr, si la pusimos.
    remove_sas_policy();
    stop_service();
    if let Some(svc) = open_service() {
        unsafe {
            let _ = DeleteService(svc.0);
        }
    }
    // 3. Cualquier auxiliar que siga corriendo en la sesión del usuario.
    kill_other_instances();
    // 4. La clave del equipo se borra: aunque el servidor no lo sepa, ya no sirve.
    for _ in 0..5 {
        let _ = std::fs::remove_dir_all(data_dir());
        if !data_dir().exists() {
            break;
        }
        std::thread::sleep(Duration::from_millis(500));
    }
    unsafe {
        let _ = RegDeleteTreeW(HKEY_LOCAL_MACHINE, &HSTRING::from(UNINSTALL_KEY));
    }
    remove_install_dir();
    Ok(())
}

/// Termina los procesos que corren desde Program Files\Open Connect (servicio y
/// auxiliares de una instalación anterior), sin tocar el programa que instala.
fn kill_installed_instances() {
    use std::os::windows::process::CommandExt;
    let dir = install_dir().display().to_string().replace('\'', "''");
    let script = format!(
        "Get-Process OpenConnect -ErrorAction SilentlyContinue | \
         Where-Object {{ $_.Path -like '{dir}\\*' -and $_.Id -ne {} }} | \
         Stop-Process -Force -ErrorAction SilentlyContinue",
        std::process::id()
    );
    let _ = std::process::Command::new("powershell.exe")
        .args(["-NoProfile", "-NonInteractive", "-Command", &script])
        .creation_flags(CREATE_NO_WINDOW.0)
        .status();
}

/// Termina los demás procesos OpenConnect.exe (servicio y auxiliares), menos este.
fn kill_other_instances() {
    use std::os::windows::process::CommandExt;
    let _ = std::process::Command::new("taskkill.exe")
        .args([
            "/F",
            "/IM",
            "OpenConnect.exe",
            "/FI",
            &format!("PID ne {}", std::process::id()),
        ])
        .creation_flags(CREATE_NO_WINDOW.0)
        .status();
}

/// Borra Program Files\Open Connect. Si este mismo .exe está ahí (lo normal al
/// desinstalar desde Aplicaciones), lo borra un `cmd` unos segundos después.
fn remove_install_dir() {
    let dir = install_dir();
    let me = std::env::current_exe().unwrap_or_default();
    if !me.starts_with(&dir) {
        let _ = std::fs::remove_dir_all(&dir);
        return;
    }
    use std::os::windows::process::CommandExt;
    let _ = std::process::Command::new("cmd.exe")
        .raw_arg(format!(
            "/d /c ping -n 5 127.0.0.1 > nul & rd /s /q \"{}\"",
            dir.display()
        ))
        .creation_flags(CREATE_NO_WINDOW.0)
        .spawn();
}

// ---------- Servicio ----------

static STOP: OnceLock<watch::Sender<bool>> = OnceLock::new();
static STATUS: Mutex<isize> = Mutex::new(0);

pub fn run_service() -> Result<(), String> {
    let mut name = wide("OpenConnect");
    let table = [
        SERVICE_TABLE_ENTRYW {
            lpServiceName: PWSTR(name.as_mut_ptr()),
            lpServiceProc: Some(service_main),
        },
        SERVICE_TABLE_ENTRYW::default(),
    ];
    unsafe { StartServiceCtrlDispatcherW(table.as_ptr()) }
        .map_err(|e| format!("no se está ejecutando como servicio: {e}"))
}

fn set_status(state: SERVICE_STATUS_CURRENT_STATE, exit: u32) {
    let h = *STATUS.lock().unwrap();
    if h == 0 {
        return;
    }
    let st = SERVICE_STATUS {
        dwServiceType: SERVICE_WIN32_OWN_PROCESS,
        dwCurrentState: state,
        dwControlsAccepted: if state == SERVICE_RUNNING {
            SERVICE_ACCEPT_STOP | SERVICE_ACCEPT_SHUTDOWN
        } else {
            0
        },
        dwWin32ExitCode: exit,
        dwWaitHint: if state == SERVICE_STOP_PENDING {
            10_000
        } else {
            0
        },
        ..Default::default()
    };
    unsafe {
        let _ = SetServiceStatus(SERVICE_STATUS_HANDLE(h as *mut c_void), &st);
    }
}

unsafe extern "system" fn service_main(_argc: u32, _argv: *mut PWSTR) {
    let (tx, rx) = watch::channel(false);
    let _ = STOP.set(tx);
    let h = match unsafe { RegisterServiceCtrlHandlerExW(SERVICE_NAME, Some(handler), None) } {
        Ok(h) => h,
        Err(e) => {
            logf!("servicio: no se pudo registrar: {e}");
            return;
        }
    };
    *STATUS.lock().unwrap() = h.0 as isize;
    set_status(SERVICE_RUNNING, 0);
    logf!("servicio: en marcha (versión {})", device::VERSION);
    cleanup_old_exe();
    let r = device::service_loop(data_dir(), Arc::new(Host), rx);
    if let Err(e) = &r {
        logf!("servicio: {e}");
    }
    logf!("servicio: detenido");
    set_status(SERVICE_STOPPED, if r.is_ok() { 0 } else { 1 });
}

unsafe extern "system" fn handler(control: u32, _: u32, _: *mut c_void, _: *mut c_void) -> u32 {
    match control {
        SERVICE_CONTROL_STOP | SERVICE_CONTROL_SHUTDOWN => {
            set_status(SERVICE_STOP_PENDING, 0);
            if let Some(tx) = STOP.get() {
                let _ = tx.send(true);
            }
            NO_ERROR.0
        }
        SERVICE_CONTROL_INTERROGATE => NO_ERROR.0,
        _ => ERROR_CALL_NOT_IMPLEMENTED.0,
    }
}

// ---------- Sesión del usuario ----------

struct Host;

/// Lee un dato de texto de una sesión de Windows.
fn wts_string(session: u32, class: WTS_INFO_CLASS) -> Option<String> {
    unsafe {
        let mut buf = PWSTR::null();
        let mut len = 0u32;
        WTSQuerySessionInformationW(
            Some(WTS_CURRENT_SERVER_HANDLE),
            session,
            class,
            &mut buf,
            &mut len,
        )
        .ok()?;
        let s = buf.to_string().ok();
        WTSFreeMemory(buf.0 as *mut c_void);
        s.filter(|s| !s.is_empty())
    }
}

/// Copia del token de este servicio (SYSTEM) para la sesión `sid`.
unsafe fn system_token_for(sid: u32) -> Result<HANDLE, String> {
    use windows::Win32::Security::{
        DuplicateTokenEx, SecurityImpersonation, SetTokenInformation, TOKEN_ALL_ACCESS,
        TokenPrimary, TokenSessionId,
    };
    unsafe {
        let mut own = HANDLE::default();
        OpenProcessToken(GetCurrentProcess(), TOKEN_ALL_ACCESS, &mut own)
            .map_err(|e| format!("token del servicio: {e}"))?;
        let mut dup = HANDLE::default();
        let r = DuplicateTokenEx(
            own,
            TOKEN_ALL_ACCESS,
            None,
            SecurityImpersonation,
            TokenPrimary,
            &mut dup,
        );
        let _ = CloseHandle(own);
        r.map_err(|e| format!("copiar el token: {e}"))?;
        if let Err(e) = SetTokenInformation(
            dup,
            TokenSessionId,
            &sid as *const u32 as *const c_void,
            size_of::<u32>() as u32,
        ) {
            let _ = CloseHandle(dup);
            return Err(format!("token en la sesión {sid}: {e}"));
        }
        Ok(dup)
    }
}

// ---------- Ctrl+Alt+Supr ----------

const POLICY_KEY: &str = r"SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System";
const SAS_VALUE: &str = "SoftwareSASGeneration";
/// Marca en nuestra entrada de Aplicaciones: la política la puso Open Connect.
const SAS_MARK: &str = "OpenConnectSetSASPolicy";

fn reg_get_dword(root: HKEY, key: &str, name: &str) -> Option<u32> {
    let mut v = 0u32;
    let mut len = 4u32;
    unsafe {
        RegGetValueW(
            root,
            &HSTRING::from(key),
            &HSTRING::from(name),
            RRF_RT_REG_DWORD,
            None,
            Some(&mut v as *mut u32 as *mut c_void),
            Some(&mut len),
        )
        .ok()
        .ok()?;
    }
    Some(v)
}

fn open_key_write(key: &str) -> Option<HKEY> {
    let mut h = HKEY::default();
    unsafe {
        RegCreateKeyExW(
            HKEY_LOCAL_MACHINE,
            &HSTRING::from(key),
            None,
            PCWSTR::null(),
            REG_OPTION_NON_VOLATILE,
            KEY_WRITE,
            None,
            &mut h,
            None,
        )
        .ok()
        .ok()?;
    }
    Some(h)
}

/// Windows solo acepta SendSAS de un servicio si la política lo permite (bit 1).
/// Si no estaba, se agrega y se deja una marca para quitarla al desinstalar.
fn ensure_sas_policy() {
    let cur = reg_get_dword(HKEY_LOCAL_MACHINE, POLICY_KEY, SAS_VALUE);
    if cur.is_some_and(|v| v & 1 == 1) {
        return;
    }
    if let Some(k) = open_key_write(POLICY_KEY) {
        reg_set_dword(k, SAS_VALUE, cur.unwrap_or(0) | 1);
        unsafe {
            let _ = RegCloseKey(k);
        }
    }
    if cur.is_none()
        && let Some(k) = open_key_write(UNINSTALL_KEY)
    {
        reg_set_dword(k, SAS_MARK, 1);
        unsafe {
            let _ = RegCloseKey(k);
        }
    }
}

/// Al desinstalar: quita la política si la había puesto Open Connect.
fn remove_sas_policy() {
    if reg_get_dword(HKEY_LOCAL_MACHINE, UNINSTALL_KEY, SAS_MARK) != Some(1) {
        return;
    }
    if let Some(k) = open_key_write(POLICY_KEY) {
        unsafe {
            let _ = RegDeleteValueW(k, &HSTRING::from(SAS_VALUE));
            let _ = RegCloseKey(k);
        }
    }
}

fn send_sas() -> Result<(), String> {
    use windows::Win32::System::LibraryLoader::{GetProcAddress, LoadLibraryW};
    ensure_sas_policy();
    unsafe {
        let lib = LoadLibraryW(w!("sas.dll")).map_err(|e| format!("sas.dll: {e}"))?;
        let f = GetProcAddress(lib, windows::core::s!("SendSAS")).ok_or("SendSAS no existe")?;
        let send: unsafe extern "system" fn(windows::core::BOOL) = std::mem::transmute(f);
        send(false.into());
    }
    Ok(())
}

/// Reemplaza Program Files\Open Connect\OpenConnect.exe por la versión nueva. Windows deja
/// renombrar un .exe en uso: el actual pasa a .old (se borra al arrancar) y el nuevo
/// ocupa su lugar. Después el proceso termina sin avisar al administrador de
/// servicios, que lo vuelve a arrancar a los 5 s (acciones de recuperación) con el
/// programa nuevo.
fn apply_update(exe: &[u8], version: &str) -> Result<(), String> {
    let dir = install_dir();
    let target = installed_exe();
    let new = dir.join("OpenConnect.exe.new");
    let old = dir.join("OpenConnect.exe.old");
    std::fs::write(&new, exe).map_err(|e| format!("escribir la versión nueva: {e}"))?;
    let _ = std::fs::remove_file(&old);
    std::fs::rename(&target, &old).map_err(|e| format!("apartar la versión actual: {e}"))?;
    if let Err(e) = std::fs::rename(&new, &target) {
        let _ = std::fs::rename(&old, &target);
        return Err(format!("instalar la versión nueva: {e}"));
    }
    if let Some(k) = open_key_write(UNINSTALL_KEY) {
        reg_set_str(k, "DisplayVersion", version);
        reg_set_dword(k, "EstimatedSize", (exe.len() / 1024) as u32);
        unsafe {
            let _ = RegCloseKey(k);
        }
    }
    logf!("actualización: instalada la versión {version}; reinicio del servicio");
    std::thread::spawn(|| {
        std::thread::sleep(Duration::from_secs(1));
        std::process::exit(3);
    });
    Ok(())
}

/// Borra el programa viejo que dejó una actualización.
pub fn cleanup_old_exe() {
    let _ = std::fs::remove_file(install_dir().join("OpenConnect.exe.old"));
}

impl ServiceHost for Host {
    fn apply_brand(
        &self,
        b: &crate::brand::Brand,
        icon: Option<&std::path::Path>,
    ) -> Result<(), String> {
        apply_brand_registry(&b.name, icon)
    }
    fn send_sas(&self) -> Result<(), String> {
        send_sas()
    }
    fn apply_update(&self, exe: &[u8], version: &str) -> Result<(), String> {
        apply_update(exe, version)
    }
    fn list_processes(&self) -> Result<crate::processes::Snapshot, String> {
        super::processes::list()
    }
    fn kill_process(
        &self,
        pid: u32,
        started: i64,
    ) -> Result<crate::processes::Target, (crate::processes::KillError, crate::processes::Target)> {
        super::processes::kill(pid, started)
    }
    fn spawn_shell(&self, kind: &str) -> Result<crate::terminal::Shell, String> {
        super::shell::spawn(kind)
    }
    fn inventory(&self, server: &str) -> Result<crate::inventory::Inventory, String> {
        super::sysinfo::inventory(server)
    }
    fn list_services(&self) -> Result<Vec<crate::inventory::ServiceInfo>, String> {
        super::sysinfo::list_services()
    }
    fn service_action(
        &self,
        name: &str,
        action: crate::inventory::Action,
    ) -> Result<crate::inventory::State, crate::inventory::ServiceError> {
        super::sysinfo::service_action(name, action)
    }

    fn console_user(&self) -> Option<String> {
        let sid = unsafe { WTSGetActiveConsoleSessionId() };
        if sid == u32::MAX {
            return None;
        }
        let user = wts_string(sid, WTSUserName)?;
        Some(match wts_string(sid, WTSDomainName) {
            Some(d) => format!("{d}\\{user}"),
            None => user,
        })
    }

    fn launch_helper(&self, job: &HelperJob) -> Result<(), LaunchError> {
        let json = serde_json::to_vec(job).map_err(|e| LaunchError::Failed(e.to_string()))?;
        let exe = std::env::current_exe().map_err(|e| LaunchError::Failed(e.to_string()))?;
        unsafe {
            let sid = WTSGetActiveConsoleSessionId();
            if sid == u32::MAX {
                return Err(LaunchError::NoUser);
            }
            // El auxiliar corre siempre como SYSTEM en la sesión de la consola (como un
            // MeshAgent): así ve y controla la pantalla de inicio de sesión, la de
            // bloqueo y el UAC, que viven en el escritorio Winlogon. Si hay alguien en
            // Windows, usa el entorno de ese usuario (sus carpetas en el panel de
            // archivos).
            let token = system_token_for(sid).map_err(LaunchError::Failed)?;
            let mut user_token = HANDLE::default();
            let as_user = WTSQueryUserToken(sid, &mut user_token).is_ok();
            let mut env: *mut c_void = std::ptr::null_mut();
            let have_env = CreateEnvironmentBlock(
                &mut env,
                Some(if as_user { user_token } else { token }),
                false,
            )
            .is_ok();
            if as_user {
                let _ = CloseHandle(user_token);
            }

            // Tubería para pasar la orden: el hijo hereda solo el extremo de lectura.
            let sa = SECURITY_ATTRIBUTES {
                nLength: size_of::<SECURITY_ATTRIBUTES>() as u32,
                lpSecurityDescriptor: std::ptr::null_mut(),
                bInheritHandle: true.into(),
            };
            let (mut rd, mut wr) = (HANDLE::default(), HANDLE::default());
            if let Err(e) = CreatePipe(&mut rd, &mut wr, Some(&sa), 0) {
                if have_env {
                    let _ = DestroyEnvironmentBlock(env);
                }
                let _ = CloseHandle(token);
                return Err(LaunchError::Failed(format!("tubería: {e}")));
            }
            let _ = SetHandleInformation(wr, HANDLE_FLAG_INHERIT.0, HANDLE_FLAGS(0));

            let mut desktop = wide("winsta0\\default");
            let si = STARTUPINFOW {
                cb: size_of::<STARTUPINFOW>() as u32,
                lpDesktop: PWSTR(desktop.as_mut_ptr()),
                dwFlags: STARTF_USESTDHANDLES,
                hStdInput: rd,
                ..Default::default()
            };
            let mut cmd = wide(&format!("\"{}\" --helper", exe.display()));
            let mut pi = PROCESS_INFORMATION::default();
            let created = CreateProcessAsUserW(
                Some(token),
                PCWSTR::null(),
                Some(PWSTR(cmd.as_mut_ptr())),
                None,
                None,
                true,
                CREATE_UNICODE_ENVIRONMENT | CREATE_NO_WINDOW,
                if have_env {
                    Some(env as *const c_void)
                } else {
                    None
                },
                PCWSTR::null(),
                &si,
                &mut pi,
            );
            if have_env {
                let _ = DestroyEnvironmentBlock(env);
            }
            let _ = CloseHandle(rd);
            let _ = CloseHandle(token);
            if let Err(e) = created {
                let _ = CloseHandle(wr);
                return Err(LaunchError::Failed(format!("lanzar el proceso: {e}")));
            }
            let _ = CloseHandle(pi.hThread);
            let _ = CloseHandle(pi.hProcess);
            let mut pipe = std::fs::File::from_raw_handle(wr.0);
            pipe.write_all(&json)
                .map_err(|e| LaunchError::Failed(format!("pasar la orden: {e}")))?;
            logf!(
                "auxiliar lanzado (pid {}) en la sesión {sid}, como {}",
                pi.dwProcessId,
                if as_user {
                    "SYSTEM con el entorno del usuario"
                } else {
                    "SYSTEM (inicio de sesión)"
                }
            );
        }
        Ok(())
    }
}
