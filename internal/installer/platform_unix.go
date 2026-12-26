//go:build linux || darwin

package installer

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

func reparsePoint(string) bool { return false }
func multipleLinks(p string) bool {
	st, e := os.Stat(p)
	if e != nil {
		return false
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	return ok && s.Nlink > 1
}
func replaceFile(from, to string) error { return os.Rename(from, to) }
func winfspAvailable() bool             { return false }

func platformProcesses(paths []string) ([]string, error) {
	var found []string
	if runtime.GOOS == "darwin" {
		return nil, errors.New("macOS 进程管理尚未开放")
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		pid, e := strconv.Atoi(entry.Name())
		if e != nil {
			continue
		}
		exe, e := os.Readlink(filepath.Join("/proc", entry.Name(), "exe"))
		if e != nil {
			continue
		}
		exe = strings.TrimSuffix(exe, " (deleted)")
		matched := false
		for _, p := range paths {
			if samePath(exe, p) {
				matched = true
				break
			}
		}
		if matched || (filepath.Base(exe) == "peerfold" && peerfoldBinary(exe)) {
			found = append(found, processLabel(pid, exe))
		}
	}
	return found, nil
}
func platformPath(l Layout, id string) (PathEdit, error) {
	p := PathEdit{Kind: "profile", Entry: filepath.Dir(l.Bin)}
	for _, entry := range filepath.SplitList(os.Getenv("PATH")) {
		if samePath(entry, p.Entry) {
			return PathEdit{}, nil
		}
	}
	shell := filepath.Base(os.Getenv("SHELL"))
	switch shell {
	case "sh", "bash":
		p.Target = filepath.Join(l.Home, ".profile")
	case "zsh":
		p.Target = filepath.Join(l.Home, ".zprofile")
	case "fish":
		p.Target = filepath.Join(l.Home, ".config", "fish", "conf.d", "peerfold.fish")
	default:
		return p, errors.New("无法识别 shell，请手动把 ~/.local/bin 加入 PATH")
	}
	p.Added = true
	p.Block = pathBlock(p.Entry, id, shell == "fish")
	if err := safePath(l.Home, p.Target); err != nil {
		return p, err
	}
	if multipleLinks(p.Target) {
		return p, errors.New("shell 配置存在硬链接，未自动修改")
	}
	return p, nil
}
func platformApplyPath(p PathEdit, add bool) error { return applyProfile(p, add) }

func platformStartups(l Layout, components []Component) ([]Startup, error) {
	var out []Startup
	for _, c := range components {
		name := strings.Replace(c.Name, "client:", "client-", 1)
		p := filepath.Join(l.Home, ".config", "autostart", "peerfold-"+name+".desktop")
		if err := safePath(l.Home, p); err != nil {
			return nil, err
		}
		b, err := os.ReadFile(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		matched := false
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "Exec=") {
				matched = startupMatches(strings.TrimPrefix(line, "Exec="), l.Bin, c.Name)
			}
		}
		if !matched {
			return nil, errors.New("自启动项无法确认归属，已保留：" + p)
		}
		out = append(out, Startup{Name: c.Name, Path: p, Value: string(b)})
	}
	return out, nil
}
func platformRemoveStartup(s Startup) error {
	b, err := os.ReadFile(s.Path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if string(b) != s.Value {
		return errors.New("自启动项在确认后发生变化：" + s.Path)
	}
	return os.Remove(s.Path)
}

func lockOperation(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, failure(6, "另一个安装/维护操作正在进行")
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }, nil
}
