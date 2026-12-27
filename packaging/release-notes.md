### 启动诊断

补全共享端启动日志：`startup.log` 记录子进程启动、锁获取和超时终止；`log.txt` 记录配置读取、目录校验、连接握手、监听注册、首次扫描发布和服务端确认。超时提示包含日志位置，便于定位具体阶段。Windows 安装检查增加同机创建服务端与共享端的实际验证。

### 软件更新

桌面应用启动后在后台检查一次正式版本。「设置与维护 → 软件更新」支持应用内下载、显示进度和验证更新包签名。下载完成后可选择「安装并重启」或稍后安装；确认后正常停止挂载、共享及服务端，退出并安装新版。停止失败会取消安装。首次从旧版升级仍需先手动安装一次，之后无需跳转浏览器或手动卸载；原配置与共享文件保留。

### Mac 桌面版（仅 M 系列）

Apple 芯片的 Mac（macOS 13+）下载 `peerfold-desktop-<版本>-darwin-arm64.dmg`，打开后把 Peerfold 拖入「应用程序」，再从「应用程序」打开。此包不支持 Intel Mac。

当前采用临时签名，尚无 Apple Developer ID 签名和公证。macOS 可能阻止首次打开；确认来源可信后，可在「系统设置 → 隐私与安全性」查看拦截提示并允许打开。不要修改系统启动安全策略。

运行服务端或共享文件夹无需驱动。挂载网络磁盘需要 macOS 15.4+ 和 macFUSE，并在「通用 → 登录项与扩展 → 文件系统扩展」中启用 macFUSE。

### Windows 桌面版（x64）

Windows 10 / 11 x64 下载 `peerfold-desktop-<版本>-windows-amd64-setup.exe`，运行安装器，从开始菜单打开 Peerfold。安装到当前用户目录，缺少 WebView2 时会联网下载安装。当前安装包未配置代码签名，系统可能提示未知发布者，请确认下载来源后继续。

运行服务端或共享文件夹无需驱动，挂载网络磁盘另需 [WinFsp](https://winfsp.dev/)。关闭窗口后可从系统托盘再次打开。升级或卸载前使用「停止全部并退出」；卸载通过 Windows 设置的已安装应用进行，配置和共享文件保留。桌面包暂不支持 Windows ARM64。

### Linux CLI

Linux 下载 `peerfold-linux-amd64.tar.gz`（Intel / AMD x64）或 `peerfold-linux-arm64.tar.gz`（ARM64），完整解压后运行 `sh ./start.sh`；安装到本机使用 `sh ./install.sh`。macOS 和 Windows 只提供桌面安装包，不再发布独立 CLI 压缩包。

下载文件的 SHA-256 校验值可在 GitHub Release 的 Assets 中查看。升级前先停止旧版全部功能并退出，再安装新版。
