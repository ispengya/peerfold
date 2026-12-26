package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/identity"
	"github.com/ispengya/peerfold/internal/installer"
	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/service"
)

// Credentials travel through stdin. Status excludes authentication material.
type desktopRequest struct {
	Action, ID, Mode, Connection, Address, Code, Name, Listen, MountPoint string
	Share, Mount, Enabled, Confirm                                        bool
	Shares                                                                map[string]string
}
type desktopRole struct {
	ID, Kind, Label, Name, Server, Listen, MountPoint string
	Shares                                            map[string]string
	Running, Paused, Waiting                          bool
}
type desktopSnapshot struct {
	Version, Device, Home, DefaultShare, DefaultMount string
	Roles                                             []desktopRole
	Login                                             bool
}
type desktopReply struct {
	LogCleanup  *installer.LogCleanup
	Topology    *desktopTopology
	OK          bool
	Error       string
	Warnings    []string
	State       *desktopSnapshot
	Invitations []string
	DriverReady *bool
}

func desktopCommand(input io.Reader, out io.Writer) int {
	var req desktopRequest
	decoder := json.NewDecoder(io.LimitReader(input, 1<<20))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(&req)
	if err == nil {
		var extra any
		if decoder.Decode(&extra) != io.EOF {
			err = errors.New("请求只能包含一个对象")
		}
	}
	reply := desktopReply{}
	if err == nil {
		if req.Action != "status" && req.Action != "driver" && req.Action != "invite" {
			unlock, lockErr := service.LockRole("desktop-operation")
			err = lockErr
			if err == nil {
				defer unlock()
			}
		}
		if err == nil {
			reply, err = desktopOperation(req)
		}
	}
	reply.OK = err == nil
	if err != nil {
		reply.Error = err.Error()
	}
	if req.Action != "status" || err != nil {
		if state, stateErr := desktopState(); stateErr == nil {
			reply.State = &state
		}
	}
	_ = json.NewEncoder(out).Encode(reply)
	return 0
}

