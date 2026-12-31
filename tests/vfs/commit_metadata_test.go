package vfs

import (
	"io"
	"testing"

	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

type acknowledgedBackend struct{ boundaryBackend }

func (f *acknowledgedBackend) Revision(path string) (string, error) {
	return proto.ContentRevision(f.body), nil
}
func (f *acknowledgedBackend) PutConditional(path string, r io.Reader, durable bool, expected string) error {
	return f.Put(path, r, durable)
}
func (f *acknowledgedBackend) PutConditionalResult(path string, r io.Reader, durable bool, expected string, owner uint64) (proto.NodeJSON, error) {
	err := f.Put(path, r, durable)
	return proto.NodeJSON{Path: path, Size: int64(len(f.body)), Mtime: 200, Mode: 0600, Nlink: 1}, err
}
func TestDelayedEmptyCreateEventCannotUndoAcknowledgedSave(t *testing.T) {
	f := &acknowledgedBackend{}
	m := New(f, DefaultOptions())
	path := "/owner/S/package.json"
	fh := m.newHandleLocked(path, node.KindFile)
	h := m.files[fh]
	h.loaded = true
	h.revisionKnown = true
	h.revision = proto.ContentRevision(nil)
	if n := m.Write(path, []byte("{\"name\":\"fixture\"}"), 0, fh); n != 18 {
		t.Fatal(n)
	}
	if c := m.Flush(path, fh); c != 0 {
		t.Fatal(c)
	}
	m.applyEvent(Batch{Seq: 1, Nodes: []node.Node{{Path: path, Kind: node.KindFile, Size: 0, Mtime: 100}}})
	var st Stat
	if c := m.Getattr(path, &st, fh); c != 0 || st.Size != 18 {
		t.Fatalf("old event undid saved attributes: %d %+v", c, st)
	}
	if c := m.Release(path, fh); c != 0 {
		t.Fatal(c)
	}
	m.applyEvent(Batch{Seq: 2, Nodes: []node.Node{{Path: path, Kind: node.KindFile, Size: 18, Mtime: 200}}})
	if len(m.localCommits) != 0 {
		t.Fatal("acknowledged overlay retained after matching watcher event")
	}
	m.applyEvent(Batch{Seq: 3, Nodes: []node.Node{{Path: path, Kind: node.KindFile, Size: 4, Mtime: 201}}})
	if c := m.Getattr(path, &st, 0); c != 0 || st.Size != 4 {
		t.Fatalf("new owner change hidden: %d %+v", c, st)
	}
}

type legacyAppendBackend struct{ acknowledgedBackend }

func (f *legacyAppendBackend) AppendConditional(path string, r io.Reader, durable bool, expected, result string, owner uint64) (proto.NodeJSON, bool, error) {
	_, err := io.Copy(io.Discard, r)
	return proto.NodeJSON{}, false, err
}
func TestAppendFallbackSendsCompleteSnapshot(t *testing.T) {
	f := &legacyAppendBackend{}
	m := New(f, DefaultOptions())
	defer m.Close()
	const path = "/owner/S/f"
	fh := m.newHandleLocked(path, node.KindFile)
	h := m.files[fh]
	original := make([]byte, 4096)
	original[0] = 'A'
	h.writes[0] = original
	h.loaded = true
	h.size = int64(len(original))
	h.contentSize = h.size
	h.revision = proto.ContentRevision(original)
	h.revisionKnown = true
	if n := m.Write(path, []byte("x"), 4096, fh); n != 1 {
		t.Fatal(n)
	}
	if code := m.Fsync(path, false, fh); code != 0 {
		t.Fatal(code)
	}
	if len(f.body) != 4097 || f.body[0] != 'A' || f.body[4096] != 'x' || m.IOStats().AppendBytesSaved != 0 {
		t.Fatalf("bad fallback, bytes=%d", len(f.body))
	}
}
