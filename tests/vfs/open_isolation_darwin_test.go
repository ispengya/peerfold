package vfs

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/node"
)

type blockedMetadata struct {
	*snapshotFake
	started, release chan struct{}
	once             sync.Once
	calls            atomic.Int32
}

func (b *blockedMetadata) Metadata(p string) (node.Node, error) {
	if p == "/owner/S/slow" {
		b.calls.Add(1)
		b.once.Do(func() { close(b.started); <-b.release })
		return node.Node{Path: p, Size: 2, Ino: 11}, nil
	}
	return node.Node{Path: p, Size: 4, Ino: 12}, nil
}

func newBlockedMetadata() *blockedMetadata {
	return &blockedMetadata{
		snapshotFake: &snapshotFake{fakeCaller: newFakeCaller(), seq: 1, nodes: []node.Node{
			{Path: "owner", Kind: node.KindDir}, {Path: "owner/S", Kind: node.KindDir},
			{Path: "owner/S/slow", Size: 1, Ino: 11}, {Path: "owner/S/fast", Size: 1, Ino: 12},
		}},
		started: make(chan struct{}), release: make(chan struct{}),
	}
}

func TestSlowMetadataIsolation(t *testing.T) {
	for _, mode := range []string{"open", "mutation"} {
		t.Run(mode, func(t *testing.T) {
			b := newBlockedMetadata()
			m := New(b, DefaultOptions())
			if err := m.SyncMetadata(); err != nil {
				t.Fatal(err)
			}
			release := sync.OnceFunc(func() { close(b.release) })
			defer release()
			const p = "/owner/S/slow"
			done := make(chan int, 1)
			go func() {
				if mode == "mutation" {
					m.refreshMetadataAfterMutation(p)
					done <- 0
				} else {
					done <- m.RevalidateOpen(p)
				}
			}()
			<-b.started
			advanced := make(chan bool, 1)
			go func() {
				m.applyEvent(Batch{Seq: 2, Nodes: []node.Node{{Path: p, Size: 9, Ino: 99}}})
				var st Stat
				advanced <- m.RevalidateOpen("/owner/S/fast") == 0 && m.Getattr("/owner/S/fast", &st, 0) == 0 && st.Size == 4
			}()
			select {
			case ok := <-advanced:
				if !ok {
					t.Fatal("independent open or lookup failed")
				}
			case <-time.After(time.Second):
				t.Fatal("remote metadata blocked unrelated open, lookup or watch")
			}
			release()
			<-done
			var st Stat
			if m.Getattr(p, &st, 0) != 0 || st.Ino != 99 || st.Size != 9 {
				t.Fatalf("late metadata overwrote watch: %+v", st)
			}
		})
	}
}

func TestOpenDeadlineSharesAndRetiresProbe(t *testing.T) {
	b := newBlockedMetadata()
	m := New(b, DefaultOptions())
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(func() { close(b.release) })
	defer release()
	const p = "/owner/S/slow"
	done := make(chan int, 8)
	for range cap(done) {
		go func() { done <- m.RevalidateOpen(p) }()
	}
	for range cap(done) {
		if c := <-done; c != -EIO {
			t.Fatalf("timeout returned %d", c)
		}
	}
	if c := m.RevalidateOpen(p); c != -EIO || b.calls.Load() != 1 {
		t.Fatalf("retry code=%d calls=%d", c, b.calls.Load())
	}
	release()
	deadline := time.Now().Add(time.Second)
	for {
		m.mu.Lock()
		_, running := m.metadataFlights[p]
		m.mu.Unlock()
		if !running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("probe leaked")
		}
		time.Sleep(time.Millisecond)
	}
	var st Stat
	if m.Getattr(p, &st, 0) != 0 || st.Size != 1 {
		t.Fatal("expired sample installed")
	}
	if m.RevalidateOpen(p) != 0 || m.Getattr(p, &st, 0) != 0 || st.Size != 2 || b.calls.Load() != 2 {
		t.Fatal("fresh OPEN failed")
	}
}

func TestOpenRejectsPreviousSession(t *testing.T) {
	b := newBlockedMetadata()
	m := New(b, DefaultOptions())
	if err := m.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	const p = "/owner/S/slow"
	done := make(chan int, 1)
	go func() { done <- m.RevalidateOpen(p) }()
	<-b.started
	m.setDisconnected(true)
	m.setDisconnected(false)
	close(b.release)
	if c := <-done; c != -EIO {
		t.Fatal(c)
	}
	var st Stat
	if m.Getattr(p, &st, 0) != 0 || st.Size != 1 {
		t.Fatal("previous session overwrote replica")
	}
}
