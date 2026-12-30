package vfs

import (
	"errors"
	"log"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/ispengya/peerfold/internal/index"
	"github.com/ispengya/peerfold/internal/node"
)

// listDir returns dir's children, reusing a recent listing.
//
// lookup() resolves paths by listing the parent. Without this cache every
// Getattr and Open was a whole-directory transfer over the wire, so a directory
// the kernel walked entry by entry produced one listing per entry. The cached
// copy is returned, never the one held under the lock, because Readdir sorts
// the slice it is given and two readers must not share one backing array.
//
// A miss is also collapsed: two concurrent Readdirs of the same directory wait
// for one wire answer rather than sending two. The waiter reports cached=true
// because it did not pay a round trip of its own.
func (m *FS) listDir(dir string) (children []node.Node, cached bool, err error) {
	return m.listDirLogged(dir, true)
}

// listDirLogged is listDir with the logging made optional.
//
// Prefetch fills run through here with logging off. They are speculative: a
// line per warmed subdirectory would turn one Readdir into a burst of "list"
// entries, and a failure nobody asked for is not worth a log line either. The
// cache mechanics are identical, including singleflight, so a real lookup that
// arrives while a prefetch is in flight waits for the same answer.
var errListingChanged = errors.New("directory changed during listing")

func (m *FS) listDirLogged(dir string, logAccess bool) (children []node.Node, cached bool, err error) {
	if err := m.ensureMetadata(); err != nil {
		return nil, false, err
	}
	if ix := m.replica(); ix != nil {
		nodes, err := ix.Children("tree", strings.TrimPrefix(dir, "/"))
		if errors.Is(err, index.ErrNotFound) {
			if pending, ok := m.pendingNode(dir); ok && pending.Kind == node.KindDir {
				return nil, true, nil
			}
			return nil, true, errNotFound
		}
		if errors.Is(err, index.ErrNotDir) {
			return nil, true, errNotDir
		}
		for i := range nodes {
			nodes[i].Path = fusePath(nodes[i].Path)
		}
		return nodes, true, err
	}
	for attempt := 0; attempt < 4; attempt++ {
		children, cached, err = m.loadListing(dir, logAccess)
		if !errors.Is(err, errListingChanged) {
			return
		}
	}
	return nil, false, errListingChanged
}
func (m *FS) loadListing(dir string, logAccess bool) (children []node.Node, cached bool, err error) {
	ttl := m.directories.listingTTL()

	m.directories.mu.Lock()
	if e, ok := m.directories.entries[dir]; ok && time.Since(e.fetched) < ttl {
		children = append([]node.Node(nil), e.children...)
		m.directories.mu.Unlock()
		return children, true, nil
	}
	if call, ok := m.directories.inflight[dir]; ok {
		m.directories.mu.Unlock()
		<-call.done
		if call.err != nil {
			return nil, false, call.err
		}
		return append([]node.Node(nil), call.children...), true, nil
	}
	call := &listingCall{done: make(chan struct{})}
	if m.directories.inflight == nil {
		m.directories.inflight = map[string]*listingCall{}
	}
	m.directories.inflight[dir] = call
	revision := m.directories.revision
	m.directories.mu.Unlock()

	started := time.Now()
	fetched, err := m.listRemote(dir)
	// The owner acknowledges Mkdir before its watcher updates the index.
	// Only locally created directories may bridge that missing-index window.
	if err != nil && errnoFor(err) == -ENOENT {
		if pending, ok := m.pendingNode(dir); ok && pending.Kind == node.KindDir {
			fetched, err = nil, nil
		}
	}
	took := time.Since(started)
	if err == nil {
		// Rebuild each child's path from the directory being listed and the
		// entry's own name. The wire's spelling is not the mount's: a listing
		// inside a client comes back share-relative ("share/docs/a.txt"), while
		// the index updates that patch this cache are aggregated
		// ("win/share/docs/a.txt"), and everything here keys on FUSE paths
		// ("/win/share/docs/a.txt"). Taking the base name and joining it to the
		// directory we asked about makes all three agree, no matter how the
		// caller spells its paths.
		//
		// This is not cosmetic. applyListingEvents matches a cached child by
		// full path; a cached "/share/docs/a.txt" never matched an event for
		// "/win/share/docs/a.txt", so the event was appended as a second entry
		// and the directory showed the file twice.
		byName := make(map[string]node.Node, len(fetched))
		for i := range fetched {
			name := path.Base(fusePath(fetched[i].Path))
			fetched[i].Path = path.Join(dir, name)
			byName[name] = fetched[i]
		}
		fetchedCopy := append([]node.Node(nil), fetched...)
		call.children = fetchedCopy

		m.directories.mu.Lock()
		if revision != m.directories.revision {
			call.err = errListingChanged
			delete(m.directories.inflight, dir)
			close(call.done)
			m.directories.mu.Unlock()
			return nil, false, errListingChanged
		}
		if m.directories.entries == nil {
			m.directories.entries = map[string]dirCacheEntry{}
		}
		if len(m.directories.entries) >= maxDirCacheEntries {
			// Evict the oldest entry. This runs only when the cache is full, so the
			// scan is off the hot path; it keeps the bound without an LRU list.
			var oldest string
			var oldestAt time.Time
			for p, e := range m.directories.entries {
				if oldest == "" || e.fetched.Before(oldestAt) {
					oldest, oldestAt = p, e.fetched
				}
			}
			delete(m.directories.entries, oldest)
		}
		m.directories.entries[dir] = dirCacheEntry{
			children: fetchedCopy,
			byName:   byName,
			fetched:  time.Now(),
		}
		m.directories.mu.Unlock()
		if logAccess {
			// A listing is the latency-dominated round trip the read unit
			// adaptation is supposed to follow. Prefetch fills skip this: they
			// are speculative and would skew the average with work the caller
			// never waited for.
			m.noteRTT(took)
			log.Printf("mount: list %s entries=%d took=%s cached=false", dir, len(fetched), took)
		}
	} else {
		call.err = err
		if logAccess {
			log.Printf("mount: list %s took=%s failed: %v", dir, took, err)
		}
	}

	m.directories.mu.Lock()
	delete(m.directories.inflight, dir)
	close(call.done)
	m.directories.mu.Unlock()

	if err != nil {
		return nil, false, err
	}
	return append([]node.Node(nil), fetched...), false, nil
}

