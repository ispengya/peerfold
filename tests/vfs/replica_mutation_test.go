package vfs

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/node"
)

// The watcher and the RPC response travel on separate connections.
type earlyRename struct {
	*snapshotFake
	beforeReply func()
}

func (f *earlyRename) Rename(a, b string) error {
	f.beforeReply()
	return nil
}

func TestReplicaRenameDeliveryOrder(t *testing.T) {
	for _, early := range []bool{true, false} {
		t.Run(fmt.Sprintf("eventFirst=%t", early), func(t *testing.T) {
			f := &earlyRename{snapshotFake: &snapshotFake{fakeCaller: newFakeCaller(), seq: 1, nodes: []node.Node{
				{Path: "owner", Kind: node.KindDir}, {Path: "owner/S", Kind: node.KindDir}, {Path: "owner/S/src", Kind: node.KindDir}, {Path: "owner/S/src/file", Size: 1},
			}}}
			m := New(f, DefaultOptions())
			if err := m.SyncMetadata(); err != nil {
				t.Fatal(err)
			}
			m.applyEvent(Batch{Seq: 2, Nodes: []node.Node{{Path: "owner/S/src/file", Size: 2}}})
			moved := Batch{Seq: 3, Nodes: []node.Node{{Path: "owner/S/src", Kind: node.KindDeleted}, {Path: "owner/S/dst", Kind: node.KindDeleted}, {Path: "owner/S/dst", Kind: node.KindDir, Ino: 42}, {Path: "owner/S/dst/file", Size: 2}}}
			f.beforeReply = func() {
				if early {
					m.applyEvent(moved)
				}
			}
			if c := m.Rename("/owner/S/src", "/owner/S/dst"); c != 0 {
				t.Fatal(c)
			}
			verify := func() {
				var st Stat
				if c := m.Getattr("/owner/S/src/file", &st, 0); c != -ENOENT {
					t.Errorf("old child remains: %d", c)
				}
				items, _, err := m.listDir("/owner/S/dst")
				if err != nil || len(items) != 1 || items[0].Size != 2 {
					t.Errorf("lost destination children: %+v %v", items, err)
				}
			}
			verify()
			if !early {
				m.applyEvent(moved)
				verify()
			}
			var st Stat
			if c := m.Getattr("/owner/S/dst", &st, 0); c != 0 || st.Ino != 42 {
				t.Fatalf("owner attributes lost: %d %+v", c, st)
			}
		})
	}
}

func TestReplicaDeletedOpenFileStaysAbsent(t *testing.T) {
	f := &snapshotFake{fakeCaller: newFakeCaller(), seq: 1, nodes: []node.Node{{Path: "owner", Kind: node.KindDir}, {Path: "owner/file", Size: 3}}}
	m := New(f, DefaultOptions())
	fh, c := m.Open("/owner/file", OReadOnly)
	if c != 0 {
		t.Fatal(c)
	}
	defer m.Release("/owner/file", fh)
	m.applyEvent(Batch{Seq: 2, Nodes: []node.Node{{Path: "owner/file", Kind: node.KindDeleted}}})
	var st Stat
	if c := m.Getattr("/owner/file", &st, 0); c != -ENOENT {
		t.Errorf("open descriptor resurrected deleted name: %d %+v", c, st)
	}
}

func BenchmarkReplicaFileRename(b *testing.B) {
	for _, count := range []int{10000, 100000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			f := &earlyRename{snapshotFake: &snapshotFake{fakeCaller: newFakeCaller(), seq: 1, nodes: []node.Node{{Path: "owner", Kind: node.KindDir}, {Path: "owner/S", Kind: node.KindDir}, {Path: "owner/S/a", Size: 1}}}, beforeReply: func() {}}
			for i := 0; i < count; i++ {
				f.nodes = append(f.nodes, node.Node{Path: fmt.Sprintf("owner/S/f%d", i)})
			}
			m := New(f, DefaultOptions())
			if err := m.SyncMetadata(); err != nil {
				b.Fatal(err)
			}
			a, z := "/owner/S/a", "/owner/S/b"
			b.ReportAllocs()
			for b.Loop() {
				if c := m.Rename(a, z); c != 0 {
					b.Fatal(c)
				}
				a, z = z, a
			}
		})
	}
}

