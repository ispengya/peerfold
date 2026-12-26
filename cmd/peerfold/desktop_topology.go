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
	"github.com/ispengya/peerfold/internal/viewer"
)

type desktopTopology struct {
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
	result := desktopTopology{ServerName: defaultClientName(), CheckedAt: time.Now(), Clients: []viewer.Client{}, Mounts: []viewer.Mount{}}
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
	dialCfg, err := viewerDialConfig(cfg)
	if err != nil {
		return fail(err)
	}
	address := dialAddress(listen)
	// A bounded snapshot must finish even if a live server stops answering.
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	v, err := viewer.DialTimeoutWithConfig(address, cfg.AuthName, statusQueryTimeout, dialCfg)
	if err != nil {
		return fail(err)
	}
	defer v.Close()
	stop := context.AfterFunc(ctx, func() { _ = v.Close() })
	defer stop()
	if token := v.IssuedToken(); token != "" {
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
