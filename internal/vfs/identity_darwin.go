package vfs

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
	return m.refreshMetadata(path, false)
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
		if other.detached || id == fh || other.path != h.path || other.readOnly {
			continue
		}
		if writer != 0 || !other.isClean() || !other.revisionKnown || other.revision != h.revision {
			return
		}
		writer = id
	}
	h.truncateOwner = writer
}
