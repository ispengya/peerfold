//go:build !windows && !darwin

package mount

import "github.com/winfsp/cgofuse/fuse"

func platformStatFlags(_ *Stat, _ *fuse.Stat_t) {}

func platformHost(h *cgofuseHost) *cgofuseHost { return h }
