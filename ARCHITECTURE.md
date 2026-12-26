# 架构与开发

peerfold 有三个独立运行的角色：server 聚合索引并转发请求，client 共享本地目录，
mount 把远端文件 API 呈现为本地挂载目录。`viewer` 是访问 server 的网络客户端，
同时支持读、写和事件订阅。

```text
cmd/peerfold/              参数、交互、信号、配置与组件装配
internal/
  client/                 共享端
    client.go             连接会话、请求分派、退出排空
    publication.go        初始索引上传与批次确认
    file_service.go       转发请求的本地执行与内容流处理
    fsops.go              share 内的本地文件操作
    shares.go             share 配置与扫描
    watch*.go             变化监听、快照比较与恢复
  server/                 聚合端
    server.go             连接接受、握手、协议请求处理
    events.go             eventHub：广播队列与慢订阅者状态
    router.go             转发请求、应答与流关联
    registry.go           在线共享端与兼容角色登记
    query.go              索引查询
  viewer/                 远端文件 API
    viewer.go             拨号、握手、读写与查询
    events.go             事件订阅、连接读权限协调
    pool.go               独立的数据连接池
  vfs/                    可独立构建、测试的文件系统核心
    caller.go             Backend 接口、FS 与运行参数
    metadata.go           属性与目录枚举
    read.go / write.go    文件操作
    handle.go             每个打开文件的缓冲与写回状态
    directory.go          directoryCache：目录缓存及其锁
    budget.go             chunkCache：内容块与内存预算
    path.go / fetch.go    名字解析、远端填充与预取
    watch.go              推送合并与内核失效请求
    session.go            可取消、可反复恢复的连接监督
    lifecycle.go          宿主回调与启动、停止、关闭边界
  mount/                  cgofuse 适配与挂载生命周期
    host.go               驱动回调、stat 转换、平台兼容行为
    backend.go            viewer 到 vfs.Backend 的适配
    runner.go             驱动与会话的启动、取消、清理
    runner_*.go           平台挂载点规则与参数
    core.go               原 mount API 的兼容别名
  service/                PID、后台进程与平台自启动
  proto/                  帧、消息、压缩与内容流
  node/                   文件元数据与名字、相对路径校验
  index/                  服务端内存索引
  identity/               证书、登记码、凭据存储
  config/                 本地 JSON 配置兼容与存储
  errtoken/               跨层错误类别与共同错误值
  logging/                日志
tests/<模块>/             全部测试源码
tools/test/               集中测试的统一入口
```

## 依赖与状态边界

`vfs` 的生产代码只依赖标准库、`node`、`errtoken`，不导入 `viewer`、`mount` 或 FUSE。
`mount` 依赖 `vfs`、`viewer`、cgofuse，承担两侧适配；CLI 负责装配实际对象。
同一 CLI 二进制仍包含挂载功能，因此完整构建仍需要目标平台的驱动编译依赖。

`Backend` 必须支持并发调用。实际 viewer 每条连接串行访问，连接池承接并行数据操作，
主连接专用于变化通知。连接关闭会关闭订阅通道，使会话监督能够发现断线。

目录缓存的字段、锁和增量修改归 `directoryCache` 管理；文件内容块和预算归
`chunkCache`；每个打开文件的写缓冲归 `openFile`。`FS` 协调跨组件失效，
`RunSession` 负责重连预算、取消和新连接替换。宿主负责接收系统取消信号及真正卸载。
server 的广播队列、失败计数和订阅状态由 `eventHub` 持有独立锁。

## 数据约定

- `node.Node.Mtime` 与 `vfs.Stat.Mtime` 一律为 Unix **纳秒**；只在驱动边界转换为 timespec。
- 本地磁盘路径使用 `filepath`，不会直接作为协议路径发送。
- share 内索引路径是 `share/dir/file`，聚合 API 路径是 `client/share/dir/file`。
- VFS 使用以 `/` 开头的聚合路径，根目录为 `/`。`mount/backend.go` 转换请求路径；
  VFS 在缓存入口按被查询目录和子项名建立一致的绝对路径，避免 listing 与 event 键不同。
- 文件错误继续兼容现有协议中的类别前缀；跨 client 重命名的本地错误值放在 `errtoken`，
  不让 VFS 为了识别一个错误而依赖网络客户端。

## 目录同步与生命周期

