package installer

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

type nativeSystem struct{}

func (nativeSystem) Processes(paths []string) ([]string, error) { return platformProcesses(paths) }
func (nativeSystem) Startups(l Layout, c []Component) ([]Startup, error) {
	return platformStartups(l, c)
}
func (nativeSystem) RemoveStartup(s Startup) error { return platformRemoveStartup(s) }
func (nativeSystem) PathRegistration(l Layout, id string) (PathEdit, error) {
	return platformPath(l, id)
}
func (nativeSystem) ApplyPath(p PathEdit, add bool) error { return platformApplyPath(p, add) }

func (e *Engine) validatePathEdit(p PathEdit, id string) error {
	if !p.Added && p.Kind == "" {
		return nil
	}
	if !samePath(p.Entry, filepath.Dir(e.Layout.Bin)) {
		return errors.New("PATH 记录与安装目录不符")
	}
	if e.GOOS == "windows" {
		if p.Kind != "registry" || p.Target != "Environment" {
			return errors.New("非法 PATH 注册记录")
		}
		return nil
	}
	allowed := map[string]bool{}
	for _, n := range []string{".profile", ".bashrc", ".zshrc", ".zprofile", ".config/fish/conf.d/peerfold.fish"} {
		allowed[filepath.Join(e.Layout.Home, filepath.FromSlash(n))] = true
	}
	if p.Kind != "profile" || !allowed[p.Target] || p.Block != pathBlock(p.Entry, id, strings.HasSuffix(p.Target, ".fish")) {
		return errors.New("非法 shell PATH 注册记录")
	}
	return safePath(e.Layout.Home, p.Target)
}

func pathBlock(entry, id string, fish bool) string {
	quoted := "'" + strings.ReplaceAll(entry, "'", "'\"'\"'") + "'"
	line := "export PATH=" + quoted + ":\"$PATH\""
	if fish {
		line = "fish_add_path --path " + quoted
	}
	return "\n# >>> peerfold PATH " + id + " >>>\n" + line + "\n# <<< peerfold PATH " + id + " <<<\n"
}

func applyProfile(p PathEdit, add bool) error {
	if !p.Added {
		return nil
	}
	if multipleLinks(p.Target) {
		return errors.New("shell 配置存在硬链接，未自动修改")
	}
	b, err := os.ReadFile(p.Target)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if !utf8.Valid(b) {
		return errors.New("shell 配置不是 UTF-8，未自动修改")
	}
	marker := "# >>> peerfold PATH "
	if add {
		if bytes.Contains(b, []byte(p.Block)) {
			return nil
		}
		if bytes.Contains(b, []byte(marker)) {
			return errors.New("已有另一条 peerfold PATH 配置，请先核对")
		}
		if err = os.MkdirAll(filepath.Dir(p.Target), 0o755); err != nil {
			return err
		}
		b = append(b, []byte(p.Block)...)
	} else {
		if !bytes.Contains(b, []byte(p.Block)) {
			if bytes.Contains(b, []byte(marker)) {
				return errors.New("PATH 片段已被修改，未自动覆盖")
			}
			return nil
		}
		b = bytes.Replace(b, []byte(p.Block), nil, 1)
	}
	mode := os.FileMode(0o644)
	if st, e := os.Stat(p.Target); e == nil {
		mode = st.Mode().Perm()
	}
	return writeAtomic(p.Target, b, mode)
}

func startupMatches(value, exe, component string) bool {
	// Compare the executable token, not a substring of another command.
	value = strings.TrimSpace(value)
	var first, rest string
	if strings.HasPrefix(value, "\"") {
		i := strings.Index(value[1:], "\"")
		if i < 0 {
			return false
		}
		first = value[1 : i+1]
		rest = value[i+2:]
	} else {
		i := strings.IndexAny(value, " \t")
		if i < 0 {
			return false
		}
		first, rest = value[:i], value[i:]
	}
	if !samePath(first, exe) {
		return false
	}
	args := strings.Fields(rest)
	if component == "resume" {
		return len(args) == 1 && args[0] == "resume"
	}
	role := strings.SplitN(component, ":", 2)[0]
	if len(args) == 0 || args[0] != role {
		return false
	}
	if role == "client" {
		parts := strings.SplitN(component, ":", 2)
		if len(parts) != 2 {
			return false
		}
		found := false
		for i, a := range args {
			if a == "--name" && i+1 < len(args) && strings.Trim(args[i+1], "\"") == parts[1] {
				found = true
			}
			if a == "--name="+parts[1] {
				found = true
			}
		}
		return found
	}
	return true
}

func processLabel(pid int, exe string) string { return fmt.Sprintf("PID %d (%s)", pid, exe) }
