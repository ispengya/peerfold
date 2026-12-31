package e2e

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/viewer"
)

func editMount(t *testing.T, addr string) *mount.Mount {
	t.Helper()
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	opts := mount.DefaultOptions()
	opts.RecoveryDir = t.TempDir()
	m := mount.New(mount.NewPooledViewerCaller(v, 4), opts)
	t.Cleanup(func() { m.Close() })
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	return m
}

func checkDiskFile(t *testing.T, root, name, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(root, name))
	if err != nil || string(got) != want {
		t.Fatalf("%s: got %q, %v, want %q", name, got, err, want)
	}
}

func TestRenamePreservesUnsavedTarget(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"file": "original", "tmp": "tempedit"})
	join(t, addr, "owner", "S="+root)
	m := editMount(t, addr)
	const p = "/owner/S/file"
	fh, c := m.Open(p, mount.OReadWrite)
	if c != 0 {
		t.Fatal(c)
	}
	if n := m.Write(p, []byte("draftxxx"), 0, fh); n != 8 {
		t.Fatal(n)
	}
	if c := m.Rename("/owner/S/tmp", p); c >= 0 {
		t.Fatal("replaced a dirty target")
	}
	checkDiskFile(t, root, "file", "original")
	checkDiskFile(t, root, "tmp", "tempedit")
	buf := make([]byte, 8)
	if n := m.Read(p, buf, 0, fh); n != 8 || string(buf) != "draftxxx" {
		t.Fatalf("draft: %q (%d)", buf, n)
	}
	if c := m.Fsync(p, false, fh); c != 0 {
		t.Fatal(c)
	}
	if c := m.Release(p, fh); c != 0 {
		t.Fatal(c)
	}
	checkDiskFile(t, root, "file", "draftxxx")
}

func TestRenamePreservesNewUnannouncedTarget(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"tmp": "draft"})
	join(t, addr, "owner", "S="+root)
	m := editMount(t, addr)
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if c := m.Rename("/owner/S/tmp", "/owner/S/file"); c >= 0 {
		t.Fatal("replaced a newly created file absent from the snapshot")
	}
	checkDiskFile(t, root, "file", "new")
	checkDiskFile(t, root, "tmp", "draft")
}

func TestRenamePreservesChangeAfterCachedRead(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"file": "original", "tmp": "tempedit"})
	join(t, addr, "owner", "S="+root)
	m := editMount(t, addr)
	const p = "/owner/S/file"
	fh, c := m.Open(p, mount.OReadOnly)
	if c != 0 {
		t.Fatal(c)
	}
	buf := make([]byte, 8)
	if n := m.Read(p, buf, 0, fh); n != 8 || string(buf) != "original" {
		t.Fatalf("read: %q (%d)", buf, n)
	}
	if c := m.Release(p, fh); c != 0 {
		t.Fatal(c)
	}
	name := filepath.Join(root, "file")
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(name, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if c := m.Rename("/owner/S/tmp", p); c >= 0 {
		t.Fatal("replaced file changed after read")
	}
	checkDiskFile(t, root, "file", "external")
	checkDiskFile(t, root, "tmp", "tempedit")
}

func TestDisconnectPreservesUnsavedEditAndOwnerChange(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"file": "original"})
	join(t, addr, "owner", "S="+root)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	opts := mount.DefaultOptions()
	opts.RecoveryDir = t.TempDir()
	online := make(chan struct{}, 1)
	opts.OnConnectionState = func(phase string, err error) {
		if phase == "connected" {
			online <- struct{}{}
		}
	}
	m := mount.New(mount.NewPooledViewerCaller(v, 2), opts)
	defer m.Close()
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	m.StartWatch()
	const p = "/owner/S/file"
	fh, c := m.Open(p, mount.OReadWrite)
	if c != 0 {
		t.Fatal(c)
	}
	if n := m.Write(p, []byte("my draft"), 0, fh); n != 8 {
		t.Fatal(n)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	done := make(chan struct{})
	defer func() { cancel(); <-done }()
	go func() {
		defer close(done)
		_ = m.RunSession(ctx, func(ctx context.Context) (mount.Caller, error) {
			if err := os.WriteFile(filepath.Join(root, "file"), []byte("external"), 0600); err != nil {
				return nil, err
			}
			fresh, err := viewer.Dial(addr)
			if err != nil {
				return nil, err
			}
			return mount.NewPooledViewerCaller(fresh, 2), nil
		})
	}()
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-online:
	case <-ctx.Done():
		t.Fatal("reconnect timed out")
	}
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	if c := m.Release(p, fh); c >= 0 {
		t.Fatal("replayed draft after disconnect")
	}
	checkDiskFile(t, root, "file", "external")
	copies, err := filepath.Glob(filepath.Join(opts.RecoveryDir, "unsaved-*", "content"))
	if err != nil || len(copies) == 0 {
		t.Fatalf("recovery: %v %v", copies, err)
	}
	for _, copyPath := range copies {
		checkDiskFile(t, filepath.Dir(copyPath), "content", "my draft")
	}
	reader, c := m.Open(p, mount.OReadOnly)
	if c != 0 {
		t.Fatal(c)
	}
	defer m.Release(p, reader)
	buf := make([]byte, 8)
	if n := m.Read(p, buf, 0, reader); n != 8 || string(buf) != "external" {
		t.Fatalf("after reconnect: %q (%d)", buf, n)
	}
}

