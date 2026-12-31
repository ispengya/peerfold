package viewer

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
	"github.com/ispengya/peerfold/internal/server"
)

func TestOpenProbeNegotiation(t *testing.T) {
	known := node.Node{Path: "/owner/S/file", Size: 4, Ino: 42, Mode: 0600, Nlink: 1}
	for _, mode := range []string{"legacy", "unchanged", "changed", "wrong id", "wrong kind", "wrong path", "bad size", "bad kind", "conflicting reply", "missing attributes"} {
		t.Run(mode, func(t *testing.T) {
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()
			if err := server.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			v := &Viewer{conn: client, pc: proto.NewConn(client)}
			want := proto.KindProbe
			v.pc.SetCapabilities(proto.Capabilities())
			if mode == "legacy" {
				want = proto.KindRead
				v.pc.SetCapabilities([]string{proto.CapMetadataSnapshot})
			}
			peer := proto.NewConn(server)
			done := make(chan error, 1)
			go func() {
				got, err := v.openMetadata("owner/S/file", known, false)
				if err == nil {
					expected := known
					expected.Path = "S/file"
					if mode == "legacy" || mode == "changed" {
						expected = node.Node{Path: "S/file", Size: 7}
					}
					if got.Node != expected || len(got.Body) != 0 {
						t.Errorf("got %+v, want %+v", got, expected)
					}
				}
				done <- err
			}()
			q, err := peer.Recv()
			if err != nil || q.Kind != want {
				t.Fatal(q, err)
			}
			var b proto.ReadBody
			if err := json.Unmarshal(q.Body, &b); err != nil || !b.ValidProbe() || b.IfAttributes != known.AttributeKey() {
				t.Fatal(b, err)
			}
			h := proto.Envelope{ID: q.ID, Kind: proto.KindProbeOK}
			attrs := proto.NodeJSON{Path: "S/file", Size: 7}
			switch mode {
			case "legacy":
				h.Kind = proto.KindReadOK
			case "unchanged", "conflicting reply":
				h.Revision = proto.AttributesUnchanged
			case "wrong id":
				h.ID++
			case "wrong kind":
				h.Kind = proto.KindReadOK
			case "wrong path":
				attrs.Path = "S/other"
			case "bad size":
				attrs.Size = -1
			case "bad kind":
				attrs.Kind = uint8(node.KindDeleted)
			}
			if mode != "unchanged" && mode != "missing attributes" {
				h.Body, _ = json.Marshal(attrs)
			}
			if mode == "legacy" {
				err = peer.SendReply(h, nil)
			} else {
				err = peer.Send(h)
			}
			if err != nil {
				t.Fatal(err)
			}
			server.Close()
			ok := mode == "legacy" || mode == "unchanged" || mode == "changed"
			if err = <-done; (err == nil) != ok {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}

// Compare the two encodings on a real relay and owner, with identical
// attributes and one fresh filesystem sample per operation. This isolates
// protocol overhead from the kernel mount, TLS and content reads.
func BenchmarkOpenRevalidation(b *testing.B) {
	root := b.TempDir()
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("text"), 0600); err != nil {
		b.Fatal(err)
	}
	sh, err := client.NewShares([]string{"S=" + root}, nil)
	if err != nil {
		b.Fatal(err)
	}
	s := server.New("127.0.0.1:0")
	if err := s.Err(); err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	go s.Serve()
	addr := s.Addr().String()
	owner, err := client.Dial(client.Options{Server: addr, Name: "owner", Shares: sh})
	if err != nil {
		b.Fatal(err)
	}
	defer func() { owner.Close(); <-owner.Done() }()
	if err := owner.UploadTree(); err != nil {
		b.Fatal(err)
	}
	for _, format := range []string{"stream", "probe"} {
		b.Run(format, func(b *testing.B) {
			v, err := Dial(addr)
			if err != nil {
				b.Fatal(err)
			}
			defer v.Close()
			if format == "stream" {
				v.pc.SetCapabilities([]string{proto.CapMetadataSnapshot})
			} else if !v.pc.Supports(proto.CapProbe) {
				b.Fatal("probe unavailable")
			}
			const path = "owner/S/file"
			expected, err := v.Metadata(path)
			if err != nil {
				b.Fatal(err)
			}
			known := expected
			known.Path = "/" + path
			b.ReportAllocs()
			for b.Loop() {
				r, err := v.openMetadata(path, known, false)
				if err != nil || r.Node != expected || len(r.Body) != 0 {
					b.Fatal(r, err)
				}
			}
		})
	}
}

func TestBatchProbeRejectsInvalidResponses(t *testing.T) {
	good := proto.ProbeResult{Unchanged: true}
	for _, replies := range [][]proto.ProbeResult{
		{good}, {good, good, good}, {good, {}}, {good, {Unchanged: true, Err: "conflict"}},
		{good, {Node: &proto.NodeJSON{Path: "S/other"}}},
		{good, {Node: &proto.NodeJSON{Path: "S/b", Size: -1}}},
		{good, {Node: &proto.NodeJSON{Path: "S/b", Kind: uint8(node.KindDeleted)}}},
	} {
		body, err := json.Marshal(replies)
		if err != nil {
			t.Fatal(err)
		}
		if decodeProbes([]*probeCall{{rest: "S/a"}, {rest: "S/b"}}, body) == nil {
			t.Fatalf("accepted %s", body)
		}
	}
}
