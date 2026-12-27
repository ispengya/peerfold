package client

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestWatchDirectoryWalkSkipsFileMetadataAndReportsProgress(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"nested/deep", "excluded/child"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"file.txt", "nested/file.txt", "nested/deep/file.txt", "excluded/child/hidden.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	sh, err := NewShares([]string{"S=" + root}, []string{filepath.Join(root, "excluded")})
	if err != nil {
		t.Fatal(err)
	}
	progress := 0
	sh.progress = func() { progress++ }
	visited := 0
	err = sh.walkPathEntries(root, true, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			t.Fatalf("file metadata visited: %s", path)
		}
		if sh.Excluded(path) {
			return fs.SkipDir
		}
		visited++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if visited != 3 || progress <= visited {
		t.Fatalf("directories=%d progress=%d", visited, progress)
	}
}
