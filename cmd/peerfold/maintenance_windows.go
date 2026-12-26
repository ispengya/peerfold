package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

// Run a temporary copy so maintenance can replace or remove the installed tool.
func launchMaintenance(path string) error {
	dir, err := os.MkdirTemp("", "peerfold-maintain-*")
	if err != nil {
		return err
	}
	started := false
	defer func() {
		if !started {
			_ = os.RemoveAll(dir)
		}
	}()
	source, err := os.Open(path)
	if err != nil {
		return err
	}
	defer source.Close()
	target := filepath.Join(dir, "peerfold-manage.exe")
	copy, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(copy, source)
	closeErr := copy.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	cmd := exec.Command(target, "maintain")
	cmd.Env = append(os.Environ(), "PEERFOLD_WAIT_PARENT="+strconv.Itoa(os.Getpid()))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	started = true
	return cmd.Process.Release()
}
