package e2e

import (
	"bytes"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/viewer"
)

func sharedHandleFixture(t *testing.T) (*mount.Mount, string, string) {
	t.Helper()
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"file": "original"})
	owner := join(t, addr, "owner", "S="+root)
	w, err := owner.Watch()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	opts := mount.DefaultOptions()
	opts.RecoveryDir = t.TempDir()
	m := mount.New(mount.NewPooledViewerCaller(v, 2), opts)
	t.Cleanup(func() { m.Close() })
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	m.StartWatch()
	return m, root, opts.RecoveryDir
}

func TestOwnerRenameKeepsReadDescriptor(t *testing.T) {
	m, root, _ := sharedHandleFixture(t)
	const p = "/owner/S/file"
	fh, c := m.Open(p, mount.OReadOnly)
	if c != 0 {
		t.Fatal(c)
	}
	defer m.Release(p, fh)
	buf := make([]byte, 32)
	if n := m.Read(p, buf, 0, fh); n != 8 {
		t.Fatal(n)
	}
	if err := os.Rename(filepath.Join(root, "file"), filepath.Join(root, "renamed")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "rename visible", func() bool {
		var st mount.Stat
		return m.Getattr(p, &st, 0) == -mount.ENOENT && m.Getattr("/owner/S/renamed", &st, 0) == 0
	})
	if n := m.Read(p, buf, 0, fh); n != 8 || string(buf[:n]) != "original" {
		t.Fatalf("old handle after rename: %d %q", n, buf)
	}
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("different"), 0600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "name reused", func() bool { var st mount.Stat; return m.Getattr(p, &st, 0) == 0 && st.Size == 9 })
	if n := m.Read(p, buf, 0, fh); n != 8 || string(buf[:n]) != "original" {
		t.Fatalf("descriptor followed wrong file: %d %q", n, buf)
	}
}

func TestStaleWriterOnSameMountPreservesBothEdits(t *testing.T) {
	m, root, recovery := sharedHandleFixture(t)
	const p = "/owner/S/file"
	first, c := m.Open(p, mount.OReadWrite)
	if c != 0 {
		t.Fatal(c)
	}
	second, c := m.Open(p, mount.OReadWrite)
	if c != 0 {
		t.Fatal(c)
	}
	if n := m.Write(p, []byte("otherone"), 0, second); n != 8 {
		t.Fatal(n)
	}
	if c := m.Fsync(p, false, second); c != 0 {
		t.Fatal(c)
	}
	if c := m.Release(p, second); c != 0 {
		t.Fatal(c)
	}
	checkStaleSave(t, m, first, root, recovery)
}

func TestStaleWriterAfterEditorReplacement(t *testing.T) {
	m, root, recovery := sharedHandleFixture(t)
	const p = "/owner/S/file"
	const tmp = "/owner/S/tmp"
	first, c := m.Open(p, mount.OReadWrite)
	if c != 0 {
		t.Fatal(c)
	}
	next, c := m.Create(tmp, 0600, mount.OReadWrite)
	if c != 0 {
		t.Fatal(c)
	}
	if n := m.Write(tmp, []byte("otherone"), 0, next); n != 8 {
		t.Fatal(n)
	}
	if c := m.Release(tmp, next); c != 0 {
		t.Fatal(c)
	}
	if c := m.Rename(tmp, p); c != 0 {
		t.Fatal(c)
	}
	checkStaleSave(t, m, first, root, recovery)
}

func checkStaleSave(t *testing.T, m *mount.Mount, first uint64, root, recovery string) {
	t.Helper()
	const p = "/owner/S/file"
	if n := m.Write(p, []byte("mychanges"), 0, first); n != 9 {
		t.Fatal(n)
	}
	if c := m.Fsync(p, false, first); c >= 0 {
		t.Error("stale writer published over peer")
	}
	if c := m.Release(p, first); c >= 0 {
		t.Error("stale close succeeded")
	}
	if b, err := os.ReadFile(filepath.Join(root, "file")); err != nil || string(b) != "otherone" {
		t.Fatalf("winner: %q %v", b, err)
	}
	dirs, err := os.ReadDir(recovery)
	if err != nil || len(dirs) != 1 {
		t.Fatalf("missing recovery %v %v", dirs, err)
	}
	if b, err := os.ReadFile(filepath.Join(recovery, dirs[0].Name(), "content")); err != nil || string(b) != "mychanges" {
		t.Fatalf("recovery: %q %v", b, err)
	}
}

// No watch events are applied. The second read must detect a replacement even
// if its first block is already cached and size and mtime are unchanged.
func TestReadDetectsReplacementBeforeWatch(t *testing.T) {
	_, addr := startServer(t)
	const p = "/owner/S/file"
	const size = 1 << 20
	root := share(t, "S", map[string]string{"file": string(bytes.Repeat([]byte("a"), size))})
	join(t, addr, "owner", "S="+root)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	opts := mount.DefaultOptions()
	opts.ChunkSize = 256 << 10
	m := mount.New(mount.NewPooledViewerCaller(v, 2), opts)
	defer m.Close()
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	fh, c := m.Open(p, mount.OReadOnly)
	if c != 0 {
		t.Fatal(c)
	}
	defer m.Release(p, fh)
	buf := make([]byte, size)
	if n := m.Read(p, buf[:1], 0, fh); n != 1 || buf[0] != 'a' {
		t.Fatal(n)
	}
	old := filepath.Join(root, "file")
	info, err := os.Stat(old)
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(root, "next")
	next := bytes.Repeat([]byte("b"), size)
	if err := os.WriteFile(tmp, next, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmp, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, old); err != nil {
		t.Fatal(err)
	}
	// Four concurrent readers share cached blocks and in-flight RPCs.
	// The path form exercises the same generation check without an open.
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			result := make([]byte, size)
			handle := fh
			if i%2 == 0 {
				handle = 0
			}
			<-start
			if n := m.Read(p, result, 0, handle); n != size || !bytes.Equal(result, next) {
				t.Errorf("reader %d after replacement: n=%d first=%c last=%c", i, n, result[0], result[size-1])
			}
		})
	}
	close(start)
	wg.Wait()
}
