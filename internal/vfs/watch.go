package vfs

import (
	"log"
	"strings"
	"time"

	"github.com/ispengya/peerfold/internal/node"
)

// startWatch begins consuming the caller's event channel, applying each batch to
// this mount's event table.
//
// It is idempotent: a second call while a loop is already running does nothing, so
// a path that starts the watch twice does not get two consumers applying every
// event twice. It is deliberately *not* guarded by a sync.Once, because a
// reconnect has to be able to start a second loop -- on the new caller's channel,
// after stopWatch has retired the first -- and a Once by definition never runs
// again. The nil check is the idempotence.
//
// The loop is the reason the core needs the mount's lock at all for the event
// table: cgofuse calls the filesystem's methods from several threads while this
// goroutine applies pushes, so both touch the table and both take m.mu. Nothing
// here holds that lock across a channel receive.
func (m *FS) startWatch() {
	m.mu.Lock()
	if m.watchDone != nil {
		m.mu.Unlock()
		return
	}
	done := make(chan struct{})
	exited := make(chan struct{})
	m.watchDone = done
	m.watchExited = exited
	m.watchStopping = false
	m.mu.Unlock()
	go m.watchLoop(done, exited)
}

// stopWatch stops the loop if one is running, and waits for it to finish. It is
// safe to call before startWatch and safe to call twice.
//
// Waiting is not tidiness. A reconnect replaces the caller, and a loop still
// running when that happened would go on receiving batches from the *old*
// caller's channel and merging them into a table that is now meant to describe
// the new one. Making the old loop finish before the swap removes the race
// outright; the loop is watched from the supervisor's own goroutine, so the wait
// is on a loop that only ever exits.
//
// It does not close the caller's channel: that channel is the caller's, and
// closing it from here would be this layer reaching into the transport's
// lifetime. The loop leaves by its own door.
func (m *FS) stopWatch() {
	m.mu.Lock()
	done := m.watchDone
	exited := m.watchExited
	m.watchDone = nil
	m.watchExited = nil
	// Set before done is closed. A loop that has already received a batch
	// checks this under the same lock before merging it, so a batch queued
	// before the stop cannot be applied while the reconnect is swapping the
	// caller -- not merely after stopWatch returns.
	m.watchStopping = true
	m.mu.Unlock()
	if done == nil {
		return
	}
	close(done)
	if exited != nil {
		<-exited
	}
}

// watchLoop consumes batches until the channel closes or the mount is stopped.
//
// The loop re-checks done after every receive rather than relying on the select
// alone. A select whose done case and receive case are both ready picks one at
// random, and the receive case is ready for as long as the caller's channel holds
// a batch, so a loop that trusted the select would sometimes apply one more batch
// after stopWatch had returned. Once the mount has been stopped its view must not
// move again, so the check is what makes that a guarantee rather than a
// likelihood.
//
// There is deliberately no check here that the caller has not been replaced. Such
// a check looks like the obvious guard against a batch from the dead connection,
// and it used to be one -- but it is unreachable, and the mutation run is what
// proved it. stopWatch waits for this function to return before adopt replaces the
// caller, so by the time the caller can differ the loop is already gone; and any
// batch the loop did apply on the way out is wiped by adopt's clear, which happens
// after the wait. Both are needed for the guarantee, and the wait is the one that
// carries it. Keeping the guard would be keeping a branch neither reachable nor
// tested, and a reader would have to reconstruct this argument to find that out.
//
// exited is closed on every return, including this function's own closes. It is
// how stopWatch knows the loop it stopped has actually stopped, which is what
// makes the argument above hold rather than being merely probable.
func (m *FS) watchLoop(done chan struct{}, exited chan struct{}) {
	defer close(exited)
	ch := m.call().Watch()
	maintenance := time.NewTicker(30 * time.Second)
	defer maintenance.Stop()
	for {
		select {
		case <-done:
			return
		case <-maintenance.C:
			m.cache.trimIdle()
		case b, ok := <-ch:
			if !ok {
				// The channel is closed, which is the transport saying there
				// will be no more updates. From here the tree drifts, and the
				// drift is unbounded in time, so it is reported rather than
				// silently tolerated: Task 11 decides whether to reconnect.
				m.setDisconnected(true)
				log.Printf("mount: the event stream ended; the tree is stale " +
					"until a reconnect")
				return
			}
			// A batch that was already in flight when the mount was stopped is
			// dropped. This is the case the select cannot decide on its own, and
			// with adopt's wait it is the only case left: by the time the caller
			// has been replaced, this loop has returned.
			select {
			case <-done:
				return
			default:
			}
			if m.applyEvent(b) {
				// An owner's tree is gone. Whether another remains changes what is
				// served, not whether the mount is still a mount: the federation
				// belongs to the server, and clients come and go within its
				// lifetime. Releasing the mount point here would mean a client that
				// reconnects a moment later could never reappear in this window.
				//
				// The withdrawn subtree is already shadowed by its tombstone, and
				// the kernel has been told to revalidate it, so an empty root is
				// what a caller sees until the next owner joins.
				if m.anyOwnerRemains() {
					log.Printf("mount: an owner's tree was withdrawn; serving the " +
						"remaining owners")
				} else {
					log.Printf("mount: the last owner's tree was withdrawn; the mount " +
						"stays up and waits for an owner to connect")
				}
				continue
			}
		}
	}
}

