package server

import (
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/index"
	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

func TestEventBatchPreservesDeleteOrder(t *testing.T) {
	s := &Server{ix: &index.Index{}, events: newEventHub()}
	s.ix.Apply("owner", []node.Node{{Path: "S", Kind: node.KindDir}})
	body, _ := json.Marshal(proto.EventBody{Nodes: []proto.NodeJSON{{Path: "S/temp", Kind: 0}, {Path: "S/temp", Kind: 255}}})
	s.applyEvent("owner", proto.Envelope{Kind: proto.KindEvent, Body: body})
	_, exists := s.ix.Lookup("owner", "S/temp")
	if exists {
		t.Fatal("delete reordered before create")
	}
	t.Logf("event batch create then delete same path: remainsInIndex=%v", exists)
}
func TestWriteTailFailureIsReported(t *testing.T) {
	a, z := net.Pipe()
	defer a.Close()
	defer z.Close()
	r := &Router{clients: make(map[string]*clientLink)}
	r.attach("owner", proto.NewConn(a))
	f := &forwarded{ch: make(chan settled, 1)}
	r.clients["owner"].pending[1] = f
	done := make(chan error, 1)
	go func() {
		pc := proto.NewConn(z)
		if err := pc.SendData(1, nil); err != nil {
			done <- err
			return
		}
		done <- pc.Send(proto.Envelope{ID: 1, Kind: proto.KindWriteOK, Err: "disk sync failed"})
	}()
	a.SetReadDeadline(time.Now().Add(time.Second))
	r.complete("owner", proto.Envelope{ID: 1, Kind: proto.KindWriteOK}, nil)
	got := <-f.ch
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got.env.Err != "disk sync failed" {
		t.Fatal(got.env.Err)
	}
	t.Logf("write reply head successful, tail fails: deliveredError=%q", got.env.Err)
}

func TestQueueOverflowSendsResetEvenWithoutLaterEvents(t *testing.T) {
	hub := newEventHub()
	a, z := net.Pipe()
	defer a.Close()
	defer z.Close()
	q := newWatchQueue(proto.NewConn(a))
	q.ch = make(chan proto.Envelope, 1)
	hub.watchers[q.conn] = struct{}{}
	hub.watchQueues[q.conn] = q
	hub.broadcast(proto.Envelope{Kind: proto.KindEvent, Body: []byte("{}")})
	hub.broadcast(proto.Envelope{Kind: proto.KindEvent, Body: []byte("{}")})
	go q.run(hub)
	defer q.stop()
	z.SetReadDeadline(time.Now().Add(time.Second))
	env, err := proto.NewConn(z).RecvAny()
	if err != nil {
		t.Fatal(err)
	}
	var body proto.EventBody
	if err = json.Unmarshal(env.Body, &body); err != nil {
		t.Fatal(err)
	}
	if !body.Resync {
		t.Fatal("overflow not reported")
	}
}
