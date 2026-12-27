package client

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
)

// CountEntries enumerates names using the selected root handle, without opening
// ordinary files for detailed metadata. Exclusions prune whole subtrees.
func CountEntries(ctx context.Context, sh Shares, report func(int)) (int, error) {
	total := 0
	for _, name := range sh.names {
		if ctx.Err() != nil {
			return total, ctx.Err()
		}
		root, err := sh.openRoot(name)
		if err != nil {
			return total, err
		}
		err = fs.WalkDir(root.FS(), ".", func(rel string, entry fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if rel != "." && sh.Excluded(filepath.Join(sh.roots[name], filepath.FromSlash(rel))) {
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			total++
			if report != nil {
				report(total)
			}
			if rel == "." && sh.Excluded(sh.roots[name]) {
				return fs.SkipDir
			}
			return nil
		})
		root.Close()
		if err != nil {
			return total, err
		}
	}
	return total, nil
}
