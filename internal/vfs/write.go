package vfs

import (
	"github.com/ispengya/peerfold/internal/node"
)

// ---------------------------------------------------------------- the write path

// Create opens a path for writing, making a handle whether or not the file
// already exists.
//
// It is the read-write open, so an existing file is opened rather than refused:
// cgofuse calls Create for O_CREAT on a path that may already be there, and
// answering EEXIST would break every ordinary save. The handle starts empty and
// clean, which is what a freshly opened file is.
//
// A symlink at the path is refused with ELOOP, the same as everywhere else. A
// directory is EISDIR, because a writable handle on a directory would have to
// answer writes that have no meaning.
// pendingCreate reports whether a handle is currently open at the path but the
// index does not know the file yet.
//
// It is used only by the adapter's immediate post-create attribute query. The
// wire is authoritative for every other lookup, so a stale pending handle must
// not answer ordinary reads, opens, or listings.
func (m *FS) pendingCreate(path string) bool {
	cleaned, err := Clean(path)
	if err != nil {
		return false
	}
	if m.offline() {
		return false
	}
	m.mu.Lock()
	if _, pending := m.pendingPaths[cleaned]; pending {
		m.mu.Unlock()
		return true
	}
	var open bool
	for _, h := range m.files {
		if h.path == cleaned {
			open = true
			break
		}
	}
	m.mu.Unlock()
	if open {
		// An open handle makes the immediate post-open attribute query the owner's
		// authoritative answer rather than a stale negative lookup. This is the
		// same window as a newly created name, and the adapter uses it only for
		// the one callback WinFsp issues immediately after Create/Open.
		return true
	}
	return false
}

