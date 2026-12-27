//go:build !windows

package service

import "time"

func VerifyProcessExecutable(pid int) error             { return nil }
func WaitForExecutableIdle(timeout time.Duration) error { return nil }
