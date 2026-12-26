package installer

import (
	"context"
	"debug/buildinfo"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

func (e *Engine) buildPrograms(ctx context.Context, source, bin, manager string, out io.Writer) error {
	if issues := e.Doctor(ctx, true); len(issues) > 0 {
		return failure(3, "%s", strings.Join(issues, "\n"))
	}
	for _, target := range []struct{ path, pkg string }{{bin, "./cmd/peerfold"}, {manager, "./tools/manage"}} {
		args := []string{"build", "-o", target.path}
		if e.GOOS == "linux" {
			args = append(args, "-tags=fuse3")
		}
		args = append(args, target.pkg)
		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Dir = source
		cmd.Stdout = out
		cmd.Stderr = out
		cmd.Env = buildEnvironment(e.GOOS, e.GOARCH)
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("编译 %s：%w", target.pkg, err)
		}
	}
	if out, err := exec.CommandContext(ctx, manager, "--help").CombinedOutput(); err != nil {
		return fmt.Errorf("验证管理工具：%w：%s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func buildEnvironment(goos, arch string) []string {
	var env []string
	for _, v := range os.Environ() {
		key := strings.SplitN(v, "=", 2)[0]
		switch strings.ToUpper(key) {
		case "GOOS", "GOARCH", "CGO_ENABLED", "GOFLAGS":
			continue
		}
		env = append(env, v)
	}
	cgo := "0"
	if goos == "linux" {
		cgo = "1"
	}
	return append(env, "GOOS="+goos, "GOARCH="+arch, "CGO_ENABLED="+cgo, "GOFLAGS=")
}

func buildDescription(path string) string {
	i, err := buildinfo.ReadFile(path)
	if err != nil {
		return "unknown"
	}
	value := i.GoVersion
	for _, s := range i.Settings {
		if s.Key == "vcs.revision" || s.Key == "vcs.modified" {
			value += " " + s.Key + "=" + s.Value
		}
	}
	return value
}
