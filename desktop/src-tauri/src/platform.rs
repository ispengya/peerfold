use std::{ffi::OsStr, process::Command};

// Backend requests also run on the tray refresh timer. Never create a console
// window for these short-lived CLI processes on Windows.
pub fn command(program: impl AsRef<OsStr>) -> Command {
    #[allow(unused_mut)]
    let mut command = Command::new(program);
    #[cfg(target_os = "windows")]
    {
        use std::os::windows::process::CommandExt;
        command.creation_flags(0x08000000); // CREATE_NO_WINDOW
    }
    command
}

#[cfg(not(target_os = "windows"))]
pub fn open(target: &str) -> Result<(), String> {
    let status = command("/usr/bin/open")
        .arg(target)
        .status()
        .map_err(|e| e.to_string())?;
    if !status.success() {
        return Err("打开未完成，请检查路径或系统默认应用".into());
    }
    Ok(())
}

#[cfg(target_os = "windows")]
pub fn open(target: &str) -> Result<(), String> {
    use windows_sys::Win32::UI::{Shell::ShellExecuteW, WindowsAndMessaging::SW_SHOWNORMAL};
    let target: Vec<u16> = target.encode_utf16().chain(Some(0)).collect();
    // ShellExecute opens the literal path or allowlisted URL with its default
    // handler. No command interpreter processes user-selected folder names.
    let result = unsafe {
        ShellExecuteW(
            std::ptr::null_mut(),
            std::ptr::null(),
            target.as_ptr(),
            std::ptr::null(),
            std::ptr::null(),
            SW_SHOWNORMAL,
        )
    };
    if result as isize <= 32 {
        return Err("打开未完成，请检查路径或系统默认应用".into());
    }
    Ok(())
}

#[cfg(not(target_os = "windows"))]
pub fn copy(_app: &tauri::AppHandle, text: &str) -> Result<(), String> {
    use std::{io::Write, process::Stdio};
    let mut child = command("/usr/bin/pbcopy")
        .stdin(Stdio::piped())
        .spawn()
        .map_err(|e| e.to_string())?;
    if let Some(mut input) = child.stdin.take() {
        if let Err(error) = input.write_all(text.as_bytes()) {
            let _ = child.kill();
            let _ = child.wait();
            return Err(error.to_string());
        }
    }
    if !child.wait().map_err(|e| e.to_string())?.success() {
        return Err("复制未完成".into());
    }
    Ok(())
}

#[cfg(target_os = "windows")]
pub fn copy(app: &tauri::AppHandle, text: &str) -> Result<(), String> {
    use tauri::Manager;
    use windows_sys::Win32::{
        Foundation::GlobalFree,
        System::{
            DataExchange::{CloseClipboard, EmptyClipboard, OpenClipboard, SetClipboardData},
            Memory::{GlobalAlloc, GlobalLock, GlobalUnlock, GMEM_MOVEABLE},
        },
    };
    let window = app.get_webview_window("main").ok_or("主窗口不可用")?;
    let hwnd = window.hwnd().map_err(|e| e.to_string())?;
    let text: Vec<u16> = text.encode_utf16().chain(Some(0)).collect();
    unsafe {
        let memory = GlobalAlloc(GMEM_MOVEABLE, text.len() * size_of::<u16>());
        if memory.is_null() {
            return Err("复制未完成：内存不可用".into());
        }
        let buffer = GlobalLock(memory);
        if buffer.is_null() {
            GlobalFree(memory);
            return Err("复制未完成：内存不可用".into());
        }
        std::ptr::copy_nonoverlapping(text.as_ptr(), buffer.cast::<u16>(), text.len());
        GlobalUnlock(memory);
        if OpenClipboard(hwnd.0) == 0 {
            GlobalFree(memory);
            return Err("剪贴板正被占用，请重试".into());
        }
        // Windows owns the allocation only after SetClipboardData succeeds.
        let success = EmptyClipboard() != 0 && !SetClipboardData(13, memory).is_null(); // CF_UNICODETEXT
        CloseClipboard();
        if !success {
            GlobalFree(memory);
            return Err("复制未完成，请重试".into());
        }
    }
    Ok(())
}
