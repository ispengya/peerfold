//go:build linux && !fuse3

package mount

// SetUseIno only configures FUSE3. FUSE2 uses a mount option.
func platformMountArgs() []string { return []string{"-o", "use_ino"} }
