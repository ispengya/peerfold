package vfs

import (
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/node"
)

type boundaryBackend struct {
	workloadBackend
	body     []byte
	failAt   int64
	puts     int
	durable  []bool
	putPaths []string
	renames  []string
}

func (f *boundaryBackend) Read(p string, off int64, n int) ([]byte, error) {
	if f.failAt > 0 && off >= f.failAt {
		return nil, errors.New("injected read failure")
	}
	if off >= int64(len(f.body)) {
		return nil, nil
	}
	end := min(int64(len(f.body)), off+int64(n))
	return append([]byte(nil), f.body[off:end]...), nil
}
func (f *boundaryBackend) Put(p string, r io.Reader, durable bool) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	f.body = data
	f.puts++
	f.durable = append(f.durable, durable)
	f.putPaths = append(f.putPaths, p)
	return nil
}
func (f *boundaryBackend) Rename(a, z string) error {
	f.renames = append(f.renames, a+" -> "+z)
	return nil
}

type workloadBackend struct {
	mu                               sync.Mutex
	nodes                            []node.Node
	lists, listed, reads, emptyReads int
	fileSize                         int64
}

func (f *workloadBackend) List(p string) ([]node.Node, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists++
	if p == "/" {
		return []node.Node{{Path: "/owner", Kind: node.KindDir}}, nil
	}
	if p == "/owner" {
		return []node.Node{{Path: "/owner/S", Kind: node.KindDir}}, nil
	}
	f.listed += len(f.nodes)
	return append([]node.Node(nil), f.nodes...), nil
}
func (f *workloadBackend) Read(p string, off int64, n int) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if off >= f.fileSize {
		f.emptyReads++
		return nil, nil
	}
	size := min(int64(n), f.fileSize-off)
	return make([]byte, int(size)), nil
}
func (f *workloadBackend) Put(string, io.Reader, bool) error { return nil }
func (f *workloadBackend) Mkdir(string) error                { return nil }
func (f *workloadBackend) Rename(string, string) error       { return nil }
func (f *workloadBackend) Watch() <-chan Batch               { return nil }
func (f *workloadBackend) Remove(p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, n := range f.nodes {
		if n.Path == p {
			f.nodes = append(f.nodes[:i], f.nodes[i+1:]...)
			break
		}
	}
	return nil
}

