package vfs

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/iotest"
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
	corrupt := bytes.Clone(data)
	corrupt[len(corrupt)-1] ^= 1
	for name, bad := range map[string][]byte{"header": data[:5], "truncated": data[:len(data)-1], "corrupt": corrupt} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(file, bad, 0600); err != nil {
				t.Fatal(err)
			}
			recoverInterrupted(dir)
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(file) {
				t.Fatalf("entries %v err %v", entries, err)
			}
			if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, bad) {
				t.Fatal("damaged record was modified", err)
			}
		})
	}
}

func TestRecoveryExportFailure(t *testing.T) {
	for _, failure := range []string{"content", "metadata"} {
		t.Run(failure, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			var body io.Reader = bytes.NewReader([]byte("draft"))
			var metadata any = journalRecord{}
			if failure == "content" {
				body = io.MultiReader(body, iotest.ErrReader(io.ErrUnexpectedEOF))
			} else {
				metadata = make(chan int)
			}
			if err := writeRecovery(root, "unsaved-test", body, metadata); err == nil {
				t.Fatal("export succeeded")
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Fatalf("incomplete export visible: %v, %v", entries, err)
			}
		})
	}
}

// Stop after one chunk has reached the staging file. No defers run.
type exitDuringCopy struct{ *bytes.Reader }

func (r exitDuringCopy) ReadAt(p []byte, off int64) (int, error) {
	if off > 0 {
		os.Exit(28)
	}
	return r.Reader.ReadAt(p, off)
}

func TestInterruptedStaging(t *testing.T) {
	const env = "PEERFOLD_TEST_STAGING"
	if dir := os.Getenv(env); dir != "" {
		data := bytes.Repeat([]byte("A"), 2<<20)
		r := exitDuringCopy{bytes.NewReader(data)}
		switch os.Getenv(env + "_STEP") {
		case "spool":
			f, err := newSpool(filepath.Join(dir, "spool"))
			if err != nil {
				t.Fatal(err)
			}
			_, err = io.Copy(f, io.NewSectionReader(r, 0, int64(len(data))))
			t.Fatal("spool", err)
		case "journal":
			s := &fileSnapshot{reader: r, size: int64(len(data)), revision: contentRevision(data)}
			_, err := stageCommit(dir, "/o/S/f", newCommitID(123, contentRevision(nil), s.revision, true), s)
			t.Fatal("journal", err)
		case "export":
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Fatal(writeRecovery(root, "unsaved-test", io.NewSectionReader(r, 0, int64(len(data))), journalRecord{}))
		}
		t.Fatal("unknown step")
	}
	for step, pattern := range map[string]string{"spool": "spool/buffer-*", "journal": ".writing-*", "export": ".exporting-*/content"} {
		t.Run(step, func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.Command(os.Args[0], "-test.run=^TestInterruptedStaging$")
			cmd.Env = append(os.Environ(), env+"="+dir, env+"_STEP="+step)
			out, err := cmd.CombinedOutput()
			if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 28 {
				t.Fatalf("child: %v %s", err, out)
			}
			files, err := filepath.Glob(filepath.Join(dir, pattern))
			if err != nil || len(files) != 1 {
				t.Fatalf("staging %v %v", files, err)
			}
			if info, err := os.Stat(files[0]); err != nil || info.Size() == 0 || info.Size() >= 2<<20 {
				t.Fatalf("expected partial file: %v %v", info, err)
			}
			recoverInterrupted(dir)
			if names, err := os.ReadDir(dir); err != nil || len(names) != 1 || names[0].Name() == "unsaved-test" {
				t.Fatalf("unexpected export: %v %v", names, err)
			}
			if _, err := os.Stat(files[0]); err != nil {
				t.Fatal(err)
			}
		})
	}
}
