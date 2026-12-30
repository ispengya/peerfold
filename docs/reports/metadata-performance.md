# 元数据副本的性能和一致性实测

[文档目录](../README.md) · [项目首页](../../README.md)

新版 Mac 挂载的 gid 和缓存验收见 [NFSv4 实测](./macos-fskit-issues.md)。下文记录旧版 FSKit 和通用元数据层的历史测量。

测试环境：macOS 27.3、macFUSE 5.5.0 FSKit、本机回环 TCP、16 GiB 内存。
以下均是一次执行的观测值，不是跨机器网络基准，也没有测断电恢复。

## 真实 Git 和元数据层要分开看

真实 Git 测试默认构造 10000 个文本文件，另含执行文件和身份探针。大目录测试
按每目录 100 个文件布局并执行 git gc，以免大量 loose objects 耗尽 kqueue 文件
描述符。默认关闭逐条 FUSE trace，保留 Git Trace2 和卸载 IO 统计。不同布局、pack
状态和 trace 开关的实验不能直接当作只改变一个变量的性能对照。

| 测试 | A 本地首次 status | B 首次 status | B 第二/三次 | A 刷新 index 后 B 再查 |
| --- | ---: | ---: | ---: | ---: |
| 10000，gid 不同，无逐条 FUSE trace | 19.6 ms | 9.67 s | 649 / 370 ms | 359 ms；后续实际修改后出现 6.60 s 全量复核 |
| 10000，仅临时 fixture 的 gid 对齐 | 约 20 ms | 0.990 s | 384 / 407 ms | 419 ms |
| 50000，packed，无逐条 FUSE trace | 63.6 ms | 53.68 s | 2.88 / 1.61 s | 51.00 s |

同 gid 的对照仅修改独立临时 fixture 的所属组，未修改生产共享、现有 Git 配置，
也没有使用 core.checkStat=minimal。Trace2 中，不同 gid 的一万文件首次复核 10003
个内容；gid 对齐后，干净 status 的 refresh/sum_scan 为 0，实际修改后只复核 1 个。
整套一万文件验收的内容 RPC 分别为 10035 和 16（包括 .git 读取、预取及后续写入流程，
不是单条 status 的读次数）。两者目录 RPC 都是 0。

首次挂载端元数据同步：一万文件/10148 节点约 15–19 ms；五万文件/50548 节点约
71–73 ms。耗时数秒至几十秒的首次 status，主体是 Git 对不同 stat 属性的内容复核，
并非下载元数据树。新建 owner 的磁盘扫描、watch 注册不包含在这两个同步数字中。

早期一万文件、每目录 5 文件、开启逐条 FUSE trace 的运行：首次 15.45 s，其中
属性预检查 3.85 s，refresh 10.13 s（10003 个内容），目录扫描 1.31 s；热 status
1.70 s 时 refresh/sum_scan=0，目录扫描仍约 1.28 s。后续每目录 100 文件且关闭
trace 的热 status 约 0.37 s：不能把早期 1.70 s 作为所有布局的固定成本。

## 大规模元数据层

合成短路径节点，文件数另加 1% 的目录。TCP 测试走真实 server/viewer/压缩数据帧，
跳过 owner 磁盘扫描和 FUSE 驱动。

| 文件数 | 压缩回环 TCP 全树安装 | 新增常驻堆估计 | 100000 次 VFS Getattr | 全目录枚举 | 应用 512 项更新 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 10000 | 14.5 ms | 2.50 MiB | 48.8 ms | 3.42 ms | 0.233 ms |
| 100000 | 127.6 ms | 20.63 MiB | 74.4 ms | 37.1 ms | 0.231 ms |
| 1000000 | 1.498 s | 289.13 MiB | 86.0 ms | 446 ms | 0.277 ms |

查询/更新数据来自独立 VFS 测试，全部目录/内容 RPC 为零。TCP 测试的堆增量是
同进程 GC 后的近似值；包含挂载副本的路径字符串，不能视为精确 RSS。路径更长、
更多目录、多挂载都会增加占用。百万文件 TCP 同步期间 server/client 累计分配约
3314 MiB；这是累计分配量，绝非峰值内存。分配和复制仍有优化空间。

## 一致性保证和本次修复

- owner 执行修改，成功后在 owner 连接读循环更新 server 索引、发布有序事件，再确认。
  发起端更新本地视图；其他端异步应用事件。
- 快照与 server 事件序号有边界；旧排队事件跳过，新事件继续应用。
- 缺号或队列溢出废弃副本，下一次元数据访问/内容 Read 触发新快照；重连也废弃旧副本。
- 已修复：重同步后 Getattr 已是新大小，干净 open handle 却保留旧 EOF。现在完整同步
  也刷新干净句柄和内容缓存；不先 stat，直接通过旧描述符 Read 也能修复。脏句柄的
  私有未保存内容保留，另有回归验证。
