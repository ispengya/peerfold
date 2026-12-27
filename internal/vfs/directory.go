package vfs

import (
	"strings"
	"sync"
	"time"

	"github.com/ispengya/peerfold/internal/node"
)

// directoryCache owns listing snapshots, in-flight loads and their mutation lock.
// It never performs remote IO; FS coordinates fetches outside this lock.
type directoryCache struct {
	mu              sync.Mutex
	revision        uint64
	entries         map[string]dirCacheEntry
	inflight        map[string]*listingCall
	prefetchTokens  chan struct{}
	prefetchBatches chan struct{}
	smallFileBatch  chan struct{}
	ttl             time.Duration
}

func newDirectoryCache(ttl time.Duration) *directoryCache {
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	return &directoryCache{entries: map[string]dirCacheEntry{}, inflight: map[string]*listingCall{}, prefetchTokens: make(chan struct{}, 2), prefetchBatches: make(chan struct{}, 1), smallFileBatch: make(chan struct{}, 1), ttl: ttl}
}

// dirCacheEntry is one cached directory listing.
//
// byName is what makes a lookup O(1): lookup resolves a path by asking its
// parent's listing, and scanning that listing for every Getattr turned a
// directory of N entries into O(N) work per entry, or O(N^2) for the kernel's
// walk of the whole directory. fetched is when the wire answered; each entry
// expires on the listing clock rather than the kernel's attribute clock,
// because Explorer refreshes attributes far more often than a directory
// actually changes.
type dirCacheEntry struct {
	smallFiles      []string
	smallFilesReady bool
	children        []node.Node
	byName          map[string]node.Node
	positions       map[string]int
	fetched         time.Time
}

// listingCall is one in-flight List for a directory. Concurrent callers that
// miss the same cache entry wait on done instead of each sending the whole
// directory over the wire.
type listingCall struct {
	done     chan struct{}
	children []node.Node
	err      error
}

// maxDirCacheEntries bounds how many directories are remembered. The entries
// themselves are bounded by the tree, but a mount pointed at a huge federation
// should not accumulate one slice per directory it ever listed.
const maxDirCacheEntries = 4096

// listingTTL is how long a directory listing may answer lookups.
//
// It is independent of EntryTimeout because the two describe different things:
// the kernel's entry cache is expired by Explorer's refresh loop every few
// seconds, while the listing itself changes only when a path inside the
// directory changes -- and events invalidate it immediately when that happens.
// A short listing TTL therefore bought no freshness and cost one whole-directory
// transfer every few seconds.
func (d *directoryCache) listingTTL() time.Duration {
	if d.ttl > 0 {
		return d.ttl
	}
	return 30 * time.Second
}

// invalidateListings drops the listing for path and for its parent.
//
// A change to path alters both: the directory it is in (membership, size) and,
// if it is a directory, its own children. Called from watch events and from
// every local mutation, so a listing that answers a lookup is never older than
// the mount's own knowledge of a change.
func (d *directoryCache) invalidateListings(path string) {
	if path == "" {
		return
	}
	d.mu.Lock()
	d.revision++
	delete(d.entries, path)
	if parent, _, err := SplitParent(path); err == nil {
		delete(d.entries, parent)
	}
	d.mu.Unlock()
}

// applyListingEvents folds one event batch into the directory cache.
//
// It patches the cached parent listing instead of discarding it. A build that
// touches one file in a twenty-thousand-entry directory used to throw that
// directory away and refetch and decode it on the next read; now the entry is
// replaced in place, which is O(1) per changed name and leaves every untouched
// entry serving lookups.
//
// Deletions are different: a tombstone for a directory makes its whole cached
// subtree meaningless, so that subtree is dropped. The kernel is still told to
// revalidate the paths separately; this is only the mount's own listing cache.
func (d *directoryCache) applyListingEvents(changed []node.Node, subtrees []string) {
	if len(changed) == 0 && len(subtrees) == 0 {
		return
	}
	ttl := d.listingTTL()

	d.mu.Lock()
	defer d.mu.Unlock()
	d.revision++

	deleted := make(map[string]struct{}, len(subtrees))
	for _, p := range subtrees {
		deleted[p] = struct{}{}
	}
	if _, all := deleted["/"]; all {
		d.entries = map[string]dirCacheEntry{}
		return
	}

	for _, p := range subtrees {
		d.dropListingSubtreeLocked(p)
		d.removeListingChildLocked(p)
	}
	for _, n := range changed {
		if n.Path == "" || n.Path == "/" {
			continue
		}
		parent, base, err := SplitParent(n.Path)
		if err != nil {
			continue
		}
		e, ok := d.entries[parent]
		if !ok || time.Since(e.fetched) >= ttl {
			// Nothing fresh to patch. An expired entry keeps its age, so the next
			// lookup still refetches the whole directory rather than trusting
			// everything else in a stale list.
			continue
		}
		d.upsertListingChildLocked(&e, base, n)
		d.entries[parent] = e
	}
}

