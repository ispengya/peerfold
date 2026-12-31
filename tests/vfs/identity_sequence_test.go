package vfs

import (
	"bytes"
	"testing"

	"github.com/ispengya/peerfold/internal/node"
)

func TestOwnerParentRenameRecreated(t *testing.T) {
	const old = "/owner/S/old/f"
	const dst = "/owner/S/new/f"
	for _, mode := range []string{"batch", "split", "leaf deletion", "upsert", "ambiguous", "missing", "linked", "cross-share"} {
		t.Run(mode, func(t *testing.T) {
			dir := node.Node{Path: "owner/S/old", Kind: node.KindDir, Dev: 2, Ino: 100}
			file := node.Node{Path: "owner/S/old/f", Size: 3, Dev: 2, Ino: 101, Nlink: 1}
			if mode == "linked" {
				file.Nlink = 2
			}
			f := &snapshotFake{fakeCaller: newFakeCaller(), seq: 1, nodes: []node.Node{{Path: "owner", Kind: node.KindDir}, {Path: "owner/S", Kind: node.KindDir}, dir, file}}
			f.addFile(old, 3)
			f.addFile(dst, 3)
			f.data[old] = []byte("new")
			f.data[dst] = []byte("old")
			m := New(f, DefaultOptions())
			fh, code := m.Open(old, OReadOnly)
			if code != 0 {
				t.Fatal(code)
			}
			defer m.Release(old, fh)
			m.editBases.Add(old, "closed draft")
			renamed, moved := dir, file
			renamed.Path = "owner/S/new"
			moved.Path = "owner/S/new/f"
			dir.Ino += 10
			file.Ino += 10
			batch := []node.Node{{Path: "owner/S/old", Kind: node.KindDeleted}, renamed, moved}
			if mode == "missing" {
				batch = batch[:1]
			}
			if mode == "cross-share" {
				batch[2].Path = "owner/T/new/f"
			}
			if mode == "upsert" {
				batch = batch[1:]
			}
			if mode == "ambiguous" {
				dup := moved
				dup.Path = "owner/S/extra"
				batch = append(batch, dup)
			}
			if mode == "leaf deletion" {
				batch = append(batch, node.Node{Path: "owner/S/old/f", Kind: node.KindDeleted})
			}
			if mode == "split" || mode == "leaf deletion" {
				m.applyEvent(Batch{Nodes: batch})
				batch = nil
			}
			m.applyEvent(Batch{Nodes: append(batch, dir, file)})
			base, followed := m.editBases.Peek(dst)
			wantMove := mode != "ambiguous" && mode != "missing" && mode != "linked" && mode != "cross-share"
			if followed != wantMove || (followed && base != "closed draft") {
				t.Fatalf("closed draft after move: %q, present=%v", base, followed)
			}
			var held, current Stat
			buf := make([]byte, 3)
			n := m.Read(old, buf, 0, fh)
			if mode == "ambiguous" || mode == "missing" || mode == "linked" || mode == "cross-share" {
				if m.Getattr(old, &held, fh) == 0 || m.Chmod(old, 0600, fh) == 0 {
					t.Fatal("detached descriptor resolved replacement")
				}
				if n >= 0 {
					t.Fatalf("ambiguous move returned %q", buf)
				}
				return
			}
			if n != 3 || string(buf) != "old" {
				t.Fatalf("old handle returned %q n=%d", buf, n)
			}
			if m.Getattr(old, &held, fh) != 0 || m.Getattr(old, &current, 0) != 0 || held.Ino != 101 || current.Ino != 111 || held.DriverIno == current.DriverIno {
				t.Fatalf("held %+v current %+v", held, current)
			}
			if m.Read(old, buf, 0, 0) != 3 || string(buf) != "new" {
				t.Fatalf("new occupant: %q", buf)
			}
		})
	}
}

type stampedSequence struct {
	*fakeCaller
	stamp string
}

func (b *stampedSequence) ReadStamped(p string, off int64, n int) ([]byte, string, error) {
	d, e := b.Read(p, off, n)
	return d, b.stamp, e
}

