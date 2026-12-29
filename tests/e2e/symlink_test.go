package e2e

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/viewer"
)

func TestRelativeSymlinkRoundTripAndBoundaries(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"pkg/bin": "tool"})
	join(t, addr, "owner", "S="+root)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	caller := mount.NewPooledViewerCaller(v, 2)
	defer caller.Close()
	m := mount.New(caller, mount.DefaultOptions())
	if c := m.Symlink("../pkg/bin", "/owner/S/.bin/tool"); c != -mount.ENOENT {
		t.Fatalf("missing parent: %d", c)
	}
	if c := m.Mkdir("/owner/S/.bin", 0755); c != 0 {
		t.Fatal(c)
	}
	for _, target := range []string{"/etc/passwd", "../../escape", "C:/Windows", "../../S/pkg/bin"} {
		if c := m.Symlink(target, "/owner/S/.bin/bad"); c >= 0 {
			t.Fatalf("unsafe target accepted: %q", target)
		}
	}
	// Exercise all path-policy checks even on Windows accounts without
	// SeCreateSymbolicLinkPrivilege. Only the real-link roundtrip needs it.
	t.Run("owner-links", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			probe := filepath.Join(t.TempDir(), "probe")
			err := os.Symlink("relative", probe)
			if errors.Is(err, syscall.Errno(1314)) {
				if c := m.Symlink("../pkg/bin", "/owner/S/.bin/tool"); c >= 0 {
					t.Fatal("owner reported success without link privilege")
				}
				t.Skipf("symlink privilege unavailable: %v", err)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if c := m.Symlink("../pkg/bin", "/owner/S/.bin/tool"); c != 0 {
			t.Fatal(c)
		}
		c, target := m.Readlink("/owner/S/.bin/tool")
		if c != 0 || target != "../pkg/bin" {
			t.Fatalf("readlink %d %q", c, target)
		}
		var st mount.Stat
		if c := m.Getattr("/owner/S/.bin/tool", &st, 0); c != 0 || st.Mode&0170000 != 0120000 {
			t.Fatalf("link stat %d %+v", c, st)
		}
		resolved, err := os.ReadFile(filepath.Join(root, ".bin", "tool"))
		if err != nil || string(resolved) != "tool" {
			t.Fatalf("owner target %q %v", resolved, err)
		}
		data, err := v.Read("owner/S/.bin/tool", 0, -1)
		if err != nil || string(data) != "tool" {
			t.Fatalf("remote target %q %v", data, err)
		}
		if c := m.Symlink("missing", "/owner/S/dangling"); c != 0 {
			t.Fatal(c)
		}
		if c, target := m.Readlink("/owner/S/dangling"); c != 0 || target != "missing" {
			t.Fatalf("dangling readlink %d %q", c, target)
		}
		if c := m.Symlink("loop", "/owner/S/loop"); c != 0 {
			t.Fatal(c)
		}
		if c := m.Unlink("/owner/S/loop"); c != 0 {
			t.Fatal(c)
		}
		if err := v.Symlink("loop", "owner/S/loop"); err != nil {
			t.Fatal(err)
		}
		if _, err := v.Read("owner/S/loop", 0, 1); err == nil {
			t.Fatal("loop read succeeded")
		}
		if err := os.Symlink("/etc/passwd", filepath.Join(root, "outside")); err == nil {
			if _, err := v.Readlink("owner/S/outside"); err == nil {
				t.Fatal("absolute owner path exposed to mount kernel")
			}
		}
		if err := v.Symlink("pkg/bin", "owner/S/another"); err != nil {
			t.Fatal(err)
		}
		if target, err := v.Readlink("owner/S/another"); err != nil || !strings.Contains(target, "pkg") {
			t.Fatalf("connection desynced: %q %v", target, err)
		}
	})
}