func desktopState() (desktopSnapshot, error) {
	roles, err := savedRoles()
	if err != nil {
		return desktopSnapshot{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return desktopSnapshot{}, err
	}
	point, err := mount.DefaultMountPoint()
	if err != nil {
		return desktopSnapshot{}, err
	}
	state := desktopSnapshot{Version: version, Device: defaultClientName(), Home: home, DefaultShare: defaultShareDir(defaultClientName()), DefaultMount: point, Roles: []desktopRole{}, Login: hasAutoStart("resume")}
	for _, r := range roles {
		waiting := false
		if path, err := pidFilePath(r.id()); err == nil {
			data, _ := os.ReadFile(filepath.Join(filepath.Dir(path), "status.txt"))
			waiting = string(data) == "等待服务端连接"
		}
		running := r.running()
		state.Roles = append(state.Roles, desktopRole{ID: r.id(), Kind: r.kind, Label: r.label(), Name: r.cfg.ClientName, Server: r.cfg.Server, Listen: r.cfg.Listen, MountPoint: r.cfg.MountPoint, Shares: r.cfg.Shares, Running: running, Paused: r.cfg.Paused, Waiting: waiting && running})
	}
	return state, nil
}

func desktopOperation(req desktopRequest) (desktopReply, error) {
	reply := desktopReply{}
	if req.Action == "status" {
		state, err := desktopState()
		reply.State = &state
		return reply, err
	}
	if req.Action == "topology" {
		topology, err := desktopNetwork()
		reply.Topology = &topology
		return reply, err
	}
	if req.Action == "driver" {
		err := checkMountDriver()
		ready := err == nil
		reply.DriverReady = &ready
		if err != nil {
			reply.Warnings = []string{err.Error()}
		}
		return reply, nil
	}
	if req.Action == "clean_logs" {
		if !req.Confirm {
			return reply, errors.New("请确认清空本机日志内容")
		}
		engine, err := installer.Current("")
		if err != nil {
			return reply, err
		}
		result, err := engine.ClearLogs()
		reply.LogCleanup = &result
		return reply, err
	}
	if req.Action == "configure" {
		return desktopConfigure(req)
	}
	if req.Action == "login" {
		return reply, toggleLogin(req.Enabled)
	}
	roles, err := savedRoles()
	if err != nil {
		return reply, err
	}
	if req.Action == "invite" {
		srv := byKind(roles, "server")
		if srv == nil {
			return reply, errors.New("请向服务端取得完整连接信息")
		}
		var text bytes.Buffer
		if err := showInvite(*srv, &text); err != nil {
			return reply, err
		}
		for _, line := range strings.Split(text.String(), "\n") {
			if strings.HasPrefix(line, "peerfold://join?") {
				reply.Invitations = append(reply.Invitations, line)
			}
		}
		if len(reply.Invitations) == 0 {
			return reply, errors.New("没有可分享的网络地址，请检查本机网络")
		}
		return reply, nil
	}
	if req.Action == "resume" {
		for _, r := range roles {
			if !r.cfg.Paused {
				_ = desktopStart(r, &reply)
			}
		}
		return reply, nil
	}
	u := console{bufio.NewReader(strings.NewReader("")), io.Discard}
	if req.Action == "stop_all" {
		if !req.Confirm {
			return reply, errors.New("请确认停止本机全部功能")
		}
		for i := len(roles) - 1; i >= 0; i-- {
			if err := u.stop(roles[i]); err != nil {
				return reply, err
			}
		}
		return reply, nil
	}
	if req.Action == "connection" {
		for _, r := range roles {
			if r.kind == "server" {
				return reply, errors.New("本机创建的网络请使用连接信息分享入口")
			}
			if r.running() {
				return reply, errors.New("请先暂停共享并卸载磁盘，再更新连接信息")
			}
		}
		address, code, err := desktopConnection(req)
		if err != nil {
			return reply, err
		}
		for _, r := range roles {
			r.cfg.Server = address
			applyLoginCode(&r.cfg, code, credentialName(r.cfg))
			if err := config.Save(r.path, r.cfg); err != nil {
				return reply, err
			}
		}
		return reply, nil
	}
	var selected *role
	for i := range roles {
		if roles[i].id() == req.ID {
			selected = &roles[i]
			break
		}
	}
	if selected == nil {
		return reply, errors.New("找不到该本机功能，请刷新后重试")
	}
	switch req.Action {
	case "server_listen":
		if selected.kind != "server" {
			return reply, errors.New("只有本机服务端可以修改监听 IP 和端口")
		}
		return reply, desktopServerListen(req, *selected, roles)
	case "start":
		if selected.cfg.Paused && !req.Confirm {
			return reply, errors.New("请确认恢复已暂停的功能")
		}
		err := desktopStart(*selected, &reply)
		return reply, err
	case "stop":
		if selected.kind == "server" && !req.Confirm {
			return reply, errors.New("停止服务端将断开整个网络，请确认")
		}
		return reply, u.stop(*selected)
	case "mount_point":
		if selected.kind != "mount" {
			return reply, errors.New("该功能没有挂载根目录")
		}
		if !req.Confirm {
			return reply, errors.New("请确认修改挂载根目录，已挂载的磁盘将重新挂载")
		}
		point, err := desktopMountPoint(req.MountPoint)
		if err != nil {
			return reply, err
		}
		if point == selected.cfg.MountPoint {
			return reply, nil
		}
		// Validate before stopping the current mount. Never hide local files.
		if err := desktopValidateMountPoint(point); err != nil {
			return reply, err
		}
		active := selected.running()
		if active {
			if err := u.stop(*selected); err != nil {
				return reply, err
			}
		}
		// Reload after stopping to preserve credentials and the paused state.
		cfg, err := config.Load(selected.path)
		if err != nil {
			return reply, err
		}
		cfg.MountPoint = point
		if err := config.Save(selected.path, cfg); err != nil {
			return reply, err
		}
		if active {
			selected.cfg = cfg
			if err := desktopStart(*selected, &reply); err != nil {
				return reply, fmt.Errorf("挂载根目录已保存，但重新挂载未完成，请在概览中恢复挂载：%w", err)
			}
		}
		return reply, nil
	case "shares":
		if selected.kind != "client" {
			return reply, errors.New("该功能没有共享目录")
		}
		if err := desktopValidateShares(req.Shares); err != nil {
			return reply, err
		}
		active := selected.running()
		if active {
			if err := u.stop(*selected); err != nil {
				return reply, err
			}
		}
		cfg, err := config.Load(selected.path)
		if err != nil {
			return reply, err
		}
		cfg.Shares = req.Shares
		if len(cfg.Shares) == 0 {
			cfg.Paused = true
		}
		if err := config.Save(selected.path, cfg); err != nil {
			return reply, err
		}
		if active && len(cfg.Shares) > 0 {
			selected.cfg = cfg
			err := desktopStart(*selected, &reply)
			return reply, err
		}
		return reply, nil
	default:
		return reply, errors.New("不支持的桌面操作")
	}
}

func desktopStart(r role, reply *desktopReply) error {
	if r.kind == "client" && len(r.cfg.Shares) == 0 {
		return errors.New("请先添加共享文件夹，再恢复全部共享")
	}
	if err := startRole(r, io.Discard); err != nil {
		reply.Warnings = append(reply.Warnings, r.label()+"："+err.Error())
		if r.kind == "mount" {
			_ = setPaused(r, true)
		}
		return err
	}
	return nil
}
func desktopConnection(req desktopRequest) (string, identity.LoginCode, error) {
	if req.Connection != "" {
		return parseConnectionInfo(req.Connection)
	}
	if !validServerAddress(req.Address) {
		return "", identity.LoginCode{}, errors.New("请输入完整服务端地址，例如 192.168.1.20:7000")
	}
	code, err := identity.ParseLoginCode(req.Code)
	if err != nil {
		return "", identity.LoginCode{}, errors.New("登录码格式有误，请复制完整 PF1. 内容")
	}
	return req.Address, code, nil
}
func desktopValidateShares(shares map[string]string) error {
	for name, path := range shares {
		if !validDevice(name) || strings.Contains(name, "=") {
			return errors.New("共享名称不能包含路径分隔符、冒号或等号")
		}
		if !filepath.IsAbs(path) {
			return errors.New("请选择完整的共享文件夹路径")
		}
	}
	_, err := client.NewShares(shareArgs(shares), nil)
	return err
}

func desktopMountPoint(point string) (string, error) {
	point = strings.TrimSpace(point)
	if strings.HasPrefix(point, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		point = filepath.Join(home, point[2:])
	}
	if !filepath.IsAbs(point) || strings.ContainsAny(point, "\x00\r\n") {
		return "", errors.New("请输入完整的挂载根目录路径")
	}
	return filepath.Clean(point), nil
}

func desktopValidateMountPoint(point string) error {
	info, err := os.Lstat(point)
	if os.IsNotExist(err) {
		// Windows also reports a missing path when an ancestor is a file.
		// Check each missing level before accepting a new mount directory.
		for parent := filepath.Dir(point); ; parent = filepath.Dir(parent) {
			ancestor, parentErr := os.Stat(parent)
			if parentErr == nil {
				if !ancestor.IsDir() {
					return errors.New("挂载根目录的父路径必须是文件夹")
				}
				return nil // The mount runner creates missing directories.
			}
			if !os.IsNotExist(parentErr) || filepath.Dir(parent) == parent {
				return fmt.Errorf("无法访问挂载根目录的父路径：%w", parentErr)
			}
		}
	}
	if err != nil {
		return fmt.Errorf("无法访问挂载根目录：%w", err)
	}
	if !info.IsDir() {
		return errors.New("挂载根目录必须是普通文件夹，不能是文件或符号链接")
	}
	entries, err := os.ReadDir(point)
	if err != nil {
		return fmt.Errorf("无法读取挂载根目录：%w", err)
	}
	if len(entries) != 0 {
		return errors.New("挂载根目录必须为空，请选择空文件夹或输入新的目录路径")
	}
	return nil
}

func desktopConfigure(req desktopRequest) (desktopReply, error) {
	reply := desktopReply{}
	existing, err := savedRoles()
	if err != nil {
		return reply, err
	}
	if req.Mode != "create" && req.Mode != "join" && req.Mode != "add" {
		return reply, errors.New("请选择创建或加入网络")
	}
	if req.Mode != "add" && len(existing) > 0 {
		return reply, errors.New("本机已有设置，请从管理页面修改")
	}
	if req.Mode != "create" && !req.Share && !req.Mount {
		return reply, errors.New("请选择共享或挂载")
	}
	if (req.Share || req.Mount) && !validDevice(req.Name) {
		return reply, errors.New("请输入有效且唯一的电脑名称")
	}
	var address string
	var code identity.LoginCode
	var list []role
	if req.Mode == "create" {
		cfg := config.Default()
		if req.Listen != "" {
			cfg.Listen = req.Listen
		}
		host, port, err := net.SplitHostPort(cfg.Listen)
		if err != nil || !validServerAddress(net.JoinHostPort("localhost", port)) {
			return reply, errors.New("监听地址格式有误")
		}
		listener, err := net.Listen("tcp", cfg.Listen)
		if err != nil {
			return reply, fmt.Errorf("端口不可用，请修改后重试：%w", err)
		}
		listener.Close()
		cfg.Listen = net.JoinHostPort(host, port)
		address = dialAddress(cfg.Listen)
		cfg.Server = address
		path, err := config.ServerPath()
		if err != nil {
			return reply, err
		}
		list = append(list, role{"server", path, cfg})
	} else if req.Mode == "add" && byKind(existing, "server") != nil {
		srv := byKind(existing, "server")
		address = dialAddress(srv.cfg.Listen)
		code, err = serverCode(srv.path)
	} else {
		address, code, err = desktopConnection(req)
	}
	if err != nil {
		return reply, err
	}
	if req.Share {
		if len(req.Shares) == 0 {
			return reply, errors.New("请至少选择一个共享文件夹")
		}
		if err := desktopValidateShares(req.Shares); err != nil {
			return reply, err
		}
		cfg := config.Default()
		cfg.Server = address
		cfg.ClientName = req.Name
		cfg.Shares = req.Shares
		path, err := config.ClientPath(req.Name)
		if err != nil {
			return reply, err
		}
		list = append(list, role{"client", path, cfg})
	}
	if req.Mount {
		point := req.MountPoint
		if point == "" {
			point, err = mount.DefaultMountPoint()
		}
		if err != nil {
			return reply, err
		}
		point, err = desktopMountPoint(point)
		if err != nil {
			return reply, err
		}
		if err := desktopValidateMountPoint(point); err != nil {
			return reply, err
		}
		cfg := config.Default()
		cfg.Server = address
		cfg.AuthName = req.Name + "-mount"
		cfg.MountPoint = filepath.Clean(point)
		path, err := config.MountPath()
		if err != nil {
			return reply, err
		}
		list = append(list, role{"mount", path, cfg})
	}
	for _, r := range list {
		if _, err := os.Stat(r.path); err == nil {
			return reply, errors.New("该功能已存在，请从管理页面修改")
		} else if !os.IsNotExist(err) {
			return reply, err
		}
	}
	if req.Mode == "create" && (req.Share || req.Mount) {
		code, err = serverCode(list[0].path)
		if err != nil {
			return reply, err
		}
	}
	if err := saveRoles(list, code); err != nil {
		return reply, err
	}
	for _, r := range list {
		if err := desktopStart(r, &reply); err != nil && r.kind == "server" {
			break
		}
	}
	return reply, nil
}
