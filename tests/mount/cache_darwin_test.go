//go:build darwin

package mount

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/server"
)

// Exercise OS caches, not only the VFS replica. Keep the fixture large enough
// to exceed the bounded table used for best-effort reconnect notifications.
func TestDarwinNFS4Cache(t *testing.T) {
	requireNFS(t)
	base, err := os.MkdirTemp("/private/tmp", "peerfold-cache-")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("cache artifacts: %s", base)
	root, point := filepath.Join(base, "share"), filepath.Join(base, "mount")
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	write := func(t *testing.T, name, value string) {
		t.Helper()
		must(t, os.WriteFile(filepath.Join(root, name), []byte(value), 0644))
	}
	must(t, os.MkdirAll(filepath.Join(root, "files"), 0755))
	for i := 0; i < 10000; i++ {
		write(t, fmt.Sprintf("files/f%05d", i), "original")
	}
	must(t, os.Mkdir(filepath.Join(root, "dir"), 0755))
	write(t, "dir/child", "child")
	s := server.New("127.0.0.1:0")
	if s.Addr() == nil {
		t.Fatal("server bind")
	}
	go s.Serve()
	defer s.Close()
	sh, err := client.NewShares([]string{"S=" + root}, nil)
	must(t, err)
	owner, err := client.Dial(client.Options{Server: s.Addr().String(), Name: "owner", Shares: sh})
	must(t, err)
	defer owner.Close()
	watcher, err := owner.StartSync()
	must(t, err)
	defer watcher.Close()
	stop := mountNFS(t, s.Addr().String(), point)
	defer stop()
	remote := filepath.Join(point, "owner", "S")
	started := time.Now()
	for i := 0; i < 10000; i++ {
		_, err := os.Stat(filepath.Join(remote, fmt.Sprintf("files/f%05d", i)))
		must(t, err)
	}
	t.Logf("warm 10000 file attributes: %s", time.Since(started))
	eventually := func(t *testing.T, label string, check func() bool) {
		t.Helper()
		start := time.Now()
		for {
			if check() {
				t.Logf("%s visible after %s", label, time.Since(start))
				return
			}
			if time.Since(start) > 2*time.Second {
				t.Errorf("%s: remote change still hidden after 2s", label)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	t.Run("same-size-preserved-mtime", func(t *testing.T) {
		p := filepath.Join(remote, "files/f00000")
		before, err := os.Stat(p)
		must(t, err)
		fd, err := os.Open(p)
		must(t, err)
		defer fd.Close()
		buf := make([]byte, 8)
		_, err = fd.ReadAt(buf, 0)
		must(t, err)
		if string(buf) != "original" {
			t.Fatal(string(buf))
		}
		write(t, "files/f00000", "replaced")
		must(t, os.Chtimes(filepath.Join(root, "files/f00000"), before.ModTime(), before.ModTime()))
		want, err := os.Stat(filepath.Join(root, "files/f00000"))
		must(t, err)
		eventually(t, "ctime", func() bool {
			got, err := os.Stat(p)
			if err != nil {
				return false
			}
			return got.Sys().(*syscall.Stat_t).Ctimespec == want.Sys().(*syscall.Stat_t).Ctimespec
		})
		eventually(t, "new-open content", func() bool { data, err := os.ReadFile(p); return err == nil && string(data) == "replaced" })
		eventually(t, "existing-descriptor content", func() bool { _, err := fd.ReadAt(buf, 0); return err == nil && string(buf) == "replaced" })
	})
	t.Run("read-without-stat-or-reopen", func(t *testing.T) {
		const name = "files/f00004"
		local := filepath.Join(root, name)
		before, err := os.Stat(local)
		must(t, err)
		fd, err := os.Open(filepath.Join(remote, name))
		must(t, err)
		defer fd.Close()
		buf := make([]byte, 8)
		_, err = fd.ReadAt(buf, 0)
		must(t, err)
		if string(buf) != "original" {
			t.Fatal(string(buf))
		}
		write(t, name, "changed!")
		must(t, os.Chtimes(local, before.ModTime(), before.ModTime()))
		eventually(t, "pread only", func() bool { _, err := fd.ReadAt(buf, 0); return err == nil && string(buf) == "changed!" })
	})
	t.Run("grow-shrink-open-descriptor", func(t *testing.T) {
		p := filepath.Join(remote, "files/f00001")
		fd, err := os.Open(p)
		must(t, err)
		defer fd.Close()
		buf := make([]byte, 8)
		_, err = fd.ReadAt(buf, 0)
		must(t, err)
		for _, value := range []string{"a much longer replacement", "x"} {
			write(t, "files/f00001", value)
			eventually(t, "size", func() bool { st, err := os.Stat(p); return err == nil && st.Size() == int64(len(value)) })
			eventually(t, "existing-descriptor content", func() bool { data := make([]byte, 64); n, _ := fd.ReadAt(data, 0); return string(data[:n]) == value })
		}
	})
	t.Run("create-after-negative-lookup", func(t *testing.T) {
		p := filepath.Join(remote, "new")
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal(err)
		}
		write(t, "new", "created")
		eventually(t, "create after ENOENT", func() bool { data, err := os.ReadFile(p); return err == nil && string(data) == "created" })
	})
	t.Run("unlink-recreate", func(t *testing.T) {
		p := filepath.Join(remote, "files/f00002")
		before, err := os.Stat(p)
		must(t, err)
		_, err = os.ReadFile(p)
		must(t, err)
		// Keep the old inode allocated, so the identity assertion cannot fail
		// because the owner filesystem legitimately reuses an inode number.
		old, err := os.Open(filepath.Join(root, "files/f00002"))
		must(t, err)
		defer old.Close()
		must(t, os.Remove(filepath.Join(root, "files/f00002")))
		eventually(t, "unlink", func() bool { _, err := os.Stat(p); return os.IsNotExist(err) })
		write(t, "files/f00002", "new-node")
		eventually(t, "recreate identity and content", func() bool {
			st, err := os.Stat(p)
			if err != nil || st.Sys().(*syscall.Stat_t).Ino == before.Sys().(*syscall.Stat_t).Ino {
				return false
			}
			data, err := os.ReadFile(p)
			return err == nil && string(data) == "new-node"
		})
	})
	t.Run("rename-directory-and-listing", func(t *testing.T) {
		_, err := os.ReadDir(remote)
		must(t, err)
		_, err = os.ReadFile(filepath.Join(remote, "dir/child"))
		must(t, err)
		must(t, os.Rename(filepath.Join(root, "dir"), filepath.Join(root, "moved")))
		eventually(t, "renamed subtree and listing", func() bool {
			_, err := os.Stat(filepath.Join(remote, "dir"))
			if !os.IsNotExist(err) {
				return false
			}
			data, err := os.ReadFile(filepath.Join(remote, "moved/child"))
			if err != nil || !bytes.Equal(data, []byte("child")) {
				return false
			}
			entries, err := os.ReadDir(remote)
			if err != nil {
				return false
			}
			found := false
			for _, e := range entries {
				if e.Name() == "dir" {
					return false
				}
				if e.Name() == "moved" {
					found = true
				}
			}
			return found
		})
	})
	t.Run("case-only-rename", func(t *testing.T) {
		write(t, "Mixed.txt", "body")
		eventually(t, "initial name", func() bool { _, err := os.Stat(filepath.Join(remote, "Mixed.txt")); return err == nil })
		must(t, os.Rename(filepath.Join(root, "Mixed.txt"), filepath.Join(root, "MIXED.txt")))
		eventually(t, "exact spelling", func() bool {
			entries, err := os.ReadDir(remote)
			if err != nil {
				return false
			}
			var found bool
			for _, entry := range entries {
				switch entry.Name() {
				case "Mixed.txt":
					return false
				case "MIXED.txt":
					found = true
				}
			}
			return found
		})
	})
	t.Run("open-across-owner-rename", func(t *testing.T) {
		src, dst := "files/f00004", "files/renamed.txt"
		fd, err := os.Open(filepath.Join(remote, src))
		must(t, err)
		defer fd.Close()
		must(t, os.Rename(filepath.Join(root, src), filepath.Join(root, dst)))
		write(t, dst, "after-move")
		eventually(t, "new name", func() bool {
			b, err := os.ReadFile(filepath.Join(remote, dst))
			return err == nil && string(b) == "after-move"
		})
		buf := make([]byte, 10)
		n, err := fd.ReadAt(buf, 0)
		if err != nil || string(buf[:n]) != "after-move" {
			t.Fatalf("read after rename: %q %v", buf[:n], err)
		}
		write(t, src, "different")
		eventually(t, "old name reused", func() bool {
			b, err := os.ReadFile(filepath.Join(remote, src))
			return err == nil && string(b) == "different"
		})
		n, err = fd.ReadAt(buf, 0)
		if err != nil || string(buf[:n]) != "after-move" {
			t.Fatalf("read after reuse: %q %v", buf[:n], err)
		}
	})
	t.Run("explicit-times", func(t *testing.T) {
		at, mt := time.Unix(123456780, 0), time.Unix(123456789, 0)
		must(t, os.Chtimes(filepath.Join(remote, "files/f00004"), at, mt))
		var stat syscall.Stat_t
		must(t, syscall.Stat(filepath.Join(root, "files/f00004"), &stat))
		if stat.Atimespec.Sec != at.Unix() || stat.Mtimespec.Sec != mt.Unix() {
			t.Fatalf("atime=%v mtime=%v", stat.Atimespec, stat.Mtimespec)
		}
	})
	t.Run("chtimes", func(t *testing.T) {
		p := filepath.Join(remote, "files/f00003")
		_, err := os.Stat(p)
		must(t, err)
		tm := time.Unix(123456789, 0)
		must(t, os.Chtimes(filepath.Join(root, "files/f00003"), tm, tm))
		eventually(t, "mtime", func() bool { st, err := os.Stat(p); return err == nil && st.ModTime().Equal(tm) })
	})
}
