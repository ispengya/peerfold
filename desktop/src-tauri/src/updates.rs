use serde_json::{json, Value};
use std::sync::{
    atomic::{AtomicBool, Ordering},
    Mutex,
};
use tauri::{Emitter, Manager};
use tauri_plugin_updater::{Update, UpdaterExt};

#[derive(Default)]
pub struct State {
    download_busy: AtomicBool,
    installing: AtomicBool,
    prepared: Mutex<Option<(Update, Vec<u8>)>>,
}

pub fn installing(app: &tauri::AppHandle) -> bool {
    app.state::<State>().installing.load(Ordering::SeqCst)
}

// Update requests do not take the role-operation mutex or refresh the tray:
// a slow GitHub request must not block stopping a share or unmounting a disk.
#[tauri::command]
pub async fn check_update(app: tauri::AppHandle) -> Result<Value, String> {
    let worker_app = app.clone();
    let mut info = tauri::async_runtime::spawn_blocking(move || -> Result<Value, String> {
        let reply = super::call_backend(&worker_app, json!({"Action": "check_update"}))?;
        if reply["OK"] != true {
            return Err(reply["Error"].as_str().unwrap_or("检查更新失败").into());
        }
        Ok(reply["Update"].clone())
    })
    .await
    .map_err(|e| e.to_string())??;
    info["InApp"] = json!(false);
    if info["Available"] == true {
        if let Ok(Some(update)) = app
            .updater_builder()
            .timeout(std::time::Duration::from_secs(15))
            .build()
            .map_err(|e| e.to_string())?
            .check()
            .await
        {
            if info["Latest"].as_str() == Some(update.version.as_str()) && valid_package(&update) {
                info["InApp"] = json!(true);
            }
        }
    }
    Ok(info)
}

fn valid_package(update: &Update) -> bool {
    let suffix = if cfg!(target_os = "windows") {
        "windows-amd64-setup.exe"
    } else {
        "darwin-arm64.app.tar.gz"
    };
    update.download_url.as_str() == format!("https://github.com/ispengya/peerfold/releases/download/v{0}/peerfold-desktop-{0}-{suffix}", update.version)
}

#[tauri::command]
pub async fn download_update(app: tauri::AppHandle, version: String) -> Result<(), String> {
    let state = app.state::<State>();
    if state.download_busy.swap(true, Ordering::SeqCst) {
        return Err("更新包正在下载".into());
    }
    let result = async {
        let mut update = app
            .updater_builder()
            .timeout(std::time::Duration::from_secs(15))
            .build()
            .map_err(|e| e.to_string())?
            .check()
            .await
            .map_err(|e| format!("无法检查签名更新包：{e}"))?
            .ok_or("当前没有可安装的更新")?;
        if !valid_package(&update) {
            return Err("更新包地址不匹配，已取消下载".into());
        }
        if update.version != version {
            return Err("最新版本已变化，请重新检查更新".into());
        }
        update.timeout = Some(std::time::Duration::from_secs(600));
        let mut received = 0u64;
        let mut last_progress = std::time::Instant::now() - std::time::Duration::from_secs(1);
        let bytes = update
            .download(
                |count, total| {
                    received += count as u64;
                    if last_progress.elapsed() >= std::time::Duration::from_millis(150)
                        || total == Some(received)
                    {
                        let _ = app.emit(
                            "update-progress",
                            json!({"received":received,"total":total}),
                        );
                        last_progress = std::time::Instant::now();
                    }
                },
                || {},
            )
            .await
            .map_err(|e| format!("下载或签名校验失败，请重试：{e}"))?;
        *state.prepared.lock().map_err(|_| "更新状态不可用")? = Some((update, bytes));
        Ok(())
    }
    .await;
    state.download_busy.store(false, Ordering::SeqCst);
    result
}

