package e2e

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/viewer"
)

func TestOwnerParentRenameWithReusedName(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"old/file": "original"})
	owner := join(t, addr, "owner", "S="+root)
	watchClient(t, owner)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	m := mount.New(mount.NewPooledViewerCaller(v, 4), mount.DefaultOptions())
	defer m.Close()
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	m.StartWatch()
	const old = "/owner/S/old/file"
	const moved = "/owner/S/moved/file"
	fh, c := m.Open(old, mount.OReadOnly)
	if c != 0 {
		t.Fatal(c)
	}
	defer m.Release(old, fh)
	var before, reused, after, held mount.Stat
	if m.Getattr(old, &before, fh) != 0 {
		t.Fatal("initial stat")
	}
	buf := make([]byte, 16)
	if m.Read(old, buf, 0, fh) != 8 {
		t.Fatal("initial read")
	}
	dir := filepath.Join(root, "old")
	if err := os.Rename(dir, filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("different"), 0600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "moved and replaced files", func() bool {
		return m.Getattr(moved, &after, 0) == 0 && m.Getattr(old, &reused, 0) == 0 && reused.Size == 9
	})
	if m.Getattr(old, &held, fh) != 0 || before.DriverIno != held.DriverIno || held.DriverIno != after.DriverIno || held.DriverIno == reused.DriverIno {
		t.Fatalf("before=%+v held=%+v moved=%+v new=%+v", before, held, after, reused)
	}
	if n := m.Read(old, buf, 0, fh); n != 8 || string(buf[:n]) != "original" {
		t.Fatalf("old handle n=%d content=%q", n, buf)
	}
	if n := m.Read(old, buf, 0, 0); n != 9 || string(buf[:n]) != "different" {
		t.Fatalf("new path n=%d content=%q", n, buf)
	}
}

func TestOwnerReplacementBetweenSequentialReads(t *testing.T) {
	_, addr := startServer(t)
	const p = "/owner/S/file"
	const size = 1 << 20
	const part = size / 4
	root := share(t, "S", map[string]string{"file": string(bytes.Repeat([]byte("a"), size))})
	owner := join(t, addr, "owner", "S="+root)
	watchClient(t, owner)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	m := mount.New(mount.NewPooledViewerCaller(v, 4), mount.DefaultOptions())
	defer m.Close()
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	m.StartWatch()
	fh, c := m.Open(p, mount.OReadOnly)
	if c != 0 {
		t.Fatal(c)
	}
	defer m.Release(p, fh)
	var before, after mount.Stat
	if m.Getattr(p, &before, fh) != 0 {
		t.Fatal("initial stat")
	}
	buf := make([]byte, size)
	if n := m.Read(p, buf[:part], 0, fh); n != part || buf[0] != 'a' {
		t.Fatal(n)
	}
	dst, tmp := filepath.Join(root, "file"), filepath.Join(root, "tmp")
	old, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	next := bytes.Repeat([]byte("b"), size)
	if err := os.WriteFile(tmp, next, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmp, old.ModTime(), old.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "new owner identity", func() bool { return m.Getattr(p, &after, 0) == 0 && before.DriverIno != after.DriverIno })
	if n := m.Read(p, buf[part:2*part], part, fh); n >= 0 {
		t.Fatalf("mixed second part n=%d", n)
	}
	for off := 0; off < size; off += part {
		if n := m.Read(p, buf[off:off+part], int64(off), fh); n != part {
			t.Fatal(off, n)
		}
	}
	if !bytes.Equal(buf, next) {
		t.Fatal("restart did not read one version")
	}
}
