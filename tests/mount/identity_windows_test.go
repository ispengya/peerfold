package mount

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func testWindowsParentRename(t *testing.T, root, drive string) {
	old := filepath.Join(root, "parent-old")
	create := func(body string) {
		t.Helper()
		if err := os.Mkdir(old, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(old, "file"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	create("original")
	p := filepath.Join(drive, "parent-old", "file")
	waitForFileContent(t, p, "original")
	held, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	before, err := held.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, filepath.Join(root, "parent-new")); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(drive, "parent-new", "file")
	waitForFileContent(t, moved, "original")
	create("different")
	waitForFileContent(t, p, "different")
	body, err := io.ReadAll(held)
	if err != nil || string(body) != "original" {
		t.Fatalf("old descriptor: %q (%v)", body, err)
	}
	current, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(moved)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || os.SameFile(after, current) {
		t.Fatal("file IDs do not distinguish moved file from new occupant")
	}
}

func testWindowsSequentialReads(t *testing.T, root, drive string) {
	const part = 256 << 10
	original := bytes.Repeat([]byte("a"), 4*part)
	next := bytes.Repeat([]byte("b"), 4*part)
	dst, tmp := filepath.Join(root, "sequence"), filepath.Join(root, "sequence.tmp")
	if err := os.WriteFile(dst, original, 0600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(drive, "sequence")
	waitForOwnerPath(t, p, true)
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if f != nil {
			_ = f.Close()
		}
	}()
	data := make([]byte, len(next))
	if _, err := io.ReadFull(f, data[:part]); err != nil || !bytes.Equal(data[:part], original[:part]) {
		t.Fatalf("first part: %v", err)
	}
	if err := os.WriteFile(tmp, next, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmp, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		t.Fatal(err)
	}
	// A cache may legally supply all of the old file. Never accept a mixture.
	for off := part; off < len(data); off += part {
		if _, err := io.ReadFull(f, data[off:off+part]); err != nil {
			t.Logf("continuation explicitly failed at %d: %v", off, err)
			break
		}
		if !bytes.Equal(data[off:off+part], original[off:off+part]) {
			t.Fatalf("mixed successful read at %d", off)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	f = nil
	waitForFileContent(t, p, string(next))
}
