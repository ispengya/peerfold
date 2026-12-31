// Package vfs implements the portable filesystem view over a remote backend.
// It owns handles, buffered writes, caches and change reconciliation; it has
// no dependency on a kernel driver or a network client implementation.
package vfs

import (
	"io"
	"sync"
	"time"

	"github.com/hashicorp/golang-lru/v2/simplelru"

	"github.com/ispengya/peerfold/internal/index"
	"github.com/ispengya/peerfold/internal/node"
)

// Batch is one pushed index update: a group of nodes that arrived together, and
// the sequence number the transport gave the group.
//
// The sequence number is not part of the filesystem model, which is why it is not
// a field on node.Node: a node is a file's metadata, and it travels on listings
// and reads as well as on pushes. A batch is the thing the transport numbers.
//
// Seq is zero when the sender does not number its events. Zero therefore means
// "not numbered" rather than "sequence zero", and a consumer must not read it as
// a gap (D5).
type Batch struct {
	Resync bool
	Seq    uint64
	Nodes  []node.Node
}

// Backend is everything the operation core needs from a peerfold client. It is
// satisfied by *viewer.Viewer through the mount package's backend adapter; the tests use a
// fake instead, which is the point: the core has no dependency on the wire.
//
// Implementations must support concurrent operations. Read fills, metadata
// requests and writeback may run at the same time; the transport adapter is
// responsible for any connection serialization or pooling it requires.
//
// The signatures are deliberately the viewer's own, with one deliberate
// exception: Watch returns a channel of batches. The core needs to know when the
// tree changed so it can invalidate what the kernel has cached, and it needs the
// sequence number so it can tell that the channel dropped something on the way
// (the viewer's emit is non-blocking by design, so a drop is invisible
// otherwise). A Backend that had no watch would force the core to poll, and a
// polling core is a core that serves stale attributes for as long as its
// interval.
type Backend interface {
	// List returns the immediate children of a directory.
	List(path string) ([]node.Node, error)
	// Read returns up to n bytes at off. n < 0 means "to the end of the
	// file", which is viewer.Viewer's convention and is what the core passes.
	// A read at or past the end returns no bytes and no error.
	Read(path string, off int64, n int) ([]byte, error)
	// Put writes a whole file. It replaces the target atomically. durable asks
	// the owner to flush the file and its directory to stable storage before
	// publishing the name; an ordinary close does not need that, while Fsync
	// does.
	Put(path string, r io.Reader, durable bool) error
	// Mkdir creates one directory. It does not create parents.
	Mkdir(path string) error
	// Remove deletes one file or one empty directory.
	Remove(path string) error
	// Rename moves a path within the federation.
	Rename(oldPath, newPath string) error
	// Watch returns a channel that is closed when the underlying connection
	// goes away. The core treats closure as "reconnect or give up", never as
	// "the tree is now empty".
	Watch() <-chan Batch
}

// errRoot is returned for requests about the mount root, which has no parent
// and cannot be renamed, removed or created.
//
// It is a string type rather than errors.New because it is compared by value in
// a couple of places and never needs to be wrapped; the alternative would be
// another exported sentinel for a condition only this package can produce.
var errRoot = errStr("mount: the root has no parent")

type errStr string

func (e errStr) Error() string { return string(e) }

