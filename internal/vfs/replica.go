package vfs

import (
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/ispengya/peerfold/internal/index"
	"github.com/ispengya/peerfold/internal/node"
)

// SnapshotBackend returns a complete tree at the numbered event boundary.
// Paths use the same aggregated namespace as Watch. Consumers discard queued
// events at or below the snapshot boundary, then apply every later revision.
type SnapshotBackend interface {
	Snapshot() ([]node.Node, uint64, error)
}

// ensureMetadata serializes snapshot installation with event application. No
// filesystem lock is held over network IO. The watch transport keeps draining
// events while the consumer is paused; overflow produces an explicit reset.
func (m *FS) ensureMetadata() error {
	if _, ok := m.call().(SnapshotBackend); !ok {
		return nil
	}
	m.metadataSync.Lock()
	defer m.metadataSync.Unlock()
	m.mu.Lock()
	ready := m.metadata != nil
	backend := m.caller
	disconnected := m.isDisconnected
	m.mu.Unlock()
	if disconnected {
		return errOffline
	}
	if ready {
		return nil
	}
	started := time.Now()
	// Subscribe before requesting the snapshot, including on first lookup.
	backend.Watch()
	m.metrics.snapshots.Add(1)
	nodes, seq, err := backend.(SnapshotBackend).Snapshot()
	if err != nil {
		return err
	}
	ix := &index.Index{}
	for i := range nodes {
		p := strings.TrimPrefix(nodes[i].Path, "/")
		if !node.ValidRelPath(p) || nodes[i].Kind == node.KindDeleted {
			return fmt.Errorf("invalid snapshot path %q", nodes[i].Path)
		}
		nodes[i].Path = p
	}
	ix.Apply("tree", nodes)
	m.mu.Lock()
	m.metadata = ix
	m.metadataNumbered = true
	m.lastSeq = seq
	m.isStale = false
	// Snapshot is newer than the previous connection's event view. Local
	// pending creations remain overlaid until the owner reports them.
	clear(m.events)
	for p, n := range m.localCommits {
		current, exists := ix.Lookup("tree", strings.TrimPrefix(p, "/"))
		if !exists || (current.Ctime != 0 && n.Ctime != 0 && current.Ctime >= n.Ctime) {
			delete(m.localCommits, p)
			continue
		}
		m.events[p] = n
		m.replicaApplyLocked(n)
	}
	// A snapshot can repair a missed size/content event for an already-open
	// file. Refresh clean handles too; otherwise stat says new size while Read
	// still uses the handle's old EOF. Dirty handles retain their unsaved bytes.
	for _, h := range m.files {
		h.directoryEntries = nil
		h.directoryLoaded = false
		if h.kind != node.KindFile || !h.isClean() {
			continue
		}
		n, ok := ix.Lookup("tree", strings.TrimPrefix(h.path, "/"))
		if !ok || n.Kind != node.KindFile {
			continue
		}
		h.size, h.contentSize = n.Size, n.Size
		discardSpool(h.spool)
		h.spool = nil
		h.writes = map[int64][]byte{}
		h.loaded = n.Size == 0
		h.lastChunk = -1
	}
	m.mu.Unlock()
	// A refresh also retires bytes fetched without the missed owner's event.
	m.cache.clear()
	log.Printf("mount: metadata snapshot entries=%d revision=%d took=%s", len(nodes), seq, time.Since(started))
	return nil
}

func (m *FS) replica() *index.Index {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.metadata
}

// replicaApplyLocked also serves acknowledged local operations. Caller holds
// FS.mu; index methods never acquire FS.mu in the other direction.
func (m *FS) replicaApplyLocked(nodes ...node.Node) {
	if m.metadata == nil {
		return
	}
	out := make([]node.Node, len(nodes))
	for i, n := range nodes {
		n.Path = strings.TrimPrefix(n.Path, "/")
		out[i] = n
	}
	m.metadata.Apply("tree", out)
}

// SyncMetadata prepares the replica before publishing mount readiness.
func (m *FS) SyncMetadata() error { return m.ensureMetadata() }

// refreshMetadataAfterMutation bridges the watcher delay after an owner ack.
func (m *FS) refreshMetadataAfterMutation(path string) {
	c, ok := m.call().(interface {
		Metadata(string) (node.Node, error)
	})
	if !ok {
		return
	}
	n, err := c.Metadata(path)
	if err != nil {
		return
	}
	n.Path = path
	m.mu.Lock()
	m.events[path] = n
	m.localCommits[path] = n
	m.replicaApplyLocked(n)
	delete(m.pendingPaths, path)
	m.mu.Unlock()
	m.directories.applyListingEvents([]node.Node{n}, nil)
}