// applyEvent merges one batch into the event table and checks the sequence.
//
// Noticing a gap does not discard the batch. The batch is newer information than
// anything else on hand, so applying it is strictly better than dropping it --
// the stale flag records that something was missed, not that what arrived is
// suspect.
func (m *FS) applyEvent(b Batch) bool {
	m.metadataSync.Lock()
	m.mu.Lock()

	// A batch that arrives after the watch was stopped is dropped. The loop's
	// own done check happens before application, so this is the second half:
	// once stop has begun, no batch may move the tree, even one the loop had
	// already received.
	if m.watchStopping {
		m.mu.Unlock()
		m.metadataSync.Unlock()
		return false
	}

	// The hook is nil in production, so the common path keeps the lock. When a
	// test holds the loop here, the lock is released around it because the
	// hook blocks while a test drives stopWatch.
	if hook := m.beforeApply; hook != nil {
		m.mu.Unlock()
		hook()
		m.mu.Lock()
		if m.watchStopping {
			m.mu.Unlock()
			m.metadataSync.Unlock()
			return false
		}
	}

	// Seq == 0 means the sender does not number its events, which is not a gap.
	//
	// The first numbered batch is adopted rather than compared: a mount that has
	// just attached has no idea what the previous sequence was, and inventing a
	// gap for the low order bits of a reconnect's counter would mark every fresh
	// mount stale.
	// A snapshot already contains these queued updates.
	if m.metadataNumbered && b.Seq != 0 && b.Seq <= m.lastSeq {
		m.mu.Unlock()
		m.metadataSync.Unlock()
		return false
	}
	gap := false
	if b.Seq != 0 {
		if (m.lastSeq != 0 || m.metadataNumbered) && b.Seq != m.lastSeq+1 {
			// A gap means the transport dropped events, and nothing else in the
			// system reports it: a drop is not an error at any layer below, it is
			// the designed behaviour of a non-blocking emit.
			log.Printf("mount: the event sequence jumped from %d to %d, so "+
				"events were lost and the tree cannot be trusted", m.lastSeq, b.Seq)
			m.isStale = true
			m.metadata = nil
			gap = true
			clear(m.events)
			clear(m.localCommits)
			// A lost batch may have changed any directory. The per-path
			// invalidation below cannot name what was missed, so every cached
			// listing is suspect until it is fetched again.
			m.directories.clearListings()
		}
		m.lastSeq = b.Seq
	}

	if b.Resync {
		m.metadata = nil
		m.isStale = true
		clear(m.events)
		clear(m.localCommits)
		m.directories.clearListings()
		gap = true
	}
	if gap {
		clear(m.metadataFlights)
	}
	if gap && m.metadataNumbered {
		// A snapshot supersedes acknowledged names. An unuploaded create
		// still belongs to its local writer.
		for p, kind := range m.pendingPaths {
			_, uploaded := m.pendingUploaded[p]
			_, buffered := m.pendingContent[p]
			if kind != node.KindFile || uploaded || buffered {
				delete(m.pendingPaths, p)
			}
		}
		clear(m.pendingContent)
		clear(m.pendingUploaded)
	}
	withdrawn := false
	// notify collects what the kernel has to forget. The hook is called after the
	// lock is released: Notify crosses into the FUSE/WinFsp host, and holding the
	// mount's lock across it would block every other operation behind a kernel
	// call.
	notify := make(map[string]struct{}, len(b.Nodes)*2)
	// Invalidation is collected and applied once, after the loop. Doing it per
	// node took the listing lock once per path, and a tombstone scanned every
	// cached listing; a batch from a build can carry hundreds of nodes.
	var accepted []node.Node
	var changed []node.Node
	var removedSubtrees, retired []string
	invalidPaths := 0
	for _, raw := range b.Nodes {
		n := raw
		// The wire speaks index paths; this package speaks FUSE paths. See
		// fusePath.
		n.Path = fusePath(n.Path)

		// An event that does not name a clean path inside the tree is dropped
		// rather than cleaned. Cleaning would attribute it to a parent it did
		// not name, which is exactly how a path from one owner's namespace
		// could reach another's cached listing. See cleanEventPath.
		if !cleanEventPath(n.Path) {
			invalidPaths++
			continue
		}
		// Consume the sequence number even for hidden-only batches.
		if node.IsGitPath(n.Path) {
			continue
		}
		if saved, ok := m.localCommits[n.Path]; ok {
			if n.Kind != node.KindDeleted && olderAttributes(n, saved) {
				continue
			}
			delete(m.localCommits, n.Path)
			// A close-to-open refresh may already have installed these exact
			// attributes. Avoid retiring the new content during a mapped read.
			if n.Kind == node.KindFile && n.Ctime != 0 && n.Ino != 0 && n == saved && m.events[n.Path] == n {
				if _, pending := m.pendingPaths[n.Path]; !pending {
					continue
				}
			}
		}

		// A create for a path under a directory this mount already knows is
		// gone is stale. It can happen when a batch boundary or an out-of-order
		// delivery separates the directory's tombstone from a child event that
		// was produced before it. Applying it would resurrect the child under a
		// directory that no longer exists; the directory being recreated later
		// would re-report its contents.
		if n.Kind != node.KindDeleted && m.deletedAncestorLocked(n.Path) {
			continue
		}

		// The path and its parent both changed as far as listings are
		// concerned: membership, attributes, or (for a directory) children.
		removeTree := n.Kind == node.KindDeleted
		if !removeTree && (n.Kind != node.KindDir || n.Ino != 0) {
			previous, ok := m.events[n.Path]
			if !ok && m.metadata != nil {
				previous, ok = m.metadata.Lookup("tree", strings.TrimPrefix(n.Path, "/"))
			}
			removeTree = ok && previous.Kind == node.KindDir && (n.Kind != node.KindDir ||
				(previous.Ino != 0 && (previous.Ino != n.Ino || previous.Dev != n.Dev)))
			if removeTree && n.Kind == node.KindDir {
				// A single upsert can replace an ancestor without a tombstone.
				accepted = append(accepted, node.Node{Path: n.Path, Kind: node.KindDeleted})
			}
		}
		if removeTree {
			// A tombstone on a directory covers its whole subtree. Descendant
			// entries from before the deletion would otherwise answer a lookup
			// for a path that no longer exists.
			if _, share := m.roots[n.Path]; isRootChild(n.Path) || (strings.Count(n.Path, "/") == 2 && (share || m.roots == nil)) {
				m.retireRootLocked(n.Path)
				for root := range m.roots {
					if root == n.Path || strings.HasPrefix(root, n.Path+"/") {
						delete(m.roots, root)
					}
				}
				retired = append(retired, n.Path)
			}
			m.forgetSubtreeLocked(n.Path, notify)
			removedSubtrees = append(removedSubtrees, n.Path)
		}
		if n.Kind != node.KindDeleted {
			if m.roots != nil && n.Kind == node.KindDir && strings.Count(n.Path, "/") <= 2 {
				m.roots[n.Path] = n
			}
			changed = append(changed, n)
		}
		delete(m.pendingPaths, n.Path)
		delete(m.pendingContent, n.Path)
		delete(m.pendingUploaded, n.Path)
		m.addNotifyLocked(notify, n.Path)
		if n.Kind == node.KindDeleted {
			// The tombstone is kept rather than the entry being deleted: see the
			// comment on FS.events. Deleting it would make the deletion
			// indistinguishable from a path that was never mentioned, and the
			// next listing would bring it back.
			m.events[n.Path] = node.Node{Path: n.Path, Kind: node.KindDeleted}
			accepted = append(accepted, n)
			if isRootChild(n.Path) {
				withdrawn = true
			}
			continue
		}
		m.events[n.Path] = n
		accepted = append(accepted, n)
	}
	bases := m.displacedBasesLocked(removedSubtrees)
	parents := m.parentMovesLocked(accepted, removedSubtrees)
	moves := m.ownerMovesLocked(accepted, removedSubtrees)
	m.replicaApplyLocked(accepted...)
	m.followObservedLocked(bases, accepted)
	m.followOwnerMovesLocked(moves)
	m.followParentMovesLocked(parents)
	// Resolve moves first. A new occupant must never change the old
	// descriptor's size or link state before its identity is resolved.
	for _, n := range changed {
		if n.Kind != node.KindFile {
			continue
		}
		for _, h := range m.files {
			if h.path == n.Path && !h.detached {
				h.refreshClean(n)
				if n.Nlink > 1 {
					h.linked = true
				}
			}
		}
	}
	hook, onMove, withdraw := m.invalidatePath, m.onMove, m.onWithdraw
	m.mu.Unlock()
	if withdraw != nil {
		for _, p := range retired {
			withdraw(p)
		}
	}
	if onMove != nil {
		for p, n := range moves {
			onMove(p, n.Path)
		}
	}

	if invalidPaths > 0 {
		log.Printf("mount: dropped %d event(s) naming a path outside the tree", invalidPaths)
	}

	m.directories.applyListingEvents(changed, removedSubtrees)
	for _, n := range changed {
		m.cache.invalidate(n.Path)
	}
	for _, p := range removedSubtrees {
		m.cache.invalidateTree(p)
	}

	if gap {
		// A lost batch may have changed any file, and the named paths are only
		// the ones that happened to arrive. No cached byte is trustworthy.
		m.cache.clear()
		// The gap case has no list of paths to work from: every path the kernel
		// may be caching is suspect, and the named paths in this batch are only
		// the ones that happened to survive.
		m.metadataSync.Unlock()
		m.invalidateAll()
		return withdrawn
	}
	m.metadataSync.Unlock()
	if hook != nil {
		for p := range notify {
			hook(p)
		}
	}
	return withdrawn
}

