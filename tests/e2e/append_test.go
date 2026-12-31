package e2e

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ispengya/peerfold/internal/mount"
	"github.com/ispengya/peerfold/internal/proto"
	"github.com/ispengya/peerfold/internal/viewer"
)

func TestConditionalAppendAcrossConnections(t *testing.T) {
	_, addr := startServer(t)
	base := strings.Repeat("x", 4096)
	root := share(t, "S", map[string]string{"f": base})
	join(t, addr, "owner", "S="+root)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	pool := viewer.NewConnPool(v, 2)
	defer pool.Close()
	rev := func(s string) string { return proto.ContentRevision([]byte(s)) }
	for _, tc := range []struct{ name, old, suffix, whole string }{
		{"changed base", strings.Repeat("y", 4096), "a", base + "a"},
		{"short", base, "a", base + "ab"},
		{"excess", base, "abc", base + "ab"},
		{"wrong data", base, "ba", base + "ab"},
		{"ok", base, "ab", base + "ab"},
	} {
		ack, handled, err := pool.AppendConditional("owner/S/f", strings.NewReader(tc.suffix), true, rev(tc.old), rev(tc.whole), 0)
		want := base
		if tc.name == "ok" {
			want = tc.whole
			if ack.Size != int64(len(want)) {
				t.Fatal(ack)
			}
		}
		if !handled || (err == nil) != (tc.name == "ok") {
			t.Fatalf("%s handled=%v err=%v", tc.name, handled, err)
		}
		got, e := os.ReadFile(filepath.Join(root, "f"))
		if e != nil || string(got) != want {
			t.Fatalf("%s bytes=%d err=%v", tc.name, len(got), e)
		}
		files, e := os.ReadDir(root)
		if e != nil || len(files) != 1 {
			t.Fatalf("leaked temporary file %v %v", files, e)
		}
	}
}

func TestAppendSnapshotAndPartialOverwrite(t *testing.T) {
	for _, spool := range []bool{false, true} {
		name := "memory"
		if spool {
			name = "spool"
		}
		t.Run(name, func(t *testing.T) {
			_, addr := startServer(t)
			base := bytes.Repeat([]byte("abcdefg"), 1024)
			root := share(t, "S", map[string]string{"f": string(base)})
			join(t, addr, "owner", "S="+root)
			v, err := viewer.Dial(addr)
			if err != nil {
				t.Fatal(err)
			}
			c := mount.NewPooledViewerCaller(v, 2)
			defer c.Close()
			opts := mount.DefaultOptions()
			opts.SpoolDir = t.TempDir()
			if spool {
				opts.WriteMemoryLimit = 1024
			}
			m := mount.New(c, opts)
			defer m.Close()
			if err := m.SyncMetadata(); err != nil {
				t.Fatal(err)
			}
			const p = "/owner/S/f"
			fh, code := m.Open(p, mount.OReadWrite)
			if code != 0 {
				t.Fatal(code)
			}
			write := func(off int64, s string) {
				t.Helper()
				if n := m.Write(p, []byte(s), off, fh); n != len(s) {
					t.Fatal(n)
				}
			}
			write(int64(len(base)), "end")
			if code := m.Fsync(p, false, fh); code != 0 {
				t.Fatal(code)
			}
			if got := m.IOStats().AppendBytesSaved; got != uint64(len(base)) {
				t.Fatalf("saved %d", got)
			}
			write(0, "start")
			write(int64(len(base)+3), "more")
			if code := m.Fsync(p, false, fh); code != 0 {
				t.Fatal(code)
			}
			if code := m.Release(p, fh); code != 0 {
				t.Fatal(code)
			}
			if got := m.IOStats().AppendBytesSaved; got != uint64(len(base)) {
				t.Fatal("changed prefix was reused")
			}
			want := append(base, "endmore"...)
			copy(want, "start")
			got, err := os.ReadFile(filepath.Join(root, "f"))
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("saved %d bytes err=%v", len(got), err)
			}
		})
	}
}
