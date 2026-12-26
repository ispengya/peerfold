//go:build darwin || linux

package main

import (
	"os"
	"syscall"
)

// Release the installed executable before the maintenance tool checks for running roles.
func launchMaintenance(path string) error {
	return syscall.Exec(path, []string{path, "maintain"}, os.Environ())
}
