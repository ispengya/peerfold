package client_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/node"
)

func TestGitAlwaysExcluded(t *testing.T) {
	root := t.TempDir()
	hidden := []string{".git/objects/data", "nested/.GiT/HEAD", "worktree/.git"}
	visible := []string{".gitignore", ".gitattributes", ".gitmodules", ".github/build", "nested/project.git", "worktree/main.go"}
	for _, rel := range append(hidden, visible...) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	sh, err := client.NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	if err := client.Scan(sh, 2, func(nodes []node.Node) error {
		for _, n := range nodes {
			seen[n.Path] = true
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, rel := range visible {
		if !seen["S/"+rel] {
			t.Errorf("missing %s", rel)
		}
	}
	// Share header plus nested, worktree and .github.
	if n, err := client.CountEntries(t.Context(), sh, nil); err != nil || n != len(visible)+4 || len(seen) != n {
		t.Fatalf("count=%d, scan=%v err=%v", n, seen, err)
	}
	f := client.NewFS(sh)
	defer f.Close()
	for _, rel := range hidden {
		if _, _, err := f.ReadAt("S", rel, 0, 8); err == nil {
			t.Errorf("read %s", rel)
		}
		if _, err := f.WriteAll("S", rel, strings.NewReader("change")); err == nil {
			t.Errorf("wrote %s", rel)
		}
		if err := f.Remove("S", rel); err == nil {
			t.Errorf("removed %s", rel)
		}
		if b, err := os.ReadFile(filepath.Join(root, rel)); err != nil || string(b) != "original" {
			t.Fatalf("owner data changed: %s", rel)
		}
	}
	if f.Rename("S", "worktree/main.go", ".git/index") == nil || f.Mkdir("S", "worktree/.GIT") == nil || f.Create("S", "nested/.git") == nil {
		t.Fatal("created Git metadata")
	}
	for _, spec := range []string{"S=" + filepath.Join(root, ".git"), "S=" + filepath.Join(root, ".git/objects"), ".Git=" + root} {
		if _, err := client.NewShares([]string{spec}, nil); err == nil {
			t.Errorf("accepted %s", spec)
		}
	}
}
