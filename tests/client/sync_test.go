package client_test

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/client"
)

func TestStartSyncRepairsChangesDuringInitialUpload(t *testing.T) {
	s, addr := startServer(t)
	root := t.TempDir()
	old := filepath.Join(root, "old.txt")
	if err := os.WriteFile(old, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	sh, err := client.NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	progress := 0
	c, err := client.Dial(client.Options{Server: addr, Name: "syncing", Shares: sh, OnProgress: func() { progress++ }, OnBatch: func(int) {
		once.Do(func() {
			if err := os.Remove(old); err != nil {
				t.Error(err)
			}
			if err := os.WriteFile(filepath.Join(root, "new.txt"), []byte("new"), 0o644); err != nil {
				t.Error(err)
			}
		})
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	w, err := c.StartSync()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if progress == 0 {
		t.Fatal("initial filesystem traversal did not report startup progress")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, oldPresent := s.Index().Lookup("syncing", "S/old.txt")
		n, newPresent := s.Index().Lookup("syncing", "S/new.txt")
		if !oldPresent && newPresent && n.Size == 3 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("initial upload left a deleted file or missed the newly created file")
}
