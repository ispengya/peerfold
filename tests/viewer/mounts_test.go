package viewer_test

import (
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
	"github.com/ispengya/peerfold/internal/server"
	"github.com/ispengya/peerfold/internal/viewer"
)

// startServer runs a real server for the duration of one test.
func startServer(t *testing.T) (s *server.Server, addr string) {
	t.Helper()
	s = server.New("127.0.0.1:0")
	if err := s.Err(); err != nil {
		t.Fatalf("server.New: %v", err)
	}
	go s.Serve()
	t.Cleanup(func() { s.Close() })
	return s, s.Addr().String()
}

// TestDialMountIsVisibleToOtherViewers pins the cross-machine contract: a
// mount declares its host and mount point in the handshake, and a viewer on
// another machine can ask the server for the list. The querying viewer itself
// must not appear -- it is not a mount and would otherwise pollute every answer.
func TestDialMountIsVisibleToOtherViewers(t *testing.T) {
	_, addr := startServer(t)

	m, err := viewer.DialMount(addr, "winbox", `C:\Users\me\peerfold`)
	if err != nil {
		t.Fatalf("DialMount: %v", err)
	}
	defer m.Close()

	q, err := viewer.Dial(addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer q.Close()

	mounts, err := q.ListMounts()
	if err != nil {
		t.Fatalf("ListMounts: %v", err)
	}
	if len(mounts) != 1 {
		t.Fatalf("ListMounts returned %d mounts, want 1: %+v", len(mounts), mounts)
	}
	got := mounts[0]
	if got.Name != "winbox" {
		t.Errorf("Name = %q, want winbox", got.Name)
	}
	if got.MountPoint != `C:\Users\me\peerfold` {
		t.Errorf("MountPoint = %q, want C:\\Users\\me\\peerfold", got.MountPoint)
	}
	if got.RemoteAddr == "" {
		t.Error("RemoteAddr is empty; the server observed the connection and should say where it came from")
	}
	if got.Since.IsZero() {
		t.Error("Since is zero; the server should stamp when it accepted the mount")
	}
}

// TestListClientsShowsConnectedSuppliers pins the supplier half of the status
// view. A client that completes the handshake is visible to a viewer with the
// address it connected from, so status on another machine can report it.
func TestListClientsShowsConnectedSuppliers(t *testing.T) {
	_, addr := startServer(t)

	raw, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer raw.Close()
	pc := proto.NewConn(raw)
	body, err := json.Marshal(proto.HelloBody{Name: "linuxbox", Role: proto.RoleClient})
	if err != nil {
		t.Fatalf("Marshal hello: %v", err)
	}
	if err := pc.Send(proto.Envelope{ID: 1, Kind: proto.KindHello, Body: body}); err != nil {
		t.Fatalf("Send hello: %v", err)
	}
	env, err := pc.Recv()
	if err != nil {
		t.Fatalf("Recv hello reply: %v", err)
	}
	if env.Kind != proto.KindHelloOK || env.Err != "" {
		t.Fatalf("hello reply = %+v, want hello_ok with no error", env)
	}

	q, err := viewer.Dial(addr)
	if err != nil {
		t.Fatalf("Dial viewer: %v", err)
	}
	defer q.Close()

	clients, err := q.ListClients()
	if err != nil {
		t.Fatalf("ListClients: %v", err)
	}
	if len(clients) != 1 {
		t.Fatalf("ListClients returned %d clients, want 1: %+v", len(clients), clients)
	}
	got := clients[0]
	if got.Name != "linuxbox" {
		t.Errorf("Name = %q, want linuxbox", got.Name)
	}
	if got.RemoteAddr == "" {
		t.Error("RemoteAddr is empty; the server observed the connection and should say where it came from")
	}
	if got.Since.IsZero() {
		t.Error("Since is zero; the server should stamp when it accepted the client")
	}
	if got.Aggregate {
		t.Error("Aggregate = true, want false; the client did not ask for the role")
	}
}

// TestClosedMountDisappears pins the other half: a mount that goes away is no
// longer reported. The removal is done by the connection handler on its way
// out, so the assertion polls rather than assuming it is synchronous.
func TestClosedMountDisappears(t *testing.T) {
	_, addr := startServer(t)

	m, err := viewer.DialMount(addr, "winbox", "/mnt/federation")
	if err != nil {
		t.Fatalf("DialMount: %v", err)
	}
	defer m.Close()

	q, err := viewer.Dial(addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer q.Close()

	if mounts, err := q.ListMounts(); err != nil || len(mounts) != 1 {
		t.Fatalf("before close: mounts = %+v, err = %v; want one mount", mounts, err)
	}

	if err := m.Close(); err != nil {
		t.Fatalf("mount Close: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		mounts, err := q.ListMounts()
		if err != nil {
			t.Fatalf("ListMounts after close: %v", err)
		}
		if len(mounts) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("closed mount still listed after 5s: %+v", mounts)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestOnlyOneConcurrentMountAndRelease(t *testing.T) {
	s, addr := startServer(t)
	type result struct {
		v   *viewer.Viewer
		err error
	}
	start := make(chan struct{})
	results := make(chan result, 8)
	for i := 0; i < cap(results); i++ {
		go func() { <-start; v, err := viewer.DialMount(addr, "laptop", "/drive"); results <- result{v, err} }()
	}
	close(start)
	var winner *viewer.Viewer
	for i := 0; i < cap(results); i++ {
		r := <-results
		if r.err != nil {
			if !strings.Contains(r.err.Error(), "mount busy") {
				t.Error(r.err)
			}
			continue
		}
		if winner != nil {
			r.v.Close()
			t.Error("accepted two mounts")
			continue
		}
		winner = r.v
	}
	if winner == nil {
		t.Fatal("no mount accepted")
	}
	query, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer query.Close()
	if m, err := query.ListMounts(); err != nil || len(m) != 1 {
		t.Fatalf("%v: %v", m, err)
	}
	winner.Close()
	deadline := time.Now().Add(2 * time.Second)
	for len(s.Viewers()) > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	next, err := viewer.DialMount(addr, "another", "/drive")
	if err != nil {
		t.Fatal(err)
	}
	next.Close()
}

func TestListingErrorsKeepTheirCategoryAcrossTheWire(t *testing.T) {
	s, addr := startServer(t)
	supplier, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer supplier.Close()
	pc := proto.NewConn(supplier)
	body, err := json.Marshal(proto.HelloBody{Name: "listing-owner", Role: proto.RoleClient})
	if err != nil {
		t.Fatal(err)
	}
	if err := pc.Send(proto.Envelope{ID: 1, Kind: proto.KindHello, Body: body}); err != nil {
		t.Fatal(err)
	}
	if reply, err := pc.Recv(); err != nil || reply.Err != "" {
		t.Fatalf("hello = %+v, %v", reply, err)
	}
	s.Index().Apply("listing-owner", []node.Node{{Path: "file.txt", Kind: node.KindFile}})
	reader, err := viewer.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	for _, test := range []struct{ path, token string }{{"listing-owner/missing", "enoent: "}, {"listing-owner/file.txt", "enotdir: "}} {
		_, err := reader.List(test.path)
		if err == nil || !strings.Contains(err.Error(), test.token) {
			t.Fatalf("List(%s) = %v, want %s", test.path, err, test.token)
		}
	}
}
