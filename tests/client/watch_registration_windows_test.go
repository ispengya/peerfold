//go:build windows

package client

import (
	"fmt"
	"github.com/fsnotify/fsnotify"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/node"
	"golang.org/x/sys/windows"
)

// Locking file contents must not block registering directory notifications.
// The initial content metadata scan remains a separate, strict operation.
func TestWatchRegistrationDoesNotOpenWindowsFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "nested", "locked.txt")
	if err := os.WriteFile(path, []byte("locked data"), 0600); err != nil {
		t.Fatal(err)
	}
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	w, err := newWatch(sh, func([]node.Node) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if w.handles != 1 {
		t.Fatalf("directory watches = %d, want 1 recursive root", w.handles)
	}
}

func TestWindowsRecursiveWatchMovesAndStops(t *testing.T) {
	root := t.TempDir()
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan string, 1024)
	w, err := Watch(sh, func(ns []node.Node) error {
		for _, n := range ns {
			if n.Kind == node.KindFile {
				events <- n.Path
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		done := make(chan error, 1)
		go func() { done <- w.Close() }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("watch stuck on close")
		}
	}()
	expect := func(path string) {
		t.Helper()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for {
			select {
			case name := <-events:
				if name == path {
					return
				}
			case <-timer.C:
				t.Fatal("missing", path)
			}
		}
	}
	tree := filepath.Join(root, "tree")
	deep := filepath.Join(tree, "a", "b", "objects")
	if err := os.MkdirAll(deep, 0700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 128; i++ {
		if err := os.WriteFile(filepath.Join(deep, fmt.Sprint(i)), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	expect("S/tree/a/b/objects/127")
	// The new tree may still be open for its initial walk. Observe a
	// subsequent event outside the tree before testing persistent pins.
	if err := os.WriteFile(filepath.Join(root, "barrier"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	expect("S/barrier")
	if err := os.Rename(tree, filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	expect("S/moved/a/b/objects/127")
	if err := os.WriteFile(filepath.Join(root, "moved", "a", "b", "marker"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	expect("S/moved/a/b/marker")
}

func TestWindowsWatchTreatsLostRecordsAsOverflow(t *testing.T) {
	s := watchSource{}
	for _, buf := range [][]byte{nil, make([]byte, 12), {0, 0, 0, 0, 1, 0, 0, 0, 8, 0, 0, 0, 0, 0}} {
		if err := s.dispatch("root", buf); err != fsnotify.ErrEventOverflow {
			t.Fatalf("bad record accepted: %v", err)
		}
	}
}