// addNotifyLocked records the kernel entries a change to p can have made stale.
//
// The parent is included because a listing there reports p's name and size, and
// p itself because its attributes changed or it appeared. Both are deduplicated
// by the map, and none of them are called until the mount's lock is released.
func (m *FS) addNotifyLocked(set map[string]struct{}, p string) {
	if p == "" {
		return
	}
	set[p] = struct{}{}
	if parent, _, err := SplitParent(p); err == nil {
		set[parent] = struct{}{}
	}
}

// Keep detached descriptors until Release can recover any unsaved bytes.
// A later publication under the same name is a different namespace.
func (m *FS) retireRootLocked(root string) {
	// Keep observed digests as write preconditions even if the same name
	// is later re-advertised. Only a complete read can refresh a draft base.
	for _, h := range m.files {
		if h.detached || (h.path != root && !strings.HasPrefix(h.path, root+"/")) {
			continue
		}
		if m.pendingCreateNeedsUploadLocked(h) || h.needsSync && h.loaded {
			h.markDirty()
		}
		h.detached = true
		h.directoryEntries = nil
	}
}

// forgetSubtreeLocked drops everything this mount remembers about p and its
// descendants, and adds each path the kernel was told about to notify.
//
// The caller holds m.mu. The tombstone for p itself is written by applyEvent
// afterwards; everything below it is simply gone, because a path under a deleted
// directory has no meaning to keep.
func (m *FS) forgetSubtreeLocked(p string, notify map[string]struct{}) {
	within := func(k string) bool {
		return p == "/" || k == p || strings.HasPrefix(k, p+"/")
	}
	for k := range m.localCommits {
		if within(k) {
			delete(m.localCommits, k)
		}
	}
	for k := range m.events {
		if within(k) {
			delete(m.events, k)
		}
	}
	for k := range m.pendingPaths {
		if within(k) {
			delete(m.pendingPaths, k)
		}
	}
	for k := range m.pendingContent {
		if within(k) {
			delete(m.pendingContent, k)
		}
	}
	for k := range m.pendingUploaded {
		if within(k) {
			delete(m.pendingUploaded, k)
		}
	}
	for k := range m.handed {
		if within(k) {
			notify[k] = struct{}{}
			delete(m.handed, k)
		}
	}
}

