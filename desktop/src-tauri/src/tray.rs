use serde_json::{json, Value};
use std::sync::{
    atomic::{AtomicBool, Ordering},
    Mutex,
};
use tauri::{
    menu::{Menu, MenuItem, PredefinedMenuItem},
    tray::TrayIconBuilder,
    Emitter, Manager,
};

#[derive(Default)]
pub struct State {
    menu_key: Mutex<String>,
    busy: AtomicBool,
    allow_exit: AtomicBool,
}

fn roles(reply: &Value) -> Option<&Vec<Value>> {
    reply["State"]["Roles"].as_array()
}

fn role_name(role: &Value) -> String {
    let label = role["Label"].as_str().unwrap_or("本机功能");
    if role["Kind"] == "server" {
        format!("{} · {}", label, role["Listen"].as_str().unwrap_or(""))
    } else {
        label.into()
    }
}

fn role_item(role: &Value) -> String {
    let name = role_name(role);
    if role["Running"] != true {
        return format!(
            "{}（{}）",
            name,
            if role["Paused"] == true {
                "已暂停"
            } else {
                "已停止"
            }
        );
    }
    let verb = match role["Kind"].as_str() {
        Some("mount") => "卸载",
        Some("client") => "暂停",
        _ => "停止",
    };
    let status = if role["Indexing"] == true {
        "正在建立索引"
    } else if role["Waiting"] == true {
        "等待连接"
    } else {
        "运行中"
    };
    format!("{}{}（{}）", verb, name, status)
}

fn update_menu(app: &tauri::AppHandle, reply: &Value) -> tauri::Result<()> {
    let Some(tray) = app.tray_by_id("peerfold") else {
        return Ok(());
    };
    let state = app.state::<State>();
    let busy = state.busy.load(Ordering::SeqCst);
    let key = format!("{}:{}", reply["State"]["Roles"], busy);
    let mut previous = state.menu_key.lock().unwrap_or_else(|e| e.into_inner());
    if *previous == key {
        return Ok(());
    }
    let menu = Menu::new(app)?;
    menu.append(&MenuItem::with_id(
        app,
        "show",
        "打开 Peerfold",
        true,
        None::<&str>,
    )?)?;
    menu.append(&PredefinedMenuItem::separator(app)?)?;
    menu.append(&MenuItem::with_id(
        app,
        "status",
        if busy {
            "正在处理，请稍候…"
        } else {
            "本机功能"
        },
        false,
        None::<&str>,
    )?)?;
    if let Some(roles) = roles(reply) {
        if roles.is_empty() {
            menu.append(&MenuItem::with_id(
                app,
                "empty",
                "尚未设置本机功能",
                false,
                None::<&str>,
            )?)?;
        }
        for role in roles {
            if let Some(id) = role["ID"].as_str() {
                menu.append(&MenuItem::with_id(
                    app,
                    format!("stop:{}", id),
                    role_item(role),
                    !busy && role["Running"] == true,
                    None::<&str>,
                )?)?;
            }
        }
    } else {
        menu.append(&MenuItem::with_id(
            app,
            "unavailable",
            "状态暂不可用，请打开 Peerfold 检查",
            false,
            None::<&str>,
        )?)?;
    }
    menu.append(&PredefinedMenuItem::separator(app)?)?;
    menu.append(&MenuItem::with_id(
        app,
        "hide",
        "关闭窗口，后台继续运行",
        true,
        None::<&str>,
    )?)?;
    let active = roles(reply).is_some_and(|roles| roles.iter().any(|r| r["Running"] == true));
    menu.append(&MenuItem::with_id(
        app,
        "stop_all",
        "停止全部功能",
        active && !busy,
        None::<&str>,
    )?)?;
    menu.append(&MenuItem::with_id(
        app,
        "stop_and_quit",
        "停止全部并退出 Peerfold",
        !busy,
        None::<&str>,
    )?)?;
    tray.set_menu(Some(menu))?;
    *previous = key;
    Ok(())
}

pub fn sync(app: &tauri::AppHandle, reply: &Value) {
    if let Err(err) = update_menu(app, reply) {
        eprintln!("菜单栏更新失败：{err}");
    }
}

async fn request(app: &tauri::AppHandle, request: Value) -> Result<Value, String> {
    let reply = super::backend(app.clone(), request).await?;
    if reply["OK"] != true {
        return Err(reply["Error"].as_str().unwrap_or("后台操作未完成").into());
    }
    Ok(reply)
}