#[tauri::command]
pub async fn install_update(app: tauri::AppHandle, confirm: bool) -> Result<(), String> {
    if !confirm {
        return Err("请先保存文件并确认安装更新".into());
    }
    if app.state::<State>().installing.swap(true, Ordering::SeqCst) {
        return Err("正在安装更新".into());
    }
    let worker_app = app.clone();
    let result = tauri::async_runtime::spawn_blocking(move || {
        let app = worker_app;
        let state = app.state::<State>();
        let prepared = state.prepared.lock().map_err(|_| "更新状态不可用")?;
        let (update, bytes) = prepared.as_ref().ok_or("请先下载更新")?;
        update
            .verify(bytes)
            .map_err(|e| format!("更新包校验失败：{e}"))?;
        let backend = app.state::<super::Backend>();
        let _lock = backend.0.lock().map_err(|_| "后台操作锁不可用")?;
        let reply = super::call_backend(&app, json!({"Action":"prepare_update","Confirm":true}))?;
        if reply["OK"] != true {
            return Err(reply["Error"]
                .as_str()
                .unwrap_or("停止后台功能失败")
                .to_string());
        }
        update
            .install(bytes)
            .map_err(|e| format!("安装未完成，原设置保留：{e}"))?;
        #[cfg(not(target_os = "windows"))]
        app.restart();
        #[allow(unreachable_code)]
        Ok(())
    })
    .await
    .map_err(|e| e.to_string())
    .and_then(|r| r);
    if result.is_err() {
        app.state::<State>()
            .installing
            .store(false, Ordering::SeqCst);
    }
    result
}

fn valid_download(url: &str, system: &str, arch: &str) -> bool {
    let Some(path) = url.strip_prefix("https://github.com/ispengya/peerfold/releases/download/v")
    else {
        return false;
    };
    let Some((version, filename)) = path.split_once('/') else {
        return false;
    };
    let parts: Vec<_> = version.split('.').collect();
    if parts.len() != 3
        || parts.iter().any(|s| {
            s.is_empty()
                || !s.bytes().all(|b| b.is_ascii_digit())
                || (s.len() > 1 && s.starts_with('0'))
        })
    {
        return false;
    }
    let suffix = match (system, arch) {
        ("windows", "x86_64") => "windows-amd64-setup.exe",
        ("macos", "aarch64") => "darwin-arm64.dmg",
        _ => return false,
    };
    filename == format!("peerfold-desktop-{version}-{suffix}")
}

#[tauri::command]
pub fn open_update_download(url: String) -> Result<(), String> {
    if !valid_download(&url, std::env::consts::OS, std::env::consts::ARCH) {
        return Err("更新下载地址无效，请重新检查更新".into());
    }
    super::platform::open(&url)
}

#[cfg(test)]
mod tests {
    use super::valid_download;
    #[test]
    fn signed_package_rejects_modified_download() {
        let key = minisign_verify::PublicKey::decode(include_str!(
            "../test-fixtures/update-public-key.txt"
        ))
        .unwrap();
        let signature = minisign_verify::Signature::decode(include_str!(
            "../test-fixtures/update-package.minisig"
        ))
        .unwrap();
        let original = include_bytes!("../test-fixtures/update-package.bin");
        key.verify(original, &signature, true).unwrap();
        let mut corrupt = original.to_vec();
        corrupt[0] ^= 1;
        assert!(key.verify(&corrupt, &signature, true).is_err());
    }

    #[test]
    fn only_matching_official_installer_can_open() {
        let base = "https://github.com/ispengya/peerfold/releases/download/v0.2.3/";
        let windows = format!("{base}peerfold-desktop-0.2.3-windows-amd64-setup.exe");
        let mac = format!("{base}peerfold-desktop-0.2.3-darwin-arm64.dmg");
        assert!(valid_download(&windows, "windows", "x86_64"));
        assert!(valid_download(&mac, "macos", "aarch64"));
        assert!(!valid_download(&mac, "windows", "x86_64"));
        for bad in [
            windows.replace("github.com/", "github.com.evil.test/"),
            windows.replace("ispengya", "other"),
            format!("{windows}?redirect=evil"),
            windows.replace("v0.2.3/", "v0.2.4/"),
            windows.replace("v0.2.3/", "v../"),
            windows.replace("https:", "http:"),
        ] {
            assert!(!valid_download(&bad, "windows", "x86_64"), "{bad}");
        }
    }
}
