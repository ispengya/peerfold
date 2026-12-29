package client

import (
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/ispengya/peerfold/internal/errtoken"
	"golang.org/x/sys/windows"
)

var reopenFile = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReOpenFile")

// Reopen the object already resolved inside os.Root. Opening the absolute
// name a second time would race ancestor replacement. GENERIC_WRITE would
// also reject the very read-only files whose attributes need to be reset.
func openExtraFile(root *os.Root, name string) (*os.File, error) {
	pinned, err := root.OpenFile(name, readOpenFlags(), 0)
	if err != nil {
		return nil, err
	}
	defer pinned.Close()
	h, _, err := reopenFile.Call(pinned.Fd(), windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_FLAG_BACKUP_SEMANTICS)
	if windows.Handle(h) == windows.InvalidHandle {
		return nil, err
	}
	return os.NewFile(h, pinned.Name()), nil
}

func setExtraTime(file *os.File, which string, value time.Time) error {
	if which != "creation" {
		return errtoken.With(errtoken.Unsupported, fmt.Errorf("extra timestamp %s is unsupported on Windows", which))
	}
	if !time.Unix(0, value.UnixNano()).Equal(value) {
		return fmt.Errorf("creation time out of range")
	}
	ft := windows.NsecToFiletime(value.UnixNano())
	err := windows.SetFileTime(windows.Handle(file.Fd()), &ft, nil, nil)
	runtime.KeepAlive(file)
	return tokenForOSError(err)
}

func preserveCreationTime(file *os.File, original os.FileInfo) error { return nil }
