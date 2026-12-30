# NFSv4 重构后的数据一致性检查

[文档目录](../README.md) · [项目首页](../../README.md)

本轮以 7363351 为起点。测试机为 Apple M4，macOS 27.3，Go 1.27.0。网络测试使用本机 TCP 回环。重点检查保存后磁盘保留哪一版、其他挂载何时可见，以及写入失败时能否找回内容。

## 已复现的故障与回归用例

| 操作 | 修复前的现象 | 现在的检查 |
| --- | --- | --- |
| 两个可写句柄分别打开外部修改前后的文件，再用临时文件替换 | 有时新句柄的版本掩盖了旧句柄的冲突 | 拒绝不一致的版本。原文件和临时文件都保留，关闭旧句柄后可显式重试。见 TestEditorRenameCannotOverwriteChangedOpenTarget |
| 共享端删除文件，挂载仍持有旧索引 | 可写打开成功，截断把文件重新建成了空文件 | 已存在文件的打开和截断遇到空版本返回 ENOENT。见 TestStaleReplicaCannotRecreateDeletedFile |
| 一次读取 1 MiB，第一块返回后替换内容并送达失效通知 | 首字节来自旧版，末字节来自新版 | 已绑定句柄检查读取前后的缓存版本。最多尝试三次，持续失效返回 EIO。见 TestReadCannotCombineChunksAcrossInvalidation |
| 目录改名的事件和请求确认以不同顺序到达 | 可能清空新子树，或从旧路径查到子项 | 验证两种顺序下的属性、目录列表和子项。见 TestReplicaRenameDeliveryOrder 和 TestRenameAckAfterWatcherMove |
| 一个通知窗口内删除再新建同名目录 | 旧子项可能残留，或新子项先于父目录出现 | 先移除旧目录，再依次发布新父目录和子项。见 TestReplaceDirectoryInSingleWindow |
| 三个硬链接删掉一个，未开启共享端监听 | 服务端仍显示三个链接，最后剩下的文件可能一直无法写入 | 验证服务端和两份副本的计数，并在第二个挂载上重新可写打开。见 TestUnlinkReplicatesSurvivingLinkCount |

另用两个独立的 VFS 挂载实例、独立连接池和恢复目录同时保存同一文件。TestConcurrentMountSavePreservesBothVersions 要求恰好一方成功，磁盘和两端重新读取的内容均等于成功方的字节，失败方恢复目录的 content 等于其完整编辑。该用例未启动共享端监听，以验证写入确认自身能够传播变化。

重连会清理旧连接的临时视图并隔离未保存的句柄。生产监听连接发送失败后会断开，防止最后一次通知丢失后一直读旧副本。快照增加可选条目数，旧发送方未提供条目数时仍可读取。事件与快照都按实际编码长度限制帧大小。

## 实测结果

真实 macOS NFSv4 挂载套件耗时 29.19 秒。万文件仓库连续三次 git status 为 595、484、486 毫秒，干净工作区 6 次 Trace2 观测的 refresh/sum_scan 均为 0。npm 离线本地包测试耗时 6.71 秒，Maven 清理打包和增量构建测试共 8.35 秒。仅用已打开的描述符轮询读取，新内容在 58.2 毫秒后可见。删除后同名重建的身份和内容在 70.1 毫秒后可见。

万真实文件的 TCP 测试预先读取旧内容，再从共享端写入，等待挂载端属性与已打开句柄的内容同时更新。20 个样本的 P50 为 52.24 毫秒，测试程序报告的 P95 和最大值均为 52.87 毫秒。程序取排序后下标 19 作为 P95。该测试不含内核缓存，默认通知合并窗口为 50 毫秒。

| 测量对象 | 修改前 | 修改后 |
| --- | ---: | ---: |
| 10 万文件压缩 TCP 快照 | 116.1 ms | 96.9 ms |
| 100 万文件压缩 TCP 快照 | 1.467 s | 1.296 s |
| 百万文件快照期间进程累计分配 | 3311.83 MiB | 1436.28 MiB |
| 百万文件快照 GC 后堆增量 | 289.45 MiB | 289.34 MiB |
| 百万文件副本应用 512 条更新 | 251 µs | 356 µs |
| 10 万文件 VFS 单文件改名 | 2.518 ms | 1.117 µs |
| 10 万条监听记录中删除并重新加入 512 个文件 | 743.5 ms | 24.2 µs |

