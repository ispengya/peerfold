package vfs

import (
	"fmt"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/node"
)

func BenchmarkCachedRead4K(b *testing.B) {
	for _, unit := range []int{256 << 10, 512 << 10, 1 << 20} {
		b.Run(fmt.Sprint(unit), func(b *testing.B) {
			m := New(nil, DefaultOptions())
			fh := m.newHandleLocked("/S/f", node.KindFile)
			m.files[fh].size = int64(unit)
			m.files[fh].contentSize = int64(unit)
			m.opts.ChunkSize = unit
			m.opts.ListingPrefetch = 0
			m.cache.putUnitAt(fh, m.cache.generation(fh), unit, 0, make([]byte, unit))
			buf := make([]byte, 4096)
			b.SetBytes(int64(len(buf)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if n := m.Read("/S/f", buf, 0, fh); n != len(buf) {
					b.Fatalf("read=%d", n)
				}
			}
		})
	}
}

func BenchmarkDirtyRead4K(b *testing.B) {
	for _, size := range []int{1 << 20, 10 << 20} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			m := New(nil, DefaultOptions())
			fh := m.newHandleLocked("/S/f", node.KindFile)
			h := m.files[fh]
			h.size = int64(size)
			h.loaded = true
			h.writes[0] = make([]byte, size)
			h.markDirty()
			buf := make([]byte, 4096)
			b.SetBytes(int64(len(buf)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if n := m.Read("/S/f", buf, 0, fh); n != len(buf) {
					b.Fatalf("read=%d", n)
				}
			}
		})
	}
}

func BenchmarkDirectoryPatch512(b *testing.B) {
	for _, count := range []int{1000, 10000, 100000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			d := newDirectoryCache(time.Hour)
			children := make([]node.Node, count)
			byName := make(map[string]node.Node, count)
			for i := range children {
				name := fmt.Sprintf("f%06d", i)
				children[i] = node.Node{Path: "/owner/S/" + name, Kind: node.KindFile}
				byName[name] = children[i]
			}
			d.entries["/owner/S"] = dirCacheEntry{children: children, byName: byName, fetched: time.Now()}
			changed := append([]node.Node(nil), children[count-512:]...)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				d.applyListingEvents(changed, nil)
			}
		})
	}
}

func BenchmarkSequentialWrite10MiB(b *testing.B) {
	for _, unit := range []int{4096, 128 << 10} {
		b.Run(fmt.Sprint(unit), func(b *testing.B) {
			data := make([]byte, unit)
			b.SetBytes(10 << 20)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				h := &openFile{loaded: true, writeLimit: 16 << 20, writes: map[int64][]byte{}}
				for off := 0; off < 10<<20; off += unit {
					if code := h.write(int64(off), data); code != 0 {
						b.Fatal(code)
					}
				}
				if h.size != 10<<20 {
					b.Fatal(h.size)
				}
			}
		})
	}
}

func BenchmarkDiskStagedWrite32MiB(b *testing.B) {
	opts := DefaultOptions()
	opts.SpoolDir = b.TempDir()
	opts.SpoolFileLimit = 64 << 20
	m := New(&boundaryBackend{}, opts)
	data := make([]byte, 64<<10)
	b.SetBytes(32 << 20)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		fh := m.newHandleLocked("/owner/S/large", node.KindFile)
		m.files[fh].loaded = true
		for off := 0; off < 32<<20; off += len(data) {
			if n := m.Write("/owner/S/large", data, int64(off), fh); n != len(data) {
				b.Fatal(n)
			}
		}
		m.mu.Lock()
		snapshot, err := m.files[fh].snapshotLocked()
		m.mu.Unlock()
		if err != nil {
			b.Fatal(err)
		}
		if snapshot.body != nil {
			b.Fatal("disk snapshot allocated entire file")
		}
		snapshot.close()
		m.mu.Lock()
		m.closeHandle(fh)
		m.mu.Unlock()
	}
}

func benchmarkReplica(b *testing.B) (*FS, []string) {
	f := &snapshotFake{fakeCaller: newFakeCaller(), seq: 1}
	f.nodes = []node.Node{{Path: "owner", Kind: node.KindDir}, {Path: "owner/S", Kind: node.KindDir}}
	paths := make([]string, 10000)
	for i := range paths {
		dir := fmt.Sprintf("owner/S/src%03d", i/100)
		if i%100 == 0 {
			f.nodes = append(f.nodes, node.Node{Path: dir, Kind: node.KindDir})
		}
		p := fmt.Sprintf("%s/file%05d.go", dir, i)
		paths[i] = "/" + p
		f.nodes = append(f.nodes, node.Node{Path: p, Ino: uint64(i + 1), Size: 42})
	}
	m := New(f, DefaultOptions())
	if err := m.SyncMetadata(); err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { m.Close() })
	m.applyEvent(Batch{Seq: 2, Nodes: []node.Node{{Path: "/owner/S/.git/index", Size: 200}}})
	return m, paths
}
func BenchmarkSnapshotGetattr(b *testing.B) {
	m, paths := benchmarkReplica(b)
	var st Stat
	i := 0
	for b.Loop() {
		if c := m.Getattr(paths[i%len(paths)], &st, 0); c != 0 || st.Size != 42 {
			b.Fatal(c, st)
		}
		i++
	}
}
func BenchmarkSnapshotReaddir(b *testing.B) {
	m, _ := benchmarkReplica(b)
	fill := func(string, *Stat, int64) bool { return true }
	for b.Loop() {
		if c := m.Readdir("/owner/S/src000", fill, 0, 0); c != 0 {
			b.Fatal(c)
		}
	}
}

// Snapshot and validate a disk-backed append without network or fsync costs.
func BenchmarkSpoolAppendSnapshot(b *testing.B) {
	const size = 32 << 20
	dir := b.TempDir()
	f, err := newSpool(dir)
	if err != nil {
		b.Fatal(err)
	}
	defer discardSpool(f)
	base := make([]byte, size)
	if _, err = f.Write(base); err != nil {
		b.Fatal(err)
	}
	if _, err = f.WriteString("suffix"); err != nil {
		b.Fatal(err)
	}
	h := openFile{spool: f, spoolDir: dir, size: size + 6, revision: contentRevision(base)}
	b.SetBytes(size)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		snap, err := h.snapshotLocked()
		if err != nil {
			b.Fatal(err)
		}
		suffix, n := snap.appendSuffix(h.revision)
		snap.close()
		if suffix == nil || n != size {
			b.Fatal("prefix not verified")
		}
	}
}
