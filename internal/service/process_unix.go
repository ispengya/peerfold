//go:build linux || darwin

package service

import (
	"os"
	"path/filepath"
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

// LockRole is held for the lifetime of a menu-owned background role.
func LockRole(component string) (func(), error) {
	path, err := PIDPath(component)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }, nil
}