// anyOwnerRemains reports whether the federation still has a live owner to
// serve. It lists the root and discards any name this mount has already been told
// is gone, so the answer is right even while the server is still removing the
// withdrawn owner from its own index. The watch loop uses it only to say what
// state the mount is in; a mount with no owners stays mounted either way.
//
// A list that fails is treated as "owners remain": a transient wire error is not
// evidence the tree is empty, and if the server really is gone the watch channel
// closes and the reconnect path takes over.
func (m *FS) anyOwnerRemains() bool {
	var children []node.Node
	var err error
	if ix := m.replica(); ix != nil {
		children, err = ix.Children("tree", "")
	} else {
		children, err = m.listRemote("/")
	}
	if err != nil {
		return true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range children {
		// Event paths are FUSE paths now, while this listing came straight from
		// the caller. fusePath is what lets the two be compared at all.
		if ev, ok := m.events[fusePath(c.Path)]; ok && ev.Kind == node.KindDeleted {
			continue
		}
		return true
	}
	return false
}

// eventFor returns this mount's most recent information about a path, if any.
//
// The second return is false when nothing has been heard about the path, which is
// not the same as hearing that it is gone: a tombstone is present and reports
// KindDeleted.
func (m *FS) eventFor(p string) (node.Node, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.events[p]
	return n, ok
}

// stale reports whether an event was lost, so the event table can no longer be
// trusted. Task 11 owns what happens next.
func (m *FS) stale() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.isStale
}

