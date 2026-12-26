package client

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/fsnotify/fsnotify"
	"github.com/ispengya/peerfold/internal/node"
)

func TestKqueueWriteBeforeFileWatch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "new.txt")
	w, got := newBatchWatcher(t)
	w.roots = []watchRoot{{name: "docs", root: dir}}
	var err error
	w.sh, err = NewShares([]string{"docs=" + dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	w.handle(fsnotify.Event{Name: path, Op: fsnotify.Create})
	// Simulate the write that landed before the file watch was installed.
	if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	w.flush()
	if len(*got) != 1 || (*got)[0].Kind != node.KindFile || (*got)[0].Size != 5 {
		t.Fatalf("stale update: %+v", *got)
	}
}
