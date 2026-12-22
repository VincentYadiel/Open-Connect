//! Procesos en Windows. La lista sale de `NtQuerySystemInformation`
//! (SystemProcessInformation), como el Administrador de tareas: trae todos los
//! procesos, incluidos los protegidos, con sus tiempos de CPU y su memoria, sin
//! abrirlos. La ruta y el usuario sí piden abrir cada proceso (con el permiso mínimo);
//! si Windows no deja, quedan vacíos.

use std::collections::HashMap;
use std::ffi::c_void;
use std::time::{Duration, Instant};

use windows::Win32::Foundation::*;
use windows::Win32::Security::{
    GetTokenInformation, LookupAccountSidW, PSID, SID_NAME_USE, TOKEN_QUERY, TOKEN_USER, TokenUser,
};
use windows::Win32::System::SystemInformation::{GlobalMemoryStatusEx, MEMORYSTATUSEX};
use windows::Win32::System::Threading::*;
use windows::core::PWSTR;

use crate::processes::{KillError, ProcessInfo, Snapshot, Summary, Target, cpu_percent};

const SYSTEM_PROCESS_INFORMATION_CLASS: u32 = 5;
const STATUS_INFO_LENGTH_MISMATCH: i32 = 0xC000_0004_u32 as i32;
/// Diferencia entre 1601-01-01 (FILETIME) y 1970-01-01, en unidades de 100 ns.
const EPOCH_DIFF: i64 = 116_444_736_000_000_000;

#[link(name = "ntdll")]
unsafe extern "system" {
    fn NtQuerySystemInformation(class: u32, info: *mut c_void, len: u32, ret: *mut u32) -> i32;
}

/// Comienzo de SYSTEM_PROCESS_INFORMATION (x64); los campos que siguen no se usan.
#[repr(C)]
struct SysProc {
    next_entry_offset: u32,
    number_of_threads: u32,
    working_set_private_size: i64,
    hard_fault_count: u32,
    number_of_threads_high_watermark: u32,
    cycle_time: u64,
    create_time: i64,
    user_time: i64,
    kernel_time: i64,
    name_len: u16, // bytes
    name_max: u16,
    name_buf: *const u16,
    base_priority: i32,
    pid: usize,
    ppid: usize,
    handle_count: u32,
    session_id: u32,
    unique_process_key: usize,
    peak_virtual_size: usize,
    virtual_size: usize,
    page_fault_count: u32,
    peak_working_set_size: usize,
    working_set_size: usize,
}

// Desplazamientos conocidos de la estructura de Windows (x64): si no coinciden, no compila.
const _: () = {
    assert!(std::mem::offset_of!(SysProc, create_time) == 32);
    assert!(std::mem::offset_of!(SysProc, name_buf) == 64);
    assert!(std::mem::offset_of!(SysProc, pid) == 80);
    assert!(std::mem::offset_of!(SysProc, session_id) == 100);
    assert!(std::mem::offset_of!(SysProc, working_set_size) == 144);
};

struct Entry {
    pid: u32,
    ppid: u32,
    name: String,
    session: u32,
    memory: u64,
    create: i64,
    cpu_time: i64,
}

/// Una foto de todos los procesos.
fn query() -> Result<Vec<Entry>, String> {
    // Vec<u64>: el búfer tiene que estar alineado a 8.
    let mut buf: Vec<u64> = vec![0; 64 * 1024];
    loop {
        let len = (buf.len() * 8) as u32;
        let mut ret = 0u32;
        let st = unsafe {
            NtQuerySystemInformation(SYSTEM_PROCESS_INFORMATION_CLASS, buf.as_mut_ptr().cast(), len, &mut ret)
        };
        if st == STATUS_INFO_LENGTH_MISMATCH {
            // Pueden aparecer procesos entre una llamada y otra: margen.
            let want = (ret as usize + 64 * 1024) / 8;
            if want > 64 * 1024 * 1024 {
                return Err("lista de procesos demasiado grande".into());
            }
            buf.resize(want.max(buf.len() * 2), 0);
            continue;
        }
        if st < 0 {
            return Err(format!("NtQuerySystemInformation: 0x{:08x}", st as u32));
        }
        break;
    }
    let base = buf.as_ptr().cast::<u8>();
    let total = buf.len() * 8;
    let mut out = Vec::new();
    let mut off = 0usize;
    loop {
        if off + size_of::<SysProc>() > total {
            break;
        }
        // SAFETY: off está dentro del búfer y alineado (Windows alinea cada entrada a 8).
        let p = unsafe { &*(base.add(off) as *const SysProc) };
        let name = if p.name_buf.is_null() || p.name_len == 0 {
            String::new()
        } else {
            // SAFETY: el nombre apunta dentro del mismo búfer.
            let s = unsafe { std::slice::from_raw_parts(p.name_buf, usize::from(p.name_len) / 2) };
            String::from_utf16_lossy(s)
        };
        out.push(Entry {
            pid: p.pid as u32,
            ppid: p.ppid as u32,
            name,
            session: p.session_id,
            memory: p.working_set_private_size.max(0) as u64,
            create: p.create_time,
            cpu_time: p.user_time + p.kernel_time,
        });
        if p.next_entry_offset == 0 {
            break;
        }
        off += p.next_entry_offset as usize;
        if out.len() > 100_000 {
            break;
        }
    }
    Ok(out)
}

