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
