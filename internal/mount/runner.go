package mount

import (
	"context"
	"errors"
	"time"

	"github.com/ispengya/peerfold/internal/vfs"
	"github.com/ispengya/peerfold/internal/viewer"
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

// A genuinely empty server can be mounted immediately. An owner in the
// middle of its first upload should not produce a successful empty mount.
func syncInitialMetadata(ctx context.Context, m *Mount) error {
	for delay := 100 * time.Millisecond; ; delay = min(2*delay, time.Second) {
		if err := m.SyncMetadata(); !errors.Is(err, viewer.ErrInitializing) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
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
	return r.runPlatform(ctx)
}
