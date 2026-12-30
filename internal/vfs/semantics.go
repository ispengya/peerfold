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

func (m *FS) ensureRevision(h *openFile) error {
	m.mu.Lock()
	c, ok := m.caller.(VersionedBackend)
	if !ok || h.revisionKnown {
		m.mu.Unlock()
		return nil
	}
	path := h.path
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
	if h.detached || h.path != path {
		return fmt.Errorf("path changed while reading revision")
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