func TestRenamePreservesChangeAfterNotification(t *testing.T) {
	m, root, _ := sharedHandleFixture(t)
	const p = "/owner/S/file"
	const tmp = "/owner/S/draft"
	fh, c := m.Open(p, mount.OReadOnly)
	if c != 0 {
		t.Fatal(c)
	}
	buf := make([]byte, 8)
	if n := m.Read(p, buf, 0, fh); n != 8 || string(buf) != "original" {
		t.Fatalf("read: %q (%d)", buf, n)
	}
	if c := m.Release(p, fh); c != 0 {
		t.Fatal(c)
	}
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("other edit"), 0600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "owner change delivered", func() bool { var st mount.Stat; return m.Getattr(p, &st, 0) == 0 && st.Size == 10 })
	temp, c := m.Create(tmp, 0600, mount.OReadWrite)
	if c != 0 {
		t.Fatal(c)
	}
	if n := m.Write(tmp, []byte("my draft"), 0, temp); n != 8 {
		t.Fatal(n)
	}
	if c := m.Release(tmp, temp); c != 0 {
		t.Fatal(c)
	}
	if c := m.Rename(tmp, p); c >= 0 {
		t.Fatal("watch delivery authorized a stale replacement")
	}
	checkDiskFile(t, root, "file", "other edit")
	checkDiskFile(t, root, "draft", "my draft")
	// Reading the changed file establishes a new base for an explicit retry.
	fh, c = m.Open(p, mount.OReadOnly)
	if c != 0 {
		t.Fatal(c)
	}
	buf = make([]byte, 10)
	if n := m.Read(p, buf, 0, fh); n != 10 || string(buf) != "other edit" {
		t.Fatalf("reread: %q (%d)", buf, n)
	}
	if c := m.Release(p, fh); c != 0 {
		t.Fatal(c)
	}
	if c := m.Rename(tmp, p); c != 0 {
		t.Fatal(c)
	}
	checkDiskFile(t, root, "file", "my draft")
}

func TestRenamePreservesUnannouncedDeletion(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"file": "original", "tmp": "draft"})
	join(t, addr, "owner", "S="+root)
	m := editMount(t, addr)
	if err := os.Remove(filepath.Join(root, "file")); err != nil {
		t.Fatal(err)
	}
	if c := m.Rename("/owner/S/tmp", "/owner/S/file"); c >= 0 {
		t.Fatal("recreated a deleted target")
	}
	if _, err := os.Stat(filepath.Join(root, "file")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	checkDiskFile(t, root, "tmp", "draft")
}

func TestRenameChecksAcknowledgedSource(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"file": "original"})
	join(t, addr, "owner", "S="+root)
	m := editMount(t, addr)
	const tmp = "/owner/S/tmp"
	fh, c := m.Create(tmp, 0600, mount.OReadWrite)
	if c != 0 {
		t.Fatal(c)
	}
	if n := m.Write(tmp, []byte("my draft"), 0, fh); n != 8 {
		t.Fatal(n)
	}
	if c := m.Release(tmp, fh); c != 0 {
		t.Fatal(c)
	}
	checkDiskFile(t, root, "tmp", "my draft")
	if err := os.WriteFile(filepath.Join(root, "tmp"), []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	if c := m.Rename(tmp, "/owner/S/file"); c >= 0 {
		t.Fatal("published a different draft")
	}
	checkDiskFile(t, root, "file", "original")
	checkDiskFile(t, root, "tmp", "external")
}

