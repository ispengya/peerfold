package client

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"

	"github.com/ispengya/peerfold/internal/errtoken"
)

func revisionConflict() error {
	return errtoken.With(errtoken.Conflict, fmt.Errorf("file changed since it was opened; save a separate copy"))
}

// fileRevision hashes the pinned descriptor and checks for concurrent mutation.
// This detects edits even when a writer restores size and mtime. It cannot make
// the final compare/rename atomic against non-cooperating local processes.
func fileRevision(f *os.File) (string, error) {
	before, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !before.Mode().IsRegular() {
		return "", fmt.Errorf("refusing non-regular version target")
	}
	if err := checkSingleLink(f, before); err != nil {
		return "", err
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.NewSectionReader(f, 0, before.Size()))
	if err != nil {
		return "", err
	}
	after, err := f.Stat()
	if err != nil {
		return "", err
	}
	if n != before.Size() || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return "", revisionConflict()
	}
	return fmt.Sprintf("%x:%d", hash.Sum(nil), n), nil
}

func revisionAt(root *os.Root, name string) (string, error) {
	f, err := root.OpenFile(name, readOpenFlags(), 0)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	return fileRevision(f)
}

func (f *FS) Revision(share, rel string) (string, error) {
	parent, base, err := f.parentRoot(share, rel)
	if err != nil {
		return "", err
	}
	defer parent.Close()
	return revisionAt(parent, base)
}
