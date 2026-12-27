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
