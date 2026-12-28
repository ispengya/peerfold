package mount

import (
	"context"
	"errors"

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