func TestSequentialReadRejectsReplacement(t *testing.T) {
	for _, mode := range []string{"watch", "before watch", "duplicate event"} {
		t.Run(mode, func(t *testing.T) {
			const p = "/owner/S/file"
			const unit = 256 << 10
			const size = 4 * unit
			f := &stampedSequence{newFakeCaller(), "stat:1:a:100000:1:1"}
			f.addFile(p, size)
			f.data[p] = bytes.Repeat([]byte("a"), size)
			opts := DefaultOptions()
			opts.ChunkSize = unit
			opts.SmallFilePrefetch = 0
			m := New(f, opts)
			// Force a real second sample even if read-ahead is enabled.
			for len(m.prefetchTokens) < cap(m.prefetchTokens) {
				m.prefetchTokens <- struct{}{}
			}
			fh, c := m.Open(p, OReadOnly)
			if c != 0 {
				t.Fatal(c)
			}
			defer m.Release(p, fh)
			buf := make([]byte, unit)
			if n := m.Read(p, buf, 0, fh); n != unit || buf[0] != 'a' {
				t.Fatal(n)
			}
			if mode != "duplicate event" {
				f.stamp = "stat:1:b:100000:1:2"
				f.data[p] = bytes.Repeat([]byte("b"), size)
			}
			if mode != "before watch" {
				m.applyEvent(Batch{Nodes: []node.Node{{Path: p, Size: size}}})
			}
			n := m.Read(p, buf, unit, fh)
			if mode == "duplicate event" {
				if n != unit {
					t.Fatal(n)
				}
				return
			}
			if n >= 0 {
				t.Fatalf("mixed sequential read succeeded n=%d first=%c", n, buf[0])
			}
			if n = m.Read(p, buf, unit, fh); n >= 0 {
				t.Fatal("retry admitted a different version")
			}
			if n = m.Read(p, buf, 0, fh); n != unit || buf[0] != 'b' {
				t.Fatal("cannot restart", n)
			}
		})
	}
}

func TestDirectoryRenameMovesOnlyDescendantEditBases(t *testing.T) {
	f := &boundaryBackend{}
	f.nodes = []node.Node{{Path: "/owner/S/old", Kind: node.KindDir}}
	m := New(f, DefaultOptions())
	defer m.Close()
	const old = "/owner/S/old"
	const dst = "/owner/S/new"
	m.editBases.Add(dst+"/file", "prior occupant")
	m.editBases.Add(old+"/file", "original")
	m.editBases.Add(old+"/sub/file", "nested")
	m.editBases.Add(old+"er/file", "sibling")
	if c := m.Rename(old, dst); c != 0 {
		t.Fatal(c)
	}
	for path, want := range map[string]string{dst + "/file": "original", dst + "/sub/file": "nested", old + "er/file": "sibling"} {
		if got, ok := m.editBases.Peek(path); !ok || got != want {
			t.Errorf("base for %s: %q, want %q", path, got, want)
		}
	}
	if m.editBases.Len() != 3 {
		t.Errorf("stale entries on reused path: %v", m.editBases.Keys())
	}
}

func TestSplitReadUsesOnlyDeliveredRanges(t *testing.T) {
	const p = "/owner/S/file"
	const unit = cacheBlock
	f := &stampedSequence{newFakeCaller(), "first"}
	f.addFile(p, 3*unit)
	f.data[p] = bytes.Repeat([]byte("a"), 3*unit)
	opts := DefaultOptions()
	opts.ChunkSize = unit
	opts.SmallFilePrefetch = 0
	m := New(f, opts)
	defer m.Close()
	for len(m.prefetchTokens) < cap(m.prefetchTokens) {
		m.prefetchTokens <- struct{}{}
	}
	read := func(off int64) {
		t.Helper()
		fh, c := m.Open(p, OReadOnly)
		if c != 0 {
			t.Fatal(c)
		}
		defer m.Release(p, fh)
		if n := m.read(p, make([]byte, unit), off, fh, true); n != unit {
			t.Fatal(n)
		}
	}
	read(0)
	m.cache.invalidate(p)
	f.data[p] = bytes.Repeat([]byte("b"), 3*unit)
	f.stamp = "second"
	read(2 * unit)
	read(unit)
	if _, ok := m.editBases.Peek(p); ok {
		t.Fatal("mixed generations became a complete read")
	}
	read(0)
	if got, _ := m.editBases.Peek(p); got != contentRevision(f.data[p]) {
		t.Fatalf("out-of-order digest %q", got)
	}
}
