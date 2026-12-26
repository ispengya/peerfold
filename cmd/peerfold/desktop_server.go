package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"

	"github.com/ispengya/peerfold/internal/config"
)

// Validate before stopping anything. A probe on port zero also checks that a
// specific IP belongs to this machine when changing an overlapping binding.
func desktopListen(value string, current role) (string, error) {
	host, port, err := net.SplitHostPort(strings.TrimSpace(value))
	ip := net.ParseIP(host)
	number, portErr := strconv.Atoi(port)
	if err != nil || ip == nil || portErr != nil || number < 1 || number > 65535 {
		return "", errors.New("请输入有效的监听 IP 和端口（1–65535），例如 0.0.0.0:7001")
	}
	address := net.JoinHostPort(ip.String(), strconv.Itoa(number))
	if address == current.cfg.Listen {
		return address, nil
	}
	probe := address
	oldHost, oldPort, _ := net.SplitHostPort(current.cfg.Listen)
	oldIP := net.ParseIP(oldHost)
	if current.running() && oldPort == strconv.Itoa(number) &&
		(oldHost == "" || oldIP != nil && (oldIP.IsUnspecified() || ip.IsUnspecified() || oldIP.Equal(ip))) {
		probe = net.JoinHostPort(ip.String(), "0")
	}
	listener, err := net.Listen("tcp", probe)
	if err != nil {
		return "", fmt.Errorf("监听地址不可用，请确认 IP 属于这台电脑且端口未被占用：%w", err)
	}
	listener.Close()
	return address, nil
}

func desktopServerListen(req desktopRequest, server role, roles []role) error {
	if !req.Confirm {
		return errors.New("请确认修改服务端 IP 和端口，运行中的本机功能会短暂重启")
	}
	address, err := desktopListen(req.Listen, server)
	if err != nil || address == server.cfg.Listen {
		return err
	}
	type target struct {
		role     role
		original config.Config
		active   bool
	}
	var targets []target
	oldAddress := dialAddress(server.cfg.Listen)
	for _, r := range roles {
		if r.id() == server.id() || r.cfg.Server == oldAddress || r.cfg.Server == server.cfg.Listen ||
			(server.cfg.Server != "" && r.cfg.Server == server.cfg.Server) {
			targets = append(targets, target{r, r.cfg, r.running()})
		}
	}
	u := console{bufio.NewReader(strings.NewReader("")), io.Discard}
	rollback := func(cause error) error {
		var recovery []error
		for i := len(targets) - 1; i >= 0; i-- {
			if targets[i].role.running() {
				if err := u.stop(targets[i].role); err != nil {
					recovery = append(recovery, err)
				}
			}
		}
		for _, item := range targets {
			if err := config.Save(item.role.path, item.original); err != nil {
				recovery = append(recovery, err)
			}
		}
		for _, item := range targets {
			if item.active {
				r := item.role
				r.cfg = item.original
				if err := startRole(r, io.Discard); err != nil {
					recovery = append(recovery, err)
				}
			}
		}
		if len(recovery) > 0 {
			return fmt.Errorf("修改未完成：%v。恢复原设置或运行状态也未完成，请在概览检查并恢复：%w", cause, errors.Join(recovery...))
		}
		return fmt.Errorf("修改未完成，已恢复原设置和运行状态：%w", cause)
	}
	// Stop mounts and suppliers before the server, and reload credentials after
	// stopping: an active role may have enrolled since the initial snapshot.
	for i := len(targets) - 1; i >= 0; i-- {
		item := &targets[i]
		var stopErr error
		if item.active {
			stopErr = u.stop(item.role)
		}
		fresh, loadErr := config.Load(item.role.path)
		if loadErr == nil {
			fresh.Paused = item.original.Paused
			item.original = fresh
		}
		if stopErr != nil || loadErr != nil {
			return rollback(errors.Join(stopErr, loadErr))
		}
	}
	for i := range targets {
		item := &targets[i]
		item.role.cfg = item.original
		item.role.cfg.Server = dialAddress(address)
		if item.role.kind == "server" {
			item.role.cfg.Listen = address
		}
		if err := config.Save(item.role.path, item.role.cfg); err != nil {
			return rollback(err)
		}
	}
	for _, item := range targets {
		if item.active {
			if err := startRole(item.role, io.Discard); err != nil {
				return rollback(err)
			}
		}
	}
	return nil
}