func (m *FS) Create(path string, mode uint32, access int) (uint64, int) {
	if m.offline() {
		return 0, -EIO
	}
	cleaned, err := Clean(path)
	if err != nil {
		return 0, -EINVAL
	}
	// A directory opened through the file-open callback must be refused before
	// cgofuse writes a handle into WinFsp's per-open context. Opendir owns
	// directory handles; Open must not invent one.
	if m.pendingDirectory(cleaned) && m.isDirPath(cleaned) {
		return 0, -EISDIR
	}
	// The parent lookup enforces the shape of the path: a missing parent is
	// ENOENT and a parent that is a file is ENOTDIR. It runs first so a refused
	// create leaves no handle behind, and the base name is not used here because
	// Create allows the name to be taken or free.
	if _, _, code := m.lookupParent(cleaned); code != 0 {
		return 0, code
	}
	// The whole path is then resolved, because lookupParent sees only the parent:
	// a symlink or a directory at the *leaf* is invisible to it. This is the same
	// call the open and read paths make, so the refusals agree.
	//
	// The lookup cannot move after the lock. It lists through the caller, and
	// holding the mount's lock while waiting on the wire is the deadlock this
	// package avoids everywhere else.
	existing, lookupCode := m.lookup(cleaned)
	if lookupCode == -ELOOP {
		return 0, -ELOOP
	}
	if lookupCode == 0 && existing.Kind == node.KindDir {
		return 0, -EISDIR
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	fh := m.newHandleLocked(cleaned, node.KindFile)
	h, _ := m.files[fh]
	h.readOnly = access != OReadWrite
	if lookupCode != 0 {
		// The name is not in the index: this is a create, and the new name is
		// pending until the owning client reports it back. Windows revalidates
		// it through the mount before that push arrives, and an ENOENT there
		// makes the open the caller just performed appear not to exist.
		m.pendingPaths[cleaned] = node.KindFile
		// A zero-byte file is a file, so its create still has to reach the
		// owner even when the caller writes nothing. The handle stays clean --
		// there is no content to flush -- and flush sends the empty body once
		// for a pending create that has not been uploaded. The empty buffer is
		// the complete content, so no read is needed before the first write.
		h.loaded = true
	}
	if lookupCode == 0 {
		// The file is already there. The index's size is recorded as both the
		// current length and the pre-modification length, so a later truncation
		// can tell whether this handle's buffer actually holds the file.
		h.size = existing.Size
		h.contentSize = existing.Size
		h.loaded = existing.Size == 0
	}
	if body, ok := m.pendingContent[cleaned]; ok {
		// A pending name can be reopened before the watcher catches up. Carry
		// the last uploaded body into the new handle so a later partial write
		// does not become the whole file. This is a load rather than a mutation:
		// the handle stays clean until the caller writes.
		h.writes[0] = append([]byte(nil), body...)
		h.size = int64(len(body))
		h.contentSize = int64(len(body))
		h.dirtyVersion = h.version
		h.loaded = true
	}
	// A tombstone from an earlier delete must not shadow a name the caller is
	// creating again before the owner's event arrives.
	delete(m.events, cleaned)
	// The parent listing is deliberately kept. A name this mount creates is
	// visible through pendingPaths to lookup and through the pending overlay to
	// Readdir, and the owner's event upserts it into the cached listing when it
	// arrives. Dropping the parent here would make the first refresh after
	// every create refetch the whole directory -- which is what a copy of many
	// files did, one round trip per create.
	m.directories.forgetListing(cleaned)
	return fh, 0
}

// Write records a write on a handle and returns how many bytes it took.
//
// A write to a path with no handle -- which cgofuse can deliver after a
// connection was replaced -- is applied through a temporary handle that is
// flushed and released straight away, so the write still lands. It is not
// recorded anywhere afterwards, because there is no handle to record it on.
//
// A handle opened read-only is refused with EBADF rather than being silently
// allowed to write. The kernel enforces this itself, but the mount is where the
// mode is known, and honouring it makes the read-only open mean something.
func (m *FS) Write(path string, buf []byte, off int64, fh uint64) int {
	if off < 0 {
		return -EINVAL
	}
	if len(buf) == 0 {
		// The kernel issues these. A success, not an error, and nothing to
		// record: an editor looping on a zero-length write must not cause an
		// upload per call.
		return 0
	}
	if m.offline() {
		// A write with a handle could be recorded locally and refused later, but
		// refusing it now is the honest answer: the content cannot reach the
		// owner while the connection is gone, and a write that appears to
		// succeed and is then dropped at disconnect is the silent-loss failure
		// the whole flush table exists to prevent. The empty-write case above
		// stays a success because it writes nothing.
		return -EIO
	}

	m.mu.Lock()
	h, ok := m.files[fh]
	if !ok {
		m.mu.Unlock()
		// A path-form write on a name whose index entry has not caught up still
		// has to become a whole-file upload. writeThroughPath handles that via
		// the pending table, so the fallback is reached below without holding
		// the handle lock.
		if fh != noHandle {
			return m.writeThroughPath(path, buf, off)
		}
		return -EBADF
	}
	if h.kind == node.KindDir {
		m.mu.Unlock()
		return -EISDIR
	}
	if h.readOnly {
		m.mu.Unlock()
		return -EBADF
	}
	// A first write to a handle that has never seen the file's bytes must load
	// them first. Without this, writing two bytes in the middle of an existing
	// file uploads those two bytes on a zero-filled buffer of the right length,
	// silently erasing everything else. The load is outside the lock: it is a
	// sequence of wire reads, and holding the mount's lock across it would stop
	// every other operation.
	//
	// A write that covers the whole existing file is the exception: there are
	// no untouched bytes to preserve, so a tool that rewrites a large file in
	// one go does not have to fetch the copy it is replacing.
	if !h.loaded && off == 0 && int64(len(buf)) >= h.size {
		h.loaded = true
	}
	if !h.loaded {
		m.mu.Unlock()
		if err := m.ensureLoaded(h); err != nil {
			return errnoFor(err)
		}
		m.mu.Lock()
		h, ok = m.files[fh]
		if !ok {
			m.mu.Unlock()
			return -EBADF
		}
		if h.kind == node.KindDir {
			m.mu.Unlock()
			return -EISDIR
		}
		if h.readOnly {
			m.mu.Unlock()
			return -EBADF
		}
	}
	// The handle records a write as a status, where zero means it was taken. The
	// interface this method implements wants a byte count instead, so the two are
	// converted here rather than making the handle carry both meanings: a handle
	// status of zero and a byte count of zero are different answers, and a caller
	// that confused them would report every successful write as a no-op.
	code := h.write(off, buf)
	m.mu.Unlock()
	if code != 0 {
		return code
	}
	return len(buf)
}

// writeThroughPath applies one write with no open handle to record it on.
//
// The handle is loaded with the owner's current content first. Without that the
// write would be the whole of the file as far as the upload is concerned, and a
// one-byte write at the end of a large file would replace it with one byte. The
// load reads the whole file, so this path is expensive; the kernel normally
// pairs a write with an earlier open, and this exists so that it cannot silently
// corrupt a file when it does not.
func (m *FS) writeThroughPath(path string, buf []byte, off int64) int {
	cleaned, err := Clean(path)
	if err != nil {
		return -EINVAL
	}
	n, code := m.lookup(cleaned)
	if code != 0 {
		if body, ok := m.pendingContentSnapshot(cleaned); ok {
			// The watcher has not delivered the index entry yet, but this
			// mount already uploaded the whole file. The body is the truth for
			// this write-through window, so use it instead of failing ENOENT.
			n = node.Node{Path: cleaned, Kind: node.KindFile, Size: int64(len(body))}
			code = 0
		} else {
			return code
		}
	}
	if n.Kind == node.KindDir {
		return -EISDIR
	}

	m.mu.Lock()
	fh := m.newHandleLocked(cleaned, n.Kind)
	h, _ := m.files[fh]
	h.size = n.Size
	h.contentSize = n.Size
	_, pending := m.pendingPaths[cleaned]
	if body, ok := m.pendingContent[cleaned]; ok {
		// A pending path's owner body, if any, is already known from the last
		// upload. Seeding from it keeps the next whole-file write bounded to
		// the bytes this mount just wrote instead of replacing the file with
		// only the new range.
		h.writes[0] = append([]byte(nil), body...)
		h.size = int64(len(body))
		h.contentSize = int64(len(body))
		// The buffer now carries the owner's bytes. It is a load, not a
		// mutation, so the handle stays clean until the caller writes.
		h.dirtyVersion = h.version
		h.loaded = true
	} else if pending {
		// A pending name with no uploaded body is a file this mount created and
		// has not flushed. Its complete content is empty.
		h.loaded = true
	}
	m.mu.Unlock()
	// The owner's bytes are loaded so a partial write does not become the whole
	// file. A name this mount just created has no owner bytes to load -- the
	// read would fail -- and the empty buffer it would leave behind is exactly
	// the truth: the write below is the whole of the file.
	if err := m.ensureLoaded(h); err != nil {
		m.mu.Lock()
		m.closeHandle(fh)
		m.mu.Unlock()
		return errnoFor(err)
	}

	m.mu.Lock()
	code = h.write(off, buf)
	m.mu.Unlock()

	if code != 0 {
		m.mu.Lock()
		m.closeHandle(fh)
		m.mu.Unlock()
		return code
	}
	flushed := m.flush(fh)
	m.mu.Lock()
	m.closeHandle(fh)
	m.mu.Unlock()
	if flushed != 0 {
		return flushed
	}
	return len(buf)
}

// loadContent fills a handle's buffer with the owner's current content, so that
// a partial write does not become the whole file.
//
// It is what makes Read-modify-Write correct in the two path-form operations: a
// write of one byte at the end of a large file must upload the whole file with
// that byte changed, not the one byte.
//
// A file the index believed was empty is allowed to be non-empty on the owner,
// which is what a stale index looks like; that is trusted and seeded.
//
// Any other failure leaves the buffer empty, which would make the write that
// follows replace the file with itself. An error from a caller that answered at
// least partly is treated as a success for that reason: the partial content is
// closer to the truth than zeros. A caller that failed outright is reported, so
// the caller of this function can refuse the operation rather than destroy the
// file.
func (m *FS) loadContent(h *openFile) error {
	body, _, err := m.readPath(h.path)
	if err != nil && len(body) == 0 {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if h.loaded {
		// A concurrent load, a truncation, or a rename completed while these
		// bytes were on the wire. That state is newer than what was read, and
		// installing this copy would overwrite it.
		return nil
	}
	if len(body) > 0 {
		h.writes[0] = append([]byte(nil), body...)
		h.size = int64(len(body))
	}
	h.loaded = true
	// Filling the buffer from the owner is not a mutation, so it does not mark
	// the handle dirty. The write or truncation that follows does.
	return nil
}

// ensureLoaded gives a handle the file's complete content before its first
// mutation, without holding FS.mu across the wire.
//
// It is the guard that makes a partial write safe: content() fills any gap with
// zeros, so a handle that only holds the bytes just written would publish zeros
// over everything the write did not cover. A handle whose size is zero needs
// nothing fetched -- empty is complete -- and is simply marked loaded.
//
// loadMu collapses concurrent first writes on one handle into one load. The
// second caller waits, then finds loaded set and writes into the buffer the
// first one installed.
func (m *FS) ensureLoaded(h *openFile) error {
	m.mu.Lock()
	if h.loaded || h.size == 0 {
		h.loaded = true
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()

	m.loadMu.Lock()
	defer m.loadMu.Unlock()

	m.mu.Lock()
	if h.loaded || h.size == 0 {
		h.loaded = true
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()
	return m.loadContent(h)
}

// readPath reads a whole file from the owner, without holding the mount's lock.
//
// The chunk size bounds each wire request, so a large file is a sequence of
// bounded reads rather than one unbounded allocation on the far side. n is always
// positive: the wire's Read treats a negative count as "to the end" and a zero
// count as an empty result rather than an error, so forwarding -1 would work by
// accident and forwarding 0 would silently return nothing.
func (m *FS) readPath(path string) ([]byte, int64, error) {
	var out []byte
	var off int64
	unit := m.readChunk()
	for {
		chunk, err := m.call().Read(path, off, unit)
		if err != nil {
			if len(out) > 0 {
				// A partial read is worth more than none: it is at least the
				// file's beginning.
				return out, int64(len(out)), nil
			}
			return nil, 0, err
		}
		if len(chunk) == 0 {
			return out, int64(len(out)), nil
		}
		out = append(out, chunk...)
		off += int64(len(chunk))
		if len(chunk) < unit {
			return out, int64(len(out)), nil
		}
	}
}

// Truncate sets the file's length.
//
// Through a handle it is a content mutation and the handle stays dirty until a
// flush, because the new length is content. Without a handle the file's current
// bytes are read first and the result is uploaded straight away -- truncating a
// file to zero on a path must actually empty it, and truncating it to a length
// below its size must actually cut it.
func (m *FS) Truncate(path string, size int64, fh uint64) int {
	if size < 0 {
		return -EINVAL
	}

	m.mu.Lock()
	h, ok := m.files[fh]
	if ok {
		clean := h.isClean()
		loaded := h.loaded
		m.mu.Unlock()

		if clean && size > 0 && !loaded {
			// Truncating to a non-zero length means "this content, shortened".
			// Cutting a buffer that never had the file in it would lose the bytes
			// the new length keeps, so they are fetched first.
			//
			// Truncating to zero is deliberately excluded: there is nothing to
			// preserve, and fetching a whole file only to discard it is exactly
			// what opening a large file with O_TRUNC used to do.
			//
			// The load happens outside the mount's lock: reading a large file
			// while holding it would stop every other operation for the length of
			// the read, including the ones that would notice a dead connection.
			if err := m.ensureLoaded(h); err != nil {
				return errnoFor(err)
			}
		}

		m.mu.Lock()
		h, ok = m.files[fh]
		if !ok {
			m.mu.Unlock()
			return -EBADF
		}
		n := h.truncateTo(size)
		m.mu.Unlock()
		return n
	}
	m.mu.Unlock()

	cleaned, err := Clean(path)
	if err != nil {
		return -EINVAL
	}
	n, code := m.lookup(cleaned)
	if code != 0 {
		return code
	}
	if n.Kind == node.KindDir {
		return -EISDIR
	}

	m.mu.Lock()
	tmp := m.newHandleLocked(cleaned, n.Kind)
	th, _ := m.files[tmp]
	th.size = n.Size
	th.contentSize = n.Size
	m.mu.Unlock()

	// Truncating to zero needs no bytes at all. Anything longer keeps a prefix
	// of the current content, so it has to be fetched first.
	if size > 0 {
		if err := m.ensureLoaded(th); err != nil {
			m.mu.Lock()
			m.closeHandle(tmp)
			m.mu.Unlock()
			return errnoFor(err)
		}
	}

	m.mu.Lock()
	res := th.truncateTo(size)
	m.mu.Unlock()

	if res < 0 {
		m.mu.Lock()
		m.closeHandle(tmp)
		m.mu.Unlock()
		return res
	}
	code = m.flush(tmp)
	m.mu.Lock()
	m.closeHandle(tmp)
	m.mu.Unlock()
	if code != 0 {
		return code
	}
	return 0
}

// Fsync flushes the handle before returning.
//
// This is the entry that makes the difference between a save that survives a
// power loss and one that reports success having written nothing. Both forms
// flush: the mount cannot write content without also writing metadata, so
// treating datasync as "content may wait" would be a lie.
func (m *FS) Fsync(path string, datasync bool, fh uint64) int {
	// This is the one flush whose result is a durability promise, so it is the
	// one that pays for the owner's fsync. Flush and Release deliberately do
	// not: a build that closes thousands of files should not force thousands of
	// stable-storage barriers.
	return m.flushDurable(fh)
}

// Flush uploads the handle's accumulated writes.
//
// cgofuse calls it on close() of a file descriptor even when the descriptor
// stays open elsewhere, so it is not the last chance -- but it is a chance, and
// it is cheap when the handle is clean.
func (m *FS) Flush(path string, fh uint64) int {
	// A directory handle has no buffered bytes. The sentinel handle WinFsp uses
	// for the directory-open probe must be ignored rather than treated as an
	// unknown file handle, or a later write can be routed through the path
	// fallback before Windows has resolved the new directory.
	if fh == noHandle {
		return 0
	}
	return m.flush(fh)
}

// Release uploads the handle's writes and then forgets the handle.
//
// The handle is freed even when the upload fails. Leaving it in the table would
// leak it for the life of the mount, and the kernel has already finished with
// the descriptor, so a later write could arrive for a handle it believes is
// gone. The failure is still reported, because the content did not land.
func (m *FS) Release(path string, fh uint64) int {
	code := m.flush(fh)

	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.files[fh]
	if !ok {
		// Already released, or never known. Idempotent, per cgofuse.
		return code
	}
	blocked := ""
	if !h.isClean() {
		blocked = h.path
	}
	m.closeHandle(fh)
	if code == 0 && blocked != "" {
		// The flush nominally succeeded but the handle was mutated while the
		// upload was in flight, so its content is not on the owner. Saying so is
		// the difference between a lost save and a reported one.
		return -EIO
	}
	return code
}

// ---------------------------------------------------------------- the namespace

// Mkdir creates a directory.
//
// The name must not already be there, and the answer for that is EEXIST whether
// the name is held by a file or by another directory: the caller's mistake is the
// same in both cases, and POSIX mkdir says EEXIST for both.
//
// A symlink at the name is also a refusal, as ELOOP rather than EEXIST. Both are
// non-zero; ELOOP is more informative, and it is the same answer the rest of the
// mount gives for a symlink.
func (m *FS) Mkdir(path string, mode uint32) int {
	if m.offline() {
		return -EIO
	}
	cleaned, err := Clean(path)
	if err != nil {
		return -EINVAL
	}
	m.mu.Lock()
	_, alreadyPending := m.pendingPaths[cleaned]
	m.mu.Unlock()
	if alreadyPending {
		// The directory was created by this mount and has not been pushed back
		// by its owner yet. A second Mkdir for that name must behave like a
		// repeated create, not like a fresh lookup into a stale index.
		return -EEXIST
	}
	// The parent lookup enforces the shape: a missing parent is ENOENT and a
	// parent that is a file is ENOTDIR.
	if _, _, code := m.lookupParent(cleaned); code != 0 {
		return code
	}
	// The whole path is resolved to find out whether the name is taken.
	// lookupParent sees only the parent, so it cannot answer that.
	if _, code := m.lookup(cleaned); code == 0 {
		return -EEXIST
	} else if code == -ELOOP {
		return -ELOOP
	} else if code != -ENOENT {
		return code
	}
	if err := m.call().Mkdir(cleaned); err != nil {
		return errnoFor(err)
	}
	m.mu.Lock()
	m.pendingPaths[cleaned] = node.KindDir
	delete(m.events, cleaned)
	m.mu.Unlock()
	// A new name has appeared, and the kernel may have cached a negative lookup
	// for it. Invalidating the new path keeps Windows from rejecting the first
	// attribute query or child lookup with a stale "not found".
	if m.invalidatePath != nil {
		m.invalidatePath(cleaned)
	}
	// As with Create, the parent listing stays: the pending table is what makes
	// the new directory visible, and the owner's event patches the listing.
	m.directories.forgetListing(cleaned)
	return 0
}

// kindAt reports the kind of whatever is at a path, including a symlink.
//
// It exists because lookup refuses symlinks with ELOOP, and unlink and rename
// have to be able to see one: removing or moving a link is safe, and it is the
// only way to get rid of one through the mount. Without this, a symlink would be
// permanently undeletable, and every "rm link" would report a loop.
//
// A missing parent or a path deeper than an existing file is reported as absent,
// which is the same narrower-than-POSIX answer lookup gives and the same one the
// index gives.
func (m *FS) kindAt(cleaned string) (node.Kind, bool) {
	if cleaned == "/" {
		return node.KindDir, true
	}
	parent, base, err := SplitParent(cleaned)
	if err != nil {
		return 0, false
	}
	children, err := m.call().List(parent)
	if err != nil {
		return 0, false
	}
	if c, ok := childNamed(children, base); ok {
		return c.Kind, true
	}
	return 0, false
}

// dropHandlesFor forgets every handle on a path and releases its cached chunks.
//
// The caller must hold m.mu. It is what stops a later flush from recreating a
// name the user just removed.
func (m *FS) dropHandlesFor(path string) {
	for fh, h := range m.files {
		if h.path == path {
			m.closeHandle(fh)
		}
	}
}

// Unlink removes a file or a symlink.
//
// A directory is refused: some programs call unlink on one, and success would
// make them believe it is gone. The mount reports EISDIR, which is also what the
// read path uses for a directory.
//
// A dirty open on the path is flushed first. The handle is the only copy of the
// content and the name is about to disappear, so removing it first would drop the
// write entirely.
func (m *FS) Unlink(path string) int {
	if m.offline() {
		return -EIO
	}
	cleaned, err := Clean(path)
	if err != nil {
		return -EINVAL
	}
	if cleaned == "/" {
		return -EPERM
	}
	// The kind is read through kindAt rather than lookup, so that a symlink is
	// visible instead of being refused with ELOOP. The pending table is
	// consulted when the index has no answer: a name this mount just created
	// is a real file until the owning client reports it, and removing it
	// through the wire is the same ENOENT the index would give.
	kind, present := m.kindAt(cleaned)
	if !present {
		m.mu.Lock()
		pendingKind, pending := m.pendingPaths[cleaned]
		m.mu.Unlock()
		if !pending {
			return -ENOENT
		}
		if pendingKind != node.KindFile {
			return -EISDIR
		}
	} else if kind == node.KindDir {
		return -EISDIR
	}
	if code := m.flushPath(cleaned); code != 0 {
		return code
	}
	if err := m.call().Remove(cleaned); err != nil && errnoFor(err) != -ENOENT {
		return errnoFor(err)
	}
	m.mu.Lock()
	m.dropHandlesFor(cleaned)
	// A file this mount created is no longer pending under a name that has
	// been removed. Without this lookup would go on answering for the deleted
	// name until the owning client's watcher reported the removal, which is
	// the exact window the tombstone exists to close.
	delete(m.pendingPaths, cleaned)
	delete(m.pendingContent, cleaned)
	// The owner's watch event arrives a round trip later. Until then the
	// server's index still lists this name, so the tombstone is what keeps
	// lookup and Readdir from bringing it back.
	m.events[cleaned] = node.Node{Path: cleaned, Kind: node.KindDeleted}
	m.mu.Unlock()
	m.cache.invalidate(cleaned)
	m.directories.invalidateListings(cleaned)
	return 0
}

// Rmdir removes an empty directory.
//
// The emptiness check is the index's, not the owner's, so a directory that grew
// on the owner since the last scan can be reported as empty and then refused by
// the owner. That refusal is passed through rather than flattened: the caller
// gets the truth from the layer that has it. The proactive check exists so the
// common case does not cost a round trip.
func (m *FS) Rmdir(path string) int {
	if m.offline() {
		return -EIO
	}
	cleaned, err := Clean(path)
	if err != nil {
		return -EINVAL
	}
	// The root has no parent, so there is nothing to remove it from. This has to
	// come before the lookup, because lookup("/") succeeds by construction.
	if cleaned == "/" {
		return -EPERM
	}
	m.mu.Lock()
	_, pending := m.pendingPaths[cleaned]
	m.mu.Unlock()
	if pending {
		// The directory was created through this mount but has not reached the
		// owner's index yet. Removing it through the wire would be an ENOENT
		// even though the caller is removing the directory it just created.
		if err := m.call().Remove(cleaned); err != nil && errnoFor(err) != -ENOENT {
			return errnoFor(err)
		}
		m.mu.Lock()
		delete(m.pendingPaths, cleaned)
		delete(m.pendingContent, cleaned)
		m.events[cleaned] = node.Node{Path: cleaned, Kind: node.KindDeleted}
		m.mu.Unlock()
		m.cache.invalidate(cleaned)
		m.directories.invalidateListings(cleaned)
		return 0
	}
	n, code := m.lookup(cleaned)
	if code != 0 {
		return code
	}
	if n.Kind != node.KindDir {
		return -ENOTDIR
	}
	children, err := m.call().List(cleaned)
	if err != nil {
		return errnoFor(err)
	}
	if len(children) > 0 {
		return -ENOTEMPTY
	}
	if err := m.call().Remove(cleaned); err != nil {
		return errnoFor(err)
	}
	m.mu.Lock()
	m.events[cleaned] = node.Node{Path: cleaned, Kind: node.KindDeleted}
	m.mu.Unlock()
	m.cache.invalidateTree(cleaned)
	m.directories.invalidateListings(cleaned)
	return 0
}

// Rename moves a name.
//
// The source's dirty handles are flushed before the owner is asked to move
// anything. This is the editor pattern -- write a temporary file, fsync it, rename
// it over the original, often without releasing it first -- and skipping the flush
// leaves the content in memory while the name moves, so the save appears to
// succeed and the file is unchanged (D10).
//
// Handles still open on the source follow the new name, and handles on the target
// are updated too, because the target's name now refers to the source's content:
// a handle that kept the old target bytes would write them back over the
// replacement on its next flush.
func (m *FS) Rename(oldPath, newPath string) int {
	if m.offline() {
		return -EIO
	}
	oldClean, err := Clean(oldPath)
	if err != nil {
		return -EINVAL
	}
	newClean, err := Clean(newPath)
	if err != nil {
		return -EINVAL
	}
	// Neither the root nor a path onto the root has a meaning. The source check
	// cannot rely on lookup, which succeeds for the root by construction.
	if oldClean == "/" || newClean == "/" {
		return -EPERM
	}
	if oldClean == newClean {
		// A move onto itself. POSIX says this is a success and leaves the file
		// alone, so nothing is done and nothing is reported.
		return 0
	}
	// A name created through this mount may not be in the owner's index yet.
	// The editor's temp-file rename arrives in that window, and resolving the
	// source through the wire would report ENOENT even though the caller just
	// created it. The pending table is therefore the authority for a pending
	// source's existence; the wire is asked only when the source is not pending.
	m.mu.Lock()
	sourceKind, sourcePending := m.pendingPaths[oldClean]
	_, sourceFlushed := m.pendingContent[oldClean]
	m.mu.Unlock()
	if !sourcePending {
		if _, present := m.kindAt(oldClean); !present {
			return -ENOENT
		}
	}
	// The destination must be free or a file. A directory is EISDIR: renaming
	// a file onto a directory is a refusal on every filesystem. The lookup
	// below settles whether the name exists at all, and the pending table is
	// consulted too, because a name this mount just created is a real
	// directory until the owning client reports it.
	if n, code := m.lookup(newClean); code == 0 && n.Kind == node.KindDir {
		return -EISDIR
	}
	if _, _, code := m.lookupParent(newClean); code != 0 {
		return code
	}
	// The source's content has to reach the owner before the name does. The
	// target is flushed as well: its bytes are about to be replaced, and a handle
	// still holding them would put them back.
	if code := m.flushPath(oldClean); code != 0 {
		return code
	}
	if code := m.flushPath(newClean); code != 0 {
		return code
	}
	// The wire is authoritative for a name the owner knows. A name in the index
	// is known; a name this mount created becomes known when its create reaches
	// the owner, which for a file is its flush -- and the flushes above have
	// already run. The wire rename is skipped only for a pending file whose
	// flush has not run: an owner that has genuinely never heard the name, where
	// the wire would answer ENOENT and the local move below is the truth.
	sourceOnOwner := !sourcePending || sourceFlushed
	if sourceOnOwner {
		if err := m.call().Rename(oldClean, newClean); err != nil {
			return errnoFor(err)
		}
	}

	// Both paths' handles are updated in one lock acquisition, so a concurrent
	// reader never sees half of the move.
	//
	// A handle on the source keeps its buffer: it holds the very bytes the source
	// name now carries. A handle on the target loses its buffer, because the file
	// it described has just been replaced -- the target's own writes were flushed
	// above, so nothing is lost by discarding them locally, and keeping them would
	// put the old content back on the next flush. Its cached chunks go with the
	// buffer for the same reason: they are the replaced file's bytes.
	//
	// The target handle is left clean rather than marked dirty, so a later read
	// fetches the new file from the owner instead of materialising an empty
	// buffer.
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, h := range m.files {
		switch h.path {
		case oldClean:
			h.path = newClean
			m.cache.bind(h.fh, newClean)
		case newClean:
			h.path = newClean
			h.writes = map[int64][]byte{}
			h.size = 0
			h.contentSize = 0
			h.loaded = true
			h.dirtyVersion = h.version
			h.dirty = false
			m.cache.bind(h.fh, newClean)
		}
	}
	// The bytes under the old name now live under the new one, and the new name
	// may have replaced a different file. Both paths' cached chunks are stale.
	m.cache.invalidate(oldClean)
	m.cache.invalidate(newClean)
	// The source's name now lives at the destination. A destination this mount
	// created keeps its own entry only if it was the one being replaced; a
	// rename onto a free name leaves the destination pending, and dropping it
	// would put the very window this table exists for back in the wrong place.
	if sourcePending {
		m.pendingPaths[newClean] = sourceKind
		if body, ok := m.pendingContent[oldClean]; ok {
			m.pendingContent[newClean] = append([]byte(nil), body...)
		} else {
			delete(m.pendingContent, newClean)
		}
	} else {
		// The source was already in the index, so the destination is now an
		// indexed name. A pending entry the destination carried -- a name this
		// mount created that has just been replaced -- is stale and must go.
		delete(m.pendingPaths, newClean)
		delete(m.pendingContent, newClean)
	}
	delete(m.pendingPaths, oldClean)
	delete(m.pendingContent, oldClean)
	// The old name is gone on the owner, but its event has not arrived; the
	// destination replaces whatever was there, so any tombstone must go.
	m.events[oldClean] = node.Node{Path: oldClean, Kind: node.KindDeleted}
	delete(m.events, newClean)
	m.directories.invalidateListings(oldClean)
	m.directories.invalidateListings(newClean)
	return 0
}
