package client

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"

	"github.com/ispengya/peerfold/internal/errtoken"
	"github.com/ispengya/peerfold/internal/proto"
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

// Reconstruct a complete replacement on the owner. Never append in place.
// The normal final revision check still runs under publishMu after staging.
func deltaSink(parent *os.Root, base, expected, result string, patch *proto.PatchRange, receive func(io.Writer) error) func(io.Writer) error {
	return func(dst io.Writer) error {
		oldSize, err := proto.RevisionSize(expected)
		if err != nil || oldSize <= 0 {
			return fmt.Errorf("invalid append base")
		}
		newSize, err := proto.RevisionSize(result)
		if err != nil || (patch == nil && newSize <= oldSize) {
			return fmt.Errorf("invalid append result")
		}
		if patch != nil {
			if newSize != oldSize || patch.Offset < 0 || patch.Length <= 0 || patch.Length > oldSize || patch.Offset > oldSize-patch.Length {
				return fmt.Errorf("invalid patch extent")
			}
		}
		info, err := parent.Lstat(base)
		if err != nil || !info.Mode().IsRegular() || info.Size() != oldSize {
			return revisionConflict()
		}
		src, err := parent.OpenFile(base, readOpenFlags(), 0)
		if err != nil {
			return err
		}
		defer src.Close()
		pinned, err := src.Stat()
		if err != nil || !os.SameFile(info, pinned) || checkSingleLink(src, pinned) != nil {
			return revisionConflict()
		}
		hash := sha256.New()
		out := io.MultiWriter(dst, hash)
		if patch != nil {
			if _, err := io.CopyN(out, src, patch.Offset); err != nil {
				return err
			}
			remaining := patch.Length
			if err := receive(appendWriter{out, &remaining}); err != nil {
				return err
			}
			if remaining != 0 {
				return io.ErrUnexpectedEOF
			}
			end := patch.Offset + patch.Length
			if _, err := io.CopyN(out, io.NewSectionReader(src, end, newSize-end), newSize-end); err != nil {
				return err
			}
			if fmt.Sprintf("%x:%d", hash.Sum(nil), newSize) != result {
				return fmt.Errorf("patch content mismatch")
			}
			return nil // replaceStream rechecks the full base under publishMu.
		}
		if _, err := io.CopyN(out, src, oldSize); err != nil {
			return err
		}
		after, err := src.Stat()
		if err != nil || checkSingleLink(src, after) != nil || fmt.Sprintf("%x:%d", hash.Sum(nil), oldSize) != expected {
			return revisionConflict()
		}
		remaining := newSize - oldSize
		if err := receive(appendWriter{out, &remaining}); err != nil {
			return err
		}
		if remaining != 0 {
			return io.ErrUnexpectedEOF
		}
		if fmt.Sprintf("%x:%d", hash.Sum(nil), newSize) != result {
			return fmt.Errorf("append content mismatch")
		}
		return nil
	}
}

type appendWriter struct {
	dst       io.Writer
	remaining *int64
}

func (w appendWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > *w.remaining {
		return 0, fmt.Errorf("append exceeds declared result size")
	}
	n, err := w.dst.Write(p)
	*w.remaining -= int64(n)
	return n, err
}
