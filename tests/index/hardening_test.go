package index

import (
	"fmt"
	"slices"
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

func TestIndexRetainsAllAttributesAcrossUpdateAndEnumeration(t *testing.T) {
	ix := NewSized("o", 2)
	want := node.Node{Path: "share/a", Kind: node.KindFile, Size: 123, Ino: 1 << 48, Dev: 22, Ctime: 42, Uid: 1001, Gid: 101, Nlink: 2, Mode: 0755, Mtime: 84}
	other := want
	other.Path = "share/b"
	ix.Apply("o", []node.Node{{Path: "share", Kind: node.KindDir}, want, other})
	want.Mtime++
	ix.Apply("o", []node.Node{want})
	if n, ok := ix.Lookup("o", want.Path); !ok || n != want {
		t.Fatal(n)
	}
	if n, ok := ix.Lookup("o", "missing"); ok || n != (node.Node{}) {
		t.Fatal(n)
	}
	kids, err := ix.Children("o", "share")
	if err != nil || len(kids) != 2 || kids[0] != want || kids[1] != other {
		t.Fatal(kids, err)
	}
	peers := ix.LinkedPeers("o", other.Path, "share/")
	if len(peers) != 1 || peers[0] != want {
		t.Fatal(peers)
	}
	if !slices.Contains(ix.Snapshot()["o"], want) || !slices.Contains(ix.Descendants("o", "share"), want) {
		t.Fatal("missing snapshot attributes")
	}
}
