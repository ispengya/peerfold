//go:build !windows && !darwin

package mount

func platformHost(h *cgofuseHost) *cgofuseHost { return h }
