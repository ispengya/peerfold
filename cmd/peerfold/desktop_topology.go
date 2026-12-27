package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/identity"
	"github.com/ispengya/peerfold/internal/paths"
	"github.com/ispengya/peerfold/internal/viewer"
)

type desktopTopology struct {
	Local      bool
	Address    string
	ServerName string
	Reachable  bool
	Error      string
	CheckedAt  time.Time
	Clients    []viewer.Client
	Mounts     []viewer.Mount
}

// Query through a dedicated local viewer identity. It has no mount point and
// never appears as a supplier or consumes the network's mount slot.
func desktopNetwork() (desktopTopology, error) {
	return desktopNetworkFor("server")
}

func desktopNetworkFor(id string) (desktopTopology, error) {
	result := desktopTopology{CheckedAt: time.Now(), Clients: []viewer.Client{}, Mounts: []viewer.Mount{}}
	if id != "" && id != "server" {
		roles, err := savedRoles()
		if err != nil {
			return result, err
		}
		for _, r := range roles {
			if r.id() != id {
				continue
			}
			result.Address, result.ServerName = r.cfg.Server, r.cfg.Server
			cfg, err := topologyViewerCredentials(r, roles)
			if err != nil {
				result.Error = err.Error()
				return result, nil
			}
			return queryDesktopNetwork(result, cfg, "")
		}
		return result, errors.New("找不到该网络连接，请刷新后重试")
	}
	result.Local, result.ServerName = true, defaultClientName()
	path, err := config.ServerPath()
	if err != nil {
		return result, err
	}
	server, err := config.Load(path)
	if os.IsNotExist(err) {
		return result, errors.New("本机没有服务端设置")
	}
	if err != nil {
		return result, err
	}
	listen := server.Listen
	if listen == "" {
		listen = config.Default().Listen
	}
	result.Address = listen
	fail := func(err error) (desktopTopology, error) {
		result.Error = fmt.Sprintf("无法读取服务端在线设备：%v", err)
		return result, nil
	}
	code, err := serverCode(path)
	if err != nil {
		return fail(err)
	}
	queryPath := filepath.Join(filepath.Dir(path), "desktop-query.json")
	cfg, err := config.Load(queryPath)
	if os.IsNotExist(err) {
		suffix, tokenErr := identity.NewToken()
		if tokenErr != nil {
			return fail(tokenErr)
		}
		cfg = config.Config{AuthName: "desktop-status-" + suffix, TLSFingerprint: code.Fingerprint, Token: code.Secret}
	} else if err != nil {
		return fail(err)
	}
	// Resetting the server identity also resets this managed query credential.
	if cfg.TLSFingerprint != code.Fingerprint {
		return fail(errors.New("本机查询凭据与服务端不一致，请重置本机服务端查询设置"))
	}
	result.Address = dialAddress(listen)
	return queryDesktopNetwork(result, cfg, queryPath)
}

// A supplier token is bound to the client role. Reuse an enrolled viewer for
// the same pinned server instead of reconnecting a supplier or taking a mount slot.
func topologyViewerCredentials(selected role, roles []role) (config.Config, error) {
	for _, r := range roles {
		if r.kind == "mount" && r.cfg.Server == selected.cfg.Server && r.cfg.TLSFingerprint == selected.cfg.TLSFingerprint {
			return r.cfg, nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return config.Config{}, err
	}
	files, err := filepath.Glob(filepath.Join(paths.Root(home), "runtime", "connection-checks", "*.json"))
	if err != nil {
		return config.Config{}, err
	}
	for _, path := range files {
		cfg, err := config.Load(path)
		if err == nil && cfg.Server == selected.cfg.Server && cfg.TLSFingerprint == selected.cfg.TLSFingerprint && cfg.AuthName != "" && cfg.Token != "" {
			return cfg, nil
		}
	}
	if !hasCredentials(selected.cfg) {
		return config.Config{}, nil
	}
	return config.Config{}, errors.New("该网络缺少在线设备查询凭据，请使用原连接信息重新验证连接后刷新拓扑；现有共享和挂载不受影响")
}

func queryDesktopNetwork(result desktopTopology, cfg config.Config, queryPath string) (desktopTopology, error) {
	fail := func(err error) (desktopTopology, error) {
		result.Error = fmt.Sprintf("无法读取服务端在线设备：%v", err)
		return result, nil
	}
	dialCfg, err := viewerDialConfig(cfg)
	if err != nil {
		return fail(err)
	}
	// A bounded snapshot must finish even if a live server stops answering.
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	v, err := viewer.DialTimeoutWithConfig(result.Address, credentialName(cfg), statusQueryTimeout, dialCfg)
	if err != nil {
		return fail(err)
	}
	defer v.Close()
	stop := context.AfterFunc(ctx, func() { _ = v.Close() })
	defer stop()
	if token := v.IssuedToken(); token != "" && queryPath != "" {
		cfg.Token = token
		if err := config.Save(queryPath, cfg); err != nil {
			return fail(err)
		}
	}
	clients, err := v.ListClients()
	if err != nil {
		return fail(err)
	}
	mounts, err := v.ListMounts()
	if err != nil {
		return fail(err)
	}
	if ctx.Err() != nil {
		return fail(ctx.Err())
	}
	result.Clients = clients
	result.Mounts = mounts
	result.Reachable = true
	return result, nil
}
