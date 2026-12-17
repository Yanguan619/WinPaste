use std::path::{Path, PathBuf};
use std::process::Command;
use std::thread;
use std::time::{Duration, Instant};

use windows::core::PWSTR;
use windows::Win32::Foundation::{CloseHandle, HANDLE, WAIT_TIMEOUT};
use windows::Win32::System::Diagnostics::ToolHelp::{
    CreateToolhelp32Snapshot, Process32FirstW, Process32NextW, PROCESSENTRY32W, TH32CS_SNAPPROCESS,
};
use windows::Win32::System::Threading::{
    OpenProcess, QueryFullProcessImageNameW, TerminateProcess, WaitForSingleObject,
    PROCESS_NAME_WIN32, PROCESS_QUERY_LIMITED_INFORMATION, PROCESS_SYNCHRONIZE, PROCESS_TERMINATE,
};

struct Process {
    pid: u32,
    handle: HANDLE,
    signal: bool,
}

fn main() {
    let mut args = std::env::args_os().skip(1);
    let mode = args
        .next()
        .unwrap_or_default()
        .to_string_lossy()
        .to_string();
    let dir = PathBuf::from(args.next().unwrap_or_default());
    let resolved_dir = std::fs::canonicalize(&dir).unwrap_or_else(|_| dir.clone());
    let normalized_dir = normalize_path(&resolved_dir);

    let processes = matching_processes(&normalized_dir);
    if mode == "check" {
        for process in &processes {
            unsafe {
                let _ = CloseHandle(process.handle);
            }
        }
        std::process::exit(if processes.is_empty() { 0 } else { 2 });
    }
    if mode != "close" {
        std::process::exit(2);
    }
    if processes.is_empty() {
        std::process::exit(0);
    }

    for process in &processes {
        if process.signal {
            let flag = format!("--quit-for-upgrade={}", process.pid);
            let _ = Command::new(&dir.join("WinPaste.exe")).arg(flag).spawn();
        }
    }

    let _ = wait_until_exited(&processes, Duration::from_millis(700));
    close_all(&processes);

    let remaining = matching_processes(&normalized_dir);
    for process in &remaining {
        unsafe {
            let _ = TerminateProcess(process.handle, 1);
        }
    }
    let stopped =
        remaining.is_empty() || wait_until_exited(&remaining, Duration::from_millis(1500));
    close_all(&remaining);
    std::process::exit(if stopped { 0 } else { 1 });
}

fn matching_processes(target_dir: &str) -> Vec<Process> {
    let snapshot = unsafe { CreateToolhelp32Snapshot(TH32CS_SNAPPROCESS, 0) };
    let Ok(snapshot) = snapshot else {
        return Vec::new();
    };

    let mut entry = PROCESSENTRY32W {
        dwSize: std::mem::size_of::<PROCESSENTRY32W>() as u32,
        ..Default::default()
    };
    let mut found = Vec::new();
    let mut ok = unsafe { Process32FirstW(snapshot, &mut entry) }.is_ok();
    let current = std::process::id();
    while ok {
        if entry.th32ProcessID != 0 && entry.th32ProcessID != current {
            if let Some(path) = process_path(entry.th32ProcessID) {
                if let Some(signal) = target_process(&path, target_dir) {
                    if let Ok(handle) = unsafe {
                        OpenProcess(
                            PROCESS_QUERY_LIMITED_INFORMATION
                                | PROCESS_SYNCHRONIZE
                                | PROCESS_TERMINATE,
                            false,
                            entry.th32ProcessID,
                        )
                    } {
                        found.push(Process {
                            pid: entry.th32ProcessID,
                            handle,
                            signal,
                        });
                    }
                }
            }
        }
        ok = unsafe { Process32NextW(snapshot, &mut entry) }.is_ok();
    }
    unsafe {
        let _ = CloseHandle(snapshot);
    }
    found
}

fn process_path(pid: u32) -> Option<String> {
    let handle = unsafe { OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, false, pid) }.ok()?;
    let mut buffer = vec![0u16; 32768];
    let mut length = buffer.len() as u32;
    let result = unsafe {
        QueryFullProcessImageNameW(
            handle,
            PROCESS_NAME_WIN32,
            PWSTR(buffer.as_mut_ptr()),
            &mut length,
        )
    };
    unsafe {
        let _ = CloseHandle(handle);
    }
    result.ok()?;
    Some(String::from_utf16_lossy(&buffer[..length as usize]))
}

fn wait_until_exited(processes: &[Process], timeout: Duration) -> bool {
    let deadline = Instant::now() + timeout;
    loop {
        let mut alive = false;
        for process in processes {
            if unsafe { WaitForSingleObject(process.handle, 0) } == WAIT_TIMEOUT {
                alive = true;
            }
        }
        if !alive {
            return true;
        }
        if Instant::now() >= deadline {
            return false;
        }
        thread::sleep(Duration::from_millis(15));
    }
}

fn close_all(processes: &[Process]) {
    for process in processes {
        unsafe {
            let _ = CloseHandle(process.handle);
        }
    }
}

fn normalize_path(path: &Path) -> String {
    let mut value = path.to_string_lossy().replace('/', "\\").to_lowercase();
    if let Some(rest) = value.strip_prefix(r"\\?\") {
        value = rest.to_string();
    }
    while value.ends_with('\\') {
        value.pop();
    }
    value
}

fn target_process(path: &str, target_dir: &str) -> Option<bool> {
    let normalized = normalize_path(Path::new(path));
    let parent = Path::new(&normalized)
        .parent()
        .map(normalize_path)
        .unwrap_or_default();
    if parent != target_dir {
        return None;
    }
    let name = Path::new(&normalized).file_name()?.to_str()?;
    match name {
        "winpaste.exe" => Some(true),
        "winpaste-ui.exe" | "winpaste-app.exe" | "winpaste-engine.exe" => Some(false),
        _ => None,
    }
}

#[cfg(test)]
mod tests {
    use super::target_process;

    #[test]
    fn matches_only_winpaste_processes_in_the_install_directory() {
        let dir = r"d:\program files\winpaste";
        assert_eq!(
            target_process(r"D:\Program Files\WinPaste\WinPaste.exe", dir),
            Some(true)
        );
        assert_eq!(
            target_process(r"D:\Program Files\WinPaste\winpaste-engine.exe", dir),
            Some(false)
        );
        assert_eq!(
            target_process(r"D:\Program Files\WinPaste\Uninstall.exe", dir),
            None
        );
        assert_eq!(
            target_process(r"D:\Program Files\Portable\WinPaste.exe", dir),
            None
        );
    }
}
