package vfs

import (
	"strings"

	"github.com/ispengya/peerfold/internal/node"
)

func (m *FS) Link(oldPath, newPath string) int {
	old, err := Clean(oldPath)
	if err != nil {
		return -EINVAL
	}
	target, err := Clean(newPath)
	if err != nil {
		return -EINVAL
	}
	a, b := strings.Split(strings.TrimPrefix(old, "/"), "/"), strings.Split(strings.TrimPrefix(target, "/"), "/")
	if len(a) < 3 || len(b) < 3 {
		return -EPERM
	}
	if a[0] != b[0] || a[1] != b[1] {
		return -EXDEV
	}
	if m.offline() {
		return -EIO
	}
	c, ok := m.call().(interface{ Link(string, string) error })
	if !ok {
		return -EOPNOTSUPP
	}
	// Include a clean pending zero-byte create and upgrade relaxed saves before
	// making aliases immutable through this writer. Later fsync must not try
	// replacing a linked inode just to finish a previous durability request.
	m.mu.Lock()
	var sourceHandles []uint64
	for fh, h := range m.files {
		if !h.detached && h.path == old {
			sourceHandles = append(sourceHandles, fh)
		}
	}
	m.mu.Unlock()
	for _, fh := range sourceHandles {
		if code := m.flushDurable(fh); code != 0 {
			return code
		}
	}
	m.namespaceMu.Lock()
	defer m.namespaceMu.Unlock()
	n, code := m.lookupEntry(old, true)
	if code != 0 {
		return code
	}
	if n.Kind != node.KindFile {
		return -EPERM
	}
	m.mu.Lock()
	for _, h := range m.files {
		if !h.detached && h.path == old {
			n.Size = h.size
			break
		}
	}
	m.mu.Unlock()
	if _, _, code := m.lookupParent(target); code != 0 {
		return code
	}
	if _, code := m.lookupEntry(target, true); code == 0 {
		return -EEXIST
	} else if code != -ENOENT {
		return code
	}
	m.mu.Lock()
	for _, h := range m.files {
		if !h.detached && h.path == old && !h.isClean() {
			m.mu.Unlock()
			return -EIO
		}
	}
	m.mu.Unlock()
	if err := c.Link(old, target); err != nil {
		return errnoFor(err)
	}
	m.mu.Lock()
	for _, h := range m.files {
		if !h.detached && h.path == old {
			h.linked = true
		}
	}
	m.pendingPaths[target] = node.KindFile
	m.pendingUploaded[target] = n.Size
	if n.Nlink < 1 {
		n.Nlink = 1
	}
	n.Nlink++
	m.events[old] = n
	n.Path = target
	m.events[target] = n
	m.replicaApplyLocked(m.events[old], n)
	m.mu.Unlock()
	m.cache.invalidate(old)
	m.cache.invalidate(target)
	m.directories.invalidateListings(old)
	m.directories.invalidateListings(target)
	m.refreshMetadataAfterMutation(old)
	m.refreshMetadataAfterMutation(target)
	if m.invalidatePath != nil {
		m.invalidatePath(old)
		m.invalidatePath(target)
	}
	return 0
}