// lookupChild resolves one name inside a directory using the cached listing's
// name map.
//
// The first lookup after a miss pays the listing fill and then scans the copy
// it was given; every later lookup is a map hit. This is what keeps a directory
// of thousands of entries from being scanned once per entry.
func (m *FS) lookupChild(dir, name string) (node.Node, bool, error) {
	m.directories.mu.Lock()
	if e, ok := m.directories.entries[dir]; ok && time.Since(e.fetched) < m.directories.listingTTL() {
		n, found := e.byName[name]
		m.directories.mu.Unlock()
		return n, found, nil
	}
	m.directories.mu.Unlock()

	children, _, err := m.listDir(dir)
	if err != nil {
		return node.Node{}, false, err
	}
	for _, c := range children {
		if path.Base(c.Path) == name {
			return c, true, nil
		}
	}
	return node.Node{}, false, nil
}

// prefetchListingChildren warms the listings of the subdirectories a Readdir
// just returned.
//
// A walk of a deep tree is otherwise one serial round trip per level: list the
// directory, then list each child only when the walker gets there. Fetching the
// next level while the caller is still consuming this one folds that staircase
// into roughly one round trip per level of lookahead.
//
// The work is bounded twice. At most ListingPrefetch children are warmed per
// Readdir, at most one batch runs at a time (listingPrefetchBatches), and at
// most two fills are on the wire at once (listingPrefetchTokens). A Readdir
// that finds a batch already running skips its own: that batch is warming the
// same next level, and queueing a second would only put speculative work behind
// speculative work.
func (m *FS) prefetchListingChildren(children []node.Node) {
	if m.replica() != nil {
		return
	}
	limit := m.opts.ListingPrefetch
	if limit <= 0 || m.offline() {
		return
	}
	todo := make([]string, 0, limit)
	for _, c := range children {
		if c.Kind != node.KindDir || m.directories.listingFresh(c.Path) {
			continue
		}
		todo = append(todo, c.Path)
		if len(todo) >= limit {
			break
		}
	}
	if len(todo) == 0 {
		return
	}
	select {
	case m.directories.prefetchBatches <- struct{}{}:
	default:
		return
	}
	go func() {
		defer func() { <-m.directories.prefetchBatches }()
		var wg sync.WaitGroup
		for _, dir := range todo {
			m.directories.prefetchTokens <- struct{}{}
			wg.Add(1)
			go func(dir string) {
				defer wg.Done()
				defer func() { <-m.directories.prefetchTokens }()
				if m.offline() {
					return
				}
				// A fill already on the wire is shared rather than duplicated (the
				// singleflight in listDirLogged), and one already cached is a no-op.
				m.listDirLogged(dir, false)
			}(dir)
		}
		wg.Wait()
	}()
}

