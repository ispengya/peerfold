# 使用指南

[返回首页](../README.md) · [CLI 参考](./cli.md) · [安全说明](./security.md)

本文介绍 CLI 菜单的首次设置、跨平台挂载、常驻运行与维护。Mac 桌面预览版的窗口、菜单栏和设置操作见[桌面端说明](../desktop/README.md)。

## 下载与安装

**[前往发布页](https://github.com/ispengya/peerfold/releases)**。M 系列 Mac 的桌面用户下载 `peerfold-desktop-<版本>-darwin-arm64-preview.dmg`，打开后拖入「应用程序」，首次启动要求见[桌面端说明](../desktop/README.md#下载与安装)。Mac 发布包仅提供 ARM64。

CLI 用户在发布页展开 **Assets**，下载对应的压缩包并完整解压。预编译 CLI 包自带主程序和维护工具，无需 Go 或编译器。只有负责挂载的电脑需要驱动。

| 系统 | Intel / AMD（x86_64） | ARM64（含 Apple 芯片） |
| --- | --- | --- |
| macOS CLI | 不提供 | `peerfold-darwin-arm64.tar.gz` |
| Windows | `peerfold-windows-amd64.zip` | `peerfold-windows-arm64.zip` |
| Linux | `peerfold-linux-amd64.tar.gz` | `peerfold-linux-arm64.tar.gz` |

Linux 安装脚本先展示计划，确认后安装主程序和维护工具，再询问是否立即打开设置。再次安装可更新程序，原有设置和设备凭据会继续使用。程序位于 `~/.local/bin/peerfold`，维护工具位于 `~/.local/lib/peerfold/`。macOS 桌面预览版的移除方式见[桌面端说明](../desktop/README.md)。

## 首次设置

- Linux 在解压目录运行 `sh ./start.sh`，安装到电脑可运行 `sh ./install.sh`。
- macOS 桌面预览版打开 `Peerfold.app`；构建和使用方式见 [桌面端说明](../desktop/README.md)。
- 开发和自动化需要 CLI 时，macOS 在终端运行 `./peerfold`，Windows 运行 `.\peerfold.exe`。这两个平台的 CLI 包不再附带安装或启动脚本。
- Linux 安装完成后输入 `peerfold` 打开中文菜单。CLI 包内「使用说明.txt」列出环境要求和维护入口。

首次设置先选择创建新网络或加入已有网络，也可以进入维护与卸载。创建网络的电脑作为服务端，使用期间需要保持在线。

    第 1 步 · 这台电脑如何连接？
      1. 创建新网络（这台电脑作为服务端，使用期间需要保持在线）
      2. 加入已有网络（粘贴完整连接信息，也可分别填写地址和登录码）

    以下选项均包含服务端。使用这个网络期间，请保持这台电脑在线。

    第 2 步 · 已包含服务端，这台电脑还要做什么？
      1. 只运行服务端
      2. 共享本机文件夹，让其他电脑访问
      3. 访问其他电脑的文件，在本机显示为磁盘
      4. 共享本机文件夹，同时挂载

加入网络时提供共享、挂载和共享并挂载三个选项。服务端显示以 peerfold://join? 开头的完整连接信息，复制一整行并粘贴一次即可带入地址和登录码。也可分别输入地址和 PF1. 开头的登录码。共享并挂载共用这次输入，两个功能各自保存凭据并独立运行。
每个网络同时允许一台电脑挂载，服务端会拒绝第二台挂载。程序先检查名额，再检查本机驱动。名额占用或缺少驱动时，共享仍可运行，之后从菜单重新检查挂载。

关闭菜单后后台功能继续运行。再次打开会显示已保存功能及状态，提供打开磁盘、恢复功能、管理共享、暂停共享、卸载磁盘、登录自启、维护与卸载等操作。
主菜单编号固定，直接回车或输入 0 关闭菜单。第 2 项「恢复已启用的功能」会恢复此前启用但已停止的功能。第 4 项「暂停或恢复指定功能」可单独恢复已暂停的功能，恢复前会再次确认，默认取消。
暂停状态会保留到下次打开和登录，更新连接信息也会保留暂停状态。首次设置默认建议开启登录自启，可输入 n 关闭。直接从解压目录启用时，请保留程序路径。

## 挂载驱动

首次挂载时，程序会检查本机驱动。缺少驱动时，按提示安装后重新运行 `peerfold mount`，已保存的配置会继续使用。

- macOS：使用 macOS 15.4+ 与最新版 [macFUSE](https://macfuse.github.io/)，挂载固定使用 FSKit 用户态后端。在「通用 → 登录项与扩展 → 文件系统扩展」中启用 macFUSE，保留默认启动安全策略。较旧 macOS 可运行服务端和共享。
- Windows：安装 [WinFsp](https://winfsp.dev/)。
- Linux：安装 FUSE 3（Debian / Ubuntu 可运行 `sudo apt install fuse3`），确认可以访问 `/dev/fuse`。

## 跨平台混部注意

| 事项 | 说明 |
| --- | --- |
| 认证 | 默认 TLS 1.3；登录码登记一次，之后用本机 token |
| 默认目录 | 共享位于 `~/Peerfold/shares/<名字>`，配置和日志位于 `~/Peerfold/`，挂载入口位于 `~/Peerfold Drive` |
| 路径 | wire 上统一 `/`；本地路径用各平台的分隔符 |
| 主机名 | client 默认名：Windows 用 `COMPUTERNAME`，Linux 和 macOS 用 `hostname` |
| 挂载点 | Windows 由 WinFsp 创建目录；Linux 和 macOS 会自动创建，已存在时必须为空 |
| 挂载依赖 | macOS 要 macFUSE；Windows 要 WinFsp；Linux 要 fuse3（`sudo apt install fuse3`） |
| 下线语义 | client 断开 → 挂载里对应子树消失；最后一个共享端下线后，挂载保留并等待设备重连 |
| 远程连接 | mount/client 在握手时登记；已登记的机器可以从 `status` 看到，未登记连不上（默认安全模式） |

## 常驻运行与开机自启

CLI 统一菜单可开启或关闭登录自启；Mac 桌面预览版暂不提供登录自启入口。登录时恢复已启用的功能，已暂停的功能保持暂停。各平台的注册位置如下。

- **Windows**：写入 HKCU `...\CurrentVersion\Run`
- **macOS**：统一菜单写入 `~/Library/LaunchAgents/com.peerfold.resume.plist`，下次登录时启动。
- **桌面 Linux**：写入 `~/.config/autostart/peerfold-*.desktop`（XDG）
- **无桌面 Linux**：用 systemd user unit

```ini
# ~/.config/systemd/user/peerfold-server.service
[Unit]
Description=peerfold server
After=network.target

[Service]
ExecStart=%h/.local/bin/peerfold server --daemon --listen 0.0.0.0:7000
Restart=on-failure

[Install]
WantedBy=default.target
```

```sh
systemctl --user enable --now peerfold-server.service
```

后台/自启进程不会提问：登录码在交互设置阶段已经写进 client/mount 配置，首次连接后会替换成本机 token。server 自启沿用同一套证书和登记密钥，登录码保持不变。

## 维护与卸载

打开 peerfold，在主菜单选择「维护与卸载」，可清理日志、重置设置、卸载或检查环境。菜单会先提示停止本机功能。也可直接运行维护工具，每次变更前会列出具体路径并确认。

以下脚本示例在仓库根目录执行；预编译包的维护入口见下文。

```sh
sh ./cleanup.sh       # 仅 Linux，源码目录内
```

Linux 安装目录也保留了 `sh ~/.local/lib/peerfold/cleanup.sh`。macOS、Windows 的 CLI 菜单直接调用维护工具，不再生成脚本入口。已安装的维护工具不需要 Go、源码或网络。桌面端的清理和重置从设置页进入，移除应用请参照桌面端说明。

| 操作 | 影响 |
| --- | --- |
| 清理日志 | 保留程序、设置和凭据；检测到运行实例时保留日志并报告 |
| 重置设置 | 选择 server、某个 client、mount 或全部，删除对应设置与凭据 |
| 卸载 | 删除受管理程序及安装器新增的 PATH/自启动项，默认保留设置和日志 |

更新、重置和卸载前需要先正常退出运行实例，安装器不会强制结束进程。
分享内容、未知文件、源码、项目构建产物和系统挂载驱动均保留。
重置 server 会使证书和登录码重新生成，其他设备需要重新登记；重置 client/mount 只影响选中的角色。
手动配置的 systemd 服务需要自行停用；自启动清理涵盖 CLI 创建且能确认归属的注册表/XDG 项。

Linux 自动化可以明确指定操作，先用 `--dry-run` 查看计划：

```sh
sh ./setup.sh --dry-run
sh ./setup.sh --yes
sh ./cleanup.sh clean --component client:alice --dry-run
sh ./cleanup.sh reset --component client:alice --yes
sh ./cleanup.sh uninstall --yes
sh ./cleanup.sh uninstall --purge --component all --yes
```

跨平台 CLI 自动化可直接调用 `peerfold-manage`（Windows 为 `peerfold-manage.exe`），例如 `peerfold-manage install --bundle <解压目录> --dry-run`。
`--yes` 不会默认重置全部角色；未指定作用域时退出。遇到中断的安装事务会先展示恢复计划。
退出码：`0` 完成，`1` 失败，`2` 参数错误，`3` 环境不满足，`4` 部分完成，`5` 取消，`6` 运行实例或安装锁占用。
