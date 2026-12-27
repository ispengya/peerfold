package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"time"

	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/identity"
	"github.com/ispengya/peerfold/internal/installer"
	"github.com/ispengya/peerfold/internal/service"
)

func homeMenu(input io.Reader, out, errout io.Writer) int {
	u := console{bufio.NewReader(input), out}
	// Keep empty, non-interactive invocations useful to scripts.
	if f, ok := input.(*os.File); !ok || !terminal(f) {
		if _, err := u.in.Peek(1); err == io.EOF {
			usage(out)
			return 0
		}
	}
	fmt.Fprintln(out, "\nPeerfold · 在多台电脑之间共享文件")
	checkedSaved := false
	for {
		roles, err := savedRoles()
		if err != nil {
			fmt.Fprintln(errout, "设置读取失败：", err)
			return 1
		}
		if len(roles) == 0 {
			list, err := u.setup()
			if err == io.EOF {
				fmt.Fprintln(out, "已退出。")
				return 0
			}
			if err != nil {
				fmt.Fprintln(errout, "设置未完成：", err)
				continue
			}
			u.startConfigured(list)
			checkedSaved = true
			if list[0].kind == "server" && list[0].running() {
				if err := showInvite(list[0], out); err != nil {
					fmt.Fprintln(errout, err)
				}
			}
			if yes, err := u.confirmDefault("登录电脑后自动启动已启用的功能吗？", "y"); err == nil && yes {
				if err := toggleLogin(true); err != nil {
					fmt.Fprintln(errout, err)
				}
			}
			continue
		}
		if !checkedSaved {
			checkedSaved = true
			var restore []role
			for _, r := range roles {
				if !r.cfg.Paused && !r.running() {
					restore = append(restore, r)
				}
			}
			u.startConfigured(restore)
			continue
		}
		if err := u.manage(roles); err != nil && err != errBack {
			if err == io.EOF {
				return 0
			}
			fmt.Fprintln(errout, "操作未完成：", err)
		}
	}
}

func terminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func toggleLogin(enable bool) error {
	if !enable {
		return removeAutoStart("resume")
	}
	return setAutoStart("resume", "resume")
}

func byKind(roles []role, kind string) *role {
	for i := range roles {
		if roles[i].kind == kind {
			return &roles[i]
		}
	}
	return nil
}

