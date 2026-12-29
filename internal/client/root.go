package client

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// openRoot verifies that this is still the directory selected by NewShares.
// A replacement at the configured path must never authorize a different tree.
func (sh Shares) openRoot(name string) (*os.Root, error) {
	path, ok := sh.Root(name)
	if !ok {
		return nil, fmt.Errorf("client: no such share %q", name)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(".")
	selected := sh.identities[name]
	if err != nil || selected == nil || !os.SameFile(selected, info) {
		_ = root.Close()
		return nil, fmt.Errorf("client: share %q directory changed; select it again before sharing", name)
	}
	return root, nil
}

// walk uses a Root-backed FS for enumeration and obtains metadata through the
// same handle. DirEntry.Info may otherwise perform an absolute-path lookup.
func (sh Shares) walk(name, start string, visit fs.WalkDirFunc) error {
	return sh.walkEntries(name, start, false, visit)
}

// Directory registration needs no file metadata. In particular, do not open
// every Windows file to obtain its hard-link count just to discard it. Directory
// metadata and enumeration still use the pinned root and never follow links.
func (sh Shares) walkEntries(name, start string, directoriesOnly bool, visit fs.WalkDirFunc) error {
	root, err := sh.openRoot(name)
	if err != nil {
		return err
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), filepath.ToSlash(start), func(rel string, entry fs.DirEntry, walkErr error) error {
		if sh.context != nil && sh.context.Err() != nil {
			return sh.context.Err()
		}
		if os.IsNotExist(walkErr) {
			return nil
		}
		if walkErr != nil {
			return visit(rel, entry, walkErr)
		}
		if rel != "." && sh.Excluded(filepath.Join(sh.roots[name], filepath.FromSlash(rel))) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if sh.progress != nil {
			sh.progress()
		}
		if directoriesOnly && !entry.IsDir() {
			return nil
		}
		info, err := root.Lstat(filepath.FromSlash(rel))
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return visit(rel, entry, err)
		}
		info, err = enrichLinkInfo(root, filepath.FromSlash(rel), info)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return visit(rel, entry, err)
		}
		if entry.IsDir() && sh.onDirectory != nil {
			sh.onDirectory(filepath.Join(sh.roots[name], filepath.FromSlash(rel)))
		}
		return visit(rel, fs.FileInfoToDirEntry(info), nil)
	})
}

// lookup performs metadata access through the selected share, including events
// that race with a directory being replaced by an escaping symbolic link.
func (sh Shares) lookup(path string, removed bool) (os.FileInfo, error) {
	name, rel, err := sh.relative(path)
	if err != nil {
		return nil, err
	}
	root, err := sh.openRoot(name)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	exact, err := watchSpelling(root, rel, info, removed)
	if err != nil {
		return nil, err
	}
	if !exact {
		return nil, os.ErrNotExist
	}
	return enrichLinkInfo(root, rel, info)
}

func (sh Shares) relative(path string) (string, string, error) {
	name, longest := "", 0
	for _, candidate := range sh.names {
		root := sh.roots[candidate]
		rel, err := filepath.Rel(root, path)
		if err == nil && filepath.IsLocal(rel) && len(root) > longest {
			name, longest = candidate, len(root)
		}
	}
	if name == "" {
		return "", "", fmt.Errorf("client: path is outside selected shares")
	}
	rel, err := filepath.Rel(sh.roots[name], path)
	return name, rel, err
}

func (sh Shares) walkPath(path string, visit fs.WalkDirFunc) error {
	return sh.walkPathEntries(path, false, visit)
}

func (sh Shares) walkPathEntries(path string, directoriesOnly bool, visit fs.WalkDirFunc) error {
	name, start, err := sh.relative(path)
	if err != nil {
		return err
	}
	root := sh.roots[name]
	return sh.walkEntries(name, start, directoriesOnly, func(rel string, entry fs.DirEntry, err error) error {
		return visit(filepath.Join(root, filepath.FromSlash(rel)), entry, err)
	})
}
