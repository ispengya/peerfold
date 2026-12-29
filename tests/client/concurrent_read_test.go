package client

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/proto"
	"github.com/ispengya/peerfold/internal/server"
	"github.com/ispengya/peerfold/internal/viewer"
)

func TestSlowLinkReadDoesNotBlockOtherRequests(t *testing.T) {
	root := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"slow", "fast"} {
		must(os.WriteFile(filepath.Join(root, name), []byte(name), 0600))
	}
	if err := os.Link(filepath.Join(root, "slow"), filepath.Join(root, "alias")); err != nil {
		t.Skip(err)
	}
	sh, err := NewShares([]string{"S=" + root}, nil)
	must(err)
	s := server.New("127.0.0.1:0")
	must(s.Err())
	go s.Serve()
	defer s.Close()
	addr := s.Addr().String()
	c, err := Dial(Options{Server: addr, Name: "owner", Shares: sh})
	must(err)
	defer c.Close()
	must(c.UploadTree())
	first, err := viewer.Dial(addr)
	must(err)
	defer first.Close()
	second, err := viewer.Dial(addr)
	must(err)
	defer second.Close()
	// Only the linked file needs this lock. Hold it beyond the former 2s timeout.
	sh.aliases.mu.Lock()
	unlock := sync.OnceFunc(sh.aliases.mu.Unlock)
	defer unlock()
	read := func(v *viewer.Viewer, name string) error {
		b, err := v.Read("owner/S/"+name, 0, 4)
		if err == nil && string(b) != name {
			return fmt.Errorf("read %q from %s", b, name)
		}
		return err
	}
	slow := make(chan error, 1)
	go func() { slow <- read(first, "slow") }()
	deadline := time.Now().Add(3 * time.Second)
	for c.servingCount() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("owner never handled slow read")
		}
		time.Sleep(time.Millisecond)
	}
	held := time.After(2200 * time.Millisecond)
	fast := make(chan error, 1)
	go func() {
		if err := read(second, "fast"); err != nil {
			fast <- err
			return
		}
		fast <- second.Chtimes("owner/S/fast", proto.FileTime{Mode: "omit"}, proto.FileTime{Mode: "now"})
	}()
	select {
	case err := <-fast:
		must(err)
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("slow read blocked independent read or chtimes")
	}
	<-held
	unlock()
	must(<-slow)
	must(read(first, "fast"))
}
