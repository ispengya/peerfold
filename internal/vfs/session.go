package vfs

import (
	"context"
	"errors"
	"io"
	"time"
)

// ReconnectFunc opens a backend within the supplied cancellation budget.
type ReconnectFunc func(context.Context) (Backend, error)

// RunSession supervises every disconnection until cancellation or the retry
// budget is exhausted. The host starts the initial watch when it is mounted.
func (m *FS) RunSession(ctx context.Context, reconnect ReconnectFunc) error {
	for {
		if !m.disconnected() {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-m.disconnects:
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !m.disconnected() {
			continue
		}
		if reconnect == nil {
			m.connectionState("failed", errors.New("服务端连接已断开"))
			m.releaseMountPoint()
			return errors.New("vfs: backend disconnected")
		}
		if err := m.reconnect(ctx, reconnect, m.schedule().GiveUp); err != nil {
			return err
		}
	}
}

func (m *FS) reconnect(ctx context.Context, dial ReconnectFunc, giveUp time.Duration) error {
	m.connectionState("reconnecting", nil)
	schedule := m.schedule()
	if giveUp <= 0 {
		giveUp = schedule.GiveUp
	}
	if giveUp <= 0 {
		giveUp = 2 * time.Minute
	}
	retryCtx, cancel := context.WithTimeout(ctx, giveUp)
	defer cancel()
	wait := schedule.Min
	if wait <= 0 {
		wait = time.Millisecond
	}
	max := schedule.Max
	if max < wait {
		max = wait
	}
	var last error
	for {
		if retryCtx.Err() != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			m.gaveUp(last)
			m.connectionState("failed", last)
			return errors.Join(retryCtx.Err(), last)
		}
		c, err := dial(retryCtx)
		if err == nil && c == nil {
			err = errors.New("vfs: reconnect returned no backend")
		}
		if retryCtx.Err() != nil {
			if closer, ok := c.(io.Closer); ok {
				_ = closer.Close()
			}
			continue
		}
		if err == nil {
			m.adopt(c)
			m.connectionState("connected", nil)
			return nil
		}
		if closer, ok := c.(io.Closer); ok {
			_ = closer.Close()
		}
		last = err
		timer := time.NewTimer(wait)
		select {
		case <-retryCtx.Done():
			timer.Stop()
		case <-timer.C:
		}
		if wait < max {
			if wait > max/2 {
				wait = max
			} else {
				wait *= 2
			}
		}
	}
}

func (m *FS) connectionState(phase string, err error) {
	if report := m.opts.OnConnectionState; report != nil {
		report(phase, err)
	}
}