fn filetime_ms(t: i64) -> i64 {
    if t <= EPOCH_DIFF { 0 } else { (t - EPOCH_DIFF) / 10_000 }
}

fn open(pid: u32, access: PROCESS_ACCESS_RIGHTS) -> windows::core::Result<HANDLE> {
    unsafe { OpenProcess(access, false, pid) }
}

fn image_path(h: HANDLE) -> String {
    let mut buf = [0u16; 1024];
    let mut len = buf.len() as u32;
    let ok = unsafe { QueryFullProcessImageNameW(h, PROCESS_NAME_WIN32, PWSTR(buf.as_mut_ptr()), &mut len) };
    if ok.is_err() {
        return String::new();
    }
    String::from_utf16_lossy(&buf[..len as usize])
}

/// DOMINIO\\usuario del proceso (con caché por SID: casi todos son de 3 o 4 usuarios).
fn process_user(h: HANDLE, cache: &mut HashMap<Vec<u8>, String>) -> String {
    unsafe {
        let mut tok = HANDLE::default();
        if OpenProcessToken(h, TOKEN_QUERY, &mut tok).is_err() {
            return String::new();
        }
        let mut buf = vec![0u64; 64];
        let mut ret = 0u32;
        let r = GetTokenInformation(tok, TokenUser, Some(buf.as_mut_ptr().cast()), (buf.len() * 8) as u32, &mut ret);
        let _ = CloseHandle(tok);
        if r.is_err() {
            return String::new();
        }
        let tu = &*(buf.as_ptr() as *const TOKEN_USER);
        let sid: PSID = tu.User.Sid;
        let sid_len = windows::Win32::Security::GetLengthSid(sid) as usize;
        let key = std::slice::from_raw_parts(sid.0 as *const u8, sid_len).to_vec();
        if let Some(u) = cache.get(&key) {
            return u.clone();
        }
        let (mut name, mut dom) = ([0u16; 256], [0u16; 256]);
        let (mut nl, mut dl) = (name.len() as u32, dom.len() as u32);
        let mut use_ = SID_NAME_USE::default();
        let u = if LookupAccountSidW(
            None,
            sid,
            Some(PWSTR(name.as_mut_ptr())),
            &mut nl,
            Some(PWSTR(dom.as_mut_ptr())),
            &mut dl,
            &mut use_,
        )
        .is_ok()
        {
            let n = String::from_utf16_lossy(&name[..nl as usize]);
            let d = String::from_utf16_lossy(&dom[..dl as usize]);
            if d.is_empty() { n } else { format!("{d}\\{n}") }
        } else {
            String::new()
        };
        cache.insert(key, u.clone());
        u
    }
}

fn memory() -> (u64, u64) {
    let mut m = MEMORYSTATUSEX { dwLength: size_of::<MEMORYSTATUSEX>() as u32, ..Default::default() };
    if unsafe { GlobalMemoryStatusEx(&mut m) }.is_err() {
        return (0, 0);
    }
    (m.ullTotalPhys - m.ullAvailPhys, m.ullTotalPhys)
}

