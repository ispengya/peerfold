package vfs

import (
	"io"
	"log"
	"time"
)

// Reconnector dials the federation again and returns a fresh caller for it.
//
// It is a function rather than an interface because the mount needs exactly one
// thing from it -- try again -- and the retry schedule, the backoff and the
// give-up decision all belong to the mount, not to whoever does the dialling. The
// host adapter supplies a closure over the client and the viewer.
//
// It must not return a nil Backend with a nil error: the mount would then install
// a nil caller and every later operation would panic. A failed dial returns an
// error.
type Reconnector func() (Backend, error)

// offline reports whether the connection is known to be gone.
//
// It is what makes every operation answer EIO instead of blocking or inventing an
// answer. It is a momentary state, not a terminal one: the supervisor clears it as
// soon as it has a new caller, and the point of clearing it is that the very next
// operation goes to the fresh connection.
func (m *FS) offline() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.isDisconnected
}

// ReconnectOptions is the schedule snapshot supervise works from.
//
// It is copied under the lock once, rather than read from the options on every
// iteration: the options are read by the supervisor's goroutine and would be a
// data race to touch concurrently, and a test that changes the schedule after the
// supervisor has started should not be able to change it mid-flight. A schedule
// that can move under the thing following it is not a schedule.
type ReconnectOptions struct {
	Min    time.Duration
	Max    time.Duration
	GiveUp time.Duration
}

// schedule snapshots the reconnect options.
func (m *FS) schedule() ReconnectOptions {
	m.mu.Lock()
	defer m.mu.Unlock()
	return ReconnectOptions{
		Min:    m.opts.ReconnectMin,
		Max:    m.opts.ReconnectMax,
		GiveUp: m.opts.GiveUpAfter,
	}
}

// supervise retries the connection until it comes back, and gives up in the end.
//
// The backoff starts at Min and doubles to Max, so a peer that is down for a
// moment is retried promptly and a peer that is gone for an hour is not retried a
// thousand times: by the time the schedule reaches Max, an outage of an hour costs
// about 120 attempts rather than 3600.
//
// On success it installs the new caller and returns. On failure it keeps trying
// until GiveUpAfter has passed, and then unmounts: a mount whose owner is gone
// must stop being a mount, because leaving it up means every program that touches
// the path blocks until its own timeout, repeatedly, with no end.
//
// The wait is capped by the give-up deadline as well as by the backoff, so the
// supervisor never sleeps past the moment it decided to stop.
// releaseMountPoint asks the host to unmount, through the hook the runner
// installs. It is the single place the reconnect supervisor's give-up becomes an
// actual unmount. An individual owner leaving is deliberately not one of these:
// the mount outlives its clients and waits for the next one. A nil hook is
// tolerated because a FS built by a test has no host.
func (m *FS) releaseMountPoint() {
	m.mu.Lock()
	hook := m.onGiveUp
	m.mu.Unlock()
	if hook != nil {
		hook()
		return
	}
	// A FS built by a test has no host, and a Runner that never wired the
	// hook is the same shape. Without this the give-up is a log line and the
	// mount point stays mounted, which is the failure this whole path exists
	// to prevent.
	log.Printf("mount: nothing is installed to release the mount point; it will " +
		"stay mounted until this process exits")
}

// gaveUp unmounts the mount after the reconnect budget ran out, saying what the
// last failure was.
func (m *FS) gaveUp(last error) {
	log.Printf("mount: giving up after %v of reconnect attempts; the last failure "+
		"was %v. The mount point is being released", m.schedule().GiveUp, last)
	m.releaseMountPoint()
}

