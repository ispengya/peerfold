package vfs

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/node"
)

type snapshotFake struct {
	*fakeCaller
	snapshotMu     sync.Mutex
	nodes          []node.Node
	seq            uint64
	snapshots      int
	duringSnapshot func()
}

func (f *snapshotFake) Snapshot() ([]node.Node, uint64, error) {
	f.snapshotMu.Lock()
	defer f.snapshotMu.Unlock()
	f.snapshots++
	nodes := append([]node.Node(nil), f.nodes...)
	seq := f.seq
	if f.duringSnapshot != nil {
		f.duringSnapshot()
	}
	return nodes, seq, nil
}

func TestLegacyOwnerGitHidden(t *testing.T) {
	f := &snapshotFake{fakeCaller: newFakeCaller(), seq: 1, nodes: []node.Node{
		{Path: "owner", Kind: node.KindDir}, {Path: "owner/S", Kind: node.KindDir},
		{Path: "owner/S/.git", Kind: node.KindDir}, {Path: "owner/S/.git/index", Size: 32},
		{Path: "owner/S/.gitignore", Size: 1},
	}}
	m := New(f, DefaultOptions())
	defer m.Close()
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	m.applyEvent(Batch{Seq: 2, Nodes: []node.Node{{Path: "owner/S/.Git", Size: 10}}})
	m.applyEvent(Batch{Seq: 3, Nodes: []node.Node{{Path: "owner/S/.git/HEAD", Size: 30}, {Path: "owner/S/.gitignore", Size: 4}}})
	children, _, err := m.listDir("/owner/S")
	if err != nil || len(children) != 1 || children[0].Path != "/owner/S/.gitignore" || children[0].Size != 4 || f.snapshots != 1 {
		t.Fatalf("listing after hidden event: %+v, %v", children, err)
	}
	for _, p := range []string{"/owner/S/.git", "/owner/S/.git/index", "/owner/S/.Git"} {
		if code := m.Getattr(p, &Stat{}, 0); code != -ENOENT {
			t.Errorf("stat %s: %d", p, code)
		}
		if _, code := m.Create(p, 0644, OReadWrite); code != -ENOENT {
			t.Errorf("create %s: %d", p, code)
		}
	}
	if m.Mkdir("/owner/S/.git", 0755) != -ENOENT || m.Rename("/owner/S/.gitignore", "/owner/S/.git") != -ENOENT {
		t.Fatal("mounted namespace allowed Git metadata")
	}
}