`Client.StartSync` 先注册监听，再上传初始目录；上传期间记录的快照与随后磁盘状态比较，
补发创建、修改和删除，随后进入监听循环。监听溢出、错误及每分钟的校正都会重新扫描，
只有成功发布的变化才推进本地已知状态。关闭监听会等待监听循环结束。
网络连接失效后 client 命令仍退出并报告错误，由外部服务管理器决定是否重启。

挂载端持续监督每次断线，重连拨号、握手、等待均接受取消；成功替换连接后继续监督。
重新连接会清理旧视图并沿用已有的脏句柄丢弃策略，不能自动重放未保存的编辑。
停止顺序是取消会话、停止监听、尝试写回、卸载、关闭当前连接。
启动期间收到取消时，会等驱动完成初始化或启动失败，避免在挂载建立前丢失卸载请求。

## 平台扩展

目前正式支持 Windows 和 Linux。通用 Unix 进程操作可以复用，但 Linux 的 XDG
自启动单独放在 `autostart_linux.go`，Windows 注册表实现单独放置。
macOS 自启动目前明确返回“不支持”，不会写入无效的 `.desktop` 文件；挂载同样有显式边界。

接入 macOS 时，应实现挂载点与驱动参数、launchd 集成，并验证 Finder、扩展属性、
大小写及 Unicode 文件名、权限和保存行为。现有宿主适配器保留了 Windows 所需的
权限放宽和部分元数据操作无操作成功策略，尚未把这些当作 macOS 语义。
通过 Darwin 核心交叉编译不代表已经支持或验证真实 macOS 挂载。

## 验证

```sh
go run ./tools/test -count=1 -timeout=120s ./...
go vet ./...
go build ./...
```

Linux 的完整构建和测试需要 FUSE3 头文件、C 编译器，附加 `-tags=fuse3`。
单独验证核心可使用 `go run ./tools/test ./internal/vfs`，不需要 FUSE。
真实 WinFsp 挂载测试默认跳过，安装驱动后设置 `PEERFOLD_E2E_MOUNT=1` 显式运行。
测试外置的工作方式和限制见 [tests/README.md](tests/README.md)。

## 后续可独立进行的整理

server 的握手与请求处理仍可在包内进一步拆成会话和 handler；配置仍保留统一的旧 JSON
结构以兼容已有设备。`Aggregate` 兼容角色字段、协议错误结构化及跨平台元数据能力声明，
应在有迁移方案后分别演进，避免将内部包重构和协议变更捆绑发布。

## 统一安装与维护（已实现）

### 目标与范围

本阶段交付源码安装脚本，不引入桌面界面或安装包。用户运行一次安装入口，就能安装同一个
`peerfold` 程序，再用现有 `peerfold server`、`peerfold client`、`peerfold mount` 选择角色。
再次运行安装入口即更新。维护入口负责清日志、重置设置和卸载，不重复实现业务启动逻辑。

共用的是行为和 Go 实现；操作系统保留各自能直接执行的薄入口。Windows 不需要 PowerShell
执行策略或 Git Bash，Linux/macOS 不需要理解 Windows 脚本。默认用户级安装，不要求管理员。
修改系统驱动等需要提权的步骤，由用户通过系统安装工具完成。

第一版正式支持 Windows amd64 和 Linux amd64/arm64；构建前检查依赖并验证新程序可执行。
macOS 的检测、路径规划和平台接口纳入设计，安装入口明确提示“完整运行支持尚未完成”并退出，
不在用户机器上留下一个声称可用、实际无法挂载的安装。以后通过平台验收再启用，不复制安装逻辑。

### 普通用户入口

```text
setup.bat                 Windows 安装/更新，可双击
setup.sh                  Linux/macOS 安装/更新，使用 sh ./setup.sh
cleanup.bat               Windows 维护菜单，可双击
cleanup.sh                Linux/macOS 维护菜单，使用 sh ./cleanup.sh
```

首次安装需要 Go 和完整源码，Go 最低版本以 `go.mod` 为准，不要求手动执行编译命令。
脚本发现没有 Go 时，说明下一步如何安装，给出官方地址，明确退出；不自动安装系统软件或修改权限。
这项限制写在 README 快速开始里，不把“源码脚本安装”描述成“下载即用”。

