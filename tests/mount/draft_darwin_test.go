package mount

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/server"
)

func TestDarwinNFS4DraftAfterOwnerChange(t *testing.T) {
	requireNFS(t)
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	root := t.TempDir()
	names := []string{"parent/file", "single", "reuse/file", "large", "empty"}
	initial := func(name string) []byte {
		switch name {
		case "large":
			return bytes.Repeat([]byte("o"), 3<<20)
		case "empty":
			return nil
		}
		return []byte("original")
	}
	for _, name := range names {
		p := filepath.Join(root, name)
		must(os.MkdirAll(filepath.Dir(p), 0700))
		must(os.WriteFile(p, initial(name), 0600))
	}
	s := server.New("127.0.0.1:0")
	must(s.Err())
	go s.Serve()
	defer s.Close()
	addr := s.Addr().String()
	sh, e := client.NewShares([]string{"S=" + root}, nil)
	must(e)
	owner, e := client.Dial(client.Options{Server: addr, Name: "owner", Shares: sh})
	must(e)
	defer owner.Close()
	syncer, e := owner.StartSync()
	must(e)
	defer syncer.Close()
	point := filepath.Join(t.TempDir(), "mount")
	stop := mountNFS(t, addr, point)
	defer stop()
	remote := filepath.Join(point, "owner", "S")
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			p := filepath.Join(remote, name)
			b, e := os.ReadFile(p)
			must(e)
			if !bytes.Equal(b, initial(name)) {
				t.Fatal(len(b))
			}
			outside := bytes.Repeat([]byte("x"), max(8, len(b)))
			switch name {
			case "parent/file":
				must(os.Rename(filepath.Join(root, "parent"), filepath.Join(root, "moved")))
				name = "moved/file"
			case "single":
				must(os.Rename(filepath.Join(root, "single"), filepath.Join(root, "newname")))
				name = "newname"
			case "reuse/file":
				must(os.Rename(filepath.Join(remote, "reuse"), filepath.Join(remote, "other")))
				must(os.MkdirAll(filepath.Join(root, "reuse"), 0700))
				must(os.WriteFile(filepath.Join(root, name), outside, 0600))
			}
			p = filepath.Join(remote, name)
			deadline := time.Now().Add(5 * time.Second)
			for {
				_, err := os.Stat(p)
				if err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal(err)
				}
				time.Sleep(50 * time.Millisecond)
			}
			target := filepath.Join(root, name)
			must(os.WriteFile(target, outside, 0600))
			// A fresh OPEN must check the observed draft even before a watch update.
			e = os.WriteFile(p, []byte("my draft"), 0600)
			got, err := os.ReadFile(target)
			must(err)

			if !bytes.Equal(got, outside) || e == nil {
				t.Fatalf("stale save: err=%v disk length=%d head=%q", e, len(got), got[:min(len(got), 8)])
			}
			// Reading the new version permits an intentional update.
			current, err := os.ReadFile(p)
			must(err)
			if !bytes.Equal(current, outside) {
				t.Fatal("stale reread")
			}
			must(os.WriteFile(p, []byte("merged"), 0600))
			got, err = os.ReadFile(target)
			must(err)
			if string(got) != "merged" {
				t.Fatalf("retry: %d bytes", len(got))
			}
		})
	}
}
