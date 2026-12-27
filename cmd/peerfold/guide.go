package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/identity"
	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/pathguard"
	"github.com/ispengya/peerfold/internal/paths"
	"github.com/ispengya/peerfold/internal/service"
	"github.com/ispengya/peerfold/internal/viewer"
)

var errBack = errors.New("返回上级菜单")
var errMountDriver = errors.New("挂载驱动需要安装或授权")

type console struct {
	in  *bufio.Reader
	out io.Writer
}

func (u console) ask(question, fallback string) (string, error) {
	fmt.Fprint(u.out, question)
	if fallback != "" {
		fmt.Fprintf(u.out, " [%s]", fallback)
	}
	fmt.Fprint(u.out, "：")
	line, err := u.in.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	line = strings.TrimSpace(line)
	if line == "" {
		line = fallback
	}
	return line, nil
}

func (u console) choose(title string, options ...string) (int, error) {
	fmt.Fprintln(u.out, "\n"+title)
	for i, opt := range options {
		fmt.Fprintf(u.out, "  %d. %s\n", i+1, opt)
	}
	fmt.Fprintln(u.out, "  0. 返回上级菜单（首次设置时退出）")
	for {
		a, err := u.ask("请输入编号", "")
		if err != nil {
			return 0, err
		}
		if a == "0" {
			return 0, errBack
		}
		for i := range options {
			if a == fmt.Sprint(i+1) {
				return i + 1, nil
			}
		}
		fmt.Fprintf(u.out, "请输入 0 到 %d 之间的编号。\n", len(options))
	}
}

func (u console) confirm(label string) (bool, error) {
	return u.confirmDefault(label, "n")
}

func (u console) confirmDefault(label, fallback string) (bool, error) {
	for {
		a, err := u.ask(label+"（y 是，n 否，回车采用方括号内选项）", fallback)
		if err != nil {
			return false, err
		}
		switch strings.ToLower(a) {
		case "y", "yes", "是":
			return true, nil
		case "n", "no", "否":
			return false, nil
		default:
			fmt.Fprintln(u.out, "请输入 y 或 n。")
		}
	}
}

type role struct {
	kind, path string
	cfg        config.Config
}

func (r role) id() string {
	if r.kind == "client" {
		return "client-" + r.cfg.ClientName
	}
	if r.kind == "mount" {
		return paths.MountComponent(filepath.Dir(r.path))
	}
	return r.kind
}
func (r role) label() string {
	switch r.kind {
	case "server":
		return "服务端"
	case "client":
		return "本机共享 · " + r.cfg.ClientName
	default:
		return "网络磁盘 · " + r.cfg.Server
	}
}
func (r role) running() bool {
	_, alive, _ := readPID(r.id())
	return alive
}

func savedRoles() ([]role, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	serverPath, err := config.ServerPath()
	if err != nil {
		return nil, err
	}
	roles := []role{{kind: "server", path: serverPath}}
	dirs, err := paths.ClientDirs(home)
	if err != nil {
		return nil, err
	}
	for _, dir := range dirs {
		roles = append(roles, role{kind: "client", path: filepath.Join(dir, "config.json")})
	}
	mountDirs, err := paths.MountDirs(home)
	if err != nil {
		return nil, err
	}
	for _, dir := range mountDirs {
		roles = append(roles, role{kind: "mount", path: filepath.Join(dir, "config.json")})
	}
	saved := roles[:0]
	for _, r := range roles {
		cfg, err := config.Load(r.path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("读取设置 %s：%w", r.path, err)
		}
		if r.kind == "client" && cfg.ClientName == "" {
			cfg.ClientName = filepath.Base(filepath.Dir(r.path))
		}
		if r.kind == "mount" && cfg.MountPoint == "" {
			cfg.MountPoint, err = mount.DefaultMountPoint()
			if err != nil {
				return nil, err
			}
		}
		if r.kind == "server" && cfg.Listen == "" {
			cfg.Listen = config.Default().Listen
		}
		if r.kind == "client" && (!validDevice(cfg.ClientName) || filepath.Base(filepath.Dir(r.path)) != cfg.ClientName) {
			return nil, fmt.Errorf("请核对共享电脑名称：%s", r.path)
		}
		r.cfg = cfg
		saved = append(saved, r)
	}
	return saved, nil
}