// fusePath puts a path returned by the caller into the FUSE form this package
// uses everywhere else.
//
// The viewer speaks index paths: no leading slash, and a client name as the
// first component. The core speaks FUSE paths: absolute, and with "/" as the
// root. Treating one as the other is silent rather than loud -- an event for
// "win/x" simply never matches a lookup for "/win/x" -- so the conversion is
// done at the one place results enter the core rather than trusted to the
// adapter.
func fusePath(p string) string {
	if p == "" {
		return "/"
	}
	if strings.HasPrefix(p, "/") {
		return p
	}
	return "/" + p
}

// cleanEventPath reports whether p is a well-formed absolute FUSE path for an
// event: rooted, not the mount root itself, and already clean.
//
// The server rejects malformed paths before broadcasting, and this is the
// consumer's half of that contract. It matters because path.Dir cleans its
// argument: an event path carrying "../" or a doubled separator would otherwise
// be attributed, after cleaning, to a parent it never named — which is how one
// owner's event could land in another owner's cached directory. An event that
// names the root is refused too: no owner's change is a change to the mount's
// own root, and a tombstone there would wipe the event table.
func cleanEventPath(p string) bool {
	return p != "" && p != "/" && strings.HasPrefix(p, "/") && path.Clean(p) == p
}

// isRootChild reports whether p names a client at the mount root.
//
// With the leading slash now present, a plain Contains(p, "/") would be true for
// every absolute path. The question is whether there is a second component.
func isRootChild(p string) bool {
	p = strings.TrimPrefix(p, "/")
	return p != "" && !strings.Contains(p, "/")
}

// A tombstone or non-directory ancestor shadows stale descendants. All
// callers have already checked the path with Clean or cleanEventPath.
func (m *FS) deletedAncestorLocked(p string) bool {
	if len(m.events) == 0 {
		return false
	}
	for len(p) > 1 {
		p = p[:max(strings.LastIndexByte(p, '/'), 1)]
		if ev, ok := m.events[p]; ok && ev.Kind != node.KindDir {
			return true
		}
	}
	return false
}

// Clean normalises a FUSE path and refuses anything that would escape the
// mount root. FUSE hands us absolute slash-separated paths; the caller of this
// function is the last place that can notice a traversal attempt, because
// every layer below treats the path as opaque.
//
// The empty path means the root, because FUSE's own getattr on the mount point
// arrives as the empty string in some versions and as "/" in others, and
// treating one of those as an error would break every mount that used it.
func Clean(p string) (string, error) {
	if p == "" {
		return "/", nil
	}
	if !strings.HasPrefix(p, "/") {
		return "", errStr("mount: path must be absolute: " + p)
	}
	if !strings.Contains(p, "..") {
		return path.Clean(p), nil
	}
	cleaned := path.Clean(p)
	// path.Clean("/../etc") == "/etc", which already refuses to climb past the
	// root, but it does so silently. Reject the attempt instead of quietly
	// serving a different path: a caller that asked for ".." is either buggy
	// or hostile, and neither should be answered with a plausible-looking file.
	for seg := range strings.SplitSeq(p, "/") {
		if seg == ".." {
			return "", errStr("mount: path escapes the root: " + p)
		}
	}
	return cleaned, nil
}

