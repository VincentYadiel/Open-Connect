//! Inventario y servicios de Windows (los usa el servicio, como SYSTEM).

use std::ffi::c_void;
use std::io::Read;
use std::os::windows::process::CommandExt;
use std::process::{Command, Stdio};
use std::time::{Duration, Instant};

use windows::Win32::Foundation::*;
use windows::Win32::Storage::FileSystem::{GetDiskFreeSpaceExW, GetDriveTypeW, GetLogicalDriveStringsW};
use windows::Win32::System::Registry::*;
use windows::Win32::System::Services::*;
use windows::Win32::System::SystemInformation::{GetTickCount64, GlobalMemoryStatusEx, MEMORYSTATUSEX};
use windows::Win32::System::Threading::{ALL_PROCESSOR_GROUPS, GetActiveProcessorCount};
use windows::core::{HSTRING, PCWSTR, PWSTR};

use crate::inventory::{
    Action, Antivirus, Disk, Inventory, ServiceError, ServiceInfo, StartType, State, antivirus_state, windows_name,
};

const CREATE_NO_WINDOW: u32 = 0x0800_0000;
const DRIVE_FIXED: u32 = 3;
/// Nuestro servicio: no se deja detener desde la consola.
const OWN_SERVICE: &str = "OpenConnect";

fn reg_str(key: &str, name: &str) -> String {
    let mut buf = vec![0u16; 512];
    let mut len = (buf.len() * 2) as u32;
    let ok = unsafe {
        RegGetValueW(
            HKEY_LOCAL_MACHINE,
            &HSTRING::from(key),
            &HSTRING::from(name),
            RRF_RT_REG_SZ,
            None,
            Some(buf.as_mut_ptr() as *mut c_void),
            Some(&mut len),
        )
    };
    if ok.is_err() {
        return String::new();
    }
    let n = (len as usize / 2).min(buf.len());
    let end = buf[..n].iter().position(|&c| c == 0).unwrap_or(n);
    String::from_utf16_lossy(&buf[..end]).trim().to_string()
}

