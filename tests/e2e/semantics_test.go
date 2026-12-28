package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/proto"
	"github.com/ispengya/peerfold/internal/viewer"
)

func TestConditionalWriteAndTimestampAcrossRealConnections(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"f": "original"})
	join(t, addr, "owner", "S="+root)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	revision, err := v.Revision("owner/S/f")
	if err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(filepath.Join(root, "f"))
	if err := os.WriteFile(filepath.Join(root, "f"), []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(root, "f"), info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := v.PutConditional("owner/S/f", strings.NewReader("mount edit"), false, revision); err == nil || !strings.Contains(err.Error(), "econflict:") {
		t.Fatalf("conflict lost: %v", err)
	}
	data, err := v.Read("owner/S/f", 0, -1)
	if err != nil || string(data) != "external" {
		t.Fatalf("owner overwritten or connection desynced: %q %v", data, err)
	}
	revision, err = v.Revision("owner/S/f")
	if err != nil {
		t.Fatal(err)
	}
	if err := v.PutConditional("owner/S/f", strings.NewReader("accepted"), true, revision); err != nil {
		t.Fatal(err)
	}
	absent, err := v.Revision("owner/S/new")
	if err != nil || absent != "" {
		t.Fatalf("absent: %q %v", absent, err)
	}
	if err := v.PutConditional("owner/S/new", strings.NewReader("first"), false, absent); err != nil {
		t.Fatal(err)
	}
	if err := v.PutConditional("owner/S/new", strings.NewReader("second"), false, absent); err == nil {
		t.Fatal("conditional create overwrote existing name")
	}
	if err := v.Chtimes("owner/S/f", proto.FileTime{Mode: "omit"}, proto.FileTime{Sec: 123456789}); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(filepath.Join(root, "f"))
	if err != nil || info.ModTime().Unix() != 123456789 {
		t.Fatalf("timestamp not applied: %v %v", info, err)
	}
}

func TestMountConflictPreservesRecoveryCopy(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"f": "original"})
	join(t, addr, "owner", "S="+root)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	caller := mount.NewPooledViewerCaller(v, 2)
	defer caller.Close()
	opts := mount.DefaultOptions()
	opts.RecoveryDir = t.TempDir()
	m := mount.New(caller, opts)
	fh, code := m.Open("/owner/S/f", mount.OReadWrite)
	if code != 0 {
		t.Fatal(code)
	}
	if n := m.Write("/owner/S/f", []byte("mount edit"), 0, fh); n != 10 {
		t.Fatal(n)
	}
	if err := os.WriteFile(filepath.Join(root, "f"), []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	if c := m.Release("/owner/S/f", fh); c >= 0 {
		t.Fatal("conflicting close succeeded")
	}
	dirs, err := os.ReadDir(opts.RecoveryDir)
	if err != nil || len(dirs) != 1 {
		t.Fatalf("missing recovery: %v %v", dirs, err)
	}
	data, err := os.ReadFile(filepath.Join(opts.RecoveryDir, dirs[0].Name(), "content"))
	if err != nil || string(data) != "mount edit" {
		t.Fatalf("bad recovery %q %v", data, err)
	}
	data, _ = os.ReadFile(filepath.Join(root, "f"))
	if string(data) != "external" {
		t.Fatal("external change overwritten")
	}
}

func TestMountTimestampSurvivesLaterFsync(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{})
	join(t, addr, "owner", "S="+root)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	caller := mount.NewPooledViewerCaller(v, 2)
	defer caller.Close()
	m := mount.New(caller, mount.DefaultOptions())
	fh, code := m.Create("/owner/S/new", 0600, mount.OReadWrite)
	if code != 0 {
		t.Fatal(code)
	}
	if n := m.Write("/owner/S/new", []byte("data"), 0, fh); n != 4 {
		t.Fatal(n)
	}
	if c := m.Chtimes("/owner/S/new", proto.FileTime{Mode: "omit"}, proto.FileTime{Sec: 123456789}, fh); c != 0 {
		t.Fatal(c)
	}
	if c := m.Fsync("/owner/S/new", false, fh); c != 0 {
		t.Fatal(c)
	}
	info, err := os.Stat(filepath.Join(root, "new"))
	if err != nil || !info.ModTime().Equal(time.Unix(123456789, 0)) {
		t.Fatalf("timestamp lost: %v %v", info, err)
	}
}

func TestEditorRenameCannotOverwriteChangedOpenTarget(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"f": "original"})
	join(t, addr, "owner", "S="+root)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	caller := mount.NewPooledViewerCaller(v, 2)
	defer caller.Close()
	opts := mount.DefaultOptions()
	opts.RecoveryDir = t.TempDir()
	m := mount.New(caller, opts)
	target, code := m.Open("/owner/S/f", mount.OReadWrite)
	if code != 0 {
		t.Fatal(code)
	}
	temporary, code := m.Create("/owner/S/tmp", 0600, mount.OReadWrite)
	if code != 0 {
		t.Fatal(code)
	}
	if n := m.Write("/owner/S/tmp", []byte("mount edit"), 0, temporary); n != 10 {
		t.Fatal(n)
	}
	if err := os.WriteFile(filepath.Join(root, "f"), []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	if c := m.Rename("/owner/S/tmp", "/owner/S/f"); c >= 0 {
		t.Fatal("rename overwrote changed target")
	}
	newer, c := m.Open("/owner/S/f", mount.OReadWrite)
	if c != 0 {
		t.Fatal(c)
	}
	defer m.Release("/owner/S/f", newer)
	if c := m.Rename("/owner/S/tmp", "/owner/S/f"); c >= 0 {
		t.Fatal("a newer open masked the stale editor revision")
	}
	data, _ := os.ReadFile(filepath.Join(root, "f"))
	if string(data) != "external" {
		t.Fatal(string(data))
	}
	data, _ = os.ReadFile(filepath.Join(root, "tmp"))
	if string(data) != "mount edit" {
		t.Fatal("temporary edit lost")
	}
	if c := m.Release("/owner/S/f", target); c != 0 {
		t.Fatal(c)
	}
	if c := m.Rename("/owner/S/tmp", "/owner/S/f"); c != 0 {
		t.Fatalf("explicit later rename failed: %d", c)
	}
	if c := m.Write("/owner/S/f", []byte("next edit!"), 0, temporary); c != 10 {
		t.Fatal(c)
	}
	if c := m.Fsync("/owner/S/f", false, temporary); c != 0 {
		t.Fatal(c)
	}
}

