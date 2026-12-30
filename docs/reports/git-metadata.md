# Git 元数据副本验收

[文档目录](../README.md) · [项目首页](../../README.md)

当前版本强制隐藏所有层级的 .git 目录和同名文件。共享端不发布这些内容，挂载端也会过滤旧共享端传来的条目。清空自定义排除规则不影响此策略。

## 后续课题：跨平台 Git 索引性能

目标是两端直接使用原生 Git 和同一份索引。Windows 共享、Mac 挂载的样本中，1,331 项大小和 mtime 一致，但 inode 低 32 位全部不同，632 项 ctime 秒值不同。首次 git status -uno 复核 1,331 项，耗时 40.74 秒。Mac 自挂的零复核结果不能代替跨平台验收。

[Git for Windows](https://github.com/git-for-windows/git/blob/bc7d710cfdad8db464d3cdc326592b5f73f51268/compat/mingw.c#L1615-L1626) 将 inode、UID、GID 置零，并用创建时间填充 ctime。Mac 使用状态变更时间。模拟 Windows 索引的百文件 Mac NFS 对照中，只对齐身份字段时复核 48 项；再用创建时间替代 ctime 虽降至 0 项，却漏报同长改写并还原 mtime 的修改。后续需同时验收首次和交替访问性能、真实改动检测、暂存内容及锁语义，覆盖双向 Mac/Windows 和 Windows 互挂。

## 元数据副本

新版 Mac 已切换到本机 NFSv4。见 [新版验收与旧版对照](./macos-fskit-issues.md)。本文保留旧版 FSKit 的测量记录。

挂载端在发布就绪前批量取得整树快照，快照携带 server 全局事件序号。
查目录、查属性和路径 lookup 使用内存副本；修改仍发往 owner，内容使用原有块缓存。
owner 执行成功的修改在其连接读循环中更新 server 索引并发布事件，再向发起端确认。

正常事件按序应用；快照之前的排队事件被跳过。检测到序号缺口、队列溢出或重连后，
副本失效，下次元数据访问同步新快照。断线时文件操作仍返回 EIO。
owner→server 的编号事件出现缺口时断开该 owner，撤销它的树，等待重新连接及上传。
owner 本地通知溢出仍由原有 watcher reconciliation 扫描修复，不承诺零延迟可见性。

## 已实现

- 扫描、watcher、协议、server 索引、写入确认和挂载属性传递 inode、ctime、uid/gid。
- 普通文件只放宽读写权限，保留 owner 执行位，目录仍可遍历。
- 驱动 inode 按 owner/设备分配命名空间，协议及 VFS Stat.Ino 保留 owner 原始值。
- 快照按节点数与帧大小批传输，使用已协商的数据帧压缩。内存副本不受目录 TTL
  或 4096 个目录的旧缓存上限影响。
- 本端成功创建、mkdir、rename、unlink、chmod、chtimes、内容提交更新本地视图。
- Unix O_EXCL 在 owner 抢占名字成功后返回；并发两个 VFS 只允许一个成功。
- IOStats 及卸载日志提供快照、目录 RPC、内容 RPC 和内容字节数。

## 验证

完整测试使用仓库的 overlay 入口，不能用根目录 go test 代替：

    go run ./tools/test -race ./... -count=1
    go vet ./internal/vfs ./internal/server ./internal/viewer ./internal/client ./internal/mount
    GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...
    ./tests/nfs4/run.sh -run TestDarwinNFS4GitHidden

元数据单测构造 5000 个目录/5000 个文件，连续两次完成所有文件 stat 与所有目录枚举，
总共 20000 次操作，只同步一次快照，目录和内容 RPC 均为零。另测快照期间更新、
旧事件回放、缺口、显式重同步、子树删除、inode 命名空间和向后设置 mtime。
TCP 端到端测试关闭 owner watcher，验证 owner 确认本身也会传播修改，并竞争
同一个 .state/index.lock。

## 历史对照

旧版 macOS FSKit、回环 TCP、501 个受跟踪文件的单次对照：

| 项目 | 改动前 HEAD | 改动后 |
| --- | ---: | ---: |
| 首次挂载端 git status | 1.37 s | 0.87 s |
| 第二次 | 0.36 s | 0.29 s |
| 第三次 | 0.27 s | 0.21 s |
| 干净仓库误报修改 | 500 个文件 | 0 |

A 本地 status 约 16–21 ms。新版同时通过挂载端写文件、git add、A 本地读取共享
index 的验收。一次完整验收（包括首次内容校验、重复 status、实际修改及暂存）的
卸载统计为 1 次快照、0 次目录 RPC、516 次内容 RPC、约 242 KB 内容。
内容 RPC 不等于全部来自 status；此统计包含整套操作和内容预取。
这些数据不是高延迟链路或大型仓库的基准，不能外推加速倍数。

## 保留边界

- macOS FSKit 的 inode +2 转换已在 Darwin 适配层补偿，真实 stat 与 DriverIno 一致，
  低 32 位与 owner inode 一致。完整 inode 仍包含 owner/卷命名空间以避免多端冲突。
- macFUSE 5.5.0 / macOS 27.3 实测 FSKit 挂载包含 MNT_IGNORE_OWNERSHIP：gid 0、12、20
  都显示为挂载用户的 gid 20。原始 gid 在协议、本地副本和 FUSE 属性回调中保持正确。
  libfuse 不接受 owners；在临时复制的 libfuse 上绕过选项过滤，直接把 owners 传给
  MFMount 后挂载成功，但该标志仍存在。default_permissions/extended_security 及
  重新挂载也未能清除它。结论限于当前 macFUSE 路径，不代表 FSKit 框架普遍不支持。
  fskit-rs 的 noowners 说明不能作为 FSKit 所有实现均不支持 owners 的证明。
  st_dev 仍属于挂载点。A/B 交替使用共享 index 可能因 gid/st_dev 差异重新校验内容。
- Windows Create flags 的排他标志翻译仍保留现有行为；仅完成交叉编译，未做
  Windows/Linux 真实挂载验收。不能把 Unix O_EXCL 的验证等同 Windows 锁语义。
- flock/POSIX 文件锁、磁盘持久化元数据缓存、懒子树及大 packfile 专项优化尚未实现。
- 内容块继续使用原有 watcher 驱动的 generation 失效，未新增每次 ranged read 的
  owner 内容版本校验；并发本地写入可见性仍是异步通知语义。
- 快照传输按批，但 server 复制索引及挂载端完整副本仍占 O(节点数) 内存。
- mount 需要 metadata-snapshot-v1 server；要取得完整属性及可靠 chmod，owner
  也应升级。本次未自动替换正在运行的二进制或发布安装包。

## gid 后续方案调查

进一步调查发现，Apple 开发者论坛有自行实现 FSKit 的网络文件系统以 owners 挂载的
报告。SDK 的 FSItemAttributes 也明确提供 uid/gid。因此“只有 Apple 修改 FSKit
才可能解决”不是已证实结论；需要区分 macFUSE 当前挂载服务与 FSKit 框架本身。

证据和实测：

- Apple 开发者论坛：https://developer.apple.com/forums/thread/842736
  报告提及 owners 挂载下的 chgrp 行为（FB24419911）。这是候选路线的线索，
  不是 Peerfold 自有扩展的兼容性证明。
- Apple 属性接口：https://developer.apple.com/documentation/fskit/fsitemattributes/gid
- 本机 macFUSE 5.5.0 的 MFMount.h 定义可用的 C 挂载接口。
  临时 dylib 试验绕过 libfuse，确认 MFMount 收到了 owners 并返回成功；
  statfs 仍带 MNT_IGNORE_OWNERSHIP，gid 0/12/20 仍统一显示为 20。
  原系统库未被修改，试验仅使用 /tmp 的副本。
- 当前机器没有有效代码签名身份；不能在这里完成带 FSKit entitlement 的
  自有扩展安装、启用和真实挂载验收。签名能力是部署前置条件，不是实现已完成。

当时的候选路线之一是自有 FSKit 扩展：保留现有 Go 协议/VFS 元数据副本，将已有节点属性
桥接到 FSItemAttributes，绕开 macFUSE 的挂载服务，原型以 owners 挂载。第一个验收
必须是无 MNT_IGNORE_OWNERSHIP 且 gid 0/12/20 分别原样显示；同时检查 lookup、
readdir、rename、断线重连和内容失效。只有该原型通过后，才扩大到生产驱动迁移。
这是一项新的驱动集成，不能通过给现有 runner 增加一个 owners 参数完成。

Git 配置方案不能当作等价修复：当前 Git statinfo.c 在 core.checkStat=minimal 下
同时跳过 owner、inode 和 ctime 检查。独立本地临时仓库测试（不经过 Peerfold）中，
把 aaaa 改成 bbbb、保留文件大小和 mtime，minimal 的 status 为空，而恢复 default
后正确报告修改。因此不建议自动启用；之前将其作为通用建议的说法已撤回。
源码：https://github.com/git/git/blob/master/statinfo.c

暂不迁移驱动、又要求完整 Git 检查时，可在 A/B 使用各自本地克隆，仅同步需要共享的
源码或产物；这改变了共享 .git/index 的工作流，不能冒充当前共享磁盘模型的修复。
