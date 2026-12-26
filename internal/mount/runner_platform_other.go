//go:build !darwin

package mount

import "context"

func platformDriver(driver mountDriver, _ string) mountDriver { return driver }

func waitPlatformMount(ctx context.Context, _ string) error { return ctx.Err() }
