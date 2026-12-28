package vfs

import (
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/node"
)

// Explicit scale test: synthetic nodes isolate index installation, memory and
// callbacks from scanning, transport, content IO and OS filesystem overhead.
func TestMetadataReplicaScale(t *testing.T) {
	if os.Getenv("PEERFOLD_METADATA_SCALE") != "1" {
		t.Skip("set PEERFOLD_METADATA_SCALE=1 for 10k/100k/1m metadata measurements")
	}
	for _, files := range []int{10000, 100000, 1000000} {
		t.Run(fmt.Sprint(files), func(t *testing.T) {
			runtime.GC()
			f := &snapshotFake{fakeCaller: newFakeCaller(), seq: 1}
			f.nodes = append(f.nodes, node.Node{Path: "owner", Kind: node.KindDir}, node.Node{Path: "owner/S", Kind: node.KindDir})
			paths := make([]string, files)
			for i := 0; i < files; i++ {
				dir := fmt.Sprintf("owner/S/d%06d", i/100)
				if i%100 == 0 {
					f.nodes = append(f.nodes, node.Node{Path: dir, Kind: node.KindDir, Mode: 0755})
				}
				p := fmt.Sprintf("%s/f%08d", dir, i)
				paths[i] = "/" + p
				f.nodes = append(f.nodes, node.Node{Path: p, Mode: 0644, Size: 42, Ino: uint64(i + 1000), Ctime: 200, Mtime: 100})
			}
			var pathBytes int64
			for _, n := range f.nodes {
				pathBytes += int64(len(n.Path))
			}
			runtime.GC()
			var before, installed, retained runtime.MemStats
			runtime.ReadMemStats(&before)
			m := New(f, DefaultOptions())
			started := time.Now()
			if err := m.SyncMetadata(); err != nil {
				t.Fatal(err)
			}
			install := time.Since(started)
			runtime.ReadMemStats(&installed)
			runtime.GC()
			runtime.ReadMemStats(&retained)
			const samples = 100000
			var st Stat
			started = time.Now()
			for i := 0; i < samples; i++ {
				if c := m.Getattr(paths[(i*7919)%files], &st, noHandle); c != 0 {
					t.Fatal(c)
				}
			}
			lookup := time.Since(started)
			started = time.Now()
			entries := 0
			for i := 0; i < files; i += 100 {
				dir := fmt.Sprintf("/owner/S/d%06d", i/100)
				if c := m.Readdir(dir, func(name string, _ *Stat, _ int64) bool {
					if name != "." && name != ".." {
						entries++
					}
					return true
				}, 0, noHandle); c != 0 {
					t.Fatal(c)
				}
			}
			walk := time.Since(started)
			if entries != files {
				t.Fatal(entries)
			}
			changes := make([]node.Node, 512)
			for i := range changes {
				changes[i] = node.Node{Path: paths[i%files], Size: 43, Mtime: 101, Ctime: 201}
			}
			started = time.Now()
			m.applyEvent(Batch{Seq: 2, Nodes: changes})
			update := time.Since(started)
			if m.IOStats().DirectoryRPCs != 0 || m.IOStats().ContentRPCs != 0 {
				t.Fatalf("unexpected IO: %+v", m.IOStats())
			}
			t.Logf("files=%d nodes=%d install=%s index_heap_MiB=%.2f path_bytes_MiB=%.2f install_alloc_MiB=%.2f lookup_100k=%s lookup_ns=%.0f readdir_all=%s update_512=%s RPC=%+v", files, len(f.nodes), install, float64(int64(retained.HeapAlloc)-int64(before.HeapAlloc))/(1<<20), float64(pathBytes)/(1<<20), float64(installed.TotalAlloc-before.TotalAlloc)/(1<<20), lookup, float64(lookup.Nanoseconds())/samples, walk, update, m.IOStats())
			runtime.KeepAlive(f)
			runtime.KeepAlive(paths)
			runtime.KeepAlive(m)
		})
	}
}
