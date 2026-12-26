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
