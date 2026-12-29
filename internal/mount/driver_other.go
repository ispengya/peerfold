//go:build !darwin

package mount

func checkPlatformDriver() error { return nil }

func checkExistingMount(_ string, _ bool) error { return nil }
