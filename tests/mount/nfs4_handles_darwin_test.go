package mount

import (
	"bytes"
	"testing"
)

func TestNFSHandlesFollowMoves(t *testing.T) {
	fs := &nfsFS{}
	h := newNFSHandles(fs, 3)
	root := h.ToHandle(fs, nil)
	old := h.ToHandle(fs, []string{"owner", "S", "old"})
	replaced := h.ToHandle(fs, []string{"owner", "S", "new"})
	h.move("/owner/S/old", "/owner/S/new")
	if _, _, err := h.FromHandle(replaced); err == nil {
		t.Fatal("replaced handle resolved to a different file")
	}
	if bytes.Equal(h.ToHandle(fs, []string{"owner", "S", "old"}), old) {
		t.Fatal("reused name returned migrated handle")
	}
	h.move("/owner/S/new", "/owner/S/next")
	if f, p, err := h.FromHandle(old); err != nil || f != fs || fs.Join(p...) != "/owner/S/next" || !bytes.Equal(old, h.ToHandle(fs, p)) {
		t.Fatalf("migrated handle: %v %v", p, err)
	}
	for _, name := range []string{"a", "b", "c", "d"} {
		h.ToHandle(fs, []string{name})
	}
	if _, _, err := h.FromHandle(old); err == nil || len(h.ids) != 3 || h.HandleLimit() != 3 {
		t.Fatal("handle eviction or limit failed")
	}
	if _, p, err := h.FromHandle(root); err != nil || len(p) != 0 {
		t.Fatal("evicted root")
	}
	a := h.ToHandle(fs, []string{"a"})
	if err := h.InvalidateHandle(fs, a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.FromHandle(a); err == nil {
		t.Fatal("invalidated handle resolved")
	}
}

func TestNFSWithdrawalRetiresOnlyMatchingSubtree(t *testing.T) {
	fs := &nfsFS{}
	h := newNFSHandles(fs, 10)
	root := h.ToHandle(fs, []string{"pc", "repo"})
	child := h.ToHandle(fs, []string{"pc", "repo", "file"})
	other := h.ToHandle(fs, []string{"pc", "repo2", "file"})
	h.withdraw("/pc/repo")
	for _, id := range [][]byte{root, child} {
		if _, _, err := h.FromHandle(id); err == nil {
			t.Fatal("old handle still valid")
		}
	}
	if bytes.Equal(child, h.ToHandle(fs, []string{"pc", "repo", "file"})) {
		t.Fatal("reused handle")
	}
	if _, _, err := h.FromHandle(other); err != nil {
		t.Fatal(err)
	}
}
