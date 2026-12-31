# CLI 参考

[文档目录](./README.md) · [使用指南](./usage.md) · [安全说明](./security.md)

本文面向 Linux CLI 用户及从源码构建核心的开发者，命令用于分别控制服务端、共享端和挂载端。运行不带参数的 `peerfold` 可进入中文菜单；菜单操作见[使用指南](./usage.md)。示例假设 `peerfold` 已在 PATH 中，从 Linux 解压目录运行时使用 `./peerfold`。Mac 和 Windows 用户使用[桌面版](./desktop.md)，不再提供独立 CLI 下载包。

## 启动 server

在作为 server 的机器上执行：

```sh
peerfold server
```

已有配置时读取配置，没有时交互询问，然后选择前台或后台运行。启动后会打印登录码：

```text
login code: PF1.<证书指纹>.<登记密钥>
listening on 0.0.0.0:7000
```

把整行登录码复制给下一步。它是这台 server 的登记凭据，不要转发到公开聊天或 issue；后台启动时它也会写进 `~/Peerfold/server/log.txt`，该文件是 0600，但日志本身也不要外发。

server 默认监听 `0.0.0.0:7000`，这样局域网里的其他机器才能连上来。只在本机使用时改成 `--listen 127.0.0.1:7000`。**不要做端口映射，也不要在公网主机上直接暴露。**

## 共享目录

在每台要共享目录的机器上安装后执行：

```sh
peerfold client
```

首次运行会询问登录码、client 名字、server 地址和要共享的目录。粘贴 server 打印的那行即可；名字会成为聚合树的顶层目录，默认是主机名。默认建议的分享目录统一为用户主目录下的 `Peerfold/shares/<名字>`，直接回车接受即可。已有共享沿用保存的路径。连接成功后，配置里保存的是这台机器自己的 token，之后再启动不会询问登录码。

可以重复 `--share NAME=PATH` 共享多个目录，用 `--exclude PATH` 跳过 `node_modules`、`dist` 等目录。当前版本固定排除各层级的 .git 目录和同名文件，无需配置。请在共享端执行 Git 操作。

## 挂载聚合树

首次挂载时，程序会检查本机驱动。缺少驱动时，按提示安装后重新运行 `peerfold mount`，已保存的配置会继续使用。

