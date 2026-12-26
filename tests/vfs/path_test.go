package vfs

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/node"
)

// relativeCaller mimics the real viewer adapter, which returns index paths
// without a leading slash. The core must normalise them before it caches them.
type relativeCaller struct{ *fakeCaller }

func (c relativeCaller) List(path string) ([]node.Node, error) {
	children, err := c.fakeCaller.List(path)
	for i := range children {
		children[i].Path = strings.TrimPrefix(children[i].Path, "/")
	}
	return children, err
}

func TestAListingIsNormalizedToFusePaths(t *testing.T) {
	f := newFakeCaller()
	f.addFile("/a.txt", 3)
	m := New(relativeCaller{f}, DefaultOptions())

	children, _, err := m.listDir("/")
	if err != nil {
		t.Fatalf("listDir(/): %v", err)
	}
	if len(children) != 1 || children[0].Path != "/a.txt" {
		t.Fatalf("listDir(/) = %+v, want one child at /a.txt", children)
	}
	if _, code := m.lookup("/a.txt"); code != 0 {
		t.Fatalf("lookup(/a.txt) = %d: the normalized child was not resolvable", code)
	}
}

// TestLookupReusesTheDirectoryListing pins the metadata cache: resolving two
// paths in one directory must transfer that directory once, not once per path.
// Before the cache every Getattr transferred the whole parent listing.
func TestLookupReusesTheDirectoryListing(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addFile("/a.txt", 4)
	f.addFile("/b.txt", 4)

	if _, code := m.lookup("/a.txt"); code != 0 {
		t.Fatalf("lookup(/a.txt) = %d", code)
	}
	afterFirst := f.countCalls("List /")
	if afterFirst == 0 {
		t.Fatal("the first lookup did not list the parent")
	}

	if _, code := m.lookup("/b.txt"); code != 0 {
		t.Fatalf("lookup(/b.txt) = %d", code)
	}
	for i := 0; i < 3; i++ {
		if _, code := m.lookup("/a.txt"); code != 0 {
			t.Fatalf("repeat lookup(/a.txt) = %d", code)
		}
	}
	if got := f.countCalls("List /"); got != afterFirst {
		t.Fatalf("repeated lookups made %d extra List calls, want 0", got-afterFirst)
	}
}

// TestACachedListingAnswersLookupsByName pins the constant-time half of the
// listing cache: after one fill, resolving a name must not scan the directory.
func TestACachedListingAnswersLookupsByName(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	for _, name := range []string{"/a.txt", "/b.txt", "/c.txt"} {
		f.addFile(name, 1)
	}

	if _, code := m.lookup("/b.txt"); code != 0 {
		t.Fatalf("lookup(/b.txt) = %d", code)
	}
	m.directories.mu.Lock()
	entry, ok := m.directories.entries["/"]
	m.directories.mu.Unlock()
	if !ok {
		t.Fatal("the listing was not cached")
	}
	if _, ok := entry.byName["b.txt"]; !ok {
		t.Fatal("the cached listing has no name index")
	}

	before := f.countCalls("List /")
	for i := 0; i < 10; i++ {
		if _, code := m.lookup("/c.txt"); code != 0 {
			t.Fatalf("repeat lookup(/c.txt) = %d", code)
		}
	}
	if got := f.countCalls("List /"); got != before {
		t.Fatalf("repeat lookups made %d List call(s), want 0", got-before)
	}
}

// TestAListingExpiresOnItsOwnClock pins the separate listing TTL. A change is
// delivered by an event and invalidates the entry immediately; the TTL is only
// the backstop for a lost event, so it must not follow the kernel's much shorter
// attribute timeout.
func TestAListingExpiresOnItsOwnClock(t *testing.T) {
	f := newFakeCaller()
	f.addDir("/")
	opts := DefaultOptions()
	opts.ListingTimeout = 20 * time.Millisecond
	m := New(f, opts)
	f.addFile("/a.txt", 1)

	if _, code := m.lookup("/a.txt"); code != 0 {
		t.Fatalf("lookup = %d", code)
	}
	before := f.countCalls("List /")
	if _, code := m.lookup("/a.txt"); code != 0 {
		t.Fatalf("cached lookup = %d", code)
	}
	if got := f.countCalls("List /"); got != before {
		t.Fatalf("a lookup inside the TTL made %d List call(s)", got-before)
	}
	time.Sleep(30 * time.Millisecond)
	if _, code := m.lookup("/a.txt"); code != 0 {
		t.Fatalf("lookup after expiry = %d", code)
	}
	if got := f.countCalls("List /"); got <= before {
		t.Fatal("the listing was not refreshed after its TTL")
	}
}

