package client_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/client"
)

func TestStartSyncContextCancelsInitialTraversal(t *testing.T) {
	_, addr := startServer(t)
	root := t.TempDir()
	sh, err := client.NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, err := client.Dial(client.Options{Server: addr, Name: "cancel-scan", Shares: sh})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w, err := c.StartSyncContext(ctx, func(p client.SyncProgress) {
		if p.Phase == "watching" {
			cancel()
		}
	})
	if w != nil {
		w.Close()
		t.Fatal("canceled initialization returned a live watcher")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel result: %v", err)
	}
}

func TestStartSyncReportsPhasesAndStopsProgressAfterReady(t *testing.T) {
	s, addr := startServer(t)
	root := t.TempDir()
	sh, err := client.NewShares([]string{"S=" + root}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, err := client.Dial(client.Options{Server: addr, Name: "phases", Shares: sh})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var phases []string
	w, err := c.StartSyncContext(context.Background(), func(p client.SyncProgress) {
		if p.Entries == 0 {
			phases = append(phases, p.Phase)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if len(phases) != 5 || phases[0] != "counting" || phases[1] != "watching" || phases[2] != "scanning" || phases[3] != "reconciling" || phases[4] != "ready" {
		t.Fatalf("initialization phases: %v", phases)
	}
	if err := os.WriteFile(filepath.Join(root, "after.txt"), []byte("live"), 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := s.Index().Lookup("phases", "S/after.txt"); ok {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("watching did not continue after background initialization")
}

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
