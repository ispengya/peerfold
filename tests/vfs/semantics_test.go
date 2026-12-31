package vfs

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ispengya/peerfold/internal/node"
)

func TestDisconnectPreservesUnsavedSnapshotAndPreventsReplay(t *testing.T) {
	opts := DefaultOptions()
	opts.RecoveryDir = t.TempDir()
	m := New(&boundaryBackend{}, opts)
	fh := m.newHandleLocked("/owner/S/f", node.KindFile)
	m.files[fh].loaded = true
	if n := m.Write("/owner/S/f", []byte("unsaved"), 0, fh); n != 7 {
		t.Fatal(n)
	}
	m.discardDirtyOnDisconnect()
	if m.files[fh] == nil || !m.files[fh].conflict || m.files[fh].isClean() {
		t.Fatal("unsaved handle discarded or replay enabled")
	}
	if c := m.Flush("/owner/S/f", fh); c != -EIO {
		t.Fatal(c)
	}
	dirs, err := os.ReadDir(opts.RecoveryDir)
	if err != nil || len(dirs) != 1 {
		t.Fatalf("recovery %v %v", dirs, err)
	}
	body, err := os.ReadFile(filepath.Join(opts.RecoveryDir, dirs[0].Name(), "content"))
	if err != nil || string(body) != "unsaved" {
		t.Fatalf("recovery %q %v", body, err)
	}
}

func TestFailedRecoveryCannotReleaseOnlyUnsavedCopy(t *testing.T) {
	opts := DefaultOptions()
	opts.RecoveryDir = filepath.Join(t.TempDir(), "occupied")
	if err := os.WriteFile(opts.RecoveryDir, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	m := New(&boundaryBackend{}, opts)
	fh := m.newHandleLocked("/owner/S/f", node.KindFile)
	h := m.files[fh]
	h.loaded = true
	h.write(0, []byte("unsaved"))
	h.conflict = true
	if c := m.Release(h.path, fh); c != -EIO {
		t.Fatal(c)
	}
	if m.files[fh] == nil || string(m.files[fh].content()) != "unsaved" {
		t.Fatal("last copy lost on recovery failure")
	}
}

func TestConcurrentRecoveryExportsOnce(t *testing.T) {
	opts := DefaultOptions()
	opts.RecoveryDir = t.TempDir()
	m := New(&boundaryBackend{}, opts)
	defer m.Close()
	fh := m.newHandleLocked("/owner/S/f", node.KindFile)
	h := m.files[fh]
	h.loaded = true
	if n := m.Write(h.path, []byte("draft"), 0, fh); n != 5 {
		t.Fatal(n)
	}
	h.conflict = true
	// RELEASE and unmount can both try to export this handle.
	start := make(chan struct{})
	done := make(chan error, 8)
	for range cap(done) {
		go func() { <-start; done <- m.preserveFailedClose(fh) }()
	}
	close(start)
	for range cap(done) {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if code := m.Release(h.path, fh); code != -EIO {
		t.Fatal(code)
	}
	entries, err := os.ReadDir(opts.RecoveryDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("got %d recovery copies, want one: %v", len(entries), err)
	}
}
