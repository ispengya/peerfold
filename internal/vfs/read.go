package vfs

import (
	"crypto/sha256"
	"fmt"
	"log"
	"math"
	"sync"
	"time"

	"github.com/ispengya/peerfold/internal/node"
)

// cgofuse's open flags. The core declares them because it does not import the
// library; host.go passes through whatever the platform gave it. Only the write
// bit is ever read.
const (
	// OReadOnly is a read-only open. It is zero, so a handle whose mode was
	// never set reads as read-only rather than accidentally writable.
	OReadOnly = 0

	// OReadWrite is what cgofuse passes for a writable open.
	OReadWrite = 2
)

// Open opens one file and returns a handle.
//
// A directory is EISDIR rather than being opened: Opendir is the other path, and
// a file handle on a directory would have to answer reads that have no meaning.
// The check is on the resolved kind, so a symlink is refused earlier, by lookup,
// with ELOOP.
func (m *FS) Open(path string, mode int) (uint64, int) {
	return m.openFile(path, mode, false)
}

func (m *FS) openFile(path string, mode int, forTruncate bool) (uint64, int) {
	cleaned, err := Clean(path)
	if err != nil {
		return 0, -EINVAL
	}
	// A directory opened through the file-open callback must be refused before
	// cgofuse writes a handle into WinFsp's per-open context. Opendir owns
	// directory handles; Open must not invent one. A pending name this mount
	// just created with Mkdir is a directory even though the index has not
	// caught up, so the pending table is consulted first.
	if m.pendingDirectory(cleaned) {
		return 0, -EISDIR
	}
	// The parent lookup enforces the shape of the path: a missing parent is
	// ENOENT and a parent that is a file is ENOTDIR. lookup's own ENOTDIR only
	// covers the immediate parent, so a path beneath a file further up -- which
	// the index answers ENOENT for -- is caught here instead, and the two agree
	// on the answer: this path sits beneath a file. ENOENT is not refused here:
	// the leaf lookup below settles whether the name exists, and a pending
	// name's parent resolves through the pending table even though the index
	// has not caught up.
	if _, _, code := m.lookupParent(cleaned); code == -ENOTDIR {
		return 0, code
	}
	// The whole path is then resolved, because lookupParent sees only the
	// parent: a symlink or a directory at the *leaf* is invisible to it. This
	// is the same call the create and read paths make, so the refusals agree.
	//
	// The lookup cannot move after the lock. It lists through the caller, and
	// holding the mount's lock while waiting on the wire is the deadlock this
	// package avoids everywhere else.
	n, code := m.lookup(cleaned)
	if code != 0 {
		return 0, code
	}
	if n.Kind == node.KindDir {
		return 0, -EISDIR
	}
	if n.Nlink > 1 && mode == OReadWrite {
		return 0, -EOPNOTSUPP
	}
	m.mu.Lock()
	fh := m.newHandleLocked(cleaned, n.Kind)
	h, _ := m.files[fh]
	h.linked = n.Nlink > 1
	// The size is seeded from the index so a read of a file that is never written
	// still knows where the end is without asking the owner. contentSize records
	// the same number as the pre-modification length, which is what the truncate
	// path needs to decide whether the buffer holds the file.
	h.size = n.Size
	h.contentSize = n.Size
	// An empty file's complete content is already in the (empty) buffer. A
	// non-empty one has to be fetched before its first write, or the bytes the
	// write does not cover would be published as zeros.
	h.loaded = n.Size == 0
	// Anything that is not the read-write open is treated as read-only. O_WRONLY
	// is a separate flag value in POSIX, so testing for equality with OReadOnly
	// would classify a write-only open as read-write, and testing for equality
	// with OReadWrite would classify it as read-only -- both wrong. The only
	// question the mount asks is whether writes are allowed, and only OReadWrite
	// allows them.
	h.readOnly = mode != OReadWrite
	writable := !h.readOnly
	if forTruncate {
		m.inheritTruncateRevisionLocked(h)
	}
	m.mu.Unlock()
	if writable {
		if err := m.ensureRevision(h); err != nil {
			m.mu.Lock()
			m.closeHandle(fh)
			m.mu.Unlock()
			return 0, errnoFor(err)
		}
		if _, ok := m.call().(VersionedBackend); ok {
			// A prior read may already have the full base of an edit. Only
			// reuse bytes verified against this writer's fresh content revision.
			m.mu.Lock()
			if m.files[fh] == h && h.revisionKnown && !h.loaded && h.isClean() && h.size > 0 && h.size <= cacheBlock && h.size <= int64(h.writeLimit) && h.spool == nil {
				if data, hit := m.cache.get(fh, 0); hit && int64(len(data)) == h.size && m.fitsMemoryLocked(h, h.size) && contentRevision(data) == h.revision {
					h.writes[0] = append([]byte(nil), data...)
					h.loaded = true
				}
			}
			m.cache.invalidate(cleaned)
			m.mu.Unlock()
		}
	}
	// The kernel has an open handle on this path and will read its attributes
	// from here. Recording it is what makes a later reconnect able to tell the
	// kernel to drop them.
	m.noteInode(fh, n.Path)
	return fh, 0
}

