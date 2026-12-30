# macOS 挂载实测与旧版 FSKit 调查

[文档目录](../README.md) · [项目首页](../../README.md)

新版 Mac 统一使用本机 NFSv4.0。升级前关闭文件并停止旧版，下次启动挂载时将沿用原有目录与连接配置。Windows 和 Linux 的挂载方式保持不变。下文 A 表示共享端，B 表示挂载端。

B 使用 macOS 自带的 mount_nfs，通过权限为 0700 的临时目录里的 Unix 域套接字连接本机适配器。仅允许挂载用户和系统 root 的 AUTH_SYS 请求。NFS 不监听 IP 端口，A 和 B 到服务端仍使用 Peerfold 协议。无需安装 macFUSE 或修改启动安全策略。

### 为什么选择 v4

独立最小挂载中，macFUSE 的普通与 local 模式均带 noowners。通过 libfuse 直接发送
inode、父目录、目录项和删除通知均返回 0，已打开文件仍读旧内容，负查询后创建的文件仍不可见。
另一个试验中，NFSv3 加 noac 保留了 gid 和 ctime，但同尺寸保留 mtime 时，2 秒后新旧描述符都读到旧字节。

[Apple 的 NFS_CHANGED 判定](https://github.com/apple-oss-distributions/NFS/blob/93733ffccece4daee73bf6306b291d1ae69130c0/kext/nfsnode.h#L393-L409)
在 v3 比较 mtime，在 v4 比较独立的 change 属性。
[客户端读路径](https://github.com/apple-oss-distributions/NFS/blob/93733ffccece4daee73bf6306b291d1ae69130c0/kext/nfs_bio.c#L2339-L2340)
会检查属性，[发现变化后清理缓存](https://github.com/apple-oss-distributions/NFS/blob/93733ffccece4daee73bf6306b291d1ae69130c0/kext/nfs_vnops.c#L1973-L2011)。
当前挂载关闭普通文件属性缓存，目录属性缓存 1 秒。nonegnamecache 避免缓存不存在的名称，noatime 避免读操作触发自动访问时间更新。mtime 表示内容修改时间，ctime 表示文件状态变化时间，change 用于通知内核重新验证缓存。上游 v0.1.1 会把 mtime 当成 ctime，并按路径、长度和 mtime 推算 change。保留 mtime 的同长改写因此可能漏报。

[维护版 go-nfs](https://github.com/ispengya/go-nfs/tree/v0.1.2-peerfold.1) 分开编码三个属性。Peerfold 按文件和父目录更新 change，快照重建和版本表清理时整体刷新。打开已有文件时复核共享端元数据，避免刚替换的文件沿用旧长度。排他创建在共享端完成，WRITE 等待持久化确认，连续写入使用已确认的文件身份。

## 当前验收

运行 [实机测试脚本](../../tests/nfs4/run.sh)，依赖和命令见 [测试说明](../development/testing.md)。环境为 macOS 27.3 ARM64，本机回环网络。桌面包目标为 macOS 13.0 及以上，旧系统仍需实机验收。[Apple 较早的挂载实现](https://github.com/apple-oss-distributions/NFS/blob/NFS-232.100.3/mount_nfs/mount_nfs.c#L1612) 已有 Unix 域套接字传输选项。

| 万文件检查 | 旧版 FSKit 与 macFUSE 5.5.0 | 新版 NFSv4 读写挂载 |
| --- | --- | --- |
| gid 0、12、20 | 均显示 20 | 分别为 0、12、20 |
| 外部改写、目录变化等七组用例 | 七组超时 | 七组通过 |
| 历史数据：隐藏 .git 前首次挂载端 git status | 约 9.67 秒，sum_scan 为 10003 | 约 0.91 秒，六次干净检查的 sum_scan 均为 0 |

当前版本固定隐藏 .git。万文件实机测试验证挂载端不会发现仓库，挂载端修改的源码在共享端 git status 中正常显示，git fsck 通过。此前双向 git add 和 index.lock 的历史测试只适用于开放 .git 的版本。

系统扩展属性暂不支持。为避免 macOS 在共享目录产生 AppleDouble 伴随文件，挂载入口拒绝创建以 ._ 开头的普通文件。大文件分段写入会多次提交整文件。跨端文件锁、断电、真实跨机高延迟网络及其他 macOS 版本仍需单独验证。

### Windows 共享的属主

Windows 元数据没有 POSIX UID/GID。共享端通过可选字段 no_unix_owner 明确标记，
服务端索引、快照、事件和修改确认保留该标记；Mac NFS 适配器仅对这类节点使用挂载进程的
有效 UID/GID。Unix 共享仍原样传递 UID/GID，包括真正属于 root 的 0/0。
该映射需要 Windows 共享端、服务端和 Mac 挂载端均升级。Mac 实机测试使用模拟 Windows 元数据验证共享目录及普通文件的 UID/GID。

下面保留旧版调查，描述历史实现和当时的实验方向。

## 问题一：gid 不能原样显示

### 现象与影响

A 文件的 gid 分别为 0、12、20，B 的系统 stat 都报告挂载用户的 gid 20。
原始 gid 在 owner 扫描、协议、server 索引、B 本地副本和 FUSE 属性回调中保持正确。
真实挂载 statfs 带 MNT_IGNORE_OWNERSHIP（noowners），差异出现在驱动/系统映射层。
这不是通过修改元数据副本里的 gid 就能修复的问题。

Git 默认会比较 index 中的 stat 信息。A/B 使用同一份 .git/index 时，gid 差异会
导致 Git 重新读取内容确认文件是否变化，产生性能损失；不能把内容复核直接等同于
文件真的被修改。st_dev 也天然随挂载点不同，gid 并非所有复核的唯一可能原因。

### 已尝试及结果

| 尝试 | 结果与结论 |
| --- | --- |
| 检查全链路 gid，并用 0/12/20 文件做真实 stat 对照 | FUSE 回调前 gid 正确，系统显示统一为 20，定位到驱动/系统映射层 |
| 给 libfuse 增加 owners 挂载参数 | 当前 libfuse 拒绝该选项，不能靠 runner 直接加参数解决 |
| 在临时 libfuse 副本上绕过过滤，向 MFMount 传 owners | 确认参数送达且挂载成功，但 MNT_IGNORE_OWNERSHIP 仍在，gid 显示仍被替换 |
| default_permissions、extended_security、重新挂载 | 未能去掉该标志或恢复真实 gid |
| 仅对独立临时万文件 fixture 对齐 gid | Git 首次 status 由约 9.67 s 降至 0.990 s；干净 status 的 sum_scan 从 10003 降至 0，支持 gid 是主要复核诱因的判断 |
| core.checkStat=minimal 的独立本地仓库实验 | 同尺寸修改并保留 mtime 时漏报，恢复 default 后正确发现；不作为默认修复，不自动修改用户 Git 配置 |
| 调查自有 FSKit 扩展的 owners 路线 | Apple 提供 uid/gid 属性接口，也有 owners 使用报告；属于候选方案，尚无 Peerfold 自有扩展实机验收 |

性能对照的布局、调用统计和限制见 [元数据性能与一致性](./metadata-performance.md)。
上述 fixture 对齐仅用于诊断，未修改用户共享文件所属组；不同运行不能当作严格的
单变量基准。系统库未被修改，底层参数实验仅使用临时副本。

### 未完成项和验收标准

优先确认 macFUSE 挂载服务能否提供保留所有权的受支持路径；另一候选是自有 FSKit
扩展，以 owners 挂载并将节点属性映射到 FSItemAttributes。当前机器没有有效代码
签名身份，自有扩展的签名、entitlement、安装启用和实机验证均未完成。

修复必须同时满足：

- 挂载不再携带 MNT_IGNORE_OWNERSHIP，系统 stat 分别保留 gid 0/12/20。
- 保持原始 inode/ctime 传递；不通过放宽 Git 检查掩盖差异。
- 万文件 A/B 交替 status 使用共享 index，确认复核数量及耗时；仍单独分析 st_dev。

inode 的 FSKit +2 转换已经在 Darwin 适配层补偿，不属于本项未解决的 gid 问题。
调查细节及来源：

- [Git 元数据验收与 gid 后续方案](./git-metadata.md#gid-后续方案调查)。
- [Apple FSItemAttributes.gid](https://developer.apple.com/documentation/fskit/fsitemattributes/gid)。
- [Apple 开发者论坛 owners 使用报告](https://developer.apple.com/forums/thread/842736)：候选路线线索，不能证明 Peerfold 已可用。

## 问题二：OS 缓存不能及时反映 A 的外部修改

### 现象与影响

本地元数据副本和 OS 缓存是两层。在 VFS 层，万文件测试中 owner 修改到本地副本
及已缓存内容更新，20 次观测的 p50 约 52.1 ms，p95/max 约 54.0 ms。
这些数字不包括应用绕过 VFS 回调、直接命中 OS 旧缓存的情况。

真实 FSKit 挂载预热 10000 个文件属性后，A 的以下变化均出现超过 2 秒仍不可见：
同尺寸保留 mtime 的内容修改、文件变大/变小、负查询后创建、删除重建、目录重命名、
chtimes。测试分别检查 ctime、大小、新 open 内容、已有描述符内容及目录项。
此前也观察到旧 ctime 超过 7 秒，因此配置的 5 秒超时不是已验证的可见性上限。

这涉及正确性：Git、IDE 或其他应用可能短时继续看到旧视图，不能只作为性能问题处理。

### 已尝试及结果

| 尝试 | 结果与结论 |
| --- | --- |
| 检查现有 cgofuse host.Notify 实现 | 当前依赖在非 Windows 分支直接返回 0；macOS 上是空实现 |
| 直接从同一 libfuse 调用 fuse_invalidate_path | 已缓存路径返回 0，未缓存路径返回 -ENOENT，但真实 OS 可见性仍失败；接口成功不代表刷新成功 |
| nolocalcaches、direct_io、attr_timeout=0、entry_timeout=0 的组合 | 万文件挂载测试仍失败，未得到有效兜底 |
| 同时将 Options 的属性/目录项 timeout 直接置零 | 仍失败，排除只因追加参数未覆盖原配置的解释 |
| 查询上游 macFUSE 问题及本机 SDK | 上游确认 FSKit 自有缓存不能靠旧失效接口和 attr_timeout 强制刷新；macOS 27 有新缓存 API，但需要 FSKit 模块接入 |

无效的 native 通知接入和缓存参数实验已撤回，当前仍使用原 FSKit 后端。
没有安装、替换或修改系统驱动，也没有更改启动安全策略。保留了真实挂载验收测试，
不将“通知已入队”或“接口返回成功”标记为修复完成。

### 后续方向和验收标准

候选方向是在 macFUSE 的 FSKit 模块内，将 FUSE invalidation 映射到 macOS 27 的
FSVolume.DataCacheHandler / setCacheState API；或者由自有 FSKit 扩展实现。
这需要扩展进程中的 FSVolume 对象，Peerfold 的 Go/cgofuse 进程无法直接操作
第三方扩展里的对象。新 API 存在不代表当前 macFUSE 已接通。

驱动层接通后，应验收属性、数据和目录项，包含新打开/已有描述符、删除重建、
目录重命名，以及事件缺失/断线重连后的恢复。API 可能引发回调，不能持有模块锁
执行失效；需要同时验证脏写不会被错误丢弃。目标先让现有万文件实机测试通过，
再扩展高并发与更多文件数。

来源：

- [macFUSE #1207](https://github.com/macfuse/macfuse/issues/1207)：维护者解释 FSKit 缓存与 timeout 限制。
- [Apple setCacheState](https://developer.apple.com/documentation/fskit/fsvolume/setcachestate(for:cachemode:coherencytype:action:))；本机 SDK 说明要求 volume 采用 DataCacheHandler，否则返回 ENOTSUP。

### 旧版日志

本次缓存实验的本机日志索引（临时文件可能被系统清理，结论已保存在本文）：

| 日志 | 内容 |
| --- | --- |
| /tmp/peerfold-cache-before.log | 修复前默认挂载复现 |
| /tmp/peerfold-cache-native.log | 原生 fuse_invalidate_path 实验 |
| /tmp/peerfold-cache-no-local.log | 关闭常见缓存及追加零 timeout 实验 |
| /tmp/peerfold-cache-zero.log | 直接将 Options timeout 置零实验 |
| /tmp/peerfold-cache-acceptance.log | 撤回实验后，逐项检查属性及内容的完整失败记录 |

## 旧版实验的平台边界

- 两项问题目前均在 macOS/macFUSE FSKit 路径确认，不能据此断言 Windows 也有。
- Windows/WinFsp 的 cgofuse Notify 有实现，但尚未做等规模实机一致性验收。
  Windows 构建成功不代表通知实际有效，也不代表不存在其他问题。
- Windows Create 的排他标志翻译另有未验证边界，和本文两项问题分开跟踪；
  Unix O_EXCL 测试通过不能代替 Windows 锁语义验证。
- 撤回缓存实验后，全量 overlay race 测试、go vet ./... 和 Windows 交叉构建通过；
  FSKit 缓存专项实机验收仍失败。两种结果不可混为“问题已修复”。
