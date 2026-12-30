package vfs

import (
	"log"
	"strings"
	"time"

	"github.com/ispengya/peerfold/internal/node"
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

// macOS can serialize OPENs from a process before they reach the server.
// Bound the entire wait, including pool admission and older servers. Keep
// the slot and failed flight until the underlying call actually returns.
// This bounds stuck workers and prevents immediate retries piling up.
const openProbeTimeout = 1500 * time.Millisecond

func (m *FS) probeOpen(c metadataBackend, path string, f *metadataFlight) (node.Node, error) {
	select {
	case m.openProbes <- struct{}{}:
	default:
		return node.Node{}, errStr("OPEN metadata busy")
	}
	type result struct {
		n   node.Node
		err error
	}
	ready := make(chan result)
	expired := make(chan struct{})
	go func() {
		n, err := c.Metadata(path)
		<-m.openProbes
		select {
		case ready <- result{n, err}:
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
		return r.n, r.err
	case <-time.After(openProbeTimeout):
		close(expired)
		log.Printf("mount: OPEN metadata timeout path=%s after=%s", path, openProbeTimeout)
		return node.Node{}, errProbeExpired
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
	m.mu.Unlock()
	var n node.Node
	var err error
	if mutation {
		n, err = c.Metadata(path)
	} else {
		n, err = m.probeOpen(c, path, f)
	}
	n.Path = path
	changed := false
	if err == errProbeExpired {
		f.code = -EIO
	} else {
		m.metadataSync.Lock()
		m.mu.Lock()
		f.code, changed = m.installMetadataLocked(f, n, err, mutation)
		m.mu.Unlock()
		if changed && mutation {
			m.directories.applyListingEvents([]node.Node{n}, nil)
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
func (m *FS) installMetadataLocked(f *metadataFlight, n node.Node, err error, mutation bool) (int, bool) {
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
