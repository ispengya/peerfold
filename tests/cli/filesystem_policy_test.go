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

func TestDesktopRejectsOverlappingMountWithoutChangingSavedConfig(t *testing.T) {
	home := guideHome(t)
	share := filepath.Join(home, "docs")
	if err := os.Mkdir(share, 0700); err != nil {
		t.Fatal(err)
	}
	clientPath, _ := config.ClientPath("local")
	if err := config.Save(clientPath, config.Config{ClientName: "local", Shares: map[string]string{"S": share}, Paused: true}); err != nil {
		t.Fatal(err)
	}
	mountPath, _ := config.MountPath()
	if err := config.Save(mountPath, config.Config{MountPoint: filepath.Join(home, "drive"), Paused: true}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(mountPath)
	reply := callDesktopForTest(t, desktopRequest{Action: "mount_point", ID: "mount", MountPoint: filepath.Join(share, "nested-drive"), Confirm: true})
	if reply.OK || !strings.Contains(reply.Error, "互相包含") {
		t.Fatalf("%+v", reply)
	}
	after, _ := os.ReadFile(mountPath)
	if !bytes.Equal(before, after) {
		t.Fatal("invalid mount changed saved config")
	}
	if _, err := os.Stat(filepath.Join(share, "nested-drive")); !os.IsNotExist(err) {
		t.Fatal("invalid mount created a directory")
	}
}

func TestDesktopRejectsNewShareAroundSavedMount(t *testing.T) {
	home := guideHome(t)
	share := filepath.Join(home, "docs")
	if err := os.Mkdir(share, 0700); err != nil {
		t.Fatal(err)
	}
	clientPath, _ := config.ClientPath("local")
	if err := config.Save(clientPath, config.Config{ClientName: "local", Paused: true}); err != nil {
		t.Fatal(err)
	}
	mountPath, _ := config.MountPath()
	if err := config.Save(mountPath, config.Config{MountPoint: filepath.Join(share, "drive"), Paused: true}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(clientPath)
	reply := callDesktopForTest(t, desktopRequest{Action: "shares", ID: "client-local", Shares: map[string]string{"S": share}})
	if reply.OK {
		t.Fatal("share around mount accepted")
	}
	after, _ := os.ReadFile(clientPath)
	if !bytes.Equal(before, after) {
		t.Fatal("invalid share changed config")
	}
}

func TestSavingCombinedRolesRejectsOverlapBeforeCreatingOrSaving(t *testing.T) {
	home := guideHome(t)
	share := filepath.Join(home, "docs")
	clientPath, _ := config.ClientPath("local")
	mountPath, _ := config.MountPath()
	roles := []role{
		{kind: "client", path: clientPath, cfg: config.Config{ClientName: "local", Shares: map[string]string{"S": share}}},
		{kind: "mount", path: mountPath, cfg: config.Config{MountPoint: filepath.Join(share, "drive")}},
	}
	if err := saveRoles(roles, identity.LoginCode{}); err == nil {
		t.Fatal("combined overlapping roles accepted")
	}
	for _, path := range []string{share, clientPath, mountPath} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("invalid settings changed %s", path)
		}
	}
}

func TestRawClientAndMountRejectConflictBeforeDialOrSaving(t *testing.T) {
	home := guideHome(t)
	share := filepath.Join(home, "docs")
	if err := os.Mkdir(share, 0700); err != nil {
		t.Fatal(err)
	}
	mountPath, _ := config.MountPath()
	if err := config.Save(mountPath, config.Config{MountPoint: filepath.Join(share, "drive"), Paused: true}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := cmdClient([]string{"--name", "new", "--server", "127.0.0.1:1", "--share", "S=" + share}, &out, &out); code == 0 || !strings.Contains(out.String(), "互相包含") {
		t.Fatal("raw client did not reject conflict:", out.String())
	}
	clientPath, _ := config.ClientPath("new")
	if _, err := os.Stat(clientPath); !os.IsNotExist(err) {
		t.Fatal("raw client saved invalid config")
	}
	if err := config.Save(clientPath, config.Config{ClientName: "new", Shares: map[string]string{"S": share}, Paused: true}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := runMount([]string{"--mount", filepath.Join(share, "nested"), "--server", "127.0.0.1:1"}, &out, &out); code == 0 || !strings.Contains(out.String(), "互相包含") {
		t.Fatal("raw mount reached network instead of rejecting conflict:", out.String())
	}
}
