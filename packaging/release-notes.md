### Mac 桌面预览版（仅 M 系列）

Apple 芯片的 Mac（macOS 13+）下载 `peerfold-desktop-<版本>-darwin-arm64-preview.dmg`，打开后把 Peerfold 拖入「应用程序」，再从「应用程序」打开。此包不支持 Intel Mac。

当前为采用临时签名的预览版，尚无 Apple Developer ID 签名和公证。macOS 可能阻止首次打开；确认来源可信后，可在「系统设置 → 隐私与安全性」查看拦截提示并允许打开。不要修改系统启动安全策略。

运行服务端或共享文件夹无需驱动。挂载网络磁盘需要 macOS 15.4+ 和 macFUSE，并在「通用 → 登录项与扩展 → 文件系统扩展」中启用 macFUSE。

### CLI 与 Linux

`peerfold-linux-*.tar.gz` 是 Linux CLI 包，保留 `.sh` 安装和启动入口。`peerfold-darwin-arm64.tar.gz` 与 `peerfold-windows-*.zip` 是开发和自动化使用的 CLI 包，不是桌面安装包。

所有下载文件的 SHA-256 校验值见 `SHA256SUMS`。升级前先停止旧版全部功能并退出，再安装新版。
