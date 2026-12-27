//go:build darwin && cgo

package client

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/proto"
)

func birth(t *testing.T, path string) time.Time {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	s := info.Sys().(*syscall.Stat_t)
	return time.Unix(s.Birthtimespec.Sec, s.Birthtimespec.Nsec)
}
func TestCreationTimeAppliedAndPreservedByAtomicReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	os.WriteFile(path, []byte("old"), 0600)
	sh, err := NewShares([]string{"S=" + dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := NewFS(sh)
	defer f.Close()
	want := time.Unix(123456789, 0)
	if err := f.setTimes("S", "file", proto.FileTime{Mode: "omit"}, proto.FileTime{Sec: want.Unix()}, "creation"); err != nil {
		t.Fatal(err)
	}
	if got := birth(t, path); !got.Equal(want) {
		t.Fatal(got)
	}
	if _, err := f.WriteAll("S", "file", strings.NewReader("new contents")); err != nil {
		t.Fatal(err)
	}
	if got := birth(t, path); !got.Equal(want) {
		t.Fatalf("replacement lost creation time: %v", got)
	}
}
func TestCreationTimeOnSymlinkDoesNotChangeTarget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	os.WriteFile(path, []byte("data"), 0600)
	before := birth(t, path)
	if err := os.Symlink("file", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	sh, err := NewShares([]string{"S=" + dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := NewFS(sh)
	defer f.Close()
	if err := f.setTimes("S", "link", proto.FileTime{Mode: "omit"}, proto.FileTime{Sec: 123456789}, "creation"); err != nil {
		t.Fatal(err)
	}
	if got := birth(t, path); !got.Equal(before) {
		t.Fatalf("symlink metadata changed target: %v", got)
	}
	if got := birth(t, filepath.Join(dir, "link")); got.Unix() != 123456789 {
		t.Fatal(got)
	}
}
