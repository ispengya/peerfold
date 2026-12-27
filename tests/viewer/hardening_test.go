package viewer_test

import (
	"bytes"
	"encoding/json"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/proto"
	"github.com/ispengya/peerfold/internal/viewer"
)

func TestFragmentedWatchFrameSurvivesReadDeadline(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	sent := make(chan error, 1)
	go func() {
		raw, err := ln.Accept()
		if err != nil {
			sent <- err
			return
		}
		defer raw.Close()
		pc := proto.NewConn(raw)
		env, err := pc.RecvAny()
		if err != nil {
			sent <- err
			return
		}
		if err = pc.Send(proto.Envelope{ID: env.ID, Kind: proto.KindHelloOK}); err != nil {
			sent <- err
			return
		}
		body, _ := json.Marshal(proto.EventBody{Nodes: []proto.NodeJSON{{Path: "owner/S/file", Kind: 0}}})
		payload, _ := json.Marshal(proto.Envelope{Kind: proto.KindEvent, Body: body})
		var frame bytes.Buffer
		proto.WriteFrame(&frame, proto.FrameControl, payload)
		data := frame.Bytes()
		raw.Write(data[:2])
		time.Sleep(60 * time.Millisecond)
		_, err = raw.Write(data[2:])
		sent <- err
		time.Sleep(100 * time.Millisecond)
	}()
	v, err := viewer.Dial(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	events := v.Watch()
	select {
	case ev, ok := <-events:
		if !ok || len(ev.Nodes) != 1 {
			t.Fatal("valid fragmented frame lost")
		}
		t.Logf("valid event frame delivered in 2 writes with 60ms gap: channelOpen=%v nodes=%d", ok, len(ev.Nodes))
	case <-time.After(time.Second):
		t.Fatal("valid fragmented event was not delivered within one second")
	}
	<-sent
}

func TestExpectedMissReusesPoolConnection(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var accepted atomic.Int64
	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			go func() {
				defer raw.Close()
				pc := proto.NewConn(raw)
				env, err := pc.RecvAny()
				if err != nil {
					return
				}
				if err = pc.Send(proto.Envelope{ID: env.ID, Kind: proto.KindHelloOK}); err != nil {
					return
				}
				for {
					env, err = pc.RecvAny()
					if err != nil {
						return
					}
					if err = pc.Send(proto.Envelope{ID: env.ID, Kind: env.Kind, Err: "enoent: not found"}); err != nil {
						return
					}
				}
			}()
		}
	}()
	v, err := viewer.Dial(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	pool := viewer.NewConnPool(v, 4)
	defer pool.Close()
	for i := 0; i < 20; i++ {
		if _, err := pool.List("owner/S/missing"); err == nil {
			t.Fatal("expected missing directory")
		}
	}
	if accepted.Load() != 2 {
		t.Fatal("business errors discarded connections", accepted.Load())
	}
	t.Logf("20 sequential expected missing-directory replies: acceptedConnections=%d (includes primary)", accepted.Load())
}
