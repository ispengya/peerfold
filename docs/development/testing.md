# 测试

[文档目录](../README.md) · [项目首页](../../README.md)

所有测试源码统一存放在 `tests/<模块>/`，生产目录 `cmd/`、`internal/` 中不放测试文件。

从仓库根目录运行：

```sh
go run ./tools/test
go run ./tools/test -race ./...
go run ./tools/test ./internal/vfs -run TestSession -count=1
```

参数会原样传给 `go test`，包括包选择、`-run`、`-count`、`-timeout`、`-c` 等。
Linux 挂载适配器仍需 FUSE3 编译依赖，运行全量测试时使用 `-tags=fuse3`。
`vfs` 核心不依赖 FUSE，可单独测试。

[`tests/packages.json`](../../tests/packages.json) 记录测试分组与被测包的对应关系。统一入口使用 Go 官方的
`-overlay` 功能，把测试源码映射到被测包的编译环境；不往生产目录生成文件，
也不为测试公开私有字段。现有白盒回归测试因此可以完整保留。

`tests/go.mod` 仅用于阻止根模块把测试素材当作独立业务包扫描。
直接执行根目录的 `go test ./...` 只会检查生产包构建，**不会运行这些集中存放的测试**；
执行完整测试应使用上述统一入口，不要在 `tests/` 下直接运行 `go test`。

新增测试文件放到对应分组，保留原始包名、`_test.go` 文件名和平台构建条件。
新增分组时同时更新 [`tests/packages.json`](../../tests/packages.json)。跨模块流程测试放 `tests/e2e/`，真实驱动挂载测试放 `tests/mount/`。

## macOS 实机验收

在仓库根目录执行 ./tests/nfs4/run.sh 或 ./tests/nfs4/run.sh -race。需要 Go、Git、Node、npm、JDK 17 和 Maven。脚本使用正式依赖和挂载入口，在 /private/tmp 创建隔离的临时共享，结束时卸载。日志和构建样本保留在测试输出给出的目录。npm 使用本地包，Maven 首轮会下载插件。

- 万文件缓存测试检查同尺寸保留 mtime 的改写、已打开描述符、长度变化、负查询、删除重建、目录移动和时间戳。
- 万文件 Git 测试检查真实 uid/gid、ctime、inode、挂载端隐藏 .git、共享端识别代码修改及仓库完整性。
- 写入测试核对分段写、随机覆盖、截断、执行位、中文和空格路径、原子替换、断线重连与外部卸载。
- 构建测试覆盖软硬链接、300 文件 npm 离线安装和重装、Maven 全量和增量构建及 JAR 执行。

只运行一项可用 ./tests/nfs4/run.sh -run TestDarwinNFS4GitHidden。常规测试不创建真实挂载。详见 [Mac 挂载记录](../reports/macos-fskit-issues.md)、[Git 元数据副本](../reports/git-metadata.md)及[性能与一致性](../reports/metadata-performance.md)。

## 共享层批量读写与故障注入

统一入口会运行[批量读写测试](../../tests/e2e/shared_workload_test.go)。单独压测时可在仓库根目录运行以下开发测试。

```sh
PEERFOLD_BULK_FILES=1000 go run ./tools/test -count=1 -v -run 'TestBulkConditionalEdits|TestConcurrentAttributeBatches|TestConcurrentMountRevalidation' ./internal/e2e
```

文件数为每组数量，范围 1 至 10,000，默认 100。每组使用独立的临时目录、共享端、服务器和连接池。8 个工作线程修改文件，逐个同步、关闭并从共享端磁盘读回核对。日志记录整批用时、单文件 P50 和 P95、增量正文大小、合并的目录同步次数。属性复核另测连接池请求数和挂载核心实际并发读取结果。

