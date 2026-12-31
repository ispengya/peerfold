package client

import (
	"os"

	"golang.org/x/sys/unix"
)

// On local APFS, F_BARRIERFSYNC orders the staged contents before rename.
// F_FULLFSYNC on the pinned parent then persists both phases on the same
// device (fcntl(2)). The barrier by itself is never a durable acknowledgement.
func syncBeforeRename(f *os.File, parent *os.Root) (*os.File, error) {
	var st unix.Statfs_t
	if unix.Fstatfs(int(f.Fd()), &st) == nil && st.Flags&unix.MNT_LOCAL != 0 && unix.ByteSliceToString(st.Fstypename[:]) == "apfs" {
		if dir, err := parent.Open("."); err == nil {
			if _, err = unix.FcntlInt(f.Fd(), unix.F_BARRIERFSYNC, 0); err == nil {
				return dir, nil
			}
			dir.Close()
		}
	}
	return nil, f.Sync()
}

func syncAfterRename(dir *os.File) error {
	for {
		_, err := unix.FcntlInt(dir.Fd(), unix.F_FULLFSYNC, 0)
		if err != unix.EINTR {
			return err
		}
	}
}