func (u console) manage(roles []role) error {
	fmt.Fprintln(u.out, "\nPeerfold · 本机状态")
	var active, stopped []role
	for _, r := range roles {
		state := "已停止"
		if r.cfg.Paused {
			state = "已暂停"
		}
		if r.running() {
			state = "运行中"
			if path, err := pidFilePath(r.id()); err == nil {
				if data, err := os.ReadFile(filepath.Join(filepath.Dir(path), "status.txt")); err == nil && string(data) == "等待服务端连接" {
					state = string(data)
				}
			}
			active = append(active, r)
		} else {
			stopped = append(stopped, r)
		}
		fmt.Fprintf(u.out, "  %s：%s\n", r.label(), state)
		if r.kind == "server" {
			fmt.Fprintln(u.out, "    监听地址：", r.cfg.Listen)
		} else {
			fmt.Fprintln(u.out, "    服务端：", r.cfg.Server)
		}
		for name, p := range r.cfg.Shares {
			fmt.Fprintf(u.out, "    %s → %s\n", name, p)
		}
		if r.kind == "mount" {
			fmt.Fprintln(u.out, "    位置：", r.cfg.MountPoint)
		}
	}

	fmt.Fprintln(u.out, "\n  1. 打开网络磁盘\n  2. 恢复已启用的功能\n  3. 管理共享文件夹\n  4. 暂停或恢复指定功能\n  5. 网络连接信息\n  6. 登录自启设置\n  7. 停止本机全部服务并退出\n  8. 维护与卸载\n  0. 关闭菜单")
	fmt.Fprintln(u.out, "关闭菜单后，已启动的后台功能会继续运行。")
	for {
		value, err := u.ask("输入编号，直接回车关闭菜单", "")
		if err != nil {
			return err
		}
		switch value {
		case "", "0":
			return io.EOF
		case "1":
			drive := byKind(roles, "mount")
			if drive == nil || !drive.running() {
				fmt.Fprintln(u.out, "网络磁盘尚未挂载，请选择第 4 项配置或恢复挂载。")
				return nil
			}
			return openDrive(drive.cfg.MountPoint)
		case "2":
			var enabled []role
			for _, r := range stopped {
				if !r.cfg.Paused {
					enabled = append(enabled, r)
				}
			}
			if len(enabled) == 0 {
				fmt.Fprintln(u.out, "已启用的功能均在运行。已暂停的功能可从第 4 项恢复。")
				return nil
			}
			fmt.Fprintln(u.out, "准备恢复以下已启用功能：")
			for _, r := range enabled {
				fmt.Fprintln(u.out, "  "+r.label())
			}
			u.startConfigured(enabled)
			return nil
		case "3":
			return u.manageShares(roles)
		case "4":
			return u.manageFunctions(roles)
		case "5":
			if srv := byKind(roles, "server"); srv != nil {
				return showInvite(*srv, u.out)
			}
			fmt.Fprintln(u.out, "当前服务端：", roles[0].cfg.Server)
			yes, err := u.confirm("更新完整连接信息或地址和登录码吗？")
			if err != nil || !yes {
				return err
			}
			return u.editConnection(roles)
		case "6":
			enable := !hasAutoStart("resume")
			question := "关闭登录自启吗？"
			if enable {
				question = "开启登录自启吗？每次登录时恢复已启用的功能，已暂停的功能保持暂停"
			}
			yes, err := u.confirm(question)
			if err != nil || !yes {
				return err
			}
			if err := toggleLogin(enable); err != nil {
				return err
			}
			fmt.Fprintln(u.out, "✓ 登录自启设置已更新。")
			return nil
		case "7":
			yes, err := u.confirm("停止本机全部功能并退出吗？下次需手动恢复，设置和文件会保留")
			if err != nil || !yes {
				return err
			}
			for i := len(roles) - 1; i >= 0; i-- {
				if err := u.stop(roles[i]); err != nil {
					return err
				}
			}
			return io.EOF
		case "8":
			if len(active) > 0 {
				yes, err := u.confirm("维护前需停止本机所有功能（包括共享和挂载）。现在停止并进入维护吗？")
				if err != nil || !yes {
					return err
				}
				for i := len(active) - 1; i >= 0; i-- {
					if err := u.stop(active[i]); err != nil {
						return err
					}
				}
			}
			return u.maintenance()
		default:
			fmt.Fprintln(u.out, "请输入 0 到 8 之间的编号。")
		}
	}
}

func (u console) manageFunctions(roles []role) error {
	var labels []string
	for _, r := range roles {
		action := "恢复 · "
		if r.running() {
			action = "暂停 · "
		}
		labels = append(labels, action+r.label())
	}
	drive := byKind(roles, "mount")
	if drive == nil {
		labels = append(labels, "配置并挂载网络磁盘")
	}
	choice, err := u.choose("请选择要暂停或恢复的功能", labels...)
	if err != nil {
		return err
	}
	if choice > len(roles) {
		return u.addRole(roles, "mount")
	}
	r := roles[choice-1]
	if r.running() {
		if r.kind == "server" {
			yes, err := u.confirm("停止服务端将断开整个网络，继续吗？")
			if err != nil || !yes {
				return err
			}
		}
		return u.stop(r)
	}
	if r.cfg.Paused {
		fmt.Fprintln(u.out, "将恢复：", r.label())
		if r.kind == "mount" {
			fmt.Fprintln(u.out, "将重新检查网络挂载名额及本机驱动。")
		}
		yes, err := u.confirm("恢复这个已暂停的功能吗？")
		if err != nil || !yes {
			return err
		}
	}
	if r.kind == "mount" {
		return u.startMount(r)
	}
	return startRole(r, u.out)
}

