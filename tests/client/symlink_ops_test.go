package client

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinkOperationsCannotBypassExclusionsOrOverwrite(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "private"), 0700)
	os.WriteFile(filepath.Join(dir, "private", "secret"), []byte("hidden"), 0600)
	shares, err := NewShares([]string{"S=" + dir}, []string{filepath.Join(dir, "private")})
	if err != nil {
		t.Fatal(err)
	}
	fs := NewFS(shares)
	defer fs.Close()
	if err := fs.Symlink("S", "leak", "private/secret"); err == nil {
		t.Fatal("excluded target accepted")
	}
	if err := os.Symlink("private/secret", filepath.Join(dir, "external-link")); err != nil {
		t.Skip(err)
	}
	if _, err := fs.Readlink("S", "external-link"); err == nil {
		t.Fatal("excluded target returned")
	}
	if err := fs.Symlink("S", "good", "missing"); err != nil {
		t.Fatal(err)
	}
	if err := fs.Symlink("S", "good", "replacement"); err == nil {
		t.Fatal("existing link overwritten")
	}
	if target, err := fs.Readlink("S", "good"); err != nil || target != "missing" {
		t.Fatalf("%q %v", target, err)
	}
}
