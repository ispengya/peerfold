package main

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ispengya/peerfold/internal/config"
)

func freeDesktopAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	return address
}

func TestDesktopServerListenUpdatesOnlyLocalNetworkAndKeepsPaused(t *testing.T) {
	home := guideHome(t)
	serverPath, _ := config.ServerPath()
	clientPath, _ := config.ClientPath("local")
	otherPath, _ := config.ClientPath("other")
	mountPath, _ := config.MountPath()
	old := "127.0.0.1:7001"
	original := map[string]config.Config{
		serverPath: {Listen: old, Server: old, Paused: true},
		clientPath: {ClientName: "local", Server: old, Token: "issued-client", TLSFingerprint: "fingerprint", Shares: map[string]string{"docs": home}, Paused: true},
		otherPath:  {ClientName: "other", Server: "192.0.2.5:7001", Token: "unrelated", Paused: true},
		mountPath:  {Server: old, Token: "issued-mount", MountPoint: filepath.Join(home, "drive"), Paused: true},
	}
	for path, cfg := range original {
		if err := config.Save(path, cfg); err != nil {
			t.Fatal(err)
		}
	}
	address := freeDesktopAddress(t)
	reply := callDesktopForTest(t, desktopRequest{Action: "server_listen", ID: "server", Listen: address, Confirm: true})
	if !reply.OK {
		t.Fatalf("%+v", reply)
	}
	for path, want := range original {
		got, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if path != otherPath {
			want.Server = address
		}
		if path == serverPath {
			want.Listen = address
		}
		gotJSON, _ := json.Marshal(got)
		wantJSON, _ := json.Marshal(want)
		if !bytes.Equal(gotJSON, wantJSON) {
			t.Fatalf("unexpected config at %s: %+v", path, got)
		}
	}
	for _, r := range reply.State.Roles {
		if r.Running || !r.Paused {
			t.Fatalf("paused role restarted: %+v", r)
		}
	}
}

func TestDesktopServerListenRejectsInvalidOrOccupiedWithoutChangingConfig(t *testing.T) {
	guideHome(t)
	path, _ := config.ServerPath()
	if err := config.Save(path, config.Config{Listen: "127.0.0.1:7001", Paused: true}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	for _, address := range []string{"", "localhost:7001", "127.0.0.1:0", "127.0.0.1:65536", "127.0.0.1:-1", "127.0.0.1:http", "192.0.2.1:7001", occupied.Addr().String()} {
		t.Run(address, func(t *testing.T) {
			reply := callDesktopForTest(t, desktopRequest{Action: "server_listen", ID: "server", Listen: address, Confirm: true})
			if reply.OK {
				t.Fatal("accepted invalid or unavailable address")
			}
			after, _ := os.ReadFile(path)
			if !bytes.Equal(before, after) {
				t.Fatal("validation changed config")
			}
		})
	}
}

func TestDesktopServerListenRequiresConfirmationAndServerRole(t *testing.T) {
	guideHome(t)
	path, _ := config.ServerPath()
	if err := config.Save(path, config.Config{Listen: "127.0.0.1:7001", Paused: true}); err != nil {
		t.Fatal(err)
	}
	reply := callDesktopForTest(t, desktopRequest{Action: "server_listen", ID: "server", Listen: freeDesktopAddress(t)})
	if reply.OK || !strings.Contains(reply.Error, "确认") {
		t.Fatalf("%+v", reply)
	}
	clientPath, _ := config.ClientPath("local")
	if err := config.Save(clientPath, config.Config{ClientName: "local", Paused: true}); err != nil {
		t.Fatal(err)
	}
	reply = callDesktopForTest(t, desktopRequest{Action: "server_listen", ID: "client-local", Listen: freeDesktopAddress(t), Confirm: true})
	if reply.OK || !strings.Contains(reply.Error, "只有本机服务端") {
		t.Fatalf("%+v", reply)
	}
}

func TestDesktopServerListenAllowsChangingOwnWildcardBinding(t *testing.T) {
	listener, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	previous := readPID
	readPID = func(string) (int, bool, error) { return 1, true, nil }
	defer func() { readPID = previous }()
	r := role{kind: "server", cfg: config.Config{Listen: net.JoinHostPort("0.0.0.0", port)}}
	address := net.JoinHostPort("127.0.0.1", port)
	got, err := desktopListen(address, r)
	if err != nil || got != address {
		t.Fatalf("own binding rejected: %s %v", got, err)
	}
}

func TestDesktopRemoveLastShareKeepsFilesCredentialsAndPauses(t *testing.T) {
	home := guideHome(t)
	shared := filepath.Join(home, "docs")
	if err := os.MkdirAll(shared, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(shared, "keep.txt")
	if err := os.WriteFile(file, []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	path, _ := config.ClientPath("local")
	original := config.Config{ClientName: "local", Server: "127.0.0.1:7001", Token: "issued-token", Shares: map[string]string{"docs": shared}, Paused: true}
	if err := config.Save(path, original); err != nil {
		t.Fatal(err)
	}
	reply := callDesktopForTest(t, desktopRequest{Action: "shares", ID: "client-local", Shares: map[string]string{}})
	if !reply.OK {
		t.Fatalf("%+v", reply)
	}
	cfg, err := config.Load(path)
	if err != nil || len(cfg.Shares) != 0 || !cfg.Paused || cfg.Token != original.Token {
		t.Fatalf("%+v %v", cfg, err)
	}
	contents, err := os.ReadFile(file)
	if err != nil || string(contents) != "keep me" {
		t.Fatal("removing share changed local file")
	}
	reply = callDesktopForTest(t, desktopRequest{Action: "start", ID: "client-local", Confirm: true})
	if reply.OK || !strings.Contains(reply.Error, "先添加共享文件夹") {
		t.Fatalf("%+v", reply)
	}
	reply = callDesktopForTest(t, desktopRequest{Action: "shares", ID: "client-local", Shares: map[string]string{"docs": shared}})
	if !reply.OK || !reply.State.Roles[0].Paused || reply.State.Roles[0].Running {
		t.Fatal("adding a folder should keep sharing paused")
	}
}