// FS is the operation core. It owns the mapping from FUSE paths to index
// entries, the open-handle table, and the cache of what the kernel has been
// told, and it holds the one Backend it was built with.
//
// Directory cache state belongs to directoryCache, content blocks to
// chunkCache, and per-open write state to openFile. The FS coordinates their
// invalidation when events arrive or the backend changes.
//
// Its methods return an errno the way cgofuse wants it (0 or a negative value),
// not a Go error, because that is the shape of the interface on both platforms
// and converting once at the boundary is cheaper than converting at every call
// site.
type FS struct {
	metrics          ioMetrics
	metadataSync     sync.Mutex
	metadataFlights  map[string]*metadataFlight // guarded by mu
	openProbes       chan struct{}
	openHistory      openHistory // guarded by mu
	metadata         *index.Index
	metadataNumbered bool
	disconnects      chan struct{}
	// caller is the only way this package reaches the federation. It is an
	// interface so the tests can drive the core without a wire.
	//
	// It is replaced by a reconnect, and that replacement happens on the
	// supervisor's goroutine while cgofuse is calling this package's methods from
	// several threads of its own. Every read of it therefore goes through call(),
	// which takes the lock: reading the field directly would be a data race, and
	// it is one this machine cannot detect, because there is no -race here.
	caller Backend

	// opts holds the tunables. Everything with a default is filled in by
	// DefaultOptions, so a zero FS is not a valid one.
	opts Options

	// mu guards nextFh and files.
	//
	// cgofuse calls the filesystem's methods from several threads at once, so
	// Lookup on one path and Release on another arrive concurrently and both
	// touch the handle table. Every exported method takes this lock.
	//
	// Lock order, when both locks are wanted: FS.mu first, then the cache's
	// own mutex. A method holding FS.mu calls only the cache's *Locked
	// helpers; a method that wants only the cache takes just that lock and
	// never FS.mu. Nothing takes them in the other order.
	mu          sync.Mutex
	namespaceMu sync.RWMutex
	publishMu   [64]sync.Mutex

	// fh numbers are never reused within a run: the kernel can hold a stale
	// number after a release, and handing the same number to a different file
	// would let that stale reference touch the wrong path.
	nextFh uint64
	// files is the open-handle table, keyed by fh.
	files map[uint64]*openFile
	// cache holds read chunks under the two D3 caps.
	cache *chunkCache
	// inflight collapses concurrent fills of one chunk. The old global fetchMu
	// did that by serialising every miss in the mount; keying the in-flight
	// table by (path, generation, chunk) keeps the duplicate suppression while
	// letting different chunks and different files use the connection pool at
	// the same time.
	inflightMu sync.Mutex
	inflight   map[chunkKey]*chunkFlight
	// prefetchTokens bounds the background fill goroutines. A prefetch that
	// cannot take a token is skipped rather than queued: the data path always
	// has priority over speculative work.
	prefetchTokens chan struct{}
	// latencyMu guards the moving average of a latency-dominated round trip
	// (a cache-miss listing). It is what the adaptive read unit is derived
	// from: a high-latency link wants fewer, larger round trips, while a local
	// one wants smaller units so a small read does not wait for a large one.
	// Bulk read durations deliberately do not feed it; see noteRTT.
	latencyMu      sync.Mutex
	latency        time.Duration
	latencySamples int
	// Limit simultaneous original-file loads without serializing unrelated writers.
	loadSlots   chan struct{}
	directories *directoryCache

	// events overlays acknowledged local operations and recent owner updates.
	// Complete mount metadata lives in metadata; legacy backends still resolve
	// unmentioned paths through the bounded directory cache. Tombstones shadow
	// old listings until owner updates have caught up.
	events       map[string]node.Node
	localCommits map[string]node.Node

	// The last complete read or acknowledged save can outlive its cached
	// blocks. Watch updates must not authorize overwriting a newer edit.
	// Guarded by mu. Used only for conditional writes and renames, never to serve reads.
	session       uint64
	editBases     *simplelru.LRU[string, string]
	movedBases    *simplelru.LRU[string, string]
	observedReads *simplelru.LRU[string, *observedRead]

	// pendingPaths records names this mount itself created but whose owning
	// client has not pushed them back yet, and what each one is. It exists for
	// the immediate post-create window -- Windows revalidates a new path through
	// the mount before the client's watcher has reported it to the server -- and
	// for the adapter's immediate post-create callbacks. Every other path still
	// resolves through the caller.
	pendingPaths map[string]node.Kind

	// pendingContent holds the last whole-file body uploaded for a pending file.
	// It is bounded by the same write limits as ordinary handles and is dropped
	// when the watcher reports the path or the path is removed. It exists so a
	// just-created name can be read back immediately after the flush, before the
	// owner's watcher has updated the index.
	pendingContent  map[string][]byte
	pendingUploaded map[string]int64

	// lastSeq is the sequence number of the last numbered batch. A jump means the
	// transport dropped events, which is what isStale records.
	lastSeq uint64
	// isStale reports that events were lost, so the tree cannot be trusted. Task
	// 11 owns clearing it, by re-watching and invalidating.
	isStale bool
	// isDisconnected reports that the watch channel ended. It is not the same as
	// stale: a closed channel is a known-unknown, while stale is a tree that is
	// wrong in an unknown way.
	isDisconnected bool
	// handed records the paths whose attributes were given to the kernel, so a
	// later invalidation has something to walk. FUSE has no whole-filesystem
	// invalidate, which is why the table exists; the cap keeps it bounded.
	handed map[string]struct{}

	// watchDone and watchExited are the running watch loop: watchDone stops it and
	// watchExited is closed as it leaves, so a reconnect can wait for the loop
	// reading the old caller to be gone before it replaces that caller.
	//
	// They are set and cleared as a pair by startWatch and stopWatch rather than
	// guarded by a sync.Once. A Once would be wrong here: a reconnect has to be
	// able to start a *second* loop, on the new caller's channel, and a Once by
	// definition never runs again. Idempotence comes from the nil check instead.
	watchDone     chan struct{}
	watchExited   chan struct{}
	watchStopping bool
	// beforeApply, when set, runs at the start of applyEvent, outside the lock.
	// It exists so a test can hold the watch loop at a known point and queue
	// batches behind it; production leaves it nil.
	beforeApply        func()
	beforeSnapshotCopy func()

	// onGiveUp is called when the supervisor stops retrying, to unmount. It is
	// nil until the host adapter sets it, which is why every call is guarded.
	onGiveUp func()
	// onDiscard is told the path of every dirty handle dropped at disconnect.
	//
	// It exists because a discarded edit is otherwise invisible: the write
	// reported success, the mount is still there, and the content is gone. The
	// host adapter logs it. It is called once per path.
	onDiscard func(string)
	// invalidatePath asks the host to drop the kernel's cached attributes for one
	// path. FUSE has no whole-filesystem invalidate, so a refresh walks the
	// handed-out table and calls this per path.
	//
	// It reports whether the kernel accepted the request. A refusal is not an
	// error the mount can act on -- the remaining paths still have to be
	// invalidated and the reconnect has already happened -- but a run of them is
	// worth hearing about, because the alternative is a kernel serving attributes
	// the mount knows to be wrong. See invalidateAll.
	invalidatePath func(string) bool
	onMove         func(string, string)
	onWithdraw     func(string)
	roots          map[string]node.Node // survives a watch gap until the next snapshot
}

