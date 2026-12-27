### Mac 桌面预览版（仅 M 系列）

Apple 芯片的 Mac（macOS 13+）下载 `peerfold-desktop-<版本>-darwin-arm64-preview.dmg`，打开后把 Peerfold 拖入「应用程序」，再从「应用程序」打开。此包不支持 Intel Mac。

当前为采用临时签名的预览版，尚无 Apple Developer ID 签名和公证。macOS 可能阻止首次打开；确认来源可信后，可在「系统设置 → 隐私与安全性」查看拦截提示并允许打开。不要修改系统启动安全策略。

运行服务端或共享文件夹无需驱动。挂载网络磁盘需要 macOS 15.4+ 和 macFUSE，并在「通用 → 登录项与扩展 → 文件系统扩展」中启用 macFUSE。

### Windows 桌面预览版（x64）

Windows 10 / 11 x64 下载 `peerfold-desktop-<版本>-windows-amd64-preview-setup.exe`，运行安装器，从开始菜单打开 Peerfold。安装到当前用户目录，缺少 WebView2 时会联网下载安装。当前安装包未配置代码签名，系统可能提示未知发布者，请确认下载来源后继续。

运行服务端或共享文件夹无需驱动，挂载网络磁盘另需 [WinFsp](https://winfsp.dev/)。关闭窗口后可从系统托盘再次打开。升级或卸载前使用「停止全部并退出」；卸载通过 Windows 设置的已安装应用进行，配置和共享文件保留。桌面包暂不支持 Windows ARM64。

### Linux CLI

Linux 下载 `peerfold-linux-amd64.tar.gz`（Intel / AMD x64）或 `peerfold-linux-arm64.tar.gz`（ARM64），完整解压后运行 `sh ./start.sh`；安装到本机使用 `sh ./install.sh`。macOS 和 Windows 只提供桌面安装包，不再发布独立 CLI 压缩包。

所有下载文件的 SHA-256 校验值见对应平台的 `SHA256SUMS-<平台>`。升级前先停止旧版全部功能并退出，再安装新版。
