package viewer

import (
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

func TestSnapshotBatchesCountAndReuse(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	server.SetDeadline(time.Now().Add(10 * time.Second))
	v := &Viewer{conn: client, pc: proto.NewConn(client)}
	v.pc.SetCapabilities([]string{proto.CapMetadataSnapshot})
	pc := proto.NewConn(server)
	reply := func(count int) error {
		req, err := pc.Recv()
		if err != nil {
			return err
		}
		head, _ := json.Marshal(proto.SnapshotBody{Seq: 42, Count: count})
		if err := pc.Send(proto.Envelope{Kind: proto.KindSnapshotOK, ID: req.ID, Body: head}); err != nil {
			return err
		}
		for _, n := range []proto.NodeJSON{{Path: "owner/a", Ino: 7, Dev: 5, Nlink: 2, Uid: 9, Gid: 3, Ctime: 2}, {Path: "owner/b"}} {
			data, _ := json.Marshal(proto.TreeBatchBody{Nodes: []proto.NodeJSON{n}})
			if err := pc.SendData(req.ID, data); err != nil {
				return err
			}
		}
		return pc.SendData(req.ID, nil)
	}
	done := make(chan error, 1)
	go func() {
		defer server.Close()
		for _, count := range []int{3, 0, 2} {
			if err := reply(count); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	if _, err := v.SnapshotBatches(func(int, []node.Node) {}); err == nil {
		t.Fatal("accepted incomplete snapshot")
	}
	// A count-less peer is still supported, and the previous failed stream
	// must not leave its end marker in front of the new reply.
	for range 2 {
		nodes, seq, err := v.Snapshot()
		if err != nil || seq != 42 || len(nodes) != 2 || nodes[0].Ino != 7 || nodes[1] != (node.Node{Path: "owner/b"}) {
			t.Fatalf("nodes=%+v revision=%d error=%v", nodes, seq, err)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
