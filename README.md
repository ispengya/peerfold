<p align="center">
  <img src="./assets/readme/hero.svg" width="100%" alt="peerfold：server 保存全局索引，client 共享本机目录，mount 把多台机器的目录挂成一个普通文件夹">
</p>

<p align="center">
  <strong>把多台机器上的目录，挂成一个普通文件夹。</strong><br>
  文件不搬家；Linux、macOS 与 Windows 可以混布；默认 TLS 1.3，首次连接粘贴一次登录码。
</p>

---

> **定位：可信局域网。** peerfold 默认启用 TLS 1.3 和登录码登记，未登记的机器连不上；但它不是面向公网的安全产品。细粒度读写授权、token 撤销/过期、限流与配额、端到端加密都未实现。**如果要放到公网，需要自行二次开发这些安全模块。** 详见[安全边界](#安全边界)。

## 为什么用它

文件散在两三台机器上时，SCP、rsync、网盘都会留下副本和同步状态。peerfold 换一种做法：

- **一个挂载点看全部**：每台机器把自己的目录共享出来，挂载端看到的是一棵完整的树。
- **读写像本地目录**：`ls`、`cat`、`put`、`mkdir`、`rm`、`mv` 都是普通文件和目录操作。
- **文件不搬家**：文件始终留在原来的机器上，server 只保存索引、转发请求。
- **跨平台混布**：server、client、mount 可以任意放在 Linux、macOS 或 Windows 上。
- **默认加密，一次登记**：server 启动时打印一个登录码，client/mount 首次粘贴后各自拿到本机 token，之后自动连接。

## 它是怎么工作的

<p align="center">
  <img src="./assets/readme/workflow.svg" width="100%" alt="peerfold 工作方式：server 保存全局索引，client 共享本机目录，mount 连上 server 后得到一棵挂载树；连接使用 TLS">
</p>

- **server** — 聚合服务端，持有全局索引，不保存文件内容。
- **client** — 把本机的目录按名字共享给 server，可以同时共享多个目录。
- **mount** — 连上 server，把当前所有 client 的共享目录拼成一棵树。

协议是 **TLS 1.3 over TCP**，路径在 wire 上统一用 `/`，本地路径使用各平台自己的分隔符。首次连接只做一次登记：

1. server 首次启动生成自签证书和登记密钥，打印 `login code: PF1.<证书指纹>.<登记密钥>`。
2. client/mount 粘贴这一行；登录码里的指纹用来固定 server 证书，server 校验后给这台机器签发自己的 token。
3. token 写进本机配置（0600），之后启动、重连都直接使用它，不再需要登录码。

## 快速开始

macOS、Windows 的日常使用入口统一向桌面端收敛，用户安装、启动和维护脚本仅保留 Linux。当前桌面端为 [Mac 预览版](./desktop/README.md)，Windows 桌面安装包尚待完善。下面的发布压缩包为 CLI 包，继续供服务器部署、开发和自动化使用。

**[下载最新版](https://github.com/ispengya/peerfold/releases/latest)**。在发布页展开 **Assets**，下载对应的压缩包并完整解压。预编译包自带主程序和维护工具，无需 Go 或编译器。运行服务端、共享文件夹、用命令行访问文件都可以直接使用。只有负责挂载的电脑需要驱动。

| 系统 | Intel / AMD（x86_64） | ARM64（含 Apple 芯片） |
| --- | --- | --- |
| macOS | `peerfold-darwin-amd64.tar.gz` | `peerfold-darwin-arm64.tar.gz` |
| Windows | `peerfold-windows-amd64.zip` | `peerfold-windows-arm64.zip` |
| Linux | `peerfold-linux-amd64.tar.gz` | `peerfold-linux-arm64.tar.gz` |

### 打开程序并完成首次设置

- Linux 在解压目录运行 `sh ./start.sh`，安装到电脑可运行 `sh ./install.sh`。
- macOS 桌面预览版打开 `Peerfold.app`；构建和使用方式见 [桌面端说明](./desktop/README.md)。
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

<details>
<summary>从源码安装或构建发布包</summary>

源码安装需要 **Go 1.27+** 和完整仓库。Windows 使用纯 Go 构建。macOS 需要 Xcode 命令行工具和 macFUSE 头文件。Linux 需要 C 编译器和 FUSE3 开发包。

```sh
# Debian / Ubuntu
sudo apt install gcc libfuse3-dev
# Fedora / RHEL
sudo dnf install gcc fuse3-devel
# macOS
xcode-select --install
brew install --cask macfuse
```

```sh
git clone https://github.com/ispengya/peerfold.git
cd peerfold
sh ./setup.sh             # 仅 Linux
```

macOS 桌面端构建见 [desktop/README.md](./desktop/README.md)；其他平台的 CLI 可按下文「手工编译」构建。

CLI 本地打包示例：`python3 packaging/build.py darwin-arm64`。输出目录是 `.artifacts/release/`。GitHub Actions 中的 **Release packages** 可以手动构建，推送版本标签（如 `v1.2.0`）后会发布六个平台包和 `SHA256SUMS`。

</details>

Linux 安装脚本先展示计划，确认后安装主程序和维护工具，再询问是否立即打开设置。再次安装可更新程序，原有设置和设备凭据会继续使用。程序位于 `~/.local/bin/peerfold`，维护工具位于 `~/.local/lib/peerfold/`。macOS 桌面预览版的移除方式见桌面端说明。

以下角色命令供需要分别控制功能的用户使用。

### 启动 server

在作为 server 的机器上执行：

```sh
peerfold server
```

已有配置时读取配置，没有时交互询问，然后选择前台或后台运行。启动后会打印登录码：

```text
login code: PF1.<证书指纹>.<登记密钥>
listening on 0.0.0.0:7000
```

把整行登录码复制给下一步。它是这台 server 的登记凭据，不要转发到公开聊天或 issue；后台启动时它也会写进 `~/Peerfold/server/log.txt`，该文件是 0600，但日志本身也不要外发。

server 默认监听 `0.0.0.0:7000`，这样局域网里的其他机器才能连上来。只在本机使用时改成 `--listen 127.0.0.1:7000`。**不要做端口映射，也不要在公网主机上直接暴露。**

### 共享目录

在每台要共享目录的机器上安装后执行：

```sh
peerfold client
```

首次运行会询问登录码、client 名字、server 地址和要共享的目录。粘贴 server 打印的那行即可；名字会成为聚合树的顶层目录，默认是主机名。默认建议的分享目录统一为用户主目录下的 `Peerfold/shares/<名字>`，直接回车接受即可。已有共享沿用保存的路径。连接成功后，配置里保存的是这台机器自己的 token，之后再启动不会询问登录码。

可以重复 `--share NAME=PATH` 共享多个目录，用 `--exclude PATH` 跳过 `node_modules`、`.git`、`dist` 等目录。

### 挂载聚合树

首次挂载时，程序会检查本机驱动。缺少驱动时，按提示安装后重新运行 `peerfold mount`，已保存的配置会继续使用。

- macOS：使用 macOS 15.4+ 与最新版 [macFUSE](https://macfuse.github.io/)，挂载固定使用 FSKit 用户态后端。在「通用 → 登录项与扩展 → 文件系统扩展」中启用 macFUSE，保留默认启动安全策略。较旧 macOS 可运行服务端和共享。
- Windows：安装 [WinFsp](https://winfsp.dev/)。
- Linux：安装 FUSE 3（Debian / Ubuntu 可运行 `sudo apt install fuse3`），确认可以访问 `/dev/fuse`。

在要挂载的机器上安装后执行：

```sh
peerfold mount
```

首次运行询问登录码、server 地址和挂载点；之后从 `~/Peerfold/mount/config.json` 读取。新配置默认挂载到用户主目录下的 `Peerfold Drive`，已有配置沿用保存的路径。Linux 和 macOS 上挂载点不存在会自动创建，已存在时必须为空；Windows 上由 WinFsp 创建目录。

client 和 mount 各自独立启动：一个只负责共享本地目录，一个只负责挂载聚合树。

### 直接带参数启动

三个角色都是**不带参数进入交互式 setup，带参数就直接跑**。首次登记需要粘贴登录码，命令行没有对应的 flag：先在交互式流程里完成一次登记，之后就可以用参数或自启脚本启动。

```sh
# 服务端
peerfold server --listen 0.0.0.0:7000

# 共享端（可多个 --share / --exclude）
peerfold client --server 192.168.1.10:7000 --name alice \
  --share docs=/home/alice/docs \
  --share photos=/home/alice/photos

# 挂载端
peerfold mount --server 192.168.1.10:7000 --mount ~/peerfold
```

Linux 和 macOS 上挂载点不存在会自动创建，已存在时必须为空；Windows 上由 WinFsp 创建目录。

<details>
<summary>手工编译（不用 setup 脚本）</summary>

Linux 编译要带 fuse3 标签（脚本已处理）：

```sh
# Debian/Ubuntu
sudo apt install libfuse3-dev gcc fuse3
# RHEL / OpenCloudOS 系
sudo dnf install fuse3-devel gcc fuse3

go build -tags=fuse3 -o peerfold ./cmd/peerfold
```

</details>

## 安全边界

默认安全模型是“**可信局域网 + 登记设备可信**”。已经有的：

- TLS 1.3；server 首次启动生成自签 ECDSA 证书，登录码带证书的 SHA-256 指纹，客户端逐字节固定，不依赖系统 CA，也不做静默 TOFU。
- 每台 client/mount 登记后获得独立 token；server 只保存 token 的 SHA-256；配置、token 文件和日志均为 0600。
- 未登记 peer 无法完成握手；认证材料在 TLS 内传输，控制帧不压缩。
- 名字、相对路径和符号链接都被限制在各自的命名空间和 share 内，拒绝 `..`、绝对路径等越界形状。
- `--insecure` 只是开发调试的逃生口：明文、无认证，不要在不可信网络使用。

没有做，放到公网前必须自行补：

- **细粒度授权**：登记即进入同一信任域。任何已认证 viewer 都能读全部 share；token 里的 `write` 能力虽然记录了，但尚未在写请求入口执行，所以 viewer 目前也能写。
- **撤销、过期、审计与限额**：没有撤销命令、token 过期、连接频率限制、连接数/节点数/单文件大小配额。撤销只能手动改 `tokens.json`。
- **端到端加密**：TLS 只保护传输；server 能看到所有文件名和转发的文件内容。
- **自动化证书轮换**：轮换需要删除证书并重新分发登录码。

如果要在公网或多租户环境使用，请先二次开发上述模块，并配合防火墙、反向代理和访问审计。当前实现只按可信局域网设计。

## 日常使用

| 命令 | 作用 |
| --- | --- |
| `peerfold status` | 查看本机进程和连到 server 的 client/mount |
| `peerfold stop server` | 停止服务端 |
| `peerfold stop client alice` | 停止指定 client |
| `peerfold stop mount` | 停止挂载（Linux 和 macOS 先落盘再卸载） |
| `peerfold stop all` | 全部停止 |
| `peerfold restart server` | 后台重启 |
| `peerfold ls` / `cat` / `put` / `mkdir` / `rm` / `mv` | 直接操作聚合树 |

`peerfold mount` 运行期间会记录自己的 PID 和实际使用的 server / 挂载点，所以从另一个终端也能用 `peerfold status` 看到它；`peerfold stop mount` 会先落盘再卸载（Linux 和 macOS 通过 SIGTERM 触发正常退出，Windows 上是强制结束进程）。

### status 能看到整个联邦

`peerfold status` 会连一次配置里的 server，列出**所有连到这台 server 的 mount 和 client**，包括其他机器上的：

```text
Remote mounts via 192.168.1.10:7000:
  WINBOX  D:\peerfold  from 192.168.1.23:22739  up 3m12s

Clients via 192.168.1.10:7000:
  alice  (aggregate)  from 192.168.1.7:52344  up 8m5s
```

mount 在握手时声明主机名和挂载点，client 握手时声明名称，server 记录连接来源和时间；所以 A 机器上的 mount/client 在 B 机器的 status 里也可见，前提是 B 已经登记。

`status` 以及 `ls`/`cat`/`put` 等命令复用本机配置里的登录码或 token；有多个配置时优先使用带凭据的那个。只跑 server 的机器默认没有 viewer 凭据，需要本机命令时，先用登录码在本机登记一次 mount，或准备一份 viewer 配置，否则这些命令只能连 `--insecure` server。

旧版 server 不认识这些查询，status 会提示更新并重启 server，而不是假装没有远程连接。要让远程信息可见，server 和对应的 mount/client 都需要更新到包含该功能的版本。

## 性能与当前边界

- 读缓存按固定 **256 KiB 块**存储，跨 open 保留；读单位默认 512 KiB，按实测 RTT 在 **256 KiB–1 MiB** 间自适应。一次大读会并发填充，第一次大读触发预读。
- 数据帧按需压缩：实测 `package-lock.json` 约 3.8×、Markdown 约 1.6×；JPEG、zip、视频压不动时自动按原文发送，不会额外浪费带宽。
- `--chunk` 调整读单位基准；`--buffer` / `--buffer-total` 调整单文件/总读缓存（默认 64 MiB / 256 MiB）。
- `--exclude` 让大目录不扫描、不索引、不 watch。
- 当前版本面向 **10 MB 以内**的文件；挂载端写入缓冲为 16 MiB，更大的文件可能以 ENOSPC 失败，而不是被静默截断。

## 跨平台混部注意

| 事项 | 说明 |
| --- | --- |
| 认证 | 默认 TLS 1.3；登录码登记一次，之后用本机 token |
| 默认目录 | 共享位于 `~/Peerfold/shares/<名字>`，配置和日志位于 `~/Peerfold/`，挂载入口位于 `~/Peerfold Drive` |
| 路径 | wire 上统一 `/`；本地路径用各平台的分隔符 |
| 主机名 | client 默认名：Windows 用 `COMPUTERNAME`，Linux 和 macOS 用 `hostname` |
| 挂载点 | Windows 由 WinFsp 创建目录；Linux 和 macOS 会自动创建，已存在时必须为空 |
| 挂载依赖 | macOS 要 macFUSE；Windows 要 WinFsp；Linux 要 fuse3（`sudo apt install fuse3`） |
| 下线语义 | client 断开 → 挂载里对应子树消失；最后一个 owner 下线 → 挂载点释放 |
| 远程连接 | mount/client 在握手时登记；已登记的机器可以从 `status` 看到，未登记连不上（默认安全模式） |

## 常驻运行与开机自启

统一菜单可开启或关闭登录自启。登录时恢复已启用的功能，已暂停的功能保持暂停。各平台的注册位置如下。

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

## 日志与配置

```text
~/Peerfold/server/log.txt
~/Peerfold/server/config.json
~/Peerfold/server/tls.crt        # server 自签证书
~/Peerfold/server/tls.key
~/Peerfold/server/enroll.key     # 登录码里的登记密钥
~/Peerfold/server/tokens.json    # 每台机器的 token（只存 SHA-256）

~/Peerfold/clients/<名字>/config.json
~/Peerfold/clients/<名字>/log.txt
~/Peerfold/mount/config.json
```

配置、token 和日志均为 0600；Windows 下依赖用户目录 ACL。后台启动时登录码会出现在 server 日志里，日志本身也不要外发。

`chunk_size`（或 `--chunk`）是读单位基准，实际会按 RTT 在 256 KiB–1 MiB 间调整；`buffer_limit` / `buffer_total` 控制读缓存。`exclude` 是绝对路径列表。

Windows 上是 `C:\Users\你\Peerfold\server\log.txt` 这种形式。日志记录每次 list / read / write / mkdir / rename / remove / 文件变化推送，并带有耗时和字节数（例如 `mount: read ... took=... bytes=...`、`server: read ... took=...`、`client: read ... took=...`），可以直接对比慢在网络请求、server 转发还是 owner 读盘。

## 维护与卸载

打开 peerfold，在主菜单选择「维护与卸载」，可清理日志、重置设置、卸载或检查环境。菜单会先提示停止本机功能。也可直接运行维护工具，每次变更前会列出具体路径并确认。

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

## 开发与测试

源码职责与跨平台扩展说明见 [ARCHITECTURE.md](./ARCHITECTURE.md)。
所有测试统一存放在 `tests/<模块>/`，从仓库根目录执行：

```sh
go run ./tools/test -count=1 -timeout=120s ./...
```

Linux 完整测试需要 FUSE3 编译依赖，并附加 `-tags=fuse3`。
测试入口、筛选方式与外置测试的说明见 [tests/README.md](./tests/README.md)。

## License

MIT