func TestReconnectFencesPendingStateBeforeServing(t *testing.T) {
	opts := DefaultOptions()
	opts.RecoveryDir = t.TempDir()
	m := New(newFakeCaller(), opts)
	p := "/owner/S/lost"
	m.pendingPaths[p] = node.KindFile
	m.pendingContent[p] = []byte("old")
	m.pendingUploaded[p] = 3
	m.setDisconnected(true)
	m.namespaceMu.Lock()
	done := make(chan struct{})
	go func() { m.adopt(&snapshotFake{fakeCaller: newFakeCaller(), seq: 1}); close(done) }()
	// A namespace operation can still resolve metadata while adopt waits for it.
	select {
	case <-done:
		t.Fatal("new session published during namespace operation")
	case <-time.After(20 * time.Millisecond):
	}
	if !m.metadataSync.TryLock() {
		m.namespaceMu.Unlock()
		t.Fatal("reconnect inverted namespace and snapshot locks")
	}
	m.metadataSync.Unlock()
	m.namespaceMu.Unlock()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("reconnect blocked")
	}
	defer m.StopWatch()
	if c := m.Getattr(p, &Stat{}, 0); c != -ENOENT {
		t.Fatalf("stale name survived reconnect: %d", c)
	}
	if _, ok := m.pendingContentSnapshot(p); ok {
		t.Fatal("stale bytes survived reconnect")
	}
}

func TestReplicaRejectsRegressingSnapshot(t *testing.T) {
	f := &snapshotFake{fakeCaller: newFakeCaller(), seq: 5, nodes: []node.Node{{Path: "owner", Kind: node.KindDir}}}
	m := New(f, DefaultOptions())
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	m.applyEvent(Batch{Seq: 4, Resync: true})
	if m.stale() {
		t.Fatal("obsolete reset invalidated newer snapshot")
	}
	m.applyEvent(Batch{Seq: 7, Resync: true})
	if err := m.SyncMetadata(); err == nil || !m.stale() {
		t.Fatal("accepted stale snapshot")
	}
	f.seq = 7
	if err := m.SyncMetadata(); err != nil || m.stale() {
		t.Fatal(err)
	}
}

func TestRetiredWriterCannotModifyRecreatedName(t *testing.T) {
	f := &acknowledgedBackend{}
	f.body = []byte("replacement")
	p := "/owner/S/file"
	f.nodes = []node.Node{{Path: p, Size: 11}}
	m := New(f, DefaultOptions())
	fh := m.newHandleLocked(p, node.KindFile)
	m.closeHandle(fh)
	if n := m.Read(p, make([]byte, 1), 0, fh); n != -EBADF {
		t.Fatalf("stale read accepted: %d", n)
	}
	if n := m.Write(p, []byte("X"), 0, fh); n != -EBADF {
		t.Fatalf("stale write accepted: %d", n)
	}
	if c := m.Truncate(p, 0, fh); c != -EBADF {
		t.Fatalf("stale truncate accepted: %d", c)
	}
	if f.puts != 0 || string(f.body) != "replacement" {
		t.Fatal("recreated name modified")
	}
}

func TestReplicaFileReplacementRetiresDescendantEvents(t *testing.T) {
	f := &snapshotFake{fakeCaller: newFakeCaller(), seq: 1, nodes: []node.Node{{Path: "owner", Kind: node.KindDir}, {Path: "owner/dir", Kind: node.KindDir}}}
	m := New(f, DefaultOptions())
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	m.applyEvent(Batch{Seq: 2, Nodes: []node.Node{{Path: "owner/dir/child", Size: 1}}})
	m.applyEvent(Batch{Seq: 3, Nodes: []node.Node{{Path: "owner/dir", Size: 4}, {Path: "owner/dir/late", Size: 1}}})
	m.applyEvent(Batch{Seq: 4, Nodes: []node.Node{{Path: "owner/dir", Kind: node.KindDir}}})
	for _, p := range []string{"child", "late"} {
		var st Stat
		if c := m.Getattr("/owner/dir/"+p, &st, 0); c != -ENOENT {
			t.Errorf("stale %s: %d", p, c)
		}
	}
}

