package client

/*
#include <sys/attr.h>
#include <sys/time.h>
#include <errno.h>
#include <unistd.h>
static int peerfold_set_extra_time(int fd, int which, long long sec, long nsec) {
 struct attrlist attrs = {0};
 attrs.bitmapcount = ATTR_BIT_MAP_COUNT;
 attrs.commonattr = which == 1 ? ATTR_CMN_CRTIME : which == 2 ? ATTR_CMN_CHGTIME : ATTR_CMN_BKUPTIME;
 struct timespec value = {(time_t)sec, nsec};
 if (fsetattrlist(fd, &attrs, &value, sizeof(value), 0) == -1) return errno;
 return 0;
}
*/
import "C"

import (
	"fmt"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func setExtraTime(file *os.File, which string, value time.Time) error {
	code := 0
	switch which {
	case "creation":
		code = 1
	case "change":
		code = 2
	case "backup":
		code = 3
	default:
		return fmt.Errorf("unknown extra timestamp")
	}
	errno := C.peerfold_set_extra_time(C.int(file.Fd()), C.int(code), C.longlong(value.Unix()), C.long(value.Nanosecond()))
	if errno != 0 {
		return syscall.Errno(errno)
	}
	return nil
}
func preserveCreationTime(file *os.File, original os.FileInfo) error {
	stat, ok := original.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("creation time unavailable")
	}
	return setExtraTime(file, "creation", time.Unix(stat.Birthtimespec.Sec, stat.Birthtimespec.Nsec))
}
func openExtraFile(root *os.Root, name string) (*os.File, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_SYMLINK|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}
