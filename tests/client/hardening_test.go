package client

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

func TestPostStreamFailurePreservesFrameBoundary(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "occupied"), 0700); err != nil {
		t.Fatal(err)
	}
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	files := NewFS(sh)
	defer files.Close()
	a, z := net.Pipe()
	defer a.Close()
	defer z.Close()
	a.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	svc := &fileService{conn: a, pc: proto.NewConn(a), fs: files, name: "owner", shuttingDown: func() bool { return false }}
	writer := make(chan error, 1)
	go func() { writer <- proto.NewConn(z).SendBody(1, []byte("payload")) }()
	body, _ := json.Marshal(proto.WriteBody{Client: "owner", Path: "S/occupied", Durability: proto.WriteDurabilityRelaxed})
	stop := time.AfterFunc(time.Second, func() { a.Close() })
	defer stop.Stop()
	started := time.Now()
	err = svc.servePut(proto.Envelope{ID: 1, Kind: proto.KindWrite, Body: body})
	if werr := <-writer; werr != nil {
		t.Fatal(werr)
	}
	if err == nil || strings.Contains(err.Error(), "content could not be drained") {
		t.Fatal("attempted to drain completed stream", err)
	}
	t.Logf("complete body then final rename fails: elapsed=%s error=%v", time.Since(started), err)
}
func TestRecreatedDirectoryPublishesParentFirst(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "target")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "A.class"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	w, err := newWatch(sh, func(ns []node.Node) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	var paths []string
	w.emit = func(ns []node.Node) error {
		for _, n := range ns {
			paths = append(paths, n.Path)
		}
		return nil
	}
	w.handle(fsnotify.Event{Name: dir, Op: fsnotify.Create})
	w.flush()
	if len(paths) != 2 || paths[0] != "S/target" {
		t.Fatal(paths)
	}
	t.Logf("recreated directory containing A.class: emitted paths=%v", paths)
}
func TestLongLegalFilenameCanBeReplaced(t *testing.T) {
	root := t.TempDir()
	name := strings.Repeat("a", 240)
	if err := os.WriteFile(filepath.Join(root, name), []byte("old"), 0600); err != nil {
		t.Skip(err)
	}
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := NewFS(sh)
	defer f.Close()
	_, err = f.WriteAll("S", name, strings.NewReader("new"))
	if err != nil {
		t.Fatal(err)
	}
}

func TestAtomicReplacePreservesExecutableMode(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "build.sh")
	if err := os.WriteFile(path, []byte("old"), 0755); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := NewFS(sh)
	defer f.Close()
	if _, err := f.WriteAll("S", "build.sh", strings.NewReader("new")); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if before.Mode().Perm() != after.Mode().Perm() {
		t.Fatalf("mode changed: %v -> %v", before.Mode(), after.Mode())
	}
}
func TestScanToleratesEntryDeletedAfterEnumeration(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a", "z"} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := Scan(sh, 1, func(ns []node.Node) error {
		for _, n := range ns {
			if n.Path == "S/a" {
				return os.Remove(filepath.Join(root, "z"))
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
