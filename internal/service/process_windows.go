//go:build windows

package service

import (
	"syscall"
)

func IsProcessAlive(pid int) bool {
	const processQueryLimitedInformation = 0x1000
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	// STILL_ACTIVE = 259
	return code == 259
}

// backgroundSysProcAttr is the platform half of LaunchBackground.
//
// CREATE_NEW_PROCESS_GROUP puts the child in its own process group so a
// Ctrl-C on the parent console does not also hit it.
func backgroundSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
}
