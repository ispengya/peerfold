package vfs

import (
	"fmt"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/node"
)

func BenchmarkSmallFileCacheFill(b *testing.B) {
	for _, count := range []int{1000, 10000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			c := newChunkCache(64<<20, 256<<20)
			data := make([]byte, 1024)
			for i := 0; i < count; i++ {
				c.bind(uint64(i+1), fmt.Sprintf("/file-%d", i))
				c.put(uint64(i+1), 0, data)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				c.put(1, int64(i+1), data)
			}
		})
	}
}

func TestReaddirCookiesResumeLargeSnapshotWithoutRepeatingEntries(t *testing.T) {
	m := newTestMount(t)
	m.opts.ListingPrefetch = 0
	f := fakeOf(t, m)
	f.addDir("/many")
	for i := 0; i < 513; i++ {
		f.addFile(fmt.Sprintf("/many/%04d", i), i)
	}
	fh, code := m.Opendir("/many")
	if code != 0 {
		t.Fatal(code)
	}
	defer m.Release("/many", fh)
	offset := int64(0)
	seen := map[string]bool{}
	for page := 0; page < 100; page++ {
		accepted := 0
		if code := m.Readdir("/many", func(name string, _ *Stat, next int64) bool {
			if accepted == 17 {
				return false
			}
			if seen[name] {
				t.Fatalf("duplicate entry %s after cookie %d", name, offset)
			}
			if next <= offset {
				t.Fatalf("non-advancing cookie: %d <= %d", next, offset)
			}
			seen[name], offset = true, next
			accepted++
			return true
		}, offset, fh); code != 0 {
			t.Fatal(code)
		}
		if accepted == 0 {
			break
		}
	}
	if len(seen) != 515 {
		t.Fatalf("entries = %d", len(seen))
	}
	if f.countCalls("List /many") != 1 {
		t.Fatal("resumed enumeration fetched the directory again")
	}
	f.addFile("/many/new", 3)
	m.applyEvent(Batch{Nodes: []node.Node{{Path: "/many/new", Kind: node.KindFile, Size: 3}}})
	found := false
	m.Readdir("/many", func(name string, _ *Stat, _ int64) bool { found = found || name == "new"; return true }, 0, fh)
	if !found {
		t.Fatal("rewinding did not refresh changed directory")
	}
}

func TestSmallSiblingPrefetchReusesBodiesAndInvalidatesChanges(t *testing.T) {
	m := newTestMount(t)
	m.opts.SmallFilePrefetch = 2
	f := fakeOf(t, m)
	f.addContent("/a", []byte("first"))
	f.addContent("/b", []byte("old"))
	f.addContent("/c", []byte("third"))
	f.addFile("/large", smallFileLimit+1)
	f.addFile("/linked", 3)
	f.nodes["/linked"] = node.Node{Path: "/linked", Kind: node.KindFile, Nlink: 2, Size: 3}
	fh, _ := m.Open("/a", OReadOnly)
	if n := m.Read("/a", make([]byte, 5), 0, fh); n != 5 {
		t.Fatal(n)
	}
	m.Release("/a", fh)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && f.countCalls("Read /c") == 0 {
		time.Sleep(time.Millisecond)
	}
	// Joining the speculation token makes the check independent of timing.
	for len(m.prefetchTokens) > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if f.countCalls("Read /b") != 1 || f.countCalls("Read /c") != 1 {
		t.Fatal(f.callLog())
	}
	if f.countCalls("Read /large") != 0 || f.countCalls("Read /linked") != 0 {
		t.Fatal("speculated unsafe or large file")
	}
	m.opts.SmallFilePrefetch = 0
	fh, _ = m.Open("/b", OReadOnly)
	buf := make([]byte, 3)
	if n := m.Read("/b", buf, 0, fh); n != 3 || string(buf) != "old" {
		t.Fatal(n, string(buf))
	}
	if f.countCalls("Read /b") != 1 {
		t.Fatal("prefetched body was not reused")
	}
	f.setContent("/b", []byte("new"))
	m.applyEvent(Batch{Nodes: []node.Node{{Path: "/b", Kind: node.KindFile, Size: 3}}})
	if n := m.Read("/b", buf, 0, fh); n != 3 || string(buf) != "new" {
		t.Fatal("stale prefetch survived remote edit")
	}
	m.Release("/b", fh)
}

