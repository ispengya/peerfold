//go:build linux || darwin || windows

package mount

import (
	"os"
	"path/filepath"
)

const defaultVolumeName = "Peerfold Drive"

// DefaultMountPoint is ~/Peerfold Drive.
func DefaultMountPoint() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, defaultVolumeName), nil
}
