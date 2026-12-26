package installer

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// protectedShares is read from every known client, including roles the user
// did not select. A reset must never remove a file shared by another role.
func (e *Engine) protectedShares() ([]string, error) {
	components, err := e.components()
	if err != nil {
		return nil, err
	}
	var shares []string
	for _, c := range components {
		p := filepath.Join(c.Dir, "config.json")
		if err = safePath(e.Layout.Home, p); err != nil {
			return nil, err
		}
		b, er := os.ReadFile(p)
		if os.IsNotExist(er) {
			continue
		}
		if er != nil {
			return nil, er
		}
		var cfg struct {
			Shares map[string]string `json:"shares"`
		}
		if er = json.Unmarshal(b, &cfg); er != nil {
			return nil, fmt.Errorf("配置损坏，无法确认分享目录，未删除文件：%s", p)
		}
		for _, share := range cfg.Shares {
			if !filepath.IsAbs(share) {
				return nil, fmt.Errorf("分享路径不是绝对路径，请先核对：%s", p)
			}
			share = filepath.Clean(share)
			if resolved, er := filepath.EvalSymlinks(share); er == nil {
				shares = append(shares, resolved)
			}
			shares = append(shares, share)
		}
	}
	return shares, nil
}

func (e *Engine) validateDeletion(path string, shares []string) error {
	if err := safePath(e.Layout.Home, path); err != nil {
		return err
	}
	for _, share := range shares {
		if within(share, path) {
			return fmt.Errorf("目标位于分享目录内，已保留：%s", path)
		}
	}
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || multipleLinks(path) {
		return fmt.Errorf("拒绝删除非普通文件或硬链接：%s", path)
	}
	return nil
}

func (e *Engine) Maintain(approved *Plan, out io.Writer) error {
	e.defaults()
	if approved == nil || approved.Action == "install" || approved.Action == "doctor" {
		return errors.New("维护需要已确认的计划")
	}
	if approved.Action != "clean" {
		if err := e.idle(); err != nil {
			return err
		}
	}
	release, err := e.acquire()
	if err != nil {
		return err
	}
	defer release()
	if pending, er := e.RecoveryPlan(); er != nil {
		return er
	} else if pending != nil {
		return failure(6, "发现待恢复安装事务，请重新运行并确认恢复")
	}
	fresh, err := e.Plan(approved.Action, approved.options)
	if err != nil {
		return err
	}
	a, _ := json.Marshal(approved.Changes)
	b, _ := json.Marshal(fresh.Changes)
	if string(a) != string(b) || !sameManifest(approved.manifest, fresh.manifest) {
		return failure(6, "计划在确认后发生变化，请重新确认")
	}
	shares, err := e.protectedShares()
	if err != nil {
		return err
	}
	for _, change := range fresh.Changes {
		if change.Action == "移除 PATH 登记" || change.Action == "移除自启动" {
			continue
		}
		if err = e.validateDeletion(change.Path, shares); err != nil {
			return err
		}
	}
	if approved.Action == "clean" {
		if err = e.idle(); err != nil {
			fmt.Fprintln(out, "运行实例的日志已跳过，未清理文件。", err)
			return failure(4, "存在运行实例；保留日志")
		}
	} else {
		if err = e.idle(); err != nil {
			return err
		}
	}
	components := fresh.Components
	if fresh.Action == "uninstall" {
		components, err = e.components()
		if err != nil {
			return err
		}
	}
	var startups []Startup
	if fresh.Action != "clean" {
		startups, err = e.system.Startups(e.Layout, loginComponents(components, fresh.Action, fresh.options.Component))
		if err != nil {
			return err
		}
	}
	for _, s := range startups {
		if err = e.system.RemoveStartup(s); err != nil {
			return failure(4, "无法移除自启动，未继续删除角色文件：%v", err)
		}
		fmt.Fprintln(out, "已移除自启动：", s.Name)
	}
	if fresh.Action == "uninstall" && fresh.manifest.Path.Added {
		if err = e.validatePathEdit(fresh.manifest.Path, fresh.manifest.ID); err != nil {
			return err
		}
		if err = e.system.ApplyPath(fresh.manifest.Path, false); err != nil {
			return failure(4, "PATH 移除失败，已保留程序及安装记录：%v", err)
		}
	}
	var failures []error
	changes := fresh.Changes
	if fresh.Action == "uninstall" {
		// Keep the installed maintenance entry available if removal of a role
		// file or the main program fails. The manifest is removed last below.
		changes = nil
		for _, change := range fresh.Changes {
			if change.Path != e.Layout.Manager && change.Path != e.Layout.Entry {
				changes = append(changes, change)
			}
		}
		for _, path := range []string{e.Layout.Manager, e.Layout.Entry} {
			for _, change := range fresh.Changes {
				if change.Path == path {
					changes = append(changes, change)
				}
			}
		}
	}
	for _, change := range changes {
		if change.Action == "移除 PATH 登记" || change.Action == "移除自启动" || change.Path == e.Layout.Manifest {
			continue
		}
		if fresh.Action == "uninstall" && len(failures) > 0 && (change.Path == e.Layout.Manager || change.Path == e.Layout.Entry) {
			continue
		}
		if err = e.validateDeletion(change.Path, shares); err != nil {
			failures = append(failures, err)
			continue
		}
		if err = os.Remove(change.Path); err != nil && !os.IsNotExist(err) {
			failures = append(failures, fmt.Errorf("%s：%w", change.Path, err))
			continue
		}
		fmt.Fprintln(out, "已处理：", change.Path)
	}
	if len(failures) > 0 {
		return failure(4, "部分文件未能清理，安装记录已保留：%v", errors.Join(failures...))
	}
	if fresh.Action == "uninstall" {
		if err = os.Remove(e.Layout.Manifest); err != nil && !os.IsNotExist(err) {
			return failure(4, "程序已删除，安装记录清理失败：%v", err)
		}
		// Only empty, dedicated program directories may disappear. Shared bin
		// and user state directories (which retain the OS lock) remain intact.
		_ = os.Remove(filepath.Dir(e.Layout.Manager))
	}
	fmt.Fprintln(out, "操作完成。分享内容已保留。")
	return nil
}

func (e *Engine) PrintPlan(p *Plan, out io.Writer) {
	titles := map[string]string{
		"install": "安装或更新", "clean": "清理日志", "reset": "重置设置", "uninstall": "卸载程序", "doctor": "检查运行环境",
	}
	title := titles[p.Action]
	if title == "" {
		title = p.Action
	}
	fmt.Fprintln(out, "\nPeerfold · "+title)
	if p.Action == "install" {
		fmt.Fprintln(out, "仅为当前用户安装。只运行服务端或共享文件夹时无需安装挂载驱动。")
	}
	fmt.Fprintln(out, "请先核对下列变更。确认前不会修改文件。")
	if len(p.Changes) == 0 {
		fmt.Fprintln(out, "没有需要变更的文件。")
	}
	for _, c := range p.Changes {
		fmt.Fprintf(out, "  %s  %s", c.Action, c.Path)
		if c.Detail != "" {
			fmt.Fprintf(out, "（%s）", c.Detail)
		}
		fmt.Fprintln(out)
	}
	for _, note := range p.Notes {
		fmt.Fprintln(out, "  提示：", note)
	}
}
