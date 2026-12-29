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

// Run against the actual WinFsp namespace, with no safe.directory or
// inherited repository overrides. This also exercises read-only creation
// followed by writes, fsync, close and rename of a loose object.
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
	remoteIndex := filepath.Join(view, ".git", "index")
	waitForFileContent(t, remoteIndex, string(read(index)))
	if out := run(view, 0, "status", "--porcelain"); out != "" {
		t.Fatalf("dirty baseline: %s", out)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	write(p, "update")
	if err := os.Chtimes(p, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	waitForFileContent(t, filepath.Join(view, "tracked"), "update")
	if out := run(view, 0, "status", "--porcelain"); strings.TrimSpace(out) != "M tracked" {
		t.Fatalf("same-size change missed: %q", out)
	}
	original := read(index)
	lock := index + ".lock"
	write(lock, "reserved")
	waitForFileContent(t, remoteIndex+".lock", "reserved")
	run(view, 128, "add", "tracked")
	if string(read(lock)) != "reserved" || !bytes.Equal(original, read(index)) {
		t.Fatal("existing lock or index was overwritten")
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	waitForGone(t, remoteIndex+".lock")
	run(view, 0, "add", "tracked")
	if out := run(owner, 0, "show", ":tracked"); out != "update" {
		t.Fatalf("staged data: %q", out)
	}
	run(owner, 0, "fsck", "--full")
	run(view, 0, "fsck", "--full")
}
