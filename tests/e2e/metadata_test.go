package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/viewer"
)

func TestE2EMetadataReplicaAndAtomicLock(t *testing.T) {
	// Both large fixtures own their TCP server and temp tree. Overlap
	// Windows file creation, metadata I/O and cleanup within the CI budget.
	if runtime.GOOS == "windows" {
		t.Parallel()
	}
	s, addr := startServer(t)
	files := map[string]string{".git/HEAD": "ref: refs/heads/main\n", ".state/HEAD": "local", "plain": "hello", "script": "#!/bin/sh\n"}
	for i := 0; i < 10000; i++ {
		files[fmt.Sprintf("sub/d%d/file", i)] = "body"
	}
	root := share(t, "S", files)
	if err := os.Chmod(filepath.Join(root, "script"), 0755); err != nil {
		t.Fatal(err)
	}
	join(t, addr, "owner", "S="+root)
	if _, ok := s.Index().Lookup("owner", "S/.git/HEAD"); ok {
		t.Fatal("owner published hidden Git metadata")
	}
	newMount := func(name string) *mount.Mount {
		v, err := viewer.Dial(addr)
		if err != nil {
			t.Fatal(err)
		}
		backend := mount.NewPooledViewerCaller(v, 2)
		m := mount.New(backend, mount.DefaultOptions())
		if err := m.SyncMetadata(); err != nil {
			t.Fatal(err)
		}
		m.StartWatch()
		t.Cleanup(func() { m.Close() })
		return m
	}
	a, b := newMount("a"), newMount("b")
	var st mount.Stat
	for _, p := range []string{"plain", "script", ".state/HEAD", "sub/d9999/file"} {
		if c := a.Getattr("/owner/S/"+p, &st, 0); c != 0 {
			t.Fatalf("%s: %d", p, c)
		}
		if p == "plain" && st.Mode&0100 != 0 {
			t.Fatal("plain became executable")
		}
		if p == "script" {
			if runtime.GOOS == "windows" {
				if st.Mode&0111 != 0 {
					t.Fatal("Windows chmod fabricated execute bits")
				}
			} else if st.Mode&0100 == 0 {
				t.Fatal("script lost executable bit")
			}
		}
		if p == "plain" {
			n, ok := s.Index().Lookup("owner", "S/plain")
			if n.NoUnixOwner != (runtime.GOOS == "windows") || st.NoUnixOwner != n.NoUnixOwner {
				t.Fatalf("ownership availability lost across publication, index, snapshot or stat: %+v %+v", n, st)
			}
			if !ok || n.Ino != st.Ino || n.Ctime != st.Ctime || n.Uid != st.Uid || n.Gid != st.Gid {
				t.Fatalf("identity lost: %+v %+v", n, st)
			}
		}
	}
	// No watcher is running on the owner. Acknowledged mount mutations must
	// still update the server and both metadata replicas.
	if c := a.Mkdir("/owner/S/newdir", 0755); c != 0 {
		t.Fatal(c)
	}
	if c := a.Getattr("/owner/S/newdir", &st, 0); c != 0 {
		t.Fatal(c)
	}
	waitFor(t, "mkdir replicated", func() bool { return b.Getattr("/owner/S/newdir", &st, 0) == 0 })
	mode := uint32(0755)
	if runtime.GOOS == "windows" {
		mode = 0444
	}
	if c := a.Chmod("/owner/S/plain", mode, ^uint64(0)); c != 0 {
		t.Fatal(c)
	}
	waitFor(t, "chmod replicated", func() bool {
		if b.Getattr("/owner/S/plain", &st, 0) != 0 {
			return false
		}
		if runtime.GOOS == "windows" {
			return st.OwnerMode == 0444
		}
		return st.Mode&0100 != 0
	})
	if runtime.GOOS == "windows" {
		if c := a.Chmod("/owner/S/plain", 0666, ^uint64(0)); c != 0 {
			t.Fatal(c)
		}
		waitFor(t, "writable again", func() bool { return b.Getattr("/owner/S/plain", &st, 0) == 0 && st.OwnerMode == 0666 })
	}
	if c := a.Rename("/owner/S/sub", "/owner/S/moved"); c != 0 {
		t.Fatal(c)
	}
	if c := a.Getattr("/owner/S/moved/d9999/file", &st, 0); c != 0 {
		t.Fatalf("local subtree rename: %d", c)
	}
	waitFor(t, "subtree rename replicated", func() bool { return b.Getattr("/owner/S/moved/d9999/file", &st, 0) == 0 })
	// Both mounts start from the same absent-name snapshot. Owner O_EXCL must
	// make exactly one caller succeed before either writes any lock contents.
	lock := "/owner/S/.state/index.lock"
	var wg sync.WaitGroup
	results := make(chan int, 2)
	start := make(chan struct{})
	for _, m := range []*mount.Mount{a, b} {
		wg.Add(1)
		go func(m *mount.Mount) {
			defer wg.Done()
			<-start
			_, code := m.CreateWithFlags(lock, 0644, mount.OReadWrite, true)
			results <- code
		}(m)
	}
	close(start)
	wg.Wait()
	close(results)
	successes, exists := 0, 0
	for c := range results {
		if c == 0 {
			successes++
		} else if c == -mount.EEXIST {
			exists++
		} else {
			t.Fatalf("unexpected create error %d", c)
		}
	}
	if successes != 1 || exists != 1 {
		t.Fatalf("lock winners=%d conflicts=%d", successes, exists)
	}
	if _, err := os.Stat(filepath.Join(root, ".state", "index.lock")); err != nil {
		t.Fatal("success returned before owner reserved name", err)
	}
	if c := a.Getattr("/owner/S/.git/HEAD", &st, 0); c != -mount.ENOENT {
		t.Fatal(c)
	}
}

