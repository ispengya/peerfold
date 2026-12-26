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
	if e.GOOS == "darwin" {
		issues = append(issues, "macOS 完整运行支持尚未完成；暂不安装。")
	}
	if (e.GOOS != "linux" && e.GOOS != "windows") || (e.GOARCH != "amd64" && !(e.GOOS == "linux" && e.GOARCH == "arm64")) {
		issues = append(issues, "当前系统/CPU 暂无安装支持。")
	}
	if e.GOOS == "windows" && !winfspAvailable() {
		issues = append(issues, "未检测到 WinFsp 运行时。请从 https://winfsp.dev/ 安装后重试。")
	}
	if e.GOOS == "linux" {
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
	if !build {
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
	if e.GOOS == "linux" {
		if _, err := exec.LookPath("cc"); err != nil {
			if _, err = exec.LookPath("gcc"); err != nil {
				issues = append(issues, "缺少 C 编译器。Debian/Ubuntu: sudo apt install gcc libfuse3-dev fuse3；Fedora: sudo dnf install gcc fuse3-devel fuse3")
			}
		}
		probe := exec.CommandContext(ctx, "sh", "-c", "printf '#include <fuse.h>\\n' | ${CC:-cc} -E -x c -I/usr/include/fuse3 - >/dev/null")
		if err := probe.Run(); err != nil {
			issues = append(issues, "未检测到 FUSE3 头文件；安装 libfuse3-dev（Debian/Ubuntu）或 fuse3-devel（Fedora）。")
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
