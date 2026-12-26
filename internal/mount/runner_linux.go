//go:build linux

package mount

// platformMountArgs is empty on Linux: the kernel applies the mode Getattr
// reports directly, and there is no Windows DACL to synthesise.
func platformMountArgs() []string {
	return nil
}
