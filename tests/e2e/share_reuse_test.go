package e2e

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/viewer"
)

func TestShareReuseRetiresOldHandles(t *testing.T) {
	_, addr := startServer(t)
	old := share(t, "old", map[string]string{"read": "old", "same": "base", "removed": "old"})
	next := share(t, "new", map[string]string{"read": "new", "same": "base", "added": "new"})
	keep := share(t, "keep", map[string]string{"file": "unrelated"})
	c := join(t, addr, "pc", "repo="+old, "keep="+keep)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	caller := mount.NewPooledViewerCaller(v, 2)
	defer caller.Close()
	opts := mount.DefaultOptions()
	opts.RecoveryDir = t.TempDir()
	m := mount.New(caller, opts)
	defer m.Close()
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	m.StartWatch()
	defer m.StopWatch()
	exists := func(p string) bool { var st mount.Stat; return m.Getattr("/pc/"+p, &st, 0) == 0 }
	const read = "/pc/repo/read"
	const write = "/pc/repo/same"
	d, code := m.Opendir("/pc/repo")
	if code != 0 {
		t.Fatal(code)
	}
	clean, code := m.Open(write, mount.OReadWrite)
	if code != 0 {
		t.Fatal(code)
	}
	r, code := m.Open(read, mount.OReadOnly)
	if code != 0 {
		t.Fatal(code)
	}
	b := make([]byte, 3)
	if n := m.Read(read, b, 0, r); n != 3 || string(b) != "old" {
		t.Fatal(n, string(b))
	}
	w, code := m.Open(write, mount.OReadWrite)
	if code != 0 {
		t.Fatal(code)
	}
	if n := m.Write(write, []byte("EDIT"), 0, w); n != 4 {
		t.Fatal(n)
	}
	if err := c.Shutdown(3 * time.Second); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "withdraw", func() bool { return !exists("repo/read") })
	c2 := join(t, addr, "pc", "keep="+keep)
	waitFor(t, "kept", func() bool { return exists("keep/file") })
	if exists("repo/read") {
		t.Fatal("removed share still visible")
	}
	if err := c2.Shutdown(3 * time.Second); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "withdraw2", func() bool { return !exists("keep/file") })
	join(t, addr, "pc", "repo="+next, "keep="+keep)
	waitFor(t, "readded", func() bool { return exists("repo/added") })
	if exists("repo/removed") {
		t.Error("old data still visible")
	}
	fresh, code := m.Open(read, mount.OReadOnly)
	if code != 0 {
		t.Fatal(code)
	}
	if n := m.Read(read, b, 0, fresh); n != 3 || string(b) != "new" {
		t.Fatal(n, string(b))
	}
	if n := m.Read(read, b, 0, r); n > 0 {
		t.Errorf("old reader returned %q from replacement", b[:n])
	}
	code = m.Flush(write, w)
	data, err := os.ReadFile(filepath.Join(next, "same"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "base" || code == 0 {
		t.Errorf("old dirty handle flush=%d, new root now contains %q", code, data)
	}

	if m.Write(write, []byte("BAD"), 0, clean) >= 0 || m.Truncate(write, 0, clean) == 0 {
		t.Fatal("stale writer accepted changes")
	}
	if m.Readdir("/pc/repo", func(string, *mount.Stat, int64) bool { return true }, 0, d) == 0 {
		t.Fatal("old directory reopened")
	}
	if m.Release(write, w) == 0 {
		t.Fatal("lost dirty close")
	}
	paths, err := filepath.Glob(filepath.Join(opts.RecoveryDir, "unsaved-*", "content"))
	if err != nil || len(paths) != 1 {
		t.Fatal(paths, err)
	}
	if b, err := os.ReadFile(paths[0]); err != nil || string(b) != "EDIT" {
		t.Fatal(string(b), err)
	}
	current, code := m.Open(write, mount.OReadWrite)
	if code != 0 || m.Write(write, []byte("FRESH"), 0, current) != 5 || m.Release(write, current) != 0 {
		t.Fatal("new writer failed")
	}
	if b, err := os.ReadFile(filepath.Join(next, "same")); err != nil || string(b) != "FRESH" {
		t.Fatal(string(b), err)
	}
}

func TestShareRestartBeforeWatchDelivery(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "repo", map[string]string{"file": "base"})
	c := join(t, addr, "pc", "repo="+root)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	opts := mount.DefaultOptions()
	opts.RecoveryDir = t.TempDir()
	m := mount.New(mount.NewPooledViewerCaller(v, 2), opts)
	defer m.Close()
	// Subscribe but don't start the watch consumer: the old view is still installed.
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	const file = "/pc/repo/file"
	fh, code := m.Open(file, mount.OReadWrite)
	if code != 0 || m.Write(file, []byte("EDIT"), 0, fh) != 4 {
		t.Fatal(code)
	}
	if err := c.Shutdown(3 * time.Second); err != nil {
		t.Fatal(err)
	}
	join(t, addr, "pc", "repo="+root)
	if m.Release(file, fh) == 0 {
		t.Fatal("server accepted stale write before watch delivery")
	}
	if b, err := os.ReadFile(filepath.Join(root, "file")); err != nil || string(b) != "base" {
		t.Fatal(string(b), err)
	}
}