薄入口只做四件事：定位脚本所在仓库、检查 Go、编译临时管理工具、原样转发参数并返回退出码。
通过临时可执行文件调用管理工具，避免 `go run` 把非零退出码统一折叠；路径带空格、中文和
从其他工作目录启动都必须支持。Windows 使用 `pushd` 定位并配对 `popd`，不拼接用户参数执行。
自动化使用 `--no-pause`；默认 Windows 包装入口在结束时按键停留，避免双击后看不到结果。

安装成功时保留一份已编译的管理工具。以后 cleanup 优先直接调用这份工具，因此卸载和清理
不依赖 Go、网络或构建缓存；未安装时才回退到源码构建。两端版本不一致时以安装记录对应的
管理工具为准，不把新源码中的删除逻辑直接用于未知格式的旧记录。

### 安装与更新流程

安装界面默认不让用户选择 server/client，也不询问无关的运行参数：

```text
Peerfold 安装

[1/4] 检查环境
[2/4] 编译程序
[3/4] 安装程序
[4/4] 验证安装

安装完成
  程序位置：<实际绝对路径>
  启动服务端：peerfold server
  共享本机目录：peerfold client
  挂载共享目录：peerfold mount
```

具体顺序：

1. 校验系统、CPU、源码根目录和工具链；生成只读安装计划，检查目标位置是否由本工具管理。
2. 检查依赖。Windows CLI 使用 `CGO_ENABLED=0` 构建，单独检查 WinFsp 运行时；
   Linux 使用 `CGO_ENABLED=1` 和 `-tags=fuse3`，检查 C 编译器、FUSE3 头文件及运行库。
   缺失时给出对应系统的准确安装说明，安装器不执行包管理器，也不静默回退到 FUSE2。
3. 在暂存目录编译主程序和管理工具，用暂存主程序执行 `--version`、`--help`。
   编译/验证失败只删除本次临时文件，已安装程序、PATH 和配置保持原样。
4. 更新前重新检查运行实例。只处理程序路径及实例身份可验证的本次安装；有实例正在运行时，
   列出角色并提示先停止后重试。本阶段安装器不调用现有可能强杀进程的 `service.Stop`，
   也不按进程名扫杀。Windows 尚无正常停止通道时，提示先在原窗口 Ctrl-C/正常卸载挂载点。
5. 获取安装锁后再次核对目标和原安装记录。新文件先复制到目标卷的同级暂存文件，
   保留旧文件作为回退副本，完成文件替换后验证目标程序，再提交安装记录。
6. 注册当前用户 PATH。失败时说明“程序安装成功，命令快捷访问尚未配置”，给出完整路径，
   返回部分完成状态；不为了改 PATH 而破坏已能运行的安装。
7. 展示实际版本、位置、已保留的设置和下一步命令，明确是否需要打开新终端。

安装过程不生成新证书、不重新登记、不启用自启动、不顺带启动角色；原有配置及凭据保留。
更新旧版本时也不迁移配置布局。当前统一 CLI 包含 FUSE，因此仅运行 server/client 的用户
在 Linux 源码构建阶段仍需 FUSE 编译依赖；按角色免驱动构建属于另一项工作。

### 文件布局与所有权

| 项目 | Windows | Linux | macOS（预留） |
|---|---|---|---|
| 主程序 | `%LOCALAPPDATA%\Programs\Peerfold\peerfold.exe` | `~/.local/bin/peerfold` | `~/.local/bin/peerfold` |
| 管理工具 | 同目录 `peerfold-manage.exe` | `~/.local/lib/peerfold/peerfold-manage` | `~/.local/lib/peerfold/peerfold-manage` |
| 安装记录 | `%LOCALAPPDATA%\Peerfold\install.json` | `${XDG_STATE_HOME:-~/.local/state}/peerfold/install.json` | `~/Library/Application Support/Peerfold/install.json` |
| 管理入口 | 安装目录中的 `cleanup.bat` | 管理工具同目录 `cleanup.sh` | 管理工具同目录 `cleanup.sh` |

配置与角色日志继续在现有 `~/peerfold-server/`、`~/peerfold-client-<名字>/`、
`~/peerfold-mount/` 中；分享目录保持原位置。当前 CLI 没有持久化文件内容缓存，
“清缓存”第一版只涵盖管理工具自身有记录的暂存文件，不捏造可清理的业务缓存。

