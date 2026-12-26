package service

import (
	"github.com/ispengya/peerfold/internal/paths"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestMenuRoleLockRejectsDuplicateAndReleases(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	release, err := LockRole("server")
	if err != nil {
		t.Fatal(err)
	}

	if extra, err := LockRole("server"); err == nil {
		extra()
		t.Fatal("accepted concurrent role")
	}
	release()
	next, err := LockRole("server")
	if err != nil {
		t.Fatal(err)
	}
	next()
}

func TestDataMigrationPreservesFilesAndCanBeRetried(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, component := range []string{"server", "client-alice", "mount", "desktop-operation"} {
		source := filepath.Join(home, "peerfold-"+component)
		if err := os.MkdirAll(source, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(source, "config.json"), []byte("preserved"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := MigrateData(); err != nil {
		t.Fatal(err)
	}
	if err := MigrateData(); err != nil {
		t.Fatal(err)
	}
	for _, component := range []string{"server", "client-alice", "mount", "desktop-operation"} {
		destination, err := paths.ComponentDir(home, component)
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(destination, "config.json"))
		if err != nil || string(data) != "preserved" {
			t.Fatalf("migration %s: %q, %v", component, data, err)
		}
		if _, err := os.Lstat(filepath.Join(home, "peerfold-"+component)); !os.IsNotExist(err) {
			t.Fatalf("legacy directory remains: %s", component)
		}
	}
}

func TestDataMigrationRejectsRunningRolesAndConflicts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	source := filepath.Join(home, "peerfold-server")
	if err := os.MkdirAll(source, 0700); err != nil {
		t.Fatal(err)
	}
	pid := filepath.Join(source, "server.pid")
	if err := os.WriteFile(pid, []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		t.Fatal(err)
	}
	if err := MigrateData(); err == nil {
		t.Fatal("migrated running role")
	}
	if err := os.Remove(pid); err != nil {
		t.Fatal(err)
	}
	destination, err := paths.ComponentDir(home, "server")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(destination, 0700); err != nil {
		t.Fatal(err)
	}
	if err := MigrateData(); err == nil {
		t.Fatal("overwrote conflicting destination")
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatal("removed legacy directory on failure")
	}
}
