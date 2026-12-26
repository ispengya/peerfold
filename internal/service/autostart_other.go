//go:build !linux && !windows && !darwin

package service

// Other platforms must provide their own login-startup integration. In
// particular, macOS uses launchd and must never receive an XDG desktop entry.
func SetAutoStart(component, args string) error { return ErrAutoStartUnsupported }
func RemoveAutoStart(component string) error    { return ErrAutoStartUnsupported }
func HasAutoStart(component string) bool        { return false }
