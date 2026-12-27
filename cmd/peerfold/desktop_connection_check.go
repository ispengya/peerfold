package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/identity"
	"github.com/ispengya/peerfold/internal/paths"
	"github.com/ispengya/peerfold/internal/viewer"
)

type desktopConnectionCheck struct {
	Address                    string
	ShareAllowed, MountAllowed bool
	MountReason                string
}

// This viewer checks availability without publishing shares or taking a mount
// slot. Keep its enrolled token private and reuse its identity on later checks.
func desktopCheckConnection(req desktopRequest) (desktopConnectionCheck, error) {
	result := desktopConnectionCheck{}
	address, code, err := desktopConnection(req)
	if err != nil {
		return result, err
	}
	result.Address = address
	home, err := os.UserHomeDir()
	if err != nil {
		return result, err
	}
	key := sha256.Sum256([]byte(code.Fingerprint + "|" + code.Secret))
	path := filepath.Join(paths.Root(home), "runtime", "connection-checks", fmt.Sprintf("%x.json", key[:12]))
	cfg, err := config.Load(path)
	if os.IsNotExist(err) {
		suffix, err := identity.NewToken()
		if err != nil {
			return result, err
		}
		cfg = config.Config{Server: address, AuthName: "connection-check-" + suffix, TLSFingerprint: code.Fingerprint, Token: code.Secret}
	} else if err != nil {
		return result, err
	}
	cfg.Server = address
	dial, err := viewerDialConfig(cfg)
	if err != nil {
		return result, err
	}
	v, err := viewer.DialTimeoutWithConfig(address, cfg.AuthName, 3*time.Second, dial)
	if err != nil {
		return result, fmt.Errorf("连接验证失败，请确认服务端已开启及连接信息正确：%w", err)
	}
	defer v.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { v.Close() })
	defer stop()
	if token := v.IssuedToken(); token != "" {
		cfg.Token = token
	}
	if err := config.Save(path, cfg); err != nil {
		return result, err
	}
	mounts, err := v.ListMounts()
	if err != nil {
		return result, fmt.Errorf("无法确认服务端挂载名额：%w", err)
	}
	result.ShareAllowed = true
	result.MountAllowed = len(mounts) == 0
	if len(mounts) > 0 {
		result.MountReason = fmt.Sprintf("该服务端已由 %s 挂载，共享仍可开启", mounts[0].Name)
	}
	return result, nil
}
