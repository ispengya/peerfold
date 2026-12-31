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

// OpenForTruncate is go-nfs's temporary O_WRONLY descriptor for SETATTR.
func (m *FS) OpenForTruncate(path string) (uint64, int) {
	return m.openFile(path, OReadWrite, true)
}

// ReadNFS handles READs whose temporary descriptors do not survive an RPC.
func (m *FS) ReadNFS(path string, buf []byte, off int64, fh uint64) int {
	return m.read(path, buf, off, fh, true)
}

// macOS can satisfy a zero-length read directly from OPEN, without a READ.
// Record only a first observation. A later OPEN for writing must never
// replace an existing draft's precondition, even if the owner truncated it.
func (m *FS) RevalidateNFSOpen(path string) int {
	if code := m.RevalidateOpen(path); code != 0 {
		return code
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.metadata == nil {
		return 0
	}
	n, ok := m.metadata.Lookup("tree", strings.TrimPrefix(path, "/"))
	if ok && n.Kind == node.KindFile && n.Size == 0 && n.Nlink == 1 {
		if _, known := m.observedLocked(path); !known {
			m.rememberBaseLocked(path, contentRevision(nil))
		}
	}
	return 0
}
