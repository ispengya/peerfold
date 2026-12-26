use serde_json::{json, Value};
use std::{
    io::Write,
    path::PathBuf,
    process::{Command, Stdio},
    sync::Mutex,
};
use tauri::{
    menu::{Menu, MenuItem},
    tray::TrayIconBuilder,
    Manager,
};

struct Backend(Mutex<()>);

fn bundled(app: &tauri::AppHandle, name: &str) -> Result<PathBuf, String> {
    let path = app
        .path()
        .resource_dir()
        .map_err(|e| e.to_string())?
        .join("resources")
        .join(name);
    if !path.is_file() {
        return Err("应用缺少后台程序，请重新构建或下载完整应用".into());
    }
    Ok(path)
}

fn call_backend(app: &tauri::AppHandle, request: Value) -> Result<Value, String> {
    let executable = bundled(app, "peerfold")?;
    let mut child = Command::new(executable)
        .arg("__desktop")
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::null())
        .spawn()
        .map_err(|e| e.to_string())?;
    let data = serde_json::to_vec(&request).map_err(|e| e.to_string())?;
    if let Some(mut input) = child.stdin.take() {
        if let Err(err) = input.write_all(&data) {
            let _ = child.kill();
            let _ = child.wait();
            return Err(err.to_string());
        }
    }
    let output = child.wait_with_output().map_err(|e| e.to_string())?;
    if !output.status.success() {
        return Err("后台操作未完成，请查看本机日志".into());
    }
    serde_json::from_slice(&output.stdout).map_err(|_| "后台返回的数据无法读取".into())
}

#[tauri::command]
async fn backend(app: tauri::AppHandle, request: Value) -> Result<Value, String> {
    // One process owns mutations while the operation is in progress. Status can
    // be refreshed only after the previous operation completes.
    tauri::async_runtime::spawn_blocking(move || {
        let managed = app.state::<Backend>();
        let _lock = managed.0.lock().map_err(|_| "后台操作锁不可用")?;
        call_backend(&app, request)
    })
    .await
    .map_err(|e| e.to_string())?
}

#[tauri::command]
async fn choose_folder() -> Result<Option<String>, String> {
    let selected = rfd::AsyncFileDialog::new()
        .set_title("选择文件夹")
        .pick_folder()
        .await;
    Ok(selected.map(|file| file.path().to_string_lossy().to_string()))
}

#[tauri::command]
fn open_folder(app: tauri::AppHandle, id: String, share: Option<String>) -> Result<(), String> {
    let snapshot = call_backend(&app, json!({"Action":"status"}))?;
    let roles = snapshot["State"]["Roles"]
        .as_array()
        .ok_or("读取本机状态失败")?;
    let role = roles
        .iter()
        .find(|r| r["ID"].as_str() == Some(&id))
        .ok_or("本机功能不存在")?;
    let path = if let Some(name) = share {
        role["Shares"][name].as_str().ok_or("共享目录不存在")?
    } else {
        if role["Kind"] != "mount" || role["Running"] != true || role["Waiting"] == true {
            return Err("请先挂载网络磁盘".into());
        }
        role["MountPoint"].as_str().ok_or("磁盘位置不可用")?
    };
    Command::new("/usr/bin/open")
        .arg(path)
        .status()
        .map_err(|e| e.to_string())?;
    Ok(())
}

#[tauri::command]
fn open_help(topic: String) -> Result<(), String> {
    let target = match topic.as_str() {
        "driver" => "https://macfuse.github.io/",
        "privacy" => "x-apple.systempreferences:com.apple.preference.security?Privacy",
        "extensions" => {
            "x-apple.systempreferences:com.apple.LoginItems-Settings.extension?ExtensionItems"
        }
        "macfuse" => "/Library/Filesystems/macfuse.fs/Contents/Resources/macfuse.app",
        "go" => "https://go.dev/dl/",
        "releases" => "https://github.com/ispengya/peerfold/releases",
        _ => return Err("帮助入口不存在".into()),
    };
    Command::new("/usr/bin/open")
        .arg(target)
        .status()
        .map_err(|e| e.to_string())?;
    Ok(())
}