- Mac 桌面版面向 Apple 芯片，打包目标为 macOS 13.0 及以上。新建和已有磁盘均通过系统自带的 NFSv4 挂载，无需安装 macFUSE 或开启系统文件共享。升级前先保存文件并停止旧版。新版沿用原目录和连接设置。
- Windows：安装 [WinFsp](https://winfsp.dev/)。
- Linux：安装 FUSE 3（Debian / Ubuntu 可运行 `sudo apt install fuse3`），确认可以访问 `/dev/fuse`。

在要挂载的机器上安装后执行：

```sh
peerfold mount
```

首次运行询问登录码、服务端地址和挂载点。默认配置保存在 `~/Peerfold/mount/config.json`，新挂载默认使用主目录下的 `Peerfold Drive`。共享和挂载可以独立启停。

同一台电脑可以把多个网络分别挂载到不同目录。每个服务端同时只允许一个挂载端。其他挂载配置保存在 `~/Peerfold/mounts/<编号>/config.json`，可用 `peerfold stop mount <编号>` 单独停止。

## 直接带参数启动

三个角色都是**不带参数进入交互式 setup，带参数就直接跑**。首次登记需要粘贴登录码，命令行没有对应的 flag：先在交互式流程里完成一次登记，之后就可以用参数或自启脚本启动。

```sh
# 服务端
peerfold server --listen 0.0.0.0:7000

# 共享端（可多个 --share / --exclude）
peerfold client --server 192.168.1.10:7000 --name alice \
  --share docs=/home/alice/docs \
  --share photos=/home/alice/photos

# 挂载端
peerfold mount --server 192.168.1.10:7000 --mount ~/peerfold
```

Linux 和 macOS 上挂载点不存在会自动创建，已存在时必须为空；Windows 上由 WinFsp 创建目录。

## 日常使用

| 命令 | 作用 |
| --- | --- |
| `peerfold status` | 查看本机进程和连到 server 的 client/mount |
| `peerfold stop server` | 停止服务端 |
| `peerfold stop client alice` | 停止指定 client |
| `peerfold stop mount` | 停止挂载（Linux 和 macOS 先落盘再卸载） |
| `peerfold stop all` | 全部停止 |
| `peerfold restart server` | 后台重启 |
| `peerfold ls` / `cat` / `put` / `mkdir` / `rm` / `mv` | 直接操作聚合树 |

`peerfold mount` 运行期间会记录自己的 PID 和实际使用的 server / 挂载点，所以从另一个终端也能用 `peerfold status` 看到它；`peerfold stop mount` 会先落盘再卸载（Linux 和 macOS 通过 SIGTERM 触发正常退出，Windows 上是强制结束进程）。

### 查看已连接的设备

`peerfold status` 会连一次配置里的 server，列出**所有连到这台 server 的 mount 和 client**，包括其他机器上的：

```text
Remote mounts via 192.168.1.10:7000:
  WINBOX  D:\peerfold  from 192.168.1.23:22739  up 3m12s

Clients via 192.168.1.10:7000:
  alice  (aggregate)  from 192.168.1.7:52344  up 8m5s
```

mount 在握手时声明主机名和挂载点，client 握手时声明名称，server 记录连接来源和时间；所以 A 机器上的 mount/client 在 B 机器的 status 里也可见，前提是 B 已经登记。

## 远程文件操作

这些命令直接连接服务端，不占用挂载名额。先在本机用 `peerfold mount` 完成登记，获得访问凭据。只运行服务端或只登记共享端不够。命令执行时可以保持挂载，也可以卸载后再用。

路径写成 `设备名/共享名/相对路径`，不加 `Peerfold Drive` 前缀。路径含空格时用引号包起来。

| 命令 | 行为 |
| --- | --- |
| `peerfold ls [路径]` | 省略路径列出在线共享设备，指定设备列出共享，指定目录列出子项 |
| `peerfold cat 路径` | 将文件内容原样写到标准输出 |
| `peerfold put --exclusive 路径` | 从标准输入新建文件，同名时失败。**省略 `--exclusive` 会覆盖已有文件** |
| `peerfold mkdir 路径` | 新建一级目录，父目录必须存在 |
| `peerfold mv 旧路径 新路径` | 在同一设备的同一共享内移动或改名 |
| `peerfold rm 路径` | 删除一个文件或空目录，不递归删除 |

配置了多个网络时，显式指定对应的挂载配置。下面以默认网络为例，将选项放在路径前。

```sh
cfg="$HOME/Peerfold/mount/config.json"
peerfold ls --config "$cfg" linux/projects
peerfold cat --config "$cfg" linux/projects/main.go
```

命令失败时检查退出码和标准错误。写入示例见 [Agent 使用指南](./agents.md#用命令行)。

## 性能与当前边界

万级真实 Git、百万文件元数据测试和一致性边界见 [元数据性能与一致性](./reports/metadata-performance.md)。
Mac 客户端通过私有 Unix 域套接字连接本机的 NFSv4.0 适配器。网络连接仍使用 Peerfold 协议。系统工具检查只确认 mount_nfs 可执行。实测结果见 [macOS 挂载记录](./reports/macos-fskit-issues.md)。

停止挂载前请先保存文件，并让终端离开盘内目录。若 macOS 提示磁盘忙，Peerfold 会尝试写回缓冲数据，核对挂载身份后强制卸载。仍打开的文件和终端工作目录会失效，重新挂载后需要重新打开文件或重新进入目录。若挂载进程异常退出，下次启动会在读取目录前检查并清理当前用户失效的 Peerfold 挂载。

挂载就绪前会同步整棵目录树及文件属性，之后通过有序事件更新挂载端本地索引。
正常状态下，路径查找、stat 和目录枚举不再按目录发 RPC，也不随目录缓存 TTL 过期。
首次同步按批传输，可使用已有的数据帧压缩；目前副本保留在内存中，每次重新挂载仍需同步。
检测到事件缺口、队列溢出或重连后，会废弃旧副本，在下一次元数据访问时重新同步。
断线时文件操作返回 I/O 错误，不把旧副本当作最新状态继续写入。

普通文件保留 owner 的执行位，读写权限按挂载访问模型放宽。inode、ctime、uid/gid
随扫描、事件及写入确认传递；驱动 inode 带 owner/卷命名空间。本机 NFSv4 验收保留 gid 和 inode 低 32 位。
系统设备号随挂载点而变化。
Mac 挂载在打开已有文件时向共享端复核属性，避免在事件送达前用旧长度读取新内容。
复核时共享端会检查当前文件，属性与挂载端一致时只返回确认。重复打开仍有一次网络往返。
挂载端已有属性且无需预读时，支持单帧复核的各端会省去空数据帧和结束帧。
与旧版混用时，服务端按每条连接协商的能力转发，旧连接继续使用原有读协议。
对未缓存、非空、只有一个硬链接且不超过 16 KiB 的普通文件，挂载端可在复核时一起请求完整内容。
连续打开同一目录中的小文件或短时间内密集扫描多个目录时，挂载端会暂停这一预读，让后续内容读取并行执行。
共享端核对文件身份和属性后才附带内容，挂载端仅在属性仍匹配且没有收到失效通知时写入读缓存。
即使应用只打开文件也可能发生预读，单纯列目录和查询属性不会预读。旧共享端只返回属性时，仍按原流程读取。
Mac 卸载日志中的 OpenProbes 统计打开文件时的复核请求，OpenBodies 统计其中随属性返回的文件数。
ContentRPCs 只统计单独的内容请求，ContentBytes 包含两种读取。
Mac 写请求同步等待共享端确认。截断后再写入时，两个操作分别提交。
当原文件至少为 1 KiB 且完整保留为新文件的前缀时，支持增量追加的挂载端、服务端和共享端只传输新增内容。
共享端在临时文件中重建整份内容，核对新旧版本后原子替换。旧端继续使用整文件传输。
AppendBytesSaved 统计已确认的增量追加省去的原始内容字节数，不计协议和压缩开销。
支持写入屏障的本地 APFS 共享端在替换前保证写入顺序，替换后完成完整刷盘才确认持久化。
暂不支持扩展属性和新建以 ._ 开头的普通文件。已有的同名前缀文件仍可读取。

写入及命名空间修改仍由 owner 执行，成功后更新 server 索引并推送，发起端同步刷新属性。
Unix 的 O_EXCL 创建在 owner 抢占文件名成功后才返回；Windows 的 Create flags 转译尚未
具备同等的排他创建保证。跨设备 flock 和 POSIX 文件锁仍不支持。
挂载关闭日志中的 IO 统计分别记录快照、目录 RPC、内容 RPC 和收到的内容字节数，
也可通过嵌入式 VFS 的 IOStats 方法读取。属性查询和目录遍历不读取文件内容。

- 读缓存按固定 **256 KiB 块**存储，跨 open 保留；读单位默认 512 KiB，按实测 RTT 在 **256 KiB–1 MiB** 间自适应。一次大读会并发填充，第一次大读触发预读。
- 数据帧按需压缩：实测 `package-lock.json` 约 3.8×、Markdown 约 1.6×；JPEG、zip、视频压不动时自动按原文发送，不会额外浪费带宽。
- `--chunk` 调整读单位基准；`--buffer` / `--buffer-total` 调整单文件/总读缓存（默认 64 MiB / 256 MiB）。
- `--exclude` 让大目录不扫描、不索引、不 watch。
- CLI 挂载默认启用磁盘暂存，单文件逻辑上限 1 GiB；单句柄超过 1 MiB 或累计写缓冲达到预算后转入磁盘。未启用暂存的嵌入式 VFS 仍采用原 WriteLimit。

## 日志与配置

```text
~/Peerfold/server/log.txt
~/Peerfold/server/config.json
~/Peerfold/server/tls.crt        # server 自签证书
~/Peerfold/server/tls.key
~/Peerfold/server/enroll.key     # 登录码里的登记密钥
~/Peerfold/server/tokens.json    # 每台机器的 token（只存 SHA-256）

~/Peerfold/clients/<名字>/config.json
~/Peerfold/clients/<名字>/log.txt
~/Peerfold/mount/config.json
```

配置、token 和日志均为 0600；Windows 下依赖用户目录 ACL。后台启动时登录码会出现在 server 日志里，日志本身也不要外发。

`chunk_size`（或 `--chunk`）是读单位基准，实际会按 RTT 在 256 KiB–1 MiB 间调整；`buffer_limit` / `buffer_total` 控制读缓存。`exclude` 是绝对路径列表。

Windows 上是 `C:\Users\你\Peerfold\server\log.txt` 这种形式。日志记录每次 list / read / write / mkdir / rename / remove / 文件变化推送，并带有耗时和字节数（例如 `mount: read ... took=... bytes=...`、`server: read ... took=...`、`client: read ... took=...`），可以直接对比慢在网络请求、server 转发还是 owner 读盘。

桌面端的通配符排除规则保存在客户端配置的 exclude_patterns 中，按共享名称分组。例如共享名称为 projects 时，可添加以下配置：

    "exclude_patterns": {
      "projects": ["**/node_modules", "**/.next", "**/*.log", "apps/*/dist"]
    }

规则相对于对应共享根目录，区分大小写。`*` 不跨目录，`?` 匹配一个字符，独立一层的 `**` 跨零个或多个层级，匹配目录时排除整个子树。扫描、监听和远程文件操作使用相同规则。保存配置后重启该共享客户端生效。原有 --exclude 和 exclude 列表仍按具体路径处理，不解释通配符。

## 写入冲突与恢复

如果保存失败，先保留编辑器中的内容，重新打开远程文件核对版本。默认挂载的恢复目录为 `~/Peerfold/mount/recovery/`。如有 `unsaved-*` 文件夹，请按 `metadata.json` 中的原路径找到对应的 `content`，比较后另存。恢复副本不能代替备份。

### 并发保存

挂载端在可写打开时获取完整内容摘要和长度，加载原内容时校验摘要，共享端在原子替换前再次检查版本。同一文件的两个句柄都基于旧版本修改时，后保存的一方会收到错误。临时文件重命名覆盖会检查源和目标，目标还有未保存的修改时会拒绝替换。普通 CLI put 保留显式覆盖语义。

挂载端为最近 16,384 个路径保留应用从头完整读到的内容摘要和已确认保存的版本，支持一次读完或连续分段读取。只读句柄和没有未保存改动的可读写句柄都能记录完整读取。通过当前挂载点重命名目录时，已记录的子文件版本会随路径迁移。预读、属性复核和变更通知不会更新这份记录。重连会清空可读缓存并隔离旧写句柄，保留这些摘要用于防止覆盖。直接写、截断、非独占创建或替换目标遇到已知版本冲突时，请重新读取原件、合并改动后再保存。

同一挂载内的记录按路径共享，无法区分同一路径上不同应用各自的草稿。另一个应用完整重读、记录被淘汰或重新挂载后，旧草稿最初的版本可能无法确定。缺少记录和写句柄时，挂载端会尝试从完整缓存计算摘要或向共享端查询版本。共享端本地进程如果绕过协议直接修改文件，最后一次检查和替换之间仍有竞态窗口。

新版本之间可只传输追加内容或局部改动，共享端会重建完整文件并校验结果。每次带操作号的写入都绑定路径、共享端会话、原版本、结果版本和持久化要求。共享端在当前连接中保留最近 4,096 条成功回执。如果写入回包丢失，挂载端会重新查询文件属性，再核对回执和共享端当前内容。确认成功后更新文件长度和标识。属性查询失败或结果不明时返回错误，避免重复覆盖。旧端明确不支持新协议时沿用原有条件写入。

### 中断与恢复

默认挂载在上传带版本的文件快照前，先将完整内容写入本地恢复目录的临时文件，关闭后改名为 `pending-*`。成功上传后清理记录。若挂载进程中途退出，下次启动会校验正文并导出 `unsaved-*` 副本。共享端可能已经收到这次修改，因此请先比较原件，程序不会自动重放。损坏的记录会保留供排查。恢复目录需要容纳并发保存的完整快照，即使网络仅传输局部修改。

关闭失败或断线时，挂载端会尝试导出未保存的内容。只有正文和元数据都写完后，恢复目录才会出现正式副本。暂存写入出错后，如果还能导出部分数据，程序会将其放在 `incomplete-*`，错误见 `metadata.json` 的 `storage_error`。这些字节可能混有旧内容，只供人工排查。进程中断留下的 `.writing-*` 和 `.exporting-*` 也不能当作完整草稿。

命名挂载的恢复目录为 `~/Peerfold/mounts/<编号>/recovery/`。恢复副本写入失败时会报错并尽量保留内存句柄。程序不会自动删除导出的副本。正在编辑但尚未开始提交的内存内容、尚未写完的临时文件，以及挂载机突然断电时的本地记录均不保证可恢复。恢复目录中的内容与原文件同样敏感。

### 写入暂存与容量

CLI 挂载默认将超过 1 MiB 的写入缓冲转入该挂载配置目录的 spool，所有句柄保留的
内存写入缓冲预算为 64 MiB；大量较小文件也会因总预算触发磁盘暂存。大文件原内容
按块加载并校验，上传使用不可变快照，上传期间新写入留到下一次保存。恢复副本也
从快照流式生成。正常关闭会清理暂存文件，进程异常退出可能留下临时文件；暂存
尚非可自动恢复的持续日志。64 MiB 是保留写入缓冲预算，不是整个进程的 RSS 上限，
读缓存、传输块及正在上传的快照另计。

启用默认 CLI 磁盘暂存后，单文件逻辑长度上限为 1 GiB；嵌入式 VFS 未启用暂存时
仍采用原 WriteLimit。稀疏写入、扩容截断和暂存磁盘不足都可能返回空间不足。
普通关闭不要求远端稳定存储；同一句柄随后显式 fsync 会升级为持久化写回，当前
通过重新发送最新完整内容实现。

### 构建目录、事件与文件链接

共享排除规则能降低在原设备运行 npm/Maven 时的扫描和事件压力；被排除的目录也不能
通过挂载创建，不能把它当成挂载端本地的 node_modules 或 target。同一共享连接的根目录不能相同或互相包含；旧绝对路径排除仍保留字面语义。移除共享后，通配规则按原目录保存在 saved_patterns，重新添加同一目录时恢复，与新规则合并。

事件队列溢出时，新版服务端会发送缓存重同步通知，新版挂载端清理旧事件覆盖层和
缓存后重新查询，保留尚未提交的句柄内容。连接握手声明支持的能力；新版挂载拒绝
连接缺少重同步能力的旧服务端，旧共享端不支持条件保存或时间戳时明确报不支持。
旧挂载连接新版服务端时，事件溢出会明确断开连接，避免忽略通知后长期保留旧缓存。

访问和修改时间戳通过 Utimens/Utimens3 真实写入共享端，支持指定时间、当前时间及
保留原时间。待保存文件先持久化再设置时间，后续 fsync 不再覆盖该时间。创建时间、
变更时间及备份时间通过 extra-time-v1 单独协商；macOS 共享端使用文件描述符实际
设置这些属性，原子替换保留创建时间，对软链接操作链接自身。其他平台共享端
暂不支持额外时间属性并明确报错；这不表示所有跨平台时间元数据已等价实现。
软链接通过新增 relative-symlink-v1 能力支持创建与读取，内核按普通软链接解析目标。
支持共享内的相对目标、悬空链接，以及 .bin 中常见的 ../pkg/bin 形式。绝对目标、
跨共享越界目标、Windows 驱动器目标及“名称组件后再出现 ..”的形式明确拒绝；后者
可能经中间目录链接跳出共享范围。读取共享端已有链接也执行同样检查，不把共享端
本地绝对路径交给挂载端内核。目标路径受共享排除规则限制；循环由文件系统拒绝。
Windows 创建软链接仍取决于该设备权限及驱动支持。

硬链接新增 contained-hardlink-v1 能力，支持同一共享内普通文件的创建、读取与删除
名字。共享端按文件身份核对链接数，只有全部别名都位于该共享且不被排除时才允许
读取。已知为硬链接的挂载读绕过内容缓存；可写打开、截断和整文件替换明确拒绝，
避免原子替换单个名字拆散链接关系。这是受限支持，不能视为 pnpm 可变共享存储的
完整支持。读取多链接文件需要扫描共享根核对别名，限制为最多 100 万个遍历项，
因此大型共享中的频繁硬链接读取可能昂贵；共享外及被排除目录的别名保持拒绝。
本机 NFSv4 已验证同一共享内创建硬链接，底层对多链接文件的写入限制仍然生效。

磁盘上传/恢复快照复制期间释放全局文件系统状态锁；通过第二个已验证的文件描述符
固定暂存文件，复制结束复核版本、长度、路径与句柄身份。期间被写入、截断或关闭
的快照会报错并保留未保存内容供重试，不会上传混合版本。部分较短本地磁盘操作
仍可能持有状态锁。

NFSv4 的字节范围锁只覆盖本机适配器。跨端互斥请使用共享端排他创建等已实现的操作，不能依赖跨设备 flock 或 POSIX 锁。

## macOS 实机验收范围

已在 macOS 27.3、NFSv4、Node 26/npm 11、JDK 17/Maven 3.9 上使用真实
挂载完成固定工作负载，并重复验证：300 文件本地包的离线 npm install 与 npm ci、
通过 .bin 软链接执行包入口、逐项内容核对；简单 Java 项目的 Maven clean package、
第二次 package 和运行生成的 JAR。Maven 依赖仓库位于挂载外临时目录。

实机发现并修复了创建时间回调导致普通创建失败、旧目录索引误阻止 rmdir，以及
延迟的空文件事件覆盖已确认保存属性的问题。保存确认现携带共享端实际属性，
旧于确认 ctime（旧 peer 使用 mtime）的事件不再回退该状态；匹配/更新事件、显式改时间、重同步等会
撤销此保护，它不是独立于时间戳的全局文件版本协议。

这些是小型固定场景，尚未覆盖大型真实依赖树、生命周期脚本、pnpm 可变硬链接缓存、
挂载内 Maven 仓库、跨端文件锁或 Windows/Linux 实际挂载。运行方法见[测试说明](./development/testing.md)。

## 从源码安装与构建

源码安装需要 **Go 1.27+** 和完整仓库。Windows 使用纯 Go 构建。macOS 需要 Xcode 命令行工具。Linux 需要 C 编译器和 FUSE3 开发包。

```sh
# Debian / Ubuntu
sudo apt install gcc libfuse3-dev
# Fedora / RHEL
sudo dnf install gcc fuse3-devel
# macOS
xcode-select --install
```

```sh
git clone https://github.com/ispengya/peerfold.git
cd peerfold
sh ./setup.sh             # 仅 Linux
```

Mac 和 Windows 桌面端构建见[桌面端构建与发布](./development/desktop.md)；核心的手工编译方式见下文，供开发和调试使用。

Linux CLI 本地打包示例：`python3 packaging/build.py linux-amd64`，ARM64 使用 `linux-arm64`。输出目录是 `.artifacts/release/`；打包脚本只接受 Linux 目标。GitHub Actions 中的 **Release packages** 可以手动构建，推送语义化版本标签（如 `v1.2.0`）后会发布 Mac 桌面 DMG、Windows 桌面安装器、Linux amd64／arm64 CLI 包。桌面端发布步骤见[桌面端说明](./development/desktop.md#构建安装包与发布)。

### 手工编译

Linux 编译要带 fuse3 标签（脚本已处理）：

```sh
# Debian/Ubuntu
sudo apt install libfuse3-dev gcc fuse3
# RHEL / OpenCloudOS 系
sudo dnf install fuse3-devel gcc fuse3

go build -tags=fuse3 -o peerfold ./cmd/peerfold
```

macOS 在安装上述编译依赖后执行：

```sh
go build -o peerfold ./cmd/peerfold
```

Windows 在 PowerShell 中执行：

```powershell
go build -o peerfold.exe ./cmd/peerfold
```
