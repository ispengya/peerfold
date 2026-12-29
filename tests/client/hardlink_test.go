package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ispengya/peerfold/internal/node"
)

func TestHardLinkHintsRecheckAliasesAfterMove(t *testing.T) {
	root := t.TempDir()
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"first", "second", "private"} {
		must(os.Mkdir(filepath.Join(root, dir), 0700))
	}
	a, b := filepath.Join(root, "first/f"), filepath.Join(root, "second/f")
	must(os.WriteFile(a, []byte("ok"), 0600))
	if err := os.Link(a, b); err != nil {
		t.Skip(err)
	}
	sh, err := NewSharesWithPatterns([]string{"S=" + root}, nil, map[string][]string{"S": {"private"}})
	must(err)
	must(Scan(sh, 1, func([]node.Node) error { return nil }))
	if len(sh.aliases.names) != 1 {
		t.Fatal("initial scan missed aliases")
	}
	f := NewFS(sh)
	defer f.Close()
	_, _, err = f.ReadAt("S", "first/f", 0, 2)
	must(err)
	must(os.Rename(b, filepath.Join(root, "private/f")))
	if _, _, err = f.ReadAt("S", "first/f", 0, 2); err == nil {
		t.Fatal("hidden alias authorized")
	}
	must(os.Remove(filepath.Join(root, "second")))
	if err := os.Symlink("first", filepath.Join(root, "second")); err == nil {
		if _, _, err = f.ReadAt("S", "first/f", 0, 2); err == nil {
			t.Fatal("symlink counted as second alias")
		}
	}
}

func TestContainedHardLinksReadAndRefuseDestructiveReplacement(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a"), []byte("original"), 0600)
	shares, err := NewShares([]string{"S=" + dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	files := NewFS(shares)
	defer files.Close()
	if err := files.Link("S", "a", "b"); err != nil {
		t.Fatal(err)
	}
	a, _ := os.Stat(filepath.Join(dir, "a"))
	b, _ := os.Stat(filepath.Join(dir, "b"))
	if !os.SameFile(a, b) {
		t.Fatal("copied instead of linking inode")
	}
	if data, _, err := files.ReadAt("S", "b", 0, -1); err != nil || string(data) != "original" {
		t.Fatalf("read %q %v", data, err)
	}
	if _, err := files.WriteAll("S", "b", strings.NewReader("replace")); err == nil {
		t.Fatal("atomic replacement split hard-link aliases")
	}
	if err := files.Link("S", "a", "b"); err == nil {
		t.Fatal("existing target overwritten")
	}
	if err := files.Remove("S", "b"); err != nil {
		t.Fatal(err)
	}
	if _, err := files.WriteAll("S", "a", strings.NewReader("normal")); err != nil {
		t.Fatal(err)
	}
}

func TestHardLinkAuthorizationRejectsOutsideAndExcludedAliases(t *testing.T) {
	for _, excluded := range []bool{false, true} {
		t.Run(map[bool]string{false: "outside", true: "excluded"}[excluded], func(t *testing.T) {
			dir := t.TempDir()
			os.WriteFile(filepath.Join(dir, "a"), []byte("secret"), 0600)
			alias := filepath.Join(t.TempDir(), "alias")
			var exclusions []string
			if excluded {
				alias = filepath.Join(dir, "hidden")
				exclusions = []string{alias}
			}
			if err := os.Link(filepath.Join(dir, "a"), alias); err != nil {
				t.Skip(err)
			}
			sh, err := NewShares([]string{"S=" + dir}, exclusions)
			if err != nil {
				t.Fatal(err)
			}
			f := NewFS(sh)
			defer f.Close()
			if _, _, err := f.ReadAt("S", "a", 0, -1); err == nil {
				t.Fatal("read inode with unauthorized alias")
			}
			if err := f.Link("S", "a", "new"); err == nil {
				t.Fatal("created link from unauthorized inode")
			}
			if _, err := os.Stat(filepath.Join(dir, "new")); !os.IsNotExist(err) {
				t.Fatal("rejected operation created a target")
			}
		})
	}
}

func TestHardLinksCannotUseDirectoryOrSymlinkSources(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "directory"), 0700)
	os.WriteFile(filepath.Join(dir, "file"), []byte("x"), 0600)
	sh, err := NewShares([]string{"S=" + dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := NewFS(sh)
	defer f.Close()
	if err := f.Link("S", "directory", "new"); err == nil {
		t.Fatal("directory hard link accepted")
	}
	if err := os.Symlink("file", filepath.Join(dir, "link")); err != nil {
		t.Skip(err)
	}
	if err := f.Link("S", "link", "new"); err == nil {
		t.Fatal("symlink hard link accepted")
	}
}
