//! Shell de la terminal remota en Windows: PowerShell o CMD sin ventana, como SYSTEM
//! (el servicio), con tuberías. Va dentro de un job con «matar al cerrar»: al soltar
//! la guardia se cierra el shell con todo lo que haya lanzado.

use std::os::windows::io::AsRawHandle;
use std::os::windows::process::CommandExt;
use std::process::{Command, Stdio};

use windows::Win32::Foundation::{CloseHandle, HANDLE};
use windows::Win32::System::JobObjects::{
    AssignProcessToJobObject, CreateJobObjectW, JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
    JOBOBJECT_EXTENDED_LIMIT_INFORMATION, JobObjectExtendedLimitInformation, SetInformationJobObject,
};
use windows::core::PCWSTR;

use crate::terminal::Shell;

const CREATE_NO_WINDOW: u32 = 0x0800_0000;

/// Job de Windows: al cerrarlo, Windows termina todos sus procesos.
struct Job(HANDLE);

// SAFETY: el handle de un job se puede usar y cerrar desde cualquier hilo.
unsafe impl Send for Job {}

impl Drop for Job {
    fn drop(&mut self) {
        unsafe {
            let _ = CloseHandle(self.0);
        }
    }
}

fn job_for(child: &std::process::Child) -> Result<Job, String> {
    unsafe {
        let job = Job(CreateJobObjectW(None, PCWSTR::null()).map_err(|e| format!("job: {e}"))?);
        let mut info = JOBOBJECT_EXTENDED_LIMIT_INFORMATION::default();
        info.BasicLimitInformation.LimitFlags = JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE;
        SetInformationJobObject(
            job.0,
            JobObjectExtendedLimitInformation,
            &info as *const _ as *const std::ffi::c_void,
            size_of::<JOBOBJECT_EXTENDED_LIMIT_INFORMATION>() as u32,
        )
        .map_err(|e| format!("job: {e}"))?;
        AssignProcessToJobObject(job.0, HANDLE(child.as_raw_handle()))
            .map_err(|e| format!("job: {e}"))?;
        Ok(job)
    }
}

pub fn spawn(kind: &str) -> Result<Shell, String> {
    let sys = std::path::PathBuf::from(std::env::var("SystemRoot").unwrap_or_else(|_| r"C:\Windows".into()))
        .join("System32");
    let (mut cmd, init, mark_cmd) = match kind {
        "powershell" => {
            let mut c = Command::new(sys.join(r"WindowsPowerShell\v1.0\powershell.exe"));
            c.args(["-NoLogo", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", "-"]);
            // UTF-8 en la salida (también la de los programas de consola, con chcp) y
            // sin barras de progreso (con tuberías solo ensucian).
            let init = "chcp 65001 > $null\n\
                        [Console]::OutputEncoding = [System.Text.Encoding]::UTF8\n\
                        $OutputEncoding = [System.Text.Encoding]::UTF8\n\
                        $ProgressPreference = 'SilentlyContinue'\n";
            let mark = "[Console]::Out.WriteLine([string][char]30 + 'OC ' + (Get-Location).ProviderPath)";
            (c, init.to_string(), mark.to_string())
        }
        "cmd" => {
            let mut c = Command::new(sys.join("cmd.exe"));
            // /Q: sin eco ni prompt (la consola muestra el suyo con la carpeta de la marca).
            c.args(["/Q", "/K", "chcp 65001>nul"]);
            (c, String::new(), "echo \u{1e}OC %CD%".to_string())
        }
        _ => return Err("terminal desconocida".into()),
    };
    let (output, out_w) = std::io::pipe().map_err(|e| e.to_string())?;
    let err_w = out_w.try_clone().map_err(|e| e.to_string())?;
    let child = cmd
        .current_dir(&sys)
        .stdin(Stdio::piped())
        .stdout(out_w)
        .stderr(err_w)
        .creation_flags(CREATE_NO_WINDOW)
        .spawn()
        .map_err(|e| format!("no se pudo abrir {kind}: {e}"))?;
    // Command guarda las puntas de escritura: sin soltarlo, la lectura nunca termina.
    drop(cmd);
    let job = match job_for(&child) {
        Ok(j) => j,
        Err(e) => {
            let mut child = child;
            let _ = child.kill();
            return Err(e);
        }
    };
    Ok(Shell { child, output, guard: Box::new(job), init, mark_cmd })
}
