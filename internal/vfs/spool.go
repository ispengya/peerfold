package vfs

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func newSpool(dir string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("unsafe spool directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for i := 0; i < 10; i++ {
		name := "buffer-" + rand.Text()
		f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if os.IsExist(err) {
			continue
		}
		return f, err
	}
	return nil, fmt.Errorf("cannot create unique spool")
}

func discardSpool(f *os.File) {
	if f != nil {
		name := f.Name()
		_ = f.Close()
		_ = os.Remove(name)
	}
}

func (h *openFile) spill() error {
	if h.spool != nil {
		return nil
	}
	f, err := newSpool(h.spoolDir)
	if err != nil {
		return err
	}
	if err = f.Truncate(h.size); err != nil {
		discardSpool(f)
		return err
	}
	for off, data := range h.writes {
		if _, err := f.WriteAt(data, off); err != nil {
			discardSpool(f)
			return err
		}
	}
	h.spool = f
	h.writes = map[int64][]byte{}
	return nil
}

// prepareBufferLocked enforces the aggregate retained buffer budget. Disk
// publication snapshots are serialized independently by each handle's commitMu.
func (m *FS) prepareBufferLocked(h *openFile, projected int64) error {
	if h.spoolDir == "" || h.spool != nil {
		return nil
	}
	var total int64
	for _, other := range m.files {
		if other == h || other.spool != nil {
			continue
		}
		for _, data := range other.writes {
			total += int64(cap(data))
		}
	}
	threshold := m.opts.WriteMemoryLimit
	if threshold <= 0 {
		threshold = 1 << 20
	}
	budget := m.opts.WriteMemoryTotal
	if budget <= 0 {
		budget = 64 << 20
	}
	// Reserve geometric-growth headroom instead of accounting only slice length.
	if projected < 0 || projected > (1<<62)-1 {
		return fmt.Errorf("write size overflow")
	}
	reserve := projected * 2
	if projected > int64(threshold) || total+reserve > int64(budget) {
		return h.spill()
	}
	return nil
}

type fileSnapshot struct {
	body     []byte
	reader   io.ReadSeeker
	file     *os.File
	size     int64
	revision string
}

func (s *fileSnapshot) close() { discardSpool(s.file) }

// snapshotLocked returns with FS.mu held, but performs large disk copies with
// it released. Pin a second descriptor so close/rename cannot invalidate IO; a
// changed version is refused instead of publishing a mixture of file states.
func (m *FS) snapshotLocked(h *openFile) (*fileSnapshot, error) {
	if h.spool == nil {
		return h.snapshotLocked()
	}
	source := h.spool
	version, size, path, dir := h.version, h.size, h.path, h.spoolDir
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	pinned, err := root.Open(filepath.Base(source.Name()))
	_ = root.Close()
	if err != nil {
		return nil, err
	}
	info, err := pinned.Stat()
	if err != nil {
		pinned.Close()
		return nil, err
	}
	original, err := source.Stat()
	if err != nil || !os.SameFile(info, original) {
		pinned.Close()
		return nil, fmt.Errorf("staging file identity changed")
	}
	hook := m.beforeSnapshotCopy
	m.mu.Unlock()
	if hook != nil {
		hook()
	}
	snapshot, copyErr := copySpoolSnapshot(pinned, size, dir)
	_ = pinned.Close()
	m.mu.Lock()
	if copyErr != nil {
		return nil, copyErr
	}
	if m.files[h.fh] != h || h.version != version || h.size != size || h.path != path || h.spool != source {
		snapshot.close()
		return nil, fmt.Errorf("staging content changed while snapshot was copied; retry save")
	}
	return snapshot, nil
}

// snapshotLocked pins immutable bytes for upload while later writes proceed.
func (h *openFile) snapshotLocked() (*fileSnapshot, error) {
	if h.spool == nil {
		body := h.content()
		return &fileSnapshot{body: body, reader: bytes.NewReader(body), size: int64(len(body)), revision: contentRevision(body)}, nil
	}
	return copySpoolSnapshot(h.spool, h.size, h.spoolDir)
}

func copySpoolSnapshot(source *os.File, size int64, dir string) (*fileSnapshot, error) {
	f, err := newSpool(dir)
	if err != nil {
		return nil, err
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, hash), io.NewSectionReader(source, 0, size))
	if err != nil || n != size {
		discardSpool(f)
		return nil, fmt.Errorf("snapshot incomplete: %d/%d: %v", n, size, err)
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		discardSpool(f)
		return nil, err
	}
	return &fileSnapshot{reader: f, file: f, size: n, revision: fmt.Sprintf("%x:%d", hash.Sum(nil), n)}, nil
}

func (m *FS) spoolDirectory() string {
	if m.opts.SpoolDir != "" {
		return m.opts.SpoolDir
	}
	if m.opts.RecoveryDir != "" {
		return filepath.Join(m.opts.RecoveryDir, "spool")
	}
	return ""
}

// Large original contents are loaded and verified in bounded wire chunks. A
// failed or stale load is removed without installing a partial writable file.
func (m *FS) loadSpoolContent(h *openFile, path string, expected int64, limit int, version uint64) error {
	f, err := newSpool(h.spoolDir)
	if err != nil {
		return err
	}
	installed := false
	defer func() {
		if !installed {
			discardSpool(f)
		}
	}()
	hash := sha256.New()
	var size int64
	unit := m.readChunk()
	for {
		data, err := m.call().Read(path, size, unit)
		if err != nil {
			return err
		}
		if int64(len(data)) > int64(limit)-size {
			return fmt.Errorf("file exceeds write buffer limit")
		}
		if len(data) == 0 {
			break
		}
		if _, err := io.MultiWriter(f, hash).Write(data); err != nil {
			return err
		}
		size += int64(len(data))
		if len(data) < unit {
			break
		}
	}
	revision := fmt.Sprintf("%x:%d", hash.Sum(nil), size)
	m.mu.Lock()
	defer m.mu.Unlock()
	if h.loaded {
		return nil
	}
	if m.files[h.fh] != h || h.path != path || h.version != version {
		return fmt.Errorf("file changed while loading original")
	}
	if size < expected {
		return fmt.Errorf("incomplete original content")
	}
	if h.revisionKnown && revision != h.revision {
		return fmt.Errorf("econflict: original content changed while loading")
	}
	discardSpool(h.spool)
	h.spool = f
	h.size = size
	h.loaded = true
	h.writes = map[int64][]byte{}
	installed = true
	return nil
}