func TestDirectSaveRequiresObservedVersion(t *testing.T) {
	for _, method := range []string{"open", "create", "truncate"} {
		t.Run(method, func(t *testing.T) {
			_, addr := startServer(t)
			root := share(t, "S", map[string]string{"file": "original"})
			join(t, addr, "owner", "S="+root)
			m := editMount(t, addr)
			const p = "/owner/S/file"
			fh, c := m.Open(p, mount.OReadOnly)
			if c != 0 {
				t.Fatal(c)
			}
			buf := make([]byte, 8)
			for _, off := range []int{0, 4} {
				if n := m.Read(p, buf[off:off+4], int64(off), fh); n != 4 {
					t.Fatal(n)
				}
			}
			if string(buf) != "original" || m.Release(p, fh) != 0 {
				t.Fatal("reading baseline")
			}
			if err := os.WriteFile(filepath.Join(root, "file"), []byte("external"), 0600); err != nil {
				t.Fatal(err)
			}
			switch method {
			case "open":
				fh, c = m.Open(p, mount.OReadWrite)
			case "create":
				fh, c = m.Create(p, 0600, mount.OReadWrite)
			case "truncate":
				c = m.Truncate(p, 0, 0)
			}
			if c >= 0 {
				t.Fatalf("%s accepted unseen version, fh=%d", method, fh)
			}
			checkDiskFile(t, root, "file", "external")
			if c := m.RevalidateOpen(p); c != 0 {
				t.Fatal(c)
			}
			fh, c = m.Open(p, mount.OReadOnly)
			if c != 0 {
				t.Fatal(c)
			}
			if m.Read(p, buf, 0, fh) != 8 || string(buf) != "external" || m.Release(p, fh) != 0 {
				t.Fatal("refresh failed", string(buf))
			}
			fh, c = m.Open(p, mount.OReadWrite)
			if c != 0 {
				t.Fatal(c)
			}
			if m.Write(p, []byte("merged!!"), 0, fh) != 8 || m.Release(p, fh) != 0 {
				t.Fatal("retry failed")
			}
			checkDiskFile(t, root, "file", "merged!!")
		})
	}
}

func TestClosedDraftAcrossReconnect(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"file": "original"})
	join(t, addr, "owner", "S="+root)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	opts := mount.DefaultOptions()
	opts.RecoveryDir = t.TempDir()
	connected := make(chan struct{}, 1)
	opts.OnConnectionState = func(phase string, err error) {
		if phase == "connected" {
			select {
			case connected <- struct{}{}:
			default:
			}
		}
	}
	m := mount.New(mount.NewPooledViewerCaller(v, 4), opts)
	defer m.Close()
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	m.StartWatch()
	const path = "/owner/S/file"
	read := func(want string) {
		if c := m.RevalidateOpen(path); c != 0 {
			t.Fatal(c)
		}
		fh, c := m.Open(path, mount.OReadOnly)
		if c != 0 {
			t.Fatal(c)
		}
		buf := make([]byte, 8)
		if n := m.Read(path, buf, 0, fh); n != len(want) || string(buf) != want || m.Release(path, fh) != 0 {
			t.Fatalf("read %q (%d)", buf, n)
		}
	}
	read("original")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	done := make(chan struct{})
	defer func() { cancel(); <-done }()
	go func() {
		defer close(done)
		_ = m.RunSession(ctx, func(context.Context) (mount.Caller, error) {
			if err := os.WriteFile(filepath.Join(root, "file"), []byte("external"), 0600); err != nil {
				return nil, err
			}
			fresh, err := viewer.Dial(addr)
			if err != nil {
				return nil, err
			}
			return mount.NewPooledViewerCaller(fresh, 4), nil
		})
	}()
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-connected:
	case <-ctx.Done():
		t.Fatal("reconnect timeout")
	}
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	if fh, c := m.Open(path, mount.OReadWrite); c >= 0 {
		m.Release(path, fh)
		t.Fatal("reconnect authorized an unseen version")
	}
	checkDiskFile(t, root, "file", "external")
	read("external")
	fh, c := m.Open(path, mount.OReadWrite)
	if c != 0 {
		t.Fatal(c)
	}
	if m.Write(path, []byte("merged!!"), 0, fh) != 8 || m.Release(path, fh) != 0 {
		t.Fatal("merged save failed")
	}
	checkDiskFile(t, root, "file", "merged!!")
}