// SplitParent returns the parent directory and the base name. The root has no
// parent and yields errRoot.
//
// The two ends are returned together rather than derived twice at each call
// site, because a base name computed from a different string than the parent is
// the classic way a path check gets bypassed.
func SplitParent(p string) (parent, base string, err error) {
	if p == "/" || p == "" {
		return "", "", errRoot
	}
	parent = path.Dir(p)
	base = path.Base(p)
	if parent == "" {
		parent = "/"
	}
	return parent, base, nil
}

// lookup resolves a path to the index entry for it. It returns (node, 0) on
// success and (zero, -errno) on failure, so callers can return the code
// straight to cgofuse.
//
// Two different failures look identical when a name is absent from its parent:
// the name may simply not exist (ENOENT), or the parent may be a file rather
// than a directory (ENOTDIR). Callers branch on which one it is — a shell
// reports them differently, and so does every program that creates a file and
// then asks why it failed — so the two are told apart deliberately.
//
// Telling them apart costs one List of the parent, and the distinction comes
// entirely from that call's error, so it is worth stating what that error
// actually means rather than assuming. index.Children, measured, reports
// ErrNotDir only when the node at the queried path is itself a file, and
// ErrNotFound in every other case. It never returns an empty list for a path
// with no node, and — this is the part that is narrower than POSIX — it does
// not walk the path's ancestors: Children("a/file.txt/x") is ErrNotFound even
// though file.txt is a file, because the question it answers is "is there a
// node at this path, and is that node a directory".
//
// Two consequences follow, and both are pinned by tests. A name missing from a
// listable parent is ENOENT. A path whose immediate parent is a file is
// ENOTDIR. A file further up the path is ENOENT, and reporting ENOTDIR there
// would be inventing behaviour the frozen v1 core cannot produce. ENOENT rather
// than ENOTDIR is the safe direction in any case: "mkdir -p /a/b" proceeds on
// it, while ENOTDIR makes a caller stop.
//
// Keeping this at one List also keeps a lookup at O(1) round trips rather than
// O(depth). Every List is a round trip to the owner, so a component-by-component
// descent would trade this for one round trip per component on a deep path,
// which is the wrong trade for a stat that a shell issues before every command.
//
// There is no whole-tree cache here on purpose. The index is the federation's
// own view, and a second copy of it in this process would need its own
// invalidation, which is the machinery D5 exists to bound. What the kernel
// caches is tracked separately and narrowly: see the inode table in watch.go.
//
// One narrow exception, and its bound is the point: a path that a *push* has
// named is answered from that push rather than from a listing. That is not
// caching the tree, it is recording what this mount was told, and it is what
// keeps a listing from contradicting a change that has already been applied. The
// table holds exactly the paths that were named by an event -- never a directory
// listing -- so a cold path still costs the same one List, and a walk of a
// directory it has never heard about is unaffected.
//
// A disconnected mount answers EIO here rather than refusing each caller
// separately, because almost every operation resolves a path before it does
// anything else: Getattr, Readdir, Open, Opendir, Read, Create, Mkdir, Unlink,
// Rmdir, Rename and the path form of Truncate all arrive through this function.
// The exceptions are the ones that must still work with no connection -- Release
// has to free its handle, and the flush table has to be able to answer -- and
// those are guarded where they actually do damage.
func (m *FS) lookup(p string) (node.Node, int) {
	return m.lookupEntry(p, false)
}