// blockingLister holds every List call until release is closed, and counts how
// many arrived.
type blockingLister struct {
	*fakeCaller
	started chan struct{}
	release chan struct{}
	once    sync.Once
	mu      sync.Mutex
	lists   int
}

func (b *blockingLister) List(path string) ([]node.Node, error) {
	b.mu.Lock()
	b.lists++
	b.mu.Unlock()
	b.once.Do(func() { close(b.started) })
	<-b.release
	return b.fakeCaller.List(path)
}

func (b *blockingLister) listCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lists
}

// TestConcurrentListingMissesShareOneTransfer pins the singleflight: two
// lookups that miss the same directory together must produce one List, not one
// each. Without it, Explorer's concurrent Readdirs and the kernel's readdirplus
// both transferred the whole directory.
func TestConcurrentListingMissesShareOneTransfer(t *testing.T) {
	f := newFakeCaller()
	f.addFile("/a.txt", 1)
	f.addFile("/b.txt", 1)
	b := &blockingLister{
		fakeCaller: f,
		started:    make(chan struct{}),
		release:    make(chan struct{}),
	}
	m := New(b, DefaultOptions())

	done := make(chan int, 2)
	go func() { _, code := m.lookup("/a.txt"); done <- code }()
	<-b.started
	go func() { _, code := m.lookup("/b.txt"); done <- code }()
	time.Sleep(20 * time.Millisecond)
	if got := b.listCount(); got != 1 {
		t.Fatalf("%d List calls while the first was in flight, want 1", got)
	}
	close(b.release)
	for i := 0; i < 2; i++ {
		if code := <-done; code != 0 {
			t.Fatalf("lookup = %d", code)
		}
	}
	if got := b.listCount(); got != 1 {
		t.Fatalf("%d List calls in total, want 1", got)
	}
}

// TestListingCacheIsInvalidatedByAPathChange pins the other half: a mutation
// must not leave a stale listing answering lookups for the rest of the TTL.
func TestListingCacheIsInvalidatedByAPathChange(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addFile("/a.txt", 4)

	if _, code := m.lookup("/a.txt"); code != 0 {
		t.Fatalf("lookup(/a.txt) = %d", code)
	}
	before := f.countCalls("List /")

	f.addFile("/b.txt", 4)
	m.directories.invalidateListings("/b.txt")

	if _, code := m.lookup("/b.txt"); code != 0 {
		t.Fatalf("lookup(/b.txt) after invalidation = %d", code)
	}
	if got := f.countCalls("List /"); got <= before {
		t.Fatalf("the invalidated parent was not listed again (List calls %d, want > %d)", got, before)
	}
}

// readdirNames collects the names Readdir reports for dir.
func readdirNames(t *testing.T, m *FS, dir string) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	code := m.Readdir(dir, func(name string, _ *Stat, _ int64) bool {
		names[name] = true
		return true
	}, 0, 0)
	if code != 0 {
		t.Fatalf("Readdir(%q) = %d", dir, code)
	}
	return names
}

// TestReaddirShowsAPendingCreate pins the local-create window: the owner's
// watcher has not pushed the new name yet, so the server's listing does not
// contain it. The directory listing must still agree with the create the
// caller just performed.
func TestReaddirShowsAPendingCreate(t *testing.T) {
	m := newTestMount(t)
	if _, code := m.Create("/new.txt", 0o644, OReadWrite); code != 0 {
		t.Fatalf("Create = %d", code)
	}
	if !readdirNames(t, m, "/")["new.txt"] {
		t.Fatal("Readdir does not show the file that was just created")
	}
}

// TestReaddirHidesATombstonedName pins the local-delete window: the cached
// listing still contains the name, and the server still will until the owner's
// event arrives. The tombstone must win in the listing, as it already does in
// lookup.
func TestReaddirHidesATombstonedName(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addFile("/a.txt", 4)

	// Populate the listing cache from the caller before deleting locally.
	if _, code := m.lookup("/a.txt"); code != 0 {
		t.Fatalf("lookup(/a.txt) = %d", code)
	}

	m.mu.Lock()
	m.events["/a.txt"] = node.Node{Path: "/a.txt", Kind: node.KindDeleted}
	m.mu.Unlock()

	if readdirNames(t, m, "/")["a.txt"] {
		t.Fatal("Readdir brought back a name with a local tombstone")
	}
}

