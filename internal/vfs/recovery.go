package vfs

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"
)

// preserveFailedClose exports unsaved content before releasing its handle.
func (m *FS) preserveFailedClose(fh uint64) error {
	if m.opts.RecoveryDir == "" {
		if _, versioned := m.call().(VersionedBackend); versioned {
			return fmt.Errorf("recovery directory is not configured")
		}
		return nil
	}
	m.mu.Lock()
	h := m.files[fh]
	if h == nil || h.isClean() {
		m.mu.Unlock()
		return nil
	}
	snapshot, err := m.snapshotLocked(h)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	defer snapshot.close()
	path, version, expected := h.path, h.version, h.revision
	storageError := ""
	if h.storageErr != nil {
		storageError = h.storageErr.Error()
	}
	m.mu.Unlock()
	dir := m.opts.RecoveryDir
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("unsafe recovery directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	name := "unsaved-" + rand.Text()
	if err := root.Mkdir(name, 0700); err != nil {
		return err
	}
	recoveryRoot, err := root.OpenRoot(name)
	if err != nil {
		return err
	}
	defer recoveryRoot.Close()
	file, err := recoveryRoot.OpenFile("content", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, snapshot.reader)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	metadata, err := recoveryRoot.OpenFile("metadata.json", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(metadata).Encode(map[string]any{"path": path, "expected_revision": expected, "saved_at": time.Now().UTC(), "storage_error": storageError})
	if err == nil {
		err = metadata.Sync()
	}
	closeErr = metadata.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	for _, r := range []*os.Root{recoveryRoot, root} {
		f, e := r.Open(".")
		if e == nil {
			_ = f.Sync()
			_ = f.Close()
		}
	}
	m.mu.Lock()
	changed := m.files[fh] != h || h.version != version
	if !changed {
		h.recoveredVersion, h.recovered = version, true
	}
	m.mu.Unlock()
	log.Printf("mount: unsaved contents for %s preserved at %s", path, filepath.Join(dir, name))
	if changed {
		return fmt.Errorf("handle changed while preserving unsaved contents")
	}
	return nil
}