func validDevice(name string) bool {
	return node.ValidName(name) && !strings.ContainsAny(name, ":\x00\r\n")
}

func serverCode(path string) (identity.LoginCode, error) {
	dir := filepath.Dir(path)
	id, err := identity.LoadOrCreateServer(dir)
	if err != nil {
		return identity.LoginCode{}, err
	}
	secret, err := identity.LoadOrCreateEnrollSecret(dir)
	if err != nil {
		return identity.LoginCode{}, err
	}
	return identity.LoginCode{Fingerprint: id.Fingerprint(), Secret: secret}, nil
}

func showInvite(r role, out io.Writer) error {
	code, err := serverCode(r.path)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "\n在其他电脑上选择「加入已有网络」。只把以下信息交给可信设备。")
	host, port, err := net.SplitHostPort(r.cfg.Listen)
	if err != nil {
		return err
	}
	if host == "" || host == "::" || host == "0.0.0.0" {
		addrs, _ := net.InterfaceAddrs()
		for _, addr := range addrs {
			if a, ok := addr.(*net.IPNet); ok && a.IP.To4() != nil && a.IP.IsGlobalUnicast() {
				address := net.JoinHostPort(a.IP.String(), port)
				fmt.Fprintln(out, "局域网地址：", address)
				fmt.Fprintln(out, "完整连接信息（复制下面一整行）：")
				fmt.Fprintln(out, connectionInfo(address, code))
			}
		}
	} else {
		fmt.Fprintln(out, "网络地址：", r.cfg.Listen)
		fmt.Fprintln(out, "完整连接信息（复制下面一整行）：")
		fmt.Fprintln(out, connectionInfo(r.cfg.Listen, code))
	}
	fmt.Fprintln(out, "登录码：", code.String())
	return nil
}

func (u console) shareFolder(cfg *config.Config) error {
	name, err := u.ask("共享名称（其他电脑看到的名字）", "文档")
	if err != nil {
		return err
	}
	if !node.ValidName(name) || strings.ContainsAny(name, "=:\x00") {
		return errors.New("共享名称不能包含路径分隔符、冒号或等号")
	}
	if _, exists := cfg.Shares[name]; exists {
		return errors.New("这个共享名称已存在，请选择其他名称")
	}
	path, err := u.ask("共享文件夹的完整路径（不存在时会创建）", defaultShareDir(cfg.ClientName))
	if err != nil {
		return err
	}
	path = strings.Trim(path, "\"")
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		path = filepath.Join(home, path[2:])
	}
	if !filepath.IsAbs(path) {
		return errors.New("请输入完整目录路径，如 /Users/me/Documents")
	}
	path = filepath.Clean(path)
	if cfg.Shares == nil {
		cfg.Shares = map[string]string{}
	}
	cfg.Shares[name] = path
	return nil
}

