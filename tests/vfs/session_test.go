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

func TestSessionReportsRecoveryAndDoesNotServeOfflineCache(t *testing.T) {
	m := newTestMount(t)
	m.opts.SmallFilePrefetch = 0
	fakeOf(t, m).addContent("/file", []byte("cached"))
	fh, code := m.Open("/file", OReadOnly)
	if code != 0 {
		t.Fatal(code)
	}
	defer m.Release("/file", fh)
	if n := m.Read("/file", make([]byte, 6), 0, fh); n != 6 {
		t.Fatal(n)
	}
	m.setDisconnected(true)
	if n := m.Read("/file", make([]byte, 6), 0, fh); n != -EIO {
		t.Fatalf("offline cached read=%d", n)
	}
	var states []string
	m.opts.OnConnectionState = func(phase string, err error) { states = append(states, phase) }
	err := m.reconnect(t.Context(), func(context.Context) (Backend, error) {
		f := newFakeCaller()
		f.addDir("/")
		f.watchForTest()
		return f, nil
	}, time.Second)
	if err != nil || len(states) != 2 || states[0] != "reconnecting" || states[1] != "connected" {
		t.Fatalf("%v %v", states, err)
	}
	m.stopWatch()
	states = nil
	m.setDisconnected(true)
	err = m.reconnect(t.Context(), func(context.Context) (Backend, error) { return nil, errors.New("offline") }, 5*time.Millisecond)
	if err == nil || len(states) != 2 || states[1] != "failed" {
		t.Fatalf("%v %v", states, err)
	}
}

func (m *FS) supervise(rc Reconnector, giveUp time.Duration) {
	_ = m.reconnect(context.Background(), func(context.Context) (Backend, error) { return rc() }, giveUp)
}