func (u console) stop(r role) error {
	pid, alive, err := readPID(r.id())
	if err != nil {
		return err
	}
	if alive {
		stop := killProcess
		if p, err := service.ReadIndexingState(r.id()); r.kind == "client" && err == nil && p.PID == pid && (p.Phase == "counting" || p.Phase == "watching" || p.Phase == "scanning" || p.Phase == "reconciling") {
			stop = func(pid int) error { return service.RequestStop(pid, 15*time.Second) }
		}
		if err := stop(pid); err != nil {
			return err
		}
	}
	if err := clearPID(r.id()); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := setPaused(r, true); err != nil {
		return err
	}
	fmt.Fprintln(u.out, "✓ 已停止："+r.label())
	return nil
}

func (u console) manageShares(roles []role) error {
	var clients []role
	var labels []string
	for _, r := range roles {
		if r.kind == "client" {
			clients = append(clients, r)
			labels = append(labels, r.cfg.ClientName)
		}
	}
	if len(clients) == 0 {
		return u.addRole(roles, "client")
	}
	r := clients[0]
	if len(clients) > 1 {
		i, err := u.choose("请选择要修改的共享", labels...)
		if err != nil {
			return err
		}
		r = clients[i-1]
	}
	cfg := r.cfg
	var names []string
	options := []string{"添加共享文件夹"}
	for n := range cfg.Shares {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		options = append(options, fmt.Sprintf("取消共享 %s（%s），保留本地文件", n, cfg.Shares[n]))
	}
	i, err := u.choose("管理共享文件夹", options...)
	if err != nil {
		return err
	}
	if i == 1 {
		if err := u.shareFolder(&cfg); err != nil {
			return err
		}
	} else {
		if len(names) == 1 {
			return errors.New("这是最后一个共享目录。要暂时停止共享，请在主菜单选择暂停共享。")
		}
		delete(cfg.Shares, names[i-2])
	}
	yes, err := u.confirm("保存更改吗？正在运行的共享会短暂重启")
	if err != nil || !yes {
		return err
	}
	if err := prepareShares(cfg); err != nil {
		return err
	}
	active := r.running()
	if active {
		if err := u.stop(r); err != nil {
			return err
		}
	}
	latest, err := config.Load(r.path)
	if err != nil {
		return err
	}
	latest.Shares = cfg.Shares
	if err := config.Save(r.path, latest); err != nil {
		return err
	}
	if active {
		return startRole(r, u.out)
	}
	return nil
}

func (u console) addRole(roles []role, kind string) error {
	var cfg = config.Default()
	var code identity.LoginCode
	var err error
	if srv := byKind(roles, "server"); srv != nil {
		cfg.Server = dialAddress(srv.cfg.Listen)
		code, err = serverCode(srv.path)
	} else {
		cfg.Server, code, err = u.connection(roles[0].cfg.Server)
	}
	if err != nil {
		return err
	}
	name, err := u.deviceName()
	if err != nil {
		return err
	}
	r, err := u.newRole(kind, name, cfg.Server)
	if err != nil {
		return err
	}
	if _, err := os.Stat(r.path); err == nil {
		return errors.New("该功能的配置已存在，请从主菜单管理，或使用其他电脑名称")
	} else if !os.IsNotExist(err) {
		return err
	}
	for _, dir := range r.cfg.Shares {
		fmt.Fprintln(u.out, "网络内的电脑可读写：", dir)
	}
	ok, err := u.confirm("保存并启动吗？")
	if err != nil || !ok {
		return err
	}
	if err := saveRoles([]role{r}, code); err != nil {
		return err
	}
	r.cfg, err = config.Load(r.path)
	if err != nil {
		return err
	}
	if r.kind == "mount" {
		return u.startMount(r)
	}
	return startRole(r, u.out)
}

