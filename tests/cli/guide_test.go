package main

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/identity"
)

func guideHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	if canonical, err := filepath.EvalSymlinks(home); err == nil {
		home = canonical
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	return home
}

func TestGuideJoinBothUsesOneCode(t *testing.T) {
	home := guideHome(t)
	code := identity.LoginCode{Fingerprint: strings.Repeat("a", 64), Secret: "guide-enrollment"}
	folder := filepath.Join(home, "my files")
	point := filepath.Join(home, "my drive")
	input := "2\n3\n127.0.0.1:7000\n" + code.String() + "\nlaptop\ndocs\n" + folder + "\n" + point + "\ny\n"
	var out bytes.Buffer
	u := console{bufio.NewReader(strings.NewReader(input)), &out}
	list, err := u.setup()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].kind != "client" || list[1].kind != "mount" {
		t.Fatalf("roles: %+v", list)
	}
	for _, r := range list {
		cfg, err := config.Load(r.path)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Token != code.Secret || cfg.TLSFingerprint != code.Fingerprint {
			t.Fatal("missing credentials")
		}
	}
	if list[0].cfg.AuthName == list[1].cfg.AuthName {
		t.Fatal("roles need independent principals")
	}
	if strings.Count(out.String(), "粘贴服务端显示的登录码") != 1 {
		t.Fatal(out.String())
	}
}

func TestGuideBackAndCancellationWriteNothing(t *testing.T) {
	home := guideHome(t)
	var out bytes.Buffer
	u := console{bufio.NewReader(strings.NewReader("1\n0\n0\n")), &out}
	if _, err := u.setup(); err != io.EOF {
		t.Fatalf("%v", err)
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 0 {
		t.Fatalf("setup wrote on cancel: %v %v", entries, err)
	}
	if strings.Count(out.String(), "第 1 步") != 2 {
		t.Fatal(out.String())
	}
}

func TestPauseRetainsLatestCredentialAndLoginSkipsPaused(t *testing.T) {
	guideHome(t)
	path, _ := config.ClientPath("laptop")
	cfg := config.Default()
	cfg.ClientName = "laptop"
	cfg.Token = "latest-issued-token"
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	r := role{kind: "client", path: path, cfg: config.Config{Token: "stale"}}
	if err := setPaused(r, true); err != nil {
		t.Fatal(err)
	}
	saved, err := config.Load(path)
	if err != nil || !saved.Paused || saved.Token != cfg.Token {
		t.Fatalf("%+v %v", saved, err)
	}
	var out bytes.Buffer
	if code := resumeRoles(&out, &out); code != 0 || out.Len() != 0 {
		t.Fatalf("paused role started: %s", &out)
	}
}

func TestSavedRolesSupportsOldDefaults(t *testing.T) {
	home := guideHome(t)
	path, _ := config.ClientPath("legacy")
	if err := config.Save(path, config.Config{}); err != nil {
		t.Fatal(err)
	}
	mountPath, _ := config.MountPath()
	if err := config.Save(mountPath, config.Config{}); err != nil {
		t.Fatal(err)
	}
	list, err := savedRoles()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].cfg.ClientName != "legacy" || list[1].cfg.MountPoint != filepath.Join(home, "Peerfold Drive") {
		t.Fatalf("%+v", list)
	}
	var out bytes.Buffer
	u := console{bufio.NewReader(strings.NewReader("0\n")), &out}
	if err := u.manage(list); err != io.EOF {
		t.Fatal(err)
	}
	for _, label := range []string{"维护与卸载", "恢复已启用的功能", "暂停或恢复指定功能"} {
		if !strings.Contains(out.String(), label) {
			t.Fatal(out.String())
		}
	}
}

func TestFreshSetupOffersMaintenance(t *testing.T) {
	guideHome(t)
	var out bytes.Buffer
	u := console{bufio.NewReader(strings.NewReader("0\n")), &out}
	if _, err := u.setup(); err != io.EOF {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "3. 维护与卸载") {
		t.Fatal(out.String())
	}
}

