package e2e

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
	"github.com/ispengya/peerfold/internal/viewer"
)

type commitCaller interface {
	mount.CloseableCaller
	Revision(string) (string, error)
	PutConditional(string, io.Reader, bool, string) error
	PutConditionalResult(string, io.Reader, bool, string, uint64) (proto.NodeJSON, error)
	Commit(string, io.Reader, proto.CommitID, string, *proto.PatchRange) (proto.NodeJSON, bool, error)
	ConfirmCommit(string, proto.CommitID) error
	Metadata(string) (node.Node, error)
	ReadStamped(string, int64, int) ([]byte, string, error)
	Snapshot() ([]node.Node, uint64, error)
}

// Drop the successful response at the adapter boundary. Both publication
// and the subsequent status query still use real server and owner sockets.
type loseReply struct {
	commitCaller
	after         func()
	afterMetadata func() error
	calls         int
	id            proto.CommitID
}

func (c *loseReply) Commit(p string, r io.Reader, id proto.CommitID, mode string, patch *proto.PatchRange) (proto.NodeJSON, bool, error) {
	c.calls++
	c.id = id
	ack, handled, err := c.commitCaller.Commit(p, r, id, mode, patch)
	if !handled || err != nil {
		return ack, handled, err
	}
	if c.after != nil {
		c.after()
	}
	return proto.NodeJSON{}, true, io.ErrUnexpectedEOF
}

func (c *loseReply) Metadata(path string) (node.Node, error) {
	n, err := c.commitCaller.Metadata(path)
	if err == nil && c.afterMetadata != nil {
		err = c.afterMetadata()
	}
	return n, err
}

func TestLostCommitReply(t *testing.T) {
	for _, scenario := range []string{"confirmed", "growth", "shrink", "owner changed", "changed during confirmation", "metadata failure"} {
		t.Run(scenario, func(t *testing.T) {
			_, addr := startServer(t)
			root := share(t, "S", map[string]string{"file": "original"})
			join(t, addr, "owner", "S="+root)
			v, err := viewer.Dial(addr)
			if err != nil {
				t.Fatal(err)
			}
			c := &loseReply{commitCaller: mount.NewPooledViewerCaller(v, 2).(commitCaller)}
			changeOwner := func() error { return os.WriteFile(filepath.Join(root, "file"), []byte("external"), 0600) }
			switch scenario {
			case "owner changed":
				c.after = func() {
					if err := changeOwner(); err != nil {
						t.Fatal(err)
					}
				}
			case "changed during confirmation":
				c.afterMetadata = changeOwner
			case "metadata failure":
				c.afterMetadata = func() error { return io.ErrUnexpectedEOF }
			}
			failed := c.after != nil || c.afterMetadata != nil
			opts := mount.DefaultOptions()
			opts.RecoveryDir = t.TempDir()
			m := mount.New(c, opts)
			defer m.Close()
			if err := m.SyncMetadata(); err != nil {
				t.Fatal(err)
			}
			const p = "/owner/S/file"
			fh, code := m.Open(p, mount.OReadWrite)
			if code != 0 {
				t.Fatal(code)
			}
			draft := "my draft"
			switch scenario {
			case "growth":
				draft = "original+draft"
			case "shrink":
				draft = "new"
				if code := m.Truncate(p, 0, fh); code != 0 {
					t.Fatal(code)
				}
			}
			if m.Write(p, []byte(draft), 0, fh) != len(draft) {
				t.Fatal("write")
			}
			syncCode := m.Fsync(p, false, fh)
			closeCode := m.Release(p, fh)
			if pending, err := filepath.Glob(filepath.Join(opts.RecoveryDir, "pending-*")); err != nil || len(pending) != 0 {
				t.Fatalf("pending=%v err=%v", pending, err)
			}
			if (syncCode != 0) != failed || (closeCode != 0) != failed || c.calls != 1 {
				t.Fatalf("sync=%d close=%d publications=%d", syncCode, closeCode, c.calls)
			}
			if failed {
				expected := "external"
				if scenario == "metadata failure" {
					expected = draft
				}
				checkDiskFile(t, root, "file", expected)
				if m.IOStats().ConfirmedAfterError != 0 {
					t.Fatal("counted failed confirmation")
				}

				copies, _ := filepath.Glob(filepath.Join(opts.RecoveryDir, "unsaved-*", "content"))
				if len(copies) != 1 {
					t.Fatal(copies)
				}
				checkDiskFile(t, filepath.Dir(copies[0]), "content", draft)
			} else {
				if m.IOStats().ConfirmedAfterError != 1 {
					t.Fatal(m.IOStats())
				}
				checkDiskFile(t, root, "file", draft)
				// No watch or OPEN probe to repair the replica before this read.
				var st mount.Stat
				if code := m.Getattr(p, &st, 0); code != 0 || st.Size != int64(len(draft)) {
					t.Errorf("stat after receipt: code=%d size=%d want=%d", code, st.Size, len(draft))
				}
				reader, code := m.Open(p, mount.OReadOnly)
				if code != 0 {
					t.Fatal(code)
				}
				buf := make([]byte, 32)
				if n := m.Read(p, buf, 0, reader); n != len(draft) || string(buf[:n]) != draft {
					t.Errorf("read after receipt: n=%d buf=%q", n, buf)
				}
				if code := m.Release(p, reader); code != 0 {
					t.Fatal(code)
				}
				bad := c.id
				bad.Durable = false
				if c.ConfirmCommit(p, bad) == nil {
					t.Fatal("mismatched receipt")
				}
				if _, _, err := c.commitCaller.Commit(p, bytes.NewReader([]byte(draft)), c.id, proto.WriteModePut, nil); err == nil {
					t.Fatal("duplicate accepted")
				}
			}
		})
	}
}

