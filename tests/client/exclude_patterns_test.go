package client_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/node"
)

func TestExcludePatternSemantics(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	for _, tc := range []struct {
		rule, path string
		want       bool
	}{
		{"**/node_modules", "node_modules", true},
		{"**/node_modules", "app/packages/web/node_modules/lib/index.js", true},
		{"**/node_modules", "node_modules-backup/lib", false},
		{"**/node_modules", ".hidden/node_modules/lib", true},
		{"**/node_modules", "Node_Modules/lib", false},
		{"node_modules", "app/node_modules/lib", false},
		{"*.log", "run.log", true},
		{"*.log", "logs/run.log", false},
		{"**/*.log", "run.log", true},
		{"**/*.log", "logs/deep/run.log", true},
		{"**/*.log", "run.log.1", false},
		{"apps/*/dist", "apps/web/dist/assets/main.js", true},
		{"apps/*/dist", "apps/team/web/dist", false},
		{"cache-?", "cache-1/data", true},
		{"cache-?", "cache-文/data", true},
		{"cache-?", "cache-12", false},
		{".cache", ".cache/data", true},
		{".cache", "x.cache", false},
		{"a+b.(old)", "a+b.(old)/data", true},
		{"a+b.(old)", "abXold", false},
		{"cache/**", "cache", true},
		{"cache/**", "cache/deep/data", true},
		{"cache/**", "cache/deep/file\nname", true},
		{"a/**/b", "a/b/data", true},
		{"a/**/b", "a/x/y/b/data", true},
		{"a/**/b", "a/x/bee", false},
		{"**/**/cache", "x/cache/data", true},
		{"**", "src/main.go", true},
		{"**", ".hidden/HEAD", true},
	} {
		t.Run(tc.rule+":"+tc.path, func(t *testing.T) {
			sh, err := client.NewSharesWithPatterns([]string{"project=" + root, "other=" + other}, nil, map[string][]string{"project": {tc.rule}})
			if err != nil {
				t.Fatal(err)
			}
			if got := sh.Excluded(filepath.Join(root, filepath.FromSlash(tc.path))); got != tc.want {
				t.Fatalf("Excluded = %v, want %v", got, tc.want)
			}
			if sh.Excluded(root) || sh.Excluded(filepath.Join(other, filepath.FromSlash(tc.path))) {
				t.Fatal("rule affected root or other share")
			}
		})
	}
	for _, rule := range []string{"", ".", "..", "/cache", "a/../b", "a//b", "a\\b", "a**b", "[ab]", "!keep", "C:/cache", "a\x00b"} {
		if err := client.ValidateExcludePattern(rule); err == nil {
			t.Errorf("accepted invalid rule %q", rule)
		}
	}
	if _, err := client.NewSharesWithPatterns([]string{"project=" + root}, nil, map[string][]string{"missing": {"**/cache"}}); err == nil {
		t.Fatal("accepted unknown share")
	}
	// The legacy absolute list is literal, even for names containing a star.
	sh, err := client.NewShares([]string{"project=" + root}, []string{filepath.Join(root, "*.log")})
	if err != nil {
		t.Fatal(err)
	}
	if sh.Excluded(filepath.Join(root, "run.log")) || !sh.Excluded(filepath.Join(root, "*.log")) {
		t.Fatal("legacy exclusion changed meaning")
	}
}

func TestGlobExclusionsApplyToScanWatchAndFileOperations(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"node_modules/lib", "apps/web/node_modules/lib", "logs", "src", ".git"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, dir, "file"), []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "logs/run.log"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	sh, err := client.NewSharesWithPatterns([]string{"project=" + root}, nil, map[string][]string{"project": {"**/node_modules", "**/*.log"}})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	if err := client.Scan(sh, 500, func(nodes []node.Node) error {
		for _, n := range nodes {
			seen[n.Path] = true
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if seen["project/node_modules"] || seen["project/apps/web/node_modules"] || seen["project/logs/run.log"] || seen["project/.git/file"] || !seen["project/src/file"] {
		t.Fatalf("bad tree: %v", seen)
	}
	files := client.NewFS(sh)
	defer files.Close()
	for _, rel := range []string{"apps/web/node_modules/lib/file", "logs/run.log", ".git/file"} {
		if _, _, err := files.ReadAt("project", rel, 0, 10); err == nil {
			t.Fatalf("read excluded %s", rel)
		}
		if _, err := files.WriteAll("project", rel, strings.NewReader("changed")); err == nil {
			t.Fatalf("wrote excluded %s", rel)
		}
	}
	if err := files.Mkdir("project", "apps/web/node_modules"); err == nil {
		t.Fatal("recreated excluded directory")
	}
	if err := files.Create("project", "logs/new.log"); err == nil {
		t.Fatal("created excluded file")
	}
	if err := files.Rename("project", "src/file", "logs/new.log"); err == nil {
		t.Fatal("renamed into excluded path")
	}
	for _, rel := range []string{"apps/web/node_modules/lib/file", "logs/run.log", ".git/file"} {
		if data, err := os.ReadFile(filepath.Join(root, rel)); err != nil || string(data) != "keep" {
			t.Fatal("changed local file")
		}
	}
	c := &collector{}
	w, err := client.Watch(sh, c.emit)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	// Existing excluded directories and new matching directories/files remain
	// excluded after startup; an allowed event confirms the watcher is running.
	if err := os.MkdirAll(filepath.Join(root, "src/node_modules/new"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"apps/web/node_modules/new", "src/node_modules/new/file", "logs/new.log", ".git/new", "src/allowed"} {
		if err := os.WriteFile(filepath.Join(root, rel), []byte("new"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	c.waitFor(t, "allowed glob-watch event", func(n node.Node) bool { return n.Path == "project/src/allowed" })
	for _, n := range c.snapshot() {
		if strings.Contains(n.Path, ".git/") || strings.Contains(n.Path, "node_modules") || strings.HasSuffix(n.Path, ".log") {
			t.Fatalf("excluded watch event: %+v", n)
		}
	}
}