// adopt installs a reconnected caller and makes the mount describe it.
//
// Three things have to happen together, and the order matters:
//
//  1. The old watch loop is stopped *and waited for*, before the caller is
//     replaced. A loop still running would go on merging batches from the old
//     connection's channel into a table that now describes the new one.
//
//  2. The event table is cleared and its sequence counter reset. The table holds
//     paths the old connection named, and lastSeq is the old connection's counter:
//     a new connection numbers its events from wherever it likes, so keeping the
//     old value would read the first batch of the new stream as a gap. That the
//     new counter starts low is not a reason to keep the old one -- it is the
//     reason to drop it.
//
//  3. Unsaved production snapshots are preserved and marked conflicted, so
//     reconnect cannot replay them over a changed owner. Kernel paths are
//     invalidated. Legacy non-versioned backends retain discard notifications.
//
// The refresh is the point of reconnecting at all. Events were missed while
// disconnected, so the tree cannot be assumed unchanged; the kernel has to be told
// to forget what it cached and ask again.
func (m *FS) adopt(c Backend) {
	// Before the swap: this is the loop reading the caller that is about to be
	// replaced.
	m.stopWatch()
	// Link and Symlink resolve metadata with namespaceMu held. Take the
	// same order here and keep writes out until dirty handles are fenced.
	m.namespaceMu.Lock()
	m.metadataSync.Lock()

	m.mu.Lock()
	old := m.caller
	clear(m.metadataFlights)
	m.caller = c
	m.metadata = nil
	m.metadataNumbered = false
	m.isDisconnected = true
	// The new connection has thrown away everything the old one told us. The
	// table goes first, so a lookup racing this call cannot see a path from the
	// old connection described as if it came from the new one.
	clear(m.events)
	clear(m.pendingPaths)
	clear(m.pendingContent)
	clear(m.pendingUploaded)
	m.lastSeq = 0
	clear(m.localCommits)
	m.session++
	m.observedReads.Purge()
	// Keep the digests of completed reads. An editor may have closed the
	// descriptor before the disconnect and still hold the draft. These
	// digests can only reject writes, never validate cached reads.
	for _, h := range m.files {
		h.readDigest = nil
		h.readEnd = 0
		h.readStamp = ""
	}
	m.mu.Unlock()

	// The old connection is finished: its watch loop has been stopped, and the
	// caller has been replaced. Closing it releases the socket, and for a pooled
	// caller the extra read connections as well; leaving them open would leak a
	// connection per reconnect on both ends.
	if closer, ok := old.(io.Closer); ok {
		_ = closer.Close()
	}

	m.directories.clearListings()
	m.cache.clear()
	m.metadataSync.Unlock()
	notify := m.fenceDirtyHandles()
	m.mu.Lock()
	m.isDisconnected = false
	m.mu.Unlock()
	m.namespaceMu.Unlock()
	if notify != nil {
		notify()
	}
	m.invalidateAll()
	m.startWatch()
}

// discardDirtyOnDisconnect preserves production snapshots and blocks replay.
// Backends without versioning or a recovery directory use the legacy discard
// notification path below.
func (m *FS) discardDirtyOnDisconnect() {
	m.namespaceMu.Lock()
	notify := m.fenceDirtyHandles()
	m.namespaceMu.Unlock()
	if notify != nil {
		notify()
	}
}

// The caller holds namespaceMu. Run external discard callbacks after unlock.
func (m *FS) fenceDirtyHandles() func() {
	// Production mounts retain versioned edits across reconnect. They must not
	// be replayed automatically against a possibly changed owner.
	_, versioned := m.call().(VersionedBackend)
	if m.opts.RecoveryDir != "" || versioned {
		m.mu.Lock()
		var handles []uint64
		for fh, h := range m.files {
			if !h.isClean() {
				h.conflict = true
				handles = append(handles, fh)
			}
		}
		m.mu.Unlock()
		for _, fh := range handles {
			if err := m.preserveFailedClose(fh); err != nil {
				log.Printf("mount: retaining handle %d after disconnect; recovery failed: %v", fh, err)
			}
		}
		if len(handles) > 0 {
			log.Printf("mount: retained %d unsaved handle(s) after disconnect; review recovery copies before saving", len(handles))
		}
		return nil
	}
	m.mu.Lock()
	paths := make([]string, 0, len(m.files))
	for _, h := range m.files {
		if !h.isClean() {
			paths = append(paths, h.path)
			m.closeHandle(h.fh)
		}
	}
	hook := m.onDiscard
	m.mu.Unlock()

	return func() {
		seen := make(map[string]struct{}, len(paths))
		for _, p := range paths {
			if _, once := seen[p]; once {
				continue
			}
			seen[p] = struct{}{}
			if hook != nil {
				hook(p)
			}
		}
		if len(paths) > 0 {
			log.Printf("mount: the connection was lost with %d unflushed file(s); "+
				"their unsaved contents were discarded and the owners' copies are "+
				"unchanged", len(paths))
		}
	}
}

// invalidateAll tells the kernel to forget the attributes of every path it may be
// caching.
//
// FUSE has no whole-filesystem invalidate, so the only way to do this is to walk
// the paths that were handed out and ask per path. The table is bounded by
// InvalidateTable. Evicted paths depend on the driver's cache policy. Neither
// the notification hook nor attr_timeout establishes a visibility deadline on
// FSKit, which currently does not honor external FUSE invalidation.
//
// The hook is nil before a host adapter is installed. The table is still walked
// rather than skipped, so the loop and its bound are exercised by the tests.
func (m *FS) invalidateAll() {
	m.mu.Lock()
	for _, h := range m.files {
		h.directoryEntries = nil
		h.directoryLoaded = false
	}
	m.mu.Unlock()
	paths := m.handedOut()
	hook := m.invalidateHook()
	refused := 0
	for _, p := range paths {
		if hook != nil && !hook(p) {
			refused++
		}
	}
	// A refusal means the kernel may go on serving the cached attributes this
	// call exists to remove. It is logged rather than returned because there is
	// no caller to return it to, and it is logged as a total rather than per path
	// because a reconnect invalidates thousands of paths at once.
	if refused > 0 {
		log.Printf("mount: the kernel refused %d of %d attribute invalidations; "+
			"those paths may stay stale until their cache times out",
			refused, len(paths))
	}
}

// invalidateHook reads the invalidate callback under the lock.
func (m *FS) invalidateHook() func(string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.invalidatePath
}