安装记录包含：格式版本、安装 ID、系统/CPU、主程序构建信息、主程序/管理工具/辅助入口的路径与摘要，
以及实际添加成功的 PATH 登记；角色配置位置按现有 CLI 布局发现。`peerfold --version` 目前只输出
`v1`，因此更新识别同时记录 Go 构建信息和源码修订状态，不仅比较这个显示字符串。
记录中不保存登录码、token 或证书私钥，日志不打印这些内容。

记录是变更依据，不是任意删除授权。每次执行都重新检查路径属于预期用户目录、记录格式受支持、
文件身份与安装匹配；拒绝跨目录链接、Windows junction、指向分享文件的路径和未经记录的文件。
路径保护要检查祖先目录及文件本身，不只用字符串前缀或目录名判断归属。

PATH 策略：Windows 使用用户注册表 PATH，按完整规范路径去重并广播环境更新，不使用
会截断现有值的 `setx PATH`；只移除安装器原本新增的那一条。Linux 使用标准用户 bin 路径，
缺失时经用户确认追加带标记的 PATH 片段，按已检测的 shell 处理；无法识别的 shell 显示
手动操作说明。安装前已经存在的 PATH 配置不归卸载器删除。第一版不支持自定义安装目录。

### 维护菜单与删除边界

```text
Peerfold 维护

1. 清理日志
2. 重置设置（下次需要重新连接）
3. 卸载程序（默认保留设置）
4. 检查运行环境
0. 退出
```

| 操作 | 程序 | 配置与凭据 | 日志与本工具临时文件 | 分享内容 |
|---|---|---|---|---|
| 清理 | 保留 | 保留 | 清理可确认归属、当前未使用的文件 | 保留 |
| 重置 | 保留 | 删除选定角色的明确文件 | 清理选定角色可清理文件 | 保留 |
| 卸载 | 删除受管理程序、入口及 PATH 登记 | 默认保留 | 默认保留；清除设置时才清理选定角色 | 保留 |

当前进程检查采用保守策略：发现受管理路径或常见程序名下、能验证模块身份的 peerfold 实例时，
更新/重置/卸载退出；日志清理保留全部计划内日志并报告部分完成，尚未实现按运行角色分别跳过。
每个操作先展示要变更的具体路径、
保留项和影响，再确认一次；取消或输入 EOF 均不修改。菜单编号不作为最终删除确认。

重置先选服务端、某个具名共享端、挂载端或全部，按角色展示影响：重置服务端会删除本机证书
和凭据库，其他设备需重新登记；重置 client/mount 仅清该角色凭据。未确认的角色不受影响。
重置必须先正常停止相关实例，并删除其已验证的自启动项，防止系统登录时重新启动未配置进程。
无法正常停止则退出，不回退到强杀。完成后给出重新配置命令。

卸载前同样要求受影响实例已停止；默认保留配置和日志，可明确选择“同时清除设置”。
只删除清单中的文件，遇到目录中其他文件则保留；只删除已清空且属于本工具的目录。
不删除分享内容、源代码、项目 `.artifacts/`、Go 缓存、其他软件共用的 WinFsp/FUSE，
也不再自动删除历史 `peerfold-demo` 目录。

自启动项可能由现有 CLI 创建，未进入安装清单。维护工具只能识别指向受管理程序、角色及参数
能核对的项，计划中逐条列出；不遍历删除所有 `peerfold-*` 项。自启动正在恢复的实例也必须停止。
旧安装没有记录时，只能在预定安装位置验证 Go 模块身份后导入主程序；其他位置的旧程序保留，
角色设置可按明确文件清单重置，不直接删同名文件夹。
角色目录只删 `config.json`、指定日志、PID/state 文件及服务端指定身份文件等明确清单，
未知文件保留。自定义配置位置暂不纳入维护；手动创建的 systemd unit 需自行停用，不能推测全盘路径。

### 失败、回退与并发