func TestLiveExclusionsAcrossShareRestart(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "repo", map[string]string{"private/file": "abc", "keep": "yes", "old.log": "abc"})
	c := join(t, addr, "pc", "repo="+root)
	join(t, addr, "other", "work="+share(t, "work", map[string]string{"ok": "yes"}))
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	opts := mount.DefaultOptions()
	opts.RecoveryDir = t.TempDir()
	m := mount.New(mount.NewPooledViewerCaller(v, 2), opts)
	defer m.Close()
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	m.StartWatch()
	exists := func(p string) bool { var st mount.Stat; return m.Getattr("/pc/repo/"+p, &st, 0) == 0 }
	const file = "/pc/repo/private/file"
	const other = "/other/work/ok"
	old, code := m.Open(file, mount.OReadWrite)
	if code != 0 || m.Write(file, []byte("BAD"), 0, old) != 3 {
		t.Fatal(code)
	}
	kept, code := m.Open(other, mount.OReadOnly)
	if code != 0 {
		t.Fatal(code)
	}
	if err := c.Shutdown(3 * time.Second); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "withdrawal", func() bool { return !exists("keep") })
	sh, err := client.NewSharesWithPatterns([]string{"repo=" + root}, []string{filepath.Join(root, "private")}, map[string][]string{"repo": {"**/*.log"}})
	if err != nil {
		t.Fatal(err)
	}
	filtered, err := client.Dial(client.Options{Server: addr, Name: "pc", Shares: sh})
	if err != nil {
		t.Fatal(err)
	}
	defer filtered.Close()
	if err := filtered.UploadTree(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "filtered tree", func() bool { return exists("keep") })
	if exists("private/file") || exists("old.log") {
		t.Fatal("excluded path visible")
	}
	if _, code := m.Open(file, mount.OReadOnly); code == 0 {
		t.Fatal("excluded file opened")
	}
	b := make([]byte, 3)
	if m.Read(other, b, 0, kept) != 3 || string(b) != "yes" {
		t.Fatal("unrelated share disrupted")
	}
	if err := filtered.Shutdown(3 * time.Second); err != nil {
		t.Fatal(err)
	}
	join(t, addr, "pc", "repo="+root)
	waitFor(t, "restored inclusion", func() bool { return exists("private/file") && exists("old.log") })
	if m.Release(file, old) == 0 {
		t.Fatal("old save replayed after removing exclusion")
	}
	if b, err := os.ReadFile(filepath.Join(root, "private", "file")); err != nil || string(b) != "abc" {
		t.Fatal(string(b), err)
	}
}
