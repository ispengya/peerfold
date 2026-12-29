package client

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ispengya/peerfold/internal/errtoken"
	"github.com/ispengya/peerfold/internal/logging"
	"github.com/ispengya/peerfold/internal/proto"
)

// Hints contain candidate names only. An outside link can appear without
// any watch event, so an earlier authorization must never be reused.
type aliasKey struct {
	share    string
	dev, ino uint64
}
type aliasHints struct {
	mu    sync.Mutex
	names map[aliasKey][]string
	size  int
}

func (h *aliasHints) put(key aliasKey, names []string) {
	if h == nil || key.ino == 0 || len(names) < 2 || len(names) > 64 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.names == nil || h.size+len(names) > 4096 {
		h.names = make(map[aliasKey][]string)
		h.size = 0
	}
	h.size += len(names) - len(h.names[key])
	h.names[key] = names
}

func (h *aliasHints) get(key aliasKey) []string {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.names[key]
}

// Check every component, including actual spelling. After a rename, a stale
// parent can be a symlink to another alias or resolve with different casing
// on a case-insensitive filesystem. Neither may count as a second name.
func (f *FS) verifyAliases(root *os.Root, share string, info os.FileInfo, names []string) bool {
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if !filepath.IsLocal(name) || name == "." || filepath.Clean(name) != name || seen[name] {
			return false
		}
		seen[name] = true
		if f.shares.Excluded(filepath.Join(f.shares.roots[share], name)) || f.shares.Excluded(filepath.Join(f.realRoot(share), name)) {
			return false
		}
		for path := name; path != "."; path = filepath.Dir(path) {
			st, err := root.Lstat(path)
			if err != nil {
				return false
			}
			if path == name {
				if !st.Mode().IsRegular() || !os.SameFile(info, st) {
					return false
				}
			} else if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
				return false
			}
			if exact, err := hasExactEntry(root, path); err != nil || !exact {
				return false
			}
		}
	}
	return true
}

// checkSharedLinks permits linked contents only when every inode alias is an
// ordinary, non-excluded entry in this share.
func (f *FS) checkSharedLinks(share string, file *os.File, info os.FileInfo) error {
	count, err := linkCount(file, info)
	if err != nil {
		return err
	}
	if count == 1 {
		return nil
	}
	if count == 0 || count > 65536 {
		return errtoken.With(errtoken.Permission, fmt.Errorf("unsupported link count"))
	}
	root, err := f.shares.openRoot(share)
	if err != nil {
		return err
	}
	defer root.Close()
	st, err := readFileInfo(file, info)
	if err != nil {
		return err
	}
	n := nodeFromInfo("", st)
	key := aliasKey{share, n.Dev, n.Ino}
	hints := f.shares.aliases.get(key)
	if uint64(len(hints)) == count && f.verifyAliases(root, share, info, hints) {
		return confirmLinks(file, count)
	}
	started := time.Now()
	var names []string
	found := uint64(0)
	visited := 0
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		visited++
		if visited > 1000000 {
			return fmt.Errorf("hard-link authorization scan limit exceeded")
		}
		full := filepath.Join(f.shares.roots[share], filepath.FromSlash(path))
		canonical := filepath.Join(f.realRoot(share), filepath.FromSlash(path))
		if f.shares.Excluded(full) || f.shares.Excluded(canonical) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		candidate, err := root.Lstat(filepath.FromSlash(path))
		if err != nil {
			return err
		}
		if candidate.Mode().IsRegular() && os.SameFile(info, candidate) {
			found++
			if count <= 64 {
				names = append(names, filepath.FromSlash(path))
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if elapsed := time.Since(started); elapsed > 100*time.Millisecond {
		logging.Infof("client: hardlink scan share=%s links=%d visited=%d took=%s", share, count, visited, elapsed)
	}
	if found != count || (len(names) > 0 && !f.verifyAliases(root, share, info, names)) {
		return errtoken.With(errtoken.Permission, fmt.Errorf("hard-linked file has aliases outside this share or its exclusions"))
	}
	if err := confirmLinks(file, count); err != nil {
		return err
	}
	f.shares.aliases.put(key, names)
	return nil
}

func confirmLinks(file *os.File, count uint64) error {
	after, err := file.Stat()
	if err != nil {
		return err
	}
	current, err := linkCount(file, after)
	if err != nil {
		return err
	}
	if current != count {
		return errtoken.With(errtoken.Permission, fmt.Errorf("hard-linked file has aliases outside this share or its exclusions"))
	}
	return nil
}

func (f *FS) Link(share, oldRel, newRel string) error {
	root, source, err := f.rootedPath(share, oldRel, false)
	if err != nil {
		return err
	}
	_, target, err := f.rootedPath(share, newRel, false)
	if err != nil {
		return err
	}
	f.publishMu.Lock()
	defer f.publishMu.Unlock()
	sourceInfo, err := root.Lstat(source)
	if err != nil {
		return tokenForOSError(err)
	}
	if !sourceInfo.Mode().IsRegular() {
		return errtoken.With(errtoken.Permission, fmt.Errorf("hard link requires regular source file"))
	}
	file, err := root.OpenFile(source, readOpenFlags(), 0)
	if err != nil {
		return tokenForOSError(err)
	}
	defer file.Close()
	pinned, err := file.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(sourceInfo, pinned) {
		return revisionConflict()
	}
	if err := f.checkSharedLinks(share, file, pinned); err != nil {
		return err
	}
	if err := root.Link(source, target); err != nil {
		return tokenForOSError(err)
	}
	linked, err := root.Lstat(target)
	if err != nil {
		return err
	}
	if !linked.Mode().IsRegular() || !os.SameFile(pinned, linked) {
		// Do not remove an entry another local process may have replaced.
		return revisionConflict()
	}
	if err := f.checkSharedLinks(share, file, linked); err != nil {
		return err
	}
	return nil
}

func (c *fileService) serveLink(env proto.Envelope) error {
	if err := c.drainContent(env.ID); err != nil {
		return err
	}
	var req proto.RenameBody
	if err := json.Unmarshal(env.Body, &req); err != nil {
		return err
	}
	if req.Client != c.name {
		return fmt.Errorf("hard link addressed to another owner")
	}
	if shareOf(req.OldPath) != shareOf(req.NewPath) {
		return errtoken.With(errtoken.CrossClient, fmt.Errorf("hard link must stay inside one share"))
	}
	return c.fs.Link(shareOf(req.OldPath), restOf(req.OldPath), restOf(req.NewPath))
}