// New builds the operation core over a caller, which is the layer that actually
// reaches the owner.
func New(caller Backend, opts Options) *FS {
	// Speculative fills get half the data path at most; the next real read
	// should never wait behind work nobody asked for.
	prefetch := readConcurrency(opts) / 2
	if prefetch < 1 {
		prefetch = 1
	}
	probes := max(2, readConcurrency(opts))
	if b, ok := caller.(interface{ ProbeCapacity() int }); ok {
		probes = max(probes, min(64, b.ProbeCapacity()))
	}
	recoverInterrupted(opts.RecoveryDir)
	bases, _ := simplelru.NewLRU[string, string](16384, nil)
	moved, _ := simplelru.NewLRU[string, string](16384, nil)
	ranges, _ := simplelru.NewLRU[string, *observedRead](256, nil)
	return &FS{
		movedBases:      moved,
		observedReads:   ranges,
		editBases:       bases,
		caller:          caller,
		opts:            opts,
		files:           map[uint64]*openFile{},
		cache:           newChunkCache(opts.BufferLimit, opts.BufferTotal),
		directories:     newDirectoryCache(opts.ListingTimeout),
		inflight:        map[chunkKey]*chunkFlight{},
		metadataFlights: make(map[string]*metadataFlight),
		openProbes:      make(chan struct{}, probes),
		loadSlots:       make(chan struct{}, readConcurrency(opts)),
		prefetchTokens:  make(chan struct{}, prefetch),
		events:          map[string]node.Node{},
		localCommits:    map[string]node.Node{},
		pendingPaths:    map[string]node.Kind{},
		pendingContent:  map[string][]byte{},
		pendingUploaded: map[string]int64{},
		handed:          map[string]struct{}{},
		disconnects:     make(chan struct{}, 1),
	}
}

