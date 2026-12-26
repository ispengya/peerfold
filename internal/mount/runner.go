package mount

import (
	"context"
	"errors"
	"log"
	"strconv"
	"time"

	"github.com/ispengya/peerfold/internal/vfs"
)

// Runner owns the driver and the backend session for one mounted filesystem.
// Process signals belong to the CLI; embedders stop a Runner via its context.
type Runner struct {
	// OnReady runs when the initialized filesystem is visible to the OS.
	OnReady func()
	Mount   string
	Caller  Caller
	Opts    Options
	// Reconnect is retained for callers using the original API. New callers
	// should use ReconnectContext so cancellation also interrupts dialing.
	Reconnect        Reconnector
	ReconnectContext vfs.ReconnectFunc
}

type mountDriver interface {
	Mount(string, []string) bool
	Unmount() bool
}

func mountArgs(opts Options) []string {
	secs := func(d time.Duration) string {
		return strconv.FormatFloat(d.Seconds(), 'f', -1, 64)
	}
	args := []string{
		"-o", "attr_timeout=" + secs(opts.AttrTimeout),
		"-o", "entry_timeout=" + secs(opts.EntryTimeout),
		"-o", "negative_timeout=0",
	}
	// Platform options go last so a platform that needs to override one of the
	// shared options above can -- the FUSE option parsers let the last
	// occurrence win.
	return append(args, platformMountArgs()...)
}

func (r *Runner) Run(ctx context.Context) error {
	if r.Caller == nil {
		return errors.New("mount: a runner needs a caller")
	}
	if r.Mount == "" {
		return errors.New("mount: a runner needs a mount point")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	canonical, err := ValidateMountPoint(r.Mount)
	if err != nil {
		return err
	}
	r.Mount = canonical
	cleanup, err := prepareMountPoint(r.Mount)
	if err != nil {
		return err
	}
	if cleanup != nil {
		defer cleanup()
	}
	if err := CheckDriver(); err != nil {
		return err
	}
	ready := make(chan struct{})
	host, m := newHost(r.Caller, r.Opts, func() {
		close(ready)
	}, r.Mount)
	readyCtx, stopReady := context.WithCancel(ctx)
	defer stopReady()
	notified := make(chan struct{})
	go func() {
		defer close(notified)
		select {
		case <-readyCtx.Done():
			return
		case <-ready:
		}
		if err := waitPlatformMount(readyCtx, r.Mount); err == nil && r.OnReady != nil {
			r.OnReady()
		}
	}()
	err = r.runDriver(ctx, platformDriver(host, r.Mount), m, ready)
	stopReady()
	<-notified
	return err
}

func (r *Runner) runDriver(ctx context.Context, host mountDriver, m *Mount, ready <-chan struct{}) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	reconnect := r.ReconnectContext
	if reconnect == nil && r.Reconnect != nil {
		reconnect = func(context.Context) (Caller, error) { return r.Reconnect() }
	}
	sessionDone := make(chan struct{})
	var sessionErr error
	go func() { defer close(sessionDone); sessionErr = m.RunSession(runCtx, reconnect) }()
	mountDone := make(chan struct{})
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		select {
		case <-ctx.Done():
			log.Printf("mount: stopping; flushing before unmounting")
			cancel()
			<-sessionDone
			m.StopWatch()
			m.FlushAll()
			// Cancellation can arrive before the driver's Init callback. An
			// early Unmount would be lost and leave a newly started mount alive.
			select {
			case <-ready:
			case <-mountDone:
				return
			}
			if !host.Unmount() {
				log.Printf("mount: driver refused to unmount %s", r.Mount)
			}
		case <-mountDone:
		}
	}()
	mounted := host.Mount(r.Mount, mountArgs(r.Opts))
	close(mountDone)
	cancel()
	<-shutdownDone
	<-sessionDone
	m.StopWatch()
	m.FlushAll()
	_ = m.Close()
	initialized := false
	select {
	case <-ready:
		initialized = true
	default:
	}
	if !mounted || !initialized {
		return errors.New("mount: " + r.Mount + " could not be mounted")
	}
	if sessionErr != nil && !errors.Is(sessionErr, context.Canceled) {
		return sessionErr
	}
	return nil
}
