package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/identity"
	"github.com/ispengya/peerfold/internal/pathguard"
	"github.com/ispengya/peerfold/internal/server"
	"github.com/ispengya/peerfold/internal/viewer"
)

func checkServerFixture(t *testing.T) (*server.Server, identity.LoginCode) {
	t.Helper()
	dir := t.TempDir()
	id, err := identity.LoadOrCreateServer(dir)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := identity.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	s := server.NewWithOptions("127.0.0.1:0", server.Options{TLSConfig: id.TLSConfig(), TokensPath: filepath.Join(dir, "tokens.json"), EnrollSecret: secret})
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = s.Serve() }()
	t.Cleanup(func() { s.Close(); <-done })
	return s, identity.LoginCode{Fingerprint: id.Fingerprint(), Secret: secret}
}

func TestDesktopConnectionCheckIsPerServerAndDoesNotTakeSlot(t *testing.T) {
	guideHome(t)
	a, codeA := checkServerFixture(t)
	b, codeB := checkServerFixture(t)
	check := func(s *server.Server, code identity.LoginCode) desktopReply {
		return callDesktopForTest(t, desktopRequest{Action: "check_connection", Address: s.Addr().String(), Code: code.String()})
	}
	for i := 0; i < 2; i++ {
		reply := check(a, codeA)
		if !reply.OK || reply.ConnectionCheck == nil || !reply.ConnectionCheck.ShareAllowed || !reply.ConnectionCheck.MountAllowed {
			t.Fatalf("free server: %+v", reply)
		}
	}
	tlsConfig, _ := identity.ClientTLSConfig(codeA.Fingerprint)
	v, err := viewer.DialMountWithConfig(a.Addr().String(), "other-mac", "/other/drive", viewer.DialConfig{TLS: tlsConfig, Token: codeA.Secret})
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	reply := check(a, codeA)
	if !reply.OK || !reply.ConnectionCheck.ShareAllowed || reply.ConnectionCheck.MountAllowed || !strings.Contains(reply.ConnectionCheck.MountReason, "other-mac") {
		t.Fatalf("occupied server: %+v", reply)
	}
	reply = check(b, codeB)
	if !reply.OK || !reply.ConnectionCheck.MountAllowed {
		t.Fatalf("different server blocked: %+v", reply)
	}
	reply = callDesktopForTest(t, desktopRequest{Action: "configure", Mode: "join", Name: "test-mac", Mount: true, Address: a.Addr().String(), Code: codeA.String(), MountPoint: filepath.Join(t.TempDir(), "drive")})
	if reply.OK {
		t.Fatal("save bypassed occupied server validation")
	}
	path, _ := config.MountPath()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("occupied server wrote mount config")
	}
	reply = callDesktopForTest(t, desktopRequest{Action: "check_connection", Connection: "invalid"})
	if reply.OK {
		t.Fatal("invalid connection accepted")
	}
}

func TestNamedMountProfilesHaveIndependentStateAndBoundaries(t *testing.T) {
	home := guideHome(t)
	legacy, _ := config.MountPath()
	named, _ := config.MountProfilePath("mount-2")
	third, _ := config.MountProfilePath("mount-3")
	for i, path := range []string{legacy, named, third} {
		cfg := config.Config{Server: []string{"127.0.0.1:7001", "127.0.0.1:7002", "127.0.0.1:7003"}[i], MountPoint: filepath.Join(home, []string{"drive", "drive2", "drive3"}[i]), Paused: true}
		if err := config.Save(path, cfg); err != nil {
			t.Fatal(err)
		}
	}
	roles, err := savedRoles()
	if err != nil || len(roles) != 3 {
		t.Fatalf("roles: %+v %v", roles, err)
	}
	for i, r := range roles {
		want := []string{"mount", "mount-2", "mount-3"}[i]
		if r.id() != want || mountComponentForConfig(r.path) != want {
			t.Fatalf("wrong component: %+v", r)
		}
		if err := pathguard.OtherMounts(r.cfg.MountPoint, r.id()); err != nil {
			t.Fatal(err)
		}
	}
	if err := pathguard.OtherMounts(filepath.Join(home, "drive2", "nested"), "mount-3"); err == nil {
		t.Fatal("accepted overlapping mount")
	}
	if err := pathguard.Shares(map[string]string{"bad": filepath.Join(home, "drive2")}); err == nil {
		t.Fatal("share missed named mount")
	}
	reply := callDesktopForTest(t, desktopRequest{Action: "mount_point", ID: "mount-2", MountPoint: filepath.Join(home, "changed"), Confirm: true})
	if !reply.OK {
		t.Fatalf("%+v", reply)
	}
	cfg, _ := config.Load(legacy)
	if cfg.MountPoint != filepath.Join(home, "drive") {
		t.Fatal("changed another mount config")
	}
	cfg, _ = config.Load(named)
	if cfg.MountPoint != filepath.Join(home, "changed") || !cfg.Paused {
		t.Fatal("named mount not updated independently")
	}
}
