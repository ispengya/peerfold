//go:build windows

package client

import (
	"os"
	"path/filepath"
	"testing"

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
	if w.handles != 2 {
		t.Fatalf("directory watches = %d, want 2", w.handles)
	}
}
