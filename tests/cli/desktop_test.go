package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/identity"
	"github.com/ispengya/peerfold/internal/server"
	"github.com/ispengya/peerfold/internal/viewer"
)

func callDesktopForTest(t *testing.T, request desktopRequest) desktopReply {
	t.Helper()
	input, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := desktopCommand(bytes.NewReader(input), &out); code != 0 {
		t.Fatalf("exit %d", code)
	}
	var reply desktopReply
	if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	return reply
}

func TestDesktopStatusOmitsCredentials(t *testing.T) {
	guideHome(t)
	path, _ := config.ClientPath("laptop")
	cfg := config.Config{ClientName: "laptop", Server: "localhost:7000", Token: "private-enrollment-token", Paused: true}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	reply := callDesktopForTest(t, desktopRequest{Action: "status"})
	if !reply.OK || reply.State == nil || len(reply.State.Roles) != 1 {
		t.Fatalf("%+v", reply)
	}
	encoded, _ := json.Marshal(reply)
	if strings.Contains(string(encoded), cfg.Token) {
		t.Fatal("status exposed credentials")
	}
	if !reply.State.Roles[0].Paused {
		t.Fatal("paused preference lost")
	}
}

func TestDesktopPausedStartRequiresConfirmation(t *testing.T) {
	guideHome(t)
	path, _ := config.ClientPath("laptop")
	if err := config.Save(path, config.Config{ClientName: "laptop", Paused: true}); err != nil {
		t.Fatal(err)
	}
	reply := callDesktopForTest(t, desktopRequest{Action: "start", ID: "client-laptop"})
	if reply.OK || !strings.Contains(reply.Error, "确认") {
		t.Fatalf("%+v", reply)
	}
	cfg, _ := config.Load(path)
	if !cfg.Paused {
		t.Fatal("unconfirmed action changed state")
	}
}

func TestDesktopConfigureRejectsInvalidBeforeWriting(t *testing.T) {
	home := guideHome(t)
	reply := callDesktopForTest(t, desktopRequest{Action: "configure", Mode: "create", Name: "laptop", Share: true, Shares: map[string]string{"docs": filepath.Join(home, "missing")}})
	if reply.OK {
		t.Fatal("accepted missing share")
	}
	server, _ := config.ServerPath()
	if _, err := os.Stat(server); !os.IsNotExist(err) {
		t.Fatal("invalid setup wrote server config")
	}
}

func TestDesktopUnknownActionAndMalformedRequest(t *testing.T) {
	guideHome(t)
	reply := callDesktopForTest(t, desktopRequest{Action: "execute_shell"})
	if reply.OK {
		t.Fatal("accepted arbitrary action")
	}
	var out bytes.Buffer
	desktopCommand(strings.NewReader("{} {}"), &out)
	if !strings.Contains(out.String(), "请求只能包含一个对象") {
		t.Fatal(out.String())
	}
}

func TestDesktopMountPointPersistsWithoutStartingPausedMount(t *testing.T) {
	home := guideHome(t)
	path, _ := config.MountPath()
	original := config.Config{Server: "127.0.0.1:1", AuthName: "laptop-mount", Token: "existing-token", TLSFingerprint: strings.Repeat("a", 64), MountPoint: filepath.Join(home, "old drive"), Paused: true}
	if err := config.Save(path, original); err != nil {
		t.Fatal(err)
	}
	reply := callDesktopForTest(t, desktopRequest{Action: "mount_point", ID: "mount", MountPoint: "~/new drive/../my drive", Confirm: true})
	if !reply.OK {
		t.Fatalf("%+v", reply)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	want := original
	want.MountPoint = filepath.Join(home, "my drive")
	gotJSON, _ := json.Marshal(cfg)
	wantJSON, _ := json.Marshal(want)
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Fatal("changing mount point changed other settings")
	}
	if reply.State == nil || len(reply.State.Roles) != 1 || reply.State.Roles[0].MountPoint != want.MountPoint || reply.State.Roles[0].Running {
		t.Fatalf("unexpected state: %+v", reply.State)
	}
	if _, err := os.Stat(want.MountPoint); !os.IsNotExist(err) {
		t.Fatal("saving a paused mount should not create its directory")
	}
}

