//go:build !darwin && (!linux || !fuse3)

package mount

func platformDriver(driver mountDriver, _ string) mountDriver { return driver }
