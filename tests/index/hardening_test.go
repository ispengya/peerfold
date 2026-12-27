package index

import (
	"fmt"
	"testing"

	"github.com/ispengya/peerfold/internal/node"
)

func TestRemovedOrphansDoNotRetainTraversalLinks(t *testing.T) {
	var ix Index
	ix.Apply("owner", []node.Node{{Path: "S", Kind: node.KindDir}})
	for i := 0; i < 1000; i++ {
		p := fmt.Sprintf("S/missing%d/nested/f", i)
		ix.Apply("owner", []node.Node{{Path: p, Kind: node.KindFile}})
		ix.Remove("owner", p)
	}
	if len(ix.kids["owner"]) != 1 || len(ix.kids["owner"][""]) != 1 {
		t.Fatalf("deleted traversal links retained: %v", ix.kids["owner"])
	}
	ix.Apply("owner", []node.Node{{Path: "S/implicit/f", Kind: node.KindFile}})
	ix.Remove("owner", "S/implicit")
	if _, ok := ix.Lookup("owner", "S/implicit/f"); ok {
		t.Fatal("orphan descendant survived deletion")
	}
	if len(ix.kids["owner"]) != 1 {
		t.Fatalf("implicit parent link retained: %v", ix.kids["owner"])
	}
}

func TestEmptyRemoveCannotDeleteWholeClient(t *testing.T) {
	var ix Index
	ix.Apply("owner", []node.Node{{Path: "S/f", Kind: node.KindFile}})
	ix.Remove("owner", "")
	if _, ok := ix.Lookup("owner", "S/f"); !ok {
		t.Fatal("empty removal deleted client nodes")
	}
}
