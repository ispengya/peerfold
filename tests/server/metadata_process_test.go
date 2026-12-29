package server_test

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/viewer"
)

// Keep the server fixture out of the mount's heap and RSS measurements.
// Use a single child so an external sampler can also record peak RSS.
func TestMetadataSnapshotProcesses(t *testing.T) {
	if os.Getenv("PEERFOLD_METADATA_SCALE") != "1" {
		t.Skip("set PEERFOLD_METADATA_SCALE=1 for large TCP snapshots")
	}
	const files = 1000000
	if addr := os.Getenv("PEERFOLD_SCALE_ADDR"); addr != "" {
		v, err := viewer.Dial(addr)
		if err != nil {
			t.Fatal(err)
		}
		m := mount.New(mount.NewViewerCaller(v), mount.DefaultOptions())
		defer m.Close()
		measureSnapshotHeap(t, "mount", func() {
			if err := m.SyncMetadata(); err != nil {
				t.Fatal(err)
			}
		})
		var st mount.Stat
		for _, i := range []int{0, files / 2, files - 1} {
			path := fmt.Sprintf("/owner/S/d%06d/f%08d", i/100, i)
			if code := m.Getattr(path, &st, 0); code != 0 || st.Ino != uint64(i+1000) || st.Size != 42 {
				t.Fatalf("%s: code=%d stat=%+v", path, code, st)
			}
		}
		if stats := m.IOStats(); stats.MetadataSnapshots != 1 || stats.DirectoryRPCs != 0 || stats.ContentRPCs != 0 {
			t.Fatal(stats)
		}
		return
	}
	s, addr := start(t)
	registerForQuery(t, s, "owner")
	batch := []node.Node{{Path: "S", Kind: node.KindDir, Mode: 0755}}
	for i := range files {
		dir := fmt.Sprintf("S/d%06d", i/100)
		if i%100 == 0 {
			batch = append(batch, node.Node{Path: dir, Kind: node.KindDir, Mode: 0755})
		}
		batch = append(batch, node.Node{Path: fmt.Sprintf("%s/f%08d", dir, i), Size: 42, Mode: 0644, Mtime: 100, Ctime: 200, Ino: uint64(i + 1000), Uid: 501, Gid: 20})
		if len(batch) >= 1024 || i == files-1 {
			s.Index().Apply("owner", batch)
			batch = batch[:0]
		}
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(t.Context(), exe, "-test.run=^TestMetadataSnapshotProcesses$", "-test.v", "-test.timeout=3m")
	child.Env = append(os.Environ(), "PEERFOLD_SCALE_ADDR="+addr)
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	measureSnapshotHeap(t, "server", func() {
		if err := child.Run(); err != nil {
			t.Fatal(err)
		}
	})
	runtime.KeepAlive(s)
}

func measureSnapshotHeap(t *testing.T, role string, work func()) {
	t.Helper()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	started := time.Now()
	work()
	elapsed := time.Since(started)
	runtime.GC()
	runtime.ReadMemStats(&after)
	t.Logf("role=%s elapsed=%s heap_before_MiB=%.2f heap_after_MiB=%.2f allocated_MiB=%.2f", role, elapsed, float64(before.HeapAlloc)/(1<<20), float64(after.HeapAlloc)/(1<<20), float64(after.TotalAlloc-before.TotalAlloc)/(1<<20))
}
