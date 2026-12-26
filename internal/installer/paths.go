// Package installer owns user-level installation and maintenance. It does not
// depend on the filesystem driver or start any peerfold role.
package installer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type Layout struct {
	Home, Bin, Manager, Entry, State, Manifest, Platform string
}

// installFiles includes a script entry only on Linux. Layout.Entry retains the
// legacy desktop path so old manifests can still be validated and uninstalled.
func (l Layout) installFiles() []string {
	files := []string{l.Bin, l.Manager}
	if l.Platform == "linux" {
		files = append(files, l.Entry)
	}
	return files
}

func UserLayout(home, localAppData, stateHome, platform string) (Layout, error) {
	if !filepath.IsAbs(home) {
		return Layout{}, errors.New("用户目录必须为绝对路径")
	}
	l := Layout{Home: filepath.Clean(home), Platform: platform}
	switch platform {
	case "windows":
		if localAppData == "" {
			localAppData = filepath.Join(home, "AppData", "Local")
		}
		l.Bin = filepath.Join(localAppData, "Programs", "Peerfold", "peerfold.exe")
		l.Manager = filepath.Join(filepath.Dir(l.Bin), "peerfold-manage.exe")
		l.Entry = filepath.Join(filepath.Dir(l.Bin), "cleanup.bat")
		l.State = filepath.Join(localAppData, "Peerfold")
	case "linux", "darwin":
		l.Bin = filepath.Join(home, ".local", "bin", "peerfold")
		l.Manager = filepath.Join(home, ".local", "lib", "peerfold", "peerfold-manage")
		l.Entry = filepath.Join(filepath.Dir(l.Manager), "cleanup.sh")
		if stateHome == "" {
			stateHome = filepath.Join(home, ".local", "state")
		}
		l.State = filepath.Join(stateHome, "peerfold")
		if platform == "darwin" {
			l.State = filepath.Join(home, "Library", "Application Support", "Peerfold")
		}
	default:
		return Layout{}, fmt.Errorf("不支持的平台：%s", platform)
	}
	l.Manifest = filepath.Join(l.State, "install.json")
	for _, p := range []string{l.Bin, l.Manager, l.Entry, l.State} {
		if err := safePath(l.Home, p); err != nil {
			return Layout{}, err
		}
	}
	return l, nil
}

// safePath checks every existing ancestor, including Windows reparse points.
// This deliberately rejects redirected user install folders rather than
// following them when performing file replacement or maintenance.
func safePath(root, target string) error {
	root = filepath.Clean(root)
	target = filepath.Clean(target)
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("拒绝操作用户目录以外或整个用户目录：%s", target)
	}
	for p := target; ; p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 || reparsePoint(p) {
				return fmt.Errorf("路径包含链接或 junction：%s", p)
			}
			if p != target && !info.IsDir() {
				return fmt.Errorf("父路径不是目录：%s", p)
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		parent := filepath.Dir(p)
		if parent == p {
			break
		}
	}
	return nil
}

func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func within(root, p string) bool {
	r, err := filepath.Rel(root, p)
	return err == nil && !filepath.IsAbs(r) && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}