func TestWritableOpenUsesOwnerSizeInsteadOfStaleEmptyIndex(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"f": ""})
	join(t, addr, "owner", "S="+root)
	if err := os.WriteFile(filepath.Join(root, "f"), []byte("abcdefgh"), 0600); err != nil {
		t.Fatal(err)
	}
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	caller := mount.NewPooledViewerCaller(v, 2)
	defer caller.Close()
	m := mount.New(caller, mount.DefaultOptions())
	fh, code := m.Open("/owner/S/f", mount.OReadWrite)
	if code != 0 {
		t.Fatal(code)
	}
	if c := m.Write("/owner/S/f", []byte("X"), 0, fh); c != 1 {
		t.Fatal(c)
	}
	if c := m.Flush("/owner/S/f", fh); c != 0 {
		t.Fatal(c)
	}
	data, _ := os.ReadFile(filepath.Join(root, "f"))
	if string(data) != "Xbcdefgh" {
		t.Fatalf("stale size truncated file: %q", data)
	}
}

func TestConcurrentMountSavePreservesBothVersions(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"f": "original"})
	join(t, addr, "owner", "S="+root)
	const path = "/owner/S/f"
	edits := [2]string{"edit-one!", "edit-two!"}
	var mounts [2]*mount.Mount
	var recovery [2]string
	var handles [2]uint64
	for i, edit := range edits {
		v, err := viewer.Dial(addr)
		if err != nil {
			t.Fatal(err)
		}
		opts := mount.DefaultOptions()
		opts.RecoveryDir = t.TempDir()
		recovery[i] = opts.RecoveryDir
		m := mount.New(mount.NewPooledViewerCaller(v, 2), opts)
		mounts[i] = m
		t.Cleanup(func() { m.Close() })
		if err := m.SyncMetadata(); err != nil {
			t.Fatal(err)
		}
		m.StartWatch()
		fh, code := m.Open(path, mount.OReadWrite)
		if code != 0 {
			t.Fatal(code)
		}
		handles[i] = fh
		if n := m.Write(path, []byte(edit), 0, fh); n != len(edit) {
			t.Fatal(n)
		}
	}
	start := make(chan struct{})
	var results [2]chan int
	for i, m := range mounts {
		results[i] = make(chan int, 1)
		go func() { <-start; results[i] <- m.Release(path, handles[i]) }()
	}
	close(start)
	a, b := <-results[0], <-results[1]
	if (a == 0) == (b == 0) {
		t.Fatalf("expected one conflict: %d %d", a, b)
	}
	winner := 0
	if b == 0 {
		winner = 1
	}
	loser := 1 - winner
	check := func(file, want string) {
		t.Helper()
		data, err := os.ReadFile(file)
		if err != nil || string(data) != want {
			t.Fatalf("%s: got %q, %v, want %q", file, data, err, want)
		}
	}
	check(filepath.Join(root, "f"), edits[winner])
	dirs, err := os.ReadDir(recovery[loser])
	if err != nil || len(dirs) != 1 {
		t.Fatalf("recovery: %v %v", dirs, err)
	}
	check(filepath.Join(recovery[loser], dirs[0].Name(), "content"), edits[loser])
	for _, m := range mounts {
		waitFor(t, "both replicas observe winning write", func() bool {
			var st mount.Stat
			if m.Getattr(path, &st, 0) != 0 || st.Size != int64(len(edits[winner])) {
				return false
			}
			fh, c := m.Open(path, mount.OReadOnly)
			if c != 0 {
				return false
			}
			defer m.Release(path, fh)
			buf := make([]byte, st.Size)
			return m.Read(path, buf, 0, fh) == len(buf) && string(buf) == edits[winner]
		})
	}
}

func TestStaleReplicaCannotRecreateDeletedFile(t *testing.T) {
	_, addr := startServer(t)
	root := share(t, "S", map[string]string{"f": "old"})
	join(t, addr, "owner", "S="+root)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	m := mount.New(mount.NewPooledViewerCaller(v, 2), mount.DefaultOptions())
	defer m.Close()
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "f")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	const p = "/owner/S/f"
	if _, c := m.Open(p, mount.OReadWrite); c != -mount.ENOENT {
		t.Errorf("writable open: %d", c)
	}
	if c := m.Truncate(p, 0, 0); c != -mount.ENOENT {
		t.Errorf("truncate: %d", c)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("deleted file resurrected: %v", err)
	}
}
