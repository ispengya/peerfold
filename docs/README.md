# Peerfold 文档

[项目首页](../README.md) · [下载最新版](https://github.com/ispengya/peerfold/releases/latest) · [发布说明](./release-notes.md)

## 使用 Peerfold

| 我想做什么 | 从这里开始 |
| --- | --- |
| 从一个磁盘访问多台电脑的文件 | [下载安装](./usage.md#下载与安装) · [创建网络和挂载](./usage.md#首次设置) · [挂载驱动](./usage.md#挂载驱动) |
| 让 Agent 读代码、改文件、写报告 | [用挂载目录或 CLI 操作远程文件](./agents.md) |
| 在 Mac 或 Windows 管理共享 | [桌面版](./desktop.md) · [排除敏感文件和依赖目录](./desktop.md#排除共享内容) |
| 在 Linux 上运行或编写脚本 | [CLI 参考](./cli.md) · [远程文件命令](./cli.md#远程文件操作) · [登录自启](./usage.md#常驻运行与开机自启) |
| 确认谁能读写，或排查保存失败 | [安全与权限](./security.md) · [写入冲突与恢复](./cli.md#写入冲突与恢复) · [日志与配置](./cli.md#日志与配置) |
| 更新或移除 Peerfold | [桌面版更新](./desktop.md#检查更新) · [维护与卸载](./usage.md#维护与卸载) |

## 开发与测试

- [现阶段改造总则](./development/mount-principles.md) · Agent 批量读写的一致性和性能验收
- [架构与开发](./development/architecture.md) · [源码构建](./cli.md#从源码安装与构建) · [桌面端构建与发布](./development/desktop.md) · [测试说明](./development/testing.md)
- [挂载与读写机制](./cli.md#性能与当前边界) · [macOS 挂载实测](./reports/macos-fskit-issues.md) · [配图说明](./development/illustration.md)

## 历史测试记录

以下数据对应各篇记录中的版本和环境。当前版本固定隐藏 `.git`，Git 命令请在共享端运行。

- [共享路径性能复测](./reports/shared-performance.md) · [NFSv4 数据一致性检查](./reports/post-refactor-consistency.md)
- [元数据性能与一致性](./reports/metadata-performance.md) · [Git 元数据验收](./reports/git-metadata.md)
