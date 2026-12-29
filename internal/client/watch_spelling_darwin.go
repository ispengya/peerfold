package client

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// kqueue can synthesize a second CREATE for the old spelling after RENAME,
// then keep delivering writes under that name. Ask the anchored descriptor
// for the on-disk spelling instead of enumerating the parent on every write.
func watchSpelling(root *os.Root, rel string, info os.FileInfo, removed bool) (bool, error) {
	if rel == "." {
		return true, nil
	}
	if (info.Mode().IsRegular() || info.IsDir()) && metadataLinks(info) <= 1 {
		if f, err := root.OpenFile(rel, syscall.O_EVTONLY, 0); err == nil {
			defer f.Close()
			var buf [unix.PathMax]byte
			_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), unix.F_GETPATH, uintptr(unsafe.Pointer(&buf[0])))
			runtime.KeepAlive(f)
			if errno == 0 {
				return filepath.Base(unix.ByteSliceToString(buf[:])) == filepath.Base(rel), nil
			}
		}
	}
	return hasExactEntry(root, rel)
}
