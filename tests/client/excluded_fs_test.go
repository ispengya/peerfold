package client_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ispengya/peerfold/internal/client"
)

func TestExcludedPathsCannotBeAccessedOrRecreated(t *testing.T) {
	root := t.TempDir()
	cache := filepath.Join(root, "cache")
	if err := os.Mkdir(cache, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "data"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "visible"), []byte("visible"), 0600); err != nil {
		t.Fatal(err)
	}
	sh, err := client.NewShares([]string{"project=" + root}, []string{cache, filepath.Join(root, "future")})
	if err != nil {
		t.Fatal(err)
	}
	files := client.NewFS(sh)
	t.Cleanup(func() { _ = files.Close() })
	checks := map[string]func() error{
		"read": func() error { _, _, err := files.ReadAt("project", "cache/data", 0, 10); return err },
		"stat": func() error { _, err := files.Stat("project", "cache/data"); return err },
		"write": func() error {
			_, err := files.WriteAll("project", "cache/data", strings.NewReader("changed"))
			return err
		},
		"create":      func() error { return files.Create("project", "cache/new") },
		"mkdir":       func() error { return files.Mkdir("project", "future") },
		"remove":      func() error { return files.Remove("project", "cache/data") },
		"rename_from": func() error { return files.Rename("project", "cache/data", "taken") },
		"rename_to":   func() error { return files.Rename("project", "visible", "cache/data") },
	}
	for name, check := range checks {
		t.Run(name, func(t *testing.T) {
			if check() == nil {
				t.Fatal("excluded operation succeeded")
			}
		})
	}
	if data, err := os.ReadFile(filepath.Join(cache, "data")); err != nil || string(data) != "keep" {
		t.Fatal("excluded file changed")
	}
	if data, _, err := files.ReadAt("project", "visible", 0, 10); err != nil || string(data) != "visible" {
		t.Fatalf("visible file inaccessible: %q %v", data, err)
	}
}

func TestExcludedTargetCannotBeReadThroughSymlinkAlias(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "cache"), 0700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(root, "cache/data"), []byte("hidden"), 0600)
	if err := os.Symlink("cache", filepath.Join(root, "alias")); err != nil {
		t.Skip(err)
	}
	sh, err := client.NewSharesWithPatterns([]string{"S=" + root}, nil, map[string][]string{"S": {"cache"}})
	if err != nil {
		t.Fatal(err)
	}
	f := client.NewFS(sh)
	defer f.Close()
	for name, check := range map[string]func() error{
		"read":   func() error { _, _, err := f.ReadAt("S", "alias/data", 0, 10); return err },
		"stat":   func() error { _, err := f.Stat("S", "alias/data"); return err },
		"create": func() error { return f.Create("S", "alias/new") },
		"remove": func() error { return f.Remove("S", "alias/data") },
	} {
		t.Run(name, func(t *testing.T) {
			if check() == nil {
				t.Fatal("excluded target accessible through alias")
			}
		})
	}
}
func TestOverlappingRootsRejectAmbiguousPerShareRules(t *testing.T) {
	root := t.TempDir()
	inner := filepath.Join(root, "sub")
	os.Mkdir(inner, 0700)
	if _, err := client.NewSharesWithPatterns([]string{"outer=" + root, "inner=" + inner}, nil, map[string][]string{"outer": {"**/cache"}}); err == nil {
		t.Fatal("ambiguous per-share policy accepted")
	}
}