func TestPartialOriginalReadCannotBePublished(t *testing.T) {
	f := &boundaryBackend{body: make([]byte, 1<<20), failAt: 512 << 10}
	m := New(f, DefaultOptions())
	fh := m.newHandleLocked("/owner/S/f", node.KindFile)
	h := m.files[fh]
	h.size = 1 << 20
	h.contentSize = h.size
	if n := m.Write(h.path, []byte("X"), 0, fh); n >= 0 {
		t.Fatalf("partial original accepted: %d", n)
	}
	if code := m.Flush(h.path, fh); code != 0 {
		t.Fatal(code)
	}
	if len(f.body) != 1<<20 || f.puts != 0 {
		t.Fatal("incomplete content published")
	}
}
func TestPendingRenamePublishesRemoteName(t *testing.T) {
	f := &boundaryBackend{}
	m := New(f, DefaultOptions())
	fh, code := m.Create("/owner/S/tmp", 0644, OReadWrite)
	if code != 0 {
		t.Fatal(code)
	}
	if n := m.Write("/owner/S/tmp", []byte("data"), 0, fh); n != 4 {
		t.Fatal(n)
	}
	if code = m.Rename("/owner/S/tmp", "/owner/S/final"); code != 0 {
		t.Fatal(code)
	}
	if len(f.renames) != 1 {
		t.Fatalf("remote rename missing: %v", f.renames)
	}
}
func TestFlushThenFsyncUpgradesDurability(t *testing.T) {
	f := &boundaryBackend{}
	m := New(f, DefaultOptions())
	fh := m.newHandleLocked("/owner/S/f", node.KindFile)
	m.files[fh].loaded = true
	m.Write("/owner/S/f", []byte("x"), 0, fh)
	if c := m.Flush("/owner/S/f", fh); c != 0 {
		t.Fatal(c)
	}
	if c := m.Fsync("/owner/S/f", false, fh); c != 0 {
		t.Fatal(c)
	}
	if len(f.durable) != 2 || f.durable[0] || !f.durable[1] {
		t.Fatalf("durability=%v", f.durable)
	}
}
func TestConflictingHandlesDoNotSilentlyOverwrite(t *testing.T) {
	f := &boundaryBackend{body: []byte("abcdefgh")}
	m := New(f, DefaultOptions())
	a := m.newHandleLocked("/owner/S/f", node.KindFile)
	b := m.newHandleLocked("/owner/S/f", node.KindFile)
	for _, fh := range []uint64{a, b} {
		m.files[fh].size = 8
		m.files[fh].contentSize = 8
	}
	m.Write("/owner/S/f", []byte("X"), 0, a)
	m.Write("/owner/S/f", []byte("Y"), 7, b)
	if c := m.Flush("/owner/S/f", a); c != 0 {
		t.Fatal(c)
	}
	if c := m.Flush("/owner/S/f", b); c != -EIO {
		t.Fatalf("conflicting save succeeded: %d", c)
	}
	if string(f.body) != "Xbcdefgh" {
		t.Fatal(string(f.body))
	}
}
func TestTruncateChecksAccessAndLogicalLimit(t *testing.T) {
	m := New(&boundaryBackend{}, DefaultOptions())
	fh := m.newHandleLocked("/owner/S/f", node.KindFile)
	h := m.files[fh]
	h.readOnly = true
	if c := m.Truncate(h.path, 0, fh); c != -EBADF {
		t.Fatal(c)
	}
	h.readOnly = false
	h.loaded = true
	if c := m.Truncate(h.path, int64(h.writeLimit)+1, fh); c != -ENOSPC {
		t.Fatal(c)
	}
	if n := m.Write(h.path, []byte("X"), int64(h.writeLimit), fh); n != -ENOSPC {
		t.Fatal(n)
	}
}
func TestGapAndExplicitResyncDropOldOverlay(t *testing.T) {
	for _, reset := range []Batch{{Seq: 3}, {Resync: true}} {
		m := New(&workloadBackend{nodes: []node.Node{{Path: "/owner/S/f", Kind: node.KindFile, Size: 99}}}, DefaultOptions())
		m.applyEvent(Batch{Seq: 1, Nodes: []node.Node{{Path: "/owner/S/f", Kind: node.KindFile, Size: 1}}})
		m.applyEvent(reset)
		n, c := m.lookup("/owner/S/f")
		if c != 0 || n.Size != 99 {
			t.Fatalf("stale metadata: %v %d", n, c)
		}
	}
}
func TestCacheGenerationMetadataIsReclaimed(t *testing.T) {
	c := newChunkCache(1<<20, 1<<20)
	for i := 0; i < 10000; i++ {
		c.invalidate(fmt.Sprint(i))
	}
	if len(c.gen) != 0 {
		t.Fatal(len(c.gen))
	}
	c.bind(1, "/f")
	old := c.generation(1)
	c.clear()
	if c.generation(1) == old {
		t.Fatal("generation reused")
	}
	c.putUnitAt(1, old, cacheBlock, 0, []byte("old"))
	if _, ok := c.get(1, 0); ok {
		t.Fatal("old fill accepted")
	}
}

type orderedPutBackend struct {
	workloadBackend
	putMu   sync.Mutex
	body    []byte
	calls   int
	entered chan struct{}
	resume  chan struct{}
}

func (f *orderedPutBackend) Put(p string, r io.Reader, durable bool) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	f.putMu.Lock()
	f.calls++
	number := f.calls
	f.putMu.Unlock()
	if number == 1 {
		close(f.entered)
		<-f.resume
	}
	f.putMu.Lock()
	f.body = data
	f.putMu.Unlock()
	return nil
}

func TestConcurrentFlushesCommitInSnapshotOrder(t *testing.T) {
	f := &orderedPutBackend{entered: make(chan struct{}), resume: make(chan struct{})}
	m := New(f, DefaultOptions())
	fh := m.newHandleLocked("/owner/S/f", node.KindFile)
	m.files[fh].loaded = true
	m.Write("/owner/S/f", []byte("A"), 0, fh)
	first := make(chan int, 1)
	go func() { first <- m.Flush("/owner/S/f", fh) }()
	<-f.entered
	m.Write("/owner/S/f", []byte("B"), 0, fh)
	second := make(chan int, 1)
	go func() { second <- m.Flush("/owner/S/f", fh) }()
	select {
	case <-second:
		t.Fatal("second flush overtook first")
	case <-time.After(20 * time.Millisecond):
	}
	close(f.resume)
	if c := <-first; c != 0 {
		t.Fatal(c)
	}
	if c := <-second; c != 0 {
		t.Fatal(c)
	}
	if string(f.body) != "B" || !m.files[fh].isClean() {
		t.Fatalf("owner=%q clean=%v", f.body, m.files[fh].isClean())
	}
}

