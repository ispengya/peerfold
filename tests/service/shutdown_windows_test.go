//go:build windows

package service

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestShutdownEventRepeatedAndConcurrentContexts(t *testing.T) {
	for round := 0; round < 3; round++ {
		first, cancelFirst, err := ShutdownContext(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(cancelFirst)
		second, cancelSecond, err := ShutdownContext(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(cancelSecond)
		name, err := stopEventName(os.Getpid())
		if err != nil {
			t.Fatal(err)
		}
		event, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, name)
		if err != nil {
			t.Fatal(err)
		}
		err = windows.SetEvent(event)
		windows.CloseHandle(event)
		if err != nil {
			t.Fatal(err)
		}
		for _, ctx := range []context.Context{first, second} {
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
				t.Fatal("stop event did not cancel all listeners")
			}
		}
		cancelFirst()
		cancelSecond()
	}
}

func TestShutdownEventHelper(t *testing.T) {
	if os.Getenv("PEERFOLD_TEST_SHUTDOWN_HELPER") != "1" {
		return
	}
	ctx, cancel, err := ShutdownContext(context.Background())
	if err != nil {
		os.Exit(2)
	}
	defer cancel()
	fmt.Println("ready")
	<-ctx.Done()
	if err := os.WriteFile(os.Getenv("PEERFOLD_TEST_CLEANUP"), []byte("clean shutdown"), 0600); err != nil {
		os.Exit(3)
	}
	os.Exit(0)
}

func TestShutdownEventAllowsChildCleanup(t *testing.T) {
	marker := t.TempDir() + "/cleanup.txt"
	cmd := exec.Command(os.Args[0], "-test.run=^TestShutdownEventHelper$")
	cmd.Env = append(os.Environ(), "PEERFOLD_TEST_SHUTDOWN_HELPER=1", "PEERFOLD_TEST_CLEANUP="+marker)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.SysProcAttr = backgroundSysProcAttr()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	ready := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(pipe)
		if scanner.Scan() {
			ready <- scanner.Text()
		} else {
			ready <- ""
		}
	}()
	select {
	case line := <-ready:
		if line != "ready" {
			t.Fatal(line)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("child did not start")
	}
	if err := VerifyProcessExecutable(cmd.Process.Pid); err != nil {
		t.Fatal(err)
	}
	if err := RequestStop(cmd.Process.Pid, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != "clean shutdown" {
		t.Fatalf("cleanup missing: %q %v", data, err)
	}
}
