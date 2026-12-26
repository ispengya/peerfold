package main

import (
	"os"
	"os/exec"
	"strconv"
)

// The installed batch script transfers control to a temporary manager.
func launchMaintenance(path string) error {
	cmd := exec.Command("cmd.exe", "/d", "/c", `"%PEERFOLD_MAINTENANCE_ENTRY%"`)
	cmd.Env = append(os.Environ(), "PEERFOLD_MAINTENANCE_ENTRY="+path, "PEERFOLD_WAIT_PARENT="+strconv.Itoa(os.Getpid()))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