type revisionBackend struct {
	workloadBackend
	entered chan struct{}
	resume  chan struct{}
	once    sync.Once
}

func (f *revisionBackend) List(p string) ([]node.Node, error) {
	first := false
	f.once.Do(func() { first = true; close(f.entered); <-f.resume })
	if first {
		return []node.Node{{Path: "/owner/S/old", Kind: node.KindFile}}, nil
	}
	return []node.Node{{Path: "/owner/S/old", Kind: node.KindFile}, {Path: "/owner/S/new", Kind: node.KindFile}}, nil
}
func TestInFlightListingCannotOverwriteNewerEvent(t *testing.T) {
	f := &revisionBackend{entered: make(chan struct{}), resume: make(chan struct{})}
	m := New(f, DefaultOptions())
	done := make(chan []node.Node, 1)
	go func() {
		ns, _, err := m.listDir("/owner/S")
		if err != nil {
			t.Error(err)
		}
		done <- ns
	}()
	<-f.entered
	m.applyEvent(Batch{Seq: 1, Nodes: []node.Node{{Path: "/owner/S/new", Kind: node.KindFile}}})
	close(f.resume)
	ns := <-done
	if len(ns) != 2 {
		t.Fatalf("new item omitted: %v", ns)
	}
}

func TestDirectoryRenameMigratesOpenDescendant(t *testing.T) {
	f := &boundaryBackend{}
	f.nodes = []node.Node{{Path: "/owner/S/old", Kind: node.KindDir}}
	m := New(f, DefaultOptions())
	fh := m.newHandleLocked("/owner/S/old/A", node.KindFile)
	h := m.files[fh]
	h.loaded = true
	m.Write(h.path, []byte("data"), 0, fh)
	if c := m.Rename("/owner/S/old", "/owner/S/new"); c != 0 {
		t.Fatal(c)
	}
	if h.path != "/owner/S/new/A" {
		t.Fatal(h.path)
	}
	m.Write(h.path, []byte("X"), 0, fh)
	if c := m.Flush(h.path, fh); c != 0 {
		t.Fatal(c)
	}
	if f.putPaths[len(f.putPaths)-1] != "/owner/S/new/A" {
		t.Fatal(f.putPaths)
	}
}
func TestFsyncCleanPeerHandleCannotPublishZeros(t *testing.T) {
	f := &boundaryBackend{body: []byte("data")}
	m := New(f, DefaultOptions())
	a := m.newHandleLocked("/owner/S/f", node.KindFile)
	b := m.newHandleLocked("/owner/S/f", node.KindFile)
	for _, fh := range []uint64{a, b} {
		m.files[fh].size = 4
		m.files[fh].contentSize = 4
	}
	m.Write("/owner/S/f", []byte("edit"), 0, a)
	m.Flush("/owner/S/f", a)
	m.Write("/owner/S/f", []byte("next"), 0, b)
	m.Flush("/owner/S/f", b)
	if c := m.Fsync("/owner/S/f", false, a); c != 0 {
		t.Fatal(c)
	}
	if string(f.body) != "next" {
		t.Fatalf("clean peer overwrote current contents: %q", f.body)
	}
}

func TestFsyncReplacedTargetLoadsCurrentContents(t *testing.T) {
	f := &boundaryBackend{body: []byte("source")}
	f.nodes = []node.Node{
		{Path: "/owner/S/src", Kind: node.KindFile, Size: 6},
		{Path: "/owner/S/dst", Kind: node.KindFile, Size: 3},
	}
	m := New(f, DefaultOptions())
	fh := m.newHandleLocked("/owner/S/dst", node.KindFile)
	h := m.files[fh]
	h.size, h.contentSize = 3, 3
	h.loaded, h.needsSync = true, true
	h.writes[0] = []byte("old")
	if c := m.Rename("/owner/S/src", "/owner/S/dst"); c != 0 {
		t.Fatal(c)
	}
	if c := m.Fsync("/owner/S/dst", false, fh); c != 0 {
		t.Fatal(c)
	}
	if string(f.body) != "source" || f.puts != 1 || !f.durable[0] {
		t.Fatalf("replacement corrupted: body=%q durable=%v", f.body, f.durable)
	}
}

type blockingNamespaceBackend struct {
	boundaryBackend
	entered chan struct{}
	resume  chan struct{}
}

func (f *blockingNamespaceBackend) Rename(a, b string) error {
	close(f.entered)
	<-f.resume
	return f.boundaryBackend.Rename(a, b)
}

func (f *blockingNamespaceBackend) Remove(p string) error {
	close(f.entered)
	<-f.resume
	return f.workloadBackend.Remove(p)
}

