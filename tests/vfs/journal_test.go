package vfs

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestInterruptedCommitRecovery(t *testing.T) {
	const env = "PEERFOLD_TEST_INTERRUPTED_COMMIT"
	const path = "/o/S/f"
	body := bytes.Repeat([]byte("draft\n"), 15000)
	if dir := os.Getenv(env); dir != "" {
		s := &fileSnapshot{reader: bytes.NewReader(body), size: int64(len(body)), revision: contentRevision(body)}
		id := newCommitID(123, contentRevision(nil), s.revision, true)
		if _, err := stageCommit(dir, path, id, s); err != nil {
			t.Fatal(err)
		}
		os.Exit(27)
	}
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestInterruptedCommitRecovery$")
	cmd.Env = append(os.Environ(), env+"="+dir)
	out, err := cmd.CombinedOutput()
	if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 27 {
		t.Fatalf("child: %v %s", err, out)
	}
	opts := DefaultOptions()
	opts.RecoveryDir = dir
	backend := &boundaryBackend{}
	m := New(backend, opts)
	defer m.Close()
	recoverInterrupted(dir)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || !entries[0].IsDir() || backend.puts != 0 {
		t.Fatalf("entries=%v err=%v puts=%d", entries, err, backend.puts)
	}
	copyDir := filepath.Join(dir, entries[0].Name())
	data, err := os.ReadFile(filepath.Join(copyDir, "content"))
	if err != nil || !bytes.Equal(data, body) {
		t.Fatalf("lost draft: %d %v", len(data), err)
	}
	meta, err := os.ReadFile(filepath.Join(copyDir, "metadata.json"))
	var rec map[string]any
	if err != nil || json.Unmarshal(meta, &rec) != nil || rec["path"] != path || rec["result_revision"] != contentRevision(body) {
		t.Fatalf("metadata: %s %v", meta, err)
	}
}

func TestInterruptedCommitCorruption(t *testing.T) {
	dir := t.TempDir()
	body := []byte("important")
	s := &fileSnapshot{body: body, reader: bytes.NewReader(body), size: int64(len(body)), revision: contentRevision(body)}
	id := newCommitID(123, contentRevision(nil), s.revision, true)
	if _, err := stageCommit(dir, "/o/S/f", id, s); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "pending-"+id.Operation)
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] ^= 1
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	recoverInterrupted(dir)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(file) {
		t.Fatalf("entries %v err %v", entries, err)
	}
}
