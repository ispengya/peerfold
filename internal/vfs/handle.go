package vfs

import (
	"hash"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

// openFile is one open handle: the writes it has accumulated but not yet
// flushed, plus the size and kind it was opened with.
//
// Writes accumulate in memory or a local staging file. Publication snapshots
// remain immutable while new writes arrive.
type openFile struct {
	owner                uint64
	detached             bool  // a removed ancestor severed this handle
	readEnd              int64 // next offset in an unfinished sequential read
	readStamp            string
	readDigest           hash.Hash
	dirtyStart, dirtyEnd int64
	fullSnapshot         bool
	session              uint64
	truncateOwner        uint64 // unique held writer associated with an NFS SETATTR
	committedIno         uint64 // owner replacement acknowledged for this handle
	directoryEntries     []node.Node
	directoryLoaded      bool
	linked               bool
	spool                *os.File
	spoolDir             string
	storageErr           error
	loadMu               sync.Mutex // only one initial content load for this descriptor
	// commitMu orders snapshots and publication for this handle.
	commitMu         sync.Mutex
	needsSync        bool
	conflict         bool
	journalCleanup   func()
	failedCommit     *proto.CommitID
	revision         string
	revisionKnown    bool
	recoveredVersion uint64
	recovered        bool
	path             string
	fh               uint64
	kind             node.Kind
	size             int64
	// readOnly records the mode the handle was opened with. cgofuse passes it at
	// open time and the kernel enforces it there too, but the mount is where the
	// mode is known, and a write to a read-only handle is refused with EBADF
	// rather than being allowed to quietly modify a file the caller only opened
	// to read.
	readOnly bool
	// contentSize is the size the index reported when the handle was opened.
	//
	// It is kept separately from size because size is a mutable record of the
	// content's current length, and the two answer different questions: size says
	// how long the handle's bytes are now, while contentSize says how long the
	// file was before this handle touched it. The truncate path needs the second
	// to know whether the handle's buffer actually holds the file.
	contentSize int64
	// writeLimit is copied from the FS's options when the handle is opened,
	// not read from them later. A handle's cap is a property of the handle: if
	// it were read live, changing the option would change the cap of files
	// already open, and two handles could disagree about how much they may hold.
	//
	// What it bounds is the bytes held, not the bytes written. An editor that
	// rewrites the same region repeatedly writes far more bytes than the file
	// contains, and counting those would refuse an ordinary save on a file that
	// never grew.
	writeLimit int
	dirty      bool

	// loaded reports whether writes holds the file's complete content up to
	// size. It is false for a handle opened on a non-empty file that has not
	// been read yet: the first write has to load the untouched bytes before it
	// applies, or content() would materialise the gaps as zeros and publish a
	// file whose middle was never written.
	//
	// A newly created or truncated-to-empty handle is loaded by construction,
	// because its complete content really is empty.
	loaded bool

	// writes holds the file's accumulated bytes as disjoint intervals keyed by
	// start offset. Disjointness is an invariant of splice, which merges each
	// arriving write into whatever it crosses so that the bytes either side of
	// it survive. content() can then scatter the intervals in any order.
	//
	// The offsets are absolute file offsets, so an interval at 1 MiB in a mostly
	// sparse file still costs only the bytes it holds -- but content() materialises
	// the whole file, so a write far into a large file costs that file's size in
	// one allocation. See the note on heldBytes.
	writes map[int64][]byte

	// version counts mutations of this handle: every write, every truncation.
	//
	// It exists so a flush can tell whether the content it uploaded is still the
	// content the handle holds. A flush cannot hold the mount's lock across a
	// whole-file upload -- that is a wire round trip of up to the call timeout --
	// so writes can arrive while the upload is in flight. Without a version, the
	// flush would clear the dirty flag on return and silently discard exactly
	// those writes, which is the lost-update bug this field prevents.
	version uint64

	// dirtyVersion is the handle's version as of the last successful flush. The
	// handle is clean exactly when version == dirtyVersion.
	dirtyVersion uint64

	// lastChunk is the last read unit this handle asked for, or -1 before the
	// first read. It is the whole of the sequential-access detector: a read
	// that continues at the next unit is what makes prefetching the units after
	// it a bet worth taking, while a random jump is not.
	lastChunk int64
}

// markDirty records that the handle's content changed.
//
// Every mutation bumps the version, which is what makes "is this handle clean"
// answerable without a separate flag that could drift out of step with the
// content: the flag and the version are set together, in one place.
func (o *openFile) markDirty() {
	// A later read after publication must not complete a digest begun
	// before this handle changed its own contents.
	o.readDigest, o.readEnd, o.readStamp = nil, 0, ""
	o.version++
	o.dirty = true
}

// isClean reports whether the handle's content is already on the owner.
//
// It is derived rather than stored, so it cannot disagree with the version that
// a flush compares. Setting o.dirty = false by hand, anywhere, would reintroduce
// the disagreement this avoids.
func (o *openFile) isClean() bool {
	return o.version == o.dirtyVersion
}

// markFlushed records that the given version has reached the owner.
//
// It refuses to clear the flag when the handle has moved on, which is the whole
// point: the upload that just finished carried an older body, so the handle is
// still dirty and a later flush must run. Returning false says the handle
// changed under the flush.
func (o *openFile) markFlushed(v uint64) bool {
	if o.version != v {
		return false
	}
	o.dirtyStart, o.dirtyEnd, o.fullSnapshot = 0, 0, false
	o.dirtyVersion = v
	o.dirty = false
	return true
}

// newHandleLocked allocates a handle for a path and records it in the table.
//
// The name says what the contract is: the caller must hold FS.mu. It is not
// exported and every caller is in this package, so a compile error is the only
// enforcement available, and the name is what a reader has to go on.
func (m *FS) newHandleLocked(path string, kind node.Kind) uint64 {
	limit := m.opts.WriteLimit
	if m.spoolDirectory() != "" && m.opts.SpoolFileLimit > 0 {
		limit = m.opts.SpoolFileLimit
	}
	m.nextFh++
	fh := m.nextFh
	owner, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	m.files[fh] = &openFile{
		session:    m.session,
		owner:      m.roots["/"+owner].Ino,
		path:       path,
		fh:         fh,
		kind:       kind,
		writeLimit: limit,
		writes:     map[int64][]byte{},
		lastChunk:  -1,
		spoolDir:   m.spoolDirectory(),
	}
	// Binding the handle to its path is what lets the cache survive close: the
	// chunks belong to the file, not to this open.
	m.cache.bind(fh, path)
	return fh
}

// handle returns the open handle for a number, if it is still open.
//
// The caller is expected to hold FS.mu.
func (m *FS) handle(fh uint64) (*openFile, bool) {
	h, ok := m.files[fh]
	return h, ok
}

// closeHandle forgets a handle and releases its cached chunks.
//
// The caller is expected to hold FS.mu, which is why the cache is released
// through its Locked form: taking the cache's mutex while holding this one is
// the documented order, and the Locked form avoids re-entering it.
func (m *FS) closeHandle(fh uint64) {
	if h := m.files[fh]; h != nil {
		discardSpool(h.spool)
	}
	delete(m.files, fh)
	// The handle goes; its file's cached chunks stay. A later open of the same
	// path reuses them, and invalidation is driven by events and local writes
	// rather than by this close.
	m.cache.unbind(fh)
}

// flush uploads one handle's whole buffer without requiring stable storage.
//
// It is what Flush and Release use: the bytes have reached the owner, and the
// owner's atomic rename means a reader sees the old file or the whole new one.
// A caller that asked for durability goes through flushDurable instead.
func (m *FS) flush(fh uint64) int {
	return m.flushWithDurability(fh, false)
}

// flushDurable is flush with the owner required to fsync the file and its
// directory before publishing the name.
func (m *FS) flushDurable(fh uint64) int {
	return m.flushWithDurability(fh, true)
}

type appendBackend interface {
	AppendConditional(string, io.Reader, bool, string, string, uint64) (proto.NodeJSON, bool, error)
}

// flushWithDurability publishes one handle's snapshot and marks it clean.
//
// It is idempotent, because Fsync, Flush and Release can all arrive for one
// handle and three whole-file uploads of a 40 MB file is a real cost.
//
// The mount's lock is NOT held across the upload. A Put is a wire round trip of
// up to the call timeout, and holding the lock across it would stop every other
// operation -- including the ones that would notice the connection is gone. The
// cost of releasing it is that writes can land while the upload is in flight, so
// the handle's version is captured with the content and compared afterwards: if
// it moved, the upload carried an older body and the handle stays dirty. Without
// that comparison the clear would discard exactly those writes, silently.
//
// A failed upload leaves the handle dirty for the same reason: the write did not
// land, and clearing the flag would discard the only copy of the content.
//
// A disconnected mount fails the upload with EIO. It is checked before anything
// else, so no round trip is attempted -- and it must be a *failure* rather than a
// silent success, because the caller is usually Release and a flush that claimed
// success while dropping the content is exactly the lost save this package
// exists to prevent.
//
// An unknown handle is a success, not an error. cgofuse can deliver Fsync or
// Flush for a handle the kernel has already released, and refusing would turn a
// harmless race into an input/output error on a save.
func (m *FS) flushWithDurability(fh uint64, durable bool) int {
	m.namespaceMu.RLock()
	defer m.namespaceMu.RUnlock()
	m.mu.Lock()
	initial := m.files[fh]
	m.mu.Unlock()
	if initial == nil {
		return 0
	}
	m.mu.Lock()
	pathForLock := initial.path
	m.mu.Unlock()
	var hash uint64
	for i := 0; i < len(pathForLock); i++ {
		hash = hash*131 + uint64(pathForLock[i])
	}
	publication := &m.publishMu[hash%uint64(len(m.publishMu))]
	publication.Lock()
	defer publication.Unlock()
	initial.commitMu.Lock()
	defer initial.commitMu.Unlock()
	m.mu.Lock()
	h, ok := m.files[fh]
	if !ok {
		m.mu.Unlock()
		return 0
	}
	// An orphaned reader must never publish a pending creation at the reused name.
	if h.detached && h.isClean() && !h.needsSync {
		m.mu.Unlock()
		return 0
	}
	if h.detached || h.conflict {
		m.mu.Unlock()
		return -EIO
	}
	if h.storageErr != nil {
		m.mu.Unlock()
		return -EIO
	}
	if h.isClean() {
		// A clean handle normally has nothing to send. The exception is a file
		// this mount created but has never uploaded: a zero-byte file is a
		// file, and the only thing that would carry the create to the owner is
		// a Put, which a clean handle used to skip. That left `touch` and other
		// empty-file creations present in the mount forever and absent from
		// the owner.
		//
		// Another dirty handle on the same path means its own flush will carry
		// the content; sending an empty body first would be a step backwards.
		if !m.pendingCreateNeedsUploadLocked(h) && !(durable && h.needsSync) {
			m.mu.Unlock()
			return 0
		}
	}
	if m.isDisconnected || h.session != m.session {
		// Only a flush with something to send reaches here: a clean handle with
		// no pending create returned above. That keeps the "an unknown or clean
		// handle is a success" promise intact -- Release still frees the handle,
		// and a mount with nothing outstanding still unmounts cleanly -- while
		// an empty file that only exists in this mount is reported as unsaved.
		m.mu.Unlock()
		return -EIO
	}
	if !h.revisionKnown {
		m.mu.Unlock()
		if err := m.ensureRevision(h); err != nil {
			return errnoFor(err)
		}
		m.mu.Lock()
		if m.files[fh] != h || h.detached {
			m.mu.Unlock()
			return -EIO
		}
	}
	if durable && h.isClean() && h.needsSync && !h.loaded {
		m.mu.Unlock()
		if err := m.ensureLoaded(h); err != nil {
			return errnoFor(err)
		}
		m.mu.Lock()
		if m.files[fh] != h || h.detached {
			m.mu.Unlock()
			return -EIO
		}
	}
	// A watcher may have dropped the just-loaded base while the lock was
	// released. Never turn that invalidation into a zero-filled durable save.
	if durable && h.isClean() && h.needsSync && !h.loaded {
		m.mu.Unlock()
		return -EIO
	}
	snapshot, err := m.snapshotLocked(h)
	if err != nil {
		m.mu.Unlock()
		return -EIO
	}
	defer snapshot.close()
	if h.detached {
		m.mu.Unlock()
		return -EIO
	}
	if !h.fullSnapshot && h.dirtyEnd > h.dirtyStart {
		snapshot.patch = &proto.PatchRange{Offset: h.dirtyStart, Length: h.dirtyEnd - h.dirtyStart}
	}
	path, version := h.path, h.version
	expected, known := h.revision, h.revisionKnown
	c := m.caller
	// The watcher and the data connection deliver independently. Remember
	// which view this upload started in, including a possible tombstone.
	before, hadEvent := m.events[path]
	baseIndex := m.metadata
	m.mu.Unlock()

	operation := newCommitID(h.owner, expected, snapshot.revision, durable)
	var cleanup func()
	if _, ok := c.(commitBackend); ok && known && m.opts.RecoveryDir != "" {
		cleanup, err = stageCommit(m.opts.RecoveryDir, path, operation, snapshot)
		if err != nil {
			log.Printf("mount: cannot journal %s: %v", path, err)
			return -EIO
		}
	}
	started := time.Now()
	var committed proto.NodeJSON
	if versioned, ok := c.(interface {
		PutConditionalResult(string, io.Reader, bool, string, uint64) (proto.NodeJSON, error)
	}); ok {
		if !known {
			return -EIO
		}
		handled := false
		if backend, ok := c.(commitBackend); ok {
			committed, handled, err = m.publishSnapshot(backend, h, path, snapshot, operation)
		}
		if appender, ok := c.(appendBackend); !handled && err == nil && ok {
			if suffix, n := snapshot.appendSuffix(expected); suffix != nil {
				committed, handled, err = appender.AppendConditional(path, suffix, durable, expected, snapshot.revision, h.owner)
				if handled && err == nil {
					m.metrics.appendSaved.Add(uint64(n))
				}
			}
		}
		if !handled && err == nil {
			committed, err = versioned.PutConditionalResult(path, snapshot.reader, durable, expected, h.owner)
		}
	} else if versioned, ok := c.(VersionedBackend); ok {
		if !known {
			return -EIO
		}
		err = versioned.PutConditional(path, snapshot.reader, durable, expected)
	} else {
		err = c.Put(path, snapshot.reader, durable)
	}
	took := time.Since(started)
	if err != nil {
		if cleanup != nil {
			m.mu.Lock()
			old := h.journalCleanup
			h.journalCleanup = cleanup
			m.mu.Unlock()
			if old != nil {
				old()
			}
		}
		log.Printf("mount: flush %s bytes=%d took=%s failed: %v", path, snapshot.size, took, err)
		return errnoFor(err)
	}
	if cleanup != nil {
		cleanup()
	}
	revision := snapshot.revision
	log.Printf("mount: flush %s bytes=%d took=%s", path, snapshot.size, took)
	// The name now holds these bytes. Any chunk cached for it describes the
	// file as it was, including chunks another handle fetched before this
	// flush, so the whole path is invalidated rather than just this handle.
	m.cache.invalidate(path)

	m.mu.Lock()
	defer m.mu.Unlock()
	if h.detached {
		return -EIO
	}
	var committedID uint64
	current, hasEvent := m.events[path]
	changed := hadEvent != hasEvent || before != current
	if baseIndex != m.metadata && !hasEvent && m.metadata != nil {
		current, hasEvent = m.metadata.Lookup("tree", strings.TrimPrefix(path, "/"))
		current.Path = path
		changed = true
	}
	superseded := m.deletedAncestorLocked(path) || changed && (!hasEvent || current.Kind != node.KindFile)
	if committed.Mtime != 0 {
		n := node.Node{Path: path, Kind: node.KindFile, Size: committed.Size, Mode: committed.Mode, Mtime: committed.Mtime, Nlink: committed.Nlink, Ino: committed.Ino, Dev: committed.Dev, Ctime: committed.Ctime, Uid: committed.Uid, Gid: committed.Gid, NoUnixOwner: committed.NoUnixOwner}
		// A reply confirms our bytes reached the owner. It must not roll
		// back a newer event, or recreate an entry already removed there.
		superseded = superseded || (changed && olderAttributes(n, current))
		if !superseded {
			if m.localCommits == nil {
				m.localCommits = map[string]node.Node{}
			}
			if committed.Ino != 0 {
				committedID = statFor(n).DriverIno
			}
			m.localCommits[path] = n
			m.events[path] = n
			m.replicaApplyLocked(n)
		}
	}
	// The handle is looked up again rather than reused: it can have been released
	// and reallocated while the upload was in flight, and marking a different
	// handle clean would be worse than doing nothing.
	if h2, ok := m.files[fh]; ok {
		if committedID != 0 {
			h2.committedIno = committedID
		}
		h2.revision, h2.revisionKnown = revision, true
		// Preserve a later reader's base. Even a superseded save still
		// needs a guard if the editor never read before writing.
		if known && revision != "" {
			if _, observed := m.observedLocked(path); !superseded || !observed {
				m.rememberBaseLocked(path, revision)
			}
		}
		h2.markFlushed(version)
		h2.needsSync = !durable
		if superseded {
			// The watch has already refreshed other clean readers. Do not
			// republish a pending body, file ID or directory entry either.
			if hasEvent && current.Kind == node.KindFile && !m.deletedAncestorLocked(path) {
				h2.refreshClean(current)
			}
			if !h2.isClean() {
				h2.conflict = true
			}
			return 0
		}
		_, versioned := c.(VersionedBackend)
		for otherFH, other := range m.files {
			if other.detached || otherFH == fh || other.path != path {
				continue
			}
			if !other.isClean() {
				other.conflict = true
				continue
			}
			ownTruncate := h.truncateOwner == otherFH && other.revision == expected
			staleWriter := other.revisionKnown && other.revision != revision && !ownTruncate
			if versioned && (other.readOnly || staleWriter) {
				// A clean writer is still based on the version it opened. A
				// sibling's save may refresh reads, never its write precondition.
				other.refreshClean(node.Node{Kind: node.KindFile, Size: snapshot.size, Nlink: committed.Nlink})
				other.needsSync = false
			} else {
				discardSpool(other.spool)
				other.spool = nil
				other.writes = map[int64][]byte{}
				other.loaded = (snapshot.body != nil && other.spoolDir == "") || snapshot.size == 0
				// A SETATTR truncate may have committed via a second handle.
				other.committedIno = committedID
				other.revision, other.revisionKnown = revision, true
				other.needsSync = !durable
				if snapshot.body != nil && other.spoolDir == "" {
					other.writes[0] = snapshot.body
				}
				other.size = snapshot.size
				other.contentSize = other.size
			}
		}
	}
	// A pending path's owner body is the last whole-file upload. Keeping it lets
	// the kernel revalidate the new name immediately after Windows has accepted
	// the write, without waiting for the client's watcher round trip; the entry
	// is dropped when the watcher finally reports the path.
	if _, pending := m.pendingPaths[path]; pending {
		if snapshot.body != nil && h.spoolDir == "" {
			m.pendingContent[path] = snapshot.body
		} else {
			delete(m.pendingContent, path)
			m.pendingUploaded[path] = snapshot.size
		}
	}
	// The file's size and mtime are new, and its parent listing carries them.
	// Patch that one entry rather than dropping the directory: a save must not
	// cost the next Readdir a whole-directory refetch. A name the listing does
	// not know yet is left to the pending overlay, which carries the size the
	// upload just gave it.
	if committed.Mtime != 0 {
		m.directories.applyListingEvents([]node.Node{m.events[path]}, nil)
	} else {
		m.directories.updateListingChild(path, snapshot.size, time.Now().UnixNano())
	}
	return 0
}

// pendingCreateNeedsUploadLocked reports whether a clean file handle is the
// create of a name the owner has not been told about yet.
//
// The caller holds FS.mu. A name is pending exactly while this mount created
// it and the owning client's watcher has not pushed it back; a body in
// pendingContent means a previous flush already sent it, so there is nothing
// left to do.
func (m *FS) pendingCreateNeedsUploadLocked(h *openFile) bool {
	if h.kind != node.KindFile {
		return false
	}
	if kind, ok := m.pendingPaths[h.path]; !ok || kind != node.KindFile {
		return false
	}
	if _, uploaded := m.pendingContent[h.path]; uploaded {
		return false
	}
	if _, uploaded := m.pendingUploaded[h.path]; uploaded {
		return false
	}
	for _, other := range m.files {
		if !other.detached && other.path == h.path && !other.isClean() {
			return false
		}
	}
	return true
}

// flushPath uploads every dirty handle whose path is this one.
//
// It exists for the operations that replace or remove a path: a rename or an
// unlink has to get the content out before the name it was opened under
// disappears, and more than one handle can be open on the same path.
func (m *FS) flushPath(path string) int {
	m.mu.Lock()
	fhs := make([]uint64, 0, len(m.files))
	for fh, h := range m.files {
		if !h.detached && h.path == path && !h.isClean() {
			fhs = append(fhs, fh)
		}
	}
	m.mu.Unlock()

	code := 0
	for _, fh := range fhs {
		if c := m.flush(fh); c != 0 && code == 0 {
			code = c
		}
	}
	return code
}

// flushAll uploads every dirty handle, and reports how many could not be.
//
// It is what an unmount or a lost connection runs. A count is returned rather
// than a bare errno because losing a connection can leave several handles with
// content that never landed, and the caller has to put that in the log: silence
// here is a save that vanished.
func (m *FS) flushAll() int {
	m.mu.Lock()
	fhs := make([]uint64, 0, len(m.files))
	for fh, h := range m.files {
		if !h.isClean() {
			fhs = append(fhs, fh)
		}
	}
	m.mu.Unlock()

	failed := 0
	for _, fh := range fhs {
		if m.flush(fh) != 0 {
			failed++
		}
	}
	return failed
}

// flushAllHandles is flushAll for the unmount path, and it is the version that
// says what was lost.
//
// An unmount is a chance to save rather than a crash, so every dirty handle gets
// one final attempt. flushAll reports a count, which is the right shape for a
// caller that wants to decide something; this caller wants to tell the user, so it
// reports each failure by handle instead. Silence here would be an edit that
// vanished with no record of it.
func (m *FS) flushAllHandles() {
	m.mu.Lock()
	fhs := make([]uint64, 0, len(m.files))
	for fh, h := range m.files {
		if !h.isClean() {
			fhs = append(fhs, fh)
		}
	}
	m.mu.Unlock()

	for _, fh := range fhs {
		if code := m.flush(fh); code != 0 {
			if err := m.preserveFailedClose(fh); err != nil {
				log.Printf("mount: unsaved recovery for handle %d failed: %v", fh, err)
			}
			log.Printf("mount: flushing handle %d on unmount failed (%d); the "+
				"owner did not accept the last write", fh, code)
		}
	}
}

// write records a write at off. It returns 0 or -ENOSPC; it never truncates.
//
// The refusal is the point of the function. The wire carries whole files, so
// this buffer is what will eventually be sent; dropping the tail of it to fit a
// limit would mean a file that saves without error and is quietly missing its
// end. Reporting ENOSPC instead makes the writer see the failure.
func (o *openFile) write(off int64, data []byte) int {
	if o.storageErr != nil {
		return -EIO
	}
	if off < 0 {
		return -EINVAL
	}
	// The limit is checked before anything is recorded, so a refusal leaves the
	// previous content and size exactly as they were.
	if code := o.reserveFor(off, len(data)); code != 0 {
		return code
	}
	// Track a conservative envelope of modified bytes. A truncate or an
	// unknown base forces a complete upload. The owner still verifies both
	// full revisions before publishing the reconstructed file.
	lo, hi := off, off+int64(len(data))
	if o.isClean() && off == 0 && hi == o.size && hi >= 1024 && hi <= cacheBlock && o.spool == nil {
		if old := o.writes[0]; len(old) == len(data) && contentRevision(old) == o.revision {
			for lo < hi && old[lo] == data[lo] {
				lo++
			}
			for hi > lo && old[hi-1] == data[hi-1] {
				hi--
			}
		}
	}
	if hi > lo {
		if o.dirtyEnd == 0 {
			o.dirtyStart = lo
		} else {
			o.dirtyStart = min(lo, o.dirtyStart)
		}
		o.dirtyEnd = max(hi, o.dirtyEnd)
	}
	if o.spool != nil {
		if _, err := o.spool.WriteAt(data, off); err != nil {
			o.storageErr = err
			o.markDirty()
			return -ENOSPC
		}
	} else {
		o.splice(off, data)
	}
	if end := off + int64(len(data)); end > o.size {
		o.size = end
	}
	o.markDirty()
	return 0
}

// reserveFor reports whether a write of n bytes at off fits in the limit.
//
// The number compared is the footprint the handle would have after the write,
// not the bytes held plus the bytes written. A write landing on bytes the handle
// already holds replaces them rather than adding to them, so the naive sum would
// refuse an ordinary overwrite: an editor rewriting a 8 MiB file in place would
// hit ENOSPC on bytes it is replacing, not growing.
func (o *openFile) reserveFor(off int64, n int) int {
	if off < 0 || off > int64(o.writeLimit) || int64(n) > int64(o.writeLimit)-off || (o.spool == nil && o.footprintAfterSplice(off, n) > o.writeLimit) {
		return -ENOSPC
	}
	return 0
}

// footprintAfterSplice is how many bytes the handle would hold if a write of n
// bytes at off were applied.
//
// It is heldBytes plus the new bytes, less whatever of the new range already
// exists. The two ranges are subtracted piecewise rather than by whole intervals
// because a write may cover part of an interval at either end.
func (o *openFile) footprintAfterSplice(off int64, n int) int {
	start := off
	end := off + int64(n)
	overwritten := 0
	for s, d := range o.writes {
		// Intersection of [s, s+len(d)) with [start, end).
		lo, hi := s, s+int64(len(d))
		if lo < start {
			lo = start
		}
		if hi > end {
			hi = end
		}
		if hi > lo {
			overwritten += int(hi - lo)
		}
	}
	return o.heldBytes() + n - overwritten
}

// splice applies a write to the interval map, preserving every byte the write
// does not cover.
//
// The map holds non-overlapping intervals keyed by start offset, and a write is
// merged into it by splitting whatever it crosses. The bytes that matter are the
// ones on either side of the new write: a shorter write landing inside a longer
// one must leave the tails of the longer one in place, because that is what the
// platform does. Measured on this machine, write(0,"abcdef") then write(2,"XY")
// reads back "abXYef", with "ef" surviving from the first write.
//
// The obvious implementation -- keeping a run per write under its own offset and
// having content() copy each run up to its own length -- silently drops "ef",
// because a run has no way to say "preserve whatever extends past me". Storing
// intervals rather than per-call runs is what makes the correct answer the
// natural one: the write is applied to the file, not appended to a log of calls.
//
// A write must be contiguous over the interval it declares, so a caller that
// wants to leave a hole writes zeros for it rather than issuing two runs. That is
// what cgofuse does.
func (o *openFile) splice(off int64, data []byte) {
	start := off
	end := off + int64(len(data))
	if len(o.writes) == 1 {
		if current, ok := o.writes[0]; ok && off == int64(len(current)) {
			needed := len(current) + len(data)
			if needed > cap(current) {
				capacity := max(needed, 2*cap(current))
				if capacity > o.writeLimit {
					capacity = o.writeLimit
				}
				grown := make([]byte, len(current), capacity)
				copy(grown, current)
				current = grown
			}
			o.writes[0] = append(current, data...)
			return
		}
	}
	next := make(map[int64][]byte, len(o.writes)+2)
	for s, d := range o.writes {
		e := s + int64(len(d))
		switch {
		case e <= start || s >= end:
			// Disjoint: keep it whole. Adjacency (e == start or s == end) also
			// lands here, which is right -- neighbouring intervals do not
			// overlap, and keeping them separate is harmless because content()
			// reproduces them in any order and they share no bytes.
			next[s] = d
		case s < start && e > end:
			// The write lands strictly inside this interval, so it splits it in
			// two. Both halves are copies: assigning subslices would leave two
			// map entries sharing one backing array, and a later write through
			// either could then be visible through the other.
			left := make([]byte, start-s)
			copy(left, d[:start-s])
			next[s] = left
			right := make([]byte, e-end)
			copy(right, d[end-s:])
			next[end] = right
		case s < start:
			// Overlaps the write's beginning and ends within it: keep the head.
			keep := make([]byte, start-s)
			copy(keep, d[:start-s])
			next[s] = keep
		case e > end:
			// Overlaps the write's end and starts within it: keep the tail, at
			// its own offset, which is where those bytes really live.
			keep := make([]byte, e-end)
			copy(keep, d[end-s:])
			next[end] = keep
		default:
			// Fully covered by the write, so those bytes are gone.
		}
	}
	next[start] = append([]byte(nil), data...)
	o.writes = next
}

// heldBytes is the number of bytes the handle holds, which is what writeLimit
// bounds.
//
// Counting the map rather than tracking a running total keeps the figure honest
// by construction: it is derived from the intervals that actually exist, so it
// cannot drift out of step with them. It is cheap because the interval map only
// ever holds a handful of entries -- one per disjoint piece a write has carved
// it into.
func (o *openFile) heldBytes() int {
	n := 0
	for _, d := range o.writes {
		n += len(d)
	}
	return n
}

// truncateTo sets the handle's size, dropping any held bytes past the new end.
func (o *openFile) truncateTo(size int64) int {
	if o.storageErr != nil {
		return -EIO
	}
	if size < 0 {
		return -EINVAL
	}
	if size > int64(o.writeLimit) {
		return -ENOSPC
	}
	o.fullSnapshot = true
	if o.spool != nil {
		if err := o.spool.Truncate(size); err != nil {
			return -ENOSPC
		}
		o.size = size
		o.loaded = true
		o.markDirty()
		return 0
	}
	o.size = size
	// Everything at or past the new end stops existing, and a run that straddles
	// the end keeps only the part before it. The kept bytes must be copied: the
	// run's slice belongs to the map and reslicing it would leave the truncated
	// bytes reachable and mutable through the shorter slice's capacity.
	for off, data := range o.writes {
		if off >= size {
			delete(o.writes, off)
			continue
		}
		if off+int64(len(data)) > size {
			keep := make([]byte, size-off)
			copy(keep, data)
			o.writes[off] = keep
		}
	}
	if size == 0 {
		// An empty file is complete however it got here. Saying so is what
		// stops the next write from reading the owner's file: there is nothing
		// left to preserve.
		o.loaded = true
	}
	o.markDirty()
	return 0
}

// content materialises the current bytes of the handle: the held intervals
// applied over a zero-filled buffer of the handle's size. Sparse regions are
// zeros, which is what a filesystem guarantees for a hole.
//
// Because splice keeps the intervals non-overlapping and keyed by start offset,
// this is a plain scatter and the map can be walked in any order. Nothing here
// has to resolve a conflict, which is the point: the merging happened when the
// write arrived, while the surrounding bytes were still available to preserve.
func (o *openFile) content() []byte {
	out := make([]byte, o.size)
	if o.spool != nil {
		_, _ = o.spool.ReadAt(out, 0)
		return out
	}
	for off, data := range o.writes {
		if off >= int64(len(out)) {
			continue
		}
		copy(out[off:], data)
	}
	return out
}
