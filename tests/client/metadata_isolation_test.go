package client

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/proto"
)

func TestMetadataSaturationKeepsOwnerServing(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "fast"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	sh, err := NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, b := net.Pipe()
	defer b.Close()
	if err := b.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	peer := proto.NewConn(b)
	c := &Client{conn: a, pc: proto.NewConn(a), done: make(chan struct{}), loopEnded: make(chan struct{})}
	// Hold the first four workers just before disk access. The reader must
	// reject excess metadata and still dispatch a content read on this link.
	var entered atomic.Int32
	started, release := make(chan struct{}, 4), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	c.files = &fileService{conn: a, pc: c.pc, fs: NewFS(sh), name: "owner", shuttingDown: func() bool {
		if entered.Add(1) <= 4 {
			started <- struct{}{}
			<-release
		}
		return false
	}}
	go c.readLoop()
	defer func() { resume(); c.Close(); <-c.Done() }()
	request := func(id uint64, metadata bool) {
		t.Helper()
		body, _ := json.Marshal(proto.ReadBody{Client: "owner", Path: "S/fast", MetadataOnly: metadata, N: 2})
		if err := peer.Send(proto.Envelope{ID: id, Kind: proto.KindRead, Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	reply := func() (proto.Envelope, string) {
		t.Helper()
		head, e := peer.Recv()
		if e != nil {
			t.Fatal(e)
		}
		data, e := peer.RecvBody(head.ID)
		if e != nil {
			t.Fatal(e)
		}
		tail, e := peer.Recv()
		if e != nil || tail.ID != head.ID || tail.Err != head.Err {
			t.Fatal(tail, e)
		}
		return head, string(data)
	}
	for id := uint64(1); id <= 4; id++ {
		request(id, true)
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("worker not admitted")
		}
	}
	request(5, true)
	if h, d := reply(); h.ID != 5 || !strings.Contains(h.Err, "busy") || d != "" {
		t.Fatal(h, d)
	}
	probe, _ := json.Marshal(proto.ReadBody{Client: "owner", Path: "S/fast", MetadataOnly: true, IfAttributes: "known"})
	if err := peer.Send(proto.Envelope{ID: 7, Kind: proto.KindProbe, Body: probe}); err != nil {
		t.Fatal(err)
	}
	if h, err := peer.Recv(); err != nil || h.ID != 7 || h.Kind != proto.KindProbeOK || !strings.Contains(h.Err, "busy") {
		t.Fatal(h, err)
	}
	request(6, false)
	if h, d := reply(); h.ID != 6 || h.Err != "" || d != "ok" {
		t.Fatal(h, d)
	}
	resume()
	for range 4 {
		if h, d := reply(); h.ID > 4 || h.Err != "" || d != "" {
			t.Fatal(h, d)
		}
	}
}
