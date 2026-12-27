#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use serde_json::{json, Value};
use std::{io::Write, path::PathBuf, process::Stdio, sync::Mutex};
use tauri::Manager;

mod platform;
mod tray;
mod updates;

struct Backend(Mutex<()>);

fn bundled(app: &tauri::AppHandle, name: &str) -> Result<PathBuf, String> {
    let path = app
        .path()
        .resource_dir()
        .map_err(|e| e.to_string())?
        .join("resources")
        .join(format!("{}{}", name, std::env::consts::EXE_SUFFIX));
    if !path.is_file() {
        return Err("应用缺少后台程序，请重新构建或下载完整应用".into());
    }
    Ok(path)
}

fn call_backend(app: &tauri::AppHandle, request: Value) -> Result<Value, String> {
    if updates::installing(app) && request["Action"] != "prepare_update" {
        return Err("正在准备安装更新，请稍候".into());
    }
    let executable = bundled(app, "peerfold")?;
    let mut child = platform::command(executable)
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
        if request["Action"] == "topology" {
            // Network inspection must never queue role controls or status.
            return call_backend(&app, request);
        }
        let managed = app.state::<Backend>();
        let _lock = managed.0.lock().map_err(|_| "后台操作锁不可用")?;
        if updates::installing(&app) {
            return Err("正在准备安装更新，请稍候".into());
        }
        let reply = call_backend(&app, request)?;
        tray::sync(&app, &reply);
        Ok(reply)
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
async fn choose_excluded_folders(root: String) -> Result<Vec<String>, String> {
    let root = std::fs::canonicalize(root).map_err(|_| "请先选择有效的共享文件夹")?;
    if !root.is_dir() {
        return Err("共享位置必须是文件夹".into());
    }
    let selected = rfd::AsyncFileDialog::new()
        .set_title("选择要排除的子文件夹（可多选）")
        .set_directory(&root)
        .pick_folders()
        .await;
    let mut rules = Vec::new();
    for folder in selected.unwrap_or_default() {
        let path = std::fs::canonicalize(folder.path()).map_err(|_| "选择的文件夹不可用")?;
        let relative = path
            .strip_prefix(&root)
            .map_err(|_| "请选择当前共享文件夹内部的子文件夹")?;
        if relative.as_os_str().is_empty() {
            return Err("请选择子文件夹，不能排除整个共享根目录".into());
        }
        let rule = relative
            .components()
            .map(|c| c.as_os_str().to_string_lossy())
            .collect::<Vec<_>>()
            .join("/");
        if rule.contains(['*', '?', '[', ']', '!', ':', '\\']) || rule.chars().any(char::is_control)
        {
            return Err("该文件夹名称含有排除规则不支持的特殊字符".into());
        }
        if !rules.contains(&rule) {
            rules.push(rule);
        }
    }
    Ok(rules)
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
    platform::open(path)
}

#[tauri::command]
fn open_help(topic: String) -> Result<(), String> {
    let target = match topic.as_str() {
        "driver" if cfg!(target_os = "windows") => "https://winfsp.dev/",
        "driver" => "https://macfuse.github.io/",
        "privacy" => "x-apple.systempreferences:com.apple.preference.security?Privacy",
        "extensions" => {
            "x-apple.systempreferences:com.apple.LoginItems-Settings.extension?ExtensionItems"
        }
        "go" => "https://go.dev/dl/",
        "releases" => "https://github.com/ispengya/peerfold/releases",
        _ => return Err("帮助入口不存在".into()),
    };
    if cfg!(target_os = "windows") && ["privacy", "extensions"].contains(&topic.as_str()) {
        return Err("该设置仅适用于 macOS".into());
    }
    platform::open(target)
}

#[tauri::command]
async fn maintenance(app: tauri::AppHandle, action: String) -> Result<String, String> {
    if !["doctor", "reset"].contains(&action.as_str()) {
        return Err("维护操作不支持".into());
    }
    tauri::async_runtime::spawn_blocking(move || {
        let managed = app.state::<Backend>();
        let _lock = managed.0.lock().map_err(|_| "后台操作锁不可用")?;
        let executable = bundled(&app, "peerfold-manage")?;
        let mut cmd = platform::command(executable);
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
fn copy_connection(app: tauri::AppHandle, text: String) -> Result<(), String> {
    if !text.starts_with("peerfold://join?") {
        return Err("连接信息格式有误".into());
    }
    platform::copy(&app, &text)
}

#[tauri::command]
fn hide_window(app: tauri::AppHandle) -> Result<(), String> {
    if let Some(window) = app.get_webview_window("main") {
        window.hide().map_err(|e| e.to_string())?;
    }
    Ok(())
}

#[tauri::command]
fn quit_app(app: tauri::AppHandle) {
    tray::exit(&app);
}

fn main() {
    tauri::Builder::default()
        .plugin(tauri_plugin_updater::Builder::new().build())
        .manage(Backend(Mutex::new(())))
        .manage(updates::State::default())
        .manage(tray::State::default())
        .invoke_handler(tauri::generate_handler![
            backend,
            choose_folder,
            choose_excluded_folders,
            open_folder,
            open_help,
            maintenance,
            copy_connection,
            hide_window,
            quit_app,
            updates::check_update,
            updates::download_update,
            updates::install_update,
            updates::open_update_download
        ])
        .setup(|app| {
            tray::setup(app)?;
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
        .run(|app, event| match event {
            #[cfg(target_os = "macos")]
            tauri::RunEvent::Reopen { .. } => {
                if let Some(window) = app.get_webview_window("main") {
                    let _ = window.show();
                    let _ = window.set_focus();
                }
            }
            tauri::RunEvent::ExitRequested { api, .. }
                if !tray::exit_allowed(app) && !updates::installing(app) =>
            {
                api.prevent_exit();
                tray::request_quit(app);
            }
            _ => (),
        });
}
