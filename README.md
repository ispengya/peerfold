# peerfold

**多台电脑的文件夹，一个访问入口。**

将 Linux、macOS 和 Windows 上的共享目录汇聚到本地挂载目录，使用熟悉的文件管理器访问和修改。文件始终保存在原设备。

[下载 CLI](https://github.com/ispengya/peerfold/releases/latest) · [Mac / Windows 桌面预览](./desktop/README.md) · [快速开始](#快速开始) · [使用文档](#文档)

![MacBook 的 docs 和 Linux 的 projects 按设备名汇聚到 Peerfold Drive，文件仍保存在各自设备上](./assets/readme/overview.png)

## 为什么用 peerfold

- **一个目录访问多台电脑**：按「设备名 / 共享名 / 文件」浏览，每台设备可以共享多个目录。
- **直接读写原文件**：通过文件管理器或终端打开、编辑、新建和删除，无需先手动复制到本机。
- **跨平台连接，一次登记**：三种系统可以混用；默认 TLS 1.3，首次连接登记后保存本机凭据。

## 适用范围与当前限制

适合在可信局域网内，让个人的多台电脑或相互信任的设备集中访问文档、代码等小文件。

| 事项 | 当前行为 |
| --- | --- |
| 网络与权限 | 面向可信局域网；已登记的访问端可以读写全部共享。细粒度授权、凭据过期与撤销命令尚未实现，勿直接暴露到公网 |
| 原文件 | 远程修改和删除会作用于原文件；不提供备份或离线副本 |
| 文件大小 | 当前面向 **10 MB 以内**的文件；挂载写入缓冲为 16 MiB，更大的文件可能写入失败 |
| 挂载数量 | 每个网络同时允许 **一台电脑挂载**，可以有多台电脑共享目录 |
| 在线要求 | 服务端和所访问文件的共享端需要在线；共享端下线后，对应目录从挂载树中消失 |

安全机制与未实现能力见[安全说明](./guides/security.md)，缓存和读写参数见 [CLI 参考](./guides/cli.md#性能与当前边界)。

## 快速开始

### 1. 选择使用入口

| 平台 / 用途 | 入口 |
| --- | --- |
| macOS 桌面（M 系列） | 在 [Releases](https://github.com/ispengya/peerfold/releases) 下载 `peerfold-desktop-<版本>-darwin-arm64-preview.dmg`，拖入「应用程序」；安装要求见[桌面端说明](./desktop/README.md#下载与安装) |
| Linux | [下载 CLI 包](https://github.com/ispengya/peerfold/releases/latest)，完整解压后运行 `sh ./start.sh`；安装到本机使用 `sh ./install.sh` |
| Windows 桌面（x64） | 在 [Releases](https://github.com/ispengya/peerfold/releases) 下载 `peerfold-desktop-<版本>-windows-amd64-preview-setup.exe`，运行安装器；挂载另需 WinFsp，详见[桌面端说明](./desktop/README.md#下载与安装) |
| macOS / Windows CLI | 完整解压对应平台的 CLI 包，运行 `./peerfold` 或 `.\peerfold.exe`；用于开发与自动化，无安装或启动脚本 |

预编译 CLI 包包含主程序与维护工具，无需 Go 或编译器。Windows 桌面安装包尚待完善。包名与 CPU 架构对照见[下载与安装](./guides/usage.md#下载与安装)。

### 2. 创建网络

在一台保持在线的电脑上打开 peerfold，选择「创建新网络」。这台电脑将运行服务端，也可以同时共享文件夹或挂载网络磁盘。

复制服务端提供的完整连接信息（以 `peerfold://join?` 开头），供其他电脑加入。连接信息包含登记凭据，请只发给可信设备的使用者。

### 3. 加入网络并共享文件夹

在存放文件的电脑上打开 peerfold，选择「加入已有网络」，粘贴完整连接信息，再选择共享本机文件夹并指定目录。

重复此步骤即可加入更多共享设备。文件留在原设备，设备名称与共享名称会成为挂载树中的目录名。

### 4. 在一台电脑上挂载

在需要集中访问文件的电脑上加入同一网络，选择访问其他电脑的文件；也可以选择共享并挂载。

只有挂载端需要文件系统驱动：macOS 使用 macOS 15.4+ 与 macFUSE，Windows 使用 WinFsp，Linux 使用 FUSE 3。安装和启用方式见[挂载驱动](./guides/usage.md#挂载驱动)。

新配置默认挂载到用户主目录下的 `Peerfold Drive`。打开后即可按设备浏览共享目录：

```text
Peerfold Drive/
├── macbook/
│   └── docs/
│       └── notes.md
└── linux/
    └── projects/
        └── main.go
```

菜单的恢复、暂停、登录自启与卸载说明见[使用指南](./guides/usage.md)。需要分别启动各个角色或编写脚本时，参阅 [CLI 参考](./guides/cli.md)。

## 工作原理

peerfold 由三个独立角色组成，同一台电脑可以兼任多个角色。共享端和挂载端分别连接服务端，文件请求经服务端转发到原设备执行。

```mermaid
flowchart LR
    A["client · MacBook<br/>共享 docs"] <-->|TLS 1.3| S["server<br/>聚合索引 · 转发请求"]
    B["client · Linux<br/>共享 projects"] <-->|TLS 1.3| S
    S <-->|TLS 1.3| M["mount<br/>本地 Peerfold Drive"]

    classDef peer fill:#f6f8f5,stroke:#9fbba9,color:#20372f
    classDef server fill:#e3ede2,stroke:#087664,color:#20372f
    class A,B,M peer
    class S server
```

- **server（服务端）**：保存全局索引并转发请求，不持久保存文件内容；可以看到转发的文件名与内容。
- **client（共享端）**：发布本机目录并执行文件操作，文件存放在这里。
- **mount（挂载端）**：把在线设备的共享目录呈现为本地文件夹，通过缓存和变化通知更新视图。

首次连接通过登录码固定服务端证书并取得独立 token，之后使用已保存的凭据连接。登记流程见[安全说明](./guides/security.md#连接与登记)。

## 文档

| 文档 | 内容 |
| --- | --- |
| [使用指南](./guides/usage.md) | 下载、首次设置、驱动、跨平台使用、自启、维护与卸载 |
| [CLI 参考](./guides/cli.md) | 角色命令、状态查询、读写参数、日志、配置、源码构建 |
| [Mac / Windows 桌面预览](./desktop/README.md) | 桌面端构建、窗口与菜单栏／托盘操作、预览版限制 |
| [安全说明](./guides/security.md) | 信任模型、登记机制、凭据保管与当前安全边界 |
| [架构与开发](./ARCHITECTURE.md) | 源码职责、模块边界、生命周期与平台扩展 |
| [测试说明](./tests/README.md) | 测试入口、筛选方式与平台依赖 |

## 开发与测试

源码构建需要 Go 1.27+ 以及对应平台的编译依赖，详见[源码安装与构建](./guides/cli.md#从源码安装与构建)。在仓库根目录运行测试：

```sh
go run ./tools/test -count=1 -timeout=120s ./...
```

Linux 完整测试需要 FUSE3 编译依赖，并附加 `-tags=fuse3`。更多验证方式见[测试说明](./tests/README.md)。

## License

MIT
