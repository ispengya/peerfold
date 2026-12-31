package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/proto"
	"github.com/ispengya/peerfold/internal/viewer"
)

// Exercise the actual owner, relay, viewer pool and VFS without a kernel mount.
// Deliberately leave the owner watcher off to catch stale OPEN results.
func TestOpenPrefetchAndRevalidation(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"file": "small", "big": strings.Repeat("a", proto.MaxOpenBytes+1), "empty": ""})
	join(t, addr, "owner", "S="+root)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	m := mount.New(mount.NewPooledViewerCaller(v, 2), mount.DefaultOptions())
	defer m.Close()
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	const p = "/owner/S/file"
	for _, name := range []string{"big", "empty"} {
		if code := m.RevalidateOpen("/owner/S/" + name); code != 0 {
			t.Fatal(code)
		}
	}
	if s := m.IOStats(); s.OpenBodies != 0 || s.ContentBytes != 0 {
		t.Fatal(s)
	}
	read := func(want string) {
		t.Helper()
		if code := m.RevalidateOpen(p); code != 0 {
			t.Fatal(code)
		}
		fh, code := m.Open(p, mount.OReadOnly)
		if code != 0 {
			t.Fatal(code)
		}
		defer m.Release(p, fh)
		b := make([]byte, 32)
		if n := m.Read(p, b, 0, fh); n != len(want) || string(b[:n]) != want {
			t.Fatalf("read %d, got %q want %q", n, b, want)
		}
	}
	read("small")
	read("small")
	if s := m.IOStats(); s.OpenProbes != 4 || s.OpenBodies != 1 || s.ContentRPCs != 0 || s.ContentBytes != 5 {
		t.Fatalf("second open fetched content again or first read missed: %+v", s)
	}
	// The directory entry and file size stay the same. Without watch events,
	// a directory timestamp or short TTL would return the cached bytes here.
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, []byte("fresh"), 0600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(1700000000, 0)
	if err := os.Chtimes(file, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	read("fresh")
	tmp := filepath.Join(root, "replacement")
	if err := os.WriteFile(tmp, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(root, "file")); err != nil {
		t.Fatal(err)
	}
	read("other")
	if err := os.Remove(filepath.Join(root, "file")); err != nil {
		t.Fatal(err)
	}
	if code := m.RevalidateOpen(p); code != -mount.ENOENT {
		t.Fatalf("deleted file OPEN returned %d", code)
	}
}

func TestTruncateMustNotAdoptConcurrentOwnerEdit(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"f": "initial"})
	join(t, addr, "owner", "S="+root)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	c := mount.NewPooledViewerCaller(v, 2)
	defer c.Close()
	opts := mount.DefaultOptions()
	opts.RecoveryDir = t.TempDir()
	m := mount.New(c, opts)
	defer m.Close()
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	const p = "/owner/S/f"
	writer, code := m.Open(p, mount.OReadWrite)
	if code != 0 {
		t.Fatal(code)
	}
	defer m.Release(p, writer)
	file := filepath.Join(root, "f")
	if err := os.WriteFile(file, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	fh, code := m.OpenForTruncate(p)
	if code != 0 {
		t.Fatal(code)
	}
	if code := m.Truncate(p, 0, fh); code != 0 {
		t.Fatal(code)
	}
	if code := m.Fsync(p, false, fh); code == 0 {
		t.Fatal("stale truncate succeeded")
	}
	if code := m.Release(p, fh); code == 0 {
		t.Fatal("failed truncate silently committed")
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "changed" {
		t.Fatalf("owner edit lost %q %v", got, err)
	}
}
