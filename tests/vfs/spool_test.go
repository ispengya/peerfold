package vfs

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ispengya/peerfold/internal/node"
)

func spoolMount(t *testing.T, backend Backend) *FS {
	t.Helper()
	opts := DefaultOptions()
	opts.SpoolDir = t.TempDir()
	opts.WriteMemoryLimit = 4096
	opts.WriteMemoryTotal = 8192
	m := New(backend, opts)
	t.Cleanup(func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		for fh := range m.files {
			m.closeHandle(fh)
		}
	})
	return m
}

func TestSpoolWritesReadTruncatePublishAndCleanup(t *testing.T) {
	f := &boundaryBackend{}
	m := spoolMount(t, f)
	fh := m.newHandleLocked("/owner/S/f", node.KindFile)
	h := m.files[fh]
	h.loaded = true
	body := bytes.Repeat([]byte("abcd"), 4096)
	if n := m.Write(h.path, body, 0, fh); n != len(body) {
		t.Fatal(n)
	}
	if h.spool == nil || len(h.writes) != 0 {
		t.Fatal("large buffer remained in memory")
	}
	spoolName := h.spool.Name()
	buf := make([]byte, 19)
	if n := m.Read(h.path, buf, 4093, fh); n != len(buf) || !bytes.Equal(buf, body[4093:4112]) {
		t.Fatalf("read %d %q", n, buf)
	}
	if c := m.Truncate(h.path, 20000, fh); c != 0 {
		t.Fatal(c)
	}
	if n := m.Read(h.path, buf, 17000, fh); n != len(buf) || !bytes.Equal(buf, make([]byte, len(buf))) {
		t.Fatal("sparse extension not zero filled")
	}
	if c := m.Flush(h.path, fh); c != 0 {
		t.Fatal(c)
	}
	if len(f.body) != 20000 || !bytes.Equal(f.body[:len(body)], body) {
		t.Fatal("bad published spool")
	}
	if c := m.Release(h.path, fh); c != 0 {
		t.Fatal(c)
	}
	if _, err := os.Stat(spoolName); !os.IsNotExist(err) {
		t.Fatalf("spool not removed: %v", err)
	}
}

func TestAggregateBudgetSpillsSmallFiles(t *testing.T) {
	m := spoolMount(t, &boundaryBackend{})
	var memory int
	spooled := 0
	for i := 0; i < 12; i++ {
		fh := m.newHandleLocked(string(rune('a'+i)), node.KindFile)
		h := m.files[fh]
		h.loaded = true
		if n := m.Write(h.path, make([]byte, 2048), 0, fh); n != 2048 {
			t.Fatal(n)
		}
	}
	for _, h := range m.files {
		if h.spool != nil {
			spooled++
		}
		for _, data := range h.writes {
			memory += cap(data)
		}
	}
	if spooled == 0 || memory > m.opts.WriteMemoryTotal {
		t.Fatalf("memory=%d spooled=%d", memory, spooled)
	}
}

func TestSpoolSnapshotDoesNotChangeDuringUpload(t *testing.T) {
	f := &orderedPutBackend{entered: make(chan struct{}), resume: make(chan struct{})}
	m := spoolMount(t, f)
	fh := m.newHandleLocked("/owner/S/f", node.KindFile)
	h := m.files[fh]
	h.loaded = true
	original := bytes.Repeat([]byte("A"), 8192)
	m.Write(h.path, original, 0, fh)
	done := make(chan int, 1)
	go func() { done <- m.Flush("/owner/S/f", fh) }()
	<-f.entered
	if n := m.Write("/owner/S/f", []byte("B"), 0, fh); n != 1 {
		t.Fatal(n)
	}
	close(f.resume)
	if c := <-done; c != 0 {
		t.Fatal(c)
	}
	if !bytes.Equal(f.body, original) || h.isClean() {
		t.Fatal("in-flight snapshot mutated")
	}
	if c := m.Flush(h.path, fh); c != 0 {
		t.Fatal(c)
	}
	if f.body[0] != 'B' {
		t.Fatal("later write lost")
	}
}

func TestSpoolFailureLeavesPreviousBytesIntact(t *testing.T) {
	m := spoolMount(t, &boundaryBackend{})
	fh := m.newHandleLocked("/owner/S/f", node.KindFile)
	h := m.files[fh]
	h.loaded = true
	m.Write(h.path, []byte("safe"), 0, fh)
	occupied := filepath.Join(t.TempDir(), "file")
	os.WriteFile(occupied, []byte("x"), 0600)
	h.spoolDir = occupied
	if n := m.Write(h.path, make([]byte, 8192), 4, fh); n >= 0 {
		t.Fatal("spool failure ignored")
	}
	if h.size != 4 || string(h.content()) != "safe" {
		t.Fatal("failed spill changed buffered content")
	}
}

