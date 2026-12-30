package client

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ispengya/peerfold/internal/node"
)

func TestWindowsMetadataPinsOneObject(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "entry")
	if err := os.WriteFile(p, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(p, filepath.Join(dir, "alias")); err != nil {
		t.Skip(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, name := range []string{".", "entry", "alias"} {
		info, err := metadataInfo(root, name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := root.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		pinned, err := readFileInfo(f, st)
		if err != nil {
			t.Fatal(err)
		}
		n := nodeFromInfo(name, info)
		if !n.NoUnixOwner || n.Uid != 0 || n.Gid != 0 {
			t.Fatalf("Windows metadata must explicitly lack a POSIX owner: %+v", n)
		}
		if n != nodeFromInfo(name, pinned) || n.Ino == 0 || n.Ctime == 0 || (name != "." && n.Nlink != 2) {
			t.Fatalf("identity: %+v", n)
		}
	}
}
func TestWindowsMetadataDoesNotFollowLeaf(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(target, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "link")); err != nil {
		t.Skip(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	info, err := metadataInfo(root, "link")
	if err != nil {
		t.Fatal(err)
	}
	if n := nodeFromInfo("link", info); n.Kind != node.KindSymlink || n.Ino != 0 {
		t.Fatalf("followed link: %+v", n)
	}
}
