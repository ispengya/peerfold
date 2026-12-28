package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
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

func TestLargeMetadataTransactionIsAtomicOrReset(t *testing.T) {
	for _, count := range []int{10000, 20000} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			hub := newEventHub()
			s := &Server{ix: &index.Index{}, events: hub}
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			conn := proto.NewConn(a)
			q := newWatchQueue(conn)
			hub.watchers[conn] = struct{}{}
			hub.watchQueues[conn] = q
			nodes := make([]proto.NodeJSON, count)
			for i := range nodes {
				nodes[i] = proto.NodeJSON{Path: fmt.Sprintf("owner/S/new/f%08d", i), Kind: uint8(node.KindFile), Size: 42, Mode: 0644, Mtime: 100, Ctime: 200}
			}
			body, err := json.Marshal(proto.EventBody{Nodes: nodes})
			if err != nil {
				t.Fatal(err)
			}
			s.metadataMu.Lock()
			s.publishMetadataLocked(proto.Envelope{Kind: proto.KindEvent, Body: body})
			s.metadataMu.Unlock()
			if len(q.ch) != 1 {
				t.Fatalf("one transaction became %d separately visible batches", len(q.ch))
			}
			env := <-q.ch
			var event proto.EventBody
			if err := json.Unmarshal(env.Body, &event); err != nil {
				t.Fatal(err)
			}
			if !event.Resync && len(event.Nodes) != count {
				t.Fatalf("partial transaction: %d/%d", len(event.Nodes), count)
			}
			if event.Seq != 1 {
				t.Fatalf("transaction advanced %d revisions", event.Seq)
			}
			if len(env.Body)+128 > proto.MaxPayload {
				t.Fatal("unbounded event")
			}
			t.Logf("nodes=%d original_event_bytes=%d transmitted_bytes=%d reset=%t", count, len(body), len(env.Body), event.Resync)
		})
	}
}

func TestRenameAckAfterWatcherMove(t *testing.T) {
	s := &Server{ix: &index.Index{}, events: newEventHub()}
	s.ix.Apply("owner", []node.Node{{Path: "S", Kind: node.KindDir}, {Path: "S/new", Kind: node.KindDir, Ino: 42}, {Path: "S/new/child", Size: 3}})
	body, _ := json.Marshal(proto.RenameBody{OldPath: "S/old", NewPath: "S/new"})
	reply, _ := json.Marshal(proto.NodeJSON{Path: "S/new", Kind: uint8(node.KindDir), Ino: 42})
	s.publishMutation("owner", proto.Envelope{Kind: proto.KindRename, Body: body}, proto.Envelope{Body: reply})
	if n, ok := s.ix.Lookup("owner", "S/new/child"); !ok || n.Size != 3 {
		t.Fatal("rename ack erased watcher subtree")
	}
}

func TestRetiredRequestCannotSettleSuccessor(t *testing.T) {
	r := &Router{clients: map[string]*clientLink{}}
	r.attach("owner", nil)
	old := r.clients["owner"]
	r.detach("owner")
	r.attach("owner", nil)
	current := &forwarded{ch: make(chan settled, 1)}
	r.clients["owner"].pending[1] = current
	r.settle("owner", old, 1, proto.Envelope{}, net.ErrClosed)
	if len(current.ch) != 0 || r.clients["owner"].pending[1] != current {
		t.Fatal("old timeout consumed new request")
	}
}

func TestWatchFinalFailedDeliveryForcesReconnect(t *testing.T) {
	hub := newEventHub()
	hub.broadcastTimeout = 20 * time.Millisecond
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c := proto.NewConn(a)
	unwatch := hub.watch(c)
	defer unwatch()
	q := hub.watchQueues[c]
	hub.broadcast(proto.Envelope{Kind: proto.KindEvent})
	select {
	case <-q.done:
	case <-time.After(time.Second):
		t.Fatal("final lost event left watch open")
	}
	_ = b.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := b.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("expected EOF, got %v", err)
	}
}

func TestSnapshotEscapedPathsSplitWithoutLoss(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	b.SetReadDeadline(time.Now().Add(5 * time.Second))
	batch := make([]proto.NodeJSON, 256)
	for i := range batch {
		batch[i] = proto.NodeJSON{Path: strings.Repeat("&", 800), Size: int64(i)}
	}
	done := make(chan error, 1)
	go func() { done <- sendSnapshotBatch(proto.NewConn(a), 1, batch) }()
	reader := proto.NewConn(b)
	count := 0
	for count < len(batch) {
		body, end, err := reader.RecvData(1)
		if err != nil || end {
			t.Fatalf("early end: %v", err)
		}
		var received proto.TreeBatchBody
		if err := json.Unmarshal(body, &received); err != nil {
			t.Fatal(err)
		}
		for _, n := range received.Nodes {
			if n != batch[count] {
				t.Fatal("metadata changed")
			}
			count++
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