func TestCleanRejectsEscape(t *testing.T) {
	for _, in := range []string{"/../etc/passwd", "/a/../../b", "..", "/.."} {
		if got, err := Clean(in); err == nil {
			t.Errorf("Clean(%q) = %q, want an error (it escapes the root)", in, got)
		}
	}
}

func TestCleanAccepts(t *testing.T) {
	cases := map[string]string{
		"/":          "/",
		"":           "/",
		"/a":         "/a",
		"/a/b.txt":   "/a/b.txt",
		"/a//b":      "/a/b",
		"/a/./b":     "/a/b",
		"/a/b/":      "/a/b",
		"/中文/文件.txt": "/中文/文件.txt",
	}
	for in, want := range cases {
		got, err := Clean(in)
		if err != nil {
			t.Errorf("Clean(%q) unexpected error: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSplitParent(t *testing.T) {
	parent, base, err := SplitParent("/a/b.txt")
	if err != nil || parent != "/a" || base != "b.txt" {
		t.Errorf("SplitParent(/a/b.txt) = %q, %q, %v", parent, base, err)
	}
	if _, _, err := SplitParent("/"); err == nil {
		t.Error("SplitParent(/) must fail: the root has no parent")
	}
}

func TestLookupRejectsSymlink(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addDir("/a")
	f.addSymlink("/a/link")
	f.addFile("/a/real.txt", 3)

	if _, code := m.lookup("/a/link"); code != -ELOOP {
		t.Errorf("lookup(symlink) = %d, want -ELOOP (%d)", code, -ELOOP)
	}
	if _, code := m.lookup("/a/real.txt"); code != 0 {
		t.Errorf("lookup(regular) = %d, want 0", code)
	}
}

func TestLookupMissingAndNotDir(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addFile("/a/real.txt", 3)

	if _, code := m.lookup("/a/nope"); code != -ENOENT {
		t.Errorf("lookup(missing) = %d, want -ENOENT", code)
	}
	if _, code := m.lookup("/a/real.txt/x"); code != -ENOTDIR {
		t.Errorf("lookup(under file) = %d, want -ENOTDIR", code)
	}
}

// A name this mount created but whose owning client has not pushed back yet is
// not in the index, but it is a real directory in the namespace Windows is
// already using. Windows revalidates the new path -- and every path beneath it
// -- immediately after Mkdir succeeds, before the client's watcher has had a
// chance to report the new node to the server. Answering ENOENT there makes the
// first child create in a freshly created directory fail with a path that looks
// missing, even though the caller just created it.
func TestLookupSeesAPendingDirectory(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addDir("/a")

	if code := m.Mkdir("/a/sub", 0o755); code != 0 {
		t.Fatalf("Mkdir(/a/sub) = %d, want 0", code)
	}

	if n, code := m.lookup("/a/sub"); code != 0 || n.Kind != node.KindDir {
		t.Errorf("lookup(pending directory) = %+v, %d; want a directory and 0", n, code)
	}
	// The pending name is a real directory, so a path beneath it is a path
	// beneath a directory -- the same walk the index would answer once the
	// owner's push arrived.
	if _, code := m.lookup("/a/sub/child.txt"); code != -ENOENT {
		t.Errorf("lookup(child of pending directory) = %d, want -ENOENT for the "+
			"missing child itself, not for its (existing) parent", code)
	}
	// A name that is genuinely absent under the pending directory is still
	// ENOENT, so the pending window does not invent entries.
	if _, code := m.lookup("/a/sub/deeper/nope.txt"); code != -ENOENT {
		t.Errorf("lookup(missing child of pending directory) = %d, want -ENOENT", code)
	}
}

// A name this mount created but whose owning client has not pushed back yet is
// a real directory, so listing it must not answer ENOTDIR. The listing is
// empty because the owner has not reported any children yet, but empty is a
// directory listing, and ENOTDIR is not.
func TestReaddirSeesAPendingDirectory(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addDir("/a")

	if code := m.Mkdir("/a/sub", 0o755); code != 0 {
		t.Fatalf("Mkdir(/a/sub) = %d, want 0", code)
	}

	var names []string
	if code := m.Readdir("/a/sub", func(name string, st *Stat, off int64) bool {
		names = append(names, name)
		return true
	}, 0, 0); code != 0 {
		t.Errorf("Readdir(pending directory) = %d, want 0", code)
	}
	if len(names) != 2 || names[0] != "." || names[1] != ".." {
		t.Errorf("Readdir(pending directory) = %v, want the two dot entries and "+
			"nothing else: the owner has not reported any children yet", names)
	}
}

// A file this mount created but whose owning client has not pushed back yet is
// a real file in the namespace Windows is already using. Windows revalidates
// the new path immediately after Create succeeds, before the client's watcher
// has reported it; answering ENOENT there makes the open appear not to exist
// even though Create succeeded a moment ago.
func TestOpenSeesAPendingFile(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addDir("/a")

	if fh, code := m.Create("/a/new.txt", 0o644, OReadWrite); code != 0 {
		t.Fatalf("Create(/a/new.txt) = %d, want 0", code)
	} else if fh == 0 {
		t.Fatal("Create returned a zero handle with a zero code")
	}

	if fh, code := m.Open("/a/new.txt", OReadOnly); code != 0 {
		t.Errorf("Open(pending file) = %d, want 0: the name this mount just "+
			"created is a real file until the owner's push arrives", code)
	} else if fh == 0 {
		t.Error("Open returned a zero handle with a zero code")
	}
	// The pending name is a real file, so a path beneath it is a path beneath a
	// file, and ENOTDIR is the answer -- the same as for a file the index knows
	// about.
	if _, code := m.Open("/a/new.txt/child", OReadOnly); code != -ENOTDIR {
		t.Errorf("Open(beneath a pending file) = %d, want -ENOTDIR", code)
	}
	// A name that is genuinely absent is still ENOENT, so the pending window
	// does not invent files.
	if _, code := m.Open("/a/still-missing.txt", OReadOnly); code != -ENOENT {
		t.Errorf("Open(missing file) = %d, want -ENOENT", code)
	}
}

// A file this mount created but whose owning client has not pushed back yet is
// a real file, so a stat must not answer ENOENT. Windows asks for attributes
// immediately after Create, and ENOENT there makes the whole open appear not to
// exist even though Create succeeded.
func TestGetattrSeesAPendingFile(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addDir("/a")

	if fh, code := m.Create("/a/new.txt", 0o644, OReadWrite); code != 0 {
		t.Fatalf("Create(/a/new.txt) = %d, want 0", code)
	} else if fh == 0 {
		t.Fatal("Create returned a zero handle with a zero code")
	}

	var st Stat
	if code := m.Getattr("/a/new.txt", &st, 0); code != 0 {
		t.Errorf("Getattr(pending file) = %d, want 0", code)
	}
	if st.Size != 0 || st.Mode&modeTypeMask != modeRegular {
		t.Errorf("Getattr(pending file) = %+v, want an empty regular file", st)
	}
}

// A file this mount created but whose owning client has not pushed back yet is
// a real file, so writing to it by path -- which cgofuse can deliver after a
// connection was replaced -- must not answer ENOENT.
func TestWriteThroughPathSeesAPendingFile(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addDir("/a")

	if fh, code := m.Create("/a/new.txt", 0o644, OReadWrite); code != 0 {
		t.Fatalf("Create(/a/new.txt) = %d, want 0", code)
	} else if fh == 0 {
		t.Fatal("Create returned a zero handle with a zero code")
	}

	// The write arrives with a handle the mount does not recognise -- which is
	// what cgofuse delivers after a connection was replaced, and the reason the
	// path fallback exists. The directory sentinel (noHandle) is deliberately
	// not that case: it has no path to resolve and is refused with EBADF by
	// TestWriteWithNoHandleForAPendingDirectoryIsRefused.
	if n := m.Write("/a/new.txt", []byte("hello"), 0, 9999); n != 5 {
		t.Errorf("Write(pending file, unknown handle) = %d, want 5", n)
	}
	if got := f.data["/a/new.txt"]; string(got) != "hello" {
		t.Errorf("the owner's copy is %q, want %q", got, "hello")
	}
}

// A file this mount created but whose owning client has not pushed back yet is
// a real file, so unlinking it must remove it -- and the name must stop being
// pending the moment the removal succeeds, or lookup would go on answering for
// a name that is gone until the client's watcher reported the removal.
func TestUnlinkClearsThePendingFile(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addDir("/a")

	if fh, code := m.Create("/a/new.txt", 0o644, OReadWrite); code != 0 {
		t.Fatalf("Create(/a/new.txt) = %d, want 0", code)
	} else if fh == 0 {
		t.Fatal("Create returned a zero handle with a zero code")
	}
	if code := m.Unlink("/a/new.txt"); code != 0 {
		t.Fatalf("Unlink(pending file) = %d, want 0", code)
	}
	if _, code := m.lookup("/a/new.txt"); code != -ENOENT {
		t.Errorf("lookup after Unlink = %d, want -ENOENT: the name this mount "+
			"created and then removed must not stay pending", code)
	}
}

// A directory this mount created but whose owning client has not pushed back
// yet is a real directory, so rmdir must remove it -- and the name must stop
// being pending the moment the removal succeeds.
func TestRmdirClearsThePendingDirectory(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addDir("/a")

	if code := m.Mkdir("/a/sub", 0o755); code != 0 {
		t.Fatalf("Mkdir(/a/sub) = %d, want 0", code)
	}
	if code := m.Rmdir("/a/sub"); code != 0 {
		t.Fatalf("Rmdir(pending directory) = %d, want 0", code)
	}
	if _, code := m.lookup("/a/sub"); code != -ENOENT {
		t.Errorf("lookup after Rmdir = %d, want -ENOENT: the name this mount "+
			"created and then removed must not stay pending", code)
	}
}

// A rename of a name this mount created must move the pending entry with it.
// Dropping it would put the very window the pending table exists for back in
// the wrong place: the destination is a real name until the owning client
// reports the move.
func TestRenameMovesThePendingEntry(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addDir("/a")
	f.addDir("/b")

	if fh, code := m.Create("/a/old.txt", 0o644, OReadWrite); code != 0 {
		t.Fatalf("Create(/a/old.txt) = %d, want 0", code)
	} else if fh == 0 {
		t.Fatal("Create returned a zero handle with a zero code")
	}
	if code := m.Rename("/a/old.txt", "/b/new.txt"); code != 0 {
		t.Fatalf("Rename(/a/old.txt -> /b/new.txt) = %d, want 0", code)
	}
	if _, code := m.lookup("/a/old.txt"); code != -ENOENT {
		t.Errorf("lookup(source after Rename) = %d, want -ENOENT", code)
	}
	if n, code := m.lookup("/b/new.txt"); code != 0 || n.Kind != node.KindFile {
		t.Errorf("lookup(destination after Rename) = %+v, %d; want a file and 0: "+
			"the pending entry has to move with the name", n, code)
	}
}

func TestLookupRoot(t *testing.T) {
	m := newTestMount(t)
	n, code := m.lookup("/")
	if code != 0 || n.Kind != node.KindDir {
		t.Errorf("lookup(/) = %+v, %d; want a directory and 0", n, code)
	}
	// The root's mode comes from the options, since it is synthesised and there
	// is no index entry to read one from.
	if n.Mode != m.opts.RootMode {
		t.Errorf("lookup(/) mode = %o, want the configured %o", n.Mode, m.opts.RootMode)
	}
}

// The walk descends one component at a time, so a deep path exercises every
// step of it. A deep path also exposes an asymmetry in the layer below that is
// worth pinning rather than assuming, because it is narrower than POSIX:
// ENOTDIR is reported when the immediate parent is a file, and ENOENT when a
// file sits further up the path. See TestFakeListMirrorsTheIndex for the
// measurement that establishes it and internal/index/index.go for why.
func TestLookupWalksEveryComponent(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addFile("/a/b/c/d.txt", 4)

	for _, p := range []string{"/a", "/a/b", "/a/b/c", "/a/b/c/d.txt"} {
		n, code := m.lookup(p)
		if code != 0 {
			t.Errorf("lookup(%q) = %d, want 0", p, code)
			continue
		}
		if n.Path != p {
			t.Errorf("lookup(%q) resolved to %q", p, n.Path)
		}
	}

	// Every prefix of an existing path must exist, and a name under a
	// directory that does not exist is ENOENT no matter how deep it is.
	for _, p := range []string{"/zzz", "/zzz/yyy", "/zzz/yyy/xxx"} {
		if _, code := m.lookup(p); code != -ENOENT {
			t.Errorf("lookup(%q) = %d, want -ENOENT", p, code)
		}
	}

	// One level under a file: the parent IS the file, so the parent cannot be
	// listed and ENOTDIR is the answer.
	if _, code := m.lookup("/a/b/c/d.txt/x"); code != -ENOTDIR {
		t.Errorf("lookup(file parent) = %d, want -ENOTDIR", code)
	}
	// Two levels under a file. The parent "/a/b/c/d.txt/x" does not exist as a
	// node, so the index answers "not found" and that is what comes back. It
	// is not ENOTDIR, and a test demanding ENOTDIR here would be demanding
	// behaviour the real stack cannot produce.
	if _, code := m.lookup("/a/b/c/d.txt/x/y"); code != -ENOENT {
		t.Errorf("lookup(two levels under a file) = %d, want -ENOENT: "+
			"the index does not walk ancestors, so only the immediate parent is diagnosed", code)
	}
}

// A name must match exactly. A child whose name ends with the segment's name
// must not answer for it, which is what a suffix comparison would have done.
func TestLookupMatchesWholeNames(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addFile("/ab", 1)

	if _, code := m.lookup("/b"); code != -ENOENT {
		t.Errorf("lookup(/b) = %d, want -ENOENT: /ab must not answer for /b", code)
	}
	if _, code := m.lookup("/ab"); code != 0 {
		t.Errorf("lookup(/ab) = %d, want 0", code)
	}
}

// A missing path under a directory that is itself missing is ENOENT, not
// ENOTDIR, even though both are failures of the same walk. Getting this wrong
// makes "mkdir -p /a/b" impossible, because the shell would report the wrong
// reason and stop.
func TestMissingParentIsENOENTNotENOTDIR(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addFile("/exists/file.txt", 1)

	if _, code := m.lookup("/missing/file.txt"); code != -ENOENT {
		t.Errorf("lookup(missing parent) = %d, want -ENOENT", code)
	}
}

// lookupParent is what every mutating operation uses, so it has to refuse the
// root, refuse a missing parent, and refuse a parent that is a file.
func TestLookupParent(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addFile("/a/real.txt", 3)

	t.Run("happy path", func(t *testing.T) {
		n, base, code := m.lookupParent("/a/new.txt")
		if code != 0 || base != "new.txt" || n.Path != "/a" {
			t.Errorf("lookupParent = %+v, %q, %d; want /a, new.txt, 0", n, base, code)
		}
	})

	t.Run("root has no parent", func(t *testing.T) {
		if _, _, code := m.lookupParent("/"); code != -EINVAL {
			t.Errorf("lookupParent(/) = %d, want -EINVAL", code)
		}
	})

	t.Run("missing parent", func(t *testing.T) {
		if _, _, code := m.lookupParent("/nope/new.txt"); code != -ENOENT {
			t.Errorf("lookupParent(missing parent) = %d, want -ENOENT", code)
		}
	})

	t.Run("parent is a file", func(t *testing.T) {
		if _, _, code := m.lookupParent("/a/real.txt/new.txt"); code != -ENOTDIR {
			t.Errorf("lookupParent(file parent) = %d, want -ENOTDIR", code)
		}
	})

	t.Run("escaping path", func(t *testing.T) {
		if _, _, code := m.lookupParent("/a/../../etc/passwd"); code != -EINVAL {
			t.Errorf("lookupParent(escaping) = %d, want -EINVAL", code)
		}
	})
}

func TestCleanRejectsRelative(t *testing.T) {
	if _, err := Clean("a/b"); err == nil {
		t.Error("Clean accepted a relative path; FUSE paths are absolute")
	}
}

func TestSplitParentNonRoot(t *testing.T) {
	cases := []struct{ in, parent, base string }{
		{"/a", "/", "a"},
		{"/a/b", "/a", "b"},
		{"/a/b/c", "/a/b", "c"},
		{"/中文/文件", "/中文", "文件"},
	}
	for _, c := range cases {
		parent, base, err := SplitParent(c.in)
		if err != nil || parent != c.parent || base != c.base {
			t.Errorf("SplitParent(%q) = %q, %q, %v; want %q, %q", c.in, parent, base, err, c.parent, c.base)
		}
	}
}

// An event patches the cached parent listing instead of throwing it away. A
// large directory must not cost a whole List transfer because one file in it
// changed.
func TestAnEventPatchesTheCachedParentListing(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addFile("/d/a.txt", 1)
	f.addFile("/d/b.txt", 1)
	f.addFile("/d/c.txt", 1)

	for _, p := range []string{"/d/a.txt", "/d/b.txt", "/d/c.txt"} {
		if _, code := m.lookup(p); code != 0 {
			t.Fatalf("lookup(%s) = %d", p, code)
		}
	}
	before := f.countCalls("List /d")

	m.applyEvent(Batch{Nodes: []node.Node{{Path: "d/a.txt", Kind: node.KindFile, Size: 9}}})
	n, code := m.lookup("/d/a.txt")
	if code != 0 || n.Size != 9 {
		t.Fatalf("lookup after the update = %+v, %d; want size 9", n, code)
	}
	if got := f.countCalls("List /d"); got != before {
		t.Errorf("the update refetched the directory: %d Lists, want %d", got, before)
	}

	m.applyEvent(Batch{Nodes: []node.Node{{Path: "d/b.txt", Kind: node.KindDeleted}}})
	if _, code := m.lookup("/d/b.txt"); code != -ENOENT {
		t.Errorf("lookup of the deleted path = %d, want -ENOENT", code)
	}
	if _, code := m.lookup("/d/c.txt"); code != 0 {
		t.Errorf("an untouched sibling became missing: %d", code)
	}
	if got := f.countCalls("List /d"); got != before {
		t.Errorf("the deletion refetched the directory: %d Lists, want %d", got, before)
	}
}

// TestReaddirWarmsChildListings pins the lookahead: after a directory is
// listed, its subdirectories are filled in the background, so the next level of
// a walk is answered from the cache instead of paying another serial round trip.
func TestReaddirWarmsChildListings(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addFile("/d/a/one.txt", 1)
	f.addFile("/d/b/one.txt", 1)
	f.addFile("/d/c/one.txt", 1)

	if code := m.Readdir("/d", func(string, *Stat, int64) bool { return true }, 0, 0); code != 0 {
		t.Fatalf("Readdir(/d) = %d", code)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		done := true
		for _, dir := range []string{"/d/a", "/d/b", "/d/c"} {
			if f.countCalls("List "+dir) == 0 {
				done = false
			}
		}
		if done {
			break
		}
		time.Sleep(time.Millisecond)
	}
	for _, dir := range []string{"/d/a", "/d/b", "/d/c"} {
		if got := f.countCalls("List " + dir); got != 1 {
			t.Fatalf("prefetch listed %s %d times, want 1", dir, got)
		}
		if !m.directories.listingFresh(dir) {
			t.Errorf("%s was listed but its cache entry is not fresh", dir)
		}
	}

	before := f.countCalls("List /d/a")
	if _, code := m.lookup("/d/a/one.txt"); code != 0 {
		t.Fatalf("lookup in a prefetched directory = %d", code)
	}
	if got := f.countCalls("List /d/a"); got != before {
		t.Errorf("the prefetched directory was fetched again: %d Lists, want %d", got, before)
	}
}

// shareRelativeCaller mimics the server's listing spelling: a listing inside a
// client comes back share-relative ("share/docs/a.txt"), while the updates that
// patch the cache are aggregated ("win/share/docs/a.txt").
type shareRelativeCaller struct{ *fakeCaller }

func (c shareRelativeCaller) List(path string) ([]node.Node, error) {
	children, err := c.fakeCaller.List(path)
	if err != nil {
		return nil, err
	}
	for i := range children {
		children[i].Path = strings.TrimPrefix(children[i].Path, "/win/")
	}
	return children, nil
}

// TestAShareRelativeListingIsCachedUnderTheMountPath pins the path spelling of
// the listing cache. Cached children used to keep the server's share-relative
// spelling, while the events that patch the cache carry the aggregated form.
// applyListingEvents matches by full path, so the event could never find the
// entry: it appended a second one and the directory showed the file twice even
// though the owner had one. The base-name index does not save the listing from
// this, because Readdir emits children, not the name map.
func TestAShareRelativeListingIsCachedUnderTheMountPath(t *testing.T) {
	f := newFakeCaller()
	f.addDir("/")
	f.addFile("/win/share/docs/a.txt", 1)
	f.addFile("/win/share/docs/b.txt", 1)
	m := New(shareRelativeCaller{f}, DefaultOptions())

	children, _, err := m.listDir("/win/share/docs")
	if err != nil {
		t.Fatalf("listDir: %v", err)
	}
	want := map[string]bool{"/win/share/docs/a.txt": true, "/win/share/docs/b.txt": true}
	for _, c := range children {
		if !want[c.Path] {
			t.Fatalf("listDir child path = %q, want one of %v", c.Path, want)
		}
		delete(want, c.Path)
	}
	if len(want) != 0 {
		t.Fatalf("listDir is missing %v", want)
	}

	before := f.countCalls("List /win/share/docs")
	m.applyEvent(Batch{Nodes: []node.Node{{Path: "win/share/docs/a.txt", Kind: node.KindFile, Size: 9}}})
	if n, code := m.lookup("/win/share/docs/a.txt"); code != 0 || n.Size != 9 {
		t.Fatalf("lookup after the update = %+v, %d; want size 9", n, code)
	}

	m.directories.mu.Lock()
	e := m.directories.entries["/win/share/docs"]
	paths := make([]string, len(e.children))
	for i, c := range e.children {
		paths[i] = c.Path
	}
	m.directories.mu.Unlock()
	if len(paths) != 2 {
		t.Fatalf("cached children after one update = %v, want 2 entries", paths)
	}
	if got := f.countCalls("List /win/share/docs"); got != before {
		t.Errorf("the update refetched the directory: %d Lists, want %d", got, before)
	}
}

// An event path is applied to a cached listing by its parent. path.Dir cleans
// its argument, so a path carrying ".." would otherwise be attributed to a
// directory it never named — one owner's event reaching another owner's cache.
// The server refuses such paths, and the mount refuses them again on arrival.
func TestEventsCannotPatchAListingThroughDotDot(t *testing.T) {
	f := newFakeCaller()
	f.addDir("/")
	f.addDir("/victim")
	f.addFile("/victim/real.txt", 5)
	m := New(f, DefaultOptions())

	if _, _, err := m.listDir("/victim"); err != nil {
		t.Fatalf("listDir(/victim): %v", err)
	}

	m.applyEvent(Batch{Seq: 1, Nodes: []node.Node{{
		Path: "evil/../victim/fake.txt", Kind: node.KindFile, Size: 99,
	}}})

	m.directories.mu.Lock()
	e, ok := m.directories.entries["/victim"]
	m.directories.mu.Unlock()
	if !ok {
		t.Fatal("/victim is no longer cached; the malformed event must not have invalidated it")
	}
	if _, injected := e.byName["fake.txt"]; injected {
		t.Fatal("an event for evil/../victim/fake.txt was attributed to /victim")
	}
	if len(e.children) != 1 || e.children[0].Path != "/victim/real.txt" {
		t.Fatalf("cached children = %+v, want only /victim/real.txt", e.children)
	}

	// The filter is about shape, not about refusing events: a clean path from
	// the same owner still patches its entry in place.
	m.applyEvent(Batch{Seq: 2, Nodes: []node.Node{{
		Path: "victim/real.txt", Kind: node.KindFile, Size: 7,
	}}})
	m.directories.mu.Lock()
	e = m.directories.entries["/victim"]
	m.directories.mu.Unlock()
	if got := e.byName["real.txt"].Size; got != 7 {
		t.Fatalf("real.txt size = %d, want 7 after a clean event", got)
	}

	// A tombstone on the mount root would wipe the event table. No owner's
	// change names it, so it is dropped too.
	m.applyEvent(Batch{Seq: 3, Nodes: []node.Node{{Path: "", Kind: node.KindDeleted}}})
	if _, ok := m.eventFor("/victim/real.txt"); !ok {
		t.Fatal("a root tombstone wiped the event table; it must be ignored")
	}
}

func TestPendingDirectoryCanBeListedBeforeIndexUpdate(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addDir("/a")
	if code := m.Mkdir("/a/sub", 0o755); code != 0 {
		t.Fatalf("Mkdir = %d", code)
	}
	f.listErrPath = "/a/sub"
	f.listErr = errNotFound
	if names := readdirNames(t, m, "/a/sub"); len(names) != 2 {
		t.Fatalf("new directory entries = %v", names)
	}
	fh, code := m.Create("/a/sub/nested.txt", 0o644, OReadWrite)
	if code != 0 {
		t.Fatalf("Create in new directory = %d", code)
	}
	if code := m.Release("/a/sub/nested.txt", fh); code != 0 {
		t.Fatalf("Release = %d", code)
	}
}

func TestPendingDirectoryPreservesListingFailure(t *testing.T) {
	m := newTestMount(t)
	f := fakeOf(t, m)
	f.addDir("/a")
	if code := m.Mkdir("/a/sub", 0o755); code != 0 {
		t.Fatalf("Mkdir = %d", code)
	}
	f.listErrPath = "/a/sub"
	f.listErr = errPermission
	if code := m.Readdir("/a/sub", func(string, *Stat, int64) bool { return true }, 0, 0); code != -EACCES {
		t.Fatalf("Readdir = %d, want -EACCES", code)
	}
}