func TestConcurrentAttributeBatches(t *testing.T) {
	_, addr := startServer(t)
	files := map[string]string{}
	const count = 32
	for i := range count {
		files[fmt.Sprint(i)] = "abc"
	}
	root := share(t, "S", files)
	join(t, addr, "owner", "S="+root)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	pool := viewer.NewConnPool(v, 4)
	defer pool.Close()
	known := make([]node.Node, count)
	for i := range known {
		p := fmt.Sprintf("owner/S/%d", i)
		n, err := pool.Metadata(p)
		if err != nil {
			t.Fatal(err)
		}
		n.Path = "/" + p
		known[i] = n
	}
	if err := os.Remove(filepath.Join(root, "0")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "1"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	var ready sync.WaitGroup
	ready.Add(count)
	for i, n := range known {
		wg.Go(func() {
			ready.Done()
			<-start
			got, err := pool.OpenMetadata(n.Path[1:], n, false)
			if i == 0 {
				if err == nil {
					t.Error("deleted file cached")
				}
				return
			}
			want := int64(3)
			if i == 1 {
				want = 7
			}
			if err != nil || got.Node.Size != want || got.Node.Path != fmt.Sprintf("S/%d", i) {
				t.Errorf("%d: %+v %v", i, got.Node, err)
			}
		})
	}
	ready.Wait()
	close(start)
	wg.Wait()
	batches, items := pool.ProbeStats()
	if batches == 0 || items <= batches {
		t.Fatal("no merging", batches, items)
	}
	t.Logf("%d overlapping opens used %d requests (%d batches)", count, count-items+batches, batches)
}

func TestBulkConditionalEdits(t *testing.T) {
	for _, kind := range []string{"patch", "overwrite", "spool"} {
		t.Run(kind, func(t *testing.T) {
			count := 100
			if testing.Short() {
				count = 12
			}
			if n, err := strconv.Atoi(os.Getenv("PEERFOLD_BULK_FILES")); err == nil && n > 0 && n <= 10000 {
				count = n
			}
			_, addr := startServer(t)
			files := make(map[string]string, count)
			for i := range count {
				files[fmt.Sprint(i)] = fmt.Sprintf("%08d", i) + strings.Repeat("a", 4088)
			}
			root := share(t, "S", files)
			owner := join(t, addr, "owner", "S="+root)
			v, err := viewer.Dial(addr)
			if err != nil {
				t.Fatal(err)
			}
			opts := mount.DefaultOptions()
			opts.RecoveryDir = t.TempDir()
			if kind == "spool" {
				opts.WriteMemoryLimit = 1024
			}
			m := mount.New(mount.NewPooledViewerCaller(v, 8), opts)
			defer m.Close()
			if err := m.SyncMetadata(); err != nil {
				t.Fatal(err)
			}
			m.StartWatch()
			run := func(i int) error {
				name := fmt.Sprint(i)
				p := "/owner/S/" + name
				want := []byte(files[name])
				off := 100 + i%1000
				copy(want[off:], "EDIT")
				if kind == "overwrite" {
					reader, c := m.Open(p, mount.OReadOnly)
					if c != 0 {
						return fmt.Errorf("reader %d", c)
					}
					buf := make([]byte, 4096)
					if m.Read(p, buf, 0, reader) != len(buf) || string(buf) != files[name] || m.Release(p, reader) != 0 {
						return fmt.Errorf("bad read %s", name)
					}
				}
				fh, c := m.Open(p, mount.OReadWrite)
				if c != 0 {
					return fmt.Errorf("open %d", c)
				}
				body := want[off : off+4]
				if kind == "overwrite" {
					body = want
					off = 0
				}
				if m.Write(p, body, int64(off), fh) != len(body) {
					return fmt.Errorf("write %s", name)
				}
				if c = m.Fsync(p, false, fh); c != 0 {
					return fmt.Errorf("fsync %s: %d", name, c)
				}
				if c = m.Release(p, fh); c != 0 {
					return fmt.Errorf("close %d", c)
				}
				got, err := os.ReadFile(filepath.Join(root, name))
				if err != nil || !bytes.Equal(got, want) {
					return fmt.Errorf("disk mismatch %s %v", name, err)
				}
				return nil
			}
			var wg sync.WaitGroup
			times := make([]time.Duration, count)
			start := time.Now()
			for worker := range 8 {
				wg.Go(func() {
					for i := worker; i < count; i += 8 {
						before := time.Now()
						if err := run(i); err != nil {
							t.Error(err)
							return
						}
						times[i] = time.Since(before)
					}
				})
			}
			wg.Wait()
			elapsed := time.Since(start)
			slices.Sort(times)
			stats := m.IOStats()
			if stats.PatchBytesSaved != uint64(count)*4092 {
				t.Fatalf("delta bytes saved %d, want %d", stats.PatchBytesSaved, count*4092)
			}
			t.Logf("%s files=%d elapsed=%s p50=%s p95=%s payload=%d mergedSyncs=%d", kind, count, elapsed, times[count/2], times[count*95/100], count*4096-int(stats.PatchBytesSaved), owner.MergedDirectorySyncs())
		})
	}
}

func TestRejectInvalidDelta(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"f": "abcd"})
	join(t, addr, "owner", "S="+root)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	pool := viewer.NewConnPool(v, 2)
	defer pool.Close()
	for i, tc := range []struct {
		off, n            int64
		body, old, result string
	}{{-1, 1, "x", "abcd", "xbcd"}, {1, 2, "x", "abcd", "axyd"}, {1, 1, "xy", "abcd", "axcd"}, {1, 1, "x", "abcd", "azcd"}, {1, 1, "x", "abbd", "axcd"}, {3, 2, "xx", "abcd", "abcx"}} {
		id := proto.CommitID{Operation: fmt.Sprint(i), Expected: proto.ContentRevision([]byte(tc.old)), Result: proto.ContentRevision([]byte(tc.result)), Durable: true}
		if _, handled, err := pool.Commit("owner/S/f", strings.NewReader(tc.body), id, proto.WriteModePatch, &proto.PatchRange{Offset: tc.off, Length: tc.n}); err == nil || !handled {
			t.Fatalf("case %d: %v", i, err)
		}
		checkDiskFile(t, root, "f", "abcd")
	}
	if _, err := pool.Revision("owner/S/f"); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentMountRevalidation(t *testing.T) {
	_, addr := startServer(t)
	const count = 32
	files := map[string]string{}
	for i := range count {
		files[fmt.Sprint(i)] = "base"
	}
	root := share(t, "S", files)
	join(t, addr, "owner", "S="+root)
	m := editMount(t, addr)
	for i := range count {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprint(i)), []byte(fmt.Sprintf("%04d", i)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var ready, wg sync.WaitGroup
	ready.Add(count)
	start := make(chan struct{})
	for i := range count {
		wg.Go(func() {
			path := fmt.Sprintf("/owner/S/%d", i)
			ready.Done()
			<-start
			if c := m.RevalidateOpen(path); c != 0 {
				t.Errorf("probe %s: %d", path, c)
				return
			}
			fh, c := m.Open(path, mount.OReadOnly)
			if c != 0 {
				t.Errorf("open %s: %d", path, c)
				return
			}
			defer m.Release(path, fh)
			buf := make([]byte, 4)
			if n := m.Read(path, buf, 0, fh); n != 4 || string(buf) != fmt.Sprintf("%04d", i) {
				t.Errorf("%s read %q (%d)", path, buf, n)
			}
		})
	}
	ready.Wait()
	close(start)
	wg.Wait()
}