// A closed descriptor can still be the source of an editor's next save.
// Revalidating attributes must not authorize a draft based on older bytes.
func TestClosedDraftSaveAfterRead(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		mode                  int
		moveParent, segmented bool
	}{
		{"read-write", mount.OReadWrite, false, false},
		{"read-write segmented", mount.OReadWrite, false, true},
		{"parent rename", mount.OReadOnly, true, false},
		{"read-write parent rename", mount.OReadWrite, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, addr := startServer(t)
			root := share(t, "S", map[string]string{"dir/sub/file": "original", "tmp": "my draft"})
			join(t, addr, "owner", "S="+root)
			m := editMount(t, addr)
			const prefix = "/owner/S/"
			name := "dir/sub/file"
			p := prefix + name
			fh, c := m.Open(p, tc.mode)
			if c != 0 {
				t.Fatal(c)
			}
			buf := make([]byte, 8)
			step := len(buf)
			if tc.segmented {
				step = 4
			}
			for off := 0; off < len(buf); off += step {
				if n := m.Read(p, buf[off:off+step], int64(off), fh); n != step {
					t.Fatal(n)
				}
			}
			if string(buf) != "original" || m.Release(p, fh) != 0 {
				t.Fatal("initial read", string(buf))
			}
			if tc.moveParent {
				if c := m.Rename(prefix+"dir", prefix+"moved"); c != 0 {
					t.Fatal("rename directory", c)
				}
				name = "moved/sub/file"
				p = prefix + name
			}
			checkDiskFile(t, root, name, "original")
			if err := os.WriteFile(filepath.Join(root, name), []byte("external"), 0600); err != nil {
				t.Fatal(err)
			}
			if c := m.RevalidateOpen(p); c != 0 {
				t.Fatal(c)
			}
			if fh, c := m.Open(p, mount.OReadWrite); c == 0 {
				m.Release(p, fh)
				t.Error("opened unseen version for writing")
			}
			if c := m.Rename(prefix+"tmp", p); c == 0 {
				t.Error("replaced unseen version")
			}
			checkDiskFile(t, root, name, "external")
			checkDiskFile(t, root, "tmp", "my draft")
			fh, c = m.Open(p, mount.OReadOnly)
			if c != 0 || m.Read(p, buf, 0, fh) != len(buf) || string(buf) != "external" || m.Release(p, fh) != 0 {
				t.Fatal("reread", c, string(buf))
			}
			if c := m.Rename(prefix+"tmp", p); c != 0 {
				t.Fatal("retry", c)
			}
			checkDiskFile(t, root, name, "my draft")
		})
	}
}

// A complete reread can authorize a new editor, but must not rebase an
// already-open writer on an external change.
func TestReadWriteRereadKeepsWriterPrecondition(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"file": "original"})
	join(t, addr, "owner", "S="+root)
	m := editMount(t, addr)
	const p = "/owner/S/file"
	fh, code := m.Open(p, mount.OReadWrite)
	if code != 0 {
		t.Fatal(code)
	}
	buf := make([]byte, 8)
	if m.Read(p, buf, 0, fh) != 8 || string(buf) != "original" {
		t.Fatal("initial read", string(buf))
	}
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	if m.RevalidateOpen(p) != 0 || m.Read(p, buf, 0, fh) != 8 || string(buf) != "external" {
		t.Fatal("reread", string(buf))
	}
	if n := m.Write(p, []byte("my draft"), 0, fh); n != 8 {
		t.Fatal(n)
	}
	if m.Release(p, fh) == 0 {
		t.Fatal("old writer overwrote external edit")
	}
	checkDiskFile(t, root, "file", "external")
	fresh, code := m.Open(p, mount.OReadWrite)
	if code != 0 || m.Release(p, fresh) != 0 {
		t.Fatal("fresh writer after reread", code)
	}
}

func TestMovedPathCreationChecksOwner(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"file": "original"})
	join(t, addr, "owner", "S="+root)
	m := editMount(t, addr)
	const p = "/owner/S/file"
	if code := m.Rename(p, "/owner/S/moved"); code != 0 {
		t.Fatal(code)
	}
	// No watcher. The replica still considers the source name vacant.
	disk := filepath.Join(root, "file")
	if err := os.WriteFile(disk, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, code := m.Create(p, 0600, mount.OReadWrite); code == 0 {
		t.Fatal("adopted unannounced replacement")
	}
	checkDiskFile(t, root, "file", "external")
	if err := os.Remove(disk); err != nil {
		t.Fatal(err)
	}
	fh, code := m.Create(p, 0600, mount.OReadWrite)
	if code != 0 {
		t.Fatalf("vacant name: %d", code)
	}
	if m.Write(p, []byte("fresh"), 0, fh) != 5 || m.Release(p, fh) != 0 {
		t.Fatal("new file")
	}
	checkDiskFile(t, root, "file", "fresh")
	checkDiskFile(t, root, "moved", "original")
}
