//go:build linux || darwin || windows

package mount

import (
	"github.com/ispengya/peerfold/internal/paths"
	"os"
	"path/filepath"
)

const defaultVolumeName = paths.DefaultMountName

// DefaultMountPoint is ~/Peerfold Drive.
func DefaultMountPoint() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, defaultVolumeName), nil
}