func (u console) setup() ([]role, error) {
	fmt.Fprintln(u.out, "创建网络和共享文件夹可直接使用。只有当本机需要显示网络磁盘时，才会检查挂载驱动。")
	var purpose, choice int
	var err error
	for {
		purpose, err = u.choose("第 1 步 · 这台电脑如何连接？", "创建新网络（这台电脑作为服务端，使用期间需要保持在线）", "加入已有网络（粘贴完整连接信息，也可分别填写地址和登录码）", "维护与卸载")
		if err == errBack {
			return nil, io.EOF
		}
		if err != nil {
			return nil, err
		}
		if purpose == 3 {
			if err := u.maintenance(); err != nil {
				return nil, err
			}
			continue
		}
		roles := []string{"共享本机文件夹，让其他电脑访问", "访问其他电脑的文件，在本机显示为磁盘", "共享本机文件夹，同时挂载"}
		title := "第 2 步 · 这台电脑要做什么？"
		if purpose == 1 {
			fmt.Fprintln(u.out, "\n以下选项均包含服务端。使用这个网络期间，请保持这台电脑在线。")
			title = "第 2 步 · 已包含服务端，这台电脑还要做什么？"
			roles = append([]string{"只运行服务端"}, roles...)
		}
		choice, err = u.choose(title, roles...)
		if err == errBack {
			continue
		}
		if err != nil {
			return nil, err
		}
		break
	}
	var list []role
	var code identity.LoginCode
	var addr string
	if purpose == 1 {
		choice--
		cfg := config.Default()
		// AirPlay Receiver often occupies TCP 7000 on macOS.
		if listener, listenErr := net.Listen("tcp", cfg.Listen); listenErr == nil {
			listener.Close()
		} else {
			cfg.Listen, err = u.ask("默认端口已被占用，回车改用 7001 或输入其他监听地址", "0.0.0.0:7001")
			if err != nil {
				return nil, err
			}
			listener, err := net.Listen("tcp", cfg.Listen)
			if err != nil {
				return nil, fmt.Errorf("无法监听该地址，请检查端口是否已被占用：%w", err)
			}
			host, _, _ := net.SplitHostPort(cfg.Listen)
			cfg.Listen = net.JoinHostPort(host, fmt.Sprint(listener.Addr().(*net.TCPAddr).Port))
			listener.Close()
		}
		cfg.Server = dialAddress(cfg.Listen)
		path, err := config.ServerPath()
		if err != nil {
			return nil, err
		}
		list = append(list, role{"server", path, cfg})
		addr = cfg.Server
	} else {
		addr, code, err = u.connection("")
		if err != nil {
			return nil, err
		}
	}
	if choice != 0 {
		name, err := u.deviceName()
		if err != nil {
			return nil, err
		}
		for _, kind := range []string{"client", "mount"} {
			if (choice == 1 && kind == "mount") || (choice == 2 && kind == "client") {
				continue
			}
			item, err := u.newRole(kind, name, addr)
			if err != nil {
				return nil, err
			}
			list = append(list, item)
		}
	}
	fmt.Fprintln(u.out, "\n准备启动以下功能，关闭菜单后会继续在后台运行。")
	for _, r := range list {
		fmt.Fprintln(u.out, "  "+r.label())
		if r.kind == "server" {
			fmt.Fprintln(u.out, "  监听地址：", r.cfg.Listen)
		}
		if r.kind == "mount" {
			fmt.Fprintln(u.out, "  挂载位置：", r.cfg.MountPoint)
		}
		for n, path := range r.cfg.Shares {
			fmt.Fprintf(u.out, "  %s → %s（网络内的设备可读写）\n", n, path)
		}
	}
	yes, err := u.confirm("保存并启动吗？")
	if err != nil || !yes {
		return nil, io.EOF
	}
	if purpose == 1 && choice != 0 {
		code, err = serverCode(list[0].path)
		if err != nil {
			return nil, err
		}
	}
	if err := saveRoles(list, code); err != nil {
		return nil, err
	}
	return list, nil
}

func (u console) deviceName() (string, error) {
	name, err := u.ask("这台电脑的名字（网络中应当唯一）", defaultClientName())
	if err != nil {
		return "", err
	}
	if !validDevice(name) {
		return "", errors.New("电脑名称不能为空或包含路径分隔符、冒号")
	}
	return name, nil
}

func (u console) newRole(kind, name, server string) (role, error) {
	cfg := config.Default()
	cfg.Server = server
	var path string
	var err error
	switch kind {
	case "client":
		cfg.ClientName = name
		path, err = config.ClientPath(name)
		if err != nil {
			return role{}, err
		}
		if err := u.shareFolder(&cfg); err != nil {
			return role{}, err
		}
	case "mount":
		cfg.AuthName = name + "-mount"
		point, err := mount.DefaultMountPoint()
		if err != nil {
			return role{}, err
		}
		fmt.Fprintln(u.out, "每个网络只能有一台电脑挂载。若被占用，你仍可继续共享。")
		cfg.MountPoint, err = u.ask("磁盘位置（回车使用默认位置）", point)
		if err != nil {
			return role{}, err
		}
		if !filepath.IsAbs(cfg.MountPoint) {
			return role{}, errors.New("挂载位置需要完整路径")
		}
		cfg.MountPoint = filepath.Clean(cfg.MountPoint)
		path, err = config.MountPath()
		if err != nil {
			return role{}, err
		}
	}
	return role{kind, path, cfg}, nil
}

func prepareShares(cfg config.Config) error {
	if err := pathguard.Shares(cfg.Shares); err != nil {
		return err
	}
	for _, dir := range cfg.Shares {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("无法创建目录 %s：%w", dir, err)
		}
	}
	_, err := client.NewSharesWithPatterns(shareArgs(cfg.Shares), cfg.Exclude, cfg.ExcludePatterns)
	return err
}

