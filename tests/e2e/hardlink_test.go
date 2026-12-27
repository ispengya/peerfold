package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/viewer"
)

func TestHardLinksAcrossTCPPreserveAliasIdentity(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"a": "original"})
	join(t, addr, "owner", "S="+root)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	caller := mount.NewPooledViewerCaller(v, 2)
	defer caller.Close()
	m := mount.New(caller, mount.DefaultOptions())
	if c := m.Link("/owner/S/a", "/owner/S/b"); c != 0 {
		t.Fatal(c)
	}
	ai, _ := os.Stat(filepath.Join(root, "a"))
	bi, _ := os.Stat(filepath.Join(root, "b"))
	if !os.SameFile(ai, bi) {
		t.Fatal("remote operation did not create a real link")
	}
	var stat mount.Stat
	if c := m.Getattr("/owner/S/b", &stat, 0); c != 0 || stat.Nlink != 2 {
		t.Fatalf("stat %d %+v", c, stat)
	}
	fh, c := m.Open("/owner/S/b", mount.OReadOnly)
	if c != 0 {
		t.Fatal(c)
	}
	got := make([]byte, 8)
	if n := m.Read("/owner/S/b", got, 0, fh); n != 8 || string(got) != "original" {
		t.Fatalf("read %d %q", n, got)
	}
	os.WriteFile(filepath.Join(root, "a"), []byte("modified"), 0600)
	if n := m.Read("/owner/S/b", got, 0, fh); n != 8 || string(got) != "modified" {
		t.Fatalf("cached stale alias %d %q", n, got)
	}
	if _, c := m.Open("/owner/S/b", mount.OReadWrite); c != -mount.EOPNOTSUPP {
		t.Fatalf("unsupported mutable alias opened: %d", c)
	}
	if err := v.Put("owner/S/b", strings.NewReader("replace")); err == nil {
		t.Fatal("remote put split aliases")
	}
	if c := m.Link("/owner/S/a", "/other/S/b"); c != -mount.EXDEV {
		t.Fatal(c)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.Link(filepath.Join(root, "a"), outside); err != nil {
		t.Fatal(err)
	}
	if n := m.Read("/owner/S/b", got, 0, fh); n >= 0 {
		t.Fatal("cached alias bypassed owner authorization")
	}
	os.Remove(outside)
	if c := m.Release("/owner/S/b", fh); c != 0 {
		t.Fatal(c)
	}
	if c := m.Unlink("/owner/S/b"); c != 0 {
		t.Fatal(c)
	}
	if data, err := v.Read("owner/S/a", 0, -1); err != nil || string(data) != "modified" {
		t.Fatalf("unlink damaged surviving alias %q %v", data, err)
	}
}

func TestHardLinkPublishesPendingEmptySource(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{})
	join(t, addr, "owner", "S="+root)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	caller := mount.NewPooledViewerCaller(v, 2)
	defer caller.Close()
	m := mount.New(caller, mount.DefaultOptions())
	fh, c := m.Create("/owner/S/empty", 0600, mount.OReadWrite)
	if c != 0 {
		t.Fatal(c)
	}
	if c := m.Link("/owner/S/empty", "/owner/S/alias"); c != 0 {
		t.Fatal(c)
	}
	a, err := os.Stat(filepath.Join(root, "empty"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.Stat(filepath.Join(root, "alias"))
	if err != nil || !os.SameFile(a, b) {
		t.Fatalf("not linked: %v", err)
	}
	if c := m.Fsync("/owner/S/empty", false, fh); c != 0 {
		t.Fatal(c)
	}
	if n := m.Write("/owner/S/empty", []byte("x"), 0, fh); n != -mount.EOPNOTSUPP {
		t.Fatalf("linked writable handle accepted data: %d", n)
	}
	if c := m.Release("/owner/S/empty", fh); c != 0 {
		t.Fatal(c)
	}
}