// Options carries the tunables of a mount. It is a struct rather than a pile of
// arguments because the runner fills it from flags, the tests fill it from
// constants, and both need every field to have a defined default.
type Options struct {
	// OnConnectionState reports reconnecting, connected and failed transitions.
	// It runs outside filesystem locks and must return promptly.
	OnConnectionState func(string, error)
	// SpoolDir enables private local staging. Empty falls back to RecoveryDir/spool.
	SpoolDir string
	// WriteMemoryLimit is the per-handle spill threshold; WriteMemoryTotal is
	// the aggregate retained write-buffer budget. Transient snapshots and read
	// chunks are separate bounded allocations.
	WriteMemoryLimit int
	WriteMemoryTotal int
	// SpoolFileLimit is the logical file ceiling when disk staging is enabled.
	SpoolFileLimit int
	// RecoveryDir stores failed close snapshots outside the mounted tree.
	RecoveryDir string
	// BufferLimit is the read cache for a single file, and BufferTotal is the
	// read cache for every file together. The two are the D3 pair and they
	// bound different things: one alone is not a bound on the process, because
	// N files each respecting a per-file cap hold N times it. Chunks are keyed
	// by path, so the same cap covers every handle open on one file.
	BufferLimit int
	BufferTotal int
	// WriteLimit is how many bytes of accumulated writing one open may hold.
	// Past it a write is refused with ENOSPC rather than truncated.
	//
	// The default is 16 MiB, which leaves headroom over the 10 MB files this
	// version targets: the limit counts bytes held, and a file that is opened
	// for a partial edit also holds the untouched content loaded before the
	// write. A larger file is still refused visibly rather than silently
	// truncated. SpoolFileLimit overrides this logical ceiling for mounts with
	// disk staging enabled.
	WriteLimit int
	// ReadConcurrency is how many extra viewer connections a mount may open for
	// reads and writes. One connection carries one request at a time, so this
	// is the width of the data path. Zero means the package default.
	ReadConcurrency int
	// ChunkSize is how many bytes one ranged read asks the owner for. It is
	// the knob that trades first-byte latency against sequential throughput on
	// a high-RTT link; zero means the package default. The effective unit is
	// clamped to the protocol's range and rounded to a multiple of the 256 KiB
	// cache block, then adapted to the measured RTT.
	ChunkSize int
	// AttrTimeout and EntryTimeout are how long the kernel may trust an
	// attribute or a directory entry it was handed. Events invalidate a path
	// when it actually changes, so these bound only the staleness the kernel
	// can invent on its own; five seconds keeps Explorer's repeated stats off
	// the wire without hiding a change for long.
	AttrTimeout  time.Duration
	EntryTimeout time.Duration
	// ListingTimeout is how long a directory listing is reused. It is separate
	// from EntryTimeout on purpose: the kernel's entry cache is expired by
	// Explorer's refresh loop every few seconds, while the listing behind it
	// only changes when something in the directory changes. Events invalidate
	// it immediately, so this bounds staleness only when an event is lost.
	ListingTimeout time.Duration
	// ListingPrefetch is how many of a directory's subdirectory listings one
	// Readdir may warm in the background. A deep walk otherwise pays one serial
	// round trip per level; fetching the next level while the caller consumes
	// this one hides that. Zero disables the prefetch.
	ListingPrefetch int
	// SmallFilePrefetch bounds sibling file bodies warmed after a real read.
	// Zero also disables small-file prefetch during OPEN. Directory listings
	// alone never trigger content downloads.
	SmallFilePrefetch int
	// RootMode is the permission bits reported for the mount root itself.
	//
	// The root is synthesised rather than listed: no client owns it, so there
	// is no index entry to read a mode from. It is a directory with the
	// conventional mode so that ordinary traversal works, and it is a field
	// rather than a constant because a test that wants to check the mode is
	// honoured needs to change it.
	RootMode uint32

	// InvalidateTable bounds how many paths are remembered as having been
	// handed to the kernel. FUSE has no whole-filesystem invalidate, so a
	// refresh has to walk what was given out; without a cap that set would grow
	// for the life of the mount. Evicted paths rely on the driver's cache policy.
	// This is best effort: FSKit can retain entries beyond attr_timeout and
	// currently does not honor external invalidation notifications.
	InvalidateTable int

	// ReconnectMin and ReconnectMax bound the supervisor's backoff. The first
	// retry happens after ReconnectMin and each later one doubles, up to
	// ReconnectMax.
	//
	// The growth matters more than either number: an owner that is down for a
	// moment comes back after one short wait, while an owner that is gone for an
	// hour is not retried a thousand times. The two are fields rather than
	// constants so the tests can drive the whole schedule in milliseconds.
	ReconnectMin time.Duration
	ReconnectMax time.Duration

	// GiveUpAfter is how long a mount will keep trying before it unmounts
	// itself. A mount whose owner is gone must stop being a mount: leaving it up
	// means every program that touches the path blocks until its own timeout,
	// repeatedly, with no end.
	GiveUpAfter time.Duration
}