func saveRoles(list []role, code identity.LoginCode) error {
	return pathguard.WithLock(func() error {
		if err := validateRolePaths(list); err != nil {
			return err
		}
		return saveValidatedRoles(list, code)
	})
}

func saveValidatedRoles(list []role, code identity.LoginCode) error {
	for i := range list {
		r := &list[i]
		switch r.kind {
		case "client":
			if err := prepareShares(r.cfg); err != nil {
				return err
			}
			applyLoginCode(&r.cfg, code, r.cfg.ClientName)
		case "mount":
			applyLoginCode(&r.cfg, code, r.cfg.AuthName)
		}
	}
	if err := validateRolePaths(list); err != nil {
		return err
	}
	for _, r := range list {
		if err := config.Save(r.path, r.cfg); err != nil {
			return err
		}
	}
	return nil
}

func mountSlot(r role) error {
	point := r.cfg.MountPoint
	if point == "" {
		var err error
		point, err = mount.DefaultMountPoint()
		if err != nil {
			return err
		}
	}
	if _, err := mount.ValidateMountPoint(point); err != nil {
		return err
	}
	cfg, err := viewerDialConfig(r.cfg)
	if err != nil {
		return err
	}
	v, err := viewer.DialTimeoutWithConfig(r.cfg.Server, credentialName(r.cfg), 4*time.Second, cfg)
	if err != nil {
		return fmt.Errorf("请检查服务端是否在线、地址和登录码是否正确：%w", err)
	}
	defer v.Close()
	if token := v.IssuedToken(); token != "" {
		r.cfg.Token = token
		if r.cfg.AuthName == "" {
			r.cfg.AuthName = credentialName(r.cfg)
		}
		if err := config.Save(r.path, r.cfg); err != nil {
			return err
		}
	}
	mounts, err := v.ListMounts()
	if err != nil {
		return err
	}
	if len(mounts) > 0 {
		return fmt.Errorf("电脑 %q 正在挂载。请先在该电脑上卸载磁盘，再重试。", mounts[0].Name)
	}
	if err := checkMountDriver(); err != nil {
		return fmt.Errorf("%w。已保存挂载设置，共享可以继续运行。%v", errMountDriver, err)
	}
	return nil
}

func startRole(r role, out io.Writer) error {
	if r.running() {
		return nil
	}
	args := []string{r.kind}
	switch r.kind {
	case "client":
		args = append(args, r.cfg.ClientName)
	case "mount":
		if err := mountSlot(r); err != nil {
			return err
		}
		if r.id() != "mount" {
			args = append(args, r.id())
		}
	}
	if err := setPaused(r, false); err != nil {
		return err
	}
	if err := service.StartRole(args...); err != nil {
		_ = setPaused(r, true)
		switch {
		case strings.Contains(err.Error(), "authentication failed"):
			return fmt.Errorf("登录被拒绝，请选择「更新连接信息」并重新输入登录码：%w", err)
		case strings.Contains(err.Error(), "connection refused") || strings.Contains(err.Error(), "i/o timeout"):
			return fmt.Errorf("无法连接 %s，请确认服务端已启动并核对网络地址：%w", r.cfg.Server, err)
		default:
			return err
		}
	}
	fmt.Fprintln(out, "✓ 已启动："+r.label())
	return nil
}

func startRoles(roles []role, out, errout io.Writer) int {
	code := 0
	for _, r := range roles {
		if err := startRole(r, out); err != nil {
			fmt.Fprintf(errout, "未启动%s：%v\n", r.label(), err)
			code = 1
			if r.kind == "server" {
				break
			}
		}
	}
	return code
}

func resumeRoles(out, errout io.Writer) int {
	list, err := savedRoles()
	if err != nil {
		fmt.Fprintln(errout, err)
		return 1
	}
	var enabled []role
	for _, r := range list {
		if !r.cfg.Paused {
			enabled = append(enabled, r)
		}
	}
	return startRoles(enabled, out, errout)
}

// Reload before changing the preference so enrollment tokens are preserved.
func setPaused(r role, paused bool) error {
	cfg, err := config.Load(r.path)
	if err != nil {
		return err
	}
	cfg.Paused = paused
	return config.Save(r.path, cfg)
}
