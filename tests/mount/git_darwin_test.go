//go:build darwin

package mount

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/server"
	"github.com/ispengya/peerfold/internal/viewer"
	"golang.org/x/sys/unix"
)

// Real-driver acceptance, explicitly enabled to keep normal tests independent
// of system mounts. Artifacts remain in /private/tmp.
func TestDarwinNFS4GitHidden(t *testing.T) {
	requireNFS(t)
	base, err := os.MkdirTemp("/private/tmp", "peerfold-git-")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Git artifacts: %s", base)
	root, point := filepath.Join(base, "repo"), filepath.Join(base, "mount")
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	fileCount := 10000
	if value := os.Getenv("PEERFOLD_GIT_FILES"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 10000 {
			t.Fatal("PEERFOLD_GIT_FILES must be at least 10000")
		}
		fileCount = n
	}
	t.Logf("tracked fixture files=%d plus executable/identity probes", fileCount)
	for i := 0; i < fileCount; i++ {
		name := filepath.Join(root, fmt.Sprintf("d%03d", i/100), fmt.Sprintf("f%03d.txt", i))
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(fmt.Sprintf("file %d\n", i)), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "run.sh"), []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	tracePath := filepath.Join(base, "git-trace.log")
	git := func(dir string, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "LC_ALL=C", "GIT_TRACE2_PERF="+tracePath)
		started := time.Now()
		out, err := cmd.CombinedOutput()
		t.Logf("git %v in %s: %s", args, filepath.Base(dir), time.Since(started))
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	for _, entry := range []struct {
		name string
		gid  int
	}{{"gid-zero", 0}, {"gid-staff", 20}, {"gid-everyone", 12}} {
		path := filepath.Join(root, entry.name)
		if err := os.WriteFile(path, []byte("probe"), 0644); err != nil {
			t.Fatal(err)
		}
		if entry.gid != 0 {
			if err := os.Chown(path, -1, entry.gid); err != nil {
				t.Fatal(err)
			}
		}
	}
	git(root, "init", "-q")
	git(root, "add", ".")
	git(root, "-c", "user.name=Peerfold Test", "-c", "user.email=test@localhost", "commit", "-qm", "fixture")
	if out := git(root, "status", "--porcelain=v1"); out != "" {
		t.Fatal(out)
	}
	// Packed objects model a maintained repository and avoid kqueue opening
	// tens of thousands of loose .git objects in addition to the worktree.
	git(root, "gc", "--quiet")
	s := server.New("127.0.0.1:0")
	if s.Addr() == nil {
		t.Fatal("bind")
	}
	go s.Serve()
	defer s.Close()
	sh, err := client.NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := client.Dial(client.Options{Server: s.Addr().String(), Name: "owner", Shares: sh})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	watcher, err := owner.StartSync()
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close()
	stop := mountNFS(t, s.Addr().String(), point)
	defer stop()
	remote := filepath.Join(point, "owner", "S")
	var local, mounted syscall.Stat_t
	if err := syscall.Stat(filepath.Join(root, "d000/f000.txt"), &local); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Stat(filepath.Join(remote, "d000/f000.txt"), &mounted); err != nil {
		t.Fatal(err)
	}
	t.Logf("owner stat ino=%d ctime=%v uid/gid=%d/%d mode=%o; mount ino=%d ctime=%v uid/gid=%d/%d mode=%o", local.Ino, local.Ctimespec, local.Uid, local.Gid, local.Mode, mounted.Ino, mounted.Ctimespec, mounted.Uid, mounted.Gid, mounted.Mode)

	var fs syscall.Statfs_t
	if err := syscall.Statfs(point, &fs); err != nil {
		t.Fatal(err)
	}
	t.Logf("mount flags=%#x ignore_ownership=%t", fs.Flags, fs.Flags&unix.MNT_IGNORE_OWNERSHIP != 0)
	if fs.Flags&unix.MNT_NOATIME == 0 {
		t.Fatal("automatic atime updates enabled")
	}
	if fs.Flags&unix.MNT_IGNORE_OWNERSHIP != 0 {
		t.Fatal("ownership disabled")
	}
	metadataViewer, err := viewer.Dial(s.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	metadataMount := New(NewViewerCaller(metadataViewer), DefaultOptions())
	defer metadataMount.Close()
	for _, name := range []string{"gid-zero", "gid-staff", "gid-everyone"} {
		var ls, ms syscall.Stat_t
		if err := syscall.Stat(filepath.Join(root, name), &ls); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Stat(filepath.Join(remote, name), &ms); err != nil {
			t.Fatal(err)
		}
		if name == "gid-zero" && ls.Gid != 0 {
			t.Fatalf("expected gid 0 from /private/tmp, got %d", ls.Gid)
		}
		n, err := metadataViewer.Metadata("owner/S/" + name)
		if err != nil || n.Gid != ls.Gid || n.Ino != ls.Ino {
			t.Fatalf("owner metadata changed: %+v %v; owner %+v", n, err, ls)
		}
		var core Stat
		if c := metadataMount.Getattr("/owner/S/"+name, &core, 0); c != 0 {
			t.Fatal(c)
		}
		if core.Gid != ls.Gid || core.Ino != ls.Ino {
			t.Fatalf("replica identity differs from owner: %+v %+v", core, ls)
		}
		if ms.Ino != core.DriverIno || uint32(ms.Ino) != uint32(ls.Ino) {
			t.Fatalf("driver inode mismatch: owner=%d want=%d got=%d", ls.Ino, core.DriverIno, ms.Ino)
		}
		if fs.Flags&unix.MNT_IGNORE_OWNERSHIP == 0 && ms.Gid != ls.Gid {
			t.Fatalf("gid changed with ownership enabled: owner=%d mount=%d", ls.Gid, ms.Gid)
		}
		if _, err := os.ReadDir(remote); err != nil {
			t.Fatal(err)
		}
		var after syscall.Stat_t
		if err := syscall.Stat(filepath.Join(remote, name), &after); err != nil {
			t.Fatal(err)
		}
		if after.Ino != ms.Ino {
			t.Fatalf("directory enumeration changed identity: %d -> %d", ms.Ino, after.Ino)
		}
		t.Logf("identity %s: owner ino=%d gid=%d; mount ino=%d gid=%d", name, ls.Ino, ls.Gid, ms.Ino, ms.Gid)
	}

	if mounted.Mode&0100 != 0 {
		t.Fatal("ordinary file gained execute bit")
	}
	if uint32(mounted.Ino) != uint32(local.Ino) {
		t.Fatalf("inode low bits mismatch: owner=%d mount=%d", local.Ino, mounted.Ino)
	}
	if mounted.Ctimespec != local.Ctimespec || mounted.Uid != local.Uid {
		t.Fatal("owner ctime/uid changed across mount")
	}
	entries, err := os.ReadDir(remote)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.EqualFold(entry.Name(), ".git") {
			t.Fatal(".git in mounted listing")
		}
	}
	for _, name := range []string{".git", ".git/HEAD", ".GIT/index"} {
		if _, err := os.Lstat(filepath.Join(remote, name)); !os.IsNotExist(err) {
			t.Fatalf("%s should be absent: %v", name, err)
		}
	}
	if err := os.Mkdir(filepath.Join(remote, ".git"), 0755); err == nil {
		t.Fatal("mounted .git creation succeeded")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "status", "--porcelain=v1")
	cmd.Dir = remote
	cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "LC_ALL=C"}
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "not a git repository") {
		t.Fatalf("Git discovered a repository: %v %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(remote, "d000/f001.txt"), []byte("changed\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if out := git(root, "status", "--porcelain=v1"); out != " M d000/f001.txt\n" {
		t.Fatalf("owner must see only the worktree edit: %q", out)
	}
	git(root, "fsck", "--full", "--no-progress")
}
