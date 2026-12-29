package client

import (
	"fmt"
	"testing"

	"github.com/ispengya/peerfold/internal/node"
)

// newBatchWatcher builds a watcher with no fsnotify behind it, so the
// coalescing rules can be driven directly rather than through a filesystem
// race.
func newBatchWatcher(t *testing.T) (*watch, *[]node.Node) {
	t.Helper()
	var got []node.Node
	w := &watch{
		pending: map[string]node.Node{},
		emit: func(nodes []node.Node) error {
			got = append(got, nodes...)
			return nil
		},
	}
	return w, &got
}

func TestTheBatchKeepsOnlyTheLastStateOfAPath(t *testing.T) {
	w, got := newBatchWatcher(t)
	w.enqueue([]node.Node{{Path: "Documents/a.txt", Kind: node.KindFile, Size: 0}})
	w.enqueue([]node.Node{{Path: "Documents/a.txt", Kind: node.KindFile, Size: 5}})
	w.flush()

	if len(*got) != 1 {
		t.Fatalf("emitted %v, want one node for the path", *got)
	}
	if (*got)[0].Size != 5 {
		t.Fatalf("size = %d, want the later 5", (*got)[0].Size)
	}
}

func TestADeleteAfterACreateArrivesLast(t *testing.T) {
	w, got := newBatchWatcher(t)
	w.enqueue([]node.Node{{Path: "Documents/a.txt", Kind: node.KindFile, Size: 5}})
	w.enqueue([]node.Node{{Path: "Documents/b.txt", Kind: node.KindFile, Size: 1}})
	w.enqueue([]node.Node{{Path: "Documents/a.txt", Kind: node.KindDeleted}})
	w.flush()

	if len(*got) != 2 {
		t.Fatalf("emitted %v, want two nodes", *got)
	}
	// b was reported between a's create and its delete, so it must come first.
	if (*got)[0].Path != "Documents/b.txt" {
		t.Fatalf("first node = %q, want Documents/b.txt", (*got)[0].Path)
	}
	if (*got)[1].Path != "Documents/a.txt" || (*got)[1].Kind != node.KindDeleted {
		t.Fatalf("second node = %+v, want the tombstone for Documents/a.txt", (*got)[1])
	}
}

func TestACreateAfterADeleteWins(t *testing.T) {
	w, got := newBatchWatcher(t)
	w.enqueue([]node.Node{{Path: "Documents/a.txt", Kind: node.KindDeleted}})
	w.enqueue([]node.Node{{Path: "Documents/a.txt", Kind: node.KindFile, Size: 3}})
	w.flush()

	if len(*got) != 1 || (*got)[0].Kind != node.KindFile || (*got)[0].Size != 3 {
		t.Fatalf("emitted %v, want one file node of size 3", *got)
	}
}

func TestAStaleChildUnderADeletedDirectoryIsDropped(t *testing.T) {
	w, got := newBatchWatcher(t)
	w.enqueue([]node.Node{{Path: "Documents/sub/a.txt", Kind: node.KindFile, Size: 5}})
	w.enqueue([]node.Node{{Path: "Documents/sub", Kind: node.KindDeleted}})
	w.flush()

	if len(*got) != 1 {
		t.Fatalf("emitted %v, want only the directory tombstone", *got)
	}
	if (*got)[0].Path != "Documents/sub" || (*got)[0].Kind != node.KindDeleted {
		t.Fatalf("emitted %+v, want the tombstone for Documents/sub", (*got)[0])
	}
}

func TestTheCountBoundFlushesWithoutWaitingForTheWindow(t *testing.T) {
	w, got := newBatchWatcher(t)
	for i := 0; i < maxEventBatch; i++ {
		w.enqueue([]node.Node{{Path: "Documents/f" + string(rune('a'+i%26)) + string(rune('a'+i/26)), Kind: node.KindFile}})
	}
	// enqueue flushes as soon as the distinct count reaches the bound.
	if len(*got) != maxEventBatch {
		t.Fatalf("emitted %d nodes before flush, want %d", len(*got), maxEventBatch)
	}
}

func TestReplaceDirectoryInSingleWindow(t *testing.T) {
	w, got := newBatchWatcher(t)
	w.remember([]node.Node{{Path: "S/d", Kind: node.KindDir}, {Path: "S/d/old"}})
	w.enqueue([]node.Node{{Path: "S/d/stale"}, {Path: "S/d", Kind: node.KindDeleted}, {Path: "S/d", Kind: node.KindDir}, {Path: "S/d/new"}, {Path: "S/d", Kind: node.KindDir, Mtime: 5}})
	w.flush()
	if len(*got) != 3 || (*got)[0].Kind != node.KindDeleted || (*got)[1].Path != "S/d" || (*got)[1].Mtime != 5 || (*got)[2].Path != "S/d/new" {
		t.Fatalf("replacement lost deletion or reordered children: %+v", *got)
	}
	if len(w.known) != 2 {
		t.Fatal(w.known)
	}
}

