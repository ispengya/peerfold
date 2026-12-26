// Command manage implements setup and cleanup for every supported platform.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ispengya/peerfold/internal/installer"
)

func main() { os.Exit(run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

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
	fs.BoolVar(&a.pause, "pause", a.pause, "结束时等待回车（Windows 包装入口）")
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
		return a, fmt.Errorf("安装需要 --source；请运行 setup 脚本")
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
	r := bufio.NewReader(in)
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
			if answer(r) != "y" {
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
		fmt.Fprintln(out, "卸载默认保留设置。是否同时清除设置？[y/N]")
		if answer(r) == "y" {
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
	e.PrintPlan(p, out)
	if a.dry {
		fmt.Fprintln(out, "仅预览，未修改任何文件。")
		return 0
	}
	if !a.yes {
		fmt.Fprint(out, "确认执行以上操作？[y/N] ")
		if answer(r) != "y" {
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
	return installer.ExitCode(err)
}

func answer(r *bufio.Reader) string {
	s, err := r.ReadString('\n')
	if err != nil && len(s) == 0 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(s))
}
