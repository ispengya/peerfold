package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ispengya/peerfold/internal/paths"
)

// MigrateData moves legacy role directories before a new process opens them.
// Directory renames preserve credentials, permissions and diagnostic history.
func MigrateData() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	home, err = filepath.Abs(home)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		return err
	}
	type move struct{ source, destination string }
	var moves []move
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "peerfold-") {
			continue
		}
		component := strings.TrimPrefix(entry.Name(), "peerfold-")
		if component != "server" && component != "mount" && component != "desktop-operation" && !strings.HasPrefix(component, "client-") {
			continue
		}
		if !entry.IsDir() {
			return fmt.Errorf("旧数据路径不是普通目录，请先核对：%s", filepath.Join(home, entry.Name()))
		}
		destination, err := paths.ComponentDir(home, component)
		if err != nil {
			return err
		}
		moves = append(moves, move{filepath.Join(home, entry.Name()), destination})
	}
	if len(moves) == 0 {
		return nil
	}
	unlock, err := LockRole("data-migration")
	if err != nil {
		return fmt.Errorf("正在整理数据目录，请稍后重试：%w", err)
	}
	defer unlock()
	var pending []move
	for _, item := range moves {
		if _, err := os.Lstat(item.source); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		if _, err := os.Lstat(item.destination); err == nil {
			return fmt.Errorf("新旧数据目录同时存在，请核对后再迁移：%s 和 %s", item.source, item.destination)
		} else if !os.IsNotExist(err) {
			return err
		}
		files, err := os.ReadDir(item.source)
		if err != nil {
			return err
		}
		for _, file := range files {
			if !strings.HasSuffix(file.Name(), ".pid") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(item.source, file.Name()))
			if err != nil {
				return err
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				return fmt.Errorf("旧进程记录异常，请先核对：%s", filepath.Join(item.source, file.Name()))
			}
			if IsProcessAlive(pid) {
				return fmt.Errorf("旧版功能仍在运行，请先在旧版中停止全部功能，再重新打开应用以迁移设置：PID %d", pid)
			}
		}
		pending = append(pending, item)
	}
	for _, item := range pending {
		for parent := filepath.Dir(item.destination); parent != home; parent = filepath.Dir(parent) {
			if info, err := os.Lstat(parent); err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
				return fmt.Errorf("数据目录包含链接或非目录路径：%s", parent)
			} else if err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		if err := os.MkdirAll(filepath.Dir(item.destination), 0700); err != nil {
			return err
		}
		if err := os.Rename(item.source, item.destination); err != nil {
			return errors.Join(errors.New("迁移未完成，已保留现有文件，请重新打开应用重试"), err)
		}
	}
	return nil
}
