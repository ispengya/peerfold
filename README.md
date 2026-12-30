# Peerfold

**多台主机，一个本地磁盘。你和 AI Agent 都能直接读写远程文件。**

Peerfold 把 Linux、macOS 和 Windows 上的共享文件夹挂载到同一个 `Peerfold Drive`。它自动同步目录结构和文件变化，按需读取内容，保存时写回原主机。即使项目分散在几台电脑上，也不用先把它们复制到一起。

[下载最新版](https://github.com/ispengya/peerfold/releases/latest) · [快速开始](#快速开始) · [Agent 使用指南](./docs/agents.md) · [系统架构](#系统架构) · [全部文档](./docs/README.md)

![Linux 的 api、MacBook 的 web 和 Windows 的 docs 挂载在同一个 Peerfold Drive 下。本机 Agent 可以读取接口定义，修改前端代码并更新文档。](./assets/readme/workspace.svg)

## 在一个目录里访问多台主机

每台主机可以共享多个目录。打开挂载盘，第一层是设备名，第二层是共享名。即使两台机器都有名为 `docs` 的目录，文件也各自在自己的路径下。

- **浏览和搜索**　在 Finder、资源管理器或终端里按设备浏览。用编辑器同时打开多个共享目录，就能跨项目查找一个接口的定义和调用位置。
- **同步变化**　在 Linux 上新建文件，挂载盘会收到变化通知。从挂载盘中修改、重命名或删除这个文件，Linux 主机会对原文件执行相应操作。
- **按需读取**　挂载时先同步文件列表和属性。浏览目录无需下载整份项目，打开文件时再取内容。原主机离线后，对应目录会从挂载盘中消失。

## 让本机 Agent 跨主机改代码

后端、前端和文档分别放在三台机器上。把下面三个目录加入本机 Agent 的工作区，它就能用已有的文件工具跨主机搜索、比较和修改代码。

```text
Peerfold Drive/
├── linux/api/openapi.yaml     # Linux 主机上的接口定义
├── macbook/web/client.ts      # MacBook 上的前端请求代码
└── win/docs/api.md            # Windows 主机上的接口文档
```

例如，后端刚改了分页参数，可以把这条指令交给 Agent。

> 读取 `linux/api/openapi.yaml`，检查用户列表接口的分页参数。对照 `macbook/web/client.ts` 和 `win/docs/api.md`，列出不一致的地方。等我确认后，修改前端请求和文档里的示例，保留接口定义不变。最后列出改动的文件和差异。

保存后，MacBook 上的前端项目和 Windows 上的文档就已更新。Agent 仍在工作站运行，终端命令也在工作站执行。Peerfold 隐藏各层级的 `.git`，请在各自的共享主机上用 `git diff` 检查改动并提交。

### 用 CLI 读写远程文件

能调用终端的 Agent 和脚本也可以直接连接 Peerfold 服务端。在本机用 `peerfold mount` 完成首次登记后，以下命令会复用挂载凭据，卸载磁盘后仍可使用。

```sh
peerfold ls                                     # 列出在线共享主机
peerfold ls linux/api                           # 查看接口目录
peerfold cat linux/api/openapi.yaml              # 读取 Linux 上的文件
peerfold put --exclusive win/docs/changes.md < ./changes.md
```

最后一条把本机已有的 `changes.md` 写到 Windows 共享目录。`--exclusive` 会在同名文件已存在时拒绝写入。更多命令见 [CLI 参考](./docs/cli.md#远程文件操作)，访问范围设置见 [Agent 使用指南](./docs/agents.md#控制访问范围)。

## 快速开始

### 1. 安装 Peerfold

从 [GitHub Releases](https://github.com/ispengya/peerfold/releases/latest) 下载对应平台的安装包。只有负责挂载的电脑需要挂载驱动。

| 平台 | 下载与启动 | 挂载驱动 |
| --- | --- | --- |
| macOS 13+ · Apple 芯片 | 打开 `.dmg`，将 Peerfold 拖入「应用程序」 | 系统内置 NFSv4 |
| Windows 10 / 11 · x64 | 运行以 `-setup.exe` 结尾的安装器，从开始菜单启动 | [WinFsp](https://winfsp.dev/) |
| Linux · amd64 / arm64 | 解压 `.tar.gz`，运行 `sh ./start.sh`。安装到本机用 `sh ./install.sh` | FUSE 3 |

各平台包名及首次启动说明见[下载安装](./docs/usage.md#下载与安装)和[桌面版说明](./docs/desktop.md)。

### 2. 创建网络

选一台能保持在线的电脑，选择「创建新网络」。复制以 `peerfold://join?` 开头的完整连接信息。它包含登记凭据，只发给可信设备的使用者。这台电脑也可以同时共享目录或挂载磁盘。

### 3. 在各台主机上共享目录

选择「加入已有网络」，粘贴连接信息，选择「共享本机文件夹」。例如在 Linux 上把 `/srv/api` 共享为 `api`，设备名设为 `linux`。其他电脑重复这一步即可。共享前可以[排除密钥、依赖和构建目录](./docs/desktop.md#排除共享内容)。

### 4. 在工作电脑上挂载

加入同一网络，选择「挂载网络磁盘」。打开用户主目录下的 `Peerfold Drive`，进入 `linux/api` 就可以访问刚才的共享。可以在共享主机上新建一个测试文件，从挂载盘打开并保存改动，再回到原主机确认。

## 系统架构

共享端和挂载端分别连接服务端。服务端维护在线目录索引，文件内容经它转发，最终由持有文件的主机执行读写。同一台电脑可以兼任多个角色。

![多个 client 发布目录变化，server 聚合索引并转发请求。mount 将共享呈现为本地磁盘，CLI 也可直接通过 server 读写文件。](./assets/readme/architecture.svg)

| 角色 | 职责 |
| --- | --- |
| `client` 共享端 | 扫描选定的本地目录，监听变化，执行读取、写入、重命名和删除 |
| `server` 服务端 | 汇总各主机的目录索引，转发请求和变化通知，不持久保存文件内容 |
| `mount` 挂载端 | 将索引呈现为本地文件系统，缓存读过的内容，收到变化通知后更新视图 |

### 保存文件时发生了什么

编辑器保存 `macbook/web/client.ts` 时，挂载端将写入请求交给服务端。服务端按设备名找到 `macbook`，由它把内容写入 `web` 对应的本地目录。共享端确认后，服务端更新索引并通知挂载端。检测到版本冲突时，挂载会拒绝覆盖，请先[核对恢复副本](./docs/cli.md#写入冲突与恢复)。

默认连接使用 TLS 1.3。首次登记时固定服务端证书，随后使用本机保存的凭据重连。服务端可以看到文件名和转发的内容，部署时需要信任这台主机。详见[架构与开发](./docs/development/architecture.md)和[安全说明](./docs/security.md)。

## 使用边界

- **网络与权限**　面向可信局域网。已登记的访问端能读写该网络的全部共享。请限制共享范围，同时在 Agent 的工具设置里限制可访问路径，避免将服务端直接暴露到公网。
- **挂载与在线状态**　每个网络可有多台共享主机，同一时间只允许一台电脑挂载。访问文件时服务端和对应的共享端都要在线。同一台电脑可以把不同网络挂载到不同目录。
- **数据与性能**　修改和删除直接作用于原文件。Peerfold 不提供离线副本或备份。挂载保存时按整文件写回，频繁改写大文件的网络开销较高。详见[读写与缓存](./docs/cli.md#性能与当前边界)。

## 开发与测试

源码构建需要 Go 1.27+ 和[平台编译依赖](./docs/cli.md#从源码安装与构建)。在仓库根目录使用统一测试入口运行测试。Linux 完整测试需要 FUSE 3 开发包，并在命令中加上 `-tags=fuse3`。

```sh
go run ./tools/test -count=1 -timeout=120s ./...
```

[文档中心](./docs/README.md) · [桌面端构建](./docs/development/desktop.md) · [测试说明](./docs/development/testing.md) · [发布说明](./docs/release-notes.md)

## License

MIT