- 已修复：大 owner 事务按 256 项拆推会暴露中间目录树。现在一个事务只推一个事件；
  超过协议帧上限就发送 Resync，原子安装完整快照。一万/两万项事务分别验证完整事件
  或 reset，不再分成独立可见的多批。owner 本地普通扫描产生的多批变化仍不是目录树事务。
- 真实 10000 文件、owner watcher、TCP、VFS（不经过内核）的 20 次写入：此前已打开且
  读缓存命中的文件，从 A 写入到 B stat 和内容都更新，p50=52.1 ms，p95/max=54.0 ms。
  这与 50 ms watcher 合批窗口一致，不是严格延迟上限。
- 10000 实际文件/10000 子目录的端到端 rename、chmod、mkdir、两挂载抢 Git 锁通过；
  大 rename 超帧后以快照恢复，race 构建中约 0.41–0.43 s。

## 尚不能保证

本地副本和 OS 内核缓存是两层。当前固定 cgofuse 的 hostNotify 在非 Windows 分支
直接返回 0，macOS 的通知不是有效的内核缓存失效实现。属性 timeout 被传入，但
FSKit 实测出现过超过 7 秒的旧 ctime，不能把配置的 5 秒当作已证明的硬上限。
因此上面的 52 ms 是 VFS 复制可见性，不是所有应用通过 stat/read 的可见性承诺。

内容块使用原有 generation 失效，没有每次 ranged read 的 owner 内容版本绑定；
事件尚未到达时可能读到缓存内容。多次读不是文件内容的事务快照，跨文件操作也没有
全局事务保证。当前仍是异步变化可见性，不能宣称网络磁盘强一致或完整 POSIX 语义。

kqueue 在 macOS 上还会为文件开描述符，未整理的大量 loose objects 加大量目录使
五万文件初次试验注册监听时耗尽描述符，并进一步导致初始扫描失败；packed fixture
通过不代表这个资源上限已经修复。owner 另有一分钟周期 reconciliation 扫描；溢出
修复和大树周期扫描的成本还需在真实项目中评估，缓存没有持久化。

## FSKit 缓存失效实机调查（2026-12-28）

新增 TestDarwinRemoteCacheCoherence：独立临时共享 10000 个文件，先逐个 stat
预热 OS 缓存，再从 owner 修改。2 秒是本验收的目标窗口，不是协议保证。

- 默认挂载：同尺寸保留 mtime 的修改、grow/shrink、负查询后创建、删除重建、
  目录重命名和 chtimes，均出现超过 2 秒仍不可见的情况。
- 实验性直接调用同一 libfuse 的 fuse_invalidate_path：已缓存路径返回 0，
  未缓存路径返回 -ENOENT；OS 观察仍失败。返回成功不能作为一致性证据。
- 实验性 nolocalcaches + direct_io + attr_timeout=0 + entry_timeout=0，
  以及直接把 Options 的 timeout 置零，仍失败。没有保留这些无效参数，避免降低
  mmap 等兼容性，也没有保留返回假成功的 native 接入。
- 测试分别检查 ctime、新 open 的内容、已打开描述符的内容、大小及名字可见性；
  失败会保留 trace 和挂载日志。普通测试跳过此项；显式启用时，当前驱动会失败，
  这是未解决的驱动能力验收，不能标为修复通过。

上游 [macFUSE #1207](https://github.com/macfuse/macfuse/issues/1207)
维护者确认：entry_timeout 不被 macOS 原生支持；FSKit 自有缓存无法通过
attr_timeout 强制过期，旧接口不能通知外部变化。与本机 macFUSE 5.5.0 / macOS
27.3 结果一致。不要把所有后端的 FUSE notifications 支持列表当作 FSKit 保证。

macOS 27 SDK 提供新的 FSVolume.DataCacheHandler 与
[setCacheState(for:cacheMode:coherencyType:action:)](https://developer.apple.com/documentation/fskit/fsvolume/setcachestate(for:cachemode:coherencytype:action:))。
Apple 头文件明确：volume 必须采用 DataCacheHandler，否则返回 ENOTSUP；
调用时不能持有模块锁，因为 kernel 可能回调。该能力属于 FSKit 扩展进程里的
FSVolume，Peerfold 的 cgofuse 进程不能直接拿到第三方 macFUSE 扩展对象。

## 当前复现命令

    ./tests/nfs4/run.sh -run TestDarwinNFS4Cache
    ./tests/nfs4/run.sh -run TestDarwinNFS4GitHidden
    PEERFOLD_GIT_FILES=50000 ./tests/nfs4/run.sh -run TestDarwinNFS4GitHidden
    PEERFOLD_METADATA_SCALE=1 go run ./tools/test -v -count=1 -timeout=5m -run 'TestMetadataReplicaScale|TestMetadataSnapshotTCPScale' ./internal/vfs ./internal/server
    go run ./tools/test -race ./... -count=1 -timeout=3m
