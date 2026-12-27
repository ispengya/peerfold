package vfs

import (
	"github.com/ispengya/peerfold/internal/node"
	"testing"
)

type staleChildrenBackend struct {
	workloadBackend
	removed bool
}

func (f *staleChildrenBackend) Remove(path string) error { f.removed = true; return nil }
func TestRmdirAsksOwnerWhenIndexStillListsRemovedChild(t *testing.T) {
	f := &staleChildrenBackend{}
	f.nodes = []node.Node{{Path: "/owner/S/dir", Kind: node.KindDir}, {Path: "/owner/S/dir/gone", Kind: node.KindFile}}
	m := New(f, DefaultOptions())
	if c := m.Rmdir("/owner/S/dir"); c != 0 || !f.removed {
		t.Fatalf("stale index prevented authoritative removal: %d %v", c, f.removed)
	}
}
