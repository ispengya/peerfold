package vfs

import (
	"fmt"
	"io"

	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

// VersionedBackend must never silently downgrade a conditional write.
type VersionedBackend interface {
	Revision(path string) (string, error)
	PutConditional(path string, r io.Reader, durable bool, expected string) error
}

func contentRevision(body []byte) string {
	return proto.ContentRevision(body)
}

// A SETATTR with a single clean writer can reuse its precondition. The
// owner still compares the entire file at publication, so a concurrent
// edit fails the truncate instead of authorizing it with a newer revision.
func (m *FS) inheritTruncateRevisionLocked(h *openFile) {
	var writer *openFile
	for _, other := range m.files {
		if other == h || other.detached || other.path != h.path || other.readOnly {
			continue
		}
		if writer != nil || !other.isClean() || !other.revisionKnown || other.conflict || other.session != h.session || other.owner != h.owner || other.truncateOwner != 0 {
			return
		}
		writer = other
	}
	if writer == nil || writer.revision == "" {
		return
	}
	size, err := proto.RevisionSize(writer.revision)
	if err != nil {
		return
	}
	h.revision, h.revisionKnown, h.truncateOwner = writer.revision, true, writer.fh
	h.size, h.contentSize, h.loaded = size, size, size == 0
}

func (m *FS) ensureRevision(h *openFile) error {
	m.mu.Lock()
	c, ok := m.caller.(VersionedBackend)
	if ok && h.session != m.session {
		m.mu.Unlock()
		return fmt.Errorf("writer belongs to a retired session")
	}
	if !ok || h.revisionKnown {
		m.mu.Unlock()
		return nil
	}
	path := h.path
	observed, _ := m.observedLocked(path)
	m.mu.Unlock()
	revision, err := c.Revision(path)
	if err != nil {
		return err
	}
	// Only Create can reserve a missing name. A stale open must never
	// treat an absent revision as an existing zero-length file.
	if revision == "" {
		return errNotFound
	}
	size, err := proto.RevisionSize(revision)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if h.fh != 0 && m.files[h.fh] != h {
		return fmt.Errorf("file handle retired while reading revision")
	}
	if h.detached || h.path != path || h.session != m.session {
		return fmt.Errorf("path changed while reading revision")
	}
	if observed != "" && observed != revision {
		m.cache.invalidate(path)
		return fmt.Errorf("file changed since last complete read, reopen and merge before saving")
	}
	if !h.revisionKnown {
		h.revision, h.revisionKnown = revision, true
		if h.isClean() {
			discardSpool(h.spool)
			h.spool = nil
			h.size, h.contentSize = size, size
			h.loaded = size == 0
			h.writes = map[int64][]byte{}
		}
	}
	return nil
}

// Chtimes flushes pending contents first, so a later atomic publication cannot
// silently discard the requested timestamp. Unsupported peers fail explicitly.
func (m *FS) Chtimes(path string, atime, mtime proto.FileTime, fh uint64) int {
	return m.applyTimes(path, atime, mtime, fh, "")
}
func (m *FS) ExtraTime(path, which string, value proto.FileTime, fh uint64) int {
	return m.applyTimes(path, proto.FileTime{Mode: "omit"}, value, fh, which)
}
func (m *FS) applyTimes(path string, atime, mtime proto.FileTime, fh uint64, extra string) int {
	m.mu.Lock()
	if h := m.files[fh]; h != nil {
		if h.detached {
			m.mu.Unlock()
			return -EIO
		}
		path = h.path
	}
	m.mu.Unlock()
	cleaned, err := Clean(path)
	if err != nil {
		return -EINVAL
	}
	if node.IsGitPath(cleaned) {
		return -ENOENT
	}
	c, ok := m.call().(interface {
		Chtimes(string, proto.FileTime, proto.FileTime) error
	})
	if !ok {
		return -EOPNOTSUPP
	}
	m.mu.Lock()
	var handles []uint64
	for fh, h := range m.files {
		if !h.detached && h.path == cleaned {
			handles = append(handles, fh)
		}
	}
	m.mu.Unlock()
	for _, fh := range handles {
		if code := m.flushDurable(fh); code != 0 {
			return code
		}
	}
	m.namespaceMu.Lock()
	defer m.namespaceMu.Unlock()
	m.mu.Lock()
	for _, h := range m.files {
		if !h.detached && h.path == cleaned && !h.isClean() {
			m.mu.Unlock()
			return -EIO
		}
	}
	m.mu.Unlock()
	if extra != "" {
		setter, ok := m.call().(interface {
			ExtraTime(string, string, proto.FileTime) error
		})
		if !ok {
			return -EOPNOTSUPP
		}
		err = setter.ExtraTime(cleaned, extra, mtime)
	} else {
		err = c.Chtimes(cleaned, atime, mtime)
	}
	if err != nil {
		return errnoFor(err)
	}
	m.mu.Lock()
	delete(m.events, cleaned)
	delete(m.localCommits, cleaned)
	m.mu.Unlock()
	m.refreshMetadataAfterMutation(cleaned)
	m.directories.invalidateListings(cleaned)
	if m.invalidatePath != nil {
		m.invalidatePath(cleaned)
	}
	return 0
}

func (m *FS) Chmod(path string, mode uint32, fh uint64) int {
	m.mu.Lock()
	if h := m.files[fh]; h != nil {
		if h.detached {
			m.mu.Unlock()
			return -EIO
		}
		path = h.path
	}
	m.mu.Unlock()
	cleaned, err := Clean(path)
	if err != nil {
		return -EINVAL
	}
	if node.IsGitPath(cleaned) {
		return -ENOENT
	}
	if m.offline() {
		return -EIO
	}
	c, ok := m.call().(interface{ Chmod(string, uint32) error })
	if !ok {
		return 0
	} // Legacy fake backends and Windows metadata probes.
	if code := m.flushPath(cleaned); code != 0 {
		return code
	}
	m.namespaceMu.Lock()
	defer m.namespaceMu.Unlock()
	if err := c.Chmod(cleaned, mode); err != nil {
		return errnoFor(err)
	}
	m.refreshMetadataAfterMutation(cleaned)
	if hook := m.invalidateHook(); hook != nil {
		hook(cleaned)
	}
	return 0
}

// Capture the expected target before any source flush or remote query. A
// newer writer appearing during rename must not advance this precondition.
func (m *FS) renameTargetRevision(backend VersionedBackend, path string, n node.Node, absent bool) (*string, error) {
	var expected *string
	if absent {
		// Require absence at publication, even if a concurrent creator
		// reaches the owner before the rename request.
		expected = new(string)
	}
	m.mu.Lock()
	for _, h := range m.files {
		if h.detached || h.path != path {
			continue
		}
		if !h.isClean() || h.conflict {
			m.mu.Unlock()
			return nil, fmt.Errorf("rename: unsaved target")
		}
		if h.readOnly {
			continue
		}
		if !h.revisionKnown || (expected != nil && *expected != h.revision) {
			m.mu.Unlock()
			return nil, fmt.Errorf("rename: conflicting target revisions")
		}
		rev := h.revision
		expected = &rev
	}
	previous, observed := m.editBases.Peek(path)
	if !absent && !observed {
		previous, observed = m.movedBases.Peek(path)
	}
	m.mu.Unlock()
	if absent && observed {
		return nil, fmt.Errorf("rename: previously observed target disappeared")
	}
	if expected != nil {
		return expected, nil
	}
	if observed {
		return &previous, nil
	}
	rev, err := m.renameRevision(backend, path, n)
	if err == nil && rev == "" {
		return nil, errNotFound
	}
	return &rev, err
}

// The stamp only selects a complete cached sample. The owner compares the
// full content digest under its publication lock, even on a cache hit.
func (m *FS) renameRevision(backend VersionedBackend, path string, n node.Node) (string, error) {
	if n.Kind == node.KindFile && n.Nlink == 1 && n.Size > 0 && n.Size <= cacheBlock {
		stamp := n.ReadStamp()
		c := m.cache
		c.mu.Lock()
		gen := c.gen[path]
		body := c.items[blockKey{path: path, gen: gen}]
		ok := gen != 0 && c.stamps[path] == stamp && int64(len(body)) == n.Size
		c.mu.Unlock()
		if ok {
			return contentRevision(body), nil
		}
	}
	return backend.Revision(path)
}
