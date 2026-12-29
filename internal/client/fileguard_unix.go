//go:build linux || darwin

package client

import (
	"fmt"
	"os"
	"syscall"
)

func openModeFile(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, readOpenFlags(), 0)
}

func readOpenFlags() int { return os.O_RDONLY | syscall.O_NONBLOCK }

// Writable revisions and atomic replacement still require a single alias.
// Contained hard-link reads use checkSharedLinks instead.
func checkSingleLink(_ *os.File, info os.FileInfo) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 {
		return fmt.Errorf("client: hard-linked file is not available through a share: %w", os.ErrPermission)
	}
	return nil
}

func linkCount(_ *os.File, info os.FileInfo) (uint64, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("file identity unavailable")
	}
	return uint64(stat.Nlink), nil
}

func metadataLinks(info os.FileInfo) uint32 {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() {
		return 0
	}
	return uint32(stat.Nlink)
}

func enrichLinkInfo(_ *os.Root, _ string, info os.FileInfo) (os.FileInfo, error) { return info, nil }

func readFileInfo(_ *os.File, info os.FileInfo) (os.FileInfo, error) { return info, nil }
