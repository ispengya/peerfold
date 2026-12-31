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
	if h == nil || h.isClean() || (h.recovered && h.recoveredVersion == h.version) {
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
	failed := h.failedCommit
	storageError := ""
	if h.storageErr != nil {
		storageError = h.storageErr.Error()
	}
	m.mu.Unlock()
	dir := m.opts.RecoveryDir
	root, err := openRecovery(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	name := "unsaved-" + rand.Text()
	if err := writeRecovery(root, name, snapshot.reader, map[string]any{"path": path, "expected_revision": expected, "result_revision": snapshot.revision, "unconfirmed_commit": failed, "saved_at": time.Now().UTC(), "storage_error": storageError}); err != nil {
		return err
	}
	m.mu.Lock()
	changed := m.files[fh] != h || h.version != version
	var cleanup func()
	if !changed {
		h.recoveredVersion, h.recovered = version, true
		cleanup = h.journalCleanup
		h.journalCleanup = nil
	}
	m.mu.Unlock()
	if cleanup != nil {
		cleanup()
	}
	log.Printf("mount: unsaved contents for %s preserved at %s", path, filepath.Join(dir, name))
	if changed {
		return fmt.Errorf("handle changed while preserving unsaved contents")
	}
	return nil
}

func writeRecovery(root *os.Root, name string, body io.Reader, record any) error {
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
	_, err = io.Copy(file, body)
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
	err = json.NewEncoder(metadata).Encode(record)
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
	return nil
}
