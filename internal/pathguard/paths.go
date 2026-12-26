// Package pathguard applies the same directory policy to desktop, CLI and mount
// startup. Paths are canonicalized for comparisons, including missing leaves.
package pathguard

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/paths"
	"github.com/ispengya/peerfold/internal/service"
)

func Canonical(path string) (string, error) {
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
		return "", fmt.Errorf("目录需要完整路径：%s", path)
	}
	path = filepath.Clean(path)
	var missing []string
	for current := path; ; current = filepath.Dir(current) {
		real, err := filepath.EvalSymlinks(current)
		if err == nil {
			if len(missing) > 0 {
				info, err := os.Stat(real)
				if err != nil {
					return "", err
				}
				if !info.IsDir() {
					return "", fmt.Errorf("目录的父路径不是文件夹：%s", real)
				}
			}
			for i := len(missing) - 1; i >= 0; i-- {
				real = filepath.Join(real, missing[i])
			}
			return real, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if filepath.Dir(current) == current {
			return "", err
		}
		missing = append(missing, filepath.Base(current))
	}
}

func Overlap(a, b string) bool {
	if node.IsUnder(a, b) || node.IsUnder(b, a) {
		return true
	}
	// Case-insensitive filesystems can name the same directory with different
	// spelling. Compare existing directory identities as well as path text.
	ancestor := func(parent, child string) bool {
		selected, err := os.Stat(parent)
		if err != nil {
			return false
		}
		for p := child; ; p = filepath.Dir(p) {
			if info, err := os.Stat(p); err == nil && os.SameFile(selected, info) {
				return true
			}
			if filepath.Dir(p) == p {
				return false
			}
		}
	}
	return ancestor(a, b) || ancestor(b, a)
}

func safeLocation(path string) (string, error) {
	canonical, err := Canonical(path)
	if err != nil {
		return "", err
	}
	if canonical == filepath.VolumeName(canonical)+string(filepath.Separator) {
		return "", errors.New("不能使用文件系统根目录作为共享或挂载目录")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	home, err = Canonical(home)
	if err != nil {
		return "", err
	}
	if canonical == home {
		return "", errors.New("不能使用整个用户目录作为共享或挂载目录，请选择专用子目录")
	}
	for _, name := range []string{"server", "clients", "mount", "runtime"} {
		private, err := Canonical(filepath.Join(paths.Root(home), name))
		if err != nil {
			return "", err
		}
		if Overlap(canonical, private) {
			return "", errors.New("共享或挂载目录不能包含或位于 Peerfold 的配置、凭据和运行记录目录内")
		}
	}
	return canonical, nil
}

func Share(path string) (string, error) {
	canonical, err := safeLocation(path)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(filepath.Clean(path))
	if err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
		return "", errors.New("共享根目录必须是普通文件夹，不能是文件或符号链接")
	}
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	return canonical, nil
}

// Mount is read-only validation. Creating the directory happens at mount startup.
func Mount(path string) (string, error) {
	canonical, err := safeLocation(path)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(filepath.Clean(path))
	if os.IsNotExist(err) {
		return canonical, nil
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("挂载根目录必须是普通文件夹，不能是文件或符号链接")
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return "", err
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil {
		return "", err
	}
	if !os.SameFile(info, opened) {
		return "", errors.New("挂载目录已发生变化，请重新选择")
	}
	dir, err := root.Open(".")
	if err != nil {
		return "", err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return "", err
	}
	if len(entries) != 0 {
		return "", errors.New("挂载根目录必须为空，现有文件会保留，请选择空目录")
	}
	return canonical, nil
}

func Pair(share, mount string) error {
	s, err := Share(share)
	if err != nil {
		return err
	}
	m, err := Canonical(mount)
	if err != nil {
		return err
	}
	if Overlap(s, m) {
		return fmt.Errorf("共享目录与挂载目录不能相同或互相包含：%s；%s", share, mount)
	}
	return nil
}

func configuredMounts() ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	point := filepath.Join(home, paths.DefaultMountName)
	path := filepath.Join(paths.Root(home), "mount", "config.json")
	cfg, err := config.Load(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if cfg.MountPoint != "" {
		point = cfg.MountPoint
	}
	points := []string{point}
	_, alive, err := service.ReadPID("mount")
	if err != nil {
		return nil, err
	}
	if alive {
		data, err := os.ReadFile(filepath.Join(filepath.Dir(path), "state.json"))
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if err == nil {
			var state struct {
				MountPoint string `json:"mount_point"`
			}
			if err := json.Unmarshal(data, &state); err != nil {
				return nil, err
			}
			if state.MountPoint != "" {
				points = append(points, state.MountPoint)
			}
		}
	}
	return points, nil
}

// Shares rejects conflicts with a saved or currently active local mount.
func Shares(shares map[string]string) error {
	points, err := configuredMounts()
	if err != nil {
		return err
	}
	for _, share := range shares {
		if _, err := Share(share); err != nil {
			return err
		}
		for _, point := range points {
			if err := Pair(share, point); err != nil {
				return err
			}
		}
	}
	return nil
}

func ConfiguredShares(point string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dirs, err := paths.ClientDirs(home)
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		cfg, err := config.Load(filepath.Join(dir, "config.json"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		for _, share := range cfg.Shares {
			if err := Pair(share, point); err != nil {
				return err
			}
		}
	}
	return nil
}

// WithLock serializes publishing shared-folder and mount configuration/state.
// It is separate from desktop-operation because background child processes also
// validate their saved settings before acknowledging startup.
func WithLock(work func() error) error {
	unlock, err := service.LockRole("filesystem-boundaries")
	if err != nil {
		return err
	}
	defer unlock()
	return work()
}
