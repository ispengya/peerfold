# CLI 参考

[返回首页](../README.md) · [使用指南](./usage.md) · [安全说明](./security.md)

以下命令用于分别控制服务端、共享端和挂载端。运行不带参数的 `peerfold` 可进入中文菜单；菜单操作见[使用指南](./usage.md)。示例假设 `peerfold` 已在 PATH 中，从解压目录运行时，macOS/Linux 使用 `./peerfold`，Windows 使用 `.\peerfold.exe`。

## 启动 server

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

## 共享目录

在每台要共享目录的机器上安装后执行：

```sh
peerfold client
```

首次运行会询问登录码、client 名字、server 地址和要共享的目录。粘贴 server 打印的那行即可；名字会成为聚合树的顶层目录，默认是主机名。默认建议的分享目录统一为用户主目录下的 `Peerfold/shares/<名字>`，直接回车接受即可。已有共享沿用保存的路径。连接成功后，配置里保存的是这台机器自己的 token，之后再启动不会询问登录码。

可以重复 `--share NAME=PATH` 共享多个目录，用 `--exclude PATH` 跳过 `node_modules`、`.git`、`dist` 等目录。

## 挂载聚合树

首次挂载时，程序会检查本机驱动。缺少驱动时，按提示安装后重新运行 `peerfold mount`，已保存的配置会继续使用。

- macOS：使用 macOS 15.4+ 与最新版 [macFUSE](https://macfuse.github.io/)，挂载固定使用 FSKit 用户态后端。在「通用 → 登录项与扩展 → 文件系统扩展」中启用 macFUSE，保留默认启动安全策略。较旧 macOS 可运行服务端和共享。
- Windows：安装 [WinFsp](https://winfsp.dev/)。
- Linux：安装 FUSE 3（Debian / Ubuntu 可运行 `sudo apt install fuse3`），确认可以访问 `/dev/fuse`。

在要挂载的机器上安装后执行：

```sh
peerfold mount
```

首次运行询问登录码、server 地址和挂载点；之后从 `~/Peerfold/mount/config.json
~/Peerfold/mounts/<编号>/config.json  # 其他网络的独立挂载配置` 读取。新配置默认挂载到用户主目录下的 `Peerfold Drive`，已有配置沿用保存的路径。Linux 和 macOS 上挂载点不存在会自动创建，已存在时必须为空；Windows 上由 WinFsp 创建目录。

client 和 mount 各自独立启动：一个只负责共享本地目录，一个只负责挂载聚合树。

## 直接带参数启动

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

桌面端的通配符排除规则保存在客户端配置的 exclude_patterns 中，按共享名称分组。例如共享名称为 projects 时，可添加以下配置：

    "exclude_patterns": {
      "projects": ["**/node_modules", "**/.next", "**/*.log", "apps/*/dist"]
    }

规则相对于对应共享根目录，区分大小写。* 不跨目录，? 匹配一个字符，独立一层的 ** 跨零个或多个层级，匹配目录时排除整个子树。扫描、监听和远程文件操作使用相同规则。保存配置后重启该共享客户端生效。原有 --exclude 和 exclude 列表仍按具体路径处理，不解释通配符。

## 从源码安装与构建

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

macOS 桌面端构建见[桌面端说明](../desktop/README.md)；CLI 手工编译方式见下文。

CLI 本地打包示例：`python3 packaging/build.py darwin-arm64`。输出目录是 `.artifacts/release/`。GitHub Actions 中的 **Release packages** 可以手动构建，推送语义化版本标签（如 `v1.2.0-preview.1`）后会发布 M 系列 Mac 桌面 DMG、五个平台的 CLI 包和 `SHA256SUMS`；macOS 仅提供 ARM64。桌面端发布步骤见[桌面端说明](../desktop/README.md#构建-dmg-与发布)。

### 手工编译

Linux 编译要带 fuse3 标签（脚本已处理）：

```sh
# Debian/Ubuntu
sudo apt install libfuse3-dev gcc fuse3
# RHEL / OpenCloudOS 系
sudo dnf install fuse3-devel gcc fuse3

go build -tags=fuse3 -o peerfold ./cmd/peerfold
```

macOS 在安装上述编译依赖后执行：

```sh
go build -o peerfold ./cmd/peerfold
```

Windows 在 PowerShell 中执行：

```powershell
go build -o peerfold.exe ./cmd/peerfold
```

多个网络可以在本机分别挂载到独立目录，每个服务端同时只允许一个挂载端。桌面端在加入网络时选择挂载；命名挂载保存于 mounts/<编号>，可用 peerfold stop mount <编号> 单独停止，peerfold stop all 会停止全部已保存挂载。
