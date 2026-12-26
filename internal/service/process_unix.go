//go:build linux || darwin

package service

import (
	"syscall"
)

func IsProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// backgroundSysProcAttr is the platform half of LaunchBackground.
//
// Setsid detaches the child into its own session so it survives the parent
// terminal going away — the Unix equivalent of CREATE_NEW_PROCESS_GROUP
// combined with a clean process-group break.
func backgroundSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		Setsid: true,
	}
}
