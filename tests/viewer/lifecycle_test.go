package viewer

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/proto"
)

func TestDialMountContextCancelsHandshake(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, e := ln.Accept()
		if e == nil {
			accepted <- c
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, e := DialMountContext(ctx, ln.Addr().String(), "test", "/mount", DialConfig{}); done <- e }()
	select {
	case c := <-accepted:
		defer c.Close()
	case <-time.After(time.Second):
		t.Fatal("dial was not accepted")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("dial cancellation: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("handshake ignored cancellation")
	}
}

func TestPeerDisconnectClosesWatch(t *testing.T) {
	local, peer := net.Pipe()
	v := &Viewer{conn: local, pc: proto.NewConn(local)}
	defer v.Close()
	events := v.Watch()
	peer.Close()
	select {
	case _, ok := <-events:
		if ok {
			t.Fatal("received an event after peer disconnect")
		}
	case <-time.After(time.Second):
		t.Fatal("watch did not close when peer disconnected")
	}
}

func TestWatchAfterCloseReturnsClosedChannel(t *testing.T) {
	local, peer := net.Pipe()
	defer peer.Close()
	v := &Viewer{conn: local, pc: proto.NewConn(local)}
	v.Close()
	select {
	case _, ok := <-v.Watch():
		if ok {
			t.Fatal("closed viewer produced an event")
		}
	case <-time.After(time.Second):
		t.Fatal("Watch on a closed viewer blocked")
	}
}
