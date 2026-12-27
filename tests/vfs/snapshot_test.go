package vfs

import (
	"bytes"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/node"
)

func TestDiskSnapshotReleasesStateLockAndRejectsConcurrentMutation(t *testing.T) {
	f := &boundaryBackend{}
	m := spoolMount(t, f)
	fh := m.newHandleLocked("/owner/S/f", node.KindFile)
	m.files[fh].loaded = true
	body := bytes.Repeat([]byte("A"), 8192)
	m.Write("/owner/S/f", body, 0, fh)
	entered, resume := make(chan struct{}), make(chan struct{})
	m.beforeSnapshotCopy = func() { close(entered); <-resume }
	done := make(chan int, 1)
	go func() { done <- m.Flush("/owner/S/f", fh) }()
	<-entered
	write := make(chan int, 1)
	go func() { write <- m.Write("/owner/S/f", []byte("B"), 0, fh) }()
	select {
	case n := <-write:
		if n != 1 {
			t.Fatal(n)
		}
	case <-time.After(time.Second):
		close(resume)
		<-done
		t.Fatal("snapshot copy held global state lock")
	}
	close(resume)
	if c := <-done; c != -EIO {
		t.Fatalf("changed snapshot published: %d", c)
	}
	if f.puts != 0 {
		t.Fatal("mixed snapshot reached owner")
	}
	m.beforeSnapshotCopy = nil
	if c := m.Flush("/owner/S/f", fh); c != 0 {
		t.Fatal(c)
	}
	if f.body[0] != 'B' || f.body[1] != 'A' {
		t.Fatal("retry lost buffered edits")
	}
}

func TestDiskSnapshotRejectsConcurrentTruncateAndClose(t *testing.T) {
	for _, closing := range []bool{false, true} {
		t.Run(map[bool]string{false: "truncate", true: "close"}[closing], func(t *testing.T) {
			f := &boundaryBackend{}
			m := spoolMount(t, f)
			fh := m.newHandleLocked("/owner/S/f", node.KindFile)
			m.files[fh].loaded = true
			m.Write("/owner/S/f", bytes.Repeat([]byte("A"), 8192), 0, fh)
			entered, resume := make(chan struct{}), make(chan struct{})
			m.beforeSnapshotCopy = func() { close(entered); <-resume }
			done := make(chan int, 1)
			go func() { done <- m.Flush("/owner/S/f", fh) }()
			<-entered
			if closing {
				m.mu.Lock()
				m.closeHandle(fh)
				m.mu.Unlock()
			} else {
				if c := m.Truncate("/owner/S/f", 4096, fh); c != 0 {
					t.Fatal(c)
				}
			}
			close(resume)
			if c := <-done; c != -EIO {
				t.Fatalf("invalidated snapshot accepted: %d", c)
			}
			if f.puts != 0 {
				t.Fatal("stale snapshot uploaded")
			}
		})
	}
}
