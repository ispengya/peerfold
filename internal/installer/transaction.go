package installer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

type replacement struct {
	Target, Stage, Backup, Before, After string
	Mode                                 os.FileMode
}
type transaction struct {
	Schema    int
	ID        string
	Files     []replacement
	Committed bool
}

func transactionID() (string, error) {
	var b [12]byte
	_, err := rand.Read(b[:])
	return hex.EncodeToString(b[:]), err
}

func (e *Engine) acquire() (func(), error) {
	if err := safePath(e.Layout.Home, e.Layout.State); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(e.Layout.State, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(e.Layout.State, "operation.lock")
	if err := safePath(e.Layout.Home, path); err != nil {
		return nil, err
	}
	if multipleLinks(path) {
		return nil, errors.New("拒绝锁定存在硬链接的文件")
	}
	return lockOperation(path)
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	ce := out.Close()
	if err == nil {
		err = ce
	}
	if err != nil {
		os.Remove(dst)
	}
	return err
}

func (e *Engine) checkTransaction(t *transaction) error {
	if t.Schema != Schema || len(t.ID) != 24 || len(t.Files) != 4 {
		return errors.New("无法恢复未知安装事务")
	}
	if _, err := hex.DecodeString(t.ID); err != nil {
		return err
	}
	allowed := map[string]bool{e.Layout.Bin: true, e.Layout.Manager: true, e.Layout.Entry: true, e.Layout.Manifest: true}
	for _, f := range t.Files {
		if !allowed[f.Target] || f.Stage != f.Target+".peerfold-"+t.ID+".new" || f.Backup != f.Target+".peerfold-"+t.ID+".old" || len(f.After) != 64 || (f.Before != "" && len(f.Before) != 64) {
			return errors.New("安装事务路径或文件摘要不合法")
		}
		delete(allowed, f.Target)
		for _, p := range []string{f.Target, f.Stage, f.Backup} {
			if err := safePath(e.Layout.Home, p); err != nil {
				return err
			}
		}
	}
	return nil
}

func removeMatching(path, expected string) error {
	d, err := digest(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if d != expected {
		return fmt.Errorf("文件已改变，恢复时保留：%s", path)
	}
	return os.Remove(path)
}

func (e *Engine) recover() error {
	p := filepath.Join(e.Layout.State, "transaction.json")
	if err := safePath(e.Layout.Home, p); err != nil {
		return err
	}
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var t transaction
	if err = json.Unmarshal(b, &t); err != nil {
		return err
	}
	if err = e.checkTransaction(&t); err != nil {
		return err
	}
	if t.Committed {
		for _, f := range t.Files {
			if d, err := digest(f.Target); err != nil || d != f.After {
				return errors.New("已提交事务的文件已改变；请保留现场并修复安装")
			}
		}
		for _, f := range t.Files {
			if err = removeMatching(f.Backup, f.Before); err != nil {
				return err
			}
			if err = removeMatching(f.Stage, f.After); err != nil {
				return err
			}
		}
	} else {
		for i := len(t.Files) - 1; i >= 0; i-- {
			f := t.Files[i]
			if _, er := os.Lstat(f.Backup); er == nil {
				if d, er := digest(f.Backup); er != nil || d != f.Before {
					return errors.New("回退备份已改变")
				}
				if err = removeMatching(f.Target, f.After); err != nil {
					return err
				}
				if err = os.Rename(f.Backup, f.Target); err != nil {
					return err
				}
			} else if !os.IsNotExist(er) {
				return er
			} else if f.Before == "" {
				if err = removeMatching(f.Target, f.After); err != nil {
					return err
				}
			} else if d, er := digest(f.Target); er != nil || d != f.Before {
				return fmt.Errorf("缺少可验证的原文件，未继续回退：%s", f.Target)
			}
			if err = removeMatching(f.Stage, f.After); err != nil {
				return err
			}
		}
	}
	return os.Remove(p)
}

// RecoveryPlan is read-only so an interrupted transaction is never repaired
// before the maintenance UI has shown exactly which paths it will touch.
func (e *Engine) RecoveryPlan() (*Plan, error) {
	p := filepath.Join(e.Layout.State, "transaction.json")
	if err := safePath(e.Layout.Home, p); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var t transaction
	if err = json.Unmarshal(b, &t); err != nil {
		return nil, err
	}
	if err = e.checkTransaction(&t); err != nil {
		return nil, err
	}
	plan := &Plan{Action: "recover", Notes: []string{"发现上次未完成的安装；先恢复已验证的事务，再继续所选操作。"}}
	for _, f := range t.Files {
		plan.Changes = append(plan.Changes, Change{"恢复/清理安装事务", f.Target, "仅处理与事务摘要一致的文件"})
	}
	return plan, nil
}
func (e *Engine) Recover() error {
	e.defaults()
	if err := e.idle(); err != nil {
		return err
	}
	release, err := e.acquire()
	if err != nil {
		return err
	}
	defer release()
	return e.recover()
}

func (e *Engine) Install(ctx context.Context, approved *Plan, out io.Writer) error {
	e.defaults()
	if approved == nil || approved.Action != "install" {
		return errors.New("安装需要已确认的计划")
	}
	if issues := platformSupported(e.GOOS, e.GOARCH); issues != "" {
		return failure(3, "%s", issues)
	}
	if err := e.idle(); err != nil {
		return err
	}
	fmt.Fprintln(out, "[1/4] 检查环境与构建")
	tmp, err := os.MkdirTemp("", "peerfold-build-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	suffix := ""
	if e.GOOS == "windows" {
		suffix = ".exe"
	}
	bin, manager := filepath.Join(tmp, "peerfold"+suffix), filepath.Join(tmp, "peerfold-manage"+suffix)
	if err = e.build(ctx, e.Source, bin, manager, out); err != nil {
		return err
	}
	fmt.Fprintln(out, "[2/4] 验证新程序")
	version, err := e.verify(ctx, bin)
	if err != nil {
		return err
	}
	if _, err = os.Stat(manager); err != nil {
		return err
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
	fresh, err := e.Plan("install", Options{})
	if err != nil {
		return err
	}
	if !sameManifest(approved.manifest, fresh.manifest) {
		return failure(6, "安装记录在确认后已改变，请重新运行")
	}
	if err = e.idle(); err != nil {
		return err
	}
	id, err := transactionID()
	if err != nil {
		return err
	}
	m := &Manifest{Schema: Schema, ID: id, GOOS: e.GOOS, GOARCH: e.GOARCH, Version: version, Build: buildDescription(bin)}
	var pathErr error
	if fresh.manifest != nil {
		m.ID = fresh.manifest.ID
		m.Path = fresh.manifest.Path
	}
	plannedPath := m.Path
	if plannedPath.Kind == "" || !plannedPath.Added {
		plannedPath, pathErr = e.system.PathRegistration(e.Layout, m.ID)
	}
	entry := filepath.Join(tmp, "cleanup"+filepath.Ext(e.Layout.Entry))
	if err = os.WriteFile(entry, []byte(installedEntry(e.GOOS)), 0o755); err != nil {
		return err
	}
	inputs := []struct{ src, dst string }{{bin, e.Layout.Bin}, {manager, e.Layout.Manager}, {entry, e.Layout.Entry}}
	t := transaction{Schema: Schema, ID: id}
	for _, input := range inputs {
		d, er := digest(input.src)
		if er != nil {
			return er
		}
		m.Files = append(m.Files, File{Path: input.dst, Digest: d})
	}
	manifestSource := filepath.Join(tmp, "install.json")
	if err = writeJSON(manifestSource, m); err != nil {
		return err
	}
	inputs = append(inputs, struct{ src, dst string }{manifestSource, e.Layout.Manifest})
	for _, input := range inputs {
		if err = safePath(e.Layout.Home, input.dst); err != nil {
			return err
		}
		if err = os.MkdirAll(filepath.Dir(input.dst), 0o755); err != nil {
			return err
		}
		d, er := digest(input.src)
		if er != nil {
			return er
		}
		before, er := digest(input.dst)
		if er != nil && !os.IsNotExist(er) {
			return er
		}
		mode := os.FileMode(0o755)
		if input.dst == e.Layout.Manifest {
			mode = 0o600
		}
		t.Files = append(t.Files, replacement{Target: input.dst, Stage: input.dst + ".peerfold-" + id + ".new", Backup: input.dst + ".peerfold-" + id + ".old", Before: before, After: d, Mode: mode})
	}
	journal := filepath.Join(e.Layout.State, "transaction.json")
	if err = writeJSON(journal, t); err != nil {
		return err
	}
	// Every following failure can be recovered from the persisted journal.
	committed := false
	defer func() {
		if !committed {
			if er := e.recover(); er != nil {
				fmt.Fprintln(out, "自动回退未完成：", er)
			}
		}
	}()
	for i, input := range inputs {
		if err = copyFile(input.src, t.Files[i].Stage, t.Files[i].Mode); err != nil {
			return err
		}
	}
	fmt.Fprintln(out, "[3/4] 安装程序")
	for _, f := range t.Files {
		if err = safePath(e.Layout.Home, f.Target); err != nil {
			return err
		}
		if f.Before != "" {
			if d, er := digest(f.Target); er != nil || d != f.Before {
				return errors.New("安装目标在替换前发生变化")
			}
			if err = os.Rename(f.Target, f.Backup); err != nil {
				return err
			}
		}
		if err = os.Rename(f.Stage, f.Target); err != nil {
			return err
		}
	}
	fmt.Fprintln(out, "[4/4] 验证安装")
	if _, err = e.verify(ctx, e.Layout.Bin); err != nil {
		return err
	}
	t.Committed = true
	if err = writeJSON(journal, t); err != nil {
		return err
	}
	committed = true
	if err = e.recover(); err != nil {
		return failure(4, "安装成功，事务备份待清理：%v", err)
	}
	if pathErr == nil {
		if err = e.validatePathEdit(plannedPath, m.ID); err == nil {
			err = e.system.ApplyPath(plannedPath, true)
		}
		pathErr = err
		if pathErr == nil {
			// Record only an edit that actually succeeded. If persisting this
			// record fails, leave the PATH entry in place rather than claiming it.
			m.Path = plannedPath
			pathErr = writeJSON(e.Layout.Manifest, m)
		}
	}
	fmt.Fprintf(out, "安装完成：%s\n程序：%s\n维护：%s\n设置和设备凭据已保留；未启动任何角色。\n", version, e.Layout.Bin, e.Layout.Entry)
	fmt.Fprintln(out, "启动服务端：peerfold server\n共享本机目录：peerfold client\n挂载共享目录：peerfold mount\nPATH 如有更新，请重新打开终端。")
	if pathErr != nil {
		return failure(4, "程序安装成功，PATH 未完成：%v；可使用完整程序路径", pathErr)
	}
	return nil
}

func sameManifest(a, b *Manifest) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
func platformSupported(goos, arch string) string {
	if goos == "darwin" {
		return "macOS 完整运行支持尚未完成；暂不安装"
	}
	if (goos == "windows" && arch == "amd64") || (goos == "linux" && (arch == "amd64" || arch == "arm64")) {
		return ""
	}
	return "不支持当前系统或 CPU"
}

func (e *Engine) idle() error {
	paths := []string{e.Layout.Bin}
	if e.Source != "" {
		p := filepath.Join(e.Source, "peerfold")
		if e.GOOS == "windows" {
			p += ".exe"
		}
		if peerfoldBinary(p) {
			paths = append(paths, p)
		}
	}
	active, err := e.system.Processes(paths)
	if err != nil {
		return err
	}
	if len(active) > 0 {
		return failure(6, "请先在原窗口正常停止以下实例后重试（不会强杀）：%v", active)
	}
	return nil
}

func installedEntry(platform string) string {
	if platform == "windows" {
		return `@echo off
setlocal DisableDelayedExpansion
chcp 65001 >nul
set "PEERFOLD_PAUSE=1"
if /i "%~dp0"=="%PEERFOLD_MAINTENANCE_DIR%\" goto detached
set "peerfold_attempts=0"
:temporary
set /a peerfold_attempts+=1 >nul
if %peerfold_attempts% gtr 10 exit /b 1
set "peerfold_temp=%TEMP%\peerfold-maintain-%RANDOM%-%RANDOM%"
mkdir "%peerfold_temp%" >nul 2>nul
if errorlevel 1 goto temporary
copy /b "%~dp0peerfold-manage.exe" "%peerfold_temp%\peerfold-manage.exe" >nul
if errorlevel 1 exit /b 1
copy /b "%~f0" "%peerfold_temp%\cleanup.bat" >nul
if errorlevel 1 exit /b 1
set "PEERFOLD_MAINTENANCE_DIR=%peerfold_temp%"
rem Transfer batch execution, without CALL, before deleting the original entry.
rem The copies are left for the operating system's temporary cleanup.
"%peerfold_temp%\cleanup.bat" %*
:detached
"%~dp0peerfold-manage.exe" maintain %*
exit /b %errorlevel%
`
	}
	return `#!/bin/sh
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd) || exit 1
exec "$script_dir/peerfold-manage" maintain "$@"
`
}
