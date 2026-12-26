package vfs

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSessionRecoversAfterTwoSeparateDisconnects(t *testing.T) {
	m := newTestMount(t)
	callers := make(chan *fakeCaller, 2)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- m.RunSession(ctx, func(context.Context) (Backend, error) {
			f := newFakeCaller()
			f.addDir("/")
			f.watchForTest()
			callers <- f
			return f, nil
		})
	}()
	for i := 0; i < 2; i++ {
		m.setDisconnected(true)
		select {
		case <-callers:
		case <-time.After(time.Second):
			t.Fatalf("disconnect %d was not recovered", i+1)
		}
		waitFor(t, time.Second, func() bool { return !m.disconnected() }, "new caller not adopted")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("RunSession: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("session did not stop")
	}
	m.stopWatch()
}

func TestSessionCancellationInterruptsBackoff(t *testing.T) {
	m := newTestMount(t)
	m.opts.ReconnectMin = time.Minute
	attempted := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	m.setDisconnected(true)
	go func() {
		done <- m.RunSession(ctx, func(context.Context) (Backend, error) {
			attempted <- struct{}{}
			return nil, errors.New("offline")
		})
	}()
	<-attempted
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("RunSession: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation waited for reconnect backoff")
	}
}

func (m *FS) supervise(rc Reconnector, giveUp time.Duration) {
	_ = m.reconnect(context.Background(), func(context.Context) (Backend, error) { return rc() }, giveUp)
}
