package client

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

func TestWatcherCloseCancelsLiveReconciliation(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "file"), []byte("data"), 0600)
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	w, err := newWatch(sh, func([]node.Node) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	var once sync.Once
	w.sh.progress = func() {
		once.Do(func() { close(entered) })
		<-w.context.Done()
	}
	// Trigger reconciliation deterministically without relying on disk timing.
	w.fsw.Errors = make(chan error, 1)
	w.fsw.Errors <- fsnotify.ErrEventOverflow
	w.start()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("reconciliation did not start")
	}
	done := make(chan error, 1)
	go func() { done <- w.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Close waited for uncanceled directory traversal")
	}
	if w.context.Err() != context.Canceled {
		t.Fatal("watch lifetime still active")
	}
}

func TestClientShutdownBoundsBlockedGoodbyeAndWriter(t *testing.T) {
	for _, blockedWriter := range []bool{false, true} {
		name := "goodbye"
		if blockedWriter {
			name = "previous writer"
		}
		t.Run(name, func(t *testing.T) {
			conn, peer := net.Pipe()
			defer peer.Close()
			c := &Client{conn: conn, pc: proto.NewConn(conn), done: make(chan struct{}), waiting: make(map[uint64]chan proto.Envelope)}
			defer c.Close()
			var writing chan error
			if blockedWriter {
				writing = make(chan error, 1)
				go func() { writing <- c.pc.Send(proto.Envelope{ID: 1, Kind: proto.KindEvent}) }()
			}
			done := make(chan error, 1)
			go func() { done <- c.Shutdown(20 * time.Millisecond) }()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("shutdown blocked while sending goodbye")
			}
			if writing != nil {
				select {
				case <-writing:
				case <-time.After(time.Second):
					t.Fatal("previous writer remained blocked")
				}
			}
		})
	}
}
