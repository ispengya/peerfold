// Command manage implements setup and cleanup for every supported platform.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"github.com/ispengya/peerfold/internal/service"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/ispengya/peerfold/internal/installer"
)

func main() {
	// Windows must release the menu executable before maintenance checks it.
	if pid, err := strconv.Atoi(os.Getenv("PEERFOLD_WAIT_PARENT")); err == nil && pid > 0 {
		_ = os.Unsetenv("PEERFOLD_WAIT_PARENT")
		deadline := time.Now().Add(15 * time.Second)
		for service.IsProcessAlive(pid) && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
	}
	os.Exit(run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

type arguments struct {
	action, source, bundle, component string
	yes, dry, purge, pause, noPause   bool
}

func parse(args []string, errout io.Writer) (arguments, error) {
	a := arguments{action: "maintain", pause: os.Getenv("PEERFOLD_PAUSE") == "1"}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		a.action = args[0]
		args = args[1:]
	}
	if a.action == "maintain" && len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		a.action = args[0]
		args = args[1:]
	}
	fs := flag.NewFlagSet("peerfold-manage", flag.ContinueOnError)
	fs.SetOutput(errout)
	fs.StringVar(&a.bundle, "bundle", "", "解压后的预编译包目录")
	fs.StringVar(&a.source, "source", "", "完整源码目录（setup 自动传入）")
	fs.StringVar(&a.component, "component", "", "server、client:<name>、mount 或 all")
	fs.BoolVar(&a.yes, "yes", false, "确认已明确作用域的操作")
	fs.BoolVar(&a.dry, "dry-run", false, "只显示计划，不修改文件")
	fs.BoolVar(&a.purge, "purge", false, "卸载时同时删除明确选定的设置")
	fs.BoolVar(&a.pause, "pause", a.pause, "结束时等待回车")
	fs.BoolVar(&a.noPause, "no-pause", false, "结束时不等待回车")
	fs.Usage = func() {
		fmt.Fprintln(errout, "用法：peerfold-manage install|maintain|clean|reset|uninstall|doctor [选项]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return a, err
	}
	if fs.NArg() != 0 {
		return a, fmt.Errorf("多余参数：%s", fs.Arg(0))
	}
	switch a.action {
	case "install", "maintain", "clean", "reset", "uninstall", "doctor":
	default:
		return a, fmt.Errorf("未知操作：%s", a.action)
	}
	if a.bundle != "" {
		if a.source != "" || a.action != "install" {
			return a, fmt.Errorf("--bundle 只用于预编译安装，不能同时使用 --source")
		}
		a.source = a.bundle
	}
	if a.action == "install" && a.source == "" {
		return a, fmt.Errorf("安装需要 --source 或 --bundle；Linux 可运行 setup.sh")
	}
	if a.purge && a.action != "uninstall" {
		return a, fmt.Errorf("--purge 仅用于 uninstall")
	}
	if a.component != "" && (a.action == "install" || a.action == "doctor" || a.action == "maintain" || (a.action == "uninstall" && !a.purge)) {
		return a, fmt.Errorf("该操作不接受 --component；卸载清设置请同时使用 --purge")
	}
	return a, nil
}

func run(ctx context.Context, args []string, in io.Reader, out, errout io.Writer) int {
	a, err := parse(args, errout)
	if err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		fmt.Fprintln(errout, err)
		return 2
	}
	r := bufio.NewReader(lineInput{in})
	if a.pause && !a.noPause {
		defer func() { fmt.Fprint(out, "\n按回车关闭窗口…"); _, _ = r.ReadString('\n') }()
	}
	e, err := installer.Current(a.source)
	if err != nil {
		fmt.Fprintln(errout, err)
		return 3
	}
	e.Precompiled = a.bundle != ""
	if a.action == "maintain" {
		if a.yes {
			fmt.Fprintln(errout, "自动化请明确指定 clean/reset/uninstall/doctor，不默认执行维护菜单。")
			return 2
		}
		action, ok := menu(r, out)
		if !ok {
			return 5
		}
		a.action = action
	}
	if a.action == "doctor" {
		fmt.Fprintln(out, "Peerfold 环境检查\n程序位置：", e.Layout.Bin, "\n安装记录：", e.Layout.Manifest)
		issues := e.Doctor(ctx, a.source != "")
		for _, issue := range issues {
			fmt.Fprintln(errout, issue)
		}
		if len(issues) > 0 {
			return 3
		}
		fmt.Fprintln(out, "环境检查通过。")
		return 0
	}
	if recovery, err := e.RecoveryPlan(); err != nil {
		fmt.Fprintln(errout, err)
		return installer.ExitCode(err)
	} else if recovery != nil {
		e.PrintPlan(recovery, out)
		if a.dry {
			fmt.Fprintln(out, "仅预览，未恢复事务。")
			return 0
		}
		if !a.yes {
			fmt.Fprint(out, "确认先恢复以上事务？[y/N] ")
			if !confirmed(r) {
				return 5
			}
		}
		if err = e.Recover(); err != nil {
			fmt.Fprintln(errout, err)
			return installer.ExitCode(err)
		}
	}
	if (a.action == "reset" || a.purge) && a.component == "" {
		if a.yes || a.dry {
			fmt.Fprintln(errout, "请明确指定 --component server|client:<name>|mount|all")
			return 2
		}
		components, err := e.Components()
		if err != nil {
			fmt.Fprintln(errout, err)
			return 1
		}
		if len(components) == 0 {
			fmt.Fprintln(out, "没有发现角色设置。")
			return 0
		}
		component, ok := selectComponent(r, out, components)
		if !ok {
			return 5
		}
		a.component = component
	}
	if a.action == "uninstall" && !a.purge && !a.yes && !a.dry {
		fmt.Fprintln(out, "卸载默认保留设置。是否同时清除设置？输入 y 确认，回车保留设置。")
		if confirmed(r) {
			a.purge = true
			components, err := e.Components()
			if err != nil {
				fmt.Fprintln(errout, err)
				return 1
			}
			if len(components) > 0 {
				c, ok := selectComponent(r, out, components)
				if !ok {
					return 5
				}
				a.component = c
			} else {
				a.component = "all"
			}
		}
	}
	options := installer.Options{Component: a.component, Purge: a.purge}
	p, err := e.Plan(a.action, options)
	if err != nil {
		fmt.Fprintln(errout, err)
		return installer.ExitCode(err)
	}
	if a.action == "install" {
		fmt.Fprintln(out, "欢迎使用 Peerfold")
		if e.Precompiled {
			fmt.Fprintln(out, "已包含主程序和维护工具，无需安装 Go。")
		}
	}
	e.PrintPlan(p, out)
	if a.dry {
		fmt.Fprintln(out, "仅预览，未修改任何文件。")
		return 0
	}
	if !a.yes {
		fmt.Fprint(out, "请输入 y 确认执行，直接回车取消 [y/N]：")
		if !confirmed(r) {
			fmt.Fprintln(out, "已取消，未修改文件。")
			return 5
		}
	}
	if a.action == "install" {
		err = e.Install(ctx, p, out)
	} else {
		err = e.Maintain(p, out)
	}
	if err != nil {
		fmt.Fprintln(errout, err)
	}
	if err == nil && a.action == "install" && !a.yes {
		fmt.Fprint(out, "\n现在打开 Peerfold 吗？回车开始设置，输入 n 稍后再说 [Y/n]：")
		value, readErr := r.ReadString('\n')
		choice := strings.ToLower(strings.TrimSpace(value))
		if readErr == nil && (choice == "" || choice == "y" || choice == "yes" || choice == "是") {
			cmd := exec.CommandContext(ctx, e.Layout.Bin)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, errout
			if err := cmd.Run(); err != nil {
				fmt.Fprintf(errout, "已安装。未能完成首次设置：%v。请重新运行 peerfold。\n", err)
			}
		}
	}
	return installer.ExitCode(err)
}

func confirmed(r *bufio.Reader) bool {
	switch answer(r) {
	case "y", "yes", "是":
		return true
	}
	return false
}

func answer(r *bufio.Reader) string {
	s, err := r.ReadString('\n')
	if err != nil && len(s) == 0 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(s))
}

// Read only the current prompt. A later CLI process must receive its own input
// directly from the terminal, without buffered answers or a blocked copy goroutine.
type lineInput struct{ io.Reader }

func (r lineInput) Read(p []byte) (int, error) {
	if len(p) > 1 {
		p = p[:1]
	}
	return r.Reader.Read(p)
}