func (m *FS) pendingDirectory(path string) bool {
	cleaned, err := Clean(path)
	if err != nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.isDisconnected && m.pendingPaths[cleaned] == node.KindDir
}

func (m *FS) newPendingDirectoryHandle(path string) (uint64, int) {
	cleaned, err := Clean(path)
	if err != nil {
		return 0, -EINVAL
	}
	if m.offline() {
		return 0, -EIO
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	fh := m.newHandleLocked(cleaned, node.KindDir)
	return fh, 0
}

func (m *FS) Opendir(path string) (uint64, int) {
	if m.pendingDirectory(path) {
		return m.newPendingDirectoryHandle(path)
	}
	cleaned, err := Clean(path)
	if err != nil {
		return 0, -EINVAL
	}
	n, code := m.lookup(cleaned)
	if code != 0 {
		return 0, code
	}
	if n.Kind != node.KindDir {
		return 0, -ENOTDIR
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	fh := m.newHandleLocked(cleaned, node.KindDir)
	m.noteInodeLocked(fh, n.Path)
	return fh, 0
}

// Read places the file's bytes at off into buf and returns how many were placed.
//
// The return is a byte count the way cgofuse wants, not a Go error: zero means
// end of file and a negative value is an errno. That is why the count and the
// error share one int, and why a caller must not treat a small positive value as
// a failure.
//
// The wire is asked in readChunk() blocks with a positive count every time. The
// caller's remaining length cannot be forwarded as-is because the wire's own Read
// treats a negative n as "to the end" and a zero n as an empty slice rather than
// an error, so forwarding would either return nothing or return everything for
// the common request of a large range.
func (m *FS) Read(path string, buf []byte, off int64, fh uint64) int {
	return m.read(path, buf, off, fh, false)
}

func (m *FS) read(path string, buf []byte, off int64, fh uint64, split bool) int {
	if off < 0 || int64(len(buf)) > math.MaxInt64-off {
		return -EINVAL
	}
	if len(buf) == 0 {
		// The kernel does issue these. An empty success, not an error.
		return 0
	}
	// Path reads have no persistent handle. Give each request its own
	// cache binding so invalidations also protect a multi-block path read.
	cacheFH := fh
	if fh == 0 || fh == noHandle {
		cleaned, err := Clean(path)
		if err != nil {
			return -EINVAL
		}
		m.mu.Lock()
		m.nextFh++
		cacheFH = m.nextFh
		m.mu.Unlock()
		m.cache.bind(cacheFH, cleaned)
		defer m.cache.unbind(cacheFH)
	}
	// Reads through an existing descriptor can bypass Getattr entirely. A
	// missed event still requires repairing its size before deciding EOF.
	for attempt := 0; attempt < 3; attempt++ {
		if m.offline() {
			return -EIO
		}
		if err := m.ensureMetadata(); err != nil {
			return errnoFor(err)
		}
		generation := m.cache.generation(cacheFH)
		t, code := m.readTargetRange(path, fh, off, len(buf))
		if code != 0 {
			return code
		}
		n := m.readOnce(t, buf, off, cacheFH)
		if generation == 0 {
			return n
		}
		// A range may combine cached blocks and parallel RPCs. Never return
		// their concatenation if an invalidation separated the samples.
		current, stamp := m.cache.readVersion(cacheFH)
		if current == generation {
			empty := n == 0 && off == 0 && t.size == 0 && t.kind == node.KindFile
			if (n > 0 || empty) && fh == cacheFH && !t.linked && t.content == nil {
				var revision string
				if off == 0 && int64(n) == t.size && stamp != "" {
					revision = contentRevision(buf[:n])
				}
				return m.finishRead(fh, off, buf[:n], t.size, stamp, revision, current, split)
			}
			return n
		}
		if current == 0 {
			return -EBADF
		}
	}
	return -EIO
}

// A contiguous read on one descriptor cannot be restarted by the VFS once
// the first bytes reached the application. Refuse a different owner stamp,
// including on retry. A seek, a restart at zero or a completed file ends
// the sequence. Duplicate watch notifications can change generations alone.
func (m *FS) finishRead(fh uint64, off int64, data []byte, size int64, stamp, revision string, generation uint64, split bool) int {
	n := len(data)
	m.mu.Lock()
	defer m.mu.Unlock()
	h := m.files[fh]
	if h != nil && h.detached {
		return -EIO
	}
	// A clean read-write descriptor can also be closed before an editor
	// saves. Track the bytes read without advancing h.revision, which still
	// guards writes on this particular descriptor. Dirty reads are local.
	if h == nil || !h.isClean() {
		return n
	}
	if m.cache.generation(fh) != generation {
		return -EIO
	}
	if off > 0 && off == h.readEnd && h.readStamp != "" && h.readStamp != stamp {
		return -EIO
	}
	// Only application reads count. A speculative sibling fill must never
	// authorize a save. A seek or mixed stamp breaks the digest chain.
	if split {
		if stamp != "" && revision == "" && n > 0 {
			revision = m.observeRangeLocked(h.path, generation, off, data, size)
		}
	} else {
		if off == 0 || off != h.readEnd || stamp == "" {
			h.readDigest = nil
		}
		if off == 0 && stamp != "" && int64(n) < size {
			h.readDigest = sha256.New()
		}
		if h.readDigest != nil {
			h.readDigest.Write(data)
			if off+int64(n) == size {
				revision = fmt.Sprintf("%x:%d", h.readDigest.Sum(nil), size)
				h.readDigest = nil
			}
		}
	}
	if revision != "" {
		m.rememberBaseLocked(h.path, revision)
	}
	h.readEnd, h.readStamp = 0, ""
	if end := off + int64(n); end < size && stamp != "" {
		h.readEnd, h.readStamp = end, stamp
	}
	return n
}

func (m *FS) readOnce(t readSnapshot, buf []byte, off int64, fh uint64) int {
	if t.linked && t.content == nil {
		// Mutable inode aliases require current owner authorization and cannot
		// trust path-keyed cached data after another alias changes locally.
		data, err := m.readRemote(t.path, off, min(len(buf), m.readChunk()))
		if err != nil {
			return errnoFor(err)
		}
		return copy(buf, data)
	}
	// A handle that is not dirty can still need the pending body: the path was
	// uploaded, then Windows re-opened it before the watcher caught up. A dirty
	// handle already carries its own buffer and is handled below.
	if body, ok := m.pendingContentSnapshot(t.path); ok && t.kind == node.KindFile && t.content == nil {
		if off >= int64(len(body)) {
			return 0
		}
		return copy(buf, body[off:])
	}

	// A directory has no bytes. This is the read path's own check rather than
	// relying on Open's, because a handle obtained from Opendir reaches here
	// legitimately and the kernel can also read a path it never opened.
	if t.kind == node.KindDir {
		return -EISDIR
	}

	// A dirty handle answers from the snapshot taken under the lock. This is not
	// an optimisation: the owner's copy is the *old* file, so a program that
	// wrote and read back would otherwise see its own write vanish. The
	// whole-file buffer is what the wire will eventually carry, so serving reads
	// from it is the same data.
	//
	// The snapshot is used rather than re-reading the handle, which is what makes
	// the decision above consistent with the answer here. Re-looking it up would
	// discard the dirty flag this branch was chosen from, and a read that raced a
	// flush would then serve zeros from the clean path.
	if t.content != nil {
		if (t.ranged && off >= t.size) || (!t.ranged && off >= int64(len(t.content))) {
			return 0
		}
		if t.ranged {
			return copy(buf, t.content)
		}
		return copy(buf, t.content[off:])
	}

	// A clean handle knows the size it was opened with. A read that starts at or
	// past it is end of file, and that answer must not depend on asking the
	// owner, because a stale index that claims more than the owner has would
	// otherwise turn a legitimate read into a wire failure.
	if t.size > 0 && off >= t.size {
		return 0
	}

	requested := buf
	if t.size > 0 && int64(len(requested)) > t.size-off {
		requested = requested[:t.size-off]
	}
	if n, ok := m.cache.readRange(fh, requested, off); ok {
		return n
	}
	if off == 0 && !t.linked {
		m.prefetchSmallSiblings(t.path)
	}
	unit := m.readChunk()
	// Match sibling prefetch so a real read can join its in-flight request.
	if t.size > 0 && t.size <= smallFileLimit {
		unit = cacheBlock
	}
	firstIdx := off / int64(unit)
	lastIdx := (off + int64(len(requested)) - 1) / int64(unit)

	// Record every unit this call touches. The first one answers whether this
	// is a sequential continuation, and leaving the handle's position at the
	// last one is what lets the next request prefetch ahead of itself.
	sequential := m.noteChunkAccess(fh, firstIdx)
	for i := firstIdx + 1; i <= lastIdx; i++ {
		m.noteChunkAccess(fh, i)
	}

	// Fill every missing unit at once, bounded by the connection-pool width.
	// Waiting for them one at a time left the link idle between round trips and
	// made a multi-unit read as slow as the sum of its units, even though the
	// wire already supports several requests in flight.
	type fill struct {
		data    []byte
		err     error
		took    time.Duration
		fetched bool
	}
	fetch := func(idx int64) fill {
		started := time.Now()
		data, err := m.fetchChunk(fh, t.path, idx, unit)
		return fill{data: data, err: err, took: time.Since(started), fetched: true}
	}
	// fetchChunk already checks the cache and shares in-flight reads.
	// A single unit needs neither a worker nor a semaphore.
	var fills []fill
	if firstIdx == lastIdx {
		fills = []fill{fetch(firstIdx)}
	} else {
		fills = make([]fill, lastIdx-firstIdx+1)
		sem := make(chan struct{}, m.readConcurrency())
		var wg sync.WaitGroup
		for i := range fills {
			idx := firstIdx + int64(i)
			if chunk, ok := m.cache.getAt(fh, unit, idx); ok {
				fills[i].data = chunk
				continue
			}
			sem <- struct{}{}
			wg.Go(func() {
				defer func() { <-sem }()
				fills[i] = fetch(idx)
			})
		}
		wg.Wait()
	}

	total := 0
	eof := false
	var firstErr error
	for i := range fills {
		f := fills[i]
		chunkOff := (firstIdx + int64(i)) * int64(unit)
		if f.fetched {
			if f.err != nil {
				log.Printf("mount: read %s off=%d n=%d took=%s failed: %v",
					t.path, chunkOff, unit, f.took, f.err)
				firstErr = f.err
				break
			}
			// Slow fills are worth a line; the common one is not. A build reads
			// thousands of units, and logging each of them cost more than the
			// cache lookup it accompanied.
			if f.took > 100*time.Millisecond {
				log.Printf("mount: read %s off=%d n=%d bytes=%d took=%s",
					t.path, chunkOff, unit, len(f.data), f.took)
			}
		}
		if total >= len(requested) {
			break
		}
		if len(f.data) == 0 {
			eof = true
			break
		}
		within := off - chunkOff
		if within < 0 {
			within = 0
		}
		if within >= int64(len(f.data)) {
			eof = true
			break
		}
		part := f.data[within:]
		if room := len(requested) - total; len(part) > room {
			part = part[:room]
		}
		total += copy(buf[total:], part)
		if len(f.data) < unit {
			eof = true
			break
		}
	}
	if firstErr != nil {
		// A partial read is returned rather than discarded. Throwing away the
		// bytes already in the buffer would make a large file unreadable over a
		// flaky link, because the retry starts from scratch and hits the same
		// failure.
		if total > 0 {
			return total
		}
		return errnoFor(firstErr)
	}

	// Read ahead after a bulk or sequential read, not only after a strictly
	// sequential one. Windows issues several reads of one file in parallel and
	// out of order, so per-handle "chunkIdx == lastChunk+1" used to be false on
	// exactly the reads a prefetcher exists for. A bulk request is the signal
	// that the caller wants more than one unit.
	if !eof && (sequential || len(buf) >= unit) {
		next := firstIdx + int64(len(fills))
		if t.size <= 0 || next*int64(unit) < t.size {
			m.startPrefetch(fh, t.path, next, unit, t.size)
		}
	}
	return total
}

// readSnapshot is what a read needs to know about the thing it is reading,
// captured under one lock so the answer cannot change between the decision and
// the use.
type readSnapshot struct {
	linked bool
	path   string
	kind   node.Kind
	size   int64
	// content is the handle's whole buffer when the handle is dirty, and nil
	// otherwise. Nil rather than an empty slice on purpose: an empty file is a
	// legitimate dirty state, so "has content" cannot be tested by length.
	content []byte
	ranged  bool
}

// readTarget resolves what a read should use, and captures the handle's state in
// the same lock acquisition.
//
// An unknown handle is what cgofuse passes when the kernel read a path it never
// opened, so the path is resolved directly for that case. The resolution is what
// makes a read of a path that does not exist ENOENT rather than a silent empty
// success.
func (m *FS) readTarget(path string, fh uint64) (readSnapshot, int) {
	return m.readTargetRange(path, fh, 0, -1)
}
func (m *FS) readTargetRange(path string, fh uint64, off int64, length int) (readSnapshot, int) {
	m.mu.Lock()
	if h, ok := m.files[fh]; ok {
		if h.detached {
			m.mu.Unlock()
			return readSnapshot{}, -EIO
		}
		t := readSnapshot{path: h.path, kind: h.kind, size: h.size, linked: h.linked}
		if !h.isClean() {
			if h.storageErr != nil {
				m.mu.Unlock()
				return readSnapshot{}, -EIO
			}
			// Materialising now, under the lock, is what keeps the bytes
			// consistent with the dirty state that selected this branch. It costs
			// a copy of a buffer already bounded by the write limit, and it is
			// the same buffer the flush will send.
			if length < 0 {
				t.content = h.content()
			} else {
				t.ranged = true
				end := off + int64(length)
				if end > h.size {
					end = h.size
				}
				size := end - off
				if size < 0 {
					size = 0
				}
				t.content = make([]byte, int(size))
				if h.spool != nil {
					if len(t.content) > 0 {
						n, err := h.spool.ReadAt(t.content, off)
						if err != nil || n != len(t.content) {
							m.mu.Unlock()
							return readSnapshot{}, -EIO
						}
					}
					m.mu.Unlock()
					return t, 0
				}
				for start, data := range h.writes {
					lo, hi := max(start, off), min(start+int64(len(data)), end)
					if hi > lo {
						copy(t.content[lo-off:hi-off], data[lo-start:hi-start])
					}
				}
			}
		}
		m.mu.Unlock()
		return t, 0
	}
	// A retired production descriptor must not read a new occupant of its
	// old path. Only the explicit path forms can fall back to lookup.
	if _, versioned := m.caller.(VersionedBackend); versioned && fh != 0 && fh != noHandle {
		m.mu.Unlock()
		return readSnapshot{}, -EBADF
	}
	m.mu.Unlock()

	cleaned, err := Clean(path)
	if err != nil {
		return readSnapshot{}, -EINVAL
	}
	n, code := m.lookup(cleaned)
	if code != 0 {
		if body, ok := m.pendingContentSnapshot(cleaned); ok {
			// The body is already on the owner and the watcher has not caught
			// up yet. Returning it as the dirty snapshot keeps this read from
			// trying the stale index path while still honouring the write the
			// caller just made.
			return readSnapshot{path: cleaned, kind: node.KindFile, size: int64(len(body)), content: body}, 0
		}
		return readSnapshot{}, code
	}
	return readSnapshot{path: cleaned, kind: n.Kind, size: n.Size, linked: n.Nlink > 1}, 0
}

// pendingContentSnapshot returns the last whole-file body uploaded for a path
// this mount has created but whose owning client has not pushed back into the
// index yet.
//
// It is a bounded read-back window, not a second authority: lookup still treats
// the pending path as the authority for existence and kind, while content that
// has already reached the owner is kept here so Windows can revalidate the
// path immediately after Create/Flush without waiting for the watcher round trip.
func (m *FS) pendingContentSnapshot(path string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	body, ok := m.pendingContent[path]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), body...), true
}

