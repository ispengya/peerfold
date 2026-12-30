package mount

import (
	"os"
	"path"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/server"
	"github.com/ispengya/peerfold/internal/viewer"
	nfs "github.com/willscott/go-nfs"
	nfsfile "github.com/willscott/go-nfs/file"
)

// Emulate the explicit identity sent by an upgraded Windows owner while
// retaining real TCP content reads and the macOS kernel NFS client.
type windowsOwnerCaller struct{ Caller }

func (c windowsOwnerCaller) Snapshot() ([]node.Node, uint64, error) {
	nodes, seq, err := c.Caller.(interface {
		Snapshot() ([]node.Node, uint64, error)
	}).Snapshot()
	for i := range nodes {
		nodes[i].NoUnixOwner = true
		nodes[i].Uid, nodes[i].Gid = 0, 0
	}
	return nodes, seq, err
}

func TestDarwinNFS4WindowsOwnership(t *testing.T) {
	requireNFS(t)
	root, point := t.TempDir(), filepath.Join(t.TempDir(), "mount")
	if err := os.WriteFile(filepath.Join(root, "tracked"), []byte("data"), 0644); err != nil {
		t.Fatal(err)
	}
	s := server.New("127.0.0.1:0")
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	go s.Serve()
	defer s.Close()
	sh, err := client.NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := client.Dial(client.Options{Server: s.Addr().String(), Name: "owner", Shares: sh})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if err := owner.UploadTree(); err != nil {
		t.Fatal(err)
	}
	v, err := viewer.DialMount(s.Addr().String(), "ownership", point)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	stop := mountWithCaller(t, point, windowsOwnerCaller{NewViewerCaller(v)})
	defer stop()
	repo := filepath.Join(point, "owner", "S")
	for _, name := range []string{".", "tracked"} {
		var st syscall.Stat_t
		if err := syscall.Stat(filepath.Join(repo, name), &st); err != nil {
			t.Fatal(err)
		}
		if st.Uid != uint32(os.Geteuid()) || st.Gid != uint32(os.Getegid()) {
			t.Fatalf("%s ownership=%d/%d", name, st.Uid, st.Gid)
		}
	}

}

func TestNFSOwnershipMapping(t *testing.T) {
	m := New(newFakeCaller(), DefaultOptions())
	defer m.Close()
	fs := &nfsFS{m: m, versions: make(map[string]nfsVersion)}
	for _, tc := range []struct {
		name     string
		missing  bool
		uid, gid uint32
	}{
		{"windows", true, 0, 0},
		{"unix-root", false, 0, 0},
		{"unix-user", false, 123, 456},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := Stat{NoUnixOwner: tc.missing, Uid: tc.uid, Gid: tc.gid, Mode: 0100644, DriverIno: 17, Nlink: 1}
			info := fs.info("/owner/S/"+tc.name, st)
			attr := info.Sys().(*nfsfile.FileInfo)
			uid, gid := tc.uid, tc.gid
			if tc.missing {
				uid, gid = uint32(os.Geteuid()), uint32(os.Getegid())
			}
			if attr.UID != uid || attr.GID != gid || attr.Fileid != 17 {
				t.Fatalf("unexpected NFS identity: %+v", attr)
			}
			if next := fs.info("/owner/S/"+tc.name, st); next.ChangeID() != info.ChangeID() {
				t.Fatal("stable owner mapping changed the NFS change token")
			}
		})
	}
}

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
