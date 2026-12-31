//go:build linux && fuse3

package mount

// libfuse3 rejects -o use_ino. newHost sets it via SetUseIno instead.
func platformMountArgs() []string {
	return nil
}
