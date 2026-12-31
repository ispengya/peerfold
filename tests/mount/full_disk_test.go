package mount

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/server"
	"github.com/ispengya/peerfold/internal/viewer"
)

// Supply a disposable volume with all space already reserved. The test
// writes only a small fixture, never fills an arbitrary host filesystem.
func TestFullDiskMount(t *testing.T) {
	volume := os.Getenv("PEERFOLD_TEST_SMALL_VOLUME")
	if volume == "" {
		t.Skip("requires a disposable volume with 32–64 KiB free")
	}
	for _, target := range []string{"recovery", "owner", "spool"} {
		t.Run(target, func(t *testing.T) {
			dir, err := os.MkdirTemp(volume, "peerfold-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(dir); err != nil {
					t.Error(err)
				}
			})
			root := filepath.Join(t.TempDir(), "S")
			opts := DefaultOptions()
			opts.RecoveryDir = t.TempDir()
			opts.SpoolDir = t.TempDir()
			opts.WriteMemoryLimit = 4096
			switch target {
			case "owner":
				root = filepath.Join(dir, "S")
			case "recovery":
				opts.RecoveryDir = dir
			case "spool":
				opts.SpoolDir = dir
			}
			if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			disk := filepath.Join(root, "file")
			if err := os.WriteFile(disk, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			s := server.New("127.0.0.1:0")
			if err := s.Err(); err != nil {
				t.Fatal(err)
			}
			go s.Serve()
			defer s.Close()
			addr := s.Addr().String()
			shares, err := client.NewShares([]string{"S=" + root}, nil)
			if err != nil {
				t.Fatal(err)
			}
			owner, err := client.Dial(client.Options{Server: addr, Name: "owner", Shares: shares})
			if err != nil {
				t.Fatal(err)
			}
			defer owner.Close()
			if err := owner.UploadTree(); err != nil {
				t.Fatal(err)
			}
			point := filepath.Join(t.TempDir(), "mount")
			v, err := viewer.DialMount(addr, "space", point)
			if err != nil {
				t.Fatal(err)
			}
			c := NewPooledViewerCaller(v, 2)
			defer c.Close()
			ready, done := make(chan struct{}), make(chan error, 1)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := Runner{Mount: point, Caller: c, Opts: opts, OnReady: func() { close(ready) }}
			go func() { done <- r.Run(ctx) }()
			select {
			case <-ready:
			case err := <-done:
				t.Fatalf("mount: %v", err)
			case <-time.After(30 * time.Second):
				t.Fatal("mount timeout")
			}
			stop := sync.OnceFunc(func() {
				cancel()
				select {
				case err := <-done:
					if err != nil {
						t.Error(err)
					}
				case <-time.After(20 * time.Second):
					t.Error("unmount timeout")
				}
			})
			defer stop()
			f, err := os.OpenFile(filepath.Join(point, "owner", "S", "file"), os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			draft := bytes.Repeat([]byte("D"), 256<<10)
			n, werr := f.Write(draft)
			serr, cerr := f.Sync(), f.Close()
			t.Logf("write=%d err=%v sync=%v close=%v", n, werr, serr, cerr)
			if werr == nil && serr == nil && cerr == nil {
				t.Error("save unexpectedly succeeded, check free space")
			}
			stop()
			if got, err := os.ReadFile(disk); err != nil || string(got) != "original" {
				t.Errorf("owner changed: %d bytes, err=%v", len(got), err)
			}
			if target == "owner" {
				copies, err := filepath.Glob(filepath.Join(opts.RecoveryDir, "unsaved-*", "content"))
				if err != nil || len(copies) != 1 {
					t.Fatalf("recovery copies %v err=%v", copies, err)
				}
				if got, err := os.ReadFile(copies[0]); err != nil || !bytes.Equal(got, draft) {
					t.Fatalf("recovered %d bytes: %v", len(got), err)
				}
			}
			if target == "recovery" {
				entries, err := os.ReadDir(dir)
				if err != nil || len(entries) > 0 {
					t.Errorf("partial recovery: %v %v", entries, err)
				}
			}
		})
	}
}