func TestDesktopMountPointRejectsInvalidWithoutChangingConfig(t *testing.T) {
	home := guideHome(t)
	path, _ := config.MountPath()
	if err := config.Save(path, config.Config{MountPoint: filepath.Join(home, "old drive"), Paused: true}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	file := filepath.Join(home, "file.txt")
	if err := os.WriteFile(file, []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "link")
	linkErr := os.Symlink(home, link)
	if linkErr != nil && !(runtime.GOOS == "windows" && errors.Is(linkErr, syscall.Errno(1314))) {
		t.Fatal(linkErr)
	}
	for _, point := range []string{"", "relative/path", home, file, link, filepath.Join(file, "child"), filepath.Join(home, "bad\x00path")} {
		t.Run(point, func(t *testing.T) {
			if point == link && linkErr != nil {
				t.Skipf("symlink privilege unavailable: %v", linkErr)
			}
			reply := callDesktopForTest(t, desktopRequest{Action: "mount_point", ID: "mount", MountPoint: point, Confirm: true})
			if reply.OK {
				t.Fatal("accepted invalid mount point")
			}
			after, _ := os.ReadFile(path)
			if !bytes.Equal(before, after) {
				t.Fatal("invalid mount point changed config")
			}
		})
	}
	contents, err := os.ReadFile(file)
	if err != nil || string(contents) != "keep me" {
		t.Fatal("validation changed existing files")
	}
}

func TestDesktopMountPointRequiresConfirmationAndMountRole(t *testing.T) {
	home := guideHome(t)
	path, _ := config.MountPath()
	if err := config.Save(path, config.Config{MountPoint: filepath.Join(home, "old drive"), Paused: true}); err != nil {
		t.Fatal(err)
	}
	reply := callDesktopForTest(t, desktopRequest{Action: "mount_point", ID: "mount", MountPoint: filepath.Join(home, "new drive")})
	if reply.OK || !strings.Contains(reply.Error, "确认") {
		t.Fatalf("%+v", reply)
	}
	clientPath, _ := config.ClientPath("laptop")
	if err := config.Save(clientPath, config.Config{ClientName: "laptop", Paused: true}); err != nil {
		t.Fatal(err)
	}
	reply = callDesktopForTest(t, desktopRequest{Action: "mount_point", ID: "client-laptop", MountPoint: filepath.Join(home, "new drive"), Confirm: true})
	if reply.OK || !strings.Contains(reply.Error, "没有挂载根目录") {
		t.Fatalf("%+v", reply)
	}
}

func TestDesktopTopologyUsesServerSnapshotWithoutClaimingMount(t *testing.T) {
	guideHome(t)
	serverPath, _ := config.ServerPath()
	dir := filepath.Dir(serverPath)
	id, err := identity.LoadOrCreateServer(dir)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := identity.LoadOrCreateEnrollSecret(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := server.NewWithOptions("127.0.0.1:0", server.Options{TLSConfig: id.TLSConfig(), TokensPath: filepath.Join(dir, "tokens.json"), EnrollSecret: secret})
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = s.Serve() }()
	defer func() { s.Close(); <-done }()
	if err := config.Save(serverPath, config.Config{Listen: s.Addr().String()}); err != nil {
		t.Fatal(err)
	}
	tlsConfig, err := identity.ClientTLSConfig(id.Fingerprint())
	if err != nil {
		t.Fatal(err)
	}
	supplier, err := client.Dial(client.Options{Server: s.Addr().String(), Name: "work-laptop", TLSConfig: tlsConfig, Token: secret})
	if err != nil {
		t.Fatal(err)
	}
	defer supplier.Close()
	mount, err := viewer.DialMountWithConfig(s.Addr().String(), "home-mac", "/Users/test/Peerfold Drive", viewer.DialConfig{TLS: tlsConfig, Token: secret})
	if err != nil {
		t.Fatal(err)
	}
	defer mount.Close()
	// Remote topology must use the selected saved connection, even when a
	// different local server is configured. Reuse its viewer token without
	// claiming another mount or rotating the mounted process's credential.
	remotePath, _ := config.MountPath()
	remoteCfg := config.Config{Server: s.Addr().String(), AuthName: "home-mac", TLSFingerprint: id.Fingerprint(), Token: mount.IssuedToken(), MountPoint: "/Users/test/Peerfold Drive"}
	if err := config.Save(remotePath, remoteCfg); err != nil {
		t.Fatal(err)
	}
	remote := callDesktopForTest(t, desktopRequest{Action: "topology", ID: "mount"})
	if !remote.OK || remote.Topology == nil || !remote.Topology.Reachable || remote.Topology.Local || remote.Topology.Address != s.Addr().String() || len(remote.Topology.Mounts) != 1 {
		t.Fatalf("remote topology: %+v", remote)
	}
	if len(s.Viewers()) != 1 {
		t.Fatal("topology changed the active mount")
	}
	afterQuery, _ := config.Load(remotePath)
	if afterQuery.Token != remoteCfg.Token {
		t.Fatal("topology rotated the mounted credential")
	}
	reply := callDesktopForTest(t, desktopRequest{Action: "topology"})
	if !reply.OK || reply.Topology == nil || !reply.Topology.Reachable {
		t.Fatalf("%+v", reply)
	}
	network := reply.Topology
	if len(network.Clients) != 1 || network.Clients[0].Name != "work-laptop" {
		t.Fatalf("%+v", network.Clients)
	}
	if len(network.Mounts) != 1 || network.Mounts[0].Name != "home-mac" || network.Mounts[0].MountPoint != "/Users/test/Peerfold Drive" {
		t.Fatalf("%+v", network.Mounts)
	}
	if network.Clients[0].Since.IsZero() || network.Mounts[0].Since.IsZero() {
		t.Fatal("missing connection timestamps")
	}
	queryPath := filepath.Join(dir, "desktop-query.json")
	first, err := config.Load(queryPath)
	if err != nil {
		t.Fatal(err)
	}
	if first.Token == secret {
		t.Fatal("query credential was not enrolled")
	}
	reply = callDesktopForTest(t, desktopRequest{Action: "topology"})
	second, err := config.Load(queryPath)
	if !reply.OK || !reply.Topology.Reachable || err != nil || first.Token != second.Token {
		t.Fatal("query credential changed on refresh")
	}
	data, _ := json.Marshal(reply)
	if strings.Contains(string(data), secret) || strings.Contains(string(data), first.Token) {
		t.Fatal("topology exposed credentials")
	}
	if len(s.Viewers()) != 1 {
		t.Fatal("query claimed a mount slot")
	}
	mount.Close()
	supplier.Close()
	deadline := time.Now().Add(2 * time.Second)
	for (len(s.Viewers()) != 0 || len(s.Registry().Live()) != 0) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	reply = callDesktopForTest(t, desktopRequest{Action: "topology"})
	if !reply.OK || !reply.Topology.Reachable || len(reply.Topology.Clients) != 0 || len(reply.Topology.Mounts) != 0 {
		t.Fatal("disconnected devices remained online")
	}
}

func TestDesktopTopologyOfflineIsDistinctFromEmptyNetwork(t *testing.T) {
	guideHome(t)
	path, _ := config.ServerPath()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	if err := config.Save(path, config.Config{Listen: address}); err != nil {
		t.Fatal(err)
	}
	reply := callDesktopForTest(t, desktopRequest{Action: "topology"})
	if !reply.OK || reply.Topology == nil || reply.Topology.Reachable || reply.Topology.Error == "" {
		t.Fatalf("%+v", reply)
	}
	if reply.Topology.Clients == nil || reply.Topology.Mounts == nil {
		t.Fatal("device arrays should be empty")
	}
}

func TestDesktopLogCleanupRequiresConfirmationAndReturnsActualResult(t *testing.T) {
	guideHome(t)
	serverPath, _ := config.ServerPath()
	if err := config.Save(serverPath, config.Config{Paused: true}); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(filepath.Dir(serverPath), "log.txt")
	if err := os.WriteFile(log, []byte("test history"), 0600); err != nil {
		t.Fatal(err)
	}
	reply := callDesktopForTest(t, desktopRequest{Action: "clean_logs"})
	if reply.OK || !strings.Contains(reply.Error, "确认") {
		t.Fatalf("%+v", reply)
	}
	data, _ := os.ReadFile(log)
	if string(data) != "test history" {
		t.Fatal("unconfirmed cleanup changed logs")
	}
	reply = callDesktopForTest(t, desktopRequest{Action: "clean_logs", Confirm: true})
	if !reply.OK || reply.LogCleanup == nil || reply.LogCleanup.Files != 1 || reply.LogCleanup.Bytes != 12 {
		t.Fatalf("%+v", reply)
	}
	info, err := os.Stat(log)
	if err != nil || info.Size() != 0 {
		t.Fatal("log content was not cleared")
	}
	reply = callDesktopForTest(t, desktopRequest{Action: "clean_logs", Confirm: true})
	if !reply.OK || reply.LogCleanup.Files != 0 || reply.LogCleanup.Bytes != 0 {
		t.Fatal("empty log reported as cleaned again")
	}
}
