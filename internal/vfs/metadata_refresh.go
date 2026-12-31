package vfs

import (
	"log"
	"strings"
	"time"

	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

// Only overlapping requests may share an owner sample. A later OPEN must
// still see an atomic replacement even if its watch event hasn't arrived.
type metadataFlight struct {
	done       chan struct{}
	code       int
	superseded bool // an accepted local change or event now owns this name
}

// Called with mu. Forget only active requests, without retaining a generation
// for every path ever opened. Clearing the map at a session boundary instead
// makes outstanding requests fail closed, even across a rapid reconnect.
func (m *FS) supersedeMetadataLocked(path string, subtree bool) {
	if f := m.metadataFlights[path]; f != nil {
		f.superseded = true
		delete(m.metadataFlights, path)
	}
	if subtree {
		for p, f := range m.metadataFlights {
			if strings.HasPrefix(p, path+"/") {
				f.superseded = true
				delete(m.metadataFlights, p)
			}
		}
	}
}

type metadataBackend interface {
	Metadata(string) (node.Node, error)
}

type openBackend interface {
	OpenMetadata(string, node.Node, bool) (node.OpenResult, error)
}

// Interleaved scans can span several directories. During a scan leave disk
// reads to parallel READs. This history never determines freshness.
type openHistory struct {
	recent [8]struct {
		dir string
		at  time.Time
	}
	next int
}

func (h *openHistory) scanning(dir string, now time.Time) bool {
	// A tree search may touch only one small file per directory. A burst
	// filling the window within 10 ms also indicates an active scan.
	scan := now.Sub(h.recent[h.next].at) < 10*time.Millisecond
	for _, r := range h.recent {
		if r.dir == dir && now.Sub(r.at) < 100*time.Millisecond {
			scan = true
			break
		}
	}
	h.recent[h.next].dir, h.recent[h.next].at = dir, now
	h.next = (h.next + 1) % len(h.recent)
	return scan
}

func (m *FS) openHintLocked(path string) (node.Node, bool) {
	if m.metadata == nil {
		return node.Node{}, false
	}
	if _, pending := m.pendingPaths[path]; pending {
		return node.Node{}, false
	}
	n, ok := m.metadata.Lookup("tree", strings.TrimPrefix(path, "/"))
	if !ok {
		return node.Node{}, false
	}
	n.Path = path
	if m.opts.SmallFilePrefetch <= 0 || n.Kind != node.KindFile || n.Nlink != 1 || n.Size <= 0 || n.Size > int64(min(proto.MaxOpenBytes, m.opts.BufferLimit, m.opts.BufferTotal)) {
		return n, false
	}
	dir, _, _ := SplitParent(path)
	return n, !m.openHistory.scanning(dir, time.Now()) && m.cache.cold(path)
}

// macOS can serialize OPENs from a process before they reach the server.
// Bound the entire wait, including pool admission and older servers. Keep
// the slot and failed flight until the underlying call actually returns.
// This bounds stuck workers and prevents immediate retries piling up.
const openProbeTimeout = 1500 * time.Millisecond

func (m *FS) probeOpen(c metadataBackend, path string, f *metadataFlight, known node.Node, prefetch bool) (node.OpenResult, error) {
	select {
	case m.openProbes <- struct{}{}:
	default:
		return node.OpenResult{}, errStr("OPEN metadata busy")
	}
	type result struct {
		open node.OpenResult
		err  error
	}
	m.metrics.openProbes.Add(1)
	ready := make(chan result)
	expired := make(chan struct{})
	go func() {
		var r result
		if backend, ok := c.(openBackend); ok && known.Path != "" {
			r.open, r.err = backend.OpenMetadata(path, known, prefetch)
		} else {
			r.open.Node, r.err = c.Metadata(path)
		}
		<-m.openProbes
		select {
		case ready <- r:
		case <-expired:
			m.mu.Lock()
			if m.metadataFlights[path] == f {
				delete(m.metadataFlights, path)
			}
			m.mu.Unlock()
		}
	}()
	select {
	case r := <-ready:
		return r.open, r.err
	case <-time.After(openProbeTimeout):
		close(expired)
		log.Printf("mount: OPEN metadata timeout path=%s after=%s", path, openProbeTimeout)
		return node.OpenResult{}, errProbeExpired
	}
}

const errProbeExpired = errStr("OPEN metadata timeout")

func (m *FS) refreshMetadata(path string, mutation bool) int {
	if node.IsGitPath(path) {
		return -ENOENT
	}
	m.mu.Lock()
	if m.isDisconnected {
		m.mu.Unlock()
		return -EIO
	}
	c, ok := m.caller.(metadataBackend)
	if !ok {
		m.mu.Unlock()
		return 0
	}
	if f := m.metadataFlights[path]; f != nil && !mutation {
		m.mu.Unlock()
		select {
		case <-f.done:
			return f.code
		case <-time.After(openProbeTimeout):
			return -EIO
		}
	}
	// A mutation must sample after its acknowledgement. Never join an OPEN
	// which might have observed the pre-mutation object.
	f := &metadataFlight{done: make(chan struct{})}
	m.metadataFlights[path] = f
	var known node.Node
	var prefetch bool
	if !mutation {
		known, prefetch = m.openHintLocked(path)
	}
	m.mu.Unlock()
	var sample node.OpenResult
	var err error
	if mutation {
		sample.Node, err = c.Metadata(path)
	} else {
		sample, err = m.probeOpen(c, path, f, known, prefetch)
	}
	sample.Node.Path = path
	if len(sample.Body) > 0 {
		m.metrics.openBodies.Add(1)
		m.metrics.bytes.Add(uint64(len(sample.Body)))
	}
	changed := false
	if err == errProbeExpired {
		f.code = -EIO
	} else {
		m.metadataSync.Lock()
		m.mu.Lock()
		f.code, changed = m.installMetadataLocked(f, sample, err, mutation)
		m.mu.Unlock()
		if changed && mutation {
			m.directories.applyListingEvents([]node.Node{sample.Node}, nil)
		}
		m.metadataSync.Unlock()
	}
	close(f.done)
	if changed && !mutation {
		if hook := m.invalidateHook(); hook != nil {
			hook(path)
		}
	}
	return f.code
}

// The request itself never holds metadataSync or mu. Serialize only the
// commit with the watcher's replica, directory and content invalidations.
func (m *FS) installMetadataLocked(f *metadataFlight, sample node.OpenResult, err error, mutation bool) (int, bool) {
	n := sample.Node
	path := n.Path
	if m.isDisconnected {
		return -EIO, false
	}
	if m.metadataFlights[path] != f {
		// NFS follows this call with Lstat, which resolves the newer state.
		if f.superseded {
			return errnoFor(err), false
		}
		return -EIO, false
	}
	delete(m.metadataFlights, path)
	if err != nil {
		return errnoFor(err), false
	}
	if m.deletedAncestorLocked(path) {
		return -ENOENT, false
	}
	if !mutation {
		current, known := m.events[path]
		if !known && m.metadata != nil {
			current, known = m.metadata.Lookup("tree", strings.TrimPrefix(path, "/"))
			current.Path = path
		}
		if known && current == n {
			// Only seed an unchanged replica. Otherwise let the invalidation
			// below retire old handles and fetch fresh bytes on demand.
			if len(sample.Body) > 0 && len(sample.Body) <= proto.MaxOpenBytes && int64(len(sample.Body)) == n.Size && n.Kind == node.KindFile && n.Nlink == 1 {
				m.cache.seedSmallFile(path, sample.Body, n.ReadStamp())
			}
			return 0, false
		}
	}
	m.events[path] = n
	m.localCommits[path] = n
	m.replicaApplyLocked(n)
	for _, h := range m.files {
		if h.path == path {
			h.refreshClean(n)
		}
	}
	m.cache.invalidate(path)
	if mutation {
		delete(m.pendingPaths, path)
		delete(m.pendingUploaded, path)
		delete(m.pendingContent, path)
	}
	return 0, true
}

// RevalidateOpen bridges the interval between an owner-side atomic rename and
// its watch event. The NFS client uses the OPEN size for mmap and read-ahead.
func (m *FS) RevalidateOpen(path string) int {
	return m.refreshMetadata(path, false)
}
