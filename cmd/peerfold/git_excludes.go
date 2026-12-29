package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/config"
)

// Warn without changing the user's access policy. Hidden repositories
// cannot be opened on the mount, so skip those trees entirely.
func checkShareExcludes(req desktopRequest) ([]string, error) {
	if err := desktopValidateShares(req.Shares); err != nil {
		return nil, err
	}
	excludes, patterns, err := desktopUpdateExcludes(config.Config{}, req.Shares, req.ShareExcludes)
	if err != nil {
		return nil, err
	}
	sh, err := client.NewSharesWithPatterns(shareArgs(req.Shares), excludes, patterns)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var examples []string
	count := 0
	incomplete := false
	for _, name := range sh.Names() {
		if len(req.ShareExcludes[name]) == 0 {
			continue
		}
		root, _ := sh.Root(name)
		err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				incomplete = true
				return nil
			}
			if d.Name() == ".git" && path != root {
				if !sh.Excluded(path) {
					dir := filepath.Dir(path)
					if err := trackedPaths(ctx, dir, func(rel string) {
						full := filepath.Join(dir, filepath.FromSlash(rel))
						if !sh.Excluded(full) {
							return
						}
						count++
						if len(examples) < 4 {
							p, _ := filepath.Rel(root, full)
							examples = append(examples, filepath.ToSlash(p))
						}
					}); err != nil {
						incomplete = true
					}
				}
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() && path != root && sh.Excluded(path) {
				return filepath.SkipDir
			}
			return nil
		})
		if err != nil {
			incomplete = true
		}
	}
	var warnings []string
	if count > 0 {
		warnings = append(warnings, fmt.Sprintf("排除规则会隐藏 %d 个 Git 已跟踪文件。挂载里的 Git 可能将它们显示为已删除，执行 git add -A 可能暂存这些删除。可取消并改用更具体的路径。\n%s", count, strings.Join(examples, "\n")))
	}
	if incomplete {
		warnings = append(warnings, "未能检查所有子目录或 Git 索引，请确认排除规则不会隐藏已跟踪文件。")
	}
	return warnings, nil
}

func trackedPaths(ctx context.Context, dir string, visit func(string)) error {
	cmd := exec.CommandContext(ctx, "git", "--no-optional-locks", "-c", "core.fsmonitor=false", "ls-files", "--cached", "--deduplicate", "-z")
	cmd.Dir = dir
	for _, item := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(item), "GIT_") {
			cmd.Env = append(cmd.Env, item)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	r := bufio.NewReader(out)
	for {
		path, err := r.ReadString(0)
		if err != nil {
			_ = out.Close()
			if wait := cmd.Wait(); wait != nil {
				return wait
			}
			if err == io.EOF && path == "" {
				return nil
			}
			return err
		}
		visit(path[:len(path)-1])
	}
}
