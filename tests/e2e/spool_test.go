package e2e

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/viewer"
)

func TestDiskStagingPublishesLargeFileAndReopensBeforeWatch(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{})
	join(t, addr, "owner", "S="+root)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	caller := mount.NewPooledViewerCaller(v, 2)
	defer caller.Close()
	opts := mount.DefaultOptions()
	opts.SpoolDir = t.TempDir()
	opts.RecoveryDir = t.TempDir()
	opts.SpoolFileLimit = 32 << 20
	opts.WriteMemoryLimit = 4096
	m := mount.New(caller, opts)
	defer m.Close()
	path := "/owner/S/large"
	fh, c := m.Create(path, 0600, mount.OReadWrite)
	if c != 0 {
		t.Fatal(c)
	}
	const size = 17 << 20
	if n := m.Write(path, []byte("tail"), size, fh); n != 4 {
		t.Fatal(n)
	}
	if c := m.Flush(path, fh); c != 0 {
		t.Fatal(c)
	}
	if c := m.Rename(path, "/owner/S/final"); c != 0 {
		t.Fatal(c)
	}
	if c := m.Release("/owner/S/final", fh); c != 0 {
		t.Fatal(c)
	}
	reopened, c := m.Create("/owner/S/final", 0600, mount.OReadWrite)
	if c != 0 {
		t.Fatal(c)
	}
	if n := m.Write("/owner/S/final", []byte("HEAD"), 0, reopened); n != 4 {
		t.Fatal(n)
	}
	if c := m.Fsync("/owner/S/final", false, reopened); c != 0 {
		t.Fatal(c)
	}
	if c := m.Release("/owner/S/final", reopened); c != 0 {
		t.Fatal(c)
	}
	file, err := os.Open(filepath.Join(root, "final"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for off, want := range map[int64][]byte{0: []byte("HEAD"), size: []byte("tail"), 8192: make([]byte, 4)} {
		got := make([]byte, 4)
		if _, err := file.ReadAt(got, off); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("offset %d: %q %v", off, got, err)
		}
	}
	entries, err := os.ReadDir(opts.SpoolDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging cleanup %v %v", entries, err)
	}
}
