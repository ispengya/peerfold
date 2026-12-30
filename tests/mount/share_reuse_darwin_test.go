package mount

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/server"
)

func TestDarwinNFS4ShareReuse(t *testing.T) {
	requireNFS(t)
	s := server.New("127.0.0.1:0")
	if s.Err() != nil {
		t.Fatal(s.Err())
	}
	go s.Serve()
	defer s.Close()
	addr := s.Addr().String()
	point := filepath.Join(t.TempDir(), "mount")
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	start := func(content string) (string, *client.Client) {
		dir := t.TempDir()
		must(os.WriteFile(filepath.Join(dir, "file"), []byte(content), 0600))
		must(os.WriteFile(filepath.Join(dir, "same"), []byte("base"), 0600))
		must(os.WriteFile(filepath.Join(dir, content), []byte("x"), 0600))
		sh, e := client.NewShares([]string{"repo=" + dir}, nil)
		must(e)
		c, e := client.Dial(client.Options{Server: addr, Name: "owner", Shares: sh})
		must(e)
		must(c.UploadTree())
		return dir, c
	}
	_, c := start("old")
	defer c.Close()
	stop := mountNFS(t, addr, point)
	defer stop()
	dir := filepath.Join(point, "owner", "repo")
	name := filepath.Join(dir, "file")
	r, e := os.Open(name)
	must(e)
	defer r.Close()
	buf := make([]byte, 3)
	_, e = r.ReadAt(buf, 0)
	must(e)
	if string(buf) != "old" {
		t.Fatal(string(buf))
	}
	w, err := os.OpenFile(filepath.Join(dir, "same"), os.O_RDWR, 0)
	must(err)
	must(c.Shutdown(3 * time.Second))
	wait := func(p string, exists bool) {
		until := time.Now().Add(6 * time.Second)
		for time.Now().Before(until) {
			_, err := os.Stat(filepath.Join(dir, p))
			if exists && err == nil || !exists && os.IsNotExist(err) {
				return
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Fatal("timeout", p, exists)
	}
	wait("old", false)
	next, c2 := start("new")
	defer c2.Close()
	wait("new", true)
	b, e := os.ReadFile(name)
	if e != nil || string(b) != "new" {
		t.Fatalf("fresh read %q: %v", b, e)
	}
	n, e := r.ReadAt(buf, 0)
	if string(buf[:n]) == "new" {
		t.Fatalf("old descriptor rebound: %q %v", buf[:n], e)
	}

	done := make(chan error, 1)
	go func() {
		_, err := w.WriteAt([]byte("EDIT"), 0)
		if err == nil {
			err = w.Sync()
		}
		if closeErr := w.Close(); err == nil {
			err = closeErr
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("stale write reported success")
		}
	case <-time.After(12 * time.Second):
		t.Fatal("stale writer did not return promptly")
	}
	if b, err := os.ReadFile(filepath.Join(next, "same")); err != nil || string(b) != "base" {
		t.Fatalf("stale write reached new root: %q %v", b, err)
	}
}
