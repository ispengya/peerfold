package mount

import "github.com/ispengya/peerfold/internal/pathguard"

// ValidateMountPoint is read-only, including when called by configuration screens.
func ValidateMountPoint(path string) (string, error) {
	return validateMountPoint(path, false)
}

// MountPointForStart can detach a dead local Peerfold volume before inspecting
// the underlying directory. Always run the usual path and share checks after it.
func MountPointForStart(path string) (string, error) {
	return validateMountPoint(path, true)
}

func validateMountPoint(path string, starting bool) (string, error) {
	if err := checkExistingMount(path, starting); err != nil {
		return "", err
	}
	canonical, err := pathguard.Mount(path)
	if err != nil {
		return "", err
	}
	if err := pathguard.ConfiguredShares(canonical); err != nil {
		return "", err
	}
	return canonical, nil
}
