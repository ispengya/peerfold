package client

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ispengya/peerfold/internal/proto"
)

func (f *FS) checkLinkTarget(share, rel, target string) error {
	full, err := f.LocalPath(share, rel)
	if err != nil {
		return err
	}
	canonical, err := filepath.Rel(f.realRoot(share), full)
	if err != nil {
		return err
	}
	// A directory alias may change the number of parent components available.
	// Validate both spellings so returned text stays inside either namespace.
	if _, err := proto.RelativeLinkTarget(filepath.ToSlash(canonical), target); err != nil {
		return err
	}
	resolved, err := proto.RelativeLinkTarget(filepath.ToSlash(rel), target)
	if err != nil {
		return err
	}
	root, ok := f.shares.Root(share)
	if !ok {
		return fmt.Errorf("unknown share")
	}
	if f.shares.Excluded(filepath.Join(root, filepath.FromSlash(resolved))) {
		return tokenForOSError(os.ErrNotExist)
	}
	canonicalTarget, _ := proto.RelativeLinkTarget(filepath.ToSlash(canonical), target)
	if f.shares.Excluded(filepath.Join(f.realRoot(share), filepath.FromSlash(canonicalTarget))) {
		return tokenForOSError(os.ErrNotExist)
	}
	return nil
}

func (f *FS) Symlink(share, rel, target string) error {
	if err := f.checkLinkTarget(share, rel, target); err != nil {
		return err
	}
	parent, base, err := f.parentRoot(share, rel)
	if err != nil {
		return err
	}
	defer parent.Close()
	f.publishMu.Lock()
	defer f.publishMu.Unlock()
	return tokenForOSError(parent.Symlink(filepath.FromSlash(target), base))
}

func (f *FS) Readlink(share, rel string) (string, error) {
	parent, base, err := f.parentRoot(share, rel)
	if err != nil {
		return "", err
	}
	defer parent.Close()
	target, err := parent.Readlink(base)
	if err != nil {
		return "", tokenForOSError(err)
	}
	target = filepath.ToSlash(target)
	if err := f.checkLinkTarget(share, rel, target); err != nil {
		return "", err
	}
	return target, nil
}

func (c *fileService) serveSymlink(env proto.Envelope) error {
	if err := c.drainContent(env.ID); err != nil {
		return err
	}
	var req proto.SymlinkBody
	if err := json.Unmarshal(env.Body, &req); err != nil {
		return err
	}
	if req.Client != c.name {
		return fmt.Errorf("symlink addressed to another owner")
	}
	return c.fs.Symlink(shareOf(req.Path), restOf(req.Path), req.Target)
}
