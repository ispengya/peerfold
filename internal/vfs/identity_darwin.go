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

// OpenForTruncate is go-nfs's temporary O_WRONLY descriptor for SETATTR.
func (m *FS) OpenForTruncate(path string) (uint64, int) {
	return m.openFile(path, OReadWrite, true)
}