// lookupEntry may return the final symbolic link for metadata queries only.
// Operations that open or traverse a path keep using lookup and refuse links.
func (m *FS) lookupEntry(p string, linkMetadata bool) (node.Node, int) {
	cleaned, err := Clean(p)
	if err != nil {
		return node.Node{}, -EINVAL
	}
	if m.offline() {
		// EIO and never ENOENT, and before the root case as well as before the
		// caller. A program that sees ENOENT concludes the file was deleted and
		// may act destructively on that conclusion -- dropping its own copy, or
		// writing a new one over the owner's. EIO makes it retry, which is the
		// correct response to a connection that is coming back.
		//
		// The root is refused too. It costs nothing to synthesise, but a mount
		// that answers *some* paths while the connection is gone forces every
		// program above it to invent a rule for which answers to trust -- and the
		// rule it would invent is "a successful getattr means the file is there",
		// which is false for the root and true for nothing else. Refusing
		// everything is a rule a caller can act on. The root's attributes are
		// refreshed along with every other path once the supervisor reconnects.
		//
		// The check is also before the event table, deliberately: a path the last
		// connection named is exactly the kind of stale answer a caller must not
		// act on while the tree is known to be wrong.
		return node.Node{}, -EIO
	}
	// Older owners may still publish Git metadata. Keep it out of the
	// mounted namespace even before the owner has upgraded.
	if node.IsGitPath(cleaned) {
		return node.Node{}, -ENOENT
	}
	if err := m.ensureMetadata(); err != nil {
		return node.Node{}, errnoFor(err)
	}
	if cleaned == "/" {
		// The root is synthesised, not listed: no client owns it and the
		// server has no entry for it, so listing its parent is impossible.
		// Its mode comes from the options because there is nothing to read.
		return node.Node{Path: "/", Kind: node.KindDir, Mode: m.opts.RootMode}, 0
	}
	// Read the overlay and replica pointer under one lock. In particular an
	// event cannot insert a tombstone between the exact and ancestor checks.
	m.mu.Lock()
	if m.isDisconnected {
		m.mu.Unlock()
		return node.Node{}, -EIO
	}
	if n, ok := m.events[cleaned]; ok {
		m.mu.Unlock()
		if n.Kind == node.KindDeleted {
			// The tombstone shadows whatever a listing would say. A listing is
			// answered from the caller's index, which for this path is older
			// than the push that removed it, so the push wins.
			return node.Node{}, -ENOENT
		}
		if n.Kind == node.KindSymlink && !linkMetadata {
			return node.Node{}, -ELOOP
		}
		return n, 0
	}
	if m.deletedAncestorLocked(cleaned) {
		m.mu.Unlock()
		// The directory that would contain this path is known to be gone. A
		// cached listing under it must not resurrect the name.
		return node.Node{}, -ENOENT
	}
	ix := m.metadata
	pending, ok := m.pendingNodeLocked(cleaned)
	m.mu.Unlock()
	if ok {
		n := pending
		if n.Kind == node.KindSymlink && !linkMetadata {
			return node.Node{}, -ELOOP
		}
		// This name was created by this mount and the owning client has not
		// reported it back yet. The index does not know it, but Windows is
		// already using it: a fresh Mkdir or Create is revalidated by the
		// kernel before the client's watcher has had a chance to push the new
		// node to the server. Answering ENOENT here makes the first child
		// create in a just-made directory fail with a path that looks missing,
		// even though the caller just made it. The index stays authoritative
		// everywhere else; this covers only the window the mount itself owns.
		//
		// The parent still has to resolve, for the same reason a parent has to
		// resolve everywhere else: the index answers ENOENT for a path whose
		// parent does not exist, and a pending name must not override that.
		if parent, _, err := SplitParent(cleaned); err == nil {
			if _, code := m.lookup(parent); code != 0 {
				if code == -ENOTDIR {
					// A component of the parent path is a file, so this path
					// sits beneath a file. The index answers ENOENT for that,
					// because it inspects only the node at each path; the two
					// answers describe the same situation, and ENOTDIR is the
					// one that tells the caller what is actually wrong.
					code = -ENOENT
				}
				return node.Node{}, code
			}
		}
		return n, 0
	}
	if ix != nil {
		n, found := ix.Lookup("tree", strings.TrimPrefix(cleaned, "/"))
		if found {
			n.Path = cleaned
			if n.Kind == node.KindSymlink && !linkMetadata {
				return node.Node{}, -ELOOP
			}
			return n, 0
		}
		parent, _, _ := SplitParent(cleaned)
		if n, ok := ix.Lookup("tree", strings.TrimPrefix(parent, "/")); ok && n.Kind != node.KindDir {
			return node.Node{}, -ENOTDIR
		}
		return node.Node{}, -ENOENT
	}
	parent, base, err := SplitParent(cleaned)
	if err != nil {
		return node.Node{}, -EINVAL
	}
	child, found, err := m.lookupChild(parent, base)
	if err != nil {
		// The parent could not be listed, and that error is the diagnosis, so
		// it is passed through rather than flattened. See the comment above for
		// what the layer below does and does not distinguish.
		return node.Node{}, errnoFor(err)
	}
	if found {
		if child.Kind == node.KindSymlink && !linkMetadata {
			// A symlink's stat and its read disagree: the index records the
			// link itself, while the owner opens the path and the operating
			// system follows it. The two answers cannot both be right, and a
			// caller that stat'ed a small link and then read a large target
			// would corrupt its own buffers. Refusing is the only answer that
			// cannot corrupt anything (D12).
			//
			// This deliberately does not distinguish a POSIX symlink from a
			// Windows junction or reparse point. The client classifies all of
			// them as KindSymlink, and on Windows a junction is both more
			// common and more dangerous: following one can leave the shared
			// tree entirely.
			return node.Node{}, -ELOOP
		}
		return child, 0
	}
	// The name is not among the parent's children, and the parent listed
	// successfully, so the parent is a real directory and the name is simply
	// absent.
	return node.Node{}, -ENOENT
}

