package installer

import (
	"io"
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

func TestPackageInstallRequiresNeitherCompilerNorMountRuntime(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, platform := range []string{"darwin", "linux", "windows"} {
		for _, arch := range []string{"amd64", "arm64"} {
			e := testEngine(t)
			e.GOOS, e.GOARCH, e.Precompiled = platform, arch, true
			if issues := e.Doctor(t.Context(), true); len(issues) > 0 {
				t.Errorf("%s/%s: %v", platform, arch, issues)
			}
		}
	}
}

func TestBundleRejectsInvalidBinaryBeforeReplacement(t *testing.T) {
	e := testEngine(t)
	e.Precompiled = true
	if err := os.WriteFile(filepath.Join(e.Source, "peerfold"), []byte("invalid"), 0755); err != nil {
		t.Fatal(err)
	}
	plan, err := e.Plan("install", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Install(t.Context(), plan, io.Discard); err == nil {
		t.Fatal("accepted invalid binary")
	}
	if _, err := os.Lstat(e.Layout.Bin); !os.IsNotExist(err) {
		t.Fatalf("installer changed binary: %v", err)
	}
}