// upsertListingChildLocked replaces or appends one entry in a cached listing.
//
// The base-name index is updated unconditionally, while the slice is matched by
// full path. Both are safe only because listDir stores children under the
// mount's own path spelling; see the rebuild there.
func (d *directoryCache) upsertListingChildLocked(e *dirCacheEntry, base string, n node.Node) {
	e.smallFiles, e.smallFilesReady = nil, false
	e.byName[base] = n
	if e.positions == nil {
		e.positions = make(map[string]int, len(e.children))
		for i, c := range e.children {
			e.positions[c.Path] = i
		}
	}
	if i, ok := e.positions[n.Path]; ok {
		e.children[i] = n
		return
	}
	e.positions[n.Path] = len(e.children)
	e.children = append(e.children, n)
}

// removeListingChildLocked removes one name from its parent's cached listing.
func (d *directoryCache) removeListingChildLocked(p string) {
	parent, base, err := SplitParent(p)
	if err != nil {
		return
	}
	e, ok := d.entries[parent]
	if !ok {
		return
	}
	delete(e.byName, base)
	e.smallFiles, e.smallFilesReady = nil, false
	kept := e.children[:0]
	for _, c := range e.children {
		if c.Path != p {
			kept = append(kept, c)
		}
	}
	e.children = kept
	e.positions = nil
	d.entries[parent] = e
}

// forgetListing drops the cached listing for one path, leaving its parent's.
//
// It is what a local mkdir needs: any listing cached for the new name itself
// describes the previous occupant, while the parent listing stays useful -- the
// pending overlay is what makes the new name visible there.
func (d *directoryCache) forgetListing(p string) {
	d.mu.Lock()
	d.revision++
	delete(d.entries, p)
	d.mu.Unlock()
}

// updateListingChild replaces one file's size and mtime in its parent's cached
// listing.
//
// A local flush used to invalidate the parent outright, which made the next
// Readdir refetch the whole directory even though one file had changed. Patching
// keeps every untouched entry serving lookups and leaves the entry's original
// fetch time alone, so the TTL still ages the listing out on its own clock.
//
// A name the cached listing does not know yet is deliberately not inserted here:
// that means a file this mount created and whose event has not arrived, and the
// pending overlay in Readdir already supplies it with the uploaded size. An
// expired entry is left alone for the same reason applyListingEvents leaves it
// alone: a partial patch must not make a stale directory look fresh.
func (d *directoryCache) updateListingChild(p string, size, mtime int64) {
	parent, base, err := SplitParent(p)
	if err != nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	e, ok := d.entries[parent]
	if !ok || time.Since(e.fetched) >= d.listingTTL() {
		return
	}
	n, ok := e.byName[base]
	if !ok {
		return
	}
	d.revision++
	n.Size = size
	n.Mtime = mtime
	e.smallFiles, e.smallFilesReady = nil, false
	e.byName[base] = n
	for i := range e.children {
		if e.children[i].Path == n.Path {
			e.children[i] = n
			break
		}
	}
	d.entries[parent] = e
}

// listingFresh reports whether dir's cached listing is still inside its TTL.
func (d *directoryCache) listingFresh(dir string) bool {
	ttl := d.listingTTL()
	d.mu.Lock()
	defer d.mu.Unlock()
	e, ok := d.entries[dir]
	return ok && time.Since(e.fetched) < ttl
}

// dropListingSubtreeLocked forgets the cached listing of path and everything
// beneath it.
func (d *directoryCache) dropListingSubtreeLocked(path string) {
	for key := range d.entries {
		if key == path || strings.HasPrefix(key, path+"/") || path == "/" {
			delete(d.entries, key)
		}
	}
}

// clearListings forgets every cached listing. A reconnect replaces the whole
// tree, so an entry from the old connection must not answer for the new one.
func (d *directoryCache) clearListings() {
	d.mu.Lock()
	d.revision++
	d.entries = map[string]dirCacheEntry{}
	d.mu.Unlock()
}
