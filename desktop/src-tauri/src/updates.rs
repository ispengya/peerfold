use serde_json::{json, Value};

// Update requests do not take the role-operation mutex or refresh the tray:
// a slow GitHub request must not block stopping a share or unmounting a disk.
#[tauri::command]
pub async fn check_update(app: tauri::AppHandle) -> Result<Value, String> {
    tauri::async_runtime::spawn_blocking(move || {
        let reply = super::call_backend(&app, json!({"Action": "check_update"}))?;
        if reply["OK"] != true {
            return Err(reply["Error"].as_str().unwrap_or("检查更新失败").into());
        }
        Ok(reply["Update"].clone())
    })
    .await
    .map_err(|e| e.to_string())?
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
