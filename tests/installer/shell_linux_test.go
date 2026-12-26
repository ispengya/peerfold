//go:build linux

package installer

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestShellWrappersForwardArgumentsAndWorkWithoutGoForMaintenance(t *testing.T) {
	home := t.TempDir()
	checkout := filepath.Join(home, "源码 with spaces")
	source, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	write := func(path, value string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"setup.sh", "cleanup.sh", "scripts/manage.sh"} {
		b, err := os.ReadFile(filepath.Join(source, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(checkout, filepath.FromSlash(name)), string(b))
	}
	// A private PATH makes this test independent of any Go on the host.
	bin := filepath.Join(home, "commands")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"sh", "uname", "dirname", "mktemp", "cp", "chmod", "rm", "rmdir"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	fakeManager := "#!/bin/sh\nprintf '<%s>\\n' \"$@\"\nexit 6\n"
	fixture := filepath.Join(home, "manager-fixture")
	write(fixture, fakeManager)
	run := func(entry string, want int, args ...string) string {
		t.Helper()
		c := exec.Command("/bin/sh", append([]string{filepath.Join(checkout, entry)}, args...)...)
		c.Dir = home
		c.Env = append(os.Environ(), "HOME="+home, "PATH="+bin, "PEERFOLD_TEST_MANAGER="+fixture, "GOOS=invalid", "GOARCH=invalid")
		out, err := c.CombinedOutput()
		code := 0
		if err != nil {
			if e, ok := err.(*exec.ExitError); ok {
				code = e.ExitCode()
			} else {
				t.Fatal(err)
			}
		}
		if code != want {
			t.Fatalf("%s: exit %d, want %d\n%s", entry, code, want, out)
		}
		return string(out)
	}
	run("setup.sh", 3, "--no-pause")
	write(filepath.Join(bin, "go"), "#!/bin/sh\n[ -z \"$GOOS$GOARCH\" ] && [ \"$CGO_ENABLED\" = 0 ] || exit 99\n[ \"$1\" = build ] && [ \"$2\" = -o ] || exit 99\ncp \"$PEERFOLD_TEST_MANAGER\" \"$3\" && chmod +x \"$3\"\n")
	argument := "client:名字 with space ' $literal"
	out := run("setup.sh", 6, "--component", argument, "--no-pause")
	want := "<install>\n<--component>\n<" + argument + ">\n<--no-pause>\n<--source>\n<" + checkout + ">\n"
	if out != want {
		t.Fatalf("arguments changed:\n%s\nwant:\n%s", out, want)
	}
	if err := os.Remove(filepath.Join(bin, "go")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(home, ".local", "lib", "peerfold", "peerfold-manage"), fakeManager)
	out = run("cleanup.sh", 6, "uninstall", "--yes", "--no-pause")
	if !strings.HasPrefix(out, "<maintain>\n<uninstall>\n<--yes>\n<--no-pause>\n") {
		t.Fatal("maintenance arguments changed:", out)
	}
}
