// Package service owns local component processes, PID files and login startup.
package service

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var ErrAutoStartUnsupported = errors.New("service: automatic startup is not implemented on this platform")

func PIDPath(component string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := "peerfold-" + component
	return filepath.Join(home, dir, component+".pid"), nil
}

// WritePID records the process ID of a running component.
func WritePID(component string, pid int) error {
	path, err := PIDPath(component)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strconv.Itoa(pid)), 0o644)
}

// ReadPID returns the recorded PID and whether it is alive.
func ReadPID(component string) (int, bool, error) {
	path, err := PIDPath(component)
	if err != nil {
		return 0, false, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, false, nil
		}
		return 0, false, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0, false, err
	}
	return pid, IsProcessAlive(pid), nil
}

// ClearPID removes the PID file.
func ClearPID(component string) error {
	path, err := PIDPath(component)
	if err != nil {
		return err
	}
	return os.Remove(path)
}

// Stop terminates a process, first gracefully then forcefully.
//
// SIGTERM is deliverable on Unix. Windows has no equivalent: os.Process.Signal
// only implements Kill there, so a non-Kill signal fails instead of being
// delivered. That failure is used as the signal that there is no grace to wait
// for, rather than sleeping out the deadline and then killing anyway.
//
// The grace is long enough for a client to finish the request it was serving
// and wait for the server's goodbye acknowledgement. It is still bounded: a
// process that ignores the signal is killed rather than allowed to make the
// stop command hang.
func Stop(pid int) error {
	if !IsProcessAlive(pid) {
		return nil
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	// Try graceful first.
	if err := proc.Signal(syscall.SIGTERM); err != nil {
		if !IsProcessAlive(pid) {
			return nil
		}
		return proc.Kill()
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if !IsProcessAlive(pid) {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Force kill
	return proc.Kill()
}

// ── Background process launch ──────────────────────────────

// LaunchBackground starts this executable in the background and returns its PID.
func LaunchBackground(args []string) (int, error) {
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = backgroundSysProcAttr()
	// Redirect output to log file
	component := "peerfold"
	if len(args) > 0 {
		component = args[0]
	}
	home, err := os.UserHomeDir()
	if err == nil {
		logDir := filepath.Join(home, "peerfold-"+component)
		os.MkdirAll(logDir, 0o700)
		logFile := filepath.Join(logDir, component+".log")
		if f, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			// The server prints its login code to stdout, which lands in this
			// file, so the log is a credential-bearing artifact.
			_ = f.Chmod(0o600)
			cmd.Stdout = f
			cmd.Stderr = f
			defer f.Close()
		}
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	return cmd.Process.Pid, nil
}
