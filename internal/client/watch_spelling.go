package client

import (
	"io"
	"os"
	"path/filepath"
	"slices"
)

// A successful lookup of a renamed entry can still resolve the OLD spelling
// on a case-insensitive volume. Only the directory can confirm that this
// spelling was actually recreated. Never case-fold the entire share: it may
// also contain distinct names, even hard links to the same inode.
func hasExactEntry(root *os.Root, rel string) (bool, error) {
	if rel == "." {
		return true, nil
	}
	dir, err := root.Open(filepath.Dir(rel))
	if err != nil {
		return false, err
	}
	defer dir.Close()
	base := filepath.Base(rel)
	for {
		names, err := dir.Readdirnames(128)
		if slices.Contains(names, base) {
			return true, nil
		}
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
}
