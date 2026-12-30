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