#[tauri::command]
async fn maintenance(app: tauri::AppHandle, action: String) -> Result<String, String> {
    if !["doctor", "clean", "reset"].contains(&action.as_str()) {
        return Err("维护操作不支持".into());
    }
    tauri::async_runtime::spawn_blocking(move || {
        let managed = app.state::<Backend>();
        let _lock = managed.0.lock().map_err(|_| "后台操作锁不可用")?;
        let executable = bundled(&app, "peerfold-manage")?;
        let mut cmd = Command::new(executable);
        cmd.arg(&action);
        if action != "doctor" {
            cmd.args(["--component", "all", "--yes"]);
        }
        let output = cmd.output().map_err(|e| e.to_string())?;
        let text = format!(
            "{}{}",
            String::from_utf8_lossy(&output.stdout),
            String::from_utf8_lossy(&output.stderr)
        );
        if !output.status.success() {
            return Err(text);
        }
        Ok(text)
    })
    .await
    .map_err(|e| e.to_string())?
}

#[tauri::command]
fn copy_connection(text: String) -> Result<(), String> {
    if !text.starts_with("peerfold://join?") {
        return Err("连接信息格式有误".into());
    }
    let mut child = Command::new("/usr/bin/pbcopy")
        .stdin(Stdio::piped())
        .spawn()
        .map_err(|e| e.to_string())?;
    if let Some(mut input) = child.stdin.take() {
        input
            .write_all(text.as_bytes())
            .map_err(|e| e.to_string())?;
    }
    if !child.wait().map_err(|e| e.to_string())?.success() {
        return Err("复制未完成".into());
    }
    Ok(())
}

#[tauri::command]
fn quit_app(app: tauri::AppHandle) {
    app.exit(0);
}

fn main() {
    tauri::Builder::default()
        .manage(Backend(Mutex::new(())))
        .invoke_handler(tauri::generate_handler![
            backend,
            choose_folder,
            open_folder,
            open_help,
            maintenance,
            copy_connection,
            quit_app
        ])
        .setup(|app| {
            let show = MenuItem::with_id(app, "show", "打开 Peerfold", true, None::<&str>)?;
            let quit =
                MenuItem::with_id(app, "quit", "关闭界面，后台继续运行", true, None::<&str>)?;
            let menu = Menu::with_items(app, &[&show, &quit])?;
            let mut pixels = vec![0u8; 18 * 18 * 4];
            for y in 3..15 {
                for x in 3..15 {
                    if (x < 8 && y >= 5) || (x > 9 && y < 13) {
                        let offset = (y * 18 + x) * 4;
                        pixels[offset + 3] = 255;
                    }
                }
            }
            let icon = tauri::image::Image::new_owned(pixels, 18, 18);
            TrayIconBuilder::new()
                .icon_templated(icon)
                .tooltip("Peerfold")
                .menu(&menu)
                .on_menu_event(|app, event| match event.id.as_ref() {
                    "show" => {
                        if let Some(window) = app.get_webview_window("main") {
                            let _ = window.show();
                            let _ = window.set_focus();
                        }
                    }
                    "quit" => app.exit(0),
                    _ => (),
                })
                .build(app)?;
            Ok(())
        })
        .on_window_event(|window, event| {
            if let tauri::WindowEvent::CloseRequested { api, .. } = event {
                api.prevent_close();
                let _ = window.hide();
            }
        })
        .build(tauri::generate_context!())
        .expect("Peerfold 启动失败")
        .run(|app, event| {
            if let tauri::RunEvent::Reopen { .. } = event {
                if let Some(window) = app.get_webview_window("main") {
                    let _ = window.show();
                    let _ = window.set_focus();
                }
            }
        });
}
