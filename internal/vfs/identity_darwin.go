package vfs

import (
	"strings"

	"github.com/ispengya/peerfold/internal/node"
)

// CommittedInode reports the driver ID of the last atomic replacement acknowledged by the owner
// for this open file. An unrelated watcher update must never rebind a writer.
func (m *FS) CommittedInode(fh uint64) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if h := m.files[fh]; h != nil {
		return h.committedIno
	}
	return 0
}

// RevalidateOpen bridges the interval between an owner-side atomic rename and
// its watch event. The NFS client uses the OPEN size for mmap and read-ahead.
func (m *FS) RevalidateOpen(path string) int {
	if m.offline() {
		return -EIO
	}
	m.metadataSync.Lock()
	c, ok := m.call().(interface {
		Metadata(string) (node.Node, error)
	})
	if !ok {
		m.metadataSync.Unlock()
		return 0
	}
	n, err := c.Metadata(path)
	if err != nil {
		m.metadataSync.Unlock()
		return errnoFor(err)
	}
	n.Path = path
	m.mu.Lock()
	current, known := m.events[path]
	if !known && m.metadata != nil {
		current, known = m.metadata.Lookup("tree", strings.TrimPrefix(path, "/"))
		current.Path = path
	}
	if known && current == n {
		m.mu.Unlock()
		m.metadataSync.Unlock()
		return 0
	}
	m.events[path] = n
	m.localCommits[path] = n
	m.replicaApplyLocked(n)
	for _, h := range m.files {
		if h.path == path {
			h.refreshClean(n)
		}
	}
	m.mu.Unlock()
	m.cache.invalidate(path)
	m.metadataSync.Unlock()
	if hook := m.invalidateHook(); hook != nil {
		hook(path)
	}
	return 0
}

// SetattrTruncate associates go-nfs's temporary O_WRONLY descriptor with
// the held NFS open. Without a unique writer, preserve all preconditions.
func (m *FS) SetattrTruncate(fh uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h := m.files[fh]
	if h == nil {
		return
	}
	var writer uint64
	for id, other := range m.files {
		if id == fh || other.path != h.path || other.readOnly {
			continue
		}
		if writer != 0 || !other.isClean() || !other.revisionKnown || other.revision != h.revision {
			return
		}
		writer = id
	}
	h.truncateOwner = writer
}
