package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/service"
)

// The normal CLI keeps its foreground output. Menu children use stdout only
// for readiness, never for login codes or file names.
type roleOutput struct {
	io.Writer
	once      sync.Once
	component string
}

func signalReady(out io.Writer) {
	if r, ok := out.(*roleOutput); ok {
		r.state("运行中")
		r.once.Do(func() {
			if err := writePID(r.component, os.Getpid()); err != nil {
				fmt.Fprintln(os.Stdout, err)
				os.Exit(1)
			} else {
				fmt.Fprintln(os.Stdout, "ready")
			}
			os.Stdout.Close()
		})
	}
}

func backgroundRole(args []string) int {
	if len(args) == 0 {
		return 2
	}
	kind := args[0]
	out := &roleOutput{Writer: io.Discard, component: kind}
	switch kind {
	case "server":
		if len(args) != 1 {
			return 2
		}
	case "client":
		if len(args) != 2 || !node.ValidName(args[1]) || strings.ContainsAny(args[1], ":\\") {
			return 2
		}
		out.component = "client-" + args[1]
	case "mount":
		if len(args) != 1 {
			return 2
		}
	default:
		return 2
	}
	unlock, err := service.LockRole(out.component)
	if err != nil {
		fmt.Fprintln(os.Stdout, "该功能正在启动或运行，请返回菜单查看状态")
		return 1
	}
	defer unlock()
	if _, alive, err := readPID(out.component); err != nil || alive {
		fmt.Fprintln(os.Stdout, "已有运行实例或进程记录异常，请查看状态")
		return 1
	}
	defer func() {
		if pid, _, _ := readPID(out.component); pid == os.Getpid() {
			clearPID(out.component)
		}
	}()
	switch kind {
	case "server":
		return cmdServer(nil, out, os.Stdout)
	case "client":
		return cmdClient([]string{"--name", args[1]}, out, os.Stdout)
	default:
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		defer signal.Stop(sig)
		for {
			path, err := config.MountPath()
			if err != nil {
				fmt.Fprintln(os.Stdout, err)
				return 1
			}
			cfg, err := config.Load(path)
			if err != nil {
				fmt.Fprintln(os.Stdout, err)
				return 1
			}
			err = mountSlot(role{kind: "mount", path: path, cfg: cfg})
			if err == nil {
				break
			}
			if !waitForNetwork(err, out) {
				fmt.Fprintln(os.Stdout, err)
				return 1
			}
			if !pauseReconnect(out, sig) {
				return 0
			}
		}
		signal.Stop(sig)
		return runMount(nil, out, os.Stdout)
	}
}

func (r *roleOutput) state(text string) {
	path, err := pidFilePath(r.component)
	if err == nil {
		_ = os.WriteFile(filepath.Join(filepath.Dir(path), "status.txt"), []byte(text), 0600)
	}
}

// Only network failures are retried. Invalid credentials require a menu edit.
func waitForNetwork(err error, out io.Writer) bool {
	var networkError net.Error
	return isBackground(out) && (errors.As(err, &networkError) || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed))
}

func isBackground(out io.Writer) bool { _, ok := out.(*roleOutput); return ok }

func pauseReconnect(out io.Writer, sig <-chan os.Signal) bool {
	if r, ok := out.(*roleOutput); ok {
		signalReady(out)
		r.state("等待服务端连接")
	}
	select {
	case <-sig:
		return false
	case <-time.After(5 * time.Second):
		return true
	}
}

// Probe in a fresh process because WinFsp's DLL lookup is cached by cgofuse.
// Installing the driver while the menu is open must make Retry work immediately.
func checkMountDriver() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	output, err := exec.Command(exe, "__driver").CombinedOutput()
	if err != nil {
		if message := strings.TrimSpace(string(output)); message != "" {
			return errors.New(message)
		}
		return fmt.Errorf("检查挂载驱动失败：%w", err)
	}
	return nil
}