// pendingNode reports whether this path is a name the mount itself created but
// whose owning client has not pushed back yet, and what it is.
//
// It is deliberately separate from pendingCreate/pendingDirectory in ops.go:
// those exist for the adapter's immediate post-create callbacks and are keyed
// on "a handle is open here"; this one is about the *path*, and is consulted by
// lookup, which every resolving operation shares. A name is a directory if it
// was made with Mkdir and a file if it was made with Create; the two are not
// both recorded, so the answer cannot be ambiguous.
func (m *FS) pendingNode(cleaned string) (node.Node, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pendingNodeLocked(cleaned)
}

func (m *FS) pendingNodeLocked(cleaned string) (node.Node, bool) {
	kind, ok := m.pendingPaths[cleaned]
	if !ok {
		return node.Node{}, false
	}
	return node.Node{Path: cleaned, Kind: kind, Size: m.pendingUploaded[cleaned], Mode: 0o666}, true
}

// childNamed finds the child whose base name is name.
//
// The comparison is on the base name rather than the whole path because List
// returns full paths, and on a whole name rather than a suffix so that a file
// called "ab" cannot answer for "b". The first match wins; a directory cannot
// hold two entries with the same name, so there is never a second.
func childNamed(children []node.Node, name string) (node.Node, bool) {
	for _, c := range children {
		if path.Base(c.Path) == name {
			return c, true
		}
	}
	return node.Node{}, false
}

// lookupParent returns the parent directory node and the base name, which is
// what every operation that creates, removes or renames something needs: the
// parent has to exist and be a directory, and the base name is the name that
// must be free (or present, for remove and rename).
//
// It refuses the root for the same reason SplitParent does: the root has no
// parent, so there is nothing to create it in or delete it from.
func (m *FS) lookupParent(p string) (node.Node, string, int) {
	cleaned, err := Clean(p)
	if err != nil {
		return node.Node{}, "", -EINVAL
	}
	parent, base, err := SplitParent(cleaned)
	if err != nil {
		return node.Node{}, "", -EINVAL
	}
	if node.IsGitPath(base) {
		return node.Node{}, "", -ENOENT
	}
	n, code := m.lookup(parent)
	if code != 0 {
		return node.Node{}, "", code
	}
	if n.Kind != node.KindDir {
		// A component of the parent path is a file. Reported as ENOTDIR rather
		// than ENOENT because the caller's mistake is about the shape of the
		// path, not about something being missing.
		return node.Node{}, "", -ENOTDIR
	}
	return n, base, 0
}
