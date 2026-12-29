package proto_test

import (
	"bytes"
	"io"
	"math/rand"
	"net"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/proto"
)

type frameSink struct {
	io.Reader
	io.Writer
}

func (frameSink) Close() error { return nil }

func BenchmarkDataFrame(b *testing.B) {
	data := make([]byte, 512<<10)
	rand.New(rand.NewSource(1)).Read(data)
	for _, tc := range []struct {
		name     string
		data     []byte
		compress bool
	}{
		{"raw", data, false}, {"random", data, true}, {"text", bytes.Repeat([]byte("abcdefgh"), 64<<10), true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			c := proto.NewConn(frameSink{Writer: io.Discard})
			c.SetCompression(tc.compress)
			b.SetBytes(int64(len(tc.data)))
			b.ReportAllocs()
			for b.Loop() {
				if err := c.SendData(1, tc.data); err != nil {
					b.Fatal(err)
				}
				if err := c.SendData(1, nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestTCPDataFrameOwnershipAndInflaterReset(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	left, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer left.Close()
	right, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer right.Close()
	for _, c := range []net.Conn{left, right} {
		if err := c.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	out, in := proto.NewConn(left), proto.NewConn(right)
	out.SetCompression(true)
	random := make([]byte, proto.MaxChunk)
	rand.New(rand.NewSource(1)).Read(random)
	chunks := [][]byte{[]byte("tiny"), random[:4095], random[:4096], random, bytes.Repeat([]byte{3}, proto.MaxChunk), bytes.Repeat(random[:16384], 24), bytes.Repeat([]byte("other"), 1000)}
	var retained [][]byte
	for i, data := range chunks {
		if i == 5 {
			// A malformed flate stream must neither succeed nor poison later frames.
			if err := proto.WriteFrame(left, proto.FrameCompressed, []byte{0, 0, 0, 0, 0, 0, 0, 1, 0xff}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := in.RecvData(1); err == nil {
				t.Fatal("accepted corrupt frame")
			}
		}
		retained = append(retained, sendAndRecv(t, out, in, data))
	}
	for i, data := range retained {
		if !bytes.Equal(data, chunks[i]) {
			t.Fatalf("frame %d changed", i)
		}
	}
}
