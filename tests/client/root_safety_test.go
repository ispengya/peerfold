package client_test

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/node"
)

func pinnedDirectoryRefused(err error) bool {
	// Windows returns either access denied or a sharing violation for an
	// attempted replacement of a directory held open by os.Root.
	return runtime.GOOS == "windows" && (errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.Errno(32)))
}

func rootedFixture(t *testing.T) (*client.FS, client.Shares, string, string) {
	t.Helper()
	base := t.TempDir()
	root, outside := filepath.Join(base, "share"), filepath.Join(base, "outside")
	for _, p := range []string{root, outside} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	sh, err := client.NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	files := client.NewFS(sh)
	t.Cleanup(func() { _ = files.Close() })
	return files, sh, root, outside
}

func TestRootReplacementIsNotAuthorizedByTheSavedPath(t *testing.T) {
	files, sh, root, outside := rootedFixture(t)
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, root+"-selected"); err != nil {
		if pinnedDirectoryRefused(err) {
			t.Log("Windows prevents replacing the pinned root")
			return
		}
		t.Fatal(err)
	}
	if err := os.Symlink(outside, root); err != nil {
		t.Skip(err)
	}
	if _, _, err := files.ReadAt("S", "secret", 0, -1); err == nil {
		t.Fatal("opened a replacement share root")
	}
	if err := files.Create("S", "new"); err == nil {
		t.Fatal("created a file in a replacement root")
	}
	if err := client.Scan(sh, 10, func([]node.Node) error { return nil }); err == nil {
		t.Fatal("scanned a replacement share root")
	}
	reopened := client.NewFS(sh)
	defer reopened.Close()
	if _, _, err := reopened.ReadAt("S", "secret", 0, -1); err == nil {
		t.Fatal("reopened a replaced share using old authorization")
	}
	data, err := os.ReadFile(filepath.Join(outside, "secret"))
	if err != nil || string(data) != "private" {
		t.Fatal("outside file changed")
	}
}

type callbackReader struct {
	once   sync.Once
	before func()
	body   io.Reader
}

func (r *callbackReader) Read(p []byte) (int, error) { r.once.Do(r.before); return r.body.Read(p) }

// Reproduce a parent substitution during a streamed upload. An identically
// named file outside the share must never be used for publish or cleanup.
func TestStreamedWritePinsItsParentForPublishAndCleanup(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "publish", true: "cleanup"}[fail], func(t *testing.T) {
			files, _, root, outside := rootedFixture(t)
			dir := filepath.Join(root, "sub")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			victim := filepath.Join(outside, "file.txt")
			if err := os.WriteFile(victim, []byte("keep-victim"), 0600); err != nil {
				t.Fatal(err)
			}
			var planted string
			reader := &callbackReader{before: func() {
				entries, err := os.ReadDir(dir)
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range entries {
					if strings.HasSuffix(e.Name(), ".peerfold.tmp") {
						planted = filepath.Join(outside, e.Name())
					}
				}
				if planted == "" {
					t.Fatal("missing upload temporary file")
				}
				if err := os.Rename(dir, filepath.Join(root, "held")); err != nil {
					if pinnedDirectoryRefused(err) {
						t.Skip("Windows prevents replacing the pinned parent")
					}
					t.Fatal(err)
				}
				if err := os.Symlink(outside, dir); err != nil {
					t.Skip(err)
				}
				if err := os.WriteFile(planted, []byte("keep-planted"), 0600); err != nil {
					t.Fatal(err)
				}
			}, body: strings.NewReader("new-content")}
			var source io.Reader = reader
			if fail {
				source = io.MultiReader(reader, errorReader{})
			}
			_, err := files.WriteAll("S", "sub/file.txt", source)
			if fail && err == nil {
				t.Fatal("failed upload succeeded")
			}
			if !fail && err != nil {
				t.Fatal(err)
			}
			for path, want := range map[string]string{victim: "keep-victim", planted: "keep-planted"} {
				got, err := os.ReadFile(path)
				if err != nil || string(got) != want {
					t.Fatalf("outside file changed: %s", path)
				}
			}
			entries, err := os.ReadDir(filepath.Join(root, "held"))
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if strings.HasSuffix(entry.Name(), ".peerfold.tmp") {
					t.Fatal("temporary file left behind in pinned parent")
				}
			}
		})
	}
}

type errorReader struct{}

func (errorReader) Read([]byte) (int, error) { return 0, errors.New("injected upload failure") }

func TestFailedCreateDoesNotDeleteThroughAReplacedParent(t *testing.T) {
	files, _, root, outside := rootedFixture(t)
	dir := filepath.Join(root, "sub")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(outside, "new.txt")
	if err := os.WriteFile(victim, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	err := files.CreateFrom("S", "sub/new.txt", func(w io.Writer) error {
		if _, err := w.Write([]byte("partial")); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(dir, filepath.Join(root, "held")); err != nil {
			if pinnedDirectoryRefused(err) {
				t.Skip("Windows prevents replacing the pinned parent")
			}
			t.Fatal(err)
		}
		if err := os.Symlink(outside, dir); err != nil {
			t.Skip(err)
		}
		return errors.New("injected failure")
	}, true)
	if err == nil {
		t.Fatal("failed create succeeded")
	}
	got, err := os.ReadFile(victim)
	if err != nil || string(got) != "keep" {
		t.Fatal("cleanup deleted outside file")
	}
	if _, err := os.Stat(filepath.Join(root, "held/new.txt")); !os.IsNotExist(err) {
		t.Fatal("partial created file left behind")
	}
}

func TestConcurrentDirectorySwitchNeverReadsOutsideContent(t *testing.T) {
	files, _, root, outside := rootedFixture(t)
	dir, held := filepath.Join(root, "sub"), filepath.Join(root, "held")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("inside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "file"), []byte("outside-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(root, "probe")
	if err := os.Symlink(outside, probe); err != nil {
		t.Skip(err)
	}
	os.Remove(probe)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if os.Rename(dir, held) != nil {
				continue
			}
			_ = os.Symlink(outside, dir)
			_ = os.Remove(dir)
			_ = os.Rename(held, dir)
		}
	}()
	defer func() { close(stop); <-done }()
	for i := 0; i < 500; i++ {
		got, _, err := files.ReadAt("S", "sub/file", 0, -1)
		if err == nil && !bytes.Equal(got, []byte("inside")) {
			t.Fatal("read content outside the selected share")
		}
	}
}

func TestHardLinkCannotExposeAnUnsharedFile(t *testing.T) {
	files, _, root, outside := rootedFixture(t)
	victim := filepath.Join(outside, "secret")
	if err := os.WriteFile(victim, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(victim, filepath.Join(root, "alias")); err != nil {
		t.Skip(err)
	}
	if _, _, err := files.ReadAt("S", "alias", 0, -1); err == nil {
		t.Fatal("read an unshared inode through a hard link")
	}
	if _, err := files.WriteAll("S", "alias", strings.NewReader("replacement")); err == nil {
		t.Fatal("replaced a hard-link alias without preserving its inode relationship")
	}
	got, err := os.ReadFile(victim)
	if err != nil || string(got) != "private" {
		t.Fatal("atomic replacement modified the external hard link")
	}
}