func TestChunkCacheAccountingSurvivesEvictionAndReset(t *testing.T) {
	c := newChunkCache(8, 24)
	check := func() {
		t.Helper()
		actual := 0
		for _, body := range c.items {
			actual += len(body)
		}
		if actual != c.used || actual > c.global {
			t.Fatalf("actual=%d accounted=%d", actual, c.used)
		}
	}
	for i := uint64(1); i < 20; i++ {
		c.bind(i, fmt.Sprint(i))
		c.put(i, 0, []byte("1234"))
		check()
	}
	c.invalidate("18")
	check()
	c.dropOpen(19)
	check()
	c.clear()
	check()
	for i := uint64(1); i < 19; i++ {
		c.unbind(i)
	}
	if len(c.refs) != 0 {
		t.Fatalf("leaked path bindings: %v", c.refs)
	}
}

func TestDirectoryResumeSnapshotIsDroppedAfterResync(t *testing.T) {
	m := newTestMount(t)
	m.opts.ListingPrefetch = 0
	f := fakeOf(t, m)
	f.addDir("/d")
	f.addFile("/d/old", 1)
	fh, _ := m.Opendir("/d")
	defer m.Release("/d", fh)
	m.Readdir("/d", func(string, *Stat, int64) bool { return true }, 0, fh)
	f.mu.Lock()
	delete(f.nodes, "/d/old")
	f.mu.Unlock()
	f.addFile("/d/new", 1)
	m.applyEvent(Batch{Resync: true})
	var names []string
	m.Readdir("/d", func(name string, _ *Stat, _ int64) bool { names = append(names, name); return true }, 2, fh)
	if len(names) != 1 || names[0] != "new" {
		t.Fatalf("stale resumed listing after resync: %v", names)
	}
}

func TestReadDoesNotFillChunksPastKnownEOF(t *testing.T) {
	m := newTestMount(t)
	m.opts.SmallFilePrefetch = 0
	f := fakeOf(t, m)
	f.addContent("/small", []byte("hello"))
	fh, _ := m.Open("/small", OReadOnly)
	defer m.Release("/small", fh)
	if n := m.Read("/small", make([]byte, 4*MaxChunkSize), 0, fh); n != 5 {
		t.Fatal(n)
	}
	if f.countCalls("Read /small") != 1 {
		t.Fatalf("reads beyond EOF: %v", f.callLog())
	}
}

func TestRemoteSizeChangesRefreshOpenCleanHandles(t *testing.T) {
	m := newTestMount(t)
	m.opts.SmallFilePrefetch = 0
	f := fakeOf(t, m)
	f.addContent("/changing", []byte("old"))
	fh, code := m.Open("/changing", OReadOnly)
	if code != 0 {
		t.Fatal(code)
	}
	defer m.Release("/changing", fh)
	for _, body := range []string{"old", "a longer remote file", "x", "", "grown again"} {
		f.setContent("/changing", []byte(body))
		m.applyEvent(Batch{Nodes: []node.Node{{Path: "/changing", Kind: node.KindFile, Size: int64(len(body))}}})
		buf := make([]byte, 64)
		n := m.Read("/changing", buf, 0, fh)
		if n != len(body) || string(buf[:max(0, n)]) != body {
			t.Fatalf("body=%q read=%d %q", body, n, buf)
		}
		if n := m.Read("/changing", buf, int64(len(body)), fh); n != 0 {
			t.Fatalf("read past new EOF: %d", n)
		}
	}
}
