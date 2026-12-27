package main

import (
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/service"
)

func TestDesktopTopologyDoesNotTakeMutationLock(t *testing.T) {
	guideHome(t)
	unlock, err := service.LockRole("desktop-operation")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	reply := callDesktopForTest(t, desktopRequest{Action: "topology", ID: "missing"})
	if reply.Error != "找不到该网络连接，请刷新后重试" {
		t.Fatalf("query blocked by mutation lock: %+v", reply)
	}
	if reply.State != nil {
		t.Fatal("topology unnecessarily refreshed role state")
	}
}

func TestDesktopTopologyBoundsSilentHandshake(t *testing.T) {
	guideHome(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := listener.Accept()
		if err == nil {
			accepted <- c
		}
	}()
	path, _ := config.MountPath()
	if err := config.Save(path, config.Config{Server: listener.Addr().String(), MountPoint: filepath.Join(t.TempDir(), "drive")}); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	result, err := desktopNetworkFor("mount")
	select {
	case c := <-accepted:
		c.Close()
	default:
	}
	if err != nil || result.Reachable || result.Error == "" {
		t.Fatalf("%+v %v", result, err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("silent handshake took %s", elapsed)
	}
}
