package vfs

import (
	"testing"

	"github.com/ispengya/peerfold/internal/node"
)

func TestOwnerMoveNeedsUnambiguousIdentity(t *testing.T) {
	for _, tc := range []string{"valid", "other owner", "other share", "other volume", "other inode", "missing inode", "linked source", "linked destination", "ambiguous", "recreated", "already refreshed", "gap"} {
		t.Run(tc, func(t *testing.T) {
			src := node.Node{Kind: node.KindFile, Path: "owner/S/old", Size: 7, Dev: 10, Ino: 123, Nlink: 1}
			dst := src
			dst.Path = "owner/S/new"
			var extra []node.Node
			seq := uint64(2)
			switch tc {
			case "other owner":
				dst.Path = "other/S/new"
			case "other share":
				dst.Path = "owner/R/new"
			case "other volume":
				dst.Dev++
			case "other inode":
				dst.Ino++
			case "missing inode":
				src.Ino, dst.Ino = 0, 0
			case "linked source":
				src.Nlink = 2
			case "linked destination":
				dst.Nlink = 2
			case "ambiguous":
				other := dst
				other.Path = "owner/S/other"
				extra = append(extra, other)
			case "recreated":
				other := src
				other.Ino++
				extra = append(extra, other)
			case "gap":
				seq++
			}
			f := &snapshotFake{fakeCaller: newFakeCaller(), seq: 1, nodes: []node.Node{{Path: "owner", Kind: node.KindDir}, {Path: "owner/S", Kind: node.KindDir}, src}}
			m := New(f, DefaultOptions())
			moves := 0
			m.SetHooks(Hooks{OwnerMove: func(a, b string) {
				moves++
				if a != "/owner/S/old" || b != "/owner/S/new" {
					t.Errorf("move %s -> %s", a, b)
				}
			}})
			if err := m.SyncMetadata(); err != nil {
				t.Fatal(err)
			}
			if tc == "already refreshed" {
				m.replicaApplyLocked(dst)
			}
			m.applyEvent(Batch{Seq: seq, Nodes: append([]node.Node{dst, {Path: src.Path, Kind: node.KindDeleted}}, extra...)})
			if (tc == "valid" && moves != 1) || (tc != "valid" && moves != 0) {
				t.Fatalf("moves=%d", moves)
			}
		})
	}
}