func BenchmarkRememberFileDeletes(b *testing.B) {
	w := &watch{known: make(map[string]node.Node)}
	for i := 0; i < 100000; i++ {
		p := fmt.Sprintf("S/f%d", i)
		w.known[p] = node.Node{Path: p}
	}
	files := make([]node.Node, 512)
	deleted := make([]node.Node, len(files))
	for i := range files {
		p := fmt.Sprintf("S/f%d", i)
		files[i] = node.Node{Path: p}
		deleted[i] = node.Node{Path: p, Kind: node.KindDeleted}
	}
	b.ReportAllocs()
	for b.Loop() {
		w.remember(deleted)
		w.remember(files)
	}
}

func BenchmarkReconcileRemovedDirs(b *testing.B) {
	root := b.TempDir()
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		b.Fatal(err)
	}
	w, err := newWatch(sh, func([]node.Node) error { return nil })
	if err != nil {
		b.Fatal(err)
	}
	defer w.Close()
	var nodes []node.Node
	for i := range 128 {
		dir := fmt.Sprintf("S/sub%d", i)
		nodes = append(nodes, node.Node{Path: dir, Kind: node.KindDir})
		for j := range 50 {
			nodes = append(nodes, node.Node{Path: fmt.Sprintf("%s/file%d", dir, j)})
		}
	}
	for b.Loop() {
		w.remember(nodes)
		if err := w.reconcile(); err != nil {
			b.Fatal(err)
		}
		if len(w.known) != 1 {
			b.Fatal(len(w.known))
		}
	}
}

func TestReconcileRetryPreservesPublishedPrefix(t *testing.T) {
	sh, err := NewShares([]string{"S=" + t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	failure := fmt.Errorf("test publication failed")
	w, err := newWatch(sh, func(nodes []node.Node) error {
		calls++
		if calls == 2 {
			return failure
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	for i := range maxEventBatch + 1 {
		p := fmt.Sprintf("S/%06d", i)
		w.known[p] = node.Node{Path: p}
	}
	if err := w.reconcile(); err != failure {
		t.Fatal(err)
	}
	if len(w.known) != 1 || w.known[fmt.Sprintf("S/%06d", maxEventBatch)].Path == "" {
		t.Fatal("published prefix or failed tail lost", len(w.known))
	}
	if err := w.reconcile(); err != nil || calls != 3 || len(w.known) != 1 || w.known["S"].Kind != node.KindDir {
		t.Fatal(err, calls, w.known)
	}
}

func TestRememberDirectoryDeleteBatchWithRecreation(t *testing.T) {
	w := &watch{}
	w.remember([]node.Node{{Path: "S/a", Kind: node.KindDir}, {Path: "S/a/x/y"}, {Path: "S/abc"}, {Path: "S/b", Kind: node.KindDir}, {Path: "S/b/old"}, {Path: "S/B/keep"}})
	w.remember([]node.Node{{Path: "S/a", Kind: node.KindDeleted}, {Path: "S/b", Kind: node.KindDeleted}, {Path: "S/b", Kind: node.KindDir}, {Path: "S/b/new"}, {Path: "S/a/after"}})
	if len(w.known) != 5 {
		t.Fatal(w.known)
	}
	for _, p := range []string{"S/abc", "S/B/keep", "S/b", "S/b/new", "S/a/after"} {
		if _, ok := w.known[p]; !ok {
			t.Fatal(p, w.known)
		}
	}
}

func BenchmarkRememberDirectoryDeletes(b *testing.B) {
	for _, count := range []int{1, 128} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			w := &watch{}
			var all, deleted []node.Node
			for i := range 128 {
				p := fmt.Sprintf("S/sub%d", i)
				all = append(all, node.Node{Path: p, Kind: node.KindDir})
				deleted = append(deleted, node.Node{Path: p, Kind: node.KindDeleted})
				for j := range 50 {
					all = append(all, node.Node{Path: fmt.Sprintf("%s/file%d", p, j)})
				}
			}
			w.remember(all)
			for b.Loop() {
				w.remember(deleted[:count])
				w.remember(all[:51*count])
			}
		})
	}
}
