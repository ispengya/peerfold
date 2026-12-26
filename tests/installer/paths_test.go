package installer

import (
	"os"
	"path/filepath"
	"testing"
)

func testEngine(t *testing.T) *Engine {
	t.Helper()
	home := t.TempDir()
	l, err := UserLayout(home, filepath.Join(home, "LocalAppData"), "", "linux")
	if err != nil {
		t.Fatal(err)
	}
	return &Engine{Layout: l, Source: t.TempDir(), GOOS: "linux", GOARCH: "amd64", system: &fakeSystem{}}
}

func TestDryRunDoesNotCreateInstallDirectories(t *testing.T) {
	e := testEngine(t)
	p, err := e.Plan("install", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Changes) == 0 {
		t.Fatal("empty install plan")
	}
	if _, err := os.Stat(e.Layout.State); !os.IsNotExist(err) {
		t.Fatal("planning wrote the state directory")
	}
}

func TestPathProtectionRejectsLinkedAncestor(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skip(err)
	}
	if err := safePath(root, filepath.Join(link, "child")); err == nil {
		t.Fatal("accepted linked ancestor")
	}
}

func TestUnsupportedManifestCannotAuthorizeDeletion(t *testing.T) {
	e := testEngine(t)
	os.MkdirAll(e.Layout.State, 0o700)
	os.WriteFile(e.Layout.Manifest, []byte(`{"schema":999,"files":[]}`), 0o600)
	if _, err := e.Plan("uninstall", Options{}); err == nil {
		t.Fatal("accepted unknown manifest version")
	}
}
