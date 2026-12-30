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
	m.metadataSync.Lock()
	defer m.metadataSync.Unlock()
	m.mu.Lock()
	ready := m.metadata != nil
	caller := m.caller
	backend, supported := caller.(SnapshotBackend)
	disconnected := m.isDisconnected
	m.mu.Unlock()
	if !supported {
		return nil
	}
	if disconnected {
		return errOffline
	}
	if ready {
		return nil
	}
	started := time.Now()
	// Subscribe before requesting the snapshot, including on first lookup.
	caller.Watch()
	m.metrics.snapshots.Add(1)
	ix, seq, count, err := readReplica(backend)
	if err != nil {
		return err
	}
	m.mu.Lock()
	if m.isDisconnected {
		m.mu.Unlock()
		return errOffline
	}
	if m.metadataNumbered && seq < m.lastSeq {
		m.mu.Unlock()
		return fmt.Errorf("metadata snapshot revision %d predates received events", seq)
	}
	// A snapshot can skip a whole withdrawal/republication cycle. Compare
	// the synthetic owner and real share roots before overlaying local edits.
	roots := map[string]node.Node{}
	owners, _ := ix.Children("tree", "")
	for _, o := range owners {
		roots["/"+o.Path] = o
		shares, _ := ix.Children("tree", o.Path)
		for _, s := range shares {
			if s.Kind == node.KindDir {
				roots["/"+s.Path] = s
			}
		}
	}
	var retired []string
	for p, old := range m.roots {
		next, ok := roots[p]
		if !ok || old.Ino != next.Ino || old.Dev != next.Dev {
			m.retireRootLocked(p)
			m.forgetSubtreeLocked(p, make(map[string]struct{}))
			retired = append(retired, p)
		}
	}
	m.roots = roots
	withdraw := m.onWithdraw
	clear(m.metadataFlights)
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
		h.refreshClean(n)
	}
	m.mu.Unlock()
	if withdraw != nil {
		for _, p := range retired {
			withdraw(p)
		}
	}
	// A refresh also retires bytes fetched without the missed owner's event.
	m.cache.clear()
	log.Printf("mount: metadata snapshot entries=%d revision=%d took=%s", count, seq, time.Since(started))
	return nil
}

// Build privately. Drain even after rejecting a path so the next control
// reply on the connection cannot be confused with this snapshot's tail.
func readReplica(backend SnapshotBackend) (*index.Index, uint64, int, error) {
	var ix *index.Index
	var invalid error
	count := 0
	accept := func(hint int, nodes []node.Node) {
		if invalid != nil || len(nodes) == 0 {
			return
		}
		visible := nodes[:0]
		for _, n := range nodes {
			p := strings.TrimPrefix(n.Path, "/")
			if !node.ValidRelPath(p) || n.Kind > node.KindSymlink || n.Size < 0 {
				invalid = fmt.Errorf("invalid snapshot path %q", n.Path)
				return
			}
			if !node.IsGitPath(p) {
				n.Path = p
				visible = append(visible, n)
			}
		}
		if ix == nil {
			ix = index.NewSized("tree", hint)
		}
		ix.Apply("tree", visible)
		count += len(visible)
	}
	var seq uint64
	var err error
	if stream, ok := backend.(interface {
		SnapshotBatches(func(int, []node.Node)) (uint64, error)
	}); ok {
		seq, err = stream.SnapshotBatches(accept)
	} else {
		var nodes []node.Node
		nodes, seq, err = backend.Snapshot()
		if err == nil {
			accept(len(nodes), nodes)
		}
	}
	if err != nil {
		return nil, 0, 0, err
	}
	if invalid != nil {
		return nil, 0, 0, invalid
	}
	if ix == nil {
		ix = &index.Index{}
	}
	return ix, seq, count, nil
}

func (m *FS) replica() *index.Index {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.metadata
}

// replicaApplyLocked also serves acknowledged local operations. Caller holds
// FS.mu; index methods never acquire FS.mu in the other direction.
func (m *FS) replicaApplyLocked(nodes ...node.Node) {
	if len(m.metadataFlights) > 0 {
		for _, n := range nodes {
			m.supersedeMetadataLocked(n.Path, n.Kind != node.KindDir)
			if len(m.metadataFlights) == 0 {
				break
			}
		}
	}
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
	m.refreshMetadata(path, true)
}

// refreshClean updates the readable extent without advancing the conditional
// write revision. A writer must still detect concurrent owner modifications.
func (h *openFile) refreshClean(n node.Node) {
	if h.detached || h.kind != node.KindFile || !h.isClean() || n.Kind != node.KindFile {
		return
	}
	h.size, h.contentSize = n.Size, n.Size
	h.linked = n.Nlink > 1
	discardSpool(h.spool)
	h.spool = nil
	clear(h.writes)
	h.loaded = n.Size == 0
	h.lastChunk = -1
}

func (m *FS) removeMetadataLocked(p string) {
	delete(m.localCommits, p)
	delete(m.pendingUploaded, p)
	tombstone := node.Node{Path: p, Kind: node.KindDeleted}
	m.events[p] = tombstone
	m.replicaApplyLocked(tombstone)
}

func (m *FS) renameMetadataLocked(oldPath, newPath string, source node.Node) {
	m.supersedeMetadataLocked(oldPath, true)
	m.supersedeMetadataLocked(newPath, true)
	oldKey := strings.TrimPrefix(oldPath, "/")
	newKey := strings.TrimPrefix(newPath, "/")
	if ix := m.metadata; ix != nil {
		// The watch connection may deliver the entire transaction before
		// the data connection returns. Replaying it would delete the target.
		if current, ok := ix.Lookup("tree", oldKey); ok {
			source = current
		} else if _, exists := ix.Lookup("tree", newKey); exists {
			return
		}
		moved := []node.Node{{Path: oldKey, Kind: node.KindDeleted}, {Path: newKey, Kind: node.KindDeleted}, source}
		moved[2].Path = newKey
		if source.Kind == node.KindDir {
			for _, n := range ix.Descendants("tree", oldKey) {
				n.Path = newKey + strings.TrimPrefix(n.Path, oldKey)
				moved = append(moved, n)
			}
		}
		ix.Apply("tree", moved)
	}
	if source.Kind == node.KindDir {
		for _, table := range []map[string]node.Node{m.events, m.localCommits} {
			for p := range table {
				if strings.HasPrefix(p, oldPath+"/") || strings.HasPrefix(p, newPath+"/") {
					delete(table, p)
				}
			}
		}
	}
	m.events[oldPath] = node.Node{Path: oldPath, Kind: node.KindDeleted}
	delete(m.events, newPath)
	delete(m.localCommits, oldPath)
	delete(m.localCommits, newPath)
}