func TestMetadataReplicaWalkNeedsNoDirectoryRPC(t *testing.T) {
	f := &snapshotFake{fakeCaller: newFakeCaller(), seq: 7}
	f.nodes = append(f.nodes, node.Node{Path: "owner", Kind: node.KindDir}, node.Node{Path: "owner/S", Kind: node.KindDir})
	for i := 0; i < 5000; i++ {
		dir := fmt.Sprintf("owner/S/d%d", i)
		f.nodes = append(f.nodes, node.Node{Path: dir, Kind: node.KindDir}, node.Node{Path: dir + "/file", Kind: node.KindFile, Size: 42, Mode: 0644, Ino: uint64(i + 100), Ctime: 222, Uid: 123, Gid: 456})
	}
	opts := DefaultOptions()
	opts.ListingTimeout = time.Nanosecond // replica must outlive both TTL and 4096-dir cap
	m := New(f, opts)
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	for pass := 0; pass < 2; pass++ {
		for i := 0; i < 5000; i++ {
			p := fmt.Sprintf("/owner/S/d%d", i)
			var st Stat
			if c := m.Getattr(p+"/file", &st, 0); c != 0 || st.Size != 42 || st.Mode&0100 != 0 || st.Ino != uint64(i+100) || st.Ctime != 222 || st.Uid != 123 || st.Gid != 456 {
				t.Fatalf("stat %s: %d %+v", p, c, st)
			}
			count := 0
			if c := m.Readdir(p, func(name string, _ *Stat, _ int64) bool { count++; return true }, 0, noHandle); c != 0 || count != 3 {
				t.Fatalf("readdir %s: %d count=%d", p, c, count)
			}
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) != 0 {
		t.Fatalf("metadata walk made RPCs: %v", f.calls)
	}
	if f.snapshots != 1 {
		t.Fatal(f.snapshots)
	}
	if stats := m.IOStats(); stats.MetadataSnapshots != 1 || stats.DirectoryRPCs != 0 || stats.ContentRPCs != 0 {
		t.Fatalf("unexpected network IO: %+v", stats)
	}
	t.Logf("10000 file stats and 10000 directory enumerations: %s; snapshots=1 list/content RPCs=0", time.Since(started))
}

func TestMetadataSnapshotBoundaryAndGapRepair(t *testing.T) {
	f := &snapshotFake{fakeCaller: newFakeCaller(), seq: 10, nodes: []node.Node{{Path: "owner", Kind: node.KindDir}, {Path: "owner/S", Kind: node.KindDir}, {Path: "owner/S/file", Size: 10}}}
	m := New(f, DefaultOptions())
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	m.applyEvent(Batch{Seq: 9, Nodes: []node.Node{{Path: "owner/S/file", Size: 9}}})
	var st Stat
	if c := m.Getattr("/owner/S/file", &st, 0); c != 0 || st.Size != 10 {
		t.Fatalf("obsolete event regressed snapshot: %d %+v", c, st)
	}
	m.applyEvent(Batch{Seq: 11, Nodes: []node.Node{{Path: "owner/S/file", Size: 11}}})
	names, _, err := m.listDir("/owner/S")
	if err != nil || len(names) != 1 || names[0].Size != 11 {
		t.Fatalf("event not in listing: %+v %v", names, err)
	}
	f.snapshotMu.Lock()
	f.seq = 13
	f.nodes[2].Size = 13
	f.nodes = append(f.nodes, node.Node{Path: "owner/S/missed", Size: 12})
	f.snapshotMu.Unlock()
	m.applyEvent(Batch{Seq: 13, Nodes: []node.Node{{Path: "owner/S/file", Size: 13}}})
	if !m.stale() {
		t.Fatal("gap not detected")
	}
	if c := m.Getattr("/owner/S/missed", &st, 0); c != 0 || st.Size != 12 {
		t.Fatalf("missed node not repaired: %d %+v", c, st)
	}
	if m.stale() || f.snapshots != 2 {
		t.Fatalf("resync failed: snapshots=%d stale=%t", f.snapshots, m.stale())
	}
	m.applyEvent(Batch{Resync: true})
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	if f.snapshots != 3 {
		t.Fatal(f.snapshots)
	}
	m.applyEvent(Batch{Seq: 14, Nodes: []node.Node{{Path: "owner/S", Kind: node.KindDeleted}}})
	if c := m.Getattr("/owner/S/file", &st, 0); c != -ENOENT {
		t.Fatalf("deleted subtree revived: %d", c)
	}
}

func TestMetadataEventDuringSnapshotIsReplayed(t *testing.T) {
	f := &snapshotFake{fakeCaller: newFakeCaller(), seq: 5, nodes: []node.Node{{Path: "owner", Kind: node.KindDir}}}
	f.duringSnapshot = func() { f.Watch(); f.watchCh <- Batch{Seq: 6, Nodes: []node.Node{{Path: "owner/new", Size: 6}}} }
	m := New(f, DefaultOptions())
	m.StartWatch()
	defer m.StopWatch()
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		var st Stat
		if m.Getattr("/owner/new", &st, 0) == 0 && st.Size == 6 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("update during snapshot was lost")
}

func TestMetadataDriverInodesSeparateOwnersAndVolumes(t *testing.T) {
	a := statFor(node.Node{Path: "/a/S/file", Ino: 12345, Dev: 1})
	b := statFor(node.Node{Path: "/b/S/file", Ino: 12345, Dev: 1})
	c := statFor(node.Node{Path: "/a/T/file", Ino: 12345, Dev: 2})
	alias := statFor(node.Node{Path: "/a/S/alias", Ino: 12345, Dev: 1})
	if a.DriverIno == b.DriverIno || a.DriverIno == c.DriverIno {
		t.Fatal("owner/volume inode collision")
	}
	if a.DriverIno != alias.DriverIno {
		t.Fatal("hard-link aliases changed identity")
	}
	for _, st := range []Stat{a, b, c, alias} {
		if st.Ino != 12345 || uint32(st.DriverIno) != 12345 {
			t.Fatalf("owner identity/Git index low bits lost: %+v", st)
		}
	}
}

func TestAcknowledgedChtimesCanMoveMtimeBackwards(t *testing.T) {
	f := &snapshotFake{fakeCaller: newFakeCaller(), seq: 10, nodes: []node.Node{{Path: "owner", Kind: node.KindDir}, {Path: "owner/file", Mtime: 100, Ctime: 200}}}
	m := New(f, DefaultOptions())
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	saved := node.Node{Path: "/owner/file", Mtime: 100, Ctime: 200}
	m.localCommits[saved.Path] = saved
	m.events[saved.Path] = saved
	m.applyEvent(Batch{Seq: 11, Nodes: []node.Node{{Path: "owner/file", Mtime: 50, Ctime: 201}}})
	var st Stat
	if c := m.Getattr("/owner/file", &st, 0); c != 0 || st.Mtime != 50 || st.Ctime != 201 {
		t.Fatalf("mtime rollback incorrectly suppressed: %d %+v", c, st)
	}
}

func TestMetadataResyncRefreshesCleanOpenHandle(t *testing.T) {
	f := &snapshotFake{fakeCaller: newFakeCaller(), seq: 1, nodes: []node.Node{{Path: "owner", Kind: node.KindDir}, {Path: "owner/file", Size: 3}}}
	f.fakeCaller.addFile("/owner/file", 3)
	m := New(f, DefaultOptions())
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	fh, code := m.Open("/owner/file", OReadOnly)
	if code != 0 {
		t.Fatal(code)
	}
	f.snapshotMu.Lock()
	f.nodes[1].Size = 8
	f.seq = 3
	f.snapshotMu.Unlock()
	m.applyEvent(Batch{Seq: 3, Nodes: []node.Node{{Path: "owner/other", Size: 1}}})
	// Read must repair a missed event without requiring a preceding stat.
	f.mu.Lock()
	f.data["/owner/file"] = []byte("abcdefgh")
	f.mu.Unlock()
	buf := make([]byte, 5)
	if n := m.Read("/owner/file", buf, 3, fh); n != 5 || string(buf) != "defgh" {
		t.Fatalf("read through stale EOF after gap: n=%d body=%q", n, buf)
	}
	var st Stat
	if code := m.Getattr("/owner/file", &st, fh); code != 0 || st.Size != 8 {
		t.Fatalf("stat after resync: %d %+v", code, st)
	}
	m.mu.Lock()
	size := m.files[fh].size
	m.mu.Unlock()
	if size != 8 {
		t.Fatalf("clean handle still uses stale EOF=%d after metadata resync; stat reports 8", size)
	}
}

func TestMetadataResyncPreservesDirtyHandle(t *testing.T) {
	f := &snapshotFake{fakeCaller: newFakeCaller(), seq: 1, nodes: []node.Node{{Path: "owner", Kind: node.KindDir}, {Path: "owner/file", Size: 3}}}
	f.fakeCaller.addFile("/owner/file", 3)
	m := New(f, DefaultOptions())
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	fh, c := m.Open("/owner/file", OReadWrite)
	if c != 0 {
		t.Fatal(c)
	}
	if n := m.Write("/owner/file", []byte("private"), 0, fh); n != 7 {
		t.Fatal(n)
	}
	f.snapshotMu.Lock()
	f.seq = 3
	f.nodes[1].Size = 8
	f.snapshotMu.Unlock()
	m.applyEvent(Batch{Seq: 3})
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	h := m.files[fh]
	dirty, size := !h.isClean(), h.size
	m.mu.Unlock()
	if !dirty || size != 7 {
		t.Fatalf("resync overwrote unsaved handle: dirty=%t size=%d", dirty, size)
	}
	buf := make([]byte, 7)
	if n := m.Read("/owner/file", buf, 0, fh); n != 7 || string(buf) != "private" {
		t.Fatalf("private content lost: %d %q", n, buf)
	}
}

type borrowedSnapshot struct {
	*snapshotFake
	tail   error
	visits int
}

func (f *borrowedSnapshot) SnapshotBatches(accept func(int, []node.Node)) (uint64, error) {
	batch := make([]node.Node, 1)
	for _, n := range f.nodes {
		batch[0] = n
		accept(0, batch)
		clear(batch)
		f.visits++
	}
	return f.seq, f.tail
}
func TestStreamingReplicaCommitsOnlyCompleteValidatedTree(t *testing.T) {
	f := &borrowedSnapshot{snapshotFake: &snapshotFake{fakeCaller: newFakeCaller(), seq: 8, nodes: []node.Node{{Path: "owner", Kind: node.KindDir}, {Path: "owner/../escape"}, {Path: "/owner/last", Size: 33}}}}
	m := New(f, DefaultOptions())
	defer m.Close()
	if err := m.SyncMetadata(); err == nil || m.replica() != nil || f.visits != 3 {
		t.Fatal("invalid tree accepted or stream not drained", err, f.visits)
	}
	f.nodes[1].Path = "owner/first"
	f.tail = fmt.Errorf("truncated")
	if err := m.SyncMetadata(); err != f.tail || m.replica() != nil {
		t.Fatal("partial tree accepted", err)
	}
	f.tail = nil
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	if m.lastSeq != 8 || m.replica().Len() != 3 {
		t.Fatal(m.lastSeq, m.replica().Len())
	}
	if n, ok := m.replica().Lookup("tree", "owner/last"); !ok || n.Size != 33 {
		t.Fatal(n)
	}
}

func TestResyncRetiresReplacedOwnerButKeepsUnrelatedHandles(t *testing.T) {
	f := &snapshotFake{fakeCaller: newFakeCaller(), seq: 1, nodes: []node.Node{
		{Path: "pc", Kind: node.KindDir, Ino: 1}, {Path: "pc/repo", Kind: node.KindDir, Ino: 2}, {Path: "pc/repo/file", Size: 3},
		{Path: "peer", Kind: node.KindDir, Ino: 3}, {Path: "peer/repo", Kind: node.KindDir, Ino: 4}, {Path: "peer/repo/file", Size: 3},
	}}
	m := New(f, DefaultOptions())
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	retired := ""
	m.SetHooks(Hooks{Withdraw: func(p string) { retired = p }})
	old, c := m.Open("/pc/repo/file", OReadWrite)
	if c != 0 {
		t.Fatal(c)
	}
	other, c := m.Open("/peer/repo/file", OReadOnly)
	if c != 0 {
		t.Fatal(c)
	}
	f.seq = 4
	f.nodes[0].Ino = 5
	m.applyEvent(Batch{Seq: 4, Resync: true})
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	var st Stat
	if retired != "/pc" || m.Getattr("/pc/repo/file", &st, old) == 0 || m.Getattr("/peer/repo/file", &st, other) != 0 {
		t.Fatalf("wrong handles retired: %q", retired)
	}
}