// Uses real owner disk events and TCP replication but no kernel driver, so it
// separates replication latency from FSKit's own attribute/content caches.
func TestE2ETenThousandFilesOwnerChangeVisibility(t *testing.T) {
	// Both large fixtures own their TCP server and temp tree. Overlap
	// Windows file creation, metadata I/O and cleanup within the CI budget.
	if runtime.GOOS == "windows" {
		t.Parallel()
	}
	_, addr := startServer(t)
	files := make(map[string]string, 10000)
	for i := 0; i < 10000; i++ {
		files[fmt.Sprintf("d%03d/f%05d", i/100, i)] = "original"
	}
	root := share(t, "S", files)
	owner := join(t, addr, "owner", "S="+root)
	w, err := owner.Watch()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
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
	var latency []time.Duration
	for i := 0; i < 20; i++ {
		rel := fmt.Sprintf("d%03d/f%05d", i/100, i)
		path := "/owner/S/" + rel
		fh, c := m.Open(path, mount.OReadOnly)
		if c != 0 {
			t.Fatal(c)
		}
		// Load old content first, so successful visibility must invalidate bytes,
		// not merely update an unopened file's stat record.
		buf := make([]byte, 8)
		if n := m.Read(path, buf, 0, fh); n != 8 || string(buf) != "original" {
			t.Fatalf("initial read %d %q", n, buf)
		}
		body := []byte(fmt.Sprintf("updated-%08d", i))
		started := time.Now()
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), body, 0644); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for {
			var st mount.Stat
			if m.Getattr(path, &st, fh) == 0 && st.Size == int64(len(body)) {
				out := make([]byte, len(body))
				if n := m.Read(path, out, 0, fh); n == len(body) && string(out) == string(body) {
					break
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("owner change not visible through cached open handle %s", rel)
			}
			time.Sleep(time.Millisecond)
		}
		latency = append(latency, time.Since(started))
		if c := m.Release(path, fh); c != 0 {
			t.Fatal(c)
		}
	}
	sort.Slice(latency, func(i, j int) bool { return latency[i] < latency[j] })
	t.Logf("10000 real files; owner write -> VFS stat+content visibility: n=%d p50=%s p95=%s max=%s; IO=%+v", len(latency), latency[len(latency)/2], latency[len(latency)*95/100], latency[len(latency)-1], m.IOStats())
}