// setStale is how the reconnect path records that it has refreshed the tree, or
// that a fresher gap has been seen.
func (m *FS) setStale(v bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.isStale = v
}

// disconnected reports whether the watch channel ended.
func (m *FS) disconnected() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.isDisconnected
}

func (m *FS) setDisconnected(v bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.isDisconnected = v
	if v {
		clear(m.metadataFlights)
		select {
		case m.disconnects <- struct{}{}:
		default:
		}
	}
}

// noteInode records that a path's attributes were handed to the kernel, so a
// later invalidation has something to walk.
//
// A path that is already recorded is a no-op apart from the eviction check, and
// the table is keyed by path rather than by handle: invalidation walks paths, and
// the same path handed out through five handles is one path to invalidate.
func (m *FS) noteInode(fh uint64, p string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.noteInodeLocked(fh, p)
}

// noteInodeLocked is noteInode for a caller that already holds m.mu.
//
// A separate method rather than an unlocked function with a different name,
// because the two are the same decision: the lock is not part of what it records,
// and a caller that took it by accident should get a name that says so rather than
// a deadlock.
func (m *FS) noteInodeLocked(_ uint64, p string) {
	m.handed[p] = struct{}{}
	if len(m.handed) <= m.opts.InvalidateTable {
		return
	}
	// Drop entries until the table is back inside its cap. Which ones is
	// arbitrary -- Go's map iteration order is unspecified -- and that is
	// acceptable only as a best-effort hint. Evicted entries rely on the
	// driver's own cache policy; attr_timeout is not a proven visibility
	// deadline on FSKit.
	for k := range m.handed {
		delete(m.handed, k)
		if len(m.handed) <= m.opts.InvalidateTable {
			return
		}
	}
}

// forgotInode drops a path from the handed-out table when nothing can still be
// caching it.
//
// It is deliberately not called per handle release: the kernel can hold an
// attribute for a path after every handle on it is closed, so an entry is only
// dropped by eviction or by a refresh that has invalidated it.
func (m *FS) forgotInode(p string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.handed, p)
}

// handedOut snapshots the paths the kernel may be caching, for invalidation to
// walk.
func (m *FS) handedOut() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.handed))
	for p := range m.handed {
		out = append(out, p)
	}
	return out
}

// Status time also changes on an edit that restores the modification
// time. Older peers may only supply modification time.
func olderAttributes(n, current node.Node) bool {
	if n.Ctime != 0 && current.Ctime != 0 {
		return n.Ctime < current.Ctime
	}
	return n.Mtime < current.Mtime
}
