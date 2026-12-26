//go:build !linux && !windows && !darwin

package mount

import "errors"

func platformMountArgs() []string { return nil }
func DefaultMountPoint() (string, error) {
	return "", errors.New("mount: platform support is not implemented yet")
}
func prepareMountPoint(path string) (func(), error) {
	return nil, errors.New("mount: platform support is not implemented yet")
}
