package client

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/ispengya/peerfold/internal/node"
)

func TestWatcherOverflowReconcilesMissedCreatesAndDeletes(t *testing.T) {
	root := t.TempDir()
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	inner, err := newWatchSource()
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan []node.Node, 16)
	// There are no kernel watches yet, so these changes cannot be repaired by
	// ordinary events. The overflow path must compare the real disk to known.
	w := &watch{sh: sh, fsw: inner, done: make(chan struct{}), exited: make(chan struct{}),
		pending: map[string]node.Node{}, known: map[string]node.Node{
			"S":          {Path: "S", Kind: node.KindDir},
			"S/gone.txt": {Path: "S/gone.txt", Kind: node.KindFile},
		}, roots: []watchRoot{{name: "S", root: root}}, emit: func(nodes []node.Node) error { got <- nodes; return nil }}
	if err := os.WriteFile(filepath.Join(root, "new.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The backend owns and closes Errors asynchronously. Inject the overflow
	// through a test-owned channel so the send cannot race with its close.
	inner.Errors = make(chan error, 1)
	inner.Errors <- fsnotify.ErrEventOverflow
	w.start()
	defer w.Close()
	want := map[string]node.Kind{"S/new.txt": node.KindFile, "S/gone.txt": node.KindDeleted}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for len(want) > 0 {
		select {
		case nodes := <-got:
			for _, n := range nodes {
				if kind, ok := want[n.Path]; ok && n.Kind == kind {
					delete(want, n.Path)
				}
			}
		case <-timer.C:
			t.Fatalf("overflow left stale entries: %v", want)
		}
	}
}

func TestReconciliationRefreshesWatchesDuringMetadataScan(t *testing.T) {
	root := t.TempDir()
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	w, err := newWatch(sh, func([]node.Node) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	nested := filepath.Join(root, "new", "nested")
	if err := os.MkdirAll(nested, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "file"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := w.reconcile(); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.known["S/new/nested/file"]; !ok {
		t.Fatal("scan missed new subtree")
	}
	if runtime.GOOS == "windows" {
		nested = root
	} // Root subscriptions cover all descendants.
	for _, watched := range w.fsw.WatchList() {
		if filepath.Clean(watched) == filepath.Clean(nested) {
			return
		}
	}
	t.Fatal("combined scan did not register the new directory")
}

func TestReconciliationDoesNotBlockOrUndoLiveUpdates(t *testing.T) {
	root := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(root, "a")
	must(os.WriteFile(file, []byte("old"), 0600))
	must(os.Mkdir(filepath.Join(root, "z"), 0700))
	sh, err := NewShares([]string{"S=" + root}, nil)
	must(err)
	got := make(chan []node.Node, 16)
	w, err := newWatch(sh, func(nodes []node.Node) error { got <- nodes; return nil })
	must(err)
	defer w.Close()
	w.known, err = w.snapshot()
	must(err)
	w.known["S/gone"] = node.Node{Path: "S/gone", Kind: node.KindFile}
	paused, resume := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(resume) })
	defer unblock()
	// Walking into z flushes the preceding file's metadata into the scan.
	steps := 0
	w.sh.progress = func() {
		steps++
		if steps == 3 {
			close(paused)
			<-resume
		}
	}
	if runtime.GOOS != "windows" {
		w.fsw.Errors = make(chan error, 1)
	}
	w.fsw.Errors <- fsnotify.ErrEventOverflow
	w.start()
	select {
	case <-paused:
	case <-time.After(3 * time.Second):
		t.Fatal("scan did not reach z")
	}
	must(os.WriteFile(file, []byte("new data"), 0600))
	timeout := time.After(4 * time.Second)
	updated := false
	for {
		select {
		case batch := <-got:
			finished := false
			for _, n := range batch {
				if n.Path == "S/a" {
					if updated && n.Size != 8 {
						t.Fatalf("scan rolled back live change: %+v", n)
					}
					if n.Size == 8 {
						updated = true
						unblock()
					}
				}
				if n.Path == "S/gone" && n.Kind == node.KindDeleted {
					if !updated {
						t.Fatal("missing live change")
					}
					finished = true
				}
			}
			if finished {
				return
			}
		case <-timeout:
			t.Fatalf("watcher blocked, live event received=%v", updated)
		}
	}
}
