# Peerfold

**把多台电脑的共享文件夹挂载成一个本地磁盘，让你和 AI Agent 都能直接读写远程文件。**

在 Mac 上用编辑器改 Linux 主机的代码，或让 Windows 上的 Agent 读取两台电脑的文件。Peerfold 自动同步目录和文件变化，按需读取内容，保存时写回原设备。

[下载 Peerfold](https://github.com/ispengya/peerfold/releases/latest) · [快速开始](#快速开始) · [Agent 使用指南](./docs/agents.md) · [全部文档](./docs/README.md)

```mermaid
flowchart LR
    L["Linux 主机<br/>projects/main.go"] <--> D["Peerfold Drive"]
    M["MacBook<br/>docs/notes.md"] <--> D
    D <--> U["文件管理器 · 编辑器"]
    D <--> A["AI Agent"]
    classDef drive fill:#087664,stroke:#087664,color:#fff
    classDef endpoint fill:#f6f8f5,stroke:#9fbba9,color:#20372f
    class D drive
    class L,M,U,A endpoint
```

## 让 Agent 跨主机工作

把挂载盘里的两个共享目录授权给 Agent，就可以在一次对话中核对需求和代码。

> 对照 `macbook/docs/notes.md` 检查 `linux/projects/main.go`，把还没实现的需求列到 `macbook/docs/review.md`。保留原文件，如果报告已存在就停下来。

报告会出现在 MacBook 的 `docs` 文件夹里。能运行命令的 Agent 也可以在首次登记后通过 [Peerfold CLI](./docs/cli.md#远程文件操作) 读写文件，无需保持挂载。

## 快速开始

1. **创建网络**　在每台电脑上[安装 Peerfold](./docs/usage.md#下载与安装)。在一台常在线的电脑上选择「创建新网络」，复制连接信息。
2. **共享文件夹**　在存放文件的电脑上粘贴连接信息，加入网络并选择要共享的目录。可以加入多台电脑。
3. **挂载磁盘**　在你或 Agent 工作的电脑上加入同一网络并挂载，打开主目录下的 `Peerfold Drive`，按「设备名 / 共享名」访问文件。

每个网络同一时间只允许一台电脑挂载。访问时服务端和对应的共享设备需要在线。**修改和删除直接作用于原文件**，请只在[可信局域网](./docs/security.md)内共享必要的目录。

[桌面版](./docs/desktop.md) · [Linux CLI](./docs/cli.md) · [开发与测试](./docs/README.md#开发与测试) · MIT