async fn stop(app: &tauri::AppHandle, id: &str) -> Result<(), String> {
    let snapshot = request(app, json!({"Action": "status"})).await?;
    let roles = roles(&snapshot).ok_or("读取本机状态失败")?;
    let (title, description, confirm, operation) = if let Some(role_id) = id.strip_prefix("stop:") {
        let role = roles
            .iter()
            .find(|r| r["ID"].as_str() == Some(role_id))
            .ok_or("该功能已不存在，请刷新后重试")?;
        if role["Running"] != true {
            return Ok(());
        }
        let detail = match role["Kind"].as_str() {
            Some("server") => "停止服务端会断开整个网络，其他电脑将无法访问共享文件。",
            Some("mount") => "请先保存并关闭磁盘中的文件。卸载后可在 Peerfold 中恢复挂载。",
            _ => "其他电脑将无法访问这个共享功能下的全部文件夹。本机文件保留，可在 Peerfold 中恢复共享。",
        };
        (
            format!("{}？", role_item(role)),
            detail.to_string(),
            "确认停止",
            json!({"Action": "stop", "ID": role_id, "Confirm": true}),
        )
    } else {
        let list = roles
            .iter()
            .filter(|r| r["Running"] == true)
            .map(|r| format!("• {}", role_name(r)))
            .collect::<Vec<_>>()
            .join("\n");
        let detail = if list.is_empty() {
            "当前没有运行中的功能。退出后可重新打开 Peerfold。".to_string()
        } else {
            format!("将停止以下功能：\n{}\n\n磁盘将卸载，共享会暂停。本机服务端停止后整个网络将断开。共享文件保留。", list)
        };
        let quitting = id == "stop_and_quit";
        (
            if quitting {
                "停止全部功能并退出 Peerfold？"
            } else {
                "停止本机全部功能？"
            }
            .into(),
            detail,
            if quitting {
                "停止并退出"
            } else {
                "停止全部"
            },
            json!({"Action": "stop_all", "Confirm": true}),
        )
    };
    let answer = rfd::AsyncMessageDialog::new()
        .set_title(title)
        .set_description(description)
        .set_level(rfd::MessageLevel::Warning)
        .set_buttons(rfd::MessageButtons::OkCancelCustom(
            confirm.into(),
            "取消".into(),
        ))
        .show()
        .await;
    if answer != rfd::MessageDialogResult::Custom(confirm.into())
        && answer != rfd::MessageDialogResult::Ok
    {
        return Ok(());
    }
    let reply = request(app, operation).await?;
    let _ = app.emit("roles-changed", ());
    if id == "stop_and_quit" {
        let roles = roles_from_reply(&reply)?;
        if roles.iter().any(|r| r["Running"] == true) {
            return Err("仍有本机功能在运行，请检查状态后重试。Peerfold 将保持打开。".into());
        }
        exit(app);
    }
    Ok(())
}

fn roles_from_reply(reply: &Value) -> Result<&Vec<Value>, String> {
    roles(reply).ok_or_else(|| "读取停止后的状态失败，Peerfold 将保持打开。".into())
}

fn on_menu_event(app: &tauri::AppHandle, id: &str) {
    match id {
        "show" => {
            if let Some(window) = app.get_webview_window("main") {
                let _ = window.show();
                let _ = window.set_focus();
            }
        }
        "hide" => {
            let _ = super::hide_window(app.clone());
        }
        "stop_all" | "stop_and_quit" => start_stop(app, id),
        _ if id.starts_with("stop:") => start_stop(app, id),
        _ => (),
    }
}

pub fn exit(app: &tauri::AppHandle) {
    app.state::<State>()
        .allow_exit
        .store(true, Ordering::SeqCst);
    app.exit(0);
}

pub fn exit_allowed(app: &tauri::AppHandle) -> bool {
    super::updates::installing(app) || app.state::<State>().allow_exit.load(Ordering::SeqCst)
}

pub fn request_quit(app: &tauri::AppHandle) {
    start_stop(app, "stop_and_quit");
}

fn start_stop(app: &tauri::AppHandle, id: &str) {
    if app.state::<State>().busy.swap(true, Ordering::SeqCst) {
        return;
    }
    let app = app.clone();
    let id = id.to_string();
    tauri::async_runtime::spawn(async move {
        let result = stop(&app, &id).await;
        if let Err(error) = result {
            rfd::AsyncMessageDialog::new()
                .set_title("操作未完成，Peerfold 已保留运行")
                .set_description(error)
                .set_level(rfd::MessageLevel::Error)
                .show()
                .await;
        }
        app.state::<State>().busy.store(false, Ordering::SeqCst);
        let _ = request(&app, json!({"Action": "status"})).await;
    });
}

pub fn setup(app: &mut tauri::App) -> tauri::Result<()> {
    #[cfg(target_os = "macos")]
    let builder = {
        let mut pixels = vec![0u8; 18 * 18 * 4];
        for y in 3..15 {
            for x in 3..15 {
                if (x < 8 && y >= 5) || (x > 9 && y < 13) {
                    pixels[(y * 18 + x) * 4 + 3] = 255;
                }
            }
        }
        TrayIconBuilder::with_id("peerfold")
            .icon_templated(tauri::image::Image::new_owned(pixels, 18, 18))
    };
    #[cfg(not(target_os = "macos"))]
    let builder = TrayIconBuilder::with_id("peerfold")
        .icon(app.default_window_icon().expect("应用图标缺失").clone());
    builder
        .tooltip("Peerfold")
        .on_menu_event(|app, event| on_menu_event(app, event.id.as_ref()))
        .build(app)?;
    sync(app.handle(), &Value::Null);
    let app = app.handle().clone();
    // Refresh even when the WebView is hidden; native controls own their lifecycle.
    std::thread::spawn(move || loop {
        if super::updates::installing(&app) {
            std::thread::sleep(std::time::Duration::from_millis(200));
            continue;
        }
        {
            let backend = app.state::<super::Backend>();
            if let Ok(_lock) = backend.0.try_lock() {
                match super::call_backend(&app, json!({"Action": "status"})) {
                    Ok(reply) => sync(&app, &reply),
                    Err(_) => sync(&app, &Value::Null),
                }
            };
        }
        std::thread::sleep(std::time::Duration::from_secs(5));
    });
    Ok(())
}
