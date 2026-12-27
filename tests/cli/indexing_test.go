package main

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/service"
)

func TestIndexingStopCancelsWorkerAndClosesConnection(t *testing.T) {
	addr := startServerForCLI(t)
	sh, err := client.NewShares([]string{"S=" + t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, err := client.Dial(client.Options{Server: addr, Name: "cancel-indexing", Shares: sh})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		w, err := initializeClientSync(c, stop, func(p client.SyncProgress) {
			if p.Phase == "scanning" && p.Entries == 0 {
				close(stop)
				<-c.Done()
			}
		})
		if w != nil {
			w.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("stop result: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stop did not join the indexing worker")
	}
}

func TestDesktopIndexingStateMatchesLiveProcess(t *testing.T) {
	guideHome(t)
	path, _ := config.ClientPath("index-test")
	if err := config.Save(path, config.Config{ClientName: "index-test"}); err != nil {
		t.Fatal(err)
	}
	const component = "client-index-test"
	if err := writePID(component, os.Getpid()); err != nil {
		t.Fatal(err)
	}
	defer clearPID(component)
	for _, phase := range []string{"watching", "scanning", "reconciling", "ready"} {
		if err := service.WriteIndexingState(component, service.IndexingState{PID: os.Getpid(), Phase: phase, Entries: 1200}); err != nil {
			t.Fatal(err)
		}
		state, err := desktopState()
		if err != nil {
			t.Fatal(err)
		}
		if len(state.Roles) != 1 {
			t.Fatalf("roles: %+v", state.Roles)
		}
		r := state.Roles[0]
		if !r.Running || r.Indexing != (phase != "ready") || r.IndexEntries != 1200 || r.IndexPhase != phase {
			t.Fatalf("role: %+v", r)
		}
	}
	if err := service.WriteIndexingState(component, service.IndexingState{PID: os.Getpid() + 1, Phase: "scanning", Entries: 999}); err != nil {
		t.Fatal(err)
	}
	state, _ := desktopState()
	if state.Roles[0].Indexing || state.Roles[0].IndexEntries != 0 {
		t.Fatal("stale process progress displayed")
	}
	clearPID(component)
	if err := service.WriteIndexingState(component, service.IndexingState{PID: os.Getpid(), Phase: "failed", Error: "scan permission denied"}); err != nil {
		t.Fatal(err)
	}
	state, _ = desktopState()
	if state.Roles[0].IndexError != "scan permission denied" {
		t.Fatal("index failure not visible")
	}
}

func TestDesktopConnectionStateRejectsStalePIDAndShowsDisconnect(t *testing.T) {
	guideHome(t)
	path, _ := config.MountPath()
	if err := config.Save(path, config.Config{Server: "127.0.0.1:7000", MountPoint: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if err := writePID("mount", os.Getpid()); err != nil {
		t.Fatal(err)
	}
	defer clearPID("mount")
	check := func(phase string, waiting bool) {
		t.Helper()
		state, err := desktopState()
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range state.Roles {
			if r.Kind == "mount" {
				if r.ConnectionPhase != phase || r.Waiting != waiting {
					t.Fatalf("%+v", r)
				}
				return
			}
		}
		t.Fatal("missing mount")
	}
	service.WriteConnectionState("mount", service.ConnectionState{PID: os.Getpid() + 1, Phase: "reconnecting"})
	check("", false)
	service.WriteConnectionState("mount", service.ConnectionState{PID: os.Getpid(), Phase: "reconnecting"})
	check("reconnecting", true)
	clearPID("mount")
	service.WriteConnectionState("mount", service.ConnectionState{PID: os.Getpid(), Phase: "failed", Error: "offline"})
	check("failed", false)
}
