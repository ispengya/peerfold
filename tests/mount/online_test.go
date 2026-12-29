package mount

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/server"
	"github.com/ispengya/peerfold/internal/viewer"
)

// startFederation brings up a real server and mounts a viewer connection over
// it, so the join/leave path is exercised through the viewer's actual path
// translation rather than through the fake Caller.
func startFederation(t *testing.T) (*server.Server, string, *Mount) {
	t.Helper()
	s := server.New("127.0.0.1:0")
	if s.Addr() == nil {
		t.Fatalf("server did not bind: %v", s.Err())
	}
	go func() {
		if err := s.Serve(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Errorf("Serve: %v", err)
		}
	}()
	t.Cleanup(func() { _ = s.Close() })

	v, err := viewer.DialMount(s.Addr().String(), "mnt", "/tmp/peerfold-test")
	if err != nil {
		t.Fatalf("DialMount: %v", err)
	}
	m := New(NewViewerCaller(v), DefaultOptions())
	m.StartWatch()
	t.Cleanup(func() {
		m.StopWatch()
		_ = v.Close()
	})
	return s, s.Addr().String(), m
}

func TestMountWaitsForCompleteInitialUpload(t *testing.T) {
	s, addr, existing := startFederation(t)
	if err := existing.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "last"), []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	sh, err := client.NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	paused := make(chan struct{})
	c, err := client.Dial(client.Options{Server: addr, Name: "owner", Shares: sh, Batch: 1, OnBatch: func(n int) {
		if n == 1 {
			close(paused)
			<-release
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	upload := make(chan error, 1)
	go func() { upload <- c.UploadTree() }()
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	select {
	case <-paused:
	case <-time.After(3 * time.Second):
		t.Fatal("upload never paused")
	}
	waitFor(t, 3*time.Second, func() bool { return s.Index().Len() == 1 }, "batch missing")
	if nodes, err := s.Query().List("", ""); err != nil || len(nodes) != 0 {
		t.Fatalf("partial root %v %v", nodes, err)
	}
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	m := New(NewViewerCaller(v), DefaultOptions())
	defer m.Close()
	if err := m.SyncMetadata(); !errors.Is(err, viewer.ErrInitializing) {
		t.Fatalf("partial snapshot accepted: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := syncInitialMetadata(ctx, m); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	resume()
	if err := <-upload; err != nil {
		t.Fatal(err)
	}
	if err := syncInitialMetadata(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	for _, view := range []*Mount{existing, m} {
		waitFor(t, 3*time.Second, func() bool { return view.Getattr("/owner/S/last", &Stat{}, 0) == 0 }, "tree never published")
	}
}

// joinClient connects a supplier with one empty share and waits for the join
// event to reach the mount.
func joinClient(t *testing.T, addr, name string, m *Mount) *client.Client {
	t.Helper()
	sh, err := client.NewShares([]string{"Documents=" + t.TempDir()}, nil)
	if err != nil {
		t.Fatalf("NewShares: %v", err)
	}
	c, err := client.Dial(client.Options{Server: addr, Name: name, Shares: sh})
	if err != nil {
		t.Fatalf("Dial(%s): %v", name, err)
	}
	if err := c.UploadTree(); err != nil {
		_ = c.Close()
		t.Fatalf("UploadTree(%s): %v", name, err)
	}
	waitFor(t, 5*time.Second, func() bool {
		var st Stat
		return m.Getattr("/"+name, &st, 0) == 0 && st.Mode&modeDir != 0
	}, "the mount did not learn about client "+name)
	return c
}

// TestAClientComingOnlineAfterTheMountIsVisible walks the exact sequence the
// feature is for: the mount is already up, a client connects, the mount sees it,
// the client leaves, and a different client connects afterwards. The mount must
// survive the empty gap and show the second client.
func TestAClientComingOnlineAfterTheMountIsVisible(t *testing.T) {
	s, addr, m := startFederation(t)

	released := make(chan struct{})
	m.SetHooks(Hooks{GiveUp: func() { close(released) }})

	first := joinClient(t, addr, "alice", m)
	if code := m.Getattr("/alice", &Stat{}, 0); code != 0 {
		t.Fatalf("lookup(/alice) = %d, want a directory", code)
	}

	if err := first.Shutdown(2 * time.Second); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	waitFor(t, 5*time.Second, func() bool {
		return m.Getattr("/alice", &Stat{}, 0) == -ENOENT
	}, "the mount did not learn that alice left")
	if code := m.Getattr("/alice", &Stat{}, 0); code != -ENOENT {
		t.Fatalf("lookup(/alice) = %d after the client left, want ENOENT", code)
	}
	if len(s.Registry().Live()) != 0 {
		t.Fatalf("registry still has clients: %v", s.Registry().Live())
	}

	// The last owner has left. The mount must still be there, or the second
	// client could never appear.
	select {
	case <-released:
		t.Fatal("the mount released itself when the last client left")
	case <-time.After(200 * time.Millisecond):
	}

	second := joinClient(t, addr, "bob", m)
	defer second.Close()
	if code := m.Getattr("/bob", &Stat{}, 0); code != 0 {
		t.Fatalf("lookup(/bob) = %d, want a directory", code)
	}
}
