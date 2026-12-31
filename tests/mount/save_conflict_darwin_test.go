package mount

import (
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/proto"
	"github.com/ispengya/peerfold/internal/server"
	"github.com/ispengya/peerfold/internal/viewer"
)

type lostReceiptCaller struct {
	*viewerCaller
	dropped atomic.Int32
}

func (c *lostReceiptCaller) Commit(path string, r io.Reader, id proto.CommitID, mode string, patch *proto.PatchRange) (proto.NodeJSON, bool, error) {
	ack, handled, err := c.viewerCaller.Commit(path, r, id, mode, patch)
	if handled && err == nil && c.dropped.CompareAndSwap(0, 1) {
		return proto.NodeJSON{}, true, io.ErrUnexpectedEOF
	}
	return ack, handled, err
}

func TestDarwinNFS4LostCommitReply(t *testing.T) {
	requireNFS(t)
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	root := t.TempDir()
	disk := filepath.Join(root, "file")
	must(os.WriteFile(disk, []byte("original"), 0600))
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
	must(owner.UploadTree())
	point := filepath.Join(t.TempDir(), "mount")
	v, e := viewer.DialMount(addr, "test", point)
	must(e)
	c := &lostReceiptCaller{viewerCaller: NewPooledViewerCaller(v, 4).(*viewerCaller)}
	defer c.Close()
	stop := mountWithCaller(t, point, c)
	defer stop()
	p := filepath.Join(point, "owner", "S", "file")
	f, e := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0600)
	must(e)
	// Bound the second WRITE. A stale NFS file ID can cause kernel retries
	// until the test mount is detached. The deferred stop unblocks the writer.
	result := make(chan error, 1)
	go func() {
		for _, part := range []string{"+draft", "!"} {
			if _, err := f.WriteString(part); err != nil {
				f.Close()
				result <- err
				return
			}
			if err := f.Sync(); err != nil {
				f.Close()
				result <- err
				return
			}
		}
		result <- f.Close()
	}()
	select {
	case err := <-result:
		must(err)
	case <-time.After(15 * time.Second):
		t.Fatal("second write after lost reply did not finish")
	}
	b, err := os.ReadFile(disk)
	must(err)
	st, err := os.Stat(p)
	must(err)
	seen, err := os.ReadFile(p)
	must(err)
	const want = "original+draft!"
	if c.dropped.Load() != 1 || string(b) != want || st.Size() != int64(len(want)) || string(seen) != want {
		t.Fatalf("dropped=%d disk=%q stat=%d read=%q", c.dropped.Load(), b, st.Size(), seen)
	}
}

func TestDarwinNFS4ClosedDraftConflict(t *testing.T) {
	requireNFS(t)
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	root := t.TempDir()
	names := []string{"readonly", "readwrite", "rwreplace", "roreplace", "parent/file"}
	for _, name := range names {
		p := filepath.Join(root, name)
		must(os.MkdirAll(filepath.Dir(p), 0700))
		must(os.WriteFile(p, []byte("original"), 0600))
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
			flags := os.O_RDONLY
			if name == "readwrite" || name == "rwreplace" {
				flags = os.O_RDWR
			}
			p := filepath.Join(remote, name)
			f, e := os.OpenFile(p, flags, 0600)
			must(e)
			b, e := io.ReadAll(f)
			must(e)
			must(f.Close())
			if string(b) != "original" {
				t.Fatal(string(b))
			}
			if name == "parent/file" {
				must(os.Rename(filepath.Join(remote, "parent"), filepath.Join(remote, "moved")))
				name = "moved/file"
				p = filepath.Join(remote, name)
			}
			target := filepath.Join(root, name)
			must(os.WriteFile(target, []byte("external"), 0600))
			if name == "rwreplace" || name == "roreplace" {
				must(os.WriteFile(p+".tmp", []byte("my draft"), 0600))
				e = os.Rename(p+".tmp", p)
			} else {
				e = os.WriteFile(p, []byte("my draft"), 0600)
			}
			got, err := os.ReadFile(target)
			must(err)
			if string(got) != "external" || e == nil {
				t.Errorf("stale save: err=%v owner=%q", e, got)
			}
		})
	}
}
