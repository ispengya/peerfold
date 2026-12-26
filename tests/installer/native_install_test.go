//go:build windows

package installer

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// This exercises real Go builds and the installed cleanup.bat, but replaces
// registry/PATH integration while installing into a temporary user profile.
func TestRealWindowsInstallAndNoGoUninstall(t *testing.T) {
	if testing.Short() {
		t.Skip("builds real executables")
	}
	if !winfspAvailable() {
		t.Skip("real source installation requires the WinFsp runtime")
	}
	home := t.TempDir()
	l, err := UserLayout(home, filepath.Join(home, "App Data"), "", "windows")
	if err != nil {
		t.Fatal(err)
	}
	source, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{Layout: l, Source: source, GOOS: "windows", GOARCH: runtime.GOARCH, system: &fakeSystem{}}
	installFixture(t, e)
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "App Data"))
	// Launch the source wrappers from an unrelated working directory, with
	// spaces/Unicode in the checkout path and no Go in PATH.
	checkout := filepath.Join(home, "源码 with spaces")
	for _, name := range []string{"setup.bat", "cleanup.bat", "scripts/manage.bat"} {
		dst := filepath.Join(checkout, filepath.FromSlash(name))
		if err = os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			t.Fatal(err)
		}
		b, er := os.ReadFile(filepath.Join(source, filepath.FromSlash(name)))
		if er != nil {
			t.Fatal(er)
		}
		if err = os.WriteFile(dst, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runEntry := func(entry string, want int, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "cmd.exe", append([]string{"/d", "/c", entry}, args...)...)
		cmd.Env = append(os.Environ(), "PATH="+filepath.Join(os.Getenv("SystemRoot"), "System32"))
		cmd.Dir = home
		out, er := cmd.CombinedOutput()
		code := 0
		if er != nil {
			if exit, ok := er.(*exec.ExitError); ok {
				code = exit.ExitCode()
			} else {
				t.Fatal(er)
			}
		}
		if code != want {
			t.Fatalf("%s %v: exit %d, want %d\n%s", entry, args, code, want, out)
		}
		return string(out)
	}
	runEntry(filepath.Join(checkout, "setup.bat"), 3, "--no-pause")
	runEntry(filepath.Join(checkout, "cleanup.bat"), 0, "clean", "--dry-run", "--no-pause")
	runEntry(filepath.Join(checkout, "cleanup.bat"), 2, "reset", "--yes", "--no-pause")
	runEntry(l.Entry, 2, "reset", "--yes", "--no-pause")
	// No Go and no checkout in the cleanup process: only Windows system tools.
	cmd := exec.CommandContext(context.Background(), "cmd.exe", "/d", "/c", l.Entry, "uninstall", "--yes", "--no-pause")
	cmd.Env = append(os.Environ(), "PATH="+filepath.Join(os.Getenv("SystemRoot"), "System32"))
	cmd.Dir = home
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err = cmd.Run(); err != nil {
		t.Fatalf("installed cleanup: %v\n%s", err, output.String())
	}
	if strings.Contains(output.String(), "Go is required") {
		t.Fatal("uninstall required Go")
	}
	for _, p := range []string{l.Bin, l.Manager, l.Entry, l.Manifest} {
		if _, err = os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("uninstall left %s\n%s", p, output.String())
		}
	}
}

func TestWindowsJunctionAncestorIsRejected(t *testing.T) {
	home, outside := t.TempDir(), t.TempDir()
	link := filepath.Join(home, "redirect")
	cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, outside)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("junction unavailable: %v %s", err, b)
	}
	if err := safePath(home, filepath.Join(link, "program.exe")); err == nil {
		t.Fatal("accepted a junction ancestor")
	}
}

func TestUninstallFileFailureKeepsMaintenanceTools(t *testing.T) {
	e := preparedEngine(t)
	installFixture(t, e)
	f, err := os.Open(e.Layout.Bin)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p, err := e.Plan("uninstall", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Maintain(p, &bytes.Buffer{}); ExitCode(err) != 4 {
		t.Fatalf("want partial failure: %v", err)
	}
	for _, path := range []string{e.Layout.Manager, e.Layout.Entry, e.Layout.Manifest} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal("lost maintenance after partial failure:", err)
		}
	}
}

func TestWindowsSourceBootstrapFromOtherDirectory(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the management executable")
	}
	cache, err := exec.CommandContext(t.Context(), "go", "env", "GOCACHE", "GOMODCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	// Paths may contain spaces; go env writes exactly one path on each line.
	paths := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(cache), "\r\n", "\n")), "\n")
	if len(paths) != 2 {
		t.Fatalf("unexpected Go cache paths: %s", cache)
	}
	t.Setenv("GOCACHE", paths[0])
	t.Setenv("GOMODCACHE", paths[1])
	source, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "App Data"))
	t.Setenv("GOOS", "linux")
	t.Setenv("GOARCH", "arm64")
	cmd := exec.CommandContext(t.Context(), "cmd.exe", "/d", "/c", filepath.Join(source, "setup.bat"), "--dry-run", "--no-pause")
	cmd.Dir = home
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("source bootstrap: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), filepath.Join(home, "App Data", "Programs", "Peerfold", "peerfold.exe")) {
		t.Fatalf("wrong installation plan: %s", out)
	}
	if _, err = os.Stat(filepath.Join(home, "App Data", "Peerfold", "install.json")); !os.IsNotExist(err) {
		t.Fatal("dry run created installation record")
	}
}