// pendingStat reports attributes for a path whose handle exists before the
// owner's index has caught up.
//
// It is not a general-purpose stat: lookup remains authoritative for every path
// once the index has an answer. This exists for WinFsp's immediate attribute
// query after Create/Open, where ENOENT would fail a successful operation.
func (m *FS) pendingStat(path string, fh uint64, st *Stat) int {
	cleaned, err := Clean(path)
	if err != nil {
		return -EINVAL
	}
	m.mu.Lock()
	if _, pending := m.pendingPaths[cleaned]; !pending || m.isDisconnected {
		m.mu.Unlock()
		return -ENOENT
	}
	h, ok := m.files[fh]
	if !ok || h.path != cleaned {
		ok = false
		for _, candidate := range m.files {
			if candidate.path == cleaned {
				h, ok = candidate, true
				break
			}
		}
	}
	var mode uint32
	var size int64
	if ok {
		mode = modeRegular | 0o666
		if h.kind == node.KindDir {
			mode = modeDir | 0o777
		}
		size = h.size
		m.noteInodeLocked(fh, cleaned)
		m.mu.Unlock()
		*st = Stat{Mode: mode, Size: size, Mtime: time.Now().UnixNano(), Nlink: 1}
		return 0
	}
	m.mu.Unlock()
	return -ENOENT
}
