// Package service owns local component processes, PID files and login startup.
package service

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ispengya/peerfold/internal/paths"
)

var ErrAutoStartUnsupported = errors.New("service: automatic startup is not implemented on this platform")

func PIDPath(component string) (string, error) {
	dir, err := paths.UserComponentDir(component)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, component+".pid"), nil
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
	logDir, err := paths.UserComponentDir(component)
	if err == nil {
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

// StartRole waits for the child to acknowledge successful initialization.
// The pipe is closed on readiness, so a detached role never depends on its
// parent remaining alive. Startup errors arrive over the same private pipe.
func StartRole(args ...string) error {
	if len(args) == 0 {
		return errors.New("请选择要启动的功能")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, append([]string{"__role"}, args...)...)
	cmd.SysProcAttr = backgroundSysProcAttr()
	component := args[0]
	if component == "client" && len(args) > 1 {
		component = "client-" + args[1]
	} else if component == "mount" && len(args) > 1 {
		component = args[1]
	}
	pidPath, err := PIDPath(component)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(pidPath), 0700); err != nil {
		return err
	}
	startupPath := filepath.Join(filepath.Dir(pidPath), "startup.log")
	startupLog, err := os.OpenFile(startupPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("无法创建启动日志：%w", err)
	}
	defer startupLog.Close()
	logger := log.New(startupLog, "", log.LstdFlags|log.Lmicroseconds)
	logger.Printf("starting %s", component)
	cmd.Stderr = startupLog
	r, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer r.Close()
	if err := cmd.Start(); err != nil {
		logger.Printf("process launch failed: %v", err)
		return err
	}
	logger.Printf("child launched: pid=%d; waiting for readiness (timeout=45s)", cmd.Process.Pid)
	done := make(chan error, 1)
	go func() {
		line, err := bufio.NewReader(r).ReadString('\n')
		if line != "ready\n" {
			if strings.TrimSpace(line) != "" {
				err = errors.New(strings.TrimSpace(line))
			} else if err == nil || errors.Is(err, io.EOF) {
				err = errors.New("进程在启动完成前退出，请检查本机日志")
			}
			done <- err
			return
		}
		done <- nil
	}()
	defer func() { go cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			logger.Printf("startup failed: %v; termination result=%v", err, cmd.Process.Kill())
		} else {
			logger.Printf("startup ready: pid=%d", cmd.Process.Pid)
		}
		return err
	case <-time.After(45 * time.Second):
		logger.Printf("startup timed out after 45 seconds: pid=%d; termination result=%v", cmd.Process.Pid, cmd.Process.Kill())
		return fmt.Errorf("等待 %s 启动超时（45 秒）。启动日志：%s；共享端扫描阶段请查看同目录 log.txt", args[0], startupPath)
	}
}
