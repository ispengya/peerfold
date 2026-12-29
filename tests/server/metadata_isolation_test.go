package server_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/proto"
	"github.com/ispengya/peerfold/internal/viewer"
)

// Simulate storage which stays blocked beyond the server deadline. Its
// eventual reply must be drained before the next data response on that link.
func TestMetadataDeadlineLeavesDataConnection(t *testing.T) {
	_, addr := start(t)
	conn, _ := hello(t, addr, "owner", proto.RoleClient, false)
	defer conn.Close()
	owner := proto.NewConn(conn)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	pool := viewer.NewConnPool(v, 2)
	defer pool.Close()
	slow := make(chan error, 1)
	go func() { _, err := pool.Metadata("owner/S/slow"); slow <- err }()
	req, err := owner.Recv()
	if err != nil {
		t.Fatal(err)
	}
	var body proto.ReadBody
	if err := json.Unmarshal(req.Body, &body); err != nil || !body.MetadataOnly {
		t.Fatal(req, err)
	}
	busy := make(chan error, 1)
	go func() { _, err := pool.Metadata("owner/S/other"); busy <- err }()
	read := func() {
		t.Helper()
		done := make(chan bool, 1)
		go func() { d, e := pool.Read("owner/S/fast", 0, 4); done <- e == nil && string(d) == "fast" }()
		if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		q, e := owner.Recv()
		if e != nil {
			t.Fatal(e)
		}
		var r proto.ReadBody
		if e := json.Unmarshal(q.Body, &r); e != nil || r.Path != "S/fast" {
			t.Fatal("unexpected request", r, e)
		}
		if err := owner.SendReply(proto.Envelope{ID: q.ID, Kind: proto.KindReadOK}, []byte("fast")); err != nil {
			t.Fatal(err)
		}
		if !<-done {
			t.Fatal("data read failed")
		}
	}
	read()
	if err := <-busy; err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatal(err)
	}
	select {
	case err := <-slow:
		if err == nil || !strings.Contains(err.Error(), "deadline exceeded") {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("metadata consumed data deadline")
	}
	if err := owner.SendReply(proto.Envelope{ID: req.ID, Kind: proto.KindReadOK}, nil); err != nil {
		t.Fatal(err)
	}
	read()
}
