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

// This exercises real Go builds and the management executable, but replaces
// registry/PATH integration while installing into a temporary user profile.
func TestRealWindowsInstallAndNoGoUninstall(t *testing.T) {
	if testing.Short() {
		t.Skip("builds real executables")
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
	// A temporary executable can remove the installed manager on Windows.
	temporaryManager := filepath.Join(t.TempDir(), "维护 tool with spaces.exe")
	if err = copyFile(l.Manager, temporaryManager, 0o700); err != nil {
		t.Fatal(err)
	}
	runEntry := func(entry string, want int, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), entry, args...)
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
	runEntry(temporaryManager, 0, "clean", "--dry-run")
	runEntry(temporaryManager, 2, "reset", "--yes")
	// No Go and no checkout in the cleanup process: just the manager.
	cmd := exec.CommandContext(context.Background(), temporaryManager, "uninstall", "--yes")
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
