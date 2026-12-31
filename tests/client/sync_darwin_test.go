package client

import (
	"os"
	"testing"
)

func TestRenameBarrierRequiresFinalSync(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	f, err := root.Create("stage")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err = f.WriteString("hello"); err != nil {
		t.Fatal(err)
	}
	dir, err := syncBeforeRename(f, root)
	if err != nil {
		t.Fatal(err)
	}
	if dir == nil {
		t.Skip("filesystem uses the full file sync fallback")
	}
	defer dir.Close()
	if err := root.Rename("stage", "target"); err != nil {
		t.Fatal(err)
	}
	if err := syncAfterRename(dir); err != nil {
		t.Fatal(err)
	}
	if err := dir.Close(); err != nil {
		t.Fatal(err)
	}
	if err := syncAfterRename(dir); err == nil {
		t.Fatal("closed directory acknowledged as durable")
	}
}
