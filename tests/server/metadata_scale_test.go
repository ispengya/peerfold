package server_test

import (
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/viewer"
)

// Real compressed TCP snapshot, with synthetic server nodes. This intentionally
// excludes owner disk scanning and FUSE to measure the metadata transport itself.
func TestMetadataSnapshotTCPScale(t *testing.T) {
	if os.Getenv("PEERFOLD_METADATA_SCALE") != "1" {
		t.Skip("set PEERFOLD_METADATA_SCALE=1 for large TCP snapshots")
	}
	for _, files := range []int{10000, 100000, 1000000} {
		t.Run(fmt.Sprint(files), func(t *testing.T) {
			s, addr := start(t)
			registerForQuery(t, s, "owner")
			nodes := []node.Node{{Path: "S", Kind: node.KindDir, Mode: 0755}}
			for i := 0; i < files; i++ {
				dir := fmt.Sprintf("S/d%06d", i/100)
				if i%100 == 0 {
					nodes = append(nodes, node.Node{Path: dir, Kind: node.KindDir, Mode: 0755})
				}
				nodes = append(nodes, node.Node{Path: fmt.Sprintf("%s/f%08d", dir, i), Size: 42, Mode: 0644, Mtime: 100, Ctime: 200, Ino: uint64(i + 1000), Uid: 501, Gid: 20})
			}
			s.Index().Apply("owner", nodes)
			v, err := viewer.Dial(addr)
			if err != nil {
				t.Fatal(err)
			}
			m := mount.New(mount.NewViewerCaller(v), mount.DefaultOptions())
			defer m.Close()
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			started := time.Now()
			if err := m.SyncMetadata(); err != nil {
				t.Fatal(err)
			}
			elapsed := time.Since(started)
			runtime.GC()
			runtime.ReadMemStats(&after)
			var st mount.Stat
			if c := m.Getattr(fmt.Sprintf("/owner/S/d%06d/f%08d", (files-1)/100, files-1), &st, 0); c != 0 || st.Size != 42 {
				t.Fatalf("tail missing: %d %+v", c, st)
			}
			t.Logf("files=%d nodes=%d compressed_TCP_snapshot=%s mount_heap_delta_MiB=%.2f total_alloc_MiB=%.2f IO=%+v", files, len(nodes)+1, elapsed, float64(int64(after.HeapAlloc)-int64(before.HeapAlloc))/(1<<20), float64(after.TotalAlloc-before.TotalAlloc)/(1<<20), m.IOStats())
			runtime.KeepAlive(nodes)
			runtime.KeepAlive(s)
		})
	}
}
