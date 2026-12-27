package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/identity"
)

func TestDesktopOfflineStartDoesNotLaunchClientOrMount(t *testing.T) {
	home := guideHome(t)
	root := filepath.Join(home, "docs")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	address := freeDesktopAddress(t)
	clientPath, _ := config.ClientPath("local")
	mountPath, _ := config.MountPath()
	for path, cfg := range map[string]config.Config{
		clientPath: {ClientName: "local", Server: address, Shares: map[string]string{"docs": root}, Paused: true},
		mountPath:  {Server: address, MountPoint: filepath.Join(home, "drive"), Paused: true},
	} {
		if err := config.Save(path, cfg); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"client-local", "mount"} {
		reply := callDesktopForTest(t, desktopRequest{Action: "start", ID: id, Confirm: true})
		if reply.OK {
			t.Fatalf("offline start succeeded: %+v", reply)
		}
		for _, r := range reply.State.Roles {
			if r.Running || r.Waiting || !r.Paused {
				t.Fatalf("offline role active: %+v", r)
			}
		}
	}
}

func TestDesktopJoinOtherNetworkPreservesLocalServerAndShares(t *testing.T) {
	home := guideHome(t)
	root := filepath.Join(home, "docs")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	serverPath, _ := config.ServerPath()
	clientPath, _ := config.ClientPath("mac")
	if err := config.Save(serverPath, config.Config{Listen: "127.0.0.1:7001", Paused: true}); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(clientPath, config.Config{ClientName: "mac", Server: "127.0.0.1:7001", Shares: map[string]string{"docs": root}, Paused: true}); err != nil {
		t.Fatal(err)
	}
	beforeServer, _ := os.ReadFile(serverPath)
	beforeClient, _ := os.ReadFile(clientPath)
	address := freeDesktopAddress(t)
	code := identity.LoginCode{Fingerprint: strings.Repeat("a", 64), Secret: "test-network-enrollment"}
	reply := callDesktopForTest(t, desktopRequest{Action: "configure", Mode: "join", Name: "mac", Share: true, Address: address, Code: code.String(), Shares: map[string]string{"docs": root}})
	if !reply.OK {
		t.Fatalf("join blocked by local server: %+v", reply)
	}
	afterServer, _ := os.ReadFile(serverPath)
	afterClient, _ := os.ReadFile(clientPath)
	if !bytes.Equal(beforeServer, afterServer) || !bytes.Equal(beforeClient, afterClient) {
		t.Fatal("join modified existing network")
	}
	newPath, _ := config.ClientPath("mac-2")
	newCfg, err := config.Load(newPath)
	if err != nil || newCfg.Server != address || !newCfg.Paused || newCfg.ClientName != "mac-2" {
		t.Fatalf("new connection: %+v %v", newCfg, err)
	}
	if len(reply.Warnings) == 0 {
		t.Fatal("offline network should explain that sharing did not start")
	}
	// Updating this connection cannot rewrite the hosted network or its client.
	reply = callDesktopForTest(t, desktopRequest{Action: "connection", ID: "client-mac-2", Address: "127.0.0.1:9001", Code: code.String()})
	if !reply.OK {
		t.Fatalf("update blocked by local server: %+v", reply)
	}
	afterServer, _ = os.ReadFile(serverPath)
	afterClient, _ = os.ReadFile(clientPath)
	if !bytes.Equal(beforeServer, afterServer) || !bytes.Equal(beforeClient, afterClient) {
		t.Fatal("update changed another network")
	}
	newCfg, _ = config.Load(newPath)
	if newCfg.Server != "127.0.0.1:9001" || !newCfg.Paused {
		t.Fatalf("update lost settings: %+v", newCfg)
	}
	reply = callDesktopForTest(t, desktopRequest{Action: "connection", Address: address, Code: code.String()})
	if reply.OK {
		t.Fatal("accepted connection update without a target")
	}
}

func TestBackgroundClientOfflineReturnsWithoutReadiness(t *testing.T) {
	home := guideHome(t)
	root := filepath.Join(home, "docs")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	path, _ := config.ClientPath("local")
	if err := config.Save(path, config.Config{ClientName: "local", Server: freeDesktopAddress(t), Shares: map[string]string{"docs": root}}); err != nil {
		t.Fatal(err)
	}
	var output, errors bytes.Buffer
	out := &roleOutput{Writer: &output, component: "client-local"}
	if code := cmdClient([]string{"--name", "local"}, out, &errors); code == 0 {
		t.Fatal("offline client succeeded")
	}
	if _, alive, _ := readPID("client-local"); alive {
		t.Fatal("offline client signaled readiness")
	}
}
