package main

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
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
