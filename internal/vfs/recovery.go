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
	m.mu.Unlock()
	if h == nil {
		return nil
	}
	// Release, disconnect and unmount can race to preserve the same edit.
	// Serialize with publication, then recheck the handle and version.
	h.commitMu.Lock()
	defer h.commitMu.Unlock()
	m.mu.Lock()
	if m.files[fh] != h || h.isClean() || (h.recovered && h.recoveredVersion == h.version) {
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
	prefix := "unsaved-"
	if storageError != "" {
		// A failed WriteAt may already have changed part of the spool.
		// Retain those bytes for inspection, separate from complete drafts.
		prefix = "incomplete-"
	}
	name := prefix + rand.Text()
	if err := writeRecovery(root, name, snapshot.reader, map[string]any{"path": path, "expected_revision": expected, "result_revision": snapshot.revision, "unconfirmed_commit": failed, "saved_at": time.Now().UTC(), "storage_error": storageError}); err != nil {
		return err
	}
	m.mu.Lock()
	changed := m.files[fh] != h || h.version != version
	var cleanup func()
	if !changed {
		h.recoveredVersion, h.recovered = version, true
		if storageError == "" {
			cleanup = h.journalCleanup
			h.journalCleanup = nil
		}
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
	// Only publish a complete pair. A crash may leave a private staging
	// directory, but it must never look like a usable unsaved-* copy.
	tmp := ".exporting-" + rand.Text()
	if err := root.Mkdir(tmp, 0700); err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			_ = root.RemoveAll(tmp)
		}
	}()
	recoveryRoot, err := root.OpenRoot(tmp)
	if err != nil {
		return err
	}
	err = writeRecoveryFiles(recoveryRoot, body, record)
	closeErr := recoveryRoot.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := root.Rename(tmp, name); err != nil {
		return err
	}
	published = true
	syncRecoveryDir(root)
	return nil
}

func writeRecoveryFiles(recoveryRoot *os.Root, body io.Reader, record any) error {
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
	syncRecoveryDir(recoveryRoot)
	return nil
}

func syncRecoveryDir(root *os.Root) {
	if f, err := root.Open("."); err == nil {
		_ = f.Sync()
		_ = f.Close()
	}
}
