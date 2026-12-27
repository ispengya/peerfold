//go:build windows

package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func processExecutable(pid int) (string, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(handle)
	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(handle, 0, &buf[0], &size); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:size]), nil
}

func VerifyProcessExecutable(pid int) error {
	expected, err := os.Executable()
	if err != nil {
		return err
	}
	actual, err := processExecutable(pid)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return nil
	}
	if err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Clean(expected), filepath.Clean(actual)) {
		return fmt.Errorf("运行记录指向其他程序，已取消更新：PID %d", pid)
	}
	return nil
}

func WaitForExecutableIdle(timeout time.Duration) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	deadline := time.Now().Add(timeout)
	for {
		snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
		if err != nil {
			return err
		}
		var entry windows.ProcessEntry32
		entry.Size = uint32(unsafe.Sizeof(entry))
		busy := false
		for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
			if int(entry.ProcessID) == os.Getpid() || !strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), filepath.Base(exe)) {
				continue
			}
			actual, queryErr := processExecutable(int(entry.ProcessID))
			if errors.Is(queryErr, windows.ERROR_INVALID_PARAMETER) {
				continue
			}
			if queryErr != nil {
				windows.CloseHandle(snapshot)
				return fmt.Errorf("无法检查同名进程，请退出其他 Peerfold 窗口后重试：%w", queryErr)
			}
			if strings.EqualFold(filepath.Clean(actual), filepath.Clean(exe)) {
				busy = true
			}
		}
		windows.CloseHandle(snapshot)
		if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
			return err
		}
		if !busy {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("还有后台进程使用当前程序，已取消安装；请等待启动操作结束或退出其他窗口后重试")
		}
		time.Sleep(100 * time.Millisecond)
	}
}
