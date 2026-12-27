package installer

import (
	"debug/buildinfo"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ispengya/peerfold/internal/paths"
)

func (e *Engine) Plan(action string, opts Options) (*Plan, error) {
	e.defaults()
	if !validAction(action) {
		return nil, failure(2, "未知操作：%s", action)
	}
	if opts.Purge && action != "uninstall" {
		return nil, failure(2, "--purge 仅用于卸载")
	}
	if action == "install" && opts.Component != "" {
		return nil, failure(2, "安装不区分角色，不接受 --component")
	}
	if (action == "reset" || (action == "uninstall" && opts.Purge)) && opts.Component == "" {
		return nil, failure(2, "必须明确指定 --component server|client:<name>|mount|all")
	}
	if action == "uninstall" && !opts.Purge && opts.Component != "" {
		return nil, failure(2, "保留设置的卸载不接受 --component；清设置请同时使用 --purge")
	}
	m, err := e.loadManifest()
	if err != nil {
		return nil, err
	}
	if err = e.checkFiles(m); err != nil {
		return nil, err
	}
	p := &Plan{Action: action, manifest: m, options: opts}
	components, err := e.components()
	if err != nil {
		return nil, err
	}
	if opts.Component != "" && opts.Component != "all" {
		found := false
		for _, c := range components {
			if c.Name == opts.Component {
				p.Components = append(p.Components, c)
				found = true
			}
		}
		if !found {
			return nil, failure(2, "未找到角色设置：%s", opts.Component)
		}
	} else {
		p.Components = components
	}
	if action == "install" {
		for _, path := range e.Layout.installFiles() {
			if err = safePath(e.Layout.Home, path); err != nil {
				return nil, err
			}
			if _, err = os.Lstat(path); err == nil && m == nil {
				if path != e.Layout.Bin || !peerfoldBinary(path) {
					return nil, fmt.Errorf("目标已存在且不归安装器管理：%s", path)
				}
				p.Notes = append(p.Notes, "导入现有 peerfold 程序；保留其配置："+path)
			} else if err != nil && !os.IsNotExist(err) {
				return nil, err
			}
			p.Changes = append(p.Changes, Change{"安装/更新", path, "验证成功后替换"})
		}
		p.Changes = append(p.Changes, Change{"记录", e.Layout.Manifest, "不含设备密钥"})
		p.Notes = append(p.Notes, "保留所有配置、凭据和分享文件；不启动服务。", "PATH 缺失时会添加当前用户的命令路径。")
		return p, nil
	}
	if action == "doctor" {
		return p, nil
	}
	if action == "uninstall" && m == nil {
		return nil, errors.New("没有可验证的安装记录；保留现有程序。旧安装请先通过管理工具 install 导入")
	}
	if action == "uninstall" {
		for _, f := range m.Files {
			p.Changes = append(p.Changes, Change{"卸载", f.Path, "仅移除与安装记录一致的文件"})
		}
		if m.Path.Added {
			p.Changes = append(p.Changes, Change{"移除 PATH 登记", m.Path.Target, m.Path.Entry})
		}
		p.Changes = append(p.Changes, Change{"删除安装记录", e.Layout.Manifest, "角色设置默认保留"})
	}
	for _, c := range p.Components {
		if action == "reset" || opts.Purge {
			for _, f := range append(append([]string{}, c.Files...), c.Logs...) {
				p.Changes = append(p.Changes, Change{"删除设置文件", f, c.Name})
			}
			if c.Name == "server" {
				p.Notes = append(p.Notes, "重置 server 后，所有设备需要重新登记。")
			}
		}
		if action == "clean" {
			for _, f := range c.Logs {
				p.Changes = append(p.Changes, Change{"清理日志", f, c.Name})
			}
		}
	}
	if action == "reset" || action == "uninstall" {
		startupComponents := p.Components
		if action == "uninstall" {
			startupComponents = components
		}
		items, err := e.system.Startups(e.Layout, loginComponents(startupComponents, action, opts.Component))
		if err != nil {
			return nil, err
		}
		for _, s := range items {
			p.Changes = append(p.Changes, Change{"移除自启动", s.Path, s.Name})
		}
	}
	if m == nil {
		p.Notes = append(p.Notes, "这是旧版本设置；仅操作已核对的角色文件，未知文件保留。")
	}
	p.Notes = append(p.Notes, "分享文件、源代码、WinFsp/FUSE 和项目构建产物均保留。")
	if action == "uninstall" && !opts.Purge {
		p.Notes = append(p.Notes, "保留所有角色设置和日志。")
	}
	return p, nil
}

