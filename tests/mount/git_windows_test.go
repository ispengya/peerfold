package mount

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Create the repository after mounting to exercise Windows watcher filtering.
func testWindowsGit(t *testing.T, owner, view string) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git for Windows is unavailable")
	}
	home := t.TempDir()
	var env []string
	for _, v := range os.Environ() {
		key, _, _ := strings.Cut(v, "=")
		if k := strings.ToUpper(key); !strings.HasPrefix(k, "GIT_") && k != "HOME" && k != "USERPROFILE" {
			env = append(env, v)
		}
	}
	env = append(env, "HOME="+home, "USERPROFILE="+home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=NUL", "GIT_TERMINAL_PROMPT=0")
	run := func(dir string, code int, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, "git", args...)
		c.Dir = dir
		c.Env = env
		out, err := c.CombinedOutput()
		if c.ProcessState == nil || c.ProcessState.ExitCode() != code {
			t.Fatalf("git %v: %v, %s", args, err, out)
		}
		return string(out)
	}
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(owner, 0700); err != nil {
		t.Fatal(err)
	}
	run(owner, 0, "init", "-q")
	p := filepath.Join(owner, "tracked")
	write(p, "before")
	run(owner, 0, "add", "tracked")
	run(owner, 0, "-c", "user.name=QA", "-c", "user.email=qa@example.invalid", "commit", "-qm", "base")
	index := filepath.Join(owner, ".git", "index")
	original := read(index)
	waitForFileContent(t, filepath.Join(view, "tracked"), "before")
	for _, name := range []string{".git", ".git/HEAD", ".GIT/index"} {
		if _, err := os.Stat(filepath.Join(view, name)); !os.IsNotExist(err) {
			t.Fatalf("%s should be absent: %v", name, err)
		}
	}
	run(view, 128, "status", "--porcelain")
	if err := os.Mkdir(filepath.Join(view, ".git"), 0755); err == nil {
		t.Fatal("mounted .git creation succeeded")
	}
	write(filepath.Join(view, "tracked"), "update")
	waitForFileContent(t, p, "update")
	if !bytes.Equal(original, read(index)) {
		t.Fatal("mounted edit changed owner index")
	}
	if out := run(owner, 0, "status", "--porcelain"); strings.TrimSpace(out) != "M tracked" {
		t.Fatalf("owner did not see edit: %q", out)
	}
	run(owner, 0, "fsck", "--full")
}