fn reg_dword(key: &str, name: &str) -> Option<u32> {
    let mut v = 0u32;
    let mut len = 4u32;
    unsafe {
        RegGetValueW(
            HKEY_LOCAL_MACHINE,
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

fn disks() -> Vec<Disk> {
    let mut buf = [0u16; 512];
    let n = unsafe { GetLogicalDriveStringsW(Some(&mut buf)) } as usize;
    let mut out = Vec::new();
    for root in buf[..n.min(buf.len())].split(|&c| c == 0).filter(|s| !s.is_empty()) {
        let mut z: Vec<u16> = root.to_vec();
        z.push(0);
        let p = PCWSTR(z.as_ptr());
        if unsafe { GetDriveTypeW(p) } != DRIVE_FIXED {
            continue;
        }
        let (mut total, mut free) = (0u64, 0u64);
        if unsafe { GetDiskFreeSpaceExW(p, None, Some(&mut total), Some(&mut free)) }.is_ok() {
            out.push(Disk { drive: String::from_utf16_lossy(root).trim_end_matches('\\').to_string(), total, free });
        }
    }
    out
}

/// Antivirus registrados en el Centro de seguridad de Windows (no existe en Windows
/// Server). Se pregunta con PowerShell (CIM), sin ventana y con tiempo límite.
fn antivirus() -> Vec<Antivirus> {
    let script = "Get-CimInstance -Namespace root/SecurityCenter2 -ClassName AntiVirusProduct -ErrorAction Stop | \
                  ForEach-Object { $_.displayName + [char]9 + $_.productState }";
    let sys = std::env::var("SystemRoot").unwrap_or_else(|_| r"C:\Windows".into());
    let child = Command::new(format!(r"{sys}\System32\WindowsPowerShell\v1.0\powershell.exe"))
        .args(["-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script])
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::null())
        .creation_flags(CREATE_NO_WINDOW)
        .spawn();
    let Ok(mut child) = child else { return Vec::new() };
    let mut out = child.stdout.take();
    let reader = std::thread::spawn(move || {
        let mut s = String::new();
        if let Some(o) = out.as_mut() {
            let _ = o.take(64 * 1024).read_to_string(&mut s);
        }
        s
    });
    let start = Instant::now();
    loop {
        match child.try_wait() {
            Ok(Some(_)) => break,
            Ok(None) if start.elapsed() < Duration::from_secs(20) => std::thread::sleep(Duration::from_millis(100)),
            _ => {
                let _ = child.kill();
                break;
            }
        }
    }
    let text = reader.join().unwrap_or_default();
    text.lines()
        .filter_map(|l| {
            let (name, st) = l.trim().split_once('\t')?;
            let (enabled, up_to_date) = antivirus_state(st.trim().parse().ok()?);
            Some(Antivirus { name: name.trim().to_string(), enabled, up_to_date })
        })
        .collect()
}

pub fn inventory(server: &str) -> Result<Inventory, String> {
    const NT: &str = r"SOFTWARE\Microsoft\Windows NT\CurrentVersion";
    let build: u32 = reg_str(NT, "CurrentBuild").parse().unwrap_or(0);
    let ubr = reg_dword(NT, "UBR").unwrap_or(0);
    let mut version = reg_str(NT, "DisplayVersion");
    if version.is_empty() {
        version = reg_str(NT, "ReleaseId");
    }
    const BIOS: &str = r"HARDWARE\DESCRIPTION\System\BIOS";
    let model = [reg_str(BIOS, "SystemManufacturer"), reg_str(BIOS, "SystemProductName")]
        .into_iter()
        .filter(|s| !s.is_empty())
        .collect::<Vec<_>>()
        .join(" ");
    let mut mem = MEMORYSTATUSEX { dwLength: size_of::<MEMORYSTATUSEX>() as u32, ..Default::default() };
    let ram = if unsafe { GlobalMemoryStatusEx(&mut mem) }.is_ok() { mem.ullTotalPhys } else { 0 };
    let now = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0);
    let uptime = unsafe { GetTickCount64() } as i64;
    Ok(Inventory {
        os: windows_name(&reg_str(NT, "ProductName"), build),
        os_version: version,
        os_build: if build > 0 { format!("{build}.{ubr}") } else { String::new() },
        model,
        cpu: reg_str(r"HARDWARE\DESCRIPTION\System\CentralProcessor\0", "ProcessorNameString"),
        cores: unsafe { GetActiveProcessorCount(ALL_PROCESSOR_GROUPS) },
        ram,
        disks: disks(),
        antivirus: antivirus(),
        boot: if now > uptime { now - uptime } else { 0 },
        local_ip: crate::inventory::local_ip(server),
    })
}

// ---------- Servicios ----------

struct Sc(SC_HANDLE);

impl Drop for Sc {
    fn drop(&mut self) {
        unsafe {
            let _ = CloseServiceHandle(self.0);
        }
    }
}

fn wstr(p: PWSTR) -> String {
    if p.is_null() { String::new() } else { unsafe { p.to_string().unwrap_or_default() } }
}

fn state_of(s: SERVICE_STATUS_CURRENT_STATE) -> State {
    match s {
        SERVICE_RUNNING => State::Running,
        SERVICE_STOPPED => State::Stopped,
        SERVICE_START_PENDING => State::Starting,
        SERVICE_STOP_PENDING => State::Stopping,
        SERVICE_PAUSED => State::Paused,
        _ => State::Other,
    }
}

fn start_type(m: &Sc, name: PCWSTR) -> StartType {
    unsafe {
        let Ok(h) = OpenServiceW(m.0, name, SERVICE_QUERY_CONFIG) else { return StartType::Other };
        let h = Sc(h);
        let mut need = 0u32;
        let _ = QueryServiceConfigW(h.0, None, 0, &mut need);
        if need == 0 || need > 64 * 1024 {
            return StartType::Other;
        }
        let mut buf = vec![0u64; (need as usize).div_ceil(8)];
        let cfg = buf.as_mut_ptr() as *mut QUERY_SERVICE_CONFIGW;
        if QueryServiceConfigW(h.0, Some(cfg), need, &mut need).is_err() {
            return StartType::Other;
        }
        match (*cfg).dwStartType {
            SERVICE_AUTO_START => {
                let mut d = SERVICE_DELAYED_AUTO_START_INFO::default();
                let mut n = 0u32;
                let delayed = QueryServiceConfig2W(
                    h.0,
                    SERVICE_CONFIG_DELAYED_AUTO_START_INFO,
                    Some(std::slice::from_raw_parts_mut(&mut d as *mut _ as *mut u8, size_of::<SERVICE_DELAYED_AUTO_START_INFO>())),
                    &mut n,
                )
                .is_ok()
                    && d.fDelayedAutostart.as_bool();
                if delayed { StartType::Delayed } else { StartType::Auto }
            }
            SERVICE_DEMAND_START => StartType::Manual,
            SERVICE_DISABLED => StartType::Disabled,
            _ => StartType::Other,
        }
    }
}

pub fn list_services() -> Result<Vec<ServiceInfo>, String> {
    unsafe {
        let m = Sc(OpenSCManagerW(PCWSTR::null(), PCWSTR::null(), SC_MANAGER_ENUMERATE_SERVICE | SC_MANAGER_CONNECT)
            .map_err(|e| format!("administrador de servicios: {e}"))?);
        let (mut need, mut count, mut resume) = (0u32, 0u32, 0u32);
        let _ = EnumServicesStatusExW(m.0, SC_ENUM_PROCESS_INFO, SERVICE_WIN32, SERVICE_STATE_ALL, None, &mut need,
            &mut count, Some(&mut resume), PCWSTR::null());
        let mut out = Vec::new();
        // Puede necesitar varias vueltas (resume) si aparecen servicios entre medio.
        for _ in 0..8 {
            if need == 0 {
                break;
            }
            let mut buf = vec![0u64; (need as usize + 4096).div_ceil(8)];
            let bytes = std::slice::from_raw_parts_mut(buf.as_mut_ptr() as *mut u8, buf.len() * 8);
            let r = EnumServicesStatusExW(m.0, SC_ENUM_PROCESS_INFO, SERVICE_WIN32, SERVICE_STATE_ALL, Some(bytes),
                &mut need, &mut count, Some(&mut resume), PCWSTR::null());
            let items = std::slice::from_raw_parts(buf.as_ptr() as *const ENUM_SERVICE_STATUS_PROCESSW, count as usize);
            for it in items {
                let name = wstr(it.lpServiceName);
                out.push(ServiceInfo {
                    start: start_type(&m, PCWSTR(it.lpServiceName.0)),
                    display: wstr(it.lpDisplayName),
                    state: state_of(it.ServiceStatusProcess.dwCurrentState),
                    pid: it.ServiceStatusProcess.dwProcessId,
                    name,
                });
            }
            match r {
                Ok(()) => break,
                Err(e) if e.code() == ERROR_MORE_DATA.to_hresult() => continue,
                Err(e) => return Err(format!("servicios: {e}")),
            }
        }
        out.sort_by_key(|a| a.display.to_lowercase());
        Ok(out)
    }
}

fn status(h: &Sc) -> Option<SERVICE_STATUS> {
    let mut st = SERVICE_STATUS::default();
    unsafe { QueryServiceStatus(h.0, &mut st) }.ok().map(|_| st)
}

fn wait_for(h: &Sc, want: SERVICE_STATUS_CURRENT_STATE) -> Result<(), ServiceError> {
    let start = Instant::now();
    loop {
        match status(h) {
            Some(st) if st.dwCurrentState == want => return Ok(()),
            Some(_) if start.elapsed() < Duration::from_secs(30) => std::thread::sleep(Duration::from_millis(250)),
            Some(_) => return Err(ServiceError::Timeout),
            None => return Err(ServiceError::Failed("no se pudo leer el estado".into())),
        }
    }
}

fn map_err(e: windows::core::Error) -> ServiceError {
    let c = e.code();
    if c == ERROR_ACCESS_DENIED.to_hresult() || c == ERROR_INVALID_SERVICE_CONTROL.to_hresult() {
        ServiceError::Denied
    } else if c == ERROR_DEPENDENT_SERVICES_RUNNING.to_hresult() {
        ServiceError::Dependents
    } else if c == ERROR_SERVICE_DISABLED.to_hresult() {
        ServiceError::Disabled
    } else if c == ERROR_SERVICE_DOES_NOT_EXIST.to_hresult() {
        ServiceError::NotFound
    } else {
        ServiceError::Failed(e.message().to_string())
    }
}

fn stop(h: &Sc) -> Result<(), ServiceError> {
    let mut st = SERVICE_STATUS::default();
    match unsafe { ControlService(h.0, SERVICE_CONTROL_STOP, &mut st) } {
        Ok(()) => wait_for(h, SERVICE_STOPPED),
        Err(e) if e.code() == ERROR_SERVICE_NOT_ACTIVE.to_hresult() => Ok(()),
        Err(e) => Err(map_err(e)),
    }
}

fn start(h: &Sc) -> Result<(), ServiceError> {
    match unsafe { StartServiceW(h.0, None) } {
        Ok(()) => wait_for(h, SERVICE_RUNNING),
        Err(e) if e.code() == ERROR_SERVICE_ALREADY_RUNNING.to_hresult() => Ok(()),
        Err(e) => Err(map_err(e)),
    }
}

pub fn service_action(name: &str, action: Action) -> Result<State, ServiceError> {
    if name.eq_ignore_ascii_case(OWN_SERVICE) && action != Action::Start {
        return Err(ServiceError::Protected);
    }
    unsafe {
        let m = Sc(OpenSCManagerW(PCWSTR::null(), PCWSTR::null(), SC_MANAGER_CONNECT).map_err(map_err)?);
        let h = Sc(OpenServiceW(m.0, &HSTRING::from(name), SERVICE_START | SERVICE_STOP | SERVICE_QUERY_STATUS)
            .map_err(map_err)?);
        match action {
            Action::Start => start(&h)?,
            Action::Stop => stop(&h)?,
            Action::Restart => {
                stop(&h)?;
                start(&h)?;
            }
        }
        Ok(status(&h).map(|s| state_of(s.dwCurrentState)).unwrap_or(State::Other))
    }
}
