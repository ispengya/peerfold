# 测试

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

`packages.json` 记录测试分组与被测包的对应关系。统一入口使用 Go 官方的
`-overlay` 功能，把测试源码映射到被测包的编译环境；不往生产目录生成文件，
也不为测试公开私有字段。现有白盒回归测试因此可以完整保留。

这里的 `go.mod` 仅用于阻止根模块把测试素材当作独立业务包扫描。
直接执行根目录的 `go test ./...` 只会检查生产包构建，**不会运行这些集中存放的测试**；
执行完整测试应使用上述统一入口，不要在 `tests/` 下直接运行 `go test`。

新增测试文件放到对应分组，保留原始包名、`_test.go` 文件名和平台构建条件。
新增分组时同时更新 `packages.json`。跨模块流程测试放 `e2e/`，真实驱动挂载测试放 `mount/`。

macOS 的 FSKit 实机验收（会建立独立临时挂载，需已启用 macFUSE）：

```sh
PEERFOLD_E2E_WORKLOADS=1 go run ./tools/test -v -count=1 -timeout=8m -run '^TestDarwinRealBuildWorkloads$' ./internal/mount
```

该测试使用 `/private/tmp/peerfold-workloads-*` 隔离目录与动态 localhost 端口，退出时
卸载磁盘，保留日志及构建产物。npm 使用本地构造的 300 文件包并离线 install/ci；
Maven 使用独立临时仓库，首次运行会下载插件。需 PATH 中有 npm、node、mvn、java。
覆盖创建、时间戳、软链接、明确拒绝的 FSKit 硬链接、依赖重装、内容校验、打包及
再次构建。这是小型固定场景，不代表所有 npm/Maven 项目兼容。
