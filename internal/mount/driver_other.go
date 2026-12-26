//go:build !darwin

package mount

func checkPlatformDriver() error { return nil }
