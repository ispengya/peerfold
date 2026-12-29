package client_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/node"
)

func TestWatchCaseOnlyRename(t *testing.T) {
	dir := t.TempDir()
	a, b := "Mixed.txt", "MIXED.txt"
	if err := os.WriteFile(filepath.Join(dir, a), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	sh, err := client.NewShares([]string{"S=" + dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := &collector{}
	w, err := client.Watch(sh, c.emit)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	for i := 0; i < 2; i++ {
		if err := os.Rename(filepath.Join(dir, a), filepath.Join(dir, b)); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, b), []byte("updated"), 0600); err != nil {
			t.Fatal(err)
		}
		// A later, unrelated event drains any synthetic CREATE of the old spelling.
		c.waitFor(t, "new spelling", func(n node.Node) bool { return n.Path == "S/"+b && n.Kind == node.KindFile && n.Size == 7 })
		marker := []string{"done-1", "done-2"}[i]
		if err := os.WriteFile(filepath.Join(dir, marker), nil, 0600); err != nil {
			t.Fatal(err)
		}
		c.waitFor(t, "marker", func(n node.Node) bool { return n.Path == "S/"+marker })
		seen := map[string]bool{"S/Mixed.txt": true}
		for _, n := range c.snapshot() {
			seen[n.Path] = n.Kind != node.KindDeleted
		}
		if seen["S/"+a] || !seen["S/"+b] {
			t.Fatalf("rename %s -> %s: %v", a, b, c.snapshot())
		}
		a, b = b, a
	}
}