- 用用户状态目录中的 OS 文件锁禁止两个安装/卸载同时执行；进程退出后由内核释放，保留的锁文件不代表仍被占用。
- 原程序替换前写入事务记录；程序、管理工具和安装清单作为一组恢复，不能留下混合版本。
- 暂存文件放目标卷，不能跨卷 `rename`；Windows 文件占用导致替换失败时保留旧版并明确报错。
- 下次运行发现未完成事务时，按记录恢复旧版或完成已验证的提交，不能盲删备份。
- PATH 在程序事务提交后配置，失败返回部分完成并保留可用程序；只有配置成功才登记所有权。
  如果 PATH 已写入而安装记录更新失败，宁可保留该条目也不推测归属；再次更新可重试。
  shell 片段与自启动项按读取的内容核对，用户改动后停止覆盖；已成功删除的自启动项不自动重建。
- 清理/重置的删除不可回退，逐项报告成功、跳过和失败；失败不得打印“全部完成”。
- Windows 卸载已安装管理工具时，先将管理工具和批处理入口复制到系统临时目录并转移执行，
  不让运行中的 `.exe` 删除自己，也不用后台延时删除脚本；临时副本归系统临时文件清理。

### 代码边界与调用约定

```text
tools/manage/
  main.go                  命令分派、退出码
  interactive.go           编号菜单、计划展示、确认
internal/installer/
  environment.go           系统、工具链、源码及驱动检查
  paths.go                 用户安装布局与路径保护
  manifest.go              安装记录、格式校验及旧安装导入
  plan.go                  生成可预览操作计划，规划阶段不写文件
  build.go                 编译、构建信息与可执行验证
  transaction.go           独占锁、替换、提交与恢复
  maintenance.go           日志清理、配置重置及卸载
  platform_windows.go      PATH、文件占用及程序身份
  platform.go              PATH 片段校验、自启动命令归属
  platform_unix.go          Unix 锁、Linux 进程/XDG 自启动和 shell PATH
tests/installer/           路径、计划、事务、系统适配测试
tests/manage/              菜单、参数、输出和退出码测试
```

管理工具使用标准库和 `x/sys`，采用与 `internal/service` 一致的 PID/自启动命名，独立核对进程与自启动归属，不导入
`internal/mount`、cgofuse 或整个 CLI，保证缺少 FUSE 时也能运行检查和卸载。
已有 CLI 的正常使用方式保留；本阶段不重做 `server/client/mount` 的交互和自启动功能。

统一内部命令：`install`、`maintain`、`clean`、`reset`、`uninstall`、`doctor`。
setup 包装 `install`，cleanup 无参数包装 `maintain`；cleanup 的首参数可指定其他维护动作。
共用 `--dry-run` 输出计划，角色选择使用 `--component server|client:<name>|mount|all`；
卸载清设置使用显式 `--purge`。自动化可用 `--yes` 跳过已明确作用域的确认，但不能覆盖进程占用、
归属检查或未知记录版本；非交互缺少必要作用域时退出，不默认选择“全部”。

退出码：`0` 完成或无变更，`1` 操作失败，`2` 参数/作用域错误，`3` 环境或平台不满足，
`4` 部分完成，`5` 用户取消，`6` 被运行实例或安装锁阻挡。包装脚本必须保留实际管理工具退出码。

### 验证范围与限制

`tests/installer/` 覆盖安装/更新/卸载、失败回退、中断恢复、作用域、分享目录、未知文件、
PATH 所有权和部分失败、锁、硬链接/符号链接保护；`tests/manage/` 覆盖菜单退出、EOF、参数与只读计划。
Windows 原生集成测试需要 WinFsp，使用真实 Go 构建、临时用户目录和替代的 PATH 接口；
实际运行含空格/中文路径的入口、无 Go 维护及卸载，并验证退出码，不写开发者的用户 PATH。
Windows junction 保护另有独立测试。

Linux 核心测试和 shell 包装测试可在 WSL 执行；包装测试隔离 PATH，以工具替身验证缺少 Go、
原样转发参数、退出码和优先调用已安装管理工具。WSL 没有 FUSE 构建依赖，因此这些检查
不代表完整 Linux 源码安装或真实挂载已验收。macOS 仅预留路径和可编译接口，完整安装仍明确拒绝。

用户安装目录必须位于实际用户 home 内，拒绝其中的 symlink/junction；当前也拒绝 home 外的
`LOCALAPPDATA`/`XDG_STATE_HOME` 重定向。进程扫描以预定路径和常见可执行文件名为范围，
不声称能发现任意改名或自定义配置的外部实例；维护前应自行停止这些实例。
安装事务按文件持久化与恢复，不承诺突然断电下的跨文件系统原子性。