func TestNamespaceChangesOrderConcurrentHandleWrites(t *testing.T) {
	for _, removing := range []bool{false, true} {
		t.Run(fmt.Sprintf("unlink=%t", removing), func(t *testing.T) {
			f := &blockingNamespaceBackend{entered: make(chan struct{}), resume: make(chan struct{})}
			f.nodes = []node.Node{
				{Path: "/owner/S/src", Kind: node.KindFile, Size: 3},
				{Path: "/owner/S/dst", Kind: node.KindFile, Size: 3},
			}
			m := New(f, DefaultOptions())
			fh := m.newHandleLocked("/owner/S/dst", node.KindFile)
			m.files[fh].loaded = true
			m.files[fh].size = 3
			done := make(chan int, 1)
			go func() {
				if removing {
					done <- m.Unlink("/owner/S/dst")
				} else {
					done <- m.Rename("/owner/S/src", "/owner/S/dst")
				}
			}()
			<-f.entered
			wrote := make(chan int, 1)
			go func() { wrote <- m.Write("/owner/S/dst", []byte("new"), 0, fh) }()
			select {
			case n := <-wrote:
				close(f.resume)
				<-done
				t.Fatalf("write crossed namespace operation: %d", n)
			case <-time.After(20 * time.Millisecond):
			}
			close(f.resume)
			if c := <-done; c != 0 {
				t.Fatal(c)
			}
			n := <-wrote
			if removing && n >= 0 || !removing && n != 3 {
				t.Fatalf("unexpected write result: %d", n)
			}
			if !removing {
				if c := m.Flush("/owner/S/dst", fh); c != 0 || string(f.body) != "new" {
					t.Fatalf("post-rename write lost: code=%d body=%q", c, f.body)
				}
			}
		})
	}
}

func TestPrefetchStopsAtKnownEOF(t *testing.T) {
	f := &workloadBackend{fileSize: 600 << 10}
	m := New(f, DefaultOptions())
	fh := m.newHandleLocked("/owner/S/f", node.KindFile)
	m.files[fh].size = f.fileSize
	if n := m.Read("/owner/S/f", make([]byte, 512<<10), 0, fh); n != 512<<10 {
		t.Fatal(n)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		reads, empty := f.reads, f.emptyReads
		f.mu.Unlock()
		if reads >= 2 && len(m.prefetchTokens) == 0 {
			if empty != 0 || reads != 2 {
				t.Fatalf("reads=%d pastEOF=%d", reads, empty)
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("prefetch did not finish")
}

type delayedOriginal struct {
	boundaryBackend
	entered, resume chan struct{}
	once            sync.Once
}

func (f *delayedOriginal) Read(p string, off int64, n int) ([]byte, error) {
	if p == "/owner/S/slow" {
		f.once.Do(func() { close(f.entered) })
		<-f.resume
	}
	return f.boundaryBackend.Read(p, off, n)
}

func TestPartialWritesLoadIndependentFiles(t *testing.T) {
	for _, spool := range []bool{false, true} {
		t.Run(fmt.Sprintf("spool=%t", spool), func(t *testing.T) {
			f := &delayedOriginal{entered: make(chan struct{}), resume: make(chan struct{})}
			f.body = []byte("original")
			const slow = "/owner/S/slow"
			const fast = "/owner/S/fast"
			f.nodes = []node.Node{{Path: slow, Size: 8}, {Path: fast, Size: 8}}
			opts := DefaultOptions()
			opts.ReadConcurrency = 2
			if spool {
				opts.SpoolDir = t.TempDir()
				opts.WriteMemoryLimit = 1
			}
			m := New(f, opts)
			defer m.Close()
			write := func(path string) <-chan int {
				fh, c := m.Open(path, OReadWrite)
				if c != 0 {
					t.Fatal(c)
				}
				done := make(chan int, 1)
				go func() { done <- m.Write(path, []byte("X"), 2, fh) }()
				return done
			}
			defer func() {
				m.mu.Lock()
				defer m.mu.Unlock()
				for fh := range m.files {
					m.closeHandle(fh)
				}
			}()
			blocked := write(slow)
			defer func() {
				close(f.resume)
				if n := <-blocked; n != 1 {
					t.Error(n)
				}
			}()
			select {
			case <-f.entered:
			case <-time.After(3 * time.Second):
				t.Fatal("slow load did not start")
			}
			quick := write(fast)
			select {
			case n := <-quick:
				if n != 1 {
					t.Error(n)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("unrelated edit blocked on slow file")
			}
		})
	}
}