func validAction(a string) bool {
	switch a {
	case "install", "clean", "reset", "uninstall", "doctor":
		return true
	}
	return false
}
func peerfoldBinary(path string) bool {
	i, e := buildinfo.ReadFile(path)
	return e == nil && i.Main.Path == "github.com/ispengya/peerfold" && i.Path == "github.com/ispengya/peerfold/cmd/peerfold"
}

func (e *Engine) Components() ([]Component, error) { return e.components() }

func (e *Engine) components() ([]Component, error) {
	entries, err := os.ReadDir(e.Layout.Home)
	if err != nil {
		return nil, err
	}
	names := map[string]string{"server": "peerfold-server", "mount": "peerfold-mount"}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "peerfold-client-") {
			name := strings.TrimPrefix(entry.Name(), "peerfold-client-")
			if name != "" && !strings.ContainsAny(name, "/\\\x00\r\n:") {
				names["client:"+name] = entry.Name()
			}
		}
	}
	for name, dir := range names {
		names[name] = filepath.Join(e.Layout.Home, dir)
	}
	dirs, err := paths.ClientDirs(e.Layout.Home)
	if err != nil {
		return nil, err
	}
	for _, dir := range dirs {
		names["client:"+filepath.Base(dir)] = dir
	}
	mountDirs, err := paths.MountDirs(e.Layout.Home)
	if err != nil {
		return nil, err
	}
	for _, dir := range mountDirs {
		if _, err := os.Stat(filepath.Join(dir, "config.json")); err == nil {
			names[paths.MountComponent(dir)] = dir
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	for _, component := range []string{"server", "mount"} {
		dir, err := paths.ComponentDir(e.Layout.Home, component)
		if err != nil {
			return nil, err
		}
		if _, err := os.Lstat(dir); err == nil {
			names[component] = dir
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	var out []Component
	for name, dir := range names {
		p := dir
		if _, err := os.Lstat(p); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return nil, err
		}
		if err := safePath(e.Layout.Home, p); err != nil {
			return nil, err
		}
		c := Component{Name: name, Dir: p}
		cfg := filepath.Join(p, "config.json")
		if _, err := os.Stat(cfg); err == nil {
			c.Files = append(c.Files, cfg)
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		// Only recognized files are eligible. Never recursively remove a role
		// directory; it may also contain user files or a configured share.
		names := []string{strings.Replace(name, "client:", "client-", 1) + ".pid", "state.json", "status.txt"}
		if name == "server" {
			names = append(names, "tls.crt", "tls.key", "enroll.key", "tokens.json", "desktop-query.json")
		}
		for _, file := range names {
			f := filepath.Join(p, file)
			if _, err := os.Lstat(f); err == nil {
				c.Files = append(c.Files, f)
			} else if !os.IsNotExist(err) {
				return nil, err
			}
		}
		for _, log := range []string{"log.txt", "startup.log", strings.Split(name, ":")[0] + ".log"} {
			f := filepath.Join(p, log)
			if _, err := os.Lstat(f); err == nil {
				c.Logs = append(c.Logs, f)
			} else if !os.IsNotExist(err) {
				return nil, err
			}
		}
		if len(c.Files) > 0 || len(c.Logs) > 0 {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// A combined login entry belongs to the whole machine. Resetting a single
// component must not disable login for the other components.
func loginComponents(components []Component, action, scope string) []Component {
	if action == "uninstall" || (action == "reset" && scope == "all") {
		return append(components, Component{Name: "resume"})
	}
	return components
}