func TestSpoolLoadsOriginalAndDurablePeerWithoutZeros(t *testing.T) {
	original := bytes.Repeat([]byte("abcdefgh"), 2048)
	f := &boundaryBackend{body: append([]byte(nil), original...)}
	m := spoolMount(t, f)
	a := m.newHandleLocked("/owner/S/f", node.KindFile)
	b := m.newHandleLocked("/owner/S/f", node.KindFile)
	for _, fh := range []uint64{a, b} {
		m.files[fh].size = int64(len(original))
		m.files[fh].contentSize = int64(len(original))
	}
	if n := m.Write("/owner/S/f", []byte("X"), 2, a); n != 1 {
		t.Fatal(n)
	}
	if m.files[a].spool == nil {
		t.Fatal("large original not staged")
	}
	if c := m.Flush("/owner/S/f", a); c != 0 {
		t.Fatal(c)
	}
	if c := m.Fsync("/owner/S/f", false, b); c != 0 {
		t.Fatal(c)
	}
	original[2] = 'X'
	if !bytes.Equal(f.body, original) {
		t.Fatal("peer fsync replaced staged data with zeros")
	}
}

func TestSpoolSnapshotAndRecoveryRemainBounded(t *testing.T) {
	f := &boundaryBackend{}
	m := spoolMount(t, f)
	m.opts.RecoveryDir = t.TempDir()
	m.opts.SpoolFileLimit = 64 << 20
	fh := m.newHandleLocked("/owner/S/large", node.KindFile)
	h := m.files[fh]
	h.loaded = true
	if n := m.Write(h.path, []byte("tail"), 20<<20, fh); n != 4 {
		t.Fatal(n)
	}
	snap, err := h.snapshotLocked()
	if err != nil {
		t.Fatal(err)
	}
	if snap.body != nil || snap.file == nil {
		t.Fatal("snapshot materialized large file in memory")
	}
	snap.close()
	h.conflict = true
	if c := m.Release(h.path, fh); c != -EIO {
		t.Fatal(c)
	}
	dirs, err := os.ReadDir(m.opts.RecoveryDir)
	if err != nil || len(dirs) != 1 {
		t.Fatalf("recovery %v %v", dirs, err)
	}
	info, err := os.Stat(filepath.Join(m.opts.RecoveryDir, dirs[0].Name(), "content"))
	if err != nil || info.Size() != 20<<20+4 {
		t.Fatalf("recovery length %v %v", info, err)
	}
	files, _ := os.ReadDir(m.opts.SpoolDir)
	if len(files) != 0 {
		t.Fatalf("orphaned active spool: %v", files)
	}
}

func TestFailedFullOverwriteDoesNotMarkOriginalLoaded(t *testing.T) {
	f := &boundaryBackend{body: bytes.Repeat([]byte("A"), 8192)}
	m := spoolMount(t, f)
	fh := m.newHandleLocked("/owner/S/f", node.KindFile)
	h := m.files[fh]
	h.size = 8192
	h.contentSize = 8192
	occupied := filepath.Join(t.TempDir(), "occupied")
	if err := os.WriteFile(occupied, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	h.spoolDir = occupied
	if n := m.Write(h.path, make([]byte, 8192), 0, fh); n >= 0 {
		t.Fatal("spill failure accepted")
	}
	if h.loaded {
		t.Fatal("failed overwrite suppressed later original load")
	}
	h.spoolDir = m.opts.SpoolDir
	if n := m.Write(h.path, []byte("X"), 0, fh); n != 1 {
		t.Fatal(n)
	}
	if c := m.Flush(h.path, fh); c != 0 {
		t.Fatal(c)
	}
	if f.body[0] != 'X' || f.body[1] != 'A' {
		t.Fatal("failed full write caused later zero corruption")
	}
}

func TestSpoolWriteErrorQuarantinesPartialCopy(t *testing.T) {
	backend := &boundaryBackend{}
	m := spoolMount(t, backend)
	m.opts.RecoveryDir = t.TempDir()
	fh := m.newHandleLocked("/owner/S/f", node.KindFile)
	h := m.files[fh]
	h.loaded = true
	body := bytes.Repeat([]byte("a"), 8192)
	if n := m.Write(h.path, body, 0, fh); n != len(body) {
		t.Fatal(n)
	}
	// Model a WriteAt that overwrote a prefix before the device filled up.
	if _, err := h.spool.WriteAt([]byte("partial"), 0); err != nil {
		t.Fatal(err)
	}
	h.storageErr = io.ErrShortWrite
	h.journalCleanup = func() { t.Error("removed a prior intact pending record") }
	if code := m.Release(h.path, fh); code != -EIO || backend.puts != 0 {
		t.Fatalf("release=%d puts=%d", code, backend.puts)
	}
	entries, err := os.ReadDir(m.opts.RecoveryDir)
	if err != nil || len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), "incomplete-") {
		t.Fatalf("partial copy published as valid: %v %v", entries, err)
	}
	dir := filepath.Join(m.opts.RecoveryDir, entries[0].Name())
	copy(body, "partial")
	if got, err := os.ReadFile(filepath.Join(dir, "content")); err != nil || !bytes.Equal(got, body) {
		t.Fatal("lost salvageable bytes", err)
	}
	if meta, err := os.ReadFile(filepath.Join(dir, "metadata.json")); err != nil || !bytes.Contains(meta, []byte(io.ErrShortWrite.Error())) {
		t.Fatal("missing storage error", err)
	}
}
