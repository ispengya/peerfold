package mount

import (
	"path"
	"syscall"
	"testing"

	nfs "github.com/willscott/go-nfs"
)

type legacyNFSInfo struct{ nfsInfo }

func (i legacyNFSInfo) Sys() any {
	return &syscall.Stat_t{Ino: i.st.DriverIno, Uid: i.st.Uid, Gid: i.st.Gid, Nlink: uint16(i.st.Nlink)}
}

func TestNFSMetadataCompatibility(t *testing.T) {
	fs := &nfsFS{}
	for _, parts := range [][]string{nil, {""}, {"owner", "S", "A", "两 端"}, {"owner", "..", "other"}, {"/a/", "b"}, {".", "b"}, {"a", "", "c"}, {"a", "nested/file"}, {"..", "..", "root"}} {
		if got, want := fs.Join(parts...), path.Join("/", path.Join(parts...)); got != want {
			t.Fatalf("%q: got %q, want %q", parts, got, want)
		}
	}
	for _, mode := range []uint32{0100755, 0040700, 0120777} {
		i := nfsInfo{name: "test", st: Stat{DriverIno: 1<<48 | 19, Ino: 19, Size: 78, Uid: 501, Gid: 21, Nlink: 2, Mode: mode, Mtime: 111}, version: 7}
		got := nfs.ToFileAttribute(i, "/test")
		want := nfs.ToFileAttribute(legacyNFSInfo{i}, "/test")
		if *got != *want {
			t.Fatalf("attributes changed: %+v want %+v", got, want)
		}
	}
}

func BenchmarkNFSMeta(b *testing.B) {
	fs := &nfsFS{}
	info := nfsInfo{name: "f", st: Stat{DriverIno: 1 << 48, Size: 11, Uid: 501, Gid: 20, Nlink: 2, Mode: 0100644}}
	parts := []string{"owner", "S", "repo", "dir", "f"}
	b.ReportAllocs()
	for b.Loop() {
		nfs.ToFileAttribute(info, fs.Join(parts...))
	}
}
