package mount

import (
	"errors"
	"github.com/ispengya/peerfold/internal/node"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeCaller struct {
	mu    sync.Mutex
	nodes map[string]node.Node
	data  map[string][]byte
	calls []string

	// listErr, when set, is returned by List for listErrPath only (or for every
	// path when listErrPath is empty). It exists so a test can prove the mount
	// maps a failing caller rather than reading the nil children as an empty
	// directory -- the two are indistinguishable at the call site unless the
	// error is checked.
	//
	// The path restriction is not a convenience. lookup() reaches the caller to
	// resolve a path, so an error injected for every path is raised inside
	// lookup() and the operation returns before the code under test runs. A test
	// written that way passes whether or not the operation maps the error at all,
	// which is a test that cannot fail.
	listErr     error
	listErrPath string

	// readErrAt makes every read of a chunk starting at that offset fail with
	// errInjectedRead.
	//
	// It is a sentinel rather than an injectable error because the fake cannot
	// tell a chunk read from the resolution calls the mount makes first: with one
	// error value assigned to every offset, the mount fails while resolving the
	// path and never reaches the read under test. A test written that way passes
	// whether or not the read path maps anything, which is a test that cannot
	// fail. Tests for the failure *mapping* use listErr, which fails resolution;
	// this exists for tests of the partial-read behaviour.
	readErrAt int64

	// readErrFirst makes the next read of any offset fail, once. It is the
	// trigger for the "the very first chunk failed" case, which readErrAt cannot
	// express because offset 0 is reserved: the mount resolves a path before it
	// reads, so a failure at offset 0 would land in resolution.
	readErrFirst bool
	// readDelay slows every ranged read down, so a test can hold several reads
	// of one chunk in the window before the first fill completes.
	readDelay time.Duration

	// putErr, when set, makes every Put fail after being recorded. A failed
	// upload must leave the handle dirty, and the only way to tell a flush that
	// failed from one that never ran is to record the attempt and then fail.
	putErr error
	// puts records the body of every successful Put, so a test can assert how
	// many whole-file uploads a sequence caused and what each carried.
	puts [][]byte
	// putDurability records the durability flag of every Put attempt, in order.
	putDurability []bool

	// onPut, when set, runs inside Put after the body has been read and before
	// the content is stored. It is the hook a test uses to land a write while an
	// upload is in flight, which is the window the version tracking exists for.
	// It must not take the fake's own lock: Put is called with it released.
	onPut func()

	// watchCh is created on first use by Watch, so a test can hold the channel
	// before the core starts watching and drive it afterwards.
	watchCh chan Batch
}

func newFakeCaller() *fakeCaller {
	return &fakeCaller{nodes: map[string]node.Node{}, data: map[string][]byte{}}
}
func (f *fakeCaller) ensureParents(p string) {
	for {
		parent, _, err := SplitParent(p)
		if err != nil {
			return
		}
		if _, ok := f.nodes[parent]; ok {
			return
		}
		f.nodes[parent] = node.Node{Path: parent, Kind: node.KindDir, Mode: 0o755}
		p = parent
	}
}
func (f *fakeCaller) addDir(p string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureParents(p)
	f.nodes[p] = node.Node{Path: p, Kind: node.KindDir, Mode: 0o755}
}
func (f *fakeCaller) addFile(p string, size int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureParents(p)
	f.nodes[p] = node.Node{Path: p, Kind: node.KindFile, Size: int64(size), Mode: 0o644}
}
func (f *fakeCaller) readErrSentinel(off int64) error {
	if f.readErrFirst {
		f.readErrFirst = false
		return errInjectedRead
	}
	if f.readErrAt == 0 || f.readErrAt != off {
		return nil
	}
	return errInjectedRead
}
func (f *fakeCaller) setFirstReadFailure() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readErrFirst = true
}
func (f *fakeCaller) setContent(p string, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.data[p] = append([]byte(nil), body...)
	if n, ok := f.nodes[p]; ok {
		n.Size = int64(len(body))
		f.nodes[p] = n
	}
}
func (f *fakeCaller) List(path string) ([]node.Node, error) {
	f.mu.Lock()
	f.calls = append(f.calls, "List "+path)
	defer f.mu.Unlock()
	// An injected failure is checked before the shape checks below, so a test can
	// prove the mount maps a caller error rather than discarding it. It is
	// restricted to one path so that resolving the path being operated on does
	// not itself fail: an error on every path is raised inside lookup(), and the
	// operation returns before the code under test runs.
	if f.listErr != nil && (f.listErrPath == "" || f.listErrPath == path) {
		return nil, f.listErr
	}
	// The answer here mirrors index.Children, and it has to: lookup() derives
	// its whole ENOENT-versus-ENOTDIR distinction from this call's error, so a
	// fake that answered differently would hide a real bug or, worse, make a
	// test demand behaviour the real stack cannot produce.
	//
	// The semantics are narrower than POSIX and were measured, not assumed:
	// Children reports ErrNotDir only when the queried path is itself a file,
	// and ErrNotFound otherwise. In particular "Documents/a.txt/x" is
	// ErrNotFound even though a.txt is a file, because the index answers "is
	// there a node at this path, and is that node a directory" and does not
	// walk the path's ancestors. That is the frozen v1 core's behaviour
	// (internal/index/index.go) and a mount cannot change it, so a deep
	// "file in the middle of the path" reports ENOENT rather than ENOTDIR. The
	// cases are pinned in TestFakeListMirrorsTheIndex below.
	if path == "/" {
		return f.childrenLocked("/"), nil
	}
	n, exists := f.nodes[path]
	if !exists {
		return nil, errNotFound
	}
	if n.Kind != node.KindDir {
		return nil, errNotDir
	}
	return f.childrenLocked(path), nil
}
func (f *fakeCaller) childrenLocked(dir string) []node.Node {
	var out []node.Node
	for _, n := range f.nodes {
		parent, _, err := SplitParent(n.Path)
		if err != nil {
			continue
		}
		if parent == dir {
			out = append(out, n)
		}
	}
	return out
}
func (f *fakeCaller) Read(path string, off int64, n int) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, "Read "+path)
	// The injected failure is checked under the same lock as the call log, so a
	// test that sets it cannot race the read that observes it. It is not cleared
	// on use: the same chunk fails every time, which is what a broken link does.
	failWith := f.readErrSentinel(off)
	delay := f.readDelay
	f.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	if failWith != nil {
		return nil, failWith
	}
	if _, ok := f.nodes[path]; !ok {
		return nil, errNotFound
	}
	if off < 0 {
		// The wire treats a negative offset as zero; the mount never asks for one.
		off = 0
	}
	body := f.data[path]
	if off >= int64(len(body)) {
		// Matches viewer.Viewer: a read at or past the end is empty, not an
		// error.
		return nil, nil
	}
	rest := body[off:]
	if n >= 0 && n < len(rest) {
		rest = rest[:n]
	}
	return append([]byte(nil), rest...), nil
}
func (f *fakeCaller) Put(path string, r io.Reader, durable bool) error {
	body, err := io.ReadAll(r)
	if err != nil {
		return err
	}

	f.mu.Lock()
	f.calls = append(f.calls, "Put "+path)
	f.putDurability = append(f.putDurability, durable)
	// The failure is captured and the lock released before the hook runs: a test
	// that lands a write from inside the hook has to be able to take the mount's
	// lock, and holding this one across the hook would deadlock against it.
	failWith := f.putErr
	hook := f.onPut
	f.mu.Unlock()

	if hook != nil {
		hook()
	}

	if failWith != nil {
		return failWith
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.data[path] = body
	f.nodes[path] = node.Node{Path: path, Kind: node.KindFile, Size: int64(len(body)), Mode: 0o644}
	f.puts = append(f.puts, append([]byte(nil), body...))
	return nil
}
func (f *fakeCaller) Mkdir(path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "Mkdir "+path)
	if _, ok := f.nodes[path]; ok {
		// The owner refuses this, so the fake has to as well: a fake that
		// allowed it would let a test assert a success the real thing cannot
		// produce.
		return errNotEmpty
	}
	f.nodes[path] = node.Node{Path: path, Kind: node.KindDir, Mode: 0o755}
	return nil
}
func (f *fakeCaller) Remove(path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "Remove "+path)
	if _, ok := f.nodes[path]; !ok {
		return errNotFound
	}
	// A directory with children is refused, as the owner refuses it. The
	// children are matched by parent so that removing a directory does not
	// leave orphans in the map, which would make a later list show files whose
	// directory is gone.
	for _, n := range f.nodes {
		if parent, _, err := SplitParent(n.Path); err == nil && parent == path {
			return errNotEmpty
		}
	}
	delete(f.nodes, path)
	delete(f.data, path)
	return nil
}
func (f *fakeCaller) Rename(oldPath, newPath string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "Rename "+oldPath+" "+newPath)
	if _, ok := f.nodes[oldPath]; !ok {
		return errNotFound
	}
	// An existing target is replaced, not refused. This mirrors os.Rename, which
	// the client uses: a rename onto an existing name overwrites it, and that is
	// the whole point of the editor pattern the mount is built around -- a
	// temporary file is renamed over the original. A fake that refused it would
	// make the mount's most important rename case untestable, and would have the
	// fake disagreeing with the thing it stands in for.
	delete(f.nodes, newPath)
	delete(f.data, newPath)
	if n, ok := f.nodes[oldPath]; ok {
		delete(f.nodes, oldPath)
		n.Path = newPath
		f.nodes[newPath] = n
	}
	if b, ok := f.data[oldPath]; ok {
		delete(f.data, oldPath)
		f.data[newPath] = b
	}
	return nil
}
func (f *fakeCaller) Watch() <-chan Batch {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.watchCh == nil {
		f.watchCh = make(chan Batch, 16)
	}
	return f.watchCh
}
func (f *fakeCaller) watchForTest() chan Batch {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.watchCh == nil {
		f.watchCh = make(chan Batch, 16)
	}
	return f.watchCh
}
func (f *fakeCaller) callsWithPrefix(prefix string) bool {
	for _, c := range f.callLog() {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}
func (f *fakeCaller) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

var (
	errNotFound     = errors.New("enoent: not found")
	errNotDir       = errors.New("enotdir: not a directory")
	errNotEmpty     = errors.New("enotempty: directory is not empty")
	errInjectedRead = errors.New("injected read failure")
	adapterFakes    sync.Map
)

func newTestMount(t *testing.T) *Mount {
	t.Helper()
	f := newFakeCaller()
	f.addDir("/")
	m := New(f, DefaultOptions())
	adapterFakes.Store(m, f)
	t.Cleanup(func() { m.StopWatch(); adapterFakes.Delete(m) })
	return m
}
func fakeOf(t *testing.T, m *Mount) *fakeCaller {
	t.Helper()
	f, ok := adapterFakes.Load(m)
	if !ok {
		t.Fatal("mount has no adapter fixture")
	}
	return f.(*fakeCaller)
}
func waitFor(t *testing.T, d time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !cond() {
		t.Fatal(msg)
	}
}
