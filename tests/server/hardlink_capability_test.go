package server

import (
	"encoding/json"
	"net"
	"strings"
	"testing"

	"github.com/ispengya/peerfold/internal/proto"
)

func TestHardLinkRequiresOwnerCapability(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	s := &Server{router: &Router{}}
	body, _ := json.Marshal(proto.RenameBody{Client: "legacy", OldPath: "S/a", NewPath: "S/b"})
	done := make(chan error, 1)
	go func() {
		done <- s.replyWrite(proto.NewConn(a), proto.Envelope{ID: 1, Kind: proto.KindLink, Body: body})
	}()
	peer := proto.NewConn(b)
	head, err := peer.Recv()
	if err != nil || !strings.Contains(head.Err, "eopnotsupp:") {
		t.Fatalf("unsafe downgrade: %v %v", head, err)
	}
	if _, err := peer.RecvBody(1); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Recv(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
