package viewer

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/proto"
)

func TestMountRefusesLegacyServerWithoutRecoveryNotification(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		pc := proto.NewConn(conn)
		env, err := pc.Recv()
		if err != nil {
			return
		}
		_ = pc.Send(proto.Envelope{ID: env.ID, Kind: proto.KindHelloOK})
	}()
	v, err := DialMount(ln.Addr().String(), "mount", "/mount")
	if v != nil {
		v.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "resync-v1") {
		t.Fatalf("unsafe legacy mount: %v", err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("server did not finish")
	}
}
