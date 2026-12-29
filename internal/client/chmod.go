package client

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"

	"github.com/ispengya/peerfold/internal/proto"
)

func (f *FS) Chmod(share, rel string, mode uint32) error {
	root, name, err := f.rootedPath(share, rel, false)
	if err != nil {
		return err
	}
	f.publishMu.Lock()
	defer f.publishMu.Unlock()
	before, err := root.Lstat(name)
	if err != nil {
		return tokenForOSError(err)
	}
	if !before.Mode().IsRegular() && !before.IsDir() {
		return fmt.Errorf("chmod requires regular file or directory")
	}
	file, err := openModeFile(root, name)
	if err != nil {
		return tokenForOSError(err)
	}
	defer file.Close()
	pinned, err := file.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(before, pinned) {
		return revisionConflict()
	}
	if runtime.GOOS == "windows" && pinned.Mode().IsRegular() {
		if err := checkSingleLink(file, pinned); err != nil {
			return err
		}
	}
	return tokenForOSError(file.Chmod(os.FileMode(mode & 0777)))
}

func (c *fileService) serveChmod(env proto.Envelope) error {
	if err := c.drainContent(env.ID); err != nil {
		return err
	}
	var req proto.ChmodBody
	if err := json.Unmarshal(env.Body, &req); err != nil {
		return err
	}
	if req.Client != c.name {
		return fmt.Errorf("chmod addressed to another owner")
	}
	return c.fs.Chmod(shareOf(req.Path), restOf(req.Path), req.Mode)
}
