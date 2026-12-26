//go:build !linux && !windows

package vfs

import "syscall"

// On the other platforms cgofuse builds for, its cgo build takes these values
// from the C library, so the standard library's constants are the same numbers
// the library will pass to the kernel.
const (
	ENOSYS     = int(syscall.ENOSYS)
	ENOTEMPTY  = int(syscall.ENOTEMPTY)
	EOPNOTSUPP = int(syscall.EOPNOTSUPP)
	ELOOP      = int(syscall.ELOOP)
	ENOATTR    = int(syscall.ENOATTR)
)