- [保存冲突和断线重连](../../tests/e2e/bulk_edit_test.go)覆盖直接保存、截断、临时文件替换、可读写句柄完整读取后关闭、父目录改名和重连后的草稿。
- [回包丢失与增量输入校验](../../tests/e2e/shared_workload_test.go)在真实写入完成后丢弃返回值，检查回执确认后文件增长及缩短的可见性、原机再次编辑和属性查询失败。还验证非法增量不会发布。
- [真实挂载保存冲突](../../tests/mount/save_conflict_darwin_test.go)通过 macOS NFSv4 检查目录改名后的旧草稿，以及写入回包丢失后在同一句柄继续追加。
- [中断恢复](../../tests/vfs/journal_test.go)让子进程写完待确认记录后退出，检查启动导出、重复启动、正文损坏和不重放。
- [目录同步](../../tests/client/sync_queue_test.go)注入阻塞和同步失败，检查确认时机、错误传播、目录和屏障边界。

结果解读和平台范围见[共享层批量读写验证](../reports/shared-bulk-commits.md)。

## 异常中断与恢复

使用独立共享和测试进程。先完成平台准备，Windows 安装 WinFsp，Linux 安装 FUSE3 运行库、头文件、C 编译器，设置 `export GOFLAGS=-tags=fuse3`。以下命令从仓库根目录运行，Windows 可直接使用 PowerShell。支持竞态检测的环境再加 `-race`。

```sh
go run ./tools/test -v -count=1 -run 'TestInterrupted|TestRecoveryExportFailure|TestConcurrentRecoveryExportsOnce|TestSpoolWriteError|TestFailedRecovery|TestLostCommitReply|TestGroupedDirectorySyncBoundaries|TestSyncWaitEndsCollection|TestConditionalAppend|TestAppendSnapshot' ./internal/vfs ./internal/e2e ./internal/client
```

1. [进程中断测试](../../tests/e2e/interruption_test.go)用 3 MiB 草稿覆盖 8 字节原件。分别在发完第一帧、共享端提交完成但 VFS 尚未收到确认时终止一个测试子进程。每个时点轮换挂载端、共享端、服务端，重启两次并检查原件及副本。快照复制阶段另按 [P0-3-01](../reports/todo/P0-3-01.md) 的断点步骤执行。应用层再用真实挂载追加两段不同标记，逐次同步，核对磁盘内容与每次保存返回值。丢回包可复用 [loseReply](../../tests/e2e/shared_workload_test.go) 在 Commit 返回成功后注入一次 EOF，分别保持原件不变、在核对前修改原件。
2. [暂存与恢复测试](../../tests/vfs/journal_test.go)覆盖暂存、写记录及导出中断。另检查记录头截断、正文截断与等长损坏，要求保留损坏记录。完整待确认记录只能导出完整草稿。修改共享端原件后再次启动，必须保留新版。
3. [真实挂载磁盘满测试](../../tests/mount/full_disk_test.go)只在 `PEERFOLD_TEST_SMALL_VOLUME` 指向一次性可写小卷时运行。预留 32–64 KiB 可用空间，其他目录保持充足。Windows 使用独立 VHDX，Linux 使用可写的 48 KiB tmpfs，macOS 使用独立磁盘镜像。严禁填满系统盘或工作盘。测试会轮流将恢复目录、共享端目标和暂存目录放到小卷，在真实挂载中写 256 KiB，记录 Write、Sync、Close，卸载后比对原件。目标盘满时还要有且只有一份完整恢复副本。检查日志确实出现空间不足，挂载失败或跳过不能算通过。

```sh
go run ./tools/test -v -count=1 -run '^TestFullDiskMount$' ./internal/mount
```

4. 清除测试变量并卸载小卷。Linux 核对 `findmnt`，Windows 核对挂载点和进程，确认能重新挂载。用两台可丢弃的虚拟机执行 [异常重启与断电模拟](../reports/todo/P0-3-05.md)，记录原件、临时文件、恢复目录及校验结果。平台报告分别记录真实驱动结果和公共层结果。
