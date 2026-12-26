//go:build linux || darwin

package client

import (
	"fmt"
	"os"
	"syscall"
)

func readOpenFlags() int { return os.O_RDONLY | syscall.O_NONBLOCK }

// A hard link can alias an otherwise unshared file. Refuse content reads for
// multiply linked files; atomic replacement writes never modify that inode.
func checkSingleLink(_ *os.File, info os.FileInfo) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 {
		return fmt.Errorf("client: hard-linked file is not available through a share: %w", os.ErrPermission)
	}
	return nil
}
