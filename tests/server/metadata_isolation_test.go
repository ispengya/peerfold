package server_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
	"github.com/ispengya/peerfold/internal/viewer"
)

// Simulate storage which stays blocked beyond the server deadline. Its
// eventual reply must be drained before the next data response on that link.
func TestMetadataDeadlineLeavesDataConnection(t *testing.T) {
	t.Run("stream", func(t *testing.T) { checkMetadataDeadline(t, false) })
	t.Run("probe", func(t *testing.T) { checkMetadataDeadline(t, true) })
}

func checkMetadataDeadline(t *testing.T, probe bool) {
	_, addr := start(t)
	conn, _ := hello(t, addr, "owner", proto.RoleClient, false, proto.CapProbe)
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
	var known node.Node
	want := proto.KindRead
	if probe {
		known.Path = "/owner/S/slow"
		want = proto.KindProbe
	}
	go func() { _, err := pool.OpenMetadata("owner/S/slow", known, false); slow <- err }()
	req, err := owner.Recv()
	if err != nil {
		t.Fatal(err)
	}
	var body proto.ReadBody
	if err := json.Unmarshal(req.Body, &body); err != nil || !body.MetadataOnly || req.Kind != want || (probe && !body.ValidProbe()) {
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
		// Even a probe reply carrying this read's ID must not steal its waiter.
		if probe {
			if err := owner.Send(proto.Envelope{ID: q.ID, Kind: proto.KindProbeOK, Revision: proto.AttributesUnchanged}); err != nil {
				t.Fatal(err)
			}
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
	if probe {
		err = owner.Send(proto.Envelope{ID: req.ID, Kind: proto.KindProbeOK, Revision: proto.AttributesUnchanged})
	} else {
		err = owner.SendReply(proto.Envelope{ID: req.ID, Kind: proto.KindReadOK}, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	read()
}

func TestOpenMetadataCompatibility(t *testing.T) {
	_, addr := start(t)
	raw, _ := hello(t, addr, "owner", proto.RoleClient, false)
	defer raw.Close()
	owner := proto.NewConn(raw)
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	pool := viewer.NewConnPool(v, 2)
	defer pool.Close()
	attrs, err := json.Marshal(proto.NodeJSON{Path: "S/file", Size: 4, Nlink: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"old owner", "wrong stamp", "late error", "probe", "probe late error", "probe with content"} {
		probe := strings.HasPrefix(mode, "probe")
		known := node.Node{Path: "/owner/S/file", Size: 1}
		done := make(chan error, 1)
		go func() {
			r, e := pool.OpenMetadata("owner/S/file", known, !probe)
			if (mode == "old owner" || mode == "probe") && (r.Node.Size != 4 || len(r.Body) != 0) {
				t.Errorf("unexpected fallback: %+v", r)
			}
			done <- e
		}()
		req, err := owner.Recv()
		if err != nil {
			t.Fatal(err)
		}
		var b proto.ReadBody
		if err := json.Unmarshal(req.Body, &b); err != nil || req.Kind != proto.KindRead || !b.MetadataOnly || b.WithSmallFile == probe || b.N != 0 || (probe && b.IfAttributes != known.AttributeKey()) {
			t.Fatal(b, err)
		}
		head := proto.Envelope{ID: req.ID, Kind: proto.KindReadOK, Body: attrs}
		if err := owner.Send(head); err != nil {
			t.Fatal(err)
		}
		if mode == "wrong stamp" || mode == "probe with content" {
			if err := owner.SendData(req.ID, []byte("body")); err != nil {
				t.Fatal(err)
			}
		}
		if err := owner.SendData(req.ID, nil); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(mode, "late error") {
			head.Err = "incomplete"
		}
		if err := owner.Send(head); err != nil {
			t.Fatal(err)
		}
		if got := <-done; (got == nil) != (mode == "old owner" || mode == "probe") {
			t.Fatalf("%s: %v", mode, got)
		}
	}
}

func TestLegacyOwnerDeclinesConditionalAppend(t *testing.T) {
	_, addr := start(t)
	raw, _ := hello(t, addr, "owner", proto.RoleClient, false)
	defer raw.Close()
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	p := viewer.NewConnPool(v, 1)
	defer p.Close()
	for range 2 {
		_, handled, err := p.AppendConditional("owner/S/f", strings.NewReader("a"), true, proto.ContentRevision([]byte("abc")), proto.ContentRevision([]byte("abca")), 0)
		if err != nil || handled {
			t.Fatalf("legacy append handled=%v err=%v", handled, err)
		}
	}
}

func TestLegacyOwnerDeclinesVerifiedCommit(t *testing.T) {
	_, addr := start(t)
	raw, _ := hello(t, addr, "owner", proto.RoleClient, false, proto.CapConditionalWrite)
	defer raw.Close()
	v, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	p := viewer.NewConnPool(v, 1)
	defer p.Close()
	id := proto.CommitID{Operation: "example", Expected: proto.ContentRevision([]byte("abc")), Result: proto.ContentRevision([]byte("axc")), Durable: true}
	for range 2 {
		_, handled, err := p.Commit("owner/S/f", strings.NewReader("x"), id, proto.WriteModePatch, &proto.PatchRange{Offset: 1, Length: 1})
		if err != nil || handled {
			t.Fatalf("legacy patch handled=%v err=%v", handled, err)
		}
	}
}
