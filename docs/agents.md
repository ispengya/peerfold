# 让 AI Agent 操作远程文件

[文档目录](./README.md) · [首次设置](./usage.md#首次设置) · [安全说明](./security.md)

Agent 在本机运行。Peerfold 提供文件访问，命令仍在 Agent 所在的机器上执行。只要 Agent 能使用本地文件工具或终端，就可以选择下面一种方式。

## 用挂载目录

在运行 Agent 的电脑上挂载网络磁盘。假设 Linux 主机共享了 `projects`，MacBook 共享了 `docs`。把需要的目录加入 Agent 允许访问的工作区，路径以实际挂载位置为准。

```text
Peerfold Drive/
├── linux/projects/main.go
└── macbook/docs/notes.md
```

先让 Agent 只读核对需求，再决定是否写入。可以把下面两句话分两次发给它。

> 读取 `macbook/docs/notes.md` 和 `linux/projects/main.go`。按需求列出已实现和缺失的功能，标明对应的函数。只在对话里给出结果。

> 将刚才的结果新建为 `macbook/docs/review.md`。同名文件已存在就停止。保存后重新读取报告，核对内容并给我路径。

报告保存在 MacBook 的 `docs` 目录里。要修改代码，也可以让 Agent 编辑 `linux/projects/main.go`，在 Linux 主机上用 `git diff` 检查修改。Peerfold 会隐藏所有层级的 `.git`，提交和切换分支都在共享端进行。

## 用命令行

适合能运行终端命令的 Agent 和脚本。先在本机用 `peerfold mount` 完成一次登记。之后可卸载磁盘，下面的命令会复用已保存的挂载凭据。服务端和要访问的共享端仍需在线。

```sh
peerfold ls
peerfold ls linux/projects
peerfold cat macbook/docs/notes.md
peerfold cat linux/projects/main.go
```

让 Agent 将报告先生成到本机的 `review.md`，检查后再新建远程文件并回读。`--exclusive` 会在目标已存在时拒绝写入，省略它会覆盖同名文件。

```sh
peerfold put --exclusive macbook/docs/review.md < ./review.md &&
  peerfold cat macbook/docs/review.md
```

如果配置了多个网络，用 [`--config` 指定目标网络](./cli.md#远程文件操作)。Mac 和 Windows 的安装包提供桌面版，直接用挂载目录即可。

## 控制访问范围

- 已登记的访问端可以读写网络中的全部共享。只共享任务需要的子目录，提前[排除](./desktop.md#排除共享内容)密钥、`.env` 等敏感文件。使用云端模型时，还要确认哪些内容允许发送给模型服务。
- 在 Agent 的工具权限里限制可读写路径。只选择一个工作目录或口头要求只读，都不能代替权限控制。允许执行 Peerfold CLI 的 Agent 还可以绕过挂载目录直接访问共享。
- 修改和删除会影响原文件。覆盖或批量修改前先看差异并准备备份。遇到挂载保存冲突时，先[核对恢复副本](./cli.md#写入冲突与恢复)，避免用 `put` 强行覆盖。