func TestGuideJoinBothWithConnectionInfo(t *testing.T) {
	home := guideHome(t)
	code := identity.LoginCode{Fingerprint: strings.Repeat("b", 64), Secret: "guide-enrollment"}
	input := "2\n3\n" + connectionInfo("192.168.1.20:7000", code) + "\nlaptop\ndocs\n" + filepath.Join(home, "files") + "\n" + filepath.Join(home, "drive") + "\ny\n"
	var out bytes.Buffer
	u := console{bufio.NewReader(strings.NewReader(input)), &out}
	roles, err := u.setup()
	if err != nil {
		t.Fatal(err)
	}
	if len(roles) != 2 {
		t.Fatalf("%+v", roles)
	}
	for _, r := range roles {
		if r.cfg.Server != "192.168.1.20:7000" || r.cfg.Token != code.Secret {
			t.Fatal("connection info was not applied")
		}
	}
	if strings.Contains(out.String(), "粘贴服务端显示的登录码") {
		t.Fatal("asked for a second paste")
	}
}

func TestCreateMenuExplainsServerIsIncluded(t *testing.T) {
	guideHome(t)
	var out bytes.Buffer
	u := console{bufio.NewReader(strings.NewReader("1\n0\n0\n")), &out}
	if _, err := u.setup(); err != io.EOF {
		t.Fatal(err)
	}
	for _, want := range []string{"以下选项均包含服务端", "已包含服务端，这台电脑还要做什么"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(out.String())
		}
	}
}

func TestMenuNumbersAndEnterStayStable(t *testing.T) {
	guideHome(t)
	originalRead := readPID
	t.Cleanup(func() { readPID = originalRead })
	for _, running := range []bool{false, true} {
		readPID = func(string) (int, bool, error) { return 123, running, nil }
		var out bytes.Buffer
		u := console{bufio.NewReader(strings.NewReader("\n")), &out}
		if err := u.manage([]role{{kind: "mount", cfg: config.Config{Paused: true}}}); err != io.EOF {
			t.Fatal(err)
		}
		for _, want := range []string{"1. 打开网络磁盘", "2. 恢复已启用的功能", "4. 暂停或恢复指定功能", "8. 维护与卸载", "直接回车关闭菜单"} {
			if !strings.Contains(out.String(), want) {
				t.Fatal(out.String())
			}
		}
	}
}

func TestRestoreEnabledSkipsPaused(t *testing.T) {
	guideHome(t)
	path, _ := config.ClientPath("paused")
	cfg := config.Config{ClientName: "paused", Paused: true, Token: "saved"}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	u := console{bufio.NewReader(strings.NewReader("2\n")), &out}
	if err := u.manage([]role{{kind: "client", path: path, cfg: cfg}}); err != nil {
		t.Fatal(err)
	}
	saved, err := config.Load(path)
	if err != nil || !saved.Paused || saved.Token != cfg.Token {
		t.Fatal("paused role changed")
	}
	if strings.Contains(out.String(), "准备恢复以下") {
		t.Fatal(out.String())
	}
}

func TestRestorePausedRequiresExplicitConfirmation(t *testing.T) {
	guideHome(t)
	path, _ := config.ClientPath("paused")
	cfg := config.Config{ClientName: "paused", Paused: true}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	u := console{bufio.NewReader(strings.NewReader("4\n1\n\n")), &out}
	if err := u.manage([]role{{kind: "client", path: path, cfg: cfg}}); err != nil {
		t.Fatal(err)
	}
	saved, err := config.Load(path)
	if err != nil || !saved.Paused {
		t.Fatal("Enter resumed a paused role")
	}
	if !strings.Contains(out.String(), "恢复这个已暂停的功能吗？") {
		t.Fatal(out.String())
	}
}