func TestReplicaGapRetiresAcknowledgedOverlaysBeforeNotify(t *testing.T) {
	f := &snapshotFake{fakeCaller: newFakeCaller(), seq: 1, nodes: []node.Node{{Path: "owner", Kind: node.KindDir}}}
	m := New(f, DefaultOptions())
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	m.pendingPaths["/owner/alias"] = node.KindFile
	m.pendingUploaded["/owner/alias"] = 4
	m.pendingPaths["/owner/unsaved"] = node.KindFile
	m.handed["/owner/alias"] = struct{}{}
	f.seq = 3
	called := false
	m.invalidatePath = func(string) bool {
		called = true
		var st Stat
		if c := m.Getattr("/owner/alias", &st, 0); c != -ENOENT {
			t.Errorf("stale alias: %d", c)
		}
		return true
	}
	m.applyEvent(Batch{Seq: 3, Resync: true})
	if _, ok := m.pendingPaths["/owner/unsaved"]; !ok || !called {
		t.Fatalf("uncommitted name lost or missing notification: %v, %v", m.pendingPaths, called)
	}
}

type changingReadBackend struct {
	*fakeCaller
	afterFirst func()
}

func (b *changingReadBackend) Read(p string, off int64, n int) ([]byte, error) {
	body, err := b.fakeCaller.Read(p, off, n)
	if off == 0 && b.afterFirst != nil {
		hook := b.afterFirst
		b.afterFirst = nil
		hook()
	}
	return body, err
}

func TestReadCannotCombineChunksAcrossInvalidation(t *testing.T) {
	for _, mode := range []string{"open", "path", "noHandle"} {
		t.Run(mode, func(t *testing.T) {
			f := &changingReadBackend{fakeCaller: newFakeCaller()}
			opts := DefaultOptions()
			opts.ReadConcurrency = 1
			m := New(f, opts)
			const p = "/owner/S/file"
			size := 2 * m.readChunk()
			f.addFile(p, size)
			f.data[p] = bytes.Repeat([]byte("a"), size)
			var fh uint64
			switch mode {
			case "noHandle":
				fh = noHandle
			case "open":
				var c int
				fh, c = m.Open(p, OReadOnly)
				if c != 0 {
					t.Fatal(c)
				}
				defer m.Release(p, fh)
			}
			next := bytes.Repeat([]byte("b"), size)
			f.afterFirst = func() {
				f.data[p] = next
				m.applyEvent(Batch{Nodes: []node.Node{{Path: p, Size: int64(size), Mtime: 2}}})
			}
			buf := make([]byte, size)
			if n := m.Read(p, buf, 0, fh); n != size || !bytes.Equal(buf, next) {
				t.Fatalf("mixed versions: n=%d first=%c last=%c", n, buf[0], buf[size-1])
			}
		})
	}
}

type unstableReadBackend struct{ *fakeCaller }

func (b *unstableReadBackend) ReadStamped(p string, off int64, n int) ([]byte, string, error) {
	data, err := b.Read(p, off, n)
	if off == 0 {
		return data, "first", err
	}
	return data, "second", err
}

func TestReadNeverReturnsUnstableRange(t *testing.T) {
	f := &unstableReadBackend{newFakeCaller()}
	m := New(f, DefaultOptions())
	const p = "/owner/S/file"
	size := 2 * m.readChunk()
	f.addFile(p, size)
	f.data[p] = bytes.Repeat([]byte("a"), size)
	if n := m.Read(p, make([]byte, size), 0, noHandle); n != -EIO {
		t.Fatalf("unstable read returned %d", n)
	}
}