快照使用合成元数据、真实压缩 TCP，排除磁盘扫描。累计分配包含同一测试进程的服务端和挂载端，不能当作峰值内存。规模测试为单轮观测，增量更新增加了对旧目录的识别，实测多耗时约 0.1 毫秒。最后两行为三轮微基准的中位数，改名使用模拟后端，监听测试只更新内存记录，两者均不含实际文件操作和网络。普通文件改名不再复制整棵树，普通文件删除不再逐个遍历全部监听记录。

## 保证范围与剩余风险

- 本地外部写入与通知送达之间仍有窗口。分块读取只能对已观察到的失效作出反应。跨多次读取没有固定的文件快照。
- 条件写按内容摘要和长度校验。相同内容的删除重建无法仅凭该版本区分。共享端其他程序也不受 Peerfold 内部发布锁约束，最终版本比较和文件替换之间仍可能有外部修改。
- 硬链接计数同步依赖已索引的设备号、inode 和别名。多链接文件的别名查找会扫描索引，外部操作仍依赖监听与周期校正。读取硬链接的授权仍在共享端重新检查。
- 未实测跨机弱网、断电恢复、Windows WinFsp 或 Linux FUSE 挂载。Windows 进行了全量交叉编译，Linux 进行了核心包交叉编译。

## 后续性能优化待办

针对下列历史基线和大目录同步的实现、对照数据与平台验证范围，见[共享路径性能复测](shared-performance.md)。

以下基线来自提交 57d9abe 的本机补测。使用单个 macOS NFSv4 挂载，挂载端独立运行，共享端与服务端共用另一个进程。CPU 以单核为 100%，峰值按约 100 毫秒的窗口统计。常驻内存（RSS）每 10～13 毫秒采样一次。

- [ ] **Git 扫描**。万文件仓库连续四次执行 `git status`，挂载进程每次平均 CPU 为 130%～155%，短时峰值 183%，空闲时约 1%。用 pprof 定位重复查询和分配热点，对比优化前后的 CPU 时间与命令耗时。
- [ ] **大文件传输**。首次读取 256 MiB 随机数据时，挂载端平均 CPU 为 120%，共享端与服务端合计为 240%。对比可压缩和不可压缩数据，检查压缩、预读及重复传输的开销，复测时校验文件内容。
- [ ] **长时间内存占用**。挂载端 RSS 从 Git 操作后的约 40 MiB 升至大文件读取后的 136 MiB，空闲 8 秒后仍保持该值。短期驻留不足以判断泄漏。连续运行 30～60 分钟，交替读写不同文件、构建、重连和空闲，跟踪 RSS、GC 后堆大小、缓存占用、goroutine 和文件描述符，再决定是否调整缓存回收。
- [ ] **百万文件快照**。另一次合成测试中，包含测试数据、服务端索引和挂载副本的进程 RSS 峰值约 1.12 GiB。分进程测量快照生成、传输与安装各阶段的峰值，确认临时副本的开销。

优化后保留并发保存、分块读取、目录改名和断线恢复的一致性回归测试。Windows 真机数据单独记录。

## 复测命令

从仓库根目录执行。集中测试依赖 tools/test 的构建覆盖机制。

~~~sh
go vet ./...
go build ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./internal/{vfs,server,client,viewer,index}
go run ./tools/test -count=1 -timeout=3m ./...
go run ./tools/test -race -count=1 -timeout=3m ./...
go run ./tools/test -race -count=10 -run 'TestConcurrentMountSave|TestStaleReplicaCannot|TestEditorRename|TestUnlinkReplicates|TestReadCannotCombine|TestReplicaRenameDeliveryOrder|TestReplicaGapRetires|TestRetiredWriterCannot' ./internal/e2e ./internal/vfs
./tests/nfs4/run.sh
PEERFOLD_METADATA_SCALE=1 go run ./tools/test -p=1 -v -count=1 -timeout=5m -run 'TestMetadataReplicaScale|TestMetadataSnapshotTCPScale' ./internal/vfs ./internal/server
go run ./tools/test -p=1 -run '^$' -bench 'Benchmark(ReplicaFileRename|RememberFileDeletes)' -benchtime=500ms -count=3 ./internal/vfs ./internal/client
go run ./tools/test -v -count=1 -run 'TestE2ETenThousandFilesOwnerChangeVisibility|TestE2EMetadataReplicaAndAtomicGitLock' ./internal/e2e
~~~