// DefaultOptions returns the options a mount uses when the caller sets nothing.
//
// It exists so that "the default" has exactly one definition. Every field is
// set explicitly here, including the ones whose zero value would happen to
// work, because the point of a defaults function is that a reader can see what
// all the defaults are without knowing which zero values are meaningful.
//
// Each number is a decision rather than a placeholder:
//
// 64 MiB per file and 256 MiB across all files: large enough that a sequential
// reader of a big file is not re-fetching, small enough that the process cannot
// be made to exhaust memory by an ordinary workload. The chunks outlive a close,
// so the same numbers also cover a build reopening the same files.
//
// 16 MiB of accumulated writes per open: this version targets files up to
// 10 MB, and the extra headroom covers the untouched content a partial edit
// loads into the same buffer. A larger file is refused with ENOSPC rather than
// silently truncated, so the failure is visible.
//
// 8 subdirectory listings warmed per Readdir: enough to cover a typical
// project's next level, small enough that a refresh cannot turn into a scan of
// the whole subtree. The fills are speculative, so a Readdir that finds one
// already running skips its own.
//
// 1 second for both timeouts: long enough that a walk of a directory does not
// re-ask for every attribute, short enough that a change made elsewhere is seen
// in about a second without this process having to be told.
// 4096 paths in the handed-out table: a working set larger than almost any
// interactive session's, small enough that the table is a few hundred kilobytes
// rather than a second copy of the tree.
//
// 1 second, 30 seconds and 2 minutes for the reconnect schedule: one second is
// long enough that a brief network hiccup is ridden out without a thundering
// herd of immediate reopen attempts, 30 seconds is short enough that a peer
// coming back is noticed within half a minute, and two minutes is long enough
// that a genuinely transient outage does not cost the user their mount.
func DefaultOptions() Options {
	return Options{
		WriteMemoryLimit:  1 << 20,
		WriteMemoryTotal:  64 << 20,
		BufferLimit:       64 << 20,
		BufferTotal:       256 << 20,
		WriteLimit:        16 << 20,
		ReadConcurrency:   4,
		ChunkSize:         chunkSize,
		AttrTimeout:       5 * time.Second,
		EntryTimeout:      5 * time.Second,
		ListingTimeout:    30 * time.Second,
		ListingPrefetch:   8,
		SmallFilePrefetch: 8,
		RootMode:          0o755,
		InvalidateTable:   4096,
		ReconnectMin:      time.Second,
		ReconnectMax:      30 * time.Second,
		GiveUpAfter:       2 * time.Minute,
	}
}

