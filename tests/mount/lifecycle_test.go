//go:build !darwin

package mount

import (
	"context"
	"sync"
	"testing"
	"time"
)

// delayedDriver makes startup and teardown ordering observable without a kernel
// driver. Early unmounts intentionally have no effect, as before driver Init.
type delayedDriver struct {
	entered    chan struct{}
	initialize chan struct{}
	ready      chan struct{}
	unmount    chan struct{}
	done       chan struct{}
	once       sync.Once
}

func (d *delayedDriver) Mount(string, []string) bool {
	close(d.entered)
	<-d.initialize
	close(d.ready)
	select {
	case <-d.done:
		return true
	case <-time.After(2 * time.Second):
		return false
	}
}
func (d *delayedDriver) Unmount() bool {
	select {
	case d.unmount <- struct{}{}:
	default:
	}
	select {
	case <-d.ready:
		d.once.Do(func() { close(d.done) })
		return true
	default:
		return false
	}
}

func TestRunnerCancellationWaitsForDriverInitialization(t *testing.T) {
	d := &delayedDriver{entered: make(chan struct{}), initialize: make(chan struct{}), ready: make(chan struct{}), unmount: make(chan struct{}, 1), done: make(chan struct{})}
	m := newTestMount(t)
	r := &Runner{Mount: "unused", Caller: fakeOf(t, m), Opts: DefaultOptions()}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- r.runDriver(ctx, d, m, d.ready) }()
	<-d.entered
	cancel()
	select {
	case <-d.unmount:
		t.Fatal("unmount happened before driver initialization")
	case <-time.After(20 * time.Millisecond):
	}
	close(d.initialize)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("runner leaked after initialization and cancellation")
	}
}

type uninitializedDriver struct{}

func (*uninitializedDriver) Mount(string, []string) bool { return true }
func (*uninitializedDriver) Unmount() bool               { return true }

func TestRunnerRejectsDriverExitBeforeInitialization(t *testing.T) {
	m := newTestMount(t)
	r := Runner{Mount: "unused", Caller: fakeOf(t, m), Opts: DefaultOptions()}
	ready := make(chan struct{})
	if err := r.runDriver(t.Context(), &uninitializedDriver{}, m, ready); err == nil {
		t.Fatal("driver returned success without an initialized filesystem")
	}
}
