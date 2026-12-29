package client

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWatchDirectoryWalkSkipsFileMetadataAndReportsProgress(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"nested/deep", "excluded/child"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"file.txt", "nested/file.txt", "nested/deep/file.txt", "excluded/child/hidden.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	sh, err := NewShares([]string{"S=" + root}, []string{filepath.Join(root, "excluded")})
	if err != nil {
		t.Fatal(err)
	}
	progress := 0
	sh.progress = func() { progress++ }
	visited := 0
	err = sh.walkPathEntries(root, true, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			t.Fatalf("file metadata visited: %s", path)
		}
		if sh.Excluded(path) {
			return fs.SkipDir
		}
		visited++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if visited != 3 || progress <= visited {
		t.Fatalf("directories=%d progress=%d", visited, progress)
	}
}

func BenchmarkOrderedMetadataScan(b *testing.B) {
	root := b.TempDir()
	for i := range 5000 {
		dir := filepath.Join(root, "work", "src", fmt.Sprint(i/100))
		if i%100 == 0 {
			if err := os.MkdirAll(dir, 0700); err != nil {
				b.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprint(i)), nil, 0600); err != nil {
			b.Fatal(err)
		}
	}
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		b.Fatal(err)
	}
	for _, workers := range []int{1, 2, 4} {
		b.Run(fmt.Sprint(workers), func(b *testing.B) {
			for b.Loop() {
				count := 0
				err := sh.walkOrdered("S", ".", false, workers, func(_ string, d fs.DirEntry, err error) error { count++; return err })
				if err != nil || count != 5053 {
					b.Fatal(count, err)
				}
			}
		})
	}
}

func TestOrderedScanKeepsWalkOrderAndCancellation(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"b/nested", "ignored"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 170 {
		for _, prefix := range []string{"a", "c", "b/nested/z", "ignored/x"} {
			if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("%s%d", prefix, i)), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	sh, err := NewShares([]string{"S=" + root}, []string{filepath.Join(root, "ignored")})
	if err != nil {
		t.Fatal(err)
	}
	read := func(n int) []string {
		var paths []string
		err := sh.walkOrdered("S", ".", false, n, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			paths = append(paths, p)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return paths
	}
	seq, par := read(1), read(4)
	if len(seq) != 513 || !slices.Equal(seq, par) {
		t.Fatal("ordered walk changed", len(seq), len(par))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sh.context = ctx
	calls := 0
	err = sh.walkOrdered("S", ".", false, 4, func(p string, d fs.DirEntry, err error) error {
		calls++
		if calls == 7 {
			cancel()
		}
		return err
	})
	if err != context.Canceled || calls != 7 {
		t.Fatalf("cancellation: %v after %d visits", err, calls)
	}
}
