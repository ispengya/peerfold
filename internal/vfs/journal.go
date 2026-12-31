package vfs

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ispengya/peerfold/internal/proto"
)

// One private, closed record before the first wire byte. This protects a
// mount process exit, not power loss on the mount. Only the owner's normal
// durability protocol can turn a save into a successful fsync.
type journalRecord struct {
	Path   string         `json:"path"`
	Commit proto.CommitID `json:"commit"`
	Saved  time.Time      `json:"saved_at"`
}

func openRecovery(dir string) (*os.Root, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("unsafe recovery directory")
	}
	return os.OpenRoot(dir)
}

func stageCommit(dir, path string, id proto.CommitID, s *fileSnapshot) (func(), error) {
	root, err := openRecovery(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	name := "pending-" + id.Operation
	tmp := ".writing-" + id.Operation
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	err = json.NewEncoder(f).Encode(journalRecord{path, id, time.Now().UTC()})
	if err == nil {
		if int64(len(s.body)) == s.size {
			_, err = f.Write(s.body)
		} else {
			_, err = io.CopyN(f, io.NewSectionReader(s.reader, 0, s.size), s.size)
		}
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = root.Rename(tmp, name)
	}
	if err != nil {
		root.Remove(tmp)
		return nil, err
	}
	return func() {
		root, e := openRecovery(dir)
		if e != nil {
			log.Printf("mount: cannot open recovery directory: %v", e)
			return
		}
		defer root.Close()
		if e := root.Remove(name); e != nil {
			log.Printf("mount: cannot remove completed record %s: %v", name, e)
		}
	}, nil
}

// An interrupted publication is never replayed automatically. Export it as
// an ordinary recovery copy, even if the prior response may have succeeded.
func recoverInterrupted(dir string) {
	if dir == "" {
		return
	}
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return
	}
	root, err := openRecovery(dir)
	if err != nil {
		log.Printf("mount: recovery unavailable: %v", err)
		return
	}
	defer root.Close()
	entries, err := os.ReadDir(dir)
	if err != nil {
		log.Printf("mount: recovery list: %v", err)
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "pending-") || !entry.Type().IsRegular() {
			continue
		}
		target := "unsaved-" + rand.Text()
		if err := exportInterrupted(root, name, target); err != nil {
			log.Printf("mount: keeping interrupted record %s: %v", name, err)
		} else {
			log.Printf("mount: review interrupted save at %s", filepath.Join(dir, target))
		}
	}
}

func exportInterrupted(root *os.Root, name, target string) error {
	if err := copyRecord(root, name, target); err != nil {
		return err
	}
	return root.Remove(name)
}

func copyRecord(root *os.Root, name, target string) error {
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	line, err := r.ReadSlice('\n')
	if err != nil {
		return err
	}
	var rec journalRecord
	if json.Unmarshal(line, &rec) != nil || "pending-"+rec.Commit.Operation != name || rec.Commit.Result == "" {
		return fmt.Errorf("invalid journal header")
	}
	size, err := proto.RevisionSize(rec.Commit.Result)
	if err != nil {
		return err
	}
	hash := sha256.New()
	n, err := io.Copy(hash, r)
	if err != nil || n != size || fmt.Sprintf("%x:%d", hash.Sum(nil), n) != rec.Commit.Result {
		return fmt.Errorf("incomplete journal body")
	}
	return writeRecovery(root, target, io.NewSectionReader(f, int64(len(line)), size), map[string]any{"path": rec.Path, "expected_revision": rec.Commit.Expected, "result_revision": rec.Commit.Result, "unconfirmed_commit": rec.Commit, "saved_at": rec.Saved})
}