/// Lista de procesos con la CPU medida en medio segundo.
pub fn list() -> Result<Snapshot, String> {
    let first: HashMap<u32, (i64, i64)> = query()?.into_iter().map(|e| (e.pid, (e.create, e.cpu_time))).collect();
    let t0 = Instant::now();
    std::thread::sleep(Duration::from_millis(500));
    let now = query()?;
    // Unidades de 100 ns, como los tiempos de CPU.
    let elapsed = t0.elapsed().as_nanos() as u64 / 100;
    let cpus = unsafe { GetActiveProcessorCount(ALL_PROCESSOR_GROUPS) }.max(1);
    let mut users = HashMap::new();
    let mut processes = Vec::with_capacity(now.len());
    let mut idle = 0u64;
    for e in now {
        let used = match first.get(&e.pid) {
            Some(&(create, t)) if create == e.create => (e.cpu_time - t).max(0) as u64,
            _ => 0,
        };
        if e.pid == 0 {
            // «Proceso inactivo del sistema»: no se muestra; su tiempo es la CPU libre.
            idle = used;
            continue;
        }
        let (mut path, mut user) = (String::new(), String::new());
        if let Ok(h) = open(e.pid, PROCESS_QUERY_LIMITED_INFORMATION) {
            path = image_path(h);
            user = process_user(h, &mut users);
            unsafe {
                let _ = CloseHandle(h);
            }
        }
        let name = match (e.pid, e.name.is_empty()) {
            (4, true) => "System".to_string(),
            _ => e.name,
        };
        processes.push(ProcessInfo {
            pid: e.pid,
            ppid: e.ppid,
            name,
            path,
            user,
            session: i64::from(e.session),
            memory: e.memory,
            cpu: cpu_percent(used, elapsed, cpus),
            started: filetime_ms(e.create),
        });
    }
    let (mem_used, mem_total) = memory();
    let busy = (elapsed * u64::from(cpus)).saturating_sub(idle);
    Ok(Snapshot {
        processes,
        summary: Summary { cpu: cpu_percent(busy, elapsed, cpus), mem_used, mem_total, cpus },
    })
}

/// Termina un proceso, salvo los críticos de Windows (csrss, wininit… terminarlos
/// apaga el equipo con pantalla azul) y el propio servicio.
pub fn kill(pid: u32, started: i64) -> Result<Target, (KillError, Target)> {
    let mut t = Target::default();
    if pid == 0 || pid == 4 {
        return Err((KillError::Critical, Target { name: "System".into(), path: String::new() }));
    }
    let h = match open(pid, PROCESS_TERMINATE | PROCESS_QUERY_LIMITED_INFORMATION) {
        Ok(h) => h,
        Err(e) if e.code() == ERROR_ACCESS_DENIED.to_hresult() => {
            // Sin permiso de terminar: al menos el nombre, para la auditoría.
            if let Ok(h) = open(pid, PROCESS_QUERY_LIMITED_INFORMATION) {
                t.path = image_path(h);
                unsafe {
                    let _ = CloseHandle(h);
                }
            }
            t.name = file_name(&t.path);
            return Err((KillError::Denied, t));
        }
        Err(_) => return Err((KillError::NotFound, t)),
    };
    let r = (|| unsafe {
        t.path = image_path(h);
        t.name = file_name(&t.path);
        let (mut c, mut x, mut k, mut u) = Default::default();
        if GetProcessTimes(h, &mut c, &mut x, &mut k, &mut u).is_err() {
            return Err(KillError::NotFound);
        }
        let create = (i64::from(c.dwHighDateTime) << 32) | i64::from(c.dwLowDateTime);
        if started != 0 && filetime_ms(create) != started {
            return Err(KillError::NotFound);
        }
        let mut code = 0u32;
        if GetExitCodeProcess(h, &mut code).is_ok() && code != STILL_ACTIVE.0 as u32 {
            return Err(KillError::NotFound);
        }
        if pid == GetCurrentProcessId() {
            return Err(KillError::Denied);
        }
        let mut critical = windows::core::BOOL::default();
        if IsProcessCritical(h, &mut critical).is_ok() && critical.as_bool() {
            return Err(KillError::Critical);
        }
        TerminateProcess(h, 1).map_err(|e| {
            if e.code() == ERROR_ACCESS_DENIED.to_hresult() {
                KillError::Denied
            } else {
                KillError::Failed(e.to_string())
            }
        })
    })();
    unsafe {
        let _ = CloseHandle(h);
    }
    match r {
        Ok(()) => Ok(t),
        Err(e) => Err((e, t)),
    }
}

fn file_name(path: &str) -> String {
    path.rsplit(['\\', '/']).next().unwrap_or("").to_string()
}
