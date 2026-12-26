package installer

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func Current(source string) (*Engine, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	l, err := UserLayout(home, os.Getenv("LOCALAPPDATA"), os.Getenv("XDG_STATE_HOME"), runtime.GOOS)
	if err != nil {
		return nil, err
	}
	if source != "" {
		source, err = filepath.Abs(source)
		if err != nil {
			return nil, err
		}
	}
	e := &Engine{Layout: l, Source: source, GOOS: runtime.GOOS, GOARCH: runtime.GOARCH}
	e.defaults()
	return e, nil
}

func (e *Engine) Doctor(ctx context.Context, build bool) []string {
	e.defaults()
	var issues []string
	if issue := platformSupported(e.GOOS, e.GOARCH); issue != "" {
		issues = append(issues, issue)
	}
	// Only a runtime diagnostic checks optional mount dependencies.
	if !build && e.GOOS == "darwin" {
		if _, err := os.Stat("/usr/local/lib/libfuse.2.dylib"); err != nil {
			issues = append(issues, "挂载需要最新版 macFUSE 和 macOS 15.4+，使用 FSKit 用户态后端；仅共享文件或运行服务端可跳过。")
		}
	}
	if !build && e.GOOS == "windows" && !winfspAvailable() {
		issues = append(issues, "未检测到 WinFsp 运行时。请从 https://winfsp.dev/ 安装后重试。")
	}
	if !build && e.GOOS == "linux" {
		if _, err := exec.LookPath("fusermount3"); err != nil {
			issues = append(issues, "未找到 fusermount3；请安装 fuse3 运行时。")
		}
		if _, err := os.Stat("/dev/fuse"); err != nil {
			issues = append(issues, "无法访问 /dev/fuse；请启用 FUSE 或核对容器/系统挂载权限。")
		}
	}
	if m, err := e.loadManifest(); err != nil {
		issues = append(issues, err.Error())
	} else if err = e.checkFiles(m); err != nil {
		issues = append(issues, err.Error())
	}
	if !build || e.Precompiled {
		return issues
	}
	b, err := os.ReadFile(filepath.Join(e.Source, "go.mod"))
	if err != nil || !strings.Contains(strings.ReplaceAll(string(b), "\r\n", "\n"), "module github.com/ispengya/peerfold\n") {
		issues = append(issues, "请从完整 peerfold 源码目录运行 setup。")
		return issues
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		return append(issues, "未找到 Go，请从 https://go.dev/dl/ 安装后重新打开终端。")
	}
	c := exec.CommandContext(ctx, goBin, "env", "GOVERSION")
	c.Dir = e.Source
	if out, err := c.CombinedOutput(); err != nil {
		issues = append(issues, fmt.Sprintf("Go 工具链不可用：%s", strings.TrimSpace(string(out))))
	}
	if e.GOOS == "darwin" {
		if err := exec.CommandContext(ctx, "xcrun", "--find", "clang").Run(); err != nil {
			issues = append(issues, "缺少 Xcode 命令行工具，请执行 xcode-select --install")
		}
	}
	if e.GOOS == "linux" {
		if _, err := exec.LookPath("cc"); err != nil {
			if _, err = exec.LookPath("gcc"); err != nil {
				issues = append(issues, "缺少 C 编译器。Debian/Ubuntu: sudo apt install gcc libfuse3-dev fuse3；Fedora: sudo dnf install gcc fuse3-devel fuse3")
			}
		}
	}
	if e.GOOS == "linux" || e.GOOS == "darwin" {
		includes := "-DFUSE_USE_VERSION=39 -I/usr/include/fuse3"
		hint := "未检测到 FUSE3 头文件；安装 libfuse3-dev（Debian/Ubuntu）或 fuse3-devel（Fedora）。"
		if e.GOOS == "darwin" {
			includes = "-DFUSE_USE_VERSION=28 -I/usr/local/include/fuse -I/usr/local/include/osxfuse/fuse"
			hint = "源码构建需要 macFUSE 头文件，请安装 macFUSE 或使用预编译包。"
		}
		probe := exec.CommandContext(ctx, "sh", "-c", "${CC:-cc} ${CGO_CFLAGS:-} -D_FILE_OFFSET_BITS=64 -E -x c "+includes+" -")
		probe.Stdin = strings.NewReader("#include <fuse.h>\n")
		if err := probe.Run(); err != nil {
			issues = append(issues, hint)
		}
	}
	return issues
}

func verifyProgram(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, path, "--version").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("验证程序失败：%w", err)
	}
	v := strings.TrimSpace(string(b))
	if !strings.HasPrefix(v, "peerfold ") {
		return "", fmt.Errorf("不是有效 peerfold 程序：%s", path)
	}
	if _, err = exec.CommandContext(ctx, path, "--help").CombinedOutput(); err != nil {
		return "", err
	}
	return v, nil
}
