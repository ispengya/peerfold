package e2e

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/proto"
	"github.com/ispengya/peerfold/internal/viewer"
)

// Let the watch channel deliver a subsequent change before returning the
// successful publication (or the successful receipt check) to the VFS.
type delayedCommitReply struct {
	commitCaller
	after func()
	lost  bool
}

func (c *delayedCommitReply) Commit(p string, r io.Reader, id proto.CommitID, mode string, patch *proto.PatchRange) (proto.NodeJSON, bool, error) {
	ack, ok, err := c.commitCaller.Commit(p, r, id, mode, patch)
	if ok && err == nil {
		if c.lost {
			return proto.NodeJSON{}, true, io.ErrUnexpectedEOF
		}
		c.after()
	}
	return ack, ok, err
}

func (c *delayedCommitReply) ConfirmCommit(p string, id proto.CommitID) error {
	err := c.commitCaller.ConfirmCommit(p, id)
	if err == nil {
		c.after()
	}
	return err
}

func TestLateCommitReplyPreservesNewerEvent(t *testing.T) {
	for _, scenario := range []string{"success", "recovered", "delete", "delete-recovered"} {
		t.Run(scenario, func(t *testing.T) {
			_, addr := startServer(t)
			root := share(t, "S", map[string]string{"file": "original"})
			watchClient(t, join(t, addr, "owner", "S="+root))
			v, e := viewer.Dial(addr)
			if e != nil {
				t.Fatal(e)
			}
			c := &delayedCommitReply{commitCaller: mount.NewPooledViewerCaller(v, 4).(commitCaller), lost: scenario == "recovered" || scenario == "delete-recovered"}
			opts := mount.DefaultOptions()
			opts.RecoveryDir = t.TempDir()
			m := mount.New(c, opts)
			defer m.Close()
			if err := m.SyncMetadata(); err != nil {
				t.Fatal(err)
			}
			m.StartWatch()
			const p = "/owner/S/file"
			disk := filepath.Join(root, "file")
			fh, code := m.Open(p, mount.OReadWrite)
			if code != 0 {
				t.Fatal(code)
			}
			if n := m.Write(p, []byte("my draft"), 0, fh); n != 8 {
				t.Fatal(n)
			}
			stat := func() int64 {
				var st mount.Stat
				if x := m.Getattr(p, &st, 0); x != 0 {
					return int64(x)
				}
				return st.Size
			}
			want := int64(16)
			delivered := false
			c.after = func() {
				if scenario == "delete" || scenario == "delete-recovered" {
					want = -mount.ENOENT
					e = os.Remove(disk)
				} else {
					e = os.WriteFile(disk, []byte("owner now longer"), 0600)
				}
				if e != nil {
					t.Fatal(e)
				}
				waitFor(t, "next owner event", func() bool { return stat() == want })
				delivered = true
			}
			if code := m.Fsync(p, false, fh); code != 0 || !delivered {
				t.Fatalf("sync=%d event=%v", code, delivered)
			}
			if got := stat(); got != want {
				t.Errorf("after delayed reply: stat=%d want %d", got, want)
			}
			if code := m.Release(p, fh); code != 0 {
				t.Fatal(code)
			}
			if got := stat(); got != want {
				t.Errorf("after release: stat=%d want %d", got, want)
			}
			if want < 0 {
				if _, err := os.Stat(disk); !os.IsNotExist(err) {
					t.Fatalf("deleted file: %v", err)
				}
			} else {
				checkDiskFile(t, root, "file", "owner now longer")
				if writer, code := m.Open(p, mount.OReadWrite); code == 0 {
					m.Release(p, writer)
					t.Fatal("delayed confirmation allowed another stale save")
				}
				reader, code := m.Open(p, mount.OReadOnly)
				if code != 0 {
					t.Fatal(code)
				}
				buf := make([]byte, 32)
				if n := m.Read(p, buf, 0, reader); n != 16 || string(buf[:16]) != "owner now longer" {
					t.Fatalf("read after late reply: %d %q", n, buf)
				}
				if code := m.Release(p, reader); code != 0 {
					t.Fatal(code)
				}
			}
		})
	}
}