// readConcurrency is the data-path width: the configured number of extra
// connections, or the package default for a FS built without one.
func (m *FS) readConcurrency() int { return readConcurrency(m.opts) }

func readConcurrency(opts Options) int {
	if opts.ReadConcurrency > 0 {
		return opts.ReadConcurrency
	}
	return 4
}

// readChunk is the ranged-read unit: the configured size, adapted within the
// protocol's range to the latency the mount is actually seeing.
//
// The result is always a multiple of cacheBlock. The cache stores fixed blocks,
// so a unit that did not align to them could neither be assembled from cached
// bytes nor stored back as whole blocks.
func (m *FS) readChunk() int {
	base := m.opts.ChunkSize
	if base <= 0 {
		base = chunkSize
	}
	base = normalizeChunk(base)

	// The average is only trusted once a few samples have been observed:
	// adapting on the first slow round trip would resize every following read
	// for a single hiccup.
	m.latencyMu.Lock()
	latency, samples := m.latency, m.latencySamples
	m.latencyMu.Unlock()
	if samples < 3 {
		return base
	}
	switch {
	case latency >= 15*time.Millisecond:
		// One round trip dominates: halve the number of them.
		base *= 2
	case latency <= 2*time.Millisecond:
		// The link is local; a smaller unit gets a small read its first byte
		// sooner and wastes less on every file tail.
		base /= 2
	}
	return normalizeChunk(base)
}

// normalizeChunk clamps a unit to the protocol's range and rounds it to a
// whole number of cache blocks.
func normalizeChunk(n int) int {
	if n < cacheBlock {
		return cacheBlock
	}
	if n > MaxChunkSize {
		n = MaxChunkSize
	}
	n -= n % cacheBlock
	if n < cacheBlock {
		return cacheBlock
	}
	return n
}

// noteRTT folds one latency-dominated round trip into the moving average
// readChunk uses. The weight is one fifth, which is slow enough that one slow
// packet does not resize every following read and fast enough to settle within a
// few samples.
//
// The sample comes from a listing, not from a bulk read. A read's duration is
// dominated by how many bytes it carries, so feeding it here made every
// bandwidth-limited link look "high latency" and pinned the unit at its
// maximum — without buying a single round trip, because the transfer, not the
// round trip, was the cost.
func (m *FS) noteRTT(d time.Duration) {
	if d <= 0 {
		return
	}
	m.latencyMu.Lock()
	defer m.latencyMu.Unlock()
	if m.latencySamples == 0 {
		m.latency = d
	} else {
		m.latency = (m.latency*4 + d) / 5
	}
	if m.latencySamples < 8 {
		m.latencySamples++
	}
}

// call returns the current caller, under the lock.
//
// Every use of the caller goes through this rather than reading the field,
// because a reconnect replaces the field from the supervisor's goroutine while
// other threads are in the middle of operations. Taking the lock is what makes
// the swap safe; the alternative, an atomic holding an interface, buys nothing
// here because the lock is already held around the surrounding state changes.
func (m *FS) call() Backend {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.caller
}

const noHandle = ^uint64(0)
