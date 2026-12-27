//go:build windows

package service

import (
	"context"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

func stopEventName(pid int) (*uint16, error) {
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return nil, err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, err
	}
	return windows.UTF16PtrFromString(fmt.Sprintf(`Local\Peerfold-stop-%s-%d`, user.User.Sid.String(), pid))
}

// ShutdownContext adds a Windows event to the normal signal cancellation path.
// It works for GUI-subsystem cores that have no attached console.
func ShutdownContext(parent context.Context) (context.Context, context.CancelFunc, error) {
	ctx, cancel := context.WithCancel(parent)
	name, err := stopEventName(os.Getpid())
	if err != nil {
		cancel()
		return nil, nil, err
	}
	handle, err := windows.CreateEvent(nil, 1, 0, name)
	// CreateEvent returns a usable handle together with ERROR_ALREADY_EXISTS
	// when another context in this process is already listening.
	if err != nil && err != windows.ERROR_ALREADY_EXISTS {
		cancel()
		return nil, nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer windows.CloseHandle(handle)
		for ctx.Err() == nil {
			status, err := windows.WaitForSingleObject(handle, 100)
			if err != nil || status == windows.WAIT_OBJECT_0 {
				cancel()
				return
			}
		}
	}()
	return ctx, func() {
		cancel()
		// Close the event before another role in this process starts listening.
		<-done
	}, nil
}

// RequestStop never kills. Older cores without the event must be stopped by
// their own UI before an in-app update can safely continue.
func RequestStop(pid int, timeout time.Duration) error {
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err == windows.ERROR_INVALID_PARAMETER {
		return nil
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	if status, _ := windows.WaitForSingleObject(handle, 0); status == windows.WAIT_OBJECT_0 {
		return nil
	}
	name, err := stopEventName(pid)
	if err != nil {
		return err
	}
	event, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, name)
	if err != nil {
		return fmt.Errorf("无法通知旧进程正常退出，请先在旧版停止全部功能并退出：PID %d: %w", pid, err)
	}
	defer windows.CloseHandle(event)
	if err := windows.SetEvent(event); err != nil {
		return err
	}
	status, err := windows.WaitForSingleObject(handle, uint32(timeout/time.Millisecond))
	if err != nil {
		return err
	}
	if status != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("进程尚未正常退出，已取消更新以保留未完成操作：PID %d", pid)
	}
	return nil
}