func (u console) editConnection(roles []role) error {
	var targets []role
	original := roles[0].cfg.Server
	for _, r := range roles {
		if r.kind == "server" {
			return errors.New("本机创建的网络请从服务端菜单查看登录码")
		}
		if r.running() {
			return errors.New("请先暂停共享并卸载磁盘，再更新连接信息")
		}
		targets = append(targets, r)
	}
	addr, code, err := u.connection(targets[0].cfg.Server)
	if err != nil {
		return err
	}
	for i := range targets {
		r := &targets[i]
		if r.cfg.Server != original {
			return errors.New("检测到多套网络设置，请分别使用 peerfold client 或 peerfold mount 修改")
		}
		r.cfg.Server = addr
		applyLoginCode(&r.cfg, code, credentialName(r.cfg))
	}
	yes, err := u.confirm("将上面所有功能连接到 " + addr + " ？目录和文件保持原样")
	if err != nil || !yes {
		return err
	}
	for _, r := range targets {
		if err := config.Save(r.path, r.cfg); err != nil {
			return err
		}
	}
	var enabled []role
	for _, r := range targets {
		if !r.cfg.Paused {
			enabled = append(enabled, r)
		}
	}
	u.startConfigured(enabled)
	return nil
}

func openDrive(path string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", path).Run()
	case "windows":
		cmd := exec.Command("explorer.exe", path)
		if err := cmd.Start(); err != nil {
			return err
		}
		go cmd.Wait()
		return nil
	default:
		return exec.Command("xdg-open", path).Run()
	}
}

func (u console) maintenance() error {
	e, err := installer.Current("")
	if err != nil {
		return err
	}
	if _, err := os.Stat(e.Layout.Manager); os.IsNotExist(err) {
		fmt.Fprintln(u.out, "未找到安装记录。若只解压使用，请先停止本机全部服务并关闭登录自启，再删除解压文件夹。设置和共享文件会保留。")
		return nil
	} else if err != nil {
		return err
	}
	fmt.Fprintln(u.out, "维护入口：", e.Layout.Manager)
	fmt.Fprintln(u.out, "卸载程序默认保留设置、登录凭据和日志。共享文件始终保留。")

	yes, err := u.confirm("关闭此菜单并进入维护工具吗？")
	if err != nil || !yes {
		return err
	}
	if err := launchMaintenance(e.Layout.Manager); err != nil {
		return err
	}
	return io.EOF
}

func (u console) startConfigured(roles []role) {
	for _, r := range roles {
		var err error
		if r.kind == "mount" {
			err = u.startMount(r)
		} else {
			err = startRole(r, u.out)
		}
		if err != nil {
			fmt.Fprintf(u.out, "未启动%s：%v\n", r.label(), err)
			if r.kind == "server" {
				return
			}
		}
	}
}

func (u console) startMount(r role) error {
	for {
		err := startRole(r, u.out)
		if err == nil {
			return nil
		}
		fmt.Fprintln(u.out, "挂载暂未完成：", err)
		if !errors.Is(err, errMountDriver) {
			return setPaused(r, true)
		}
		choice, err := u.choose("挂载驱动", "打开驱动安装说明", "已安装，重新检查并挂载", "稍后处理，继续使用其他功能")
		if err == errBack || err == io.EOF || choice == 3 {
			return setPaused(r, true)
		}
		if err != nil {
			return err
		}
		if choice == 1 {
			url := "https://github.com/libfuse/libfuse#installation"
			if runtime.GOOS == "darwin" {
				url = "https://macfuse.github.io/"
			}
			if runtime.GOOS == "windows" {
				url = "https://winfsp.dev/"
			}
			if err := openDrive(url); err != nil {
				fmt.Fprintln(u.out, "请在浏览器打开：", url)
			}
		}
	}
}
