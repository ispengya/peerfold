//go:build windows

package installer

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func reparsePoint(path string) bool {
	p, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return true
	}
	a, e := windows.GetFileAttributes(p)
	return e == nil && a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}
func multipleLinks(path string) bool {
	f, e := os.Open(path)
	if e != nil {
		return false
	}
	defer f.Close()
	var i windows.ByHandleFileInformation
	e = windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &i)
	return e == nil && i.NumberOfLinks > 1
}
func replaceFile(from, to string) error {
	a, e := windows.UTF16PtrFromString(from)
	if e != nil {
		return e
	}
	b, e := windows.UTF16PtrFromString(to)
	if e != nil {
		return e
	}
	return windows.MoveFileEx(a, b, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
func winfspAvailable() bool {
	dll := "winfsp-x64.dll"
	if runtime.GOARCH == "arm64" {
		dll = "winfsp-a64.dll"
	}
	for _, base := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles")} {
		if base != "" {
			if _, e := os.Stat(filepath.Join(base, "WinFsp", "bin", dll)); e == nil {
				return true
			}
		}
	}
	return false
}
func platformProcesses(paths []string) ([]string, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var found []string
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		name := windows.UTF16ToString(entry.ExeFile[:])
		candidate := false
		for _, p := range paths {
			if strings.EqualFold(name, filepath.Base(p)) {
				candidate = true
			}
		}
		if !candidate {
			continue
		}
		h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, entry.ProcessID)
		if e != nil {
			return nil, failure(6, "无法核对正在运行的 %s，请先正常退出", name)
		}
		buf := make([]uint16, 32768)
		n := uint32(len(buf))
		e = windows.QueryFullProcessImageName(h, 0, &buf[0], &n)
		windows.CloseHandle(h)
		if e != nil {
			return nil, e
		}
		exe := windows.UTF16ToString(buf[:n])
		matched := false
		for _, p := range paths {
			if samePath(exe, p) {
				matched = true
				break
			}
		}
		// Other source/manual installations may use the same default config.
		// Verify their Go module identity before treating them as an instance.
		if matched || peerfoldBinary(exe) {
			found = append(found, processLabel(int(entry.ProcessID), exe))
		}
	}
	if !errors.Is(err, syscall.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	return found, nil
}
func readUserPath() (string, uint32, error) {
	k, e := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE)
	if e != nil {
		return "", registry.EXPAND_SZ, e
	}
	defer k.Close()
	v, kind, e := k.GetStringValue("Path")
	if errors.Is(e, registry.ErrNotExist) {
		return "", registry.EXPAND_SZ, nil
	}
	return v, kind, e
}
func pathHas(v, entry string) bool {
	for _, p := range strings.Split(v, ";") {
		expanded := p
		if src, e := windows.UTF16PtrFromString(p); e == nil {
			buf := make([]uint16, 32768)
			if n, e := windows.ExpandEnvironmentStrings(src, &buf[0], uint32(len(buf))); e == nil && n <= uint32(len(buf)) {
				expanded = windows.UTF16ToString(buf)
			}
		}
		if samePath(expanded, entry) {
			return true
		}
	}
	return false
}
func platformPath(l Layout, id string) (PathEdit, error) {
	v, _, err := readUserPath()
	if err != nil {
		return PathEdit{}, err
	}
	p := PathEdit{Kind: "registry", Target: "Environment", Entry: filepath.Dir(l.Bin)}
	p.Added = !pathHas(v, p.Entry)
	return p, nil
}
func platformApplyPath(p PathEdit, add bool) error {
	if !p.Added {
		return nil
	}
	v, kind, err := readUserPath()
	if err != nil {
		return err
	}
	if add {
		if pathHas(v, p.Entry) {
			return nil
		}
		v = strings.TrimRight(v, ";")
		if v != "" {
			v += ";"
		}
		v += p.Entry
	} else {
		parts := strings.Split(v, ";")
		kept := parts[:0]
		for _, part := range parts {
			if !samePath(part, p.Entry) {
				kept = append(kept, part)
			}
		}
		v = strings.Join(kept, ";")
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, "Environment", registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if kind == registry.EXPAND_SZ {
		err = k.SetExpandStringValue("Path", v)
	} else {
		err = k.SetStringValue("Path", v)
	}
	if err != nil {
		return err
	}
	msg, _ := windows.UTF16PtrFromString("Environment")
	proc := windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")
	proc.Call(0xffff, 0x001a, 0, uintptr(unsafe.Pointer(msg)), 0x0002, 2000, 0)
	return nil
}

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

func platformStartups(l Layout, components []Component) ([]Startup, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer k.Close()
	var out []Startup
	for _, c := range components {
		name := "peerfold-" + strings.Replace(c.Name, "client:", "client-", 1)
		v, _, e := k.GetStringValue(name)
		if errors.Is(e, registry.ErrNotExist) {
			continue
		}
		if e != nil {
			return nil, e
		}
		if !startupMatches(v, l.Bin, c.Name) {
			return nil, errors.New("自启动项无法确认归属，已保留：" + name)
		}
		out = append(out, Startup{Name: name, Path: runKey, Value: v})
	}
	return out, nil
}
func platformRemoveStartup(s Startup) error {
	k, e := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if e != nil {
		return e
	}
	defer k.Close()
	v, _, e := k.GetStringValue(s.Name)
	if errors.Is(e, registry.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	if v != s.Value {
		return errors.New("自启动项在确认后发生变化")
	}
	return k.DeleteValue(s.Name)
}
func lockOperation(path string) (func(), error) {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if e != nil {
		return nil, e
	}
	o := &windows.Overlapped{}
	e = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, o)
	if e != nil {
		f.Close()
		return nil, failure(6, "另一个安装/维护操作正在进行")
	}
	return func() { windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, o); f.Close() }, nil
}
