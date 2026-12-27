package client

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/ispengya/peerfold/internal/errtoken"
	"github.com/ispengya/peerfold/internal/proto"
)

// checkSharedLinks permits linked contents only when every inode alias is an
// ordinary, non-excluded entry in this share. It intentionally avoids an alias
// cache: local processes can add an outside link without producing a share event.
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
		}
		return nil
	})
	if err != nil {
		return err
	}
	after, err := file.Stat()
	if err != nil {
		return err
	}
	current, err := linkCount(file, after)
	if err != nil {
		return err
	}
	if current != count || found != count {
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
