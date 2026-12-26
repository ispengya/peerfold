package pathguard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/paths"
	"github.com/ispengya/peerfold/internal/service"
)

func homeFixture(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func TestMountRefusesLinkedAndNonEmptyTargetsWithoutModifyingFiles(t *testing.T) {
	home := homeFixture(t)
	full := filepath.Join(home, "full")
	if err := os.Mkdir(full, 0700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(full, "keep.txt")
	if err := os.WriteFile(victim, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "link")
	if err := os.Symlink(full, link); err != nil {
		t.Skip(err)
	}
	for _, path := range []string{home, filepath.VolumeName(home) + string(filepath.Separator), full, victim, link, filepath.Join(victim, "child")} {
		if _, err := Mount(path); err == nil {
			t.Fatalf("accepted unsafe mount point: %s", path)
		}
	}
	data, err := os.ReadFile(victim)
	if err != nil || string(data) != "keep" {
		t.Fatal("validation changed local data")
	}
	missing := filepath.Join(home, "new", "drive")
	if _, err := Mount(missing); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "new")); !os.IsNotExist(err) {
		t.Fatal("validation created directories")
	}
}

func TestOverlapIncludesAliasesMissingLeavesAndCaseVariants(t *testing.T) {
	home := homeFixture(t)
	share := filepath.Join(home, "Shared")
	if err := os.Mkdir(share, 0700); err != nil {
		t.Fatal(err)
	}
	for _, point := range []string{share, filepath.Join(share, "new", "drive"), home} {
		if err := Pair(share, point); err == nil {
			t.Fatalf("accepted overlap: %s", point)
		}
	}
	if err := Pair(share, filepath.Join(home, "drive")); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(home, "alias")
	if err := os.Symlink(share, alias); err != nil {
		t.Skip(err)
	}
	if err := Pair(share, filepath.Join(alias, "new-drive")); err == nil {
		t.Fatal("overlap hidden behind parent symlink")
	}
	lower := filepath.Join(home, "shared")
	if a, err := os.Stat(lower); err == nil {
		b, _ := os.Stat(share)
		if os.SameFile(a, b) && !Overlap(share, filepath.Join(lower, "future")) {
			t.Fatal("case alias bypassed overlap check")
		}
	}
}

func TestShareCannotExposeHomeRootOrApplicationMetadata(t *testing.T) {
	home := homeFixture(t)
	for _, path := range []string{home, filepath.VolumeName(home) + string(filepath.Separator), paths.Root(home), filepath.Join(paths.Root(home), "clients", "name"), filepath.Join(paths.Root(home), "server")} {
		if _, err := Share(path); err == nil {
			t.Fatalf("accepted unsafe share: %s", path)
		}
	}
	if _, err := Share(filepath.Join(paths.Root(home), "shares", "docs")); err != nil {
		t.Fatal("default shared-data directory rejected:", err)
	}
}

func TestSavedAndActiveMountBoundariesProtectSharing(t *testing.T) {
	home := homeFixture(t)
	point := filepath.Join(home, "drive")
	mountPath, _ := config.MountPath()
	if err := config.Save(mountPath, config.Config{MountPoint: point, Paused: true}); err != nil {
		t.Fatal(err)
	}
	if err := Shares(map[string]string{"S": point}); err == nil {
		t.Fatal("saved mount accepted as share")
	}
	active := filepath.Join(home, "active")
	if err := service.WritePID("mount", os.Getpid()); err != nil {
		t.Fatal(err)
	}
	state, err := json.Marshal(map[string]string{"mount_point": active})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(mountPath), "state.json"), state, 0600); err != nil {
		t.Fatal(err)
	}

	if err := Shares(map[string]string{"S": filepath.Join(active, "sub")}); err == nil {
		t.Fatal("live mount override was ignored")
	}
}

func TestConfiguredSharesRejectMountOverlapAndMalformedConfig(t *testing.T) {
	home := homeFixture(t)
	share := filepath.Join(home, "docs")
	clientPath, _ := config.ClientPath("alice")
	if err := config.Save(clientPath, config.Config{ClientName: "alice", Shares: map[string]string{"S": share}, Paused: true}); err != nil {
		t.Fatal(err)
	}
	if err := ConfiguredShares(filepath.Join(share, "drive")); err == nil {
		t.Fatal("mount inside saved share accepted")
	}
	if err := ConfiguredShares(filepath.Join(home, "drive")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clientPath, []byte("broken config"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ConfiguredShares(filepath.Join(home, "drive")); err == nil {
		t.Fatal("malformed share config silently ignored")
	}
}

func TestConfiguredMountErrorFailsClosed(t *testing.T) {
	home := homeFixture(t)
	mountPath, _ := config.MountPath()
	if err := os.MkdirAll(filepath.Dir(mountPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mountPath, []byte("broken config"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Shares(map[string]string{"S": filepath.Join(home, "docs")}); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Fatal("corrupt mount config ignored", err)
	}
}
