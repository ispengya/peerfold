package vfs

import (
	"strings"
	"time"

	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

type SymlinkBackend interface {
	Symlink(target, path string) error
	Readlink(path string) (string, error)
}

func linkRelativePath(path string) (string, bool) {
	parts := strings.SplitN(strings.TrimPrefix(path, "/"), "/", 3)
	if len(parts) != 3 || parts[2] == "" {
		return "", false
	}
	return parts[2], true
}

func (m *FS) Symlink(target, newpath string) int {
	cleaned, err := Clean(newpath)
	if err != nil {
		return -EINVAL
	}
	rel, ok := linkRelativePath(cleaned)
	if !ok {
		return -EPERM
	}
	if resolved, err := proto.RelativeLinkTarget(rel, target); err != nil || node.IsGitPath(resolved) {
		return -EACCES
	}
	if m.offline() {
		return -EIO
	}
	c, ok := m.call().(SymlinkBackend)
	if !ok {
		return -EOPNOTSUPP
	}
	m.namespaceMu.Lock()
	defer m.namespaceMu.Unlock()
	if _, _, code := m.lookupParent(cleaned); code != 0 {
		return code
	}
	if _, code := m.lookupEntry(cleaned, true); code == 0 {
		return -EEXIST
	} else if code != -ENOENT {
		return code
	}
	if err := c.Symlink(target, cleaned); err != nil {
		return errnoFor(err)
	}
	m.mu.Lock()
	m.events[cleaned] = node.Node{Path: cleaned, Kind: node.KindSymlink, Mode: 0777, Size: int64(len(target)), Mtime: time.Now().UnixNano()}
	m.replicaApplyLocked(m.events[cleaned])
	m.pendingPaths[cleaned] = node.KindSymlink
	m.pendingUploaded[cleaned] = int64(len(target))
	m.mu.Unlock()
	m.directories.invalidateListings(cleaned)
	m.refreshMetadataAfterMutation(cleaned)
	if m.invalidatePath != nil {
		m.invalidatePath(cleaned)
	}
	return 0
}

func (m *FS) Readlink(path string) (int, string) {
	cleaned, err := Clean(path)
	if err != nil {
		return -EINVAL, ""
	}
	if node.IsGitPath(cleaned) {
		return -ENOENT, ""
	}
	rel, ok := linkRelativePath(cleaned)
	if !ok {
		return -EINVAL, ""
	}
	if m.offline() {
		return -EIO, ""
	}
	c, ok := m.call().(SymlinkBackend)
	if !ok {
		return -EOPNOTSUPP, ""
	}
	// The owner validates the actual leaf, including entries newer than its index.
	target, err := c.Readlink(cleaned)
	if err != nil {
		return errnoFor(err), ""
	}
	if resolved, err := proto.RelativeLinkTarget(rel, target); err != nil || node.IsGitPath(resolved) {
		return -EACCES, ""
	}
	return 0, target
}
