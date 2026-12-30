# 桌面端构建与发布

[文档目录](../README.md) · [桌面版使用说明](../desktop.md)

Tauri 2 使用系统 WebView 展示界面（Mac 为 WKWebView，Windows 为 WebView2），通过子进程调用 Go 核心。前端使用原生 TypeScript 和 CSS。主程序、共享、挂载与凭据继续沿用现有实现。

## 本地构建

两平台均需要 Node.js、Rust stable 和 Go 1.27+。Mac 另需 Xcode 命令行工具；Windows x64 另需 Visual Studio 2022 Build Tools 的「使用 C++ 的桌面开发」、Windows SDK 和 Rust 的 `x86_64-pc-windows-msvc` 工具链。Windows 的 Go 核心使用纯 Go 构建，无需 WinFsp 开发头文件。用户打开打包后的应用无需这些开发工具。

在 desktop 目录运行以下命令。

    npm ci
    npm run desktop:dev

构建当前平台的桌面应用时运行以下命令。

    npm run desktop:build

Mac 输出位于 `src-tauri/target/release/bundle/macos/Peerfold.app`，Windows 安装器位于 `src-tauri/target/release/bundle/nsis/`。打包前自动编译 Go 核心和维护工具。

## 构建安装包与发布

在 M 系列 Mac 或 Windows x64 的 desktop 目录运行：

```sh
npm ci
npm run test:release
npm run desktop:release -- --version 0.2.0
```

输出为仓库根目录的 `.artifacts/release/peerfold-desktop-0.2.0-darwin-arm64.dmg`。此命令固定构建 ARM64，统一桌面应用与 Go 核心的版本，并核对三个可执行文件的架构、嵌套签名及磁盘映像完整性。最低系统版本与 Go 1.27 的要求一致，为 macOS 13。构建使用 Cargo 锁文件，不会修改源码中的版本号。

Windows 上同一发布命令输出 `.artifacts/release/peerfold-desktop-0.2.0-windows-amd64-setup.exe`，固定构建 x64 MSVC，统一应用与 Go 核心版本，检查三个可执行文件的 PE 架构和核心版本。NSIS 安装器包含后台核心、维护工具、开始菜单入口和卸载程序。Windows 版本号的三个数字部分须不超过 65535。

GitHub Actions 的 **Release packages** 构建 Mac DMG、Windows x64 桌面安装器和 Linux amd64／arm64 CLI 包，不构建 Mac 或 Windows 独立 CLI 包。手动运行工作流时，只上传可从 Actions 详情下载的产物：Mac 为 `release-desktop-darwin-arm64`，Windows 为 `release-desktop-windows-amd64`。Windows 任务会实际安装、检查包内后台接口、启动桌面窗口并卸载；日常 push 和 PR 也会执行此任务。推送 `v*` 版本标签后，各平台构建和检查成功后独立上传到同一 GitHub Release，无需等待其他平台；文件校验值可在 GitHub Release 的 Assets 中查看，不单独发布校验清单。标签使用 `v0.2.0` 这类语义化版本；带预发布后缀的标签会创建预发布 Release，不替换正式最新版。

在打标签前更新[发布说明](../release-notes.md)。GitHub Release 和桌面更新清单共用这份文件。以下以 `v0.2.0` 为例。

```sh
git tag v0.2.0
git push origin v0.2.0
```

安装包使用正常版本名称，发布说明会写明签名状态及安装方式。当前 Mac 临时签名无需 Apple 账号，正式版本的应用内更新仍需配置签名密钥。以后启用正式签名时，需要准备 Apple Developer 账号、Developer ID Application 证书及公证凭据，将其放入 GitHub Actions Secrets，并调整桌面构建入口；该入口会隔离继承的 Apple 凭据，防止桌面构建意外提交公证。签名和公证配置参见 [Tauri 官方说明](https://v2.tauri.app/distribute/sign/macos/)。

## 应用内更新签名

发布签名私钥保存在仓库外，应用只包含公钥。GitHub 仓库需配置 Actions Secret `TAURI_SIGNING_PRIVATE_KEY`，加密私钥另配 `TAURI_SIGNING_PRIVATE_KEY_PASSWORD`。签名必须在发布时可用，正式标签构建缺少密钥会失败，不会生成无法验证的更新。Mac 另生成 `.app.tar.gz` 更新包；Windows 使用同一个 `.exe`。每个平台发布 `update-<系统>-<架构>.json`，内含下载地址与签名，供应用自动读取；这些是更新功能必需的数据，不是用户需要下载的校验清单。更新包签名与系统发布者签名／Apple 公证各自独立。

后台核心和维护工具启用强化运行时签名，不再申请关闭动态库签名验证的权限。

## 本机接口

Rust 只向应用包内 peerfold 发送 `__desktop` 请求，使用 stdin/stdout JSON。登录信息通过 stdin 传入，状态响应排除 token 与证书指纹，复制邀请时显式取得登记信息。后端按操作加锁，后台角色继续使用既有生命周期管理。
