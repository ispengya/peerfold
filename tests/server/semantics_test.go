package server

import (
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/proto"
)

func TestLegacyWatcherOverflowClosesInsteadOfIgnoringReset(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	pc := proto.NewConn(a)
	q := newWatchQueue(pc)
	q.requireResync = true
	q.resync.Store(true)
	q.ch <- proto.Envelope{Kind: proto.KindEvent}
	done := make(chan struct{})
	go func() { q.run(newEventHub()); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("legacy subscriber left silently stale")
	}
	_ = b.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := proto.NewConn(b).Recv(); err == nil {
		t.Fatal("legacy connection remained open")
	}
}

func TestConditionalWriteRefusesOwnerWithoutCapabilityAndDrains(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	s := &Server{router: &Router{}}
	expected := ""
	body, _ := json.Marshal(proto.WriteBody{Client: "legacy", Path: "S/f", Mode: proto.WriteModePut, ExpectedRevision: &expected})
	pc := proto.NewConn(a)
	done := make(chan error, 1)
	go func() { done <- s.replyPut(pc, proto.Envelope{ID: 9, Kind: proto.KindWrite, Body: body}) }()
	peer := proto.NewConn(b)
	if err := peer.SendBody(9, []byte("unsaved")); err != nil {
		t.Fatal(err)
	}
	head, err := peer.Recv()
	if err != nil || !strings.Contains(head.Err, "eopnotsupp:") {
		t.Fatalf("unsafe downgrade: %v %v", head, err)
	}
	if _, err := peer.RecvBody(9); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Recv(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
